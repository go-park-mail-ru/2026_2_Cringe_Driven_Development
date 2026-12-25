// Package billing описывает тарифы и сверку платежей с провайдером.
package billing

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
	"github.com/google/uuid"
)

// Plan содержит утверждённые сервером цену в копейках и лимит времени.
type Plan struct {
	ID, Name string
	Price    int
	Limit    time.Duration
}

// catalog составляет тарифы без изменяемого состояния процесса.
func catalog() [3]Plan {
	return [...]Plan{
		{ID: "free", Name: "Free", Limit: 2 * time.Hour},
		{ID: "lite", Name: "Lite", Price: 85000, Limit: 20 * time.Hour},
		{ID: "pro", Name: "Pro", Price: 320000, Limit: 80 * time.Hour},
	}
}

// Plans возвращает независимую копию каталога.
func Plans() []Plan {
	plans := catalog()
	return plans[:]
}

// FindPlan находит тариф по его идентификатору.
func FindPlan(id string) (Plan, bool) {
	for _, plan := range catalog() {
		if plan.ID == id {
			return plan, true
		}
	}
	return Plan{}, false
}

// MonthEnd возвращает ту же дату и время UTC в следующем месяце с ограничением по его длине.
func MonthEnd(start time.Time) time.Time {
	start = start.UTC()
	year, month, day := start.Date()
	last := time.Date(year, month+2, 0, 0, 0, 0, 0, time.UTC).Day()
	return time.Date(year, month+1, min(day, last), start.Hour(), start.Minute(), start.Second(), start.Nanosecond(), time.UTC)
}

// Conflict хранит машинный код отклонённого действия.
type Conflict string

func (e Conflict) Error() string { return string(e) }

const (
	QuoteStale           Conflict = "billing_quote_stale"
	PlanUnavailable      Conflict = "billing_plan_unavailable"
	PaymentInProgress    Conflict = "billing_payment_in_progress"
	IdempotencyConflict  Conflict = "billing_idempotency_conflict"
	RecurringUnavailable Conflict = "billing_recurring_unavailable"
)

// ErrNotFound обозначает неизвестный или чужой идентификатор.
var ErrNotFound = errors.New("billing object not found")

// ErrProvider обозначает временно недоступный или неподтверждённый результат.
var ErrProvider = errors.New("payment provider unavailable")

// Settings задаёт условия, действующие при создании нового намерения.
type Settings struct {
	Shop, ReturnURL string
	Test, Recurring bool
}

// Quote содержит одноразовое предложение владельца.
type Quote struct {
	ID                    uuid.UUID
	Plan                  Plan
	ExpiresAt             time.Time
	EstimatedNextChargeAt *time.Time
	ReplacesPlan          *string
	ReplacesPeriodEnd     *time.Time
	ForfeitedSeconds      int64
}

// Subscription отражает действующий период и состояние автопродления.
type Subscription struct {
	Plan                    string
	Start, End              time.Time
	PaidUntil, NextChargeAt *time.Time
	RenewalStatus           string
	LatestPaymentID         *uuid.UUID
}

// Payment содержит неизменяемые параметры запроса к провайдеру и текущий результат.
type Payment struct {
	ID                                    uuid.UUID
	Owner                                 int64
	Plan, Kind, Status                    string
	Amount                                int
	AutoRenew, Test                       bool
	Shop, ReturnURL, MethodID, ProviderID string
	ConfirmationURL                       *string
	RequestID                             string
	Claim                                 int64
}

// ProviderPayment содержит проверяемые поля ответа ЮKassa.
type ProviderPayment struct {
	ID, Intent, Status, Currency string
	Amount                       int
	Paid, Test, Saved            bool
	MethodID                     string
	ConfirmationURL              *string
}

// Provider создаёт платёж с ключом ID намерения и читает его состояние.
type Provider interface {
	Create(context.Context, Payment) (ProviderPayment, error)
	Get(context.Context, string) (ProviderPayment, error)
}

// WorkerStore планирует списания и сохраняет результаты под блокировкой владельца.
type WorkerStore interface {
	NotificationStore
	ScheduleRenewal(context.Context, Settings) error
	ClaimPayment(context.Context, Settings) (Payment, bool, error)
	ApplyPayment(context.Context, Payment, ProviderPayment, string) error
}

// Worker сверяет платежи без удержания транзакции во время сетевого запроса.
type Worker struct {
	Store    WorkerStore
	Provider Provider
	Settings Settings
	Logger   *slog.Logger
}

// Run обрабатывает один платёж за проход и восстанавливает работу после рестарта.
func (w Worker) Run(ctx context.Context) error {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if err := w.step(ctx); err != nil && ctx.Err() == nil {
			w.Logger.WarnContext(ctx, "billing operation will retry", "operation", "billing.reconcile")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// step сначала ставит в очередь подошедшее продление, затем сверяет один платёж.
func (w Worker) step(ctx context.Context) error {
	var scheduleErr error
	if w.Settings.Recurring {
		scheduleErr = w.Store.ScheduleRenewal(ctx, w.Settings)
	}
	return errors.Join(scheduleErr, w.reconcile(ctx))
}

// reconcile проверяет одно доступное намерение; ошибка планирования не блокирует сверку.
func (w Worker) reconcile(ctx context.Context) error {
	p, ok, err := w.Store.ClaimPayment(ctx, w.Settings)
	if err != nil || !ok {
		return err
	}
	if p.RequestID != "" {
		ctx = observability.WithRequestID(ctx, p.RequestID)
	}
	if p.Shop != w.Settings.Shop || p.Test != w.Settings.Test {
		return ErrProvider
	}
	var remote ProviderPayment
	if p.ProviderID != "" {
		remote, err = w.Provider.Get(ctx, p.ProviderID)
	} else {
		remote, err = w.Provider.Create(ctx, p)
	}
	if err != nil {
		return err
	}
	status, err := verifiedStatus(p, remote)
	if err != nil {
		return err
	}
	return w.Store.ApplyPayment(ctx, p, remote, status)
}

// verifiedStatus сопоставляет результат только с сохранённым намерением.
func verifiedStatus(p Payment, r ProviderPayment) (string, error) {
	if r.ID == "" || (p.ProviderID != "" && p.ProviderID != r.ID) ||
		r.Intent != p.ID.String() || r.Amount != p.Amount || r.Currency != "RUB" || r.Test != p.Test ||
		(p.Kind == "renewal" && r.Status == "succeeded" && p.MethodID != r.MethodID) {
		return "", ErrProvider
	}
	switch r.Status {
	case "succeeded":
		if r.Paid {
			return "succeeded", nil
		}
	case "canceled", "failed", "pending":
		if !r.Paid {
			return r.Status, nil
		}
	}
	return "", ErrProvider
}

// NotificationStore ограничивает частоту проверок и сохраняет проверенную привязку.
type NotificationStore interface {
	NotificationPayment(context.Context, uuid.UUID, string, Settings) (Payment, bool, error)
	LinkNotifiedPayment(context.Context, Payment, string) error
}

// ReconcileNotification проверяет подсказку через API; окончательный переход делает worker.
func (w Worker) ReconcileNotification(ctx context.Context, intent uuid.UUID, providerID string) error {
	p, found, err := w.Store.NotificationPayment(ctx, intent, providerID, w.Settings)
	if err != nil || !found {
		return err
	}
	if p.ProviderID == providerID {
		return w.Store.LinkNotifiedPayment(ctx, p, providerID)
	}
	remote, err := w.Provider.Get(ctx, providerID)
	if err != nil {
		return err
	}
	if remote.ID != providerID {
		return ErrProvider
	}
	if _, err = verifiedStatus(p, remote); err != nil {
		return err
	}
	return w.Store.LinkNotifiedPayment(ctx, p, providerID)
}
