package yookassa

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing"
	"github.com/google/uuid"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestCreateReplay проверяет одинаковый запрос при неопределённом ответе и рекуррентный payload.
func TestCreateReplay(t *testing.T) {
	id, providerID := uuid.New(), uuid.NewString()
	p := billing.Payment{ID: id, Plan: "lite", Kind: "purchase", Amount: 85000, AutoRenew: true, ReturnURL: "https://app.example.test/billing"}
	requests := make([]createRequest, 0, 3)
	client := New("shop", "test-key", slog.New(slog.NewTextHandler(io.Discard, nil)))
	client.http.Transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		user, password, ok := r.BasicAuth()
		if r.Method != http.MethodPost || !ok || user != "shop" || password != "test-key" || r.Header.Get("Idempotence-Key") != id.String() {
			t.Error("wrong provider authentication or idempotence")
		}
		var payload createRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		requests = append(requests, payload)
		if len(requests) == 1 {
			return &http.Response{StatusCode: http.StatusGatewayTimeout, Body: http.NoBody}, nil
		}
		body := fmt.Sprintf(`{"id":%q,"status":"pending","test":true,"amount":{"value":"850.00","currency":"RUB"},
 "metadata":{"intent_id":%q},"confirmation":{"confirmation_url":"https://pay.example.test/1"}}`, providerID, id.String())
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	if _, err := client.Create(t.Context(), p); err == nil {
		t.Fatal("uncertain response treated as success")
	}
	result, err := client.Create(t.Context(), p)
	if err != nil || result.ID != providerID || result.ConfirmationURL == nil || result.Amount != 85000 {
		t.Fatalf("bad replay response: %+v %v", result, err)
	}
	p.Kind, p.MethodID = "renewal", "saved-method"
	if _, err = client.Create(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	first, second, renewal := requests[0], requests[1], requests[2]
	if first.Confirmation == nil || second.Confirmation == nil || *first.Confirmation != *second.Confirmation ||
		first.Confirmation.ReturnURL != p.ReturnURL || first.Amount != (money{"850.00", "RUB"}) || !first.Save || !second.Save {
		t.Fatalf("unexpected purchase payloads: %+v %+v", first, second)
	}
	if renewal.Confirmation != nil || renewal.Save || renewal.MethodID != p.MethodID || renewal.Amount != first.Amount {
		t.Fatalf("unexpected renewal payload: %+v", renewal)
	}
}
