package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/storage/workspaceguard"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// unknownPayment не разрешает повторный POST после безопасного окна идемпотентности.
const unknownPayment = `provider_id IS NULL AND first_attempt<=clock_timestamp()-interval '23 hours'`

const paymentProjection = `id,owner_id,plan,kind,amount,
 CASE WHEN status='pending' AND ` + unknownPayment + ` THEN 'verification_required' ELSE status END,
 auto_renew,shop,test,return_url,
 method_id,COALESCE(provider_id,''),confirmation_url,request_id,claim`

// scanPayment читает запись намерения без выдачи внутренних полей в HTTP.
func scanPayment(row pgx.Row) (billing.Payment, error) {
	var p billing.Payment
	err := row.Scan(&p.ID, &p.Owner, &p.Plan, &p.Kind, &p.Amount, &p.Status, &p.AutoRenew, &p.Shop, &p.Test,
		&p.ReturnURL, &p.MethodID, &p.ProviderID, &p.ConfirmationURL, &p.RequestID, &p.Claim)
	if errors.Is(err, pgx.ErrNoRows) {
		err = billing.ErrNotFound
	}
	return p, err
}

// billingTx открывает единый барьер записи владельца с учётом tombstone.
//
//nolint:ireturn // pgx возвращает транзакцию через интерфейс pgx.Tx.
func (s *Store) billingTx(ctx context.Context, owner int64) (pgx.Tx, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err = workspaceguard.Actor(ctx, tx, owner); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

// BillingQuote фиксирует цену, владельца и возможность автопродления на короткий срок.
func (s *Store) BillingQuote(ctx context.Context, owner int64, planID string, recurring bool) (billing.Quote, error) {
	var q billing.Quote
	plan, ok := billing.FindPlan(planID)
	if !ok || plan.Price == 0 {
		return q, billing.PlanUnavailable
	}
	tx, err := s.billingTx(ctx, owner)
	if err != nil {
		return q, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now, err := databaseTime(ctx, tx)
	if err != nil {
		return q, err
	}
	p, err := periodAt(ctx, tx, owner, now)
	if err != nil {
		return q, err
	}
	if p.Plan == plan.ID {
		return q, billing.PlanUnavailable
	}
	if _, err = tx.Exec(ctx, `DELETE FROM workspace.billing_quotes WHERE owner_id=$1 AND expires_at <= $2`, owner, now.Add(-24*time.Hour)); err != nil {
		return q, err
	}
	q = billing.Quote{ID: uuid.New(), Plan: plan, ExpiresAt: now.Add(15 * time.Minute)}
	var replacesStart *time.Time
	if p.Plan != "free" {
		replacesStart = &p.Start
		q.ReplacesPlan, q.ReplacesPeriodEnd = &p.Plan, &p.End
		rows, usageErr := currentUsageRows(ctx, tx, owner, now, p.Start)
		if usageErr != nil {
			return q, usageErr
		}
		var used time.Duration
		for _, row := range rows {
			used += row.Billed(p.Start, p.End, now)
		}
		q.ForfeitedSeconds = max(0, int64(p.Limit/time.Second-used/time.Second))
	}
	if recurring {
		estimate := billing.MonthEnd(now)
		q.EstimatedNextChargeAt = &estimate
	}
	_, err = tx.Exec(ctx, `INSERT INTO workspace.billing_quotes(id,owner_id,plan,amount,recurring,expires_at,replaces_period_start)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, q.ID, owner, plan.ID, plan.Price, recurring, q.ExpiresAt, replacesStart)
	if err != nil {
		return q, err
	}
	return q, tx.Commit(ctx)
}

// CreateBillingPayment сохраняет намерение до первого сетевого вызова. bool сообщает о новой попытке.
func (s *Store) CreateBillingPayment(ctx context.Context, owner int64, quote, key uuid.UUID, renew bool, cfg billing.Settings) (billing.Payment, bool, error) {
	var payment billing.Payment
	tx, err := s.billingTx(ctx, owner)
	if err != nil {
		return payment, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var savedQuote uuid.UUID
	var savedRenew bool
	err = tx.QueryRow(ctx, `SELECT quote_id,auto_renew FROM workspace.billing_payments
 WHERE owner_id=$1 AND idempotency_key=$2`, owner, key).Scan(&savedQuote, &savedRenew)
	if err == nil {
		if savedQuote != quote || savedRenew != renew {
			return payment, false, billing.IdempotencyConflict
		}
		payment, err = scanPayment(tx.QueryRow(ctx, `SELECT `+paymentProjection+` FROM workspace.billing_payments WHERE owner_id=$1 AND idempotency_key=$2`, owner, key))
		return payment, false, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return payment, false, err
	}
	if cfg.Shop == "" {
		return payment, false, billing.ErrProvider
	}
	now, err := databaseTime(ctx, tx)
	if err != nil {
		return payment, false, err
	}
	var recurring, used, pending bool
	var expires time.Time
	var replacesStart *time.Time
	err = tx.QueryRow(ctx, `SELECT q.plan,q.amount,q.recurring,q.expires_at,q.replaces_period_start,
 EXISTS(SELECT 1 FROM workspace.billing_payments WHERE quote_id=q.id),
 EXISTS(SELECT 1 FROM workspace.billing_payments WHERE owner_id=$2 AND status='pending')
 FROM workspace.billing_quotes q WHERE q.id=$1 AND q.owner_id=$2`, quote, owner).
		Scan(&payment.Plan, &payment.Amount, &recurring, &expires, &replacesStart, &used, &pending)
	if errors.Is(err, pgx.ErrNoRows) {
		return payment, false, billing.ErrNotFound
	}
	if err != nil {
		return payment, false, err
	}
	if used || !now.Before(expires) {
		return payment, false, billing.QuoteStale
	}
	if renew && (!recurring || !cfg.Recurring) {
		return payment, false, billing.RecurringUnavailable
	}
	if pending {
		return payment, false, billing.PaymentInProgress
	}
	// Просроченное, но ещё не отправленное продление не должно проиграть ручной покупке.
	var scheduled bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspace.billing_renewals
 WHERE owner_id=$1 AND status='scheduled' AND shop=$2 AND test=$3)`, owner, cfg.Shop, cfg.Test).Scan(&scheduled)
	if err != nil {
		return payment, false, err
	}
	period, err := periodAt(ctx, tx, owner, now)
	if err != nil {
		return payment, false, err
	}
	if period.Plan == payment.Plan || period.Plan == "free" && scheduled && cfg.Recurring {
		return payment, false, billing.PlanUnavailable
	}
	if replacesStart == nil && period.Plan != "free" ||
		replacesStart != nil && (period.Plan == "free" || !period.Start.Equal(*replacesStart)) {
		return payment, false, billing.QuoteStale
	}
	payment, err = scanPayment(tx.QueryRow(ctx, `INSERT INTO workspace.billing_payments
 (id,owner_id,quote_id,idempotency_key,plan,kind,amount,auto_renew,shop,test,return_url,created_at,next_check,request_id)
 VALUES($1,$2,$3,$4,$5,'purchase',$6,$7,$8,$9,$10,$11,$11,$12) RETURNING `+paymentProjection,
		uuid.New(), owner, quote, key, payment.Plan, payment.Amount, renew, cfg.Shop, cfg.Test, cfg.ReturnURL, now, observability.RequestID(ctx)))
	if err != nil {
		return payment, false, err
	}
	return payment, true, tx.Commit(ctx)
}

// BillingPayment выдаёт состояние только владельцу.
func (s *Store) BillingPayment(ctx context.Context, owner int64, id uuid.UUID) (billing.Payment, error) {
	tx, err := s.billingTx(ctx, owner)
	if err != nil {
		return billing.Payment{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return scanPayment(tx.QueryRow(ctx, `SELECT `+paymentProjection+` FROM workspace.billing_payments WHERE owner_id=$1 AND id=$2`, owner, id))
}

// BillingSubscription читает тот же период, который используется проверкой квоты.
func (s *Store) BillingSubscription(ctx context.Context, owner int64, cancel bool, cfg billing.Settings) (billing.Subscription, error) {
	tx, err := s.billingTx(ctx, owner)
	if err != nil {
		return billing.Subscription{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now, err := databaseTime(ctx, tx)
	if err != nil {
		return billing.Subscription{}, err
	}
	if cancel {
		// Первый claim и отмена конкурируют за одну строку: кто взял её первым,
		// определяет, можно ли ещё гарантированно не отправлять первый запрос.
		if _, err = tx.Exec(ctx, `UPDATE workspace.billing_payments SET status='canceled',renewal_disabled=true,method_id=''
 WHERE owner_id=$1 AND kind='renewal' AND status='pending' AND first_attempt IS NULL`, owner); err != nil {
			return billing.Subscription{}, err
		}
		// В том числе не включаем автопродление при позднем успехе первой покупки.
		if _, err = tx.Exec(ctx, `UPDATE workspace.billing_payments SET renewal_disabled=true
 WHERE owner_id=$1 AND status='pending' AND auto_renew`, owner); err != nil {
			return billing.Subscription{}, err
		}
		if _, err = tx.Exec(ctx, `UPDATE workspace.billing_renewals SET status='canceled',method_id=''
 WHERE owner_id=$1 AND status IN ('scheduled','processing')`, owner); err != nil {
			return billing.Subscription{}, err
		}
	}
	period, err := periodAt(ctx, tx, owner, now)
	if err != nil {
		return billing.Subscription{}, err
	}
	out := billing.Subscription{Plan: period.Plan, Start: period.Start, End: period.End, RenewalStatus: "off"}
	if period.Plan != "free" {
		out.PaidUntil = &out.End
		var status, shop string
		var test bool
		var next time.Time
		err = tx.QueryRow(ctx, `SELECT status,shop,test,next_charge_at FROM workspace.billing_renewals WHERE owner_id=$1`, owner).
			Scan(&status, &shop, &test, &next)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return out, err
		}
		if err == nil {
			if status != "scheduled" {
				out.RenewalStatus = status
			} else if cfg.Recurring && cfg.Shop == shop && cfg.Test == test {
				out.RenewalStatus, out.NextChargeAt = status, &next
			}
		}
	}
	err = tx.QueryRow(ctx, `SELECT id FROM workspace.billing_payments WHERE owner_id=$1
 ORDER BY (status='pending') DESC, created_at DESC,id DESC LIMIT 1`, owner).Scan(&out.LatestPaymentID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	return out, tx.Commit(ctx)
}

// ScheduleRenewal сохраняет намерение для одного наступившего списания, если его не отменили.
func (s *Store) ScheduleRenewal(ctx context.Context, cfg billing.Settings) error {
	var owner int64
	err := s.db.QueryRow(ctx, `SELECT r.owner_id FROM workspace.billing_renewals r
 JOIN workspace.user_guards g ON g.user_id=r.owner_id AND NOT g.deleting
 WHERE r.status='scheduled' AND r.next_charge_at<=clock_timestamp() AND r.shop=$1 AND r.test=$2
 AND NOT EXISTS (SELECT 1 FROM workspace.billing_payments p WHERE p.owner_id=r.owner_id AND p.status='pending')
 ORDER BY r.next_charge_at LIMIT 1`, cfg.Shop, cfg.Test).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	tx, err := s.billingTx(ctx, owner)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Отмена и начало попытки сериализованы тем же guard. После коммита запрос может уйти в банк.
	_, err = tx.Exec(ctx, `WITH due AS (
 UPDATE workspace.billing_renewals r SET status='processing'
 WHERE owner_id=$1 AND status='scheduled' AND next_charge_at<=clock_timestamp() AND shop=$3 AND test=$4
 AND NOT EXISTS (SELECT 1 FROM workspace.billing_payments p WHERE p.owner_id=$1 AND p.status='pending')
 RETURNING *
 )
 INSERT INTO workspace.billing_payments
 (id,owner_id,plan,kind,amount,auto_renew,shop,test,return_url,method_id,created_at,next_check)
 SELECT $2,owner_id,plan,'renewal',amount,true,shop,test,'',method_id,clock_timestamp(),clock_timestamp() FROM due`,
		owner, uuid.New(), cfg.Shop, cfg.Test)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ClaimPayment резервирует сверку на 30 секунд; окно повторного POST короче суток ЮKassa.
func (s *Store) ClaimPayment(ctx context.Context, cfg billing.Settings) (billing.Payment, bool, error) {
	p, err := scanPayment(s.db.QueryRow(ctx, `WITH candidate AS (
 SELECT p.id FROM workspace.billing_payments p
 JOIN workspace.user_guards g ON g.user_id=p.owner_id AND NOT g.deleting
 WHERE p.status='pending' AND p.next_check<=clock_timestamp() AND p.shop=$1 AND p.test=$2
 AND (p.first_attempt IS NULL OR NOT (`+unknownPayment+`))
 ORDER BY p.next_check LIMIT 1 FOR UPDATE OF p SKIP LOCKED
 )
 UPDATE workspace.billing_payments SET claim=claim+1,next_check=clock_timestamp()+interval '30 seconds',
 first_attempt=COALESCE(first_attempt,clock_timestamp())
 WHERE id=(SELECT id FROM candidate) RETURNING `+paymentProjection, cfg.Shop, cfg.Test))
	if errors.Is(err, billing.ErrNotFound) {
		return p, false, nil
	}
	return p, err == nil, err
}

// ApplyPayment атомарно фиксирует итог сверки и оплаченный период.
func (s *Store) ApplyPayment(ctx context.Context, p billing.Payment, remote billing.ProviderPayment, status string) error {
	tx, err := s.billingTx(ctx, p.Owner)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var disabled bool
	var link *string
	if status == "pending" && p.Kind == "purchase" {
		link = remote.ConfirmationURL
	}
	err = tx.QueryRow(ctx, `UPDATE workspace.billing_payments SET status=$4,provider_id=$5,confirmation_url=$6
 WHERE id=$1 AND owner_id=$2 AND claim=$3 AND status='pending' AND (provider_id IS NULL OR provider_id=$5)
 RETURNING renewal_disabled`, p.ID, p.Owner, p.Claim, status, remote.ID, link).Scan(&disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status == "pending" {
		return tx.Commit(ctx)
	}
	if status != "succeeded" {
		if p.Kind == "renewal" {
			_, err = tx.Exec(ctx, `UPDATE workspace.billing_renewals SET status='failed',method_id=''
 WHERE owner_id=$1 AND status='processing'`, p.Owner)
			if err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}
	now, err := databaseTime(ctx, tx)
	if err != nil {
		return err
	}
	end := billing.MonthEnd(now)
	if p.Kind == "purchase" {
		// Владелец уже заблокирован; старый оплаченный интервал остаётся в истории расхода.
		_, err = tx.Exec(ctx, `UPDATE workspace.runtime_entitlements SET ends_at=$2
 WHERE owner_id=$1 AND starts_at<$2 AND ends_at>$2`, p.Owner, now)
		if err != nil {
			return err
		}
	}
	if err = AddPaidPeriod(ctx, tx, p.Owner, p.Plan, now, end); err != nil {
		return err
	}
	switch {
	case p.AutoRenew && !disabled && remote.Saved && remote.MethodID != "":
		_, err = tx.Exec(ctx, `INSERT INTO workspace.billing_renewals
 (owner_id,plan,amount,shop,test,method_id,next_charge_at,status)
 VALUES($1,$2,$3,$4,$5,$6,$7,'scheduled')
 ON CONFLICT(owner_id) DO UPDATE SET plan=excluded.plan,amount=excluded.amount,shop=excluded.shop,
 test=excluded.test,method_id=excluded.method_id,next_charge_at=excluded.next_charge_at,status='scheduled'`,
			p.Owner, p.Plan, p.Amount, p.Shop, p.Test, remote.MethodID, end)
	case disabled && p.AutoRenew:
		_, err = tx.Exec(ctx, `INSERT INTO workspace.billing_renewals
 (owner_id,plan,amount,shop,test,method_id,next_charge_at,status)
 VALUES($1,$2,$3,$4,$5,'',$6,'canceled')
 ON CONFLICT(owner_id) DO UPDATE SET status='canceled',method_id='',next_charge_at=excluded.next_charge_at`,
			p.Owner, p.Plan, p.Amount, p.Shop, p.Test, end)
	default:
		_, err = tx.Exec(ctx, `DELETE FROM workspace.billing_renewals WHERE owner_id=$1`, p.Owner)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// NotificationPayment ограничивает внешние сверки одним вызовом на намерение в 10 секунд.
func (s *Store) NotificationPayment(ctx context.Context, id uuid.UUID, providerID string, cfg billing.Settings) (billing.Payment, bool, error) {
	p, err := scanPayment(s.db.QueryRow(ctx, `UPDATE workspace.billing_payments p SET notify_after=clock_timestamp()+interval '10 seconds'
 WHERE id=$1 AND first_attempt IS NOT NULL AND status='pending' AND shop=$3 AND test=$4
 AND (provider_id IS NULL OR provider_id=$2) AND notify_after<=clock_timestamp()
 AND EXISTS (SELECT 1 FROM workspace.user_guards g WHERE g.user_id=p.owner_id AND NOT g.deleting)
 RETURNING `+paymentProjection, id, providerID, cfg.Shop, cfg.Test))
	if errors.Is(err, billing.ErrNotFound) {
		return p, false, nil
	}
	return p, err == nil, err
}

// LinkNotifiedPayment делает подтверждённый ID доступным даже после истечения окна повторного POST.
func (s *Store) LinkNotifiedPayment(ctx context.Context, p billing.Payment, providerID string) error {
	_, err := s.db.Exec(ctx, `UPDATE workspace.billing_payments SET provider_id=$2,next_check=clock_timestamp()
 WHERE id=$1 AND status='pending' AND (provider_id IS NULL OR provider_id=$2)`, p.ID, providerID)
	return err
}
