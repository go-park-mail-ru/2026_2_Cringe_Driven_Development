package postgres

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	"github.com/google/uuid"
	"github.com/mailru/easyjson"
)

// sampleSessionRecord возвращает запись активной Python-сессии для теста и замеров.
func sampleSessionRecord() sessionRecord {
	return sessionRecord{
		Public: domain.Session{
			ID:         uuid.MustParse("74e6106d-27e8-47d1-8835-695c4e67e921"),
			NotebookID: 42, Language: "python", State: domain.Ready, Generation: "kernel-1",
		},
		OwnerID: 28, RequestID: "start-42", AgentStarted: true, AgentSeq: 473,
		NextCheck: time.Date(2026, 12, 14, 10, 30, 0, 0, time.UTC),
	}
}

// checkRecordJSON проверяет прежний формат и чтение записей обоими кодеками.
func checkRecordJSON[T easyjson.Marshaler, P interface {
	*T
	easyjson.Unmarshaler
}](t *testing.T, record T) {
	t.Helper()
	legacy, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	current, err := easyjson.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(legacy, current) {
		t.Fatalf("JSON изменился:\nпрежний: %s\nтекущий: %s", legacy, current)
	}

	var fromLegacy, fromCurrent T
	if err := easyjson.Unmarshal(legacy, P(&fromLegacy)); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(current, &fromCurrent); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(record, fromLegacy) {
		t.Fatalf("easyjson прочитал прежнюю запись как %#v, ожидалось %#v", fromLegacy, record)
	}
	if !reflect.DeepEqual(record, fromCurrent) {
		t.Fatalf("encoding/json прочитал новую запись как %#v, ожидалось %#v", fromCurrent, record)
	}
}

// TestRecordJSONCompatibility проверяет совместимость записей PostgreSQL.
func TestRecordJSONCompatibility(t *testing.T) {
	session := sampleSessionRecord()
	t.Run("session", func(t *testing.T) {
		checkRecordJSON(t, session)
	})
	t.Run("execution", func(t *testing.T) {
		checkRecordJSON(t, executionRecord{
			Public:  domain.Execution{SessionID: session.Public.ID, ID: "run-1", CellID: "cell-1", State: "SUCCEEDED"},
			OwnerID: 28, NotebookID: 42, Code: []byte("print('<привет>')"),
			TimeoutSeconds: 30, CorrelationID: "request-1",
			OutputJSON: []byte(`[{"output_type":"stream","text":"hello"}]`),
			ResultJSON: []byte(`{"ok":true}`), DisplayIDs: []string{},
		})
	})
}

// BenchmarkSessionRecordJSON сравнивает кодеки на одной записи активной сессии.
func BenchmarkSessionRecordJSON(b *testing.B) {
	record := sampleSessionRecord()
	payload, err := json.Marshal(record)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("marshal/encoding_json", func(b *testing.B) {
		for b.Loop() {
			if _, err := json.Marshal(record); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("marshal/easyjson", func(b *testing.B) {
		for b.Loop() {
			if _, err := easyjson.Marshal(record); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("unmarshal/encoding_json", func(b *testing.B) {
		for b.Loop() {
			var dst sessionRecord
			if err := json.Unmarshal(payload, &dst); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("unmarshal/easyjson", func(b *testing.B) {
		for b.Loop() {
			var dst sessionRecord
			if err := easyjson.Unmarshal(payload, &dst); err != nil {
				b.Fatal(err)
			}
		}
	})
}
