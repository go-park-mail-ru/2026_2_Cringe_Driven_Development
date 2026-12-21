package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	nbpg "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/postgres"
	N "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/testutil/pgtest"
)

// TestExchangeConcurrentAndRevoke проверяет единственный обмен, сроки и отзыв реальных записей PostgreSQL.
func TestExchangeConcurrentAndRevoke(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.NewDatabase(t, "SERVICE_TEST_DATABASE_URL")
	var owner int64
	if err := pool.QueryRow(ctx, "INSERT INTO identity.users(login,password_hash) VALUES('mcp-test','hash') RETURNING id").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	book, createErr := nbpg.NewNotebookRepository(pool).Create(ctx, N.Notebook{OwnerID: owner, Name: "MCP test", Document: N.Document{NBFormat: 4, NBFormatMinor: 5}})
	if createErr != nil {
		t.Fatal(createErr)
	}
	config := oauth.Config{Origin: "https://cellestial.example", ClientID: "codex", ClientName: "Codex", RedirectURI: "http://127.0.0.1:38300/callback"}
	now := time.Now()
	origin := now
	s := oauth.NewService(config, New(pool), func(_ context.Context, notebook, user int64) (string, bool, error) {
		return book.Name, notebook == book.ID && user == owner, nil
	}, func() time.Time { return now })
	verifier := strings.Repeat("x", 43)
	digest := sha256.Sum256([]byte(verifier))
	values := url.Values{
		"client_id": {config.ClientID}, "redirect_uri": {config.RedirectURI},
		"response_type": {"code"}, "state": {"opaque"}, "resource": {config.Resource()},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])},
	}
	createCode := func() oauth.TokenRequest {
		t.Helper()
		consent, beginErr := s.Begin(ctx, values)
		if beginErr != nil {
			t.Fatal(beginErr)
		}
		if _, err := s.ConsentFor(ctx, consent.ID, owner, book.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Decide(ctx, consent.ID, owner+1, book.ID, oauth.Decision{Approve: true}); !errors.Is(err, oauth.ErrAccessDenied) {
			t.Fatalf("changed principal: %v", err)
		}
		callback, err := s.Decide(ctx, consent.ID, owner, book.ID, oauth.Decision{Approve: true, Run: true})
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(callback)
		if err != nil || u.Query().Get("state") != "opaque" || u.Query().Get("iss") != config.Origin || u.Query().Get("code") == "" {
			t.Fatal("invalid callback response")
		}
		return oauth.TokenRequest{Code: u.Query().Get("code"), ClientID: config.ClientID, RedirectURI: config.RedirectURI, Resource: config.Resource(), Verifier: verifier}
	}

	request := createCode()
	for _, mutate := range []func(*oauth.TokenRequest){
		func(r *oauth.TokenRequest) { r.Verifier = strings.Repeat("y", 43) },
		func(r *oauth.TokenRequest) { r.Resource = "https://elsewhere.example/mcp" },
		func(r *oauth.TokenRequest) { r.ClientID = "elsewhere" },
		func(r *oauth.TokenRequest) { r.RedirectURI += "/elsewhere" },
	} {
		wrong := request
		mutate(&wrong)
		if _, err := s.Exchange(ctx, wrong); !errors.Is(err, oauth.ErrInvalidGrant) {
			t.Fatalf("wrong exchange: %v", err)
		}
	}
	type exchange struct {
		token oauth.Token
		err   error
	}
	out := make(chan exchange, 2)
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() { token, err := s.Exchange(ctx, request); out <- exchange{token, err} })
	}
	group.Wait()
	close(out)
	var success, rejected int
	var raw string
	for result := range out {
		switch {
		case result.err == nil:
			success++
			raw = result.token.AccessToken
			if result.token.ExpiresIn != 1800 || result.token.Scope != "notebook:read notebook:run" {
				t.Fatal("wrong token scope or TTL")
			}
		case errors.Is(result.err, oauth.ErrInvalidGrant):
			rejected++
		default:
			t.Fatal(result.err)
		}
	}
	if success != 1 || rejected != 1 {
		t.Fatalf("exchanges: %d accepted, %d rejected", success, rejected)
	}
	grant, authenticateErr := s.Authenticate(ctx, raw)
	if authenticateErr != nil || grant.UserID != owner || grant.NotebookID != book.ID {
		t.Fatalf("wrong authentication: %v", authenticateErr)
	}
	now = origin.Add(30 * time.Minute)
	if _, err := s.Authenticate(ctx, raw); !errors.Is(err, oauth.ErrInvalidToken) {
		t.Fatalf("expired token: %v", err)
	}
	now = origin
	if err := s.Revoke(ctx, owner+1, grant.ID); !errors.Is(err, oauth.ErrNotFound) {
		t.Fatalf("foreign revocation: %v", err)
	}
	if err := s.Revoke(ctx, owner, grant.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, raw); !errors.Is(err, oauth.ErrInvalidToken) {
		t.Fatalf("revoked token: %v", err)
	}
	request = createCode()
	grants, err := s.ListGrants(ctx, owner)
	if err != nil || len(grants) != 1 {
		t.Fatalf("issued grant count: %d, %v", len(grants), err)
	}
	if err := s.Revoke(ctx, owner, grants[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exchange(ctx, request); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Fatalf("code redeemed after revoke: %v", err)
	}
	request = createCode()
	now = origin.Add(2 * time.Minute)
	if _, err := s.Exchange(ctx, request); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Fatalf("expired code: %v", err)
	}
}
