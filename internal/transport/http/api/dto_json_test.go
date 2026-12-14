package api

import (
	"encoding/json"
	"testing"
)

// TestNotebookReaderInputJSONNull проверяет различие между отзывом и пропуском роли.
func TestNotebookReaderInputJSONNull(t *testing.T) {
	for _, tc := range []struct {
		payload string
		role    string
	}{
		{`{"login":"reader","role":null}`, "null"},
		{`{"login":"reader","role":"viewer"}`, `"viewer"`},
		{`{"login":"reader"}`, ""},
	} {
		var got NotebookReaderInput
		if err := json.Unmarshal([]byte(tc.payload), &got); err != nil {
			t.Fatal(err)
		}
		if got.Login != "reader" || string(got.Role) != tc.role {
			t.Errorf("для %s получено login=%q role=%q, ожидалась роль %q", tc.payload, got.Login, got.Role, tc.role)
		}
	}
}
