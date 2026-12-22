package postgres

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/migration"
	nbpg "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/postgres"
	N "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/testutil/pgtest"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/migrations"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// TestExchangeConcurrentAndRevoke проверяет единственный обмен, сроки и отзыв реальных записей PostgreSQL.
func TestExchangeConcurrentAndRevoke(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.NewDatabase(t, "SERVICE_TEST_DATABASE_URL")
	var owner int64
	if err := pool.QueryRow(ctx, "INSERT INTO identity.users(login,password_hash) VALUES('mcp-test','hash') RETURNING id").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	config := oauth.Config{Origin: "https://cellestial.example", ClientID: "codex", ClientName: "Codex", RedirectURI: "http://127.0.0.1:38300/callback"}
	now := time.Now()
	origin := now.Truncate(time.Microsecond)
	now = origin
	s := oauth.NewService(config, New(pool), func() time.Time { return now })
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
		if _, err := s.ConsentFor(ctx, consent.ID, owner); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Decide(ctx, consent.ID, owner+1, true); !errors.Is(err, oauth.ErrAccessDenied) {
			t.Fatalf("changed principal: %v", err)
		}
		callback, err := s.Decide(ctx, consent.ID, owner, true)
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
			if result.token.ExpiresIn != 2592000 || result.token.Scope != oauth.AccountScope {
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
	if authenticateErr != nil || grant.UserID != owner {
		t.Fatalf("wrong authentication: %v", authenticateErr)
	}
	grants, listErr := s.ListGrants(ctx, owner)
	if listErr != nil || len(grants) != 1 || grants[0].ID != grant.ID || grants[0].ClientName != config.ClientName || !grants[0].ExpiresAt.Equal(origin.Add(30*24*time.Hour)) {
		t.Fatalf("issued grants: %+v, %v", grants, listErr)
	}
	now = origin.Add(30*24*time.Hour - time.Microsecond)
	if _, err := s.Authenticate(ctx, raw); err != nil {
		t.Fatalf("token expired before 30 days: %v", err)
	}
	now = origin.Add(30 * 24 * time.Hour)
	if _, err := s.Authenticate(ctx, raw); !errors.Is(err, oauth.ErrInvalidToken) {
		t.Fatalf("expired token: %v", err)
	}
	now = origin
	if _, err := pool.Exec(ctx, "UPDATE workspace.user_guards SET deleting=true WHERE user_id=$1", owner); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, raw); !errors.Is(err, oauth.ErrInvalidToken) {
		t.Fatalf("deleting account token: %v", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE workspace.user_guards SET deleting=false WHERE user_id=$1", owner); err != nil {
		t.Fatal(err)
	}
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
	grants, listErr = s.ListGrants(ctx, owner)
	if listErr != nil || len(grants) != 0 {
		t.Fatalf("pending code must not appear as an active grant: %+v, %v", grants, listErr)
	}
	request = createCode()
	now = origin.Add(2 * time.Minute)
	if _, err := s.Exchange(ctx, request); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Fatalf("expired code: %v", err)
	}
}

func TestMCPAccountMigrationInvalidatesNotebookGrants(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.NewDatabase(t, "SERVICE_TEST_DATABASE_URL")
	files, sourceErr := migrations.ServiceSource("workspace")
	if sourceErr != nil {
		t.Fatal(sourceErr)
	}
	db := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = db.Close() })
	provider, providerErr := goose.NewProvider(goose.DialectPostgres, db, files, goose.WithTableName("workspace.goose_db_version"))
	if providerErr != nil {
		t.Fatal(providerErr)
	}
	if _, err := provider.DownTo(ctx, 10); err != nil {
		t.Fatal(err)
	}
	var user int64
	if err := pool.QueryRow(ctx, "INSERT INTO identity.users(login,password_hash) VALUES('mcp-legacy','fixture') RETURNING id").Scan(&user); err != nil {
		t.Fatal(err)
	}
	book, createErr := nbpg.NewNotebookRepository(pool).Create(ctx, N.Notebook{OwnerID: user, Name: "Legacy MCP", Document: N.Document{NBFormat: 4, NBFormatMinor: 5}})
	if createErr != nil {
		t.Fatal(createErr)
	}
	cfg := oauth.Config{Origin: "https://cellestial.example", ClientID: "codex", ClientName: "Codex", RedirectURI: "http://127.0.0.1:38300/callback"}
	rawToken, rawCode := strings.Repeat("A", 43), strings.Repeat("B", 42)+"A"
	tokenHash, codeHash := sha256.Sum256([]byte(rawToken)), sha256.Sum256([]byte(rawCode))
	if _, err := pool.Exec(ctx, `INSERT INTO workspace.mcp_grants
		(user_id,notebook_id,client_id,resource,redirect_uri,challenge,scope,code_hash,code_expires_at,token_hash,token_expires_at)
		VALUES($1,$2,$3,$4,$5,'challenge',1,$6,now()+interval '2 minutes',$7,now()+interval '30 minutes'),
		      ($1,$2,$3,$4,$5,'challenge',1,$8,now()+interval '2 minutes',NULL,NULL)`,
		user, book.ID, cfg.ClientID, cfg.Resource(), cfg.RedirectURI, []byte("used-code"), tokenHash[:], codeHash[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workspace.mcp_consents(id,request,user_id,notebook_id,expires_at)
		VALUES('legacy-consent','{}',$1,$2,now()+interval '15 minutes')`, user, book.ID); err != nil {
		t.Fatal(err)
	}
	if err := migration.Up(ctx, pool, migration.Workspace); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM workspace.mcp_grants)+(SELECT count(*) FROM workspace.mcp_consents)").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("legacy OAuth records remaining: %d, %v", remaining, err)
	}
	service := oauth.NewService(cfg, New(pool), nil)
	if _, err := service.Authenticate(ctx, rawToken); !errors.Is(err, oauth.ErrInvalidToken) {
		t.Fatalf("legacy token accepted: %v", err)
	}
	req := oauth.TokenRequest{Code: rawCode, ClientID: cfg.ClientID, Resource: cfg.Resource(), RedirectURI: cfg.RedirectURI}
	if _, err := service.Exchange(ctx, req); !errors.Is(err, oauth.ErrInvalidGrant) {
		t.Fatalf("legacy code accepted: %v", err)
	}
	if _, err := service.ConsentFor(ctx, "legacy-consent", user); !errors.Is(err, oauth.ErrNotFound) {
		t.Fatalf("legacy consent accepted: %v", err)
	}
}
