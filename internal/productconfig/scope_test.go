package productconfig

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

// TestScopeReads проверяет наличие и JSON-типы независимо от нулевых значений Go.
func TestScopeReads(t *testing.T) {
	view := Scope{Flags: map[string]bool{"bff.disabled": false}, Configs: map[string]json.RawMessage{
		"bff.null":   json.RawMessage("null"),
		"bff.zero":   json.RawMessage("0"),
		"bff.false":  json.RawMessage("false"),
		"bff.text":   json.RawMessage(`""`),
		"bff.array":  json.RawMessage(`[1]`),
		"bff.object": json.RawMessage(`{"one":1}`),
	}}
	if enabled, found, err := view.Flag("bff.disabled"); enabled || !found || err != nil {
		t.Fatalf("disabled flag: %v %v %v", enabled, found, err)
	}
	if _, found, err := view.Flag("bff.absent"); found || err != nil {
		t.Fatalf("missing flag: %v %v", found, err)
	}
	checkConfig(t, view, "bff.null", (*int)(nil))
	checkConfig(t, view, "bff.zero", 0)
	checkConfig(t, view, "bff.false", false)
	checkConfig(t, view, "bff.text", "")
	checkConfig(t, view, "bff.array", []int{1})
	checkConfig(t, view, "bff.object", map[string]int{"one": 1})
	if _, found, err := Config(view, "bff.absent", decodeConfig[int]); found || err != nil {
		t.Fatalf("missing config: %v %v", found, err)
	}
	if _, _, err := Config(view, "bff.array", decodeConfig[int]); err == nil {
		t.Fatal("array accepted as integer")
	}
	if _, _, err := Config(Scope{}, "bff.zero", decodeConfig[int]); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unavailable snapshot: %v", err)
	}
}

// decodeConfig декодирует значение в выбранный тестом тип.
//
//nolint:ireturn // Тип результата задаёт тестовый сценарий.
func decodeConfig[T any](raw json.RawMessage) (T, error) {
	var value T
	err := json.Unmarshal(raw, &value)
	return value, err
}

// checkConfig сверяет значение, тип и наличие ключа.
func checkConfig[T any](t *testing.T, view Scope, key string, expected T) {
	t.Helper()
	value, found, err := Config(view, key, decodeConfig[T])
	if !found || err != nil || !reflect.DeepEqual(value, expected) {
		t.Fatalf("%s: %v %v %v", key, value, found, err)
	}
}
