package httptransport

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/authn"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/adapters/postgres"
	runtimedelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/delivery/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/testutil/pgtest"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/google/uuid"
)

// TestWorkspaceBillingHTTP проверяет авторизацию, generated binding и повтор через BFF API.
func TestWorkspaceBillingHTTP(t *testing.T) {
	db := pgtest.NewDatabase(t, "RUNTIME_TEST_DATABASE_URL")
	store := postgres.New(db)
	config := billing.Settings{Shop: "fake-shop", ReturnURL: "https://app.example.test/billing", Test: true}
	h, err := NewWorkspaceRouter(WorkspaceHandlers{NotebookHandler: &NotebookHandler{},
		RuntimeHandler: runtimedelivery.NewHandler(nil).WithSubscriptions(store, config)},
		routerVerifier(func(_ context.Context, token string) (authn.Principal, error) {
			if token == "owner" {
				return authn.Principal{UserID: 1}, nil
			}
			return authn.Principal{UserID: 2}, nil
		}), "test-key", nil)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, user, body, key string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, BaseURL+path, strings.NewReader(body))
		r.Header.Set("X-BFF-Key", "test-key")
		if user != "" {
			r.Header.Set("Authorization", "Bearer "+user)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, r)
		if res.Code != status {
			t.Fatalf("%s %s: %d want %d: %s", method, path, res.Code, status, res.Body.String())
		}
		return res
	}
	do(http.MethodGet, "/billing/plans", "", "", "", 401)
	do(http.MethodGet, "/billing/plans", "owner", "", "", 200)
	response := do(http.MethodGet, "/billing/plans/lite/quote", "owner", "", "", 200)
	var quote api.BillingCheckoutQuote
	if err = json.Unmarshal(response.Body.Bytes(), &quote); err != nil || quote.AmountDue.AmountMinor != 85000 {
		t.Fatalf("quote=%+v err=%v", quote, err)
	}
	key, body := uuid.NewString(), fmt.Sprintf(`{"quote_id":%q,"auto_renew":false}`, quote.Id.String())
	do(http.MethodPost, "/billing/payments", "owner", body, "", 400)
	response = do(http.MethodPost, "/billing/payments", "owner", body, key, 201)
	var p api.BillingPayment
	if err = json.Unmarshal(response.Body.Bytes(), &p); err != nil || p.Status != "pending" || p.Amount.AmountMinor != 85000 {
		t.Fatalf("payment=%+v err=%v", p, err)
	}
	retry := do(http.MethodPost, "/billing/payments", "owner", body, key, 200)
	if response.Body.String() != retry.Body.String() || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("unstable payment replay")
	}
	do(http.MethodGet, "/billing/payments/"+p.Id.String(), "other", "", "", 404)
	do(http.MethodGet, "/billing/payments/"+p.Id.String(), "owner", "", "", 200)
	do(http.MethodGet, "/billing/subscription", "owner", "", "", 200)
	do(http.MethodDelete, "/billing/subscription/renewal", "owner", "", "", 200)
}
