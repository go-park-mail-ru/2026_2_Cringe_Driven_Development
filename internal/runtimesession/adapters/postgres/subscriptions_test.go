package postgres

import (
	"errors"
	"testing"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing"
	"github.com/google/uuid"
)

// TestSubscriptionTransitions проверяет идемпотентность, квоту, продление и оба порядка гонки отмены.
func TestSubscriptionTransitions(t *testing.T) {
	for _, scenario := range []struct {
		name                           string
		cancelFirst, cancelAfter, fail bool
	}{
		{name: "renew"},
		{name: "decline", fail: true},
		{name: "cancel before charge", cancelFirst: true},
		{name: "cancel after charge", cancelAfter: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			store, db, owner, _ := integrationStore(t)
			ctx := t.Context()
			cfg := billing.Settings{Shop: "fake-shop", ReturnURL: "https://app.example.test/billing", Test: true, Recurring: true}
			q, err := store.BillingQuote(ctx, owner, "lite", true)
			if err != nil {
				t.Fatal(err)
			}
			key := uuid.New()
			p, newAttempt, err := store.CreateBillingPayment(ctx, owner, q.ID, key, true, cfg)
			if err != nil || !newAttempt || p.Amount != 85000 || p.Status != "pending" {
				t.Fatalf("purchase: %+v %t %v", p, newAttempt, err)
			}
			if _, err = store.BillingPayment(ctx, owner+1, p.ID); !errors.Is(err, billing.ErrNotFound) {
				t.Fatalf("foreign payment: %v", err)
			}
			if again, created, e := store.CreateBillingPayment(ctx, owner, q.ID, key, true, cfg); e != nil || created || again.ID != p.ID {
				t.Fatalf("replay: %+v %t %v", again, created, e)
			}
			if _, _, e := store.CreateBillingPayment(ctx, owner, q.ID, key, false, cfg); !errors.Is(e, billing.IdempotencyConflict) {
				t.Fatalf("conflict: %v", e)
			}
			if snapshot, e := store.UsageSummary(ctx, owner); e != nil || snapshot.Period.Plan != "free" {
				t.Fatalf("pending usage: %+v %v", snapshot, e)
			}
			claimed, ok, err := store.ClaimPayment(ctx, cfg)
			if err != nil || !ok || claimed.ID != p.ID {
				t.Fatalf("claim: %+v %t %v", claimed, ok, err)
			}
			remote := billing.ProviderPayment{ID: uuid.NewString(), Saved: true, MethodID: "saved-card"}
			// Пропущенное уведомление не обязательно — worker читает сохранённый ID на следующем проходе.
			if err = store.ApplyPayment(ctx, claimed, remote, "pending"); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec(ctx, `UPDATE workspace.billing_payments SET next_check=clock_timestamp() WHERE id=$1`, p.ID); err != nil {
				t.Fatal(err)
			}
			retry, ok, err := store.ClaimPayment(ctx, cfg)
			if err != nil || !ok || retry.ProviderID != remote.ID {
				t.Fatalf("provider link: %+v %t %v", retry, ok, err)
			}
			if err = store.ApplyPayment(ctx, claimed, remote, "succeeded"); err != nil {
				t.Fatal(err)
			}
			if state, e := store.BillingPayment(ctx, owner, p.ID); e != nil || state.Status != "pending" {
				t.Fatalf("stale claim: %+v %v", state, e)
			}
			for range 2 {
				if err = store.ApplyPayment(ctx, retry, remote, "succeeded"); err != nil {
					t.Fatal(err)
				}
			}
			sub, err := store.BillingSubscription(ctx, owner, scenario.cancelFirst, cfg)
			if err != nil || sub.Plan != "lite" || sub.PaidUntil == nil || (sub.NextChargeAt == nil) != scenario.cancelFirst {
				t.Fatalf("activated: %+v %v", sub, err)
			}
			if snapshot, e := store.UsageSummary(ctx, owner); e != nil || snapshot.Period.Limit != 20*time.Hour || !snapshot.Period.Start.Equal(sub.Start) || len(snapshot.Rows) != 0 {
				t.Fatalf("new quota: %+v %v", snapshot, e)
			}
			// Сдвигаем оплаченный период в прошлое вместо ожидания месяца.
			if _, err = db.Exec(ctx, `UPDATE workspace.runtime_entitlements SET starts_at=clock_timestamp()-interval '1 month', ends_at=clock_timestamp()-interval '1 second' WHERE owner_id=$1`, owner); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec(ctx, `UPDATE workspace.billing_renewals SET next_charge_at=clock_timestamp()-interval '1 second' WHERE owner_id=$1`, owner); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err = store.ScheduleRenewal(ctx, cfg); err != nil {
					t.Fatal(err)
				}
			}
			if scenario.cancelAfter {
				if _, err = store.BillingSubscription(ctx, owner, true, cfg); err != nil {
					t.Fatal(err)
				}
			}
			renewal, ok, err := store.ClaimPayment(ctx, cfg)
			if err != nil || ok == scenario.cancelFirst {
				t.Fatalf("renewal exists=%t err=%v", ok, err)
			}
			if ok {
				if renewal.Kind != "renewal" || renewal.MethodID != remote.MethodID {
					t.Fatalf("bad renewal: %+v", renewal)
				}
				remote.ID = uuid.NewString()
				status := "succeeded"
				if scenario.fail {
					status = "failed"
				}
				if err = store.ApplyPayment(ctx, renewal, remote, status); err != nil {
					t.Fatal(err)
				}
			}
			sub, err = store.BillingSubscription(ctx, owner, false, cfg)
			want := "lite"
			if scenario.fail || scenario.cancelFirst {
				want = "free"
			}
			if err != nil || sub.Plan != want || (sub.NextChargeAt != nil) != (want == "lite" && !scenario.cancelAfter) {
				t.Fatalf("final: %+v, want %s: %v", sub, want, err)
			}
		})
	}
}
