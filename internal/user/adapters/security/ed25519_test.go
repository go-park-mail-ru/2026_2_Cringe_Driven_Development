package security

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/usecase"
)

func TestEd25519AccessToken(t *testing.T) {
	dir := t.TempDir()
	writePair := func(prefix string) (string, string) {
		t.Helper()
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		privateDER, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		publicDER, err := x509.MarshalPKIXPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		privatePath, publicPath := filepath.Join(dir, prefix+".key"), filepath.Join(dir, prefix+".pub")
		for path, block := range map[string]*pem.Block{privatePath: {Type: "PRIVATE KEY", Bytes: privateDER}, publicPath: {Type: "PUBLIC KEY", Bytes: publicDER}} {
			if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
				t.Fatal(err)
			}
		}
		return privatePath, publicPath
	}
	privateFile, publicFile := writePair("identity")
	_, otherPublic := writePair("other")
	issuer, err := LoadAccessTokenIssuer(privateFile, publicFile, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := LoadAccessTokenVerifier(publicFile)
	if err != nil {
		t.Fatal(err)
	}
	claims := usecase.SessionClaims{UserID: 42, SessionID: "session", Version: 1}
	token, expiry, err := issuer.IssueAccess(claims)
	if err != nil {
		t.Fatal(err)
	}
	got, err := verifier.ParseAccess(token)
	if err != nil || got.SessionClaims != claims || !got.ExpiresAt.Equal(expiry) {
		t.Fatalf("unexpected claims: %+v, %v", got, err)
	}

	other, err := LoadAccessTokenVerifier(otherPublic)
	if err != nil {
		t.Fatal(err)
	}
	if _, parseErr := other.Parse(token); parseErr == nil {
		t.Fatal("accepted foreign signature")
	}
	if _, loadErr := LoadAccessTokenIssuer(privateFile, otherPublic, time.Minute); loadErr == nil {
		t.Fatal("accepted mismatched keys")
	}
	if _, loadErr := LoadAccessTokenVerifier(privateFile); loadErr == nil {
		t.Fatal("accepted private key as public key")
	}
	legacy, err := NewAccessToken([]byte("test-secret"), time.Minute).Issue(claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, parseErr := verifier.Parse(legacy); parseErr == nil {
		t.Fatal("accepted HS256")
	}
	expired, err := LoadAccessTokenIssuer(privateFile, publicFile, -time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	old, err := expired.Issue(claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, parseErr := verifier.Parse(old); parseErr == nil {
		t.Fatal("accepted expired JWT")
	}
}
