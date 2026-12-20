package delivery

import (
	"context"
	"errors"
	"time"

	payments "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/google/uuid"
)

// SubscriptionStore хранит предложения, покупки и текущее право Workspace.
type SubscriptionStore interface {
	BillingQuote(context.Context, int64, string, bool) (payments.Quote, error)
	BillingPayment(context.Context, int64, uuid.UUID) (payments.Payment, error)
	CreateBillingPayment(context.Context, int64, uuid.UUID, uuid.UUID, bool, payments.Settings) (payments.Payment, bool, error)
	BillingSubscription(context.Context, int64, bool, payments.Settings) (payments.Subscription, error)
}

type subscriptions struct {
	store    SubscriptionStore
	settings payments.Settings
}

// WithSubscriptions подключает API оплаты; без магазина остаются доступны чтение и выключение продления.
func (h *Handler) WithSubscriptions(store SubscriptionStore, settings payments.Settings) *Handler {
	h.subscriptions = &subscriptions{store, settings}
	return h
}

// ListBillingPlans возвращает серверный каталог и плановый профиль Workspace.
func (h *Handler) ListBillingPlans(ctx context.Context, _ api.ListBillingPlansRequestObject) (api.ListBillingPlansResponseObject, error) {
	profile := api.BillingResourceProfile{}
	if h.billing != nil && h.billing.resources != nil {
		r := h.billing.resources.BillingResources(ctx, nil)
		profile = api.BillingResourceProfile{VcpuCount: r.ProfileCPU, MemoryBytes: r.ProfileMemory}
	}
	plans := payments.Plans()
	result := api.BillingPlans{Items: make([]api.BillingPlan, 0, len(plans))}
	for _, p := range plans {
		result.Items = append(result.Items, api.BillingPlan{Id: api.BillingPlanId(p.ID), Name: p.Name,
			MonthlyPrice: billingMoney(p.Price), LimitSeconds: int(p.Limit / time.Second), ResourceProfile: profile})
	}
	return api.ListBillingPlans200JSONResponse{Body: result, Headers: api.ListBillingPlans200ResponseHeaders{CacheControl: "no-store"}}, nil
}

// GetBillingCheckoutQuote выдаёт владельцу условия до оплаты.
func (h *Handler) GetBillingCheckoutQuote(ctx context.Context, r api.GetBillingCheckoutQuoteRequestObject) (api.GetBillingCheckoutQuoteResponseObject, error) {
	if h.subscriptions == nil {
		return nil, payments.ErrProvider
	}
	q, err := h.subscriptions.store.BillingQuote(ctx, owner(ctx), string(r.Plan), h.subscriptions.settings.Recurring)
	var conflict payments.Conflict
	if errors.As(err, &conflict) {
		return api.GetBillingCheckoutQuote409JSONResponse{Body: billingConflict(ctx, conflict), Headers: api.GetBillingCheckoutQuote409ResponseHeaders{CacheControl: "no-store"}}, nil
	}
	if err != nil {
		return nil, err
	}
	body := api.BillingCheckoutQuote{Id: q.ID, Plan: api.BillingPaidPlanId(q.Plan.ID), LimitSeconds: int(q.Plan.Limit / time.Second),
		AmountDue: billingMoney(q.Plan.Price), RenewalAmount: billingMoney(q.Plan.Price), ExpiresAt: q.ExpiresAt.UTC(),
		EstimatedNextChargeAt: q.EstimatedNextChargeAt, CancellationTerms: "Автопродление можно отключить в любое время. Оплаченный доступ сохраняется до конца периода.",
		ReplacesPlan: q.ReplacesPlan, ReplacesPeriodEnd: utcTime(q.ReplacesPeriodEnd), ForfeitedSeconds: q.ForfeitedSeconds}
	return api.GetBillingCheckoutQuote200JSONResponse{Body: body, Headers: api.GetBillingCheckoutQuote200ResponseHeaders{CacheControl: "no-store"}}, nil
}

// CreateBillingPayment регистрирует попытку или возвращает сохранённое состояние дубля.
func (h *Handler) CreateBillingPayment(ctx context.Context, r api.CreateBillingPaymentRequestObject) (api.CreateBillingPaymentResponseObject, error) {
	if h.subscriptions == nil {
		return nil, payments.ErrProvider
	}
	if r.Body == nil || r.Body.QuoteId == uuid.Nil || r.Params.IdempotencyKey == uuid.Nil {
		return api.CreateBillingPayment400JSONResponse{BadRequestJSONResponse: api.BadRequestJSONResponse{Code: "validation_error", Message: "quote and idempotency key are required"}}, nil
	}
	p, created, err := h.subscriptions.store.CreateBillingPayment(ctx, owner(ctx), r.Body.QuoteId, r.Params.IdempotencyKey, r.Body.AutoRenew, h.subscriptions.settings)
	var conflict payments.Conflict
	switch {
	case errors.As(err, &conflict):
		return api.CreateBillingPayment409JSONResponse{Body: billingConflict(ctx, conflict), Headers: api.CreateBillingPayment409ResponseHeaders{CacheControl: "no-store"}}, nil
	case errors.Is(err, payments.ErrNotFound):
		return api.CreateBillingPayment404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse{Code: "not_found", Message: "quote not found"}}, nil
	case err != nil:
		return nil, err
	case created:
		return api.CreateBillingPayment201JSONResponse{Body: paymentResponse(p), Headers: api.CreateBillingPayment201ResponseHeaders{CacheControl: "no-store"}}, nil
	default:
		return api.CreateBillingPayment200JSONResponse{Body: paymentResponse(p), Headers: api.CreateBillingPayment200ResponseHeaders{CacheControl: "no-store"}}, nil
	}
}

// GetBillingPayment отдаёт последнее подтверждённое состояние владельцу.
func (h *Handler) GetBillingPayment(ctx context.Context, r api.GetBillingPaymentRequestObject) (api.GetBillingPaymentResponseObject, error) {
	if h.subscriptions == nil {
		return nil, payments.ErrProvider
	}
	p, err := h.subscriptions.store.BillingPayment(ctx, owner(ctx), r.PaymentId)
	if errors.Is(err, payments.ErrNotFound) {
		return api.GetBillingPayment404JSONResponse{NotFoundJSONResponse: api.NotFoundJSONResponse{Code: "not_found", Message: "payment not found"}}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.GetBillingPayment200JSONResponse{Body: paymentResponse(p), Headers: api.GetBillingPayment200ResponseHeaders{CacheControl: "no-store"}}, nil
}

// GetBillingSubscription отдаёт действующий период независимо от состояния покупки.
func (h *Handler) GetBillingSubscription(ctx context.Context, _ api.GetBillingSubscriptionRequestObject) (api.GetBillingSubscriptionResponseObject, error) {
	body, err := h.subscription(ctx, false)
	if err != nil {
		return nil, err
	}
	return api.GetBillingSubscription200JSONResponse{Body: body, Headers: api.GetBillingSubscription200ResponseHeaders{CacheControl: "no-store"}}, nil
}

// CancelBillingRenewal отключает будущие списания, не отзывая оплаченное право.
func (h *Handler) CancelBillingRenewal(ctx context.Context, _ api.CancelBillingRenewalRequestObject) (api.CancelBillingRenewalResponseObject, error) {
	body, err := h.subscription(ctx, true)
	if err != nil {
		return nil, err
	}
	return api.CancelBillingRenewal200JSONResponse{Body: body, Headers: api.CancelBillingRenewal200ResponseHeaders{CacheControl: "no-store"}}, nil
}

// subscription форматирует согласованный с квотой снимок.
func (h *Handler) subscription(ctx context.Context, cancel bool) (api.BillingSubscription, error) {
	if h.subscriptions == nil {
		return api.BillingSubscription{}, payments.ErrProvider
	}
	p, err := h.subscriptions.store.BillingSubscription(ctx, owner(ctx), cancel, h.subscriptions.settings)
	return api.BillingSubscription{Plan: api.BillingPlanId(p.Plan), PeriodStart: p.Start.UTC(), PeriodEnd: p.End.UTC(),
		PaidUntil: utcTime(p.PaidUntil), NextChargeAt: utcTime(p.NextChargeAt), RenewalStatus: api.BillingSubscriptionRenewalStatus(p.RenewalStatus), LatestPaymentId: p.LatestPaymentID}, err
}

// utcTime переводит известную дату в UTC, оставляя отсутствие даты как null.
func utcTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	result := t.UTC()
	return &result
}

// billingMoney сериализует сумму тарифа в копейках.
func billingMoney(amount int) api.BillingMoney {
	return api.BillingMoney{AmountMinor: amount, Currency: "RUB"}
}

// paymentResponse не раскрывает идентификаторы провайдера и способ оплаты.
func paymentResponse(p payments.Payment) api.BillingPayment {
	return api.BillingPayment{Id: p.ID, Plan: api.BillingPaidPlanId(p.Plan), Kind: api.BillingPaymentKind(p.Kind),
		Amount: billingMoney(p.Amount), Status: api.BillingPaymentStatus(p.Status), ConfirmationUrl: p.ConfirmationURL}
}

// billingConflict сопоставляет безопасный код с идентификатором HTTP-запроса.
func billingConflict(ctx context.Context, e payments.Conflict) api.BillingConflict {
	body := api.BillingConflict{Code: api.BillingConflictCode(e), Message: e.Error()}
	if id := observability.RequestID(ctx); id != "" {
		body.RequestId = &id
	}
	return body
}
