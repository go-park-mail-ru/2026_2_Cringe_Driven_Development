package domain

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrQuotaExhausted означает, что квота времени окружения исчерпана.
var ErrQuotaExhausted = errors.New("runtime quota exhausted")

// QuotaExhausted задаёт публичную причину штатной остановки по лимиту.
const QuotaExhausted = "quota_exhausted"

// UsagePeriod задаёт действующий тариф и полуоткрытый период UTC.
type UsagePeriod struct {
	Plan       string
	Start, End time.Time
	Limit      time.Duration
}

// UsageRow содержит наблюдаемые границы сессии и начало списания.
type UsageRow struct {
	ID         uuid.UUID
	NotebookID int64
	Title      string
	Accessible bool
	Start      time.Time
	Ready, End *time.Time
	Reason     string
}

// Billed возвращает учтённое время пересечения интервала с периодом до снимка.
func (r UsageRow) Billed(start, end, asOf time.Time) time.Duration {
	if r.Ready == nil {
		return 0
	}
	start = later(start, *r.Ready)
	end = earlier(end, asOf)
	if r.End != nil {
		end = earlier(end, *r.End)
	}
	return max(0, end.Sub(start))
}

// UsageSnapshot содержит историю и период из согласованного снимка PostgreSQL.
type UsageSnapshot struct {
	Period UsagePeriod
	AsOf   time.Time
	Rows   []UsageRow
	Active *Session
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// BillingResources содержит подтверждённые характеристики и отдельно профиль запуска.
type BillingResources struct {
	State                                                    string
	ProfileCPU, CPU                                          *int
	ProfileMemory, Memory, WorkspaceUsed, WorkspaceAvailable *int64
}

// RuntimeStopReason ограничивает причины завершения публичным перечнем.
func RuntimeStopReason(code string) string {
	switch code {
	case "requested", "idle_timeout", "kernel_died", "agent_unreachable", "protocol_error", "environment_failed", "environment_lost", "capacity_exceeded", "startup_timeout", QuotaExhausted:
		return code
	default:
		return "kernel_died"
	}
}

// UsagePage содержит видимые строки истории, общее число строк на момент AsOf
// и точный расход более старых сессий для накопительного округления.
type UsagePage struct {
	Period      UsagePeriod
	AsOf        time.Time
	Rows        []UsageRow
	Total       int64
	HasMore     bool
	OlderBilled time.Duration
}
