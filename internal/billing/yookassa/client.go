// Package yookassa реализует серверное API платежей ЮKassa.
package yookassa

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
	"github.com/google/uuid"
)

const endpoint = "https://api.yookassa.ru/v3/payments"

// Client обращается только к настроенному API, не следует перенаправлениям и не журналирует payload.
type Client struct {
	shop, key string
	http      *http.Client
	logger    *slog.Logger
}

type money struct {
	Value    string `json:"value"`
	Currency string `json:"currency"`
}

type redirect struct {
	Type      string `json:"type"`
	ReturnURL string `json:"return_url,omitempty"`
	URL       string `json:"confirmation_url,omitempty"`
}

type metadata struct {
	Intent string `json:"intent_id"`
}

type createRequest struct {
	Amount       money     `json:"amount"`
	Capture      bool      `json:"capture"`
	Description  string    `json:"description"`
	Confirmation *redirect `json:"confirmation,omitempty"`
	Save         bool      `json:"save_payment_method,omitempty"`
	MethodID     string    `json:"payment_method_id,omitempty"`
	Metadata     metadata  `json:"metadata"`
}

type paymentResponse struct {
	ID           string    `json:"id"`
	Status       string    `json:"status"`
	Paid         bool      `json:"paid"`
	Test         bool      `json:"test"`
	Amount       money     `json:"amount"`
	Confirmation *redirect `json:"confirmation"`
	Metadata     metadata  `json:"metadata"`
	Method       struct {
		ID    string `json:"id"`
		Saved bool   `json:"saved"`
	} `json:"payment_method"`
	Cancellation struct {
		Reason string `json:"reason"`
	} `json:"cancellation_details"`
}

// New привязывает клиент к магазину и секрету; transport ограничивает запрос 8 секундами.
func New(shop, key string, logger *slog.Logger) *Client {
	return &Client{shop: shop, key: key, logger: logger, http: &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// HTTPSURL проверяет абсолютный HTTPS URL без учётных данных и фрагмента.
func HTTPSURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

// Create отправляет неизменяемые параметры и один и тот же Idempotence-Key при повторе.
func (c *Client) Create(ctx context.Context, p billing.Payment) (billing.ProviderPayment, error) {
	body := createRequest{Amount: money{fmt.Sprintf("%d.%02d", p.Amount/100, p.Amount%100), "RUB"},
		Capture: true, Description: "Cellestial " + p.Plan, Metadata: metadata{p.ID.String()}}
	if p.Kind == "renewal" {
		body.MethodID = p.MethodID
		if body.MethodID == "" {
			return billing.ProviderPayment{}, billing.ErrProvider
		}
	} else {
		body.Save = p.AutoRenew
		body.Confirmation = &redirect{Type: "redirect", ReturnURL: p.ReturnURL}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return billing.ProviderPayment{}, billing.ErrProvider
	}
	return c.request(ctx, http.MethodPost, endpoint, p.ID.String(), raw)
}

// Get читает состояние платежа по идентификатору провайдера.
func (c *Client) Get(ctx context.Context, id string) (billing.ProviderPayment, error) {
	if _, err := uuid.Parse(id); err != nil {
		return billing.ProviderPayment{}, billing.ErrProvider
	}
	return c.request(ctx, http.MethodGet, endpoint+"/"+url.PathEscape(id), "", nil)
}

// request журналирует операцию и длительность без ошибок, URL, заголовков и тел.
func (c *Client) request(ctx context.Context, method, target, key string, body []byte) (out billing.ProviderPayment, err error) {
	start := time.Now()
	defer func() {
		result := "ok"
		if err != nil {
			result = "unavailable"
		}
		c.logger.InfoContext(ctx, "payment provider request", "operation", "yookassa."+strings.ToLower(method),
			"duration_ms", time.Since(start).Milliseconds(), "result", result, "request_id", observability.RequestID(ctx))
	}()
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return out, billing.ErrProvider
	}
	req.SetBasicAuth(c.shop, c.key)
	if key != "" {
		req.Header.Set("Idempotence-Key", key)
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return out, billing.ErrProvider
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return out, billing.ErrProvider
	}
	var payload paymentResponse
	if err = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&payload); err != nil {
		return out, billing.ErrProvider
	}
	if _, err = uuid.Parse(payload.ID); err != nil {
		return out, billing.ErrProvider
	}
	whole, fraction, ok := strings.Cut(payload.Amount.Value, ".")
	amount, amountErr := strconv.ParseUint(whole+fraction, 10, 31)
	if !ok || whole == "" || len(fraction) != 2 || amountErr != nil {
		return out, billing.ErrProvider
	}
	status := payload.Status
	if status == "canceled" {
		switch payload.Cancellation.Reason {
		case "canceled_by_merchant", "expired_on_confirmation", "expired_on_capture", "deal_expired":
		default:
			status = "failed"
		}
	}
	out = billing.ProviderPayment{ID: payload.ID, Intent: payload.Metadata.Intent, Status: status, Currency: payload.Amount.Currency,
		Amount: int(amount), Paid: payload.Paid, Test: payload.Test, Saved: payload.Method.Saved, MethodID: payload.Method.ID}
	if status == "pending" && payload.Confirmation != nil && HTTPSURL(payload.Confirmation.URL) {
		out.ConfirmationURL = &payload.Confirmation.URL
	}
	return out, nil
}
