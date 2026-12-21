package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"time"
)

const (
	consentTTL = 15 * time.Minute
	codeTTL    = 2 * time.Minute
	tokenTTL   = 30 * time.Minute
)

// Consent хранит запрос согласия до выбора блокнота.
type Consent struct {
	ID                 string               `json:"id"`
	Request            AuthorizationRequest `json:"-"`
	UserID, NotebookID int64                `json:"-"`
	ExpiresAt          time.Time            `json:"-"`
}

// ConsentView содержит поля, которые BFF показывает пользователю.
type ConsentView struct {
	ClientName   string `json:"client_name"`
	NotebookID   int64  `json:"notebook_id"`
	NotebookName string `json:"notebook_name"`
	CanEdit      bool   `json:"can_edit"`
	CanRun       bool   `json:"can_run"`
}

// Decision передаёт выбранные пользователем разрешения.
type Decision struct {
	Approve bool `json:"approve"`
	Edit    bool `json:"edit"`
	Run     bool `json:"run"`
}

// Grant содержит разрешения одной выдачи без секретов.
type Grant struct {
	ID         int64     `json:"id"`
	UserID     int64     `json:"-"`
	NotebookID int64     `json:"notebook_id"`
	ClientID   string    `json:"client_id"`
	Resource   string    `json:"-"`
	Scope      Scope     `json:"scope"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// TokenRequest — запрос обмена одноразового кода.
type TokenRequest struct {
	Code, ClientID, RedirectURI, Resource, Verifier string
}

// Token возвращается только при успешном обмене.
type Token struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
	Scope       string `json:"scope"`
	Grant       Grant  `json:"-"`
}

// Store задаёт операции с выдачами. FinishConsent и Exchange выполняются атомарно.
type Store interface {
	SaveConsent(context.Context, Consent) error
	GetConsent(context.Context, string, time.Time) (Consent, error)
	BindConsent(context.Context, string, int64, int64, time.Time) error
	FinishConsent(context.Context, Consent, Scope, []byte, time.Time, time.Time) error
	Exchange(context.Context, []byte, []byte, time.Time, time.Time, func(AuthorizationRequest) bool) (Grant, error)
	TokenGrant(context.Context, []byte, string, string, time.Time) (Grant, error)
	ListGrants(context.Context, int64, time.Time) ([]Grant, error)
	Revoke(context.Context, int64, int64) error
}

// LookupNotebook возвращает название и признак владения доступным блокнотом.
type LookupNotebook func(context.Context, int64, int64) (name string, owner bool, err error)

// Service проверяет запросы, выдаёт коды, обменивает их и отзывает доступ.
type Service struct {
	config Config
	store  Store
	lookup LookupNotebook
	now    func() time.Time
}

// NewService связывает профиль OAuth, хранилище и существующую проверку доступа.
func NewService(config Config, store Store, lookup LookupNotebook, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{config: config, store: store, lookup: lookup, now: now}
}

// Begin сохраняет проверенный запрос и выдаёт непрозрачный ID формы.
func (s *Service) Begin(ctx context.Context, values url.Values) (Consent, error) {
	req, err := s.config.ParseAuthorization(values)
	if err != nil {
		return Consent{}, err
	}
	c := Consent{ID: newSecret(), Request: req, ExpiresAt: s.now().Add(consentTTL)}
	if err := s.store.SaveConsent(ctx, c); err != nil {
		return Consent{}, err
	}
	return c, nil
}

// ConsentFor показывает блокнот и связывает форму с текущим пользователем.
func (s *Service) ConsentFor(ctx context.Context, id string, userID, notebookID int64) (ConsentView, error) {
	now := s.now()
	c, err := s.store.GetConsent(ctx, id, now)
	if err != nil {
		return ConsentView{}, err
	}
	if userID <= 0 || notebookID <= 0 || c.UserID != 0 && c.UserID != userID {
		return ConsentView{}, ErrAccessDenied
	}
	name, owner, err := s.lookup(ctx, notebookID, userID)
	if err != nil {
		return ConsentView{}, err
	}
	if err := s.store.BindConsent(ctx, id, userID, notebookID, now); err != nil {
		return ConsentView{}, err
	}
	return ConsentView{s.config.ClientName, notebookID, name, owner && c.Request.Scope&Edit != 0, owner && c.Request.Scope&Run != 0}, nil
}

// Decide завершает форму один раз и строит перенаправление на зарегистрированный callback.
func (s *Service) Decide(ctx context.Context, id string, userID, notebookID int64, decision Decision) (string, error) {
	now := s.now()
	c, err := s.store.GetConsent(ctx, id, now)
	if err != nil {
		return "", err
	}
	if c.UserID != userID || c.NotebookID != notebookID || userID <= 0 || notebookID <= 0 {
		return "", ErrAccessDenied
	}
	var scope Scope
	var raw string
	if decision.Approve {
		_, owner, lookupErr := s.lookup(ctx, notebookID, userID)
		if lookupErr != nil {
			return "", lookupErr
		}
		scope = Read
		if decision.Edit {
			scope |= Edit
		}
		if decision.Run {
			scope |= Run
		}
		if scope&c.Request.Scope != scope || !owner && scope != Read {
			return "", ErrAccessDenied
		}
		raw = newSecret()
	}
	target, err := url.Parse(c.Request.RedirectURI)
	if err != nil || c.Request.RedirectURI != s.config.RedirectURI || c.Request.ClientID != s.config.ClientID || c.Request.Resource != s.config.Resource() {
		return "", ErrInvalidRequest
	}
	if err := s.store.FinishConsent(ctx, c, scope, secretHash(raw), now, now.Add(codeTTL)); err != nil {
		return "", err
	}
	values := target.Query()
	values.Set("iss", s.config.Origin)
	values.Set("state", c.Request.State)
	if decision.Approve {
		values.Set("code", raw)
	} else {
		values.Set("error", "access_denied")
	}
	target.RawQuery = values.Encode()
	return target.String(), nil
}

// Exchange погашает код только после проверки всех связывающих параметров.
func (s *Service) Exchange(ctx context.Context, request TokenRequest) (Token, error) {
	if !validSecret(request.Code) || request.ClientID != s.config.ClientID || request.RedirectURI != s.config.RedirectURI ||
		request.Resource != "" && request.Resource != s.config.Resource() {
		return Token{}, ErrInvalidGrant
	}
	now := s.now()
	raw := newSecret()
	grant, err := s.store.Exchange(ctx, secretHash(request.Code), secretHash(raw), now, now.Add(tokenTTL), func(code AuthorizationRequest) bool {
		return code.ClientID == request.ClientID && code.RedirectURI == request.RedirectURI && code.Resource == s.config.Resource() && checkVerifier(request.Verifier, code.Challenge)
	})
	if err != nil {
		return Token{}, err
	}
	return Token{AccessToken: raw, TokenType: "Bearer", ExpiresIn: int64(tokenTTL / time.Second), Scope: grant.Scope.String(), Grant: grant}, nil
}

// Authenticate проверяет срок, клиента, ресурс и наличие действующей выдачи.
func (s *Service) Authenticate(ctx context.Context, raw string) (Grant, error) {
	if !validSecret(raw) {
		return Grant{}, ErrInvalidToken
	}
	return s.store.TokenGrant(ctx, secretHash(raw), s.config.ClientID, s.config.Resource(), s.now())
}

// ListGrants возвращает только активные выдачи пользователя.
func (s *Service) ListGrants(ctx context.Context, userID int64) ([]Grant, error) {
	return s.store.ListGrants(ctx, userID, s.now())
}

// Revoke отзывает выдачу пользователя вместе с кодом и токеном.
func (s *Service) Revoke(ctx context.Context, userID, grantID int64) error {
	return s.store.Revoke(ctx, userID, grantID)
}

func newSecret() string {
	var bytes [32]byte
	rand.Read(bytes[:])
	return base64.RawURLEncoding.EncodeToString(bytes[:])
}

func secretHash(secret string) []byte {
	hash := sha256.Sum256([]byte(secret))
	return hash[:]
}

func validSecret(s string) bool {
	if len(s) != 43 {
		return false
	}
	_, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil
}

// IsClientError сообщает, можно ли вернуть причину отказа внешнему клиенту.
func IsClientError(err error) bool {
	return errors.Is(err, ErrInvalidRequest) || errors.Is(err, ErrInvalidScope) || errors.Is(err, ErrInvalidGrant) ||
		errors.Is(err, ErrInvalidToken) || errors.Is(err, ErrAccessDenied) || errors.Is(err, ErrNotFound)
}
