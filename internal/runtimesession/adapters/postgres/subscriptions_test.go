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
		name                                         string
		cancelFirst, cancelQueued, cancelAfter, fail bool
	}{
		{name: "renew"},
		{name: "decline", fail: true},
		{name: "cancel before charge", cancelFirst: true},
		{name: "cancel queued charge", cancelQueued: true},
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
			if scenario.cancelQueued {
				if _, err = store.BillingSubscription(ctx, owner, true, cfg); err != nil {
					t.Fatal(err)
				}
			}
			renewal, ok, err := store.ClaimPayment(ctx, cfg)
			if err != nil || ok == (scenario.cancelFirst || scenario.cancelQueued) {
				t.Fatalf("renewal exists=%t err=%v", ok, err)
			}
			if ok {
				if scenario.cancelAfter {
					if _, err = store.BillingSubscription(ctx, owner, true, cfg); err != nil {
						t.Fatal(err)
					}
				}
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
			if scenario.fail || scenario.cancelFirst || scenario.cancelQueued {
				want = "free"
			}
			if err != nil || sub.Plan != want || (sub.NextChargeAt != nil) != (want == "lite" && !scenario.cancelAfter) {
				t.Fatalf("final: %+v, want %s: %v", sub, want, err)
			}
		})
	}
}

// TestBillingSwitch заменяет только подтверждённый период, сохраняя историю расхода.
func TestBillingSwitch(t *testing.T) {
	for _, scenario := range []struct {
		from, to, renewal string
		price             int
		limit             time.Duration
	}{
		{"lite", "pro", "scheduled", 320000, 60 * time.Hour},
		{"pro", "lite", "canceled", 85000, 20 * time.Hour},
	} {
		t.Run(scenario.from+"_"+scenario.to, func(t *testing.T) {
			store, db, owner, _ := integrationStore(t)
			ctx := t.Context()
			cfg := billing.Settings{Shop: "fake-shop", ReturnURL: "https://app.example.test/billing", Test: true, Recurring: true}
			now := time.Now().UTC()
			tx, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if err = AddPaidPeriod(ctx, tx, owner, scenario.from, now.Add(-time.Hour), now.AddDate(0, 0, 16)); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, `INSERT INTO workspace.billing_renewals
 (owner_id,plan,amount,shop,test,method_id,next_charge_at,status) VALUES($1,$2,85000,$3,true,'prior-method',$4,$5)`,
				owner, scenario.from, cfg.Shop, now.AddDate(0, 0, 16), scenario.renewal); err != nil {
				t.Fatal(err)
			}
			if err = tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			old, err := store.BillingSubscription(ctx, owner, false, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = store.BillingQuote(ctx, owner, scenario.from, true); !errors.Is(err, billing.PlanUnavailable) {
				t.Fatalf("same plan: %v", err)
			}
			for _, status := range []string{"failed", "succeeded"} {
				q, e := store.BillingQuote(ctx, owner, scenario.to, true)
				from, _ := billing.FindPlan(scenario.from)
				if e != nil || q.ReplacesPlan == nil || *q.ReplacesPlan != scenario.from ||
					q.ReplacesPeriodEnd == nil || !q.ReplacesPeriodEnd.Equal(old.End) ||
					q.ForfeitedSeconds != int64(from.Limit/time.Second) || q.Plan.Price != scenario.price {
					t.Fatalf("switch quote: %+v %v", q, e)
				}
				p, created, e := store.CreateBillingPayment(ctx, owner, q.ID, uuid.New(), true, cfg)
				if e != nil || !created || p.Amount != scenario.price {
					t.Fatalf("switch payment: %+v %v", p, e)
				}
				p, ok, e := store.ClaimPayment(ctx, cfg)
				if e != nil || !ok {
					t.Fatalf("switch claim: %v %v", ok, e)
				}
				remote := billing.ProviderPayment{ID: uuid.NewString(), Saved: true, MethodID: "replacement"}
				if e = store.ApplyPayment(ctx, p, remote, status); e != nil {
					t.Fatal(e)
				}
				if status == "failed" {
					sub, e := store.BillingSubscription(ctx, owner, false, cfg)
					if e != nil || sub.Plan != scenario.from || sub.RenewalStatus != scenario.renewal || !sub.End.Equal(old.End) {
						t.Fatalf("failed switch: %+v %v", sub, e)
					}
				}
			}
			sub, err := store.BillingSubscription(ctx, owner, false, cfg)
			if err != nil || sub.Plan != scenario.to || sub.NextChargeAt == nil || !sub.NextChargeAt.Equal(sub.End) {
				t.Fatalf("confirmed switch: %+v %v", sub, err)
			}
			var previousEnd time.Time
			if err = db.QueryRow(ctx, `SELECT ends_at FROM workspace.runtime_entitlements WHERE owner_id=$1 AND plan=$2`, owner, scenario.from).Scan(&previousEnd); err != nil || !previousEnd.Equal(sub.Start) {
				t.Fatalf("previous period ends at %v: %v", previousEnd, err)
			}
			if usage, e := store.UsageSummary(ctx, owner); e != nil || usage.Period.Limit != scenario.limit || len(usage.Rows) != 0 {
				t.Fatalf("replacement quota: %+v %v", usage, e)
			}
		})
	}
}

// TestBillingUncertainPayment проверяет видимый статус, блокировку дубля и позднюю сверку.
func TestBillingUncertainPayment(t *testing.T) {
	store, db, owner, _ := integrationStore(t)
	ctx := t.Context()
	cfg := billing.Settings{Shop: "fake-shop", ReturnURL: "https://app.example.test/billing", Test: true}
	q, err := store.BillingQuote(ctx, owner, "lite", false)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := store.CreateBillingPayment(ctx, owner, q.ID, uuid.New(), false, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE workspace.billing_payments SET first_attempt=clock_timestamp()-interval '25 hours' WHERE id=$1`, p.ID); err != nil {
		t.Fatal(err)
	}
	current, err := store.BillingPayment(ctx, owner, p.ID)
	if err != nil || current.Status != "verification_required" {
		t.Fatalf("payment: %+v %v", current, err)
	}
	if _, ok, claimErr := store.ClaimPayment(ctx, cfg); claimErr != nil || ok {
		t.Fatalf("late POST claim: %t %v", ok, claimErr)
	}
	other, err := store.BillingQuote(ctx, owner, "pro", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = store.CreateBillingPayment(ctx, owner, other.ID, uuid.New(), false, cfg); !errors.Is(err, billing.PaymentInProgress) {
		t.Fatalf("new charge while uncertain: %v", err)
	}
	providerID := uuid.NewString()
	if err = store.LinkNotifiedPayment(ctx, current, providerID); err != nil {
		t.Fatal(err)
	}
	if claimed, ok, err := store.ClaimPayment(ctx, cfg); err != nil || !ok || claimed.ProviderID != providerID {
		t.Fatalf("recovered GET claim: %+v %t %v", claimed, ok, err)
	}
}
