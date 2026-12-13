package delivery

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	D "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/google/uuid"
	types "github.com/oapi-codegen/runtime/types"
)

// BillingStore читает согласованный снимок расхода владельца.
type BillingStore interface {
	UsageSummary(context.Context, int64) (D.UsageSnapshot, error)
	UsagePage(context.Context, int64, time.Time, *D.UsagePeriod, uuid.UUID, int) (D.UsagePage, error)
}

// BillingResources читает профиль запуска, ресурсы VPS и состояние workspace.
type BillingResources interface {
	BillingResources(context.Context, *D.Session) D.BillingResources
}

type billing struct {
	store     BillingStore
	resources BillingResources
	key       []byte
}

// WithBilling подключает историю и ключ подписи курсоров.
func (h *Handler) WithBilling(store BillingStore, resources BillingResources, key []byte) *Handler {
	h.billing = &billing{store: store, resources: resources, key: key}
	return h
}

// GetBillingUsage возвращает расход периода и доступные метрики окружения.
func (h *Handler) GetBillingUsage(ctx context.Context, _ api.GetBillingUsageRequestObject) (api.GetBillingUsageResponseObject, error) {
	if h.billing == nil {
		return nil, D.ErrUnavailable
	}
	snapshot, err := h.billing.store.UsageSummary(ctx, owner(ctx))
	if err != nil {
		return nil, err
	}
	p := snapshot.Period
	result := api.BillingUsage{Plan: api.BillingUsagePlan(p.Plan), PeriodStart: p.Start.UTC(), PeriodEnd: p.End.UTC(), AsOf: snapshot.AsOf,
		LimitSeconds: int64(p.Limit / time.Second), DailyUsage: make([]api.BillingDailyUsage, 0),
		Environment: api.BillingEnvironment{State: "STOPPED"}}
	if snapshot.Active != nil {
		result.Environment.State = api.BillingEnvironmentState(snapshot.Active.State)
	}
	if h.billing.resources != nil {
		r := h.billing.resources.BillingResources(ctx, snapshot.Active)
		result.ResourceProfile = api.BillingResourceProfile{VcpuCount: r.ProfileCPU, MemoryBytes: r.ProfileMemory}
		result.Environment = api.BillingEnvironment{State: api.BillingEnvironmentState(r.State), VcpuCount: r.CPU, MemoryBytes: r.Memory,
			WorkspaceUsedBytes: r.WorkspaceUsed, WorkspaceAvailableBytes: r.WorkspaceAvailable}
	}
	var cumulative time.Duration
	year, month, day := p.Start.UTC().Date()
	for date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC); !date.After(snapshot.AsOf) && date.Before(p.End); date = date.AddDate(0, 0, 1) {
		start, end := date, date.AddDate(0, 0, 1)
		if start.Before(p.Start) {
			start = p.Start
		}
		if end.After(p.End) {
			end = p.End
		}
		before := cumulative
		for _, row := range snapshot.Rows {
			cumulative += row.Billed(start, end, snapshot.AsOf)
		}
		result.DailyUsage = append(result.DailyUsage, api.BillingDailyUsage{Date: types.Date{Time: date}, UsedSeconds: int64(cumulative/time.Second - before/time.Second)})
	}
	result.UsedSeconds = int64(cumulative / time.Second)
	result.RemainingSeconds = max(0, result.LimitSeconds-result.UsedSeconds)
	return api.GetBillingUsage200JSONResponse{Body: result, Headers: api.GetBillingUsage200ResponseHeaders{CacheControl: "no-store"}}, nil
}

type usageCursor struct {
	Owner  int64
	AsOf   time.Time
	Period D.UsagePeriod
	Last   uuid.UUID
}

// signature привязывает снимок, позицию и владельца к курсору истории.
func (b *billing) signature(payload []byte) []byte {
	mac := hmac.New(sha256.New, b.key)
	mac.Write([]byte("runtime-usage-v1\x00"))
	mac.Write(payload)
	return mac.Sum(nil)
}

// decodeCursor проверяет подпись и владельца до запроса истории.
func (b *billing) decodeCursor(raw string, user int64) (usageCursor, error) {
	var c usageCursor
	if len(raw) > 1024 {
		return c, D.ErrInvalid
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(data) <= sha256.Size {
		return c, D.ErrInvalid
	}
	payload, sig := data[sha256.Size:], data[:sha256.Size]
	if !hmac.Equal(sig, b.signature(payload)) || json.Unmarshal(payload, &c) != nil || c.Owner != user {
		return c, D.ErrInvalid
	}
	return c, nil
}

// ListBillingUsageSessions возвращает страницу истории и переносит снимок в подписанном курсоре.
func (h *Handler) ListBillingUsageSessions(ctx context.Context, req api.ListBillingUsageSessionsRequestObject) (api.ListBillingUsageSessionsResponseObject, error) {
	if h.billing == nil {
		return nil, D.ErrUnavailable
	}
	limit := 6
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if limit < 1 || limit > 100 {
		return failureFor(D.ErrInvalid)
	}
	user := owner(ctx)
	var c usageCursor
	var period *D.UsagePeriod
	if req.Params.Cursor != nil {
		var err error
		c, err = h.billing.decodeCursor(*req.Params.Cursor, user)
		if err != nil {
			return failureFor(err)
		}
		period = &c.Period
	}
	snapshot, err := h.billing.store.UsagePage(ctx, user, c.AsOf, period, c.Last, limit)
	if errors.Is(err, D.ErrInvalid) {
		return failureFor(err)
	}
	if err != nil {
		return nil, err
	}
	p := snapshot.Period
	end := len(snapshot.Rows)
	out := api.BillingUsageSessionsPage{AsOf: snapshot.AsOf, PeriodStart: p.Start.UTC(), PeriodEnd: p.End.UTC(),
		Total: snapshot.Total, Items: make([]api.BillingUsageSession, end)}
	sum := snapshot.OlderBilled
	// Округление накопленного расхода сохраняет сумму частей между страницами.
	for i := end - 1; i >= 0; i-- {
		row := snapshot.Rows[i]
		before := sum
		sum += row.Billed(p.Start, p.End, snapshot.AsOf)
		out.Items[i] = usageSession(row, snapshot.AsOf, int64(sum/time.Second-before/time.Second))
	}
	if snapshot.HasMore {
		payload, err := json.Marshal(usageCursor{Owner: user, AsOf: snapshot.AsOf, Period: p, Last: snapshot.Rows[end-1].ID})
		if err != nil {
			return nil, err
		}
		next := base64.RawURLEncoding.EncodeToString(append(h.billing.signature(payload), payload...))
		out.NextCursor = &next
	}
	return api.ListBillingUsageSessions200JSONResponse{Body: out, Headers: api.ListBillingUsageSessions200ResponseHeaders{CacheControl: "no-store"}}, nil
}

// usageSession сопоставляет точный код runtime с категорией для интерфейса.
func usageSession(row D.UsageRow, asOf time.Time, billed int64) api.BillingUsageSession {
	end := asOf
	out := api.BillingUsageSession{SessionId: row.ID, NotebookId: row.NotebookID, NotebookTitle: row.Title,
		NotebookAccessible: row.Accessible, StartedAt: row.Start.UTC(), BillableSecondsInPeriod: billed}
	if row.End != nil {
		end = row.End.UTC()
		out.EndedAt = &end
		category := api.BillingUsageSessionStopCategory("environment_error")
		reason := api.BillingUsageSessionStopReason(row.Reason)
		switch row.Reason {
		case "requested":
			category = "manual"
		case "idle_timeout":
			category = "idle"
		case D.QuotaExhausted:
			category = "quota"
		default:
			if row.Ready == nil {
				category = "startup_error"
			}
			if row.Reason == "" {
				reason = "protocol_error"
			}
		}
		out.StopReason, out.StopCategory = &reason, &category
	}
	out.DurationSeconds = int64(max(0, end.Sub(row.Start)) / time.Second)
	return out
}

// VisitListBillingUsageSessionsResponse пишет ошибку валидации страницы.
func (f *failure) VisitListBillingUsageSessionsResponse(w http.ResponseWriter) error {
	return f.write(w)
}
