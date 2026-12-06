package auth

// oidc.go: login through an OIDC provider (any: Keycloak, Authentik, Google…): the authorization
// code flow with PKCE, state and nonce (docs/architecture.md §4.7). A user is found by (issuer,
// subject); the first login creates the user if the role from the provider's claim fits,
// otherwise 403. The role is recomputed at every login: a role removed at the provider closes
// login, and an open session no later than OIDCSessionMax after login (service.go).
//
// The provider is opened (discovery) at the first login, not at startup: an unreachable Keycloak
// must not keep the hub from coming up.
//
// The error pages are shown to people in the browser, so their texts stay Russian.

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// OIDCConfig holds the provider settings (OIDC_*).
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	// RedirectURL — CHESHIRE_PUBLIC_URL + /auth/oidc/callback.
	RedirectURL string
	Scopes      []string
	// RolesClaim is the dotted path to the role list (realm_access.roles for Keycloak).
	RolesClaim string
	AdminRole  string
	MemberRole string
	// HTTP is the client to the provider; nil means http.DefaultClient (tests pass their own).
	HTTP *http.Client
}

const (
	oidcCookie   = "cheshire_oidc"
	oidcStateTTL = 10 * time.Minute
	maxPending   = 64
)

// oidcLogin holds the provider and the logins in progress.
type oidcLogin struct {
	cfg OIDCConfig

	mu       sync.Mutex
	provider *oidc.Provider
	pending  map[string]pendingLogin
}

type pendingLogin struct {
	nonce, verifier, next string
	expires               time.Time
}

func newOIDCLogin(cfg OIDCConfig) *oidcLogin {
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{oidc.ScopeOpenID, "profile", "email"}
	}
	if !slices.Contains(cfg.Scopes, oidc.ScopeOpenID) {
		cfg.Scopes = append([]string{oidc.ScopeOpenID}, cfg.Scopes...)
	}
	return &oidcLogin{cfg: cfg, pending: map[string]pendingLogin{}}
}

func (o *oidcLogin) ctx(ctx context.Context) context.Context {
	if o.cfg.HTTP != nil {
		return oidc.ClientContext(ctx, o.cfg.HTTP)
	}
	return ctx
}

// open returns the provider (discovery once; a failure is retried at the next login).
func (o *oidcLogin) open(ctx context.Context) (*oidc.Provider, *oauth2.Config, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider == nil {
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		p, err := oidc.NewProvider(o.ctx(dctx), o.cfg.Issuer)
		if err != nil {
			return nil, nil, fmt.Errorf("OIDC discovery: %w", err)
		}
		o.provider = p
	}
	oc := &oauth2.Config{ClientID: o.cfg.ClientID, ClientSecret: o.cfg.ClientSecret, RedirectURL: o.cfg.RedirectURL,
		Endpoint: o.provider.Endpoint(), Scopes: o.cfg.Scopes}
	return o.provider, oc, nil
}

func (o *oidcLogin) put(state string, p pendingLogin, now time.Time) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	for k, v := range o.pending {
		if now.After(v.expires) {
			delete(o.pending, k)
		}
	}
	if len(o.pending) >= maxPending {
		return errors.New("too many pending logins")
	}
	o.pending[state] = p
	return nil
}

func (o *oidcLogin) take(state string, now time.Time) (pendingLogin, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	p, ok := o.pending[state]
	delete(o.pending, state)
	return p, ok && state != "" && now.Before(p.expires)
}

// safeNext is where to return after login: only an own path, not "//other.site".
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

func (s *Service) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	o := s.oidc
	_, oc, err := o.open(r.Context())
	if err != nil {
		s.log.Warn("auth: OIDC provider unavailable", "err", err)
		renderAuthError(w, http.StatusBadGateway, "Провайдер входа недоступен. Попробуйте позже.")
		return
	}
	state, nonce, verifier := randomToken(), randomToken(), oauth2.GenerateVerifier()
	now := s.now()
	if err := o.put(state, pendingLogin{nonce: nonce, verifier: verifier, next: safeNext(r.URL.Query().Get("next")),
		expires: now.Add(oidcStateTTL)}, now); err != nil {
		renderAuthError(w, http.StatusTooManyRequests, "Слишком много начатых входов. Подождите несколько минут.")
		return
	}
	// The cookie binds the callback to this browser: someone else's link with a code cannot sign
	// someone else's account in here.
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: state, Path: "/auth/oidc/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: secureRequest(r), MaxAge: int(oidcStateTTL / time.Second)})
	http.Redirect(w, r, oc.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
}

func (s *Service) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	c, err := r.Cookie(oidcCookie)
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: "", Path: "/auth/oidc/", HttpOnly: true, MaxAge: -1})
	if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		renderAuthError(w, http.StatusBadRequest, "Вход начат не в этом браузере или устарел. Начните заново.")
		return
	}
	p, ok := s.oidc.take(state, s.now())
	if !ok {
		renderAuthError(w, http.StatusBadRequest, "Вход устарел. Начните заново.")
		return
	}
	if e := q.Get("error"); e != "" {
		renderAuthError(w, http.StatusForbidden, "Провайдер отказал во входе.")
		return
	}
	a, err := s.oidcAccount(r.Context(), q.Get("code"), p)
	if err != nil {
		var denied errDenied
		if errors.As(err, &denied) {
			s.log.Info("auth: login refused", "method", "oidc", "reason", string(denied))
			renderAuthError(w, http.StatusForbidden, "Нет доступа: у этой учётки нет роли для хаба.")
			return
		}
		s.log.Warn("auth: OIDC login failed", "err", err)
		renderAuthError(w, http.StatusBadGateway, "Вход не удался. Попробуйте ещё раз.")
		return
	}
	if err := s.startSession(w, r, a, SessionOIDC); err != nil {
		renderAuthError(w, http.StatusInternalServerError, "Сессия не создана.")
		return
	}
	s.log.Info("auth: login", "method", "oidc", "user", a.Username)
	http.Redirect(w, r, p.next, http.StatusFound)
}

// errDenied: the provider knows the person, but they have no role for the hub (or are disabled).
type errDenied string

func (e errDenied) Error() string { return string(e) }

// oidcClaims is what the hub takes from the ID token.
type oidcClaims struct {
	Subject           string `json:"sub"`
	Email             string `json:"email"`
	PreferredUsername string `json:"preferred_username"`
	Name              string `json:"name"`
	Nonce             string `json:"nonce"`
}

// oidcAccount exchanges the code, checks the tokens and returns the hub user.
func (s *Service) oidcAccount(ctx context.Context, code string, p pendingLogin) (Account, error) {
	o := s.oidc
	provider, oc, err := o.open(ctx)
	if err != nil {
		return Account{}, err
	}
	octx := o.ctx(ctx)
	tok, err := oc.Exchange(octx, code, oauth2.VerifierOption(p.verifier))
	if err != nil {
		return Account{}, fmt.Errorf("code exchange: %w", err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return Account{}, errors.New("no id_token in the token response")
	}
	idt, err := provider.Verifier(&oidc.Config{ClientID: o.cfg.ClientID}).Verify(octx, raw)
	if err != nil {
		return Account{}, fmt.Errorf("id_token: %w", err)
	}
	var cl oidcClaims
	var all map[string]any
	if err := idt.Claims(&cl); err != nil {
		return Account{}, err
	}
	if err := idt.Claims(&all); err != nil {
		return Account{}, err
	}
	if subtle.ConstantTimeCompare([]byte(cl.Nonce), []byte(p.nonce)) != 1 {
		return Account{}, errors.New("id_token nonce mismatch")
	}
	roles := claimStrings(all, o.cfg.RolesClaim)
	// Keycloak puts realm_access.roles into the access token, and into the ID token only if a
	// mapper is configured so. The access token came over the back channel from the provider and
	// is verified with the same signature, so the roles can be taken from it as well.
	if len(roles) == 0 && o.cfg.RolesClaim != "" {
		if at, err := provider.Verifier(&oidc.Config{SkipClientIDCheck: true}).Verify(octx, tok.AccessToken); err == nil && at.Subject == idt.Subject {
			var ac map[string]any
			if at.Claims(&ac) == nil {
				roles = claimStrings(ac, o.cfg.RolesClaim)
			}
		}
	}
	role, ok := o.roleOf(roles)
	if !ok {
		return Account{}, errDenied("no matching role")
	}
	return s.oidcUser(ctx, idt.Issuer, idt.Subject, cl, role)
}

// roleOf maps the provider's roles to the hub role: administrator wins.
func (o *oidcLogin) roleOf(roles []string) (Role, bool) {
	switch {
	case o.cfg.AdminRole != "" && slices.Contains(roles, o.cfg.AdminRole):
		return RoleAdmin, true
	case o.cfg.MemberRole != "" && slices.Contains(roles, o.cfg.MemberRole):
		return RoleMember, true
	}
	return "", false
}

// oidcUser returns the user of the link, or a new one.
func (s *Service) oidcUser(ctx context.Context, issuer, subject string, cl oidcClaims, role Role) (Account, error) {
	id, err := s.b.Identities.IdentityByKey(ctx, issuer, subject)
	switch {
	case err == nil:
		a, err := s.b.Users.UserByID(ctx, id.UserID)
		if err != nil {
			return Account{}, err
		}
		if a.Disabled {
			return Account{}, errDenied("user disabled")
		}
		if a.Role != role {
			a.Role = role
			if err := s.b.Users.UpdateUser(ctx, a); err != nil {
				return Account{}, err
			}
		}
		if id.Email != cl.Email {
			id.Email = cl.Email
			_ = s.b.Identities.LinkIdentity(ctx, id)
		}
		return a, nil
	case !errors.Is(err, ErrNotFound):
		return Account{}, err
	}
	a, err := s.newOIDCUser(ctx, cl, role)
	if err != nil {
		return Account{}, err
	}
	if err := s.b.Identities.LinkIdentity(ctx, Identity{Issuer: issuer, Subject: subject, UserID: a.ID, Email: cl.Email, CreatedAt: s.now()}); err != nil {
		return Account{}, err
	}
	s.log.Info("auth: user created on first OIDC login", "user", a.Username, "role", string(role))
	return a, nil
}

// newOIDCUser takes the name from preferred_username, the email or the subject; a taken one gets a
// suffix. An existing user with the same name is not linked automatically: otherwise an account
// at the provider with someone else's name would get someone else's rights.
func (s *Service) newOIDCUser(ctx context.Context, cl oidcClaims, role Role) (Account, error) {
	base := strings.ToLower(strings.TrimSpace(cl.PreferredUsername))
	if base == "" {
		base, _, _ = strings.Cut(strings.ToLower(cl.Email), "@")
	}
	base = strings.Map(func(r rune) rune {
		if r == ' ' || r == ':' || r == '/' || r < 0x20 {
			return '-'
		}
		return r
	}, base)
	if base == "" {
		base = "oidc-" + strings.ToLower(cl.Subject)
	}
	if len(base) > 48 {
		base = base[:48]
	}
	for i := 1; i < 100; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		if _, err := s.b.Users.UserByName(ctx, name); errors.Is(err, ErrNotFound) {
			return s.createUser(ctx, Account{Username: name, DisplayName: cl.Name, Role: role}, "")
		} else if err != nil {
			return Account{}, err
		}
	}
	return Account{}, errors.New("no free username")
}

// claimStrings returns a list of strings at a dotted path (realm_access.roles); a string is a list of one.
func claimStrings(claims map[string]any, path string) []string {
	if path == "" {
		return nil
	}
	var cur any = claims
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[part]
	}
	switch v := cur.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

var authErrorTmpl = template.Must(template.New("err").Parse(`<!doctype html>
<html lang="ru"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Вход · Cheshire</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:32rem;margin:15vh auto;padding:0 1rem;color:#222}
a{color:#7a3fd1}</style></head>
<body><h1>Вход не удался</h1><p>{{.}}</p><p><a href="/">Вернуться на страницу входа</a></p></body></html>`))

// renderAuthError renders the login error page (the callback opens in the browser, not from the UI).
func renderAuthError(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = authErrorTmpl.Execute(w, text)
}
