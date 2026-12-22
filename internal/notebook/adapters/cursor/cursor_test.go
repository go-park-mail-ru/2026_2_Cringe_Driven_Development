package cursor

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
)

func TestCodecRoundTrip(t *testing.T) {
	c := New([]byte("secret"))
	p := usecase.ListPosition{ID: 9007199254740993, UpdatedAt: time.Date(2026, 11, 13, 1, 2, 3, 123456000, time.UTC)}
	token, err := c.Encode(7, "new", usecase.ListAccessOwned, p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := New([]byte("secret")).Decode(token, 7, "new", usecase.ListAccessOwned)
	if err != nil || got.ID != p.ID || !got.UpdatedAt.Equal(p.UpdatedAt) {
		t.Fatalf("%+v %v", got, err)
	}
	for name, tc := range map[string]struct {
		token  string
		owner  int64
		search string
		key    string
	}{
		"owner": {token, 8, "new", "secret"}, "search": {token, 7, "NEW", "secret"}, "key": {token, 7, "new", "other"},
		"empty": {"", 7, "new", "secret"}, "invalid": {"!.*", 7, "new", "secret"}, "truncated": {token[:len(token)/2], 7, "new", "secret"},
		"payload":   {base64.RawURLEncoding.EncodeToString([]byte(`{}`)) + "." + strings.Split(token, ".")[1], 7, "new", "secret"},
		"signature": {strings.Split(token, ".")[0] + ".YQ", 7, "new", "secret"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := New([]byte(tc.key)).Decode(tc.token, tc.owner, tc.search, usecase.ListAccessOwned); !errors.Is(err, usecase.ErrInvalidList) {
				t.Fatalf("accepted: %v", err)
			}
		})
	}
}

func TestCodecRejectsSignedInvalidPayload(t *testing.T) {
	c := New([]byte("secret"))
	for _, body := range []string{
		`{`, `null`, `{}`, `{"v":2,"owner_id":7,"id":1,"updated_at":"2026-11-13T00:00:00Z"}`,
		`{"v":1,"owner_id":7,"id":0,"updated_at":"2026-11-13T00:00:00Z"}`,
		`{"v":1,"owner_id":7,"id":1,"updated_at":"broken"}`,
		`{"v":1,"owner_id":7,"id":9223372036854775808,"updated_at":"2026-11-13T00:00:00Z"}`,
	} {
		token := base64.RawURLEncoding.EncodeToString([]byte(body)) + "." + base64.RawURLEncoding.EncodeToString(c.signature([]byte(body)))
		if _, err := c.Decode(token, 7, "", usecase.ListAccessAll); !errors.Is(err, usecase.ErrInvalidList) {
			t.Fatalf("accepted %s: %v", body, err)
		}
	}
	for _, position := range []usecase.ListPosition{{}, {ID: -1, UpdatedAt: time.Now()}, {ID: 1}} {
		if _, err := c.Encode(7, "", usecase.ListAccessAll, position); !errors.Is(err, usecase.ErrInvalidList) {
			t.Fatal("accepted invalid position", err)
		}
	}
	if _, err := c.Decode(strings.Repeat("a", 2049), 7, "", usecase.ListAccessAll); !errors.Is(err, usecase.ErrInvalidList) {
		t.Fatal(err)
	}
}

// TestCodecBindsAccess проверяет привязку курсора к фильтру доступа.
func TestCodecBindsAccess(t *testing.T) {
	c := New([]byte("secret"))
	position := usecase.ListPosition{ID: 1, UpdatedAt: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)}
	filters := []usecase.ListAccess{usecase.ListAccessAll, usecase.ListAccessOwned, usecase.ListAccessSharedWithMe}
	for _, issued := range filters {
		token, err := c.Encode(7, "", issued, position)
		if err != nil {
			t.Fatal(err)
		}
		for _, requested := range filters {
			_, err = c.Decode(token, 7, "", requested)
			if issued == requested && err != nil || issued != requested && !errors.Is(err, usecase.ErrInvalidList) {
				t.Fatalf("issued=%q requested=%q: %v", issued, requested, err)
			}
		}
	}
}

// TestCodecAcceptsCursorWithoutAccess проверяет курсоры, выданные до появления фильтра.
func TestCodecAcceptsCursorWithoutAccess(t *testing.T) {
	c := New([]byte("secret"))
	hash, err := json.Marshal(sha256.Sum256(nil))
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"v":1,"owner_id":7,"search_hash":` + string(hash) + `,"updated_at":"2026-12-22T00:00:00Z","id":5}`)
	token := base64.RawURLEncoding.EncodeToString(body) + "." + base64.RawURLEncoding.EncodeToString(c.signature(body))
	if got, err := c.Decode(token, 7, "", usecase.ListAccessAll); err != nil || got.ID != 5 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := c.Decode(token, 7, "", usecase.ListAccessOwned); !errors.Is(err, usecase.ErrInvalidList) {
		t.Fatal(err)
	}
}
