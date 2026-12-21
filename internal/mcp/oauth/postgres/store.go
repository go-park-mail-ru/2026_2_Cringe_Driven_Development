// Package postgres хранит согласия и выдачи внешнего MCP-клиента в Workspace.
package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/authn"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/storage/workspaceguard"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store выполняет операции OAuth в общей базе Workspace.
type Store struct{ db *pgxpool.Pool }

// New создаёт хранилище на штатном пуле Workspace.
func New(db *pgxpool.Pool) *Store { return &Store{db: db} }

// SaveConsent сохраняет проверенные параметры OAuth до выбора блокнота.
func (s *Store) SaveConsent(ctx context.Context, consent oauth.Consent) error {
	_, err := s.db.Exec(ctx, "INSERT INTO workspace.mcp_consents(id, request, expires_at) VALUES($1,$2,$3)", consent.ID, consent.Request, consent.ExpiresAt)
	return err
}

// GetConsent читает активную форму.
func (s *Store) GetConsent(ctx context.Context, id string, now time.Time) (oauth.Consent, error) {
	c := oauth.Consent{ID: id}
	err := s.db.QueryRow(ctx, `SELECT request, COALESCE(user_id,0), COALESCE(notebook_id,0), expires_at
FROM workspace.mcp_consents WHERE id=$1 AND expires_at>$2`, id, now).Scan(&c.Request, &c.UserID, &c.NotebookID, &c.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = oauth.ErrNotFound
	}
	return c, err
}

// BindConsent фиксирует пользователя и текущий выбор блокнота.
func (s *Store) BindConsent(ctx context.Context, id string, userID, notebookID int64, now time.Time) error {
	tag, err := s.db.Exec(ctx, `UPDATE workspace.mcp_consents SET user_id=$2, notebook_id=$3
WHERE id=$1 AND expires_at>$4 AND (user_id IS NULL OR user_id=$2)`, id, userID, notebookID, now)
	if err == nil && tag.RowsAffected() == 0 {
		return oauth.ErrAccessDenied
	}
	return err
}

// FinishConsent погашает форму и при подтверждении создаёт выдачу в одной транзакции.
func (s *Store) FinishConsent(ctx context.Context, c oauth.Consent, scope oauth.Scope, hash []byte, now, expires time.Time) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := workspaceguard.Actor(ctx, tx, c.UserID); err != nil {
			if errors.Is(err, authn.ErrInvalidSession) {
				return oauth.ErrAccessDenied
			}
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM workspace.mcp_consents
WHERE id=$1 AND user_id=$2 AND notebook_id=$3 AND expires_at>$4`, c.ID, c.UserID, c.NotebookID, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return oauth.ErrNotFound
		}
		if scope == 0 {
			return nil
		}
		r := c.Request
		_, err = tx.Exec(ctx, `INSERT INTO workspace.mcp_grants
(user_id,notebook_id,client_id,resource,redirect_uri,challenge,scope,code_hash,code_expires_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, c.UserID, c.NotebookID, r.ClientID, r.Resource, r.RedirectURI, r.Challenge, int16(scope), hash, expires)
		return err
	})
}

// Exchange проверяет код под блокировкой выдачи и погашает его установкой токена.
func (s *Store) Exchange(ctx context.Context, code, token []byte, now, expires time.Time, check func(oauth.AuthorizationRequest) bool) (oauth.Grant, error) {
	var grant oauth.Grant
	var scope int16
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var req oauth.AuthorizationRequest
		err := tx.QueryRow(ctx, `SELECT id,user_id,notebook_id,client_id,redirect_uri,resource,challenge,scope
FROM workspace.mcp_grants WHERE code_hash=$1 AND token_hash IS NULL AND code_expires_at>GREATEST($2,clock_timestamp()) FOR UPDATE`, code, now).
			Scan(&grant.ID, &grant.UserID, &grant.NotebookID, &req.ClientID, &req.RedirectURI, &req.Resource, &req.Challenge, &scope)
		if errors.Is(err, pgx.ErrNoRows) {
			return oauth.ErrInvalidGrant
		}
		if err != nil {
			return err
		}
		if !check(req) {
			return oauth.ErrInvalidGrant
		}
		_, err = tx.Exec(ctx, "UPDATE workspace.mcp_grants SET token_hash=$1,token_expires_at=$2 WHERE id=$3", token, expires, grant.ID)
		grant.ClientID, grant.Resource, grant.Scope, grant.ExpiresAt = req.ClientID, req.Resource, oauth.Scope(scope), expires
		return err
	})
	return grant, err
}

// TokenGrant возвращает действующую выдачу. Токен сравнивается по хэшу.
func (s *Store) TokenGrant(ctx context.Context, hash []byte, client, resource string, now time.Time) (oauth.Grant, error) {
	grant, err := scanGrant(s.db.QueryRow(ctx, grantQuery+` WHERE token_hash=$1 AND client_id=$2 AND resource=$3 AND token_expires_at>$4`, hash, client, resource, now))
	if errors.Is(err, pgx.ErrNoRows) {
		err = oauth.ErrInvalidToken
	}
	return grant, err
}

const grantQuery = `SELECT id,user_id,notebook_id,client_id,resource,scope,COALESCE(token_expires_at,code_expires_at) FROM workspace.mcp_grants`

func scanGrant(row pgx.Row) (oauth.Grant, error) {
	var g oauth.Grant
	var scope int16
	err := row.Scan(&g.ID, &g.UserID, &g.NotebookID, &g.ClientID, &g.Resource, &scope, &g.ExpiresAt)
	g.Scope = oauth.Scope(scope)
	return g, err
}

// ListGrants читает ещё действующие выдачи пользователя.
func (s *Store) ListGrants(ctx context.Context, userID int64, now time.Time) ([]oauth.Grant, error) {
	rows, err := s.db.Query(ctx, grantQuery+` WHERE user_id=$1 AND COALESCE(token_expires_at,code_expires_at)>$2 ORDER BY id`, userID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	grants := make([]oauth.Grant, 0)
	for rows.Next() {
		grant, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		grants = append(grants, grant)
	}
	return grants, rows.Err()
}

// Revoke удаляет выдачу пользователя вместе с кодом и токеном.
func (s *Store) Revoke(ctx context.Context, userID, grantID int64) error {
	tag, err := s.db.Exec(ctx, "DELETE FROM workspace.mcp_grants WHERE user_id=$1 AND id=$2", userID, grantID)
	if err == nil && tag.RowsAffected() == 0 {
		return oauth.ErrNotFound
	}
	return err
}

// Cleanup ограниченно удаляет истёкшие записи.
func (s *Store) Cleanup(ctx context.Context, now time.Time) error {
	for _, query := range []string{
		`DELETE FROM workspace.mcp_consents WHERE id IN (SELECT id FROM workspace.mcp_consents WHERE expires_at<=$1 LIMIT 1000 FOR UPDATE SKIP LOCKED)`,
		`DELETE FROM workspace.mcp_grants WHERE id IN (SELECT id FROM workspace.mcp_grants WHERE COALESCE(token_expires_at,code_expires_at)<=$1 LIMIT 1000 FOR UPDATE SKIP LOCKED)`,
	} {
		if _, err := s.db.Exec(ctx, query, now); err != nil {
			return err
		}
	}
	return nil
}
