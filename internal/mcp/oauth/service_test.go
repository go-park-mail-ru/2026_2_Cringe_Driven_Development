package oauth

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestAuthorizationProfile(t *testing.T) {
	config := Config{Origin: "https://cellestial.example", ClientID: "codex", ClientName: "Codex", RedirectURI: "http://127.0.0.1:38300/callback"}
	params := url.Values{
		"client_id": {"codex"}, "redirect_uri": {config.RedirectURI},
		"response_type": {"code"}, "state": {"opaque"}, "resource": {config.Resource()},
		"code_challenge_method": {"S256"}, "code_challenge": {strings.Repeat("A", 43)},
	}
	req, err := config.ParseAuthorization(params)
	if err != nil || req.ClientID != config.ClientID {
		t.Fatalf("authorization = %#v, %v", req, err)
	}
	params.Set("scope", "notebook:run")
	if _, err := config.ParseAuthorization(params); !errors.Is(err, ErrInvalidScope) {
		t.Fatalf("unexpected scope error: %v", err)
	}
	params.Set("scope", AccountScope)
	if _, err := config.ParseAuthorization(params); err != nil {
		t.Fatalf("account scope rejected: %v", err)
	}
	params.Add("client_id", "codex")
	if _, err := config.ParseAuthorization(params); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("duplicate client accepted: %v", err)
	}
}

func TestPKCES256(t *testing.T) {
	const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	const challenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if !checkVerifier(verifier, challenge) || checkVerifier(strings.Repeat("x", 43), challenge) || checkVerifier("abc", challenge) {
		t.Fatal("invalid PKCE comparison")
	}
}
