package security

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// LoadAccessTokenVerifier загружает публичный ключ Ed25519 для проверки access JWT.
func LoadAccessTokenVerifier(publicFile string) (*AccessToken, error) {
	data, err := os.ReadFile(publicFile)
	if err != nil {
		return nil, errors.New("cannot read ACCESS_TOKEN_PUBLIC_KEY_FILE")
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, errors.New("invalid Ed25519 ACCESS_TOKEN_PUBLIC_KEY_FILE")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	public, ok := parsed.(ed25519.PublicKey)
	if err != nil || !ok {
		return nil, errors.New("invalid Ed25519 ACCESS_TOKEN_PUBLIC_KEY_FILE")
	}
	return &AccessToken{method: jwt.SigningMethodEdDSA, verifyKey: public}, nil
}

// LoadAccessTokenIssuer загружает пару Ed25519 для выпуска и проверки access JWT.
func LoadAccessTokenIssuer(privateFile, publicFile string, ttl time.Duration) (*AccessToken, error) {
	tokens, err := LoadAccessTokenVerifier(publicFile)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(privateFile)
	if err != nil {
		return nil, errors.New("cannot read ACCESS_TOKEN_PRIVATE_KEY_FILE")
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("invalid Ed25519 ACCESS_TOKEN_PRIVATE_KEY_FILE")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	private, ok := parsed.(ed25519.PrivateKey)
	if err != nil || !ok {
		return nil, errors.New("invalid Ed25519 ACCESS_TOKEN_PRIVATE_KEY_FILE")
	}
	if !private.Public().(ed25519.PublicKey).Equal(tokens.verifyKey) {
		return nil, errors.New("access token Ed25519 keys do not match")
	}
	tokens.signKey, tokens.ttl = private, ttl
	return tokens, nil
}
