package workspace

import (
	"context"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/authn"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/adapters/security"
)

// accessVerifier проверяет токен в Workspace без чтения серверной сессии.
type accessVerifier struct {
	tokens *security.AccessToken
}

func loadAccessVerifier(publicKeyFile string) (accessVerifier, error) {
	tokens, err := security.LoadAccessTokenVerifier(publicKeyFile)
	return accessVerifier{tokens: tokens}, err
}

// Verify возвращает principal из проверенных claims.
func (v accessVerifier) Verify(_ context.Context, token string) (authn.Principal, error) {
	if token == "" || len(token) > 8192 {
		return authn.Principal{}, authn.ErrInvalidSession
	}
	session, err := v.tokens.ParseAccess(token)
	if err != nil {
		return authn.Principal{}, authn.ErrInvalidSession
	}
	return authn.Principal{UserID: session.UserID, SessionID: session.SessionID, Version: uint64(session.Version), ExpiresAt: session.ExpiresAt}, nil
}
