package auth

// service.go: login to the hub UI with a storage (docs/architecture.md §4.6, §4.7): who is signed
// in (a browser session or an API token), the first administrator, password login and logout.
// Users, tokens and OIDC are in users.go, tokens_api.go, oidc.go.
//
// Modes (CHESHIRE_AUTH): required means /ui/api answers 401 without a login while the UI static
// files are served (they show the login page themselves); off means Open, as before users existed:
// for a trusted network and for migrating existing installations.
//
// With OIDC, password login and the setup token are off: the login page is one provider button,
// and the first administrator is the first person who signs in with the administrator role at the
// provider. The break-glass CHESHIRE_PASSWORD_LOGIN=true (environment only) brings the password
// back; `cheshire-hub user passwd` always works, since it writes to the database past the UI.
//
// Error texts in the API responses are shown verbatim in the web UI, so they stay Russian.

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/netx"
)

// Login modes.
const (
	ModeRequired = "required"
	ModeOff      = "off"
)

const (
	// SessionCookie is the browser session cookie.
	SessionCookie = "cheshire_session"
	// SessionTTL: a session lives this long after the last request.
	SessionTTL = 30 * 24 * time.Hour
	// OIDCSessionMax caps an OIDC session from the login, however much it is used. The hub sees
	// the provider's roles only at login: a removed role or a disabled account closes access no
	// later than this.
	OIDCSessionMax = 12 * time.Hour
	// touchEvery: the session expiry and the token's last use are written to the database no more often.
	touchEvery = time.Minute
)

// Config holds the login settings.
type Config struct {
	// Mode is ModeRequired or ModeOff.
	Mode string
	// OIDC is login through a provider; nil means password only.
	OIDC *OIDCConfig
	// PasswordLogin: password login even with OIDC (CHESHIRE_PASSWORD_LOGIN, break-glass); without
	// OIDC the password is always on.
	PasswordLogin bool
	// TrustedProxies are the reverse proxies whose X-Forwarded-For the login attempt limit trusts.
	// Empty means the client address comes only from the connection.
	TrustedProxies []netip.Prefix
	Log            *slog.Logger
}

// Service is the UI login.
type Service struct {
	b       Backend
	mode    string
	log     *slog.Logger
	now     func() time.Time
	limiter *limiter
	oidc    *oidcLogin
	proxies []netip.Prefix
	// password: password login and the setup token are on (no OIDC, or CHESHIRE_PASSWORD_LOGIN).
	password bool

	setupMu sync.Mutex
	// setupToken is the one-time token of the first administrator; "" when not needed.
	setupToken string
}

// NewService returns the login on top of b.
func NewService(b Backend, cfg Config) *Service {
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	mode := cfg.Mode
	if mode != ModeOff {
		mode = ModeRequired
	}
	s := &Service{b: b, mode: mode, log: log, now: time.Now, limiter: newLimiter(), proxies: cfg.TrustedProxies,
		password: cfg.OIDC == nil || cfg.PasswordLogin}
	if cfg.OIDC != nil {
		s.oidc = newOIDCLogin(*cfg.OIDC)
	}
	switch {
	case mode == ModeOff:
		log.Warn("web UI login is off (CHESHIRE_AUTH=off): everyone who reaches the hub's port is an admin")
	case cfg.OIDC != nil && cfg.PasswordLogin:
		log.Warn("password login is on next to OIDC (CHESHIRE_PASSWORD_LOGIN=true): a break-glass setting, remove it when done")
	}
	return s
}

// Mode returns the login mode.
func (s *Service) Mode() string { return s.mode }

// errNoPassword answers a password login when it is off.
// UI text: "password login is off: sign in through the provider".
const errNoPassword = "вход по паролю выключен: войдите через провайдера"

// Bootstrap handles the first start, when there are no users. With CHESHIRE_ADMIN_USER and
// CHESHIRE_ADMIN_PASSWORD the administrator is created at once; without them the hub writes a
// one-time setup token to the log, and the UI asks for it on the first login page. With OIDC and
// no break-glass password there is neither: signing in through the provider creates the first
// administrator.
func (s *Service) Bootstrap(ctx context.Context, adminUser, adminPassword string) error {
	n, err := s.b.Users.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		s.warnOrphanTokens(ctx)
		return nil
	}
	if s.mode != ModeOff && !s.password {
		if adminUser != "" || adminPassword != "" {
			s.log.Warn("auth: CHESHIRE_ADMIN_USER and CHESHIRE_ADMIN_PASSWORD are ignored: password login is off while OIDC " +
				"is configured (CHESHIRE_PASSWORD_LOGIN=true turns it back on)")
		}
		s.log.Info("auth: no users yet; the first user who signs in through the OIDC provider with OIDC_ADMIN_ROLE becomes the admin")
		return nil
	}
	if adminUser != "" || adminPassword != "" {
		if created, err := s.adminFromEnv(ctx, adminUser, adminPassword); err != nil || created {
			return err
		}
	}
	if s.mode == ModeOff {
		return nil
	}
	tok := randomToken()
	s.setupMu.Lock()
	s.setupToken = tok
	s.setupMu.Unlock()
	// The value in the log is deliberate (docs/architecture.md §4.7): otherwise the first
	// administrator cannot be created without access to the database. It works once and only while
	// there are no users.
	s.log.Warn("auth: no users yet; open the web UI and create the first admin with this setup token "+
		"(or set CHESHIRE_ADMIN_USER and CHESHIRE_ADMIN_PASSWORD)", "setup_token", tok)
	return nil
}

// adminFromEnv creates the first administrator from CHESHIRE_ADMIN_USER and
// CHESHIRE_ADMIN_PASSWORD. An incomplete or weak pair is no reason to crash: under restart:
// unless-stopped that is an endless restart loop (the password in .env.example is empty). The hub
// says what is wrong and takes the setup token path, as with no variables at all (created = false).
func (s *Service) adminFromEnv(ctx context.Context, user, pw string) (created bool, err error) {
	var problem error
	switch {
	case user == "" || pw == "":
		problem = errors.New("CHESHIRE_ADMIN_USER and CHESHIRE_ADMIN_PASSWORD are needed together")
	default:
		problem = CheckPasswordPolicy(pw)
	}
	if problem != nil {
		s.log.Warn("auth: no first admin from the environment, falling back to a setup token", "err", problem.Error())
		return false, nil
	}
	if _, err := s.createUser(ctx, Account{Username: user, Role: RoleAdmin}, pw); err != nil {
		return false, err
	}
	s.setupMu.Lock()
	s.setupToken = ""
	s.setupMu.Unlock()
	s.log.Info("auth: first admin created from CHESHIRE_ADMIN_USER", "user", user)
	return true, nil
}

// needsSetup reports that there are no users and a setup token was issued (password login only).
func (s *Service) needsSetup() bool {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return s.setupToken != ""
}

// createUser creates a new user with a password (pw "" means no password).
func (s *Service) createUser(ctx context.Context, a Account, pw string) (Account, error) {
	if pw != "" {
		if err := CheckPasswordPolicy(pw); err != nil {
			return Account{}, err
		}
		h, err := HashPassword(pw)
		if err != nil {
			return Account{}, err
		}
		a.PasswordHash = h
	}
	a.ID = newID()
	now := s.now().UTC()
	a.CreatedAt, a.UpdatedAt = now, now
	if err := s.b.Users.CreateUser(ctx, a); err != nil {
		return Account{}, err
	}
	return s.b.Users.UserByID(ctx, a.ID)
}

// Protect guards /ui/api: no user means 401. The UI static files and /ui/api/auth/* (main mounts
// them separately) pass through: the login page must open. In off mode, Open.
func (s *Service) Protect(next http.Handler) http.Handler {
	if s.mode == ModeOff {
		return Open(next)
	}
	return s.Identify(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := UserFrom(r.Context()); !ok && strings.HasPrefix(r.URL.Path, "/ui/api/") && !publicAPI(r.URL.Path) {
			httpjson.Error(w, http.StatusUnauthorized, "нужно войти") // "login required"
			return
		}
		next.ServeHTTP(w, r)
	}))
}

// publicAPI is what answers without a login.
func publicAPI(path string) bool {
	switch path {
	case "/ui/api/auth/login", "/ui/api/auth/logout", "/ui/api/auth/me", "/ui/api/auth/setup":
		return true
	}
	return false
}

// Identify puts the request's user (API token or session) into ctx, if there is one; without a
// login the request goes on without a user. In off mode, Open.
func (s *Service) Identify(next http.Handler) http.Handler {
	if s.mode == ModeOff {
		return Open(next)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, ok := s.userOf(r); ok {
			r = r.WithContext(WithUser(r.Context(), u))
		}
		next.ServeHTTP(w, r)
	})
}

// userOf returns the user by the Authorization header or the session cookie.
func (s *Service) userOf(r *http.Request) (User, bool) {
	if tok := bearer(r.Header.Get("Authorization")); tok != "" {
		u, err := s.TokenUser(r.Context(), tok)
		return u, err == nil
	}
	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		return User{}, false
	}
	a, err := s.sessionAccount(r.Context(), c.Value)
	if err != nil {
		return User{}, false
	}
	return userOf(a), true
}

// TokenUser returns the owner of an API token "chs_…", for /ui/api and HubService. A disabled user
// and an expired token give ErrNotFound.
func (s *Service) TokenUser(ctx context.Context, token string) (User, error) {
	if s.mode == ModeOff {
		return User{Role: RoleAdmin, Open: true}, nil
	}
	if !strings.HasPrefix(token, APITokenPrefix) {
		return User{}, ErrNotFound
	}
	t, err := s.b.APITokens.APITokenByHash(ctx, HashToken(token))
	if err != nil {
		return User{}, err
	}
	now := s.now()
	a, ok := s.tokenOwner(ctx, t, now)
	if !ok {
		return User{}, ErrNotFound
	}
	if now.Sub(t.LastUsedAt) >= touchEvery {
		if err := s.b.APITokens.TouchAPIToken(ctx, t.ID, now); err != nil {
			s.log.Warn("auth: token use not recorded", "err", err)
		}
	}
	return userOf(a), nil
}

// tokenOwner returns the owner of token t if the token is still valid: not expired, the owner
// exists and is not disabled, and without password login (OIDC as the only login) the owner is
// linked to the provider. Otherwise a local user with a password would live on tokens after
// password login was switched off.
func (s *Service) tokenOwner(ctx context.Context, t APIToken, now time.Time) (Account, bool) {
	if !t.ExpiresAt.IsZero() && now.After(t.ExpiresAt) {
		return Account{}, false
	}
	a, err := s.b.Users.UserByID(ctx, t.UserID)
	if err != nil || a.Disabled {
		return Account{}, false
	}
	return a, s.password || s.hasIdentity(ctx, a.ID)
}

// hasIdentity reports whether the user is linked to the OIDC provider; a database error means no.
func (s *Service) hasIdentity(ctx context.Context, userID string) bool {
	ids, err := s.b.Identities.ListIdentities(ctx, userID)
	return err == nil && len(ids) > 0
}

// warnOrphanTokens: with login only through the provider, which users without a link to it have
// API tokens. Those tokens no longer let anyone in (TokenUser); the log says so at startup, not
// when an integration silently stops working.
func (s *Service) warnOrphanTokens(ctx context.Context) {
	if s.mode == ModeOff || s.password {
		return
	}
	users, err := s.b.Users.ListUsers(ctx)
	if err != nil {
		return
	}
	for _, a := range users {
		if a.Disabled || s.hasIdentity(ctx, a.ID) {
			continue
		}
		if list, err := s.b.APITokens.ListAPITokens(ctx, a.ID); err == nil && len(list) > 0 {
			s.log.Warn("auth: API tokens of a user without an OIDC login are refused while password login is off; "+
				"reissue them under a user who signs in through the provider (or set CHESHIRE_PASSWORD_LOGIN=true)",
				"user", a.Username, "tokens", len(list))
		}
	}
}

// sessionAccount returns the user of the session with cookie value; an expired session is deleted.
func (s *Service) sessionAccount(ctx context.Context, value string) (Account, error) {
	h := HashToken(value)
	sess, err := s.b.Sessions.SessionByHash(ctx, h)
	if err != nil {
		return Account{}, err
	}
	now := s.now()
	// A password session opened before the password was switched off (OIDC appeared) is not valid:
	// otherwise the switched-off login would live another SessionTTL after the last request.
	stale := sess.Method != SessionOIDC && !s.password
	if limit, ok := sessionCap(sess); stale || now.After(sess.ExpiresAt) || ok && now.After(limit) {
		_ = s.b.Sessions.DeleteSession(ctx, h)
		return Account{}, ErrNotFound
	}
	a, err := s.b.Users.UserByID(ctx, sess.UserID)
	if err != nil || a.Disabled {
		_ = s.b.Sessions.DeleteSession(ctx, h)
		return Account{}, ErrNotFound
	}
	if now.Sub(sess.LastSeenAt) >= touchEvery {
		if err := s.b.Sessions.TouchSession(ctx, h, now, sessionExpiry(sess, now)); err != nil {
			s.log.Warn("auth: session not extended", "err", err)
		}
	}
	return a, nil
}

// sessionCap is when a session ends however it is used: for OIDC, OIDCSessionMax from the login;
// a password session has no cap (ok = false, only the sliding SessionTTL).
func sessionCap(sess Session) (limit time.Time, ok bool) {
	if sess.Method == SessionOIDC {
		return sess.CreatedAt.Add(OIDCSessionMax), true
	}
	return time.Time{}, false
}

// sessionExpiry is the new expiry of a session in use: sliding, but not past the cap.
func sessionExpiry(sess Session, now time.Time) time.Time {
	exp := now.Add(SessionTTL)
	if limit, ok := sessionCap(sess); ok && limit.Before(exp) {
		return limit
	}
	return exp
}

// startSession starts a new user session with its cookie; method is SessionPassword or SessionOIDC.
func (s *Service) startSession(w http.ResponseWriter, r *http.Request, a Account, method string) error {
	value := randomToken()
	now := s.now()
	ua := r.UserAgent()
	if len(ua) > 200 {
		ua = ua[:200]
	}
	if n, err := s.b.Sessions.DeleteExpiredSessions(r.Context(), now); err == nil && n > 0 {
		s.log.Debug("auth: expired sessions removed", "count", n)
	}
	sess := Session{IDHash: HashToken(value), UserID: a.ID, CreatedAt: now, LastSeenAt: now, UserAgent: ua, Method: method}
	sess.ExpiresAt = sessionExpiry(sess, now)
	if err := s.b.Sessions.CreateSession(r.Context(), sess); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: value, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: secureRequest(r), MaxAge: int(sess.ExpiresAt.Sub(now) / time.Second)})
	return nil
}

// secureRequest reports that the request came over TLS (directly or through a proxy): cookies get Secure.
func secureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// clientAddr is the client address for the attempt limit (netx.ClientAddr: X-Forwarded-For only
// from trusted proxies).
func clientAddr(r *http.Request, proxies []netip.Prefix) string {
	return netx.ClientAddr(r.RemoteAddr, r.Header.Values("X-Forwarded-For"), proxies)
}

// TrustedProxies are the reverse proxies whose X-Forwarded-For the limits trust (station pairing too).
func (s *Service) TrustedProxies() []netip.Prefix { return s.proxies }

// Admin lets only administrators through (in off mode, everyone): for routes main mounts itself
// (/spotify/login).
func (s *Service) Admin(next http.Handler) http.Handler { return s.Identify(Require(RoleAdmin, next)) }

// Mount mounts the login and user routes. guard protects POST from other sites (httpjson.Guard):
// the auth package does not know the hub.
func (s *Service) Mount(mux *http.ServeMux, guard func(http.Handler) http.Handler) {
	api := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, guard(s.Identify(h)))
	}
	admin := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, guard(s.Admin(h)))
	}
	member := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, guard(s.Identify(Require(RoleMember, h))))
	}
	api("GET /ui/api/auth/me", s.handleMe)
	api("POST /ui/api/auth/login", s.handleLogin)
	api("POST /ui/api/auth/logout", s.handleLogout)
	api("POST /ui/api/auth/setup", s.handleSetup)
	member("POST /ui/api/auth/password", s.handlePassword)
	member("GET /ui/api/auth/tokens", s.handleTokens)
	member("POST /ui/api/auth/tokens/create", s.handleTokenCreate)
	member("POST /ui/api/auth/tokens/delete", s.handleTokenDelete)
	admin("GET /ui/api/users", s.handleUsers)
	admin("POST /ui/api/users/save", s.handleUserSave)
	admin("POST /ui/api/users/delete", s.handleUserDelete)
	if s.oidc != nil {
		mux.HandleFunc("GET /auth/oidc/login", s.handleOIDCLogin)
		mux.HandleFunc("GET /auth/oidc/callback", s.handleOIDCCallback)
	}
}

// meResponse — GET /ui/api/auth/me.
type meResponse struct {
	// User is the login name; "" means not signed in (or login is off).
	User        string `json:"user"`
	ID          string `json:"id,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Role        Role   `json:"role,omitempty"`
	PersonID    string `json:"person_id,omitempty"`
	// Auth is the mode: required or off.
	Auth string `json:"auth"`
	// OIDC: there is login through a provider; Setup: no users, a first administrator is needed.
	OIDC  bool `json:"oidc"`
	Setup bool `json:"setup"`
	// PasswordLogin: password login is on (without OIDC or with CHESHIRE_PASSWORD_LOGIN).
	PasswordLogin bool `json:"password_login"`
	// Password: the user has a password (and can change it).
	Password bool `json:"password"`
}

func (s *Service) me(ctx context.Context, u User, ok bool) meResponse {
	out := meResponse{Auth: s.mode, OIDC: s.oidc != nil, Setup: s.needsSetup(), PasswordLogin: s.password}
	if !ok {
		return out
	}
	out.Role, out.PersonID, out.DisplayName = u.Role, u.PersonID, u.Name
	if u.Open {
		return out
	}
	out.ID = u.ID
	if a, err := s.b.Users.UserByID(ctx, u.ID); err == nil {
		out.User, out.Password = a.Username, a.PasswordHash != ""
	}
	return out
}

func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	u, ok := UserFrom(r.Context())
	httpjson.Write(w, http.StatusOK, s.me(r.Context(), u, ok))
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.mode == ModeOff {
		httpjson.Error(w, http.StatusConflict, "вход выключен (CHESHIRE_AUTH=off)")
		return
	}
	if !s.password {
		httpjson.Error(w, http.StatusForbidden, errNoPassword)
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	name := strings.ToLower(strings.TrimSpace(req.Username))
	now := s.now()
	nameKey, addrKey := "user:"+name, "addr:"+clientAddr(r, s.proxies)
	if !s.limiter.allowed(now, nameKey, addrKey) {
		w.Header().Set("Retry-After", "60")
		httpjson.Error(w, http.StatusTooManyRequests, "слишком много попыток: подождите минуту")
		return
	}
	a, err := s.b.Users.UserByName(r.Context(), name)
	hash := dummyHash
	if err == nil && a.PasswordHash != "" {
		hash = a.PasswordHash
	}
	// The password is checked for a non-existent name too: the response time does not reveal whether it exists.
	okPW := CheckPassword(hash, req.Password)
	if err != nil && !errors.Is(err, ErrNotFound) {
		httpjson.Error(w, http.StatusInternalServerError, "база недоступна")
		return
	}
	if err != nil || a.PasswordHash == "" || !okPW || a.Disabled {
		s.limiter.fail(now, nameKey, addrKey)
		s.log.Info("auth: login failed", "method", "password", "user", name)
		httpjson.Error(w, http.StatusUnauthorized, "неверное имя или пароль")
		return
	}
	s.limiter.reset(nameKey)
	if err := s.startSession(w, r, a, SessionPassword); err != nil {
		httpjson.Error(w, http.StatusInternalServerError, "сессия не создана")
		return
	}
	s.log.Info("auth: login", "method", "password", "user", a.Username)
	httpjson.Write(w, http.StatusOK, s.me(r.Context(), userOf(a), true))
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
		_ = s.b.Sessions.DeleteSession(r.Context(), HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: secureRequest(r), MaxAge: -1})
	httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleSetup creates the first administrator with the setup token from the log.
func (s *Service) handleSetup(w http.ResponseWriter, r *http.Request) {
	if !s.password {
		httpjson.Error(w, http.StatusForbidden, "первого администратора заводит вход через провайдера: setup-токена нет")
		return
	}
	var req struct {
		Token       string `json:"token"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	a, status, msg := s.setupAdmin(r.Context(), req.Token, req.Username, req.DisplayName, req.Password)
	if status != 0 {
		httpjson.Error(w, status, msg)
		return
	}
	s.log.Info("auth: first admin created in the web UI", "user", a.Username)
	if err := s.startSession(w, r, a, SessionPassword); err != nil {
		httpjson.Error(w, http.StatusInternalServerError, "сессия не создана")
		return
	}
	httpjson.Write(w, http.StatusOK, s.me(r.Context(), userOf(a), true))
}

// setupAdmin creates the first administrator under the setup token lock; status ≠ 0 is a refusal.
func (s *Service) setupAdmin(ctx context.Context, token, username, display, pw string) (Account, int, string) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.setupToken == "" {
		return Account{}, http.StatusConflict, "первый администратор уже создан"
	}
	now := s.now()
	if !s.limiter.allowed(now, "setup") {
		return Account{}, http.StatusTooManyRequests, "слишком много попыток: подождите минуту"
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(token)), []byte(s.setupToken)) != 1 {
		s.limiter.fail(now, "setup")
		return Account{}, http.StatusForbidden, "неверный setup-токен: он в логе хаба"
	}
	if n, err := s.b.Users.CountUsers(ctx); err != nil || n > 0 {
		s.setupToken = ""
		return Account{}, http.StatusConflict, "первый администратор уже создан"
	}
	if strings.TrimSpace(username) == "" {
		return Account{}, http.StatusBadRequest, "нужно имя"
	}
	if err := CheckPasswordPolicy(pw); err != nil {
		return Account{}, http.StatusBadRequest, err.Error()
	}
	a, err := s.createUser(ctx, Account{Username: username, DisplayName: strings.TrimSpace(display), Role: RoleAdmin}, pw)
	if err != nil {
		return Account{}, http.StatusBadRequest, err.Error()
	}
	s.setupToken = ""
	return a, 0, ""
}

// handlePassword changes one's own password; the user's other sessions are closed.
func (s *Service) handlePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	u, _ := UserFrom(r.Context())
	if u.Open {
		httpjson.Error(w, http.StatusConflict, "вход выключен (CHESHIRE_AUTH=off)")
		return
	}
	if !s.password {
		httpjson.Error(w, http.StatusForbidden, errNoPassword)
		return
	}
	a, err := s.b.Users.UserByID(r.Context(), u.ID)
	if err != nil {
		httpjson.Error(w, http.StatusNotFound, "нет такого пользователя")
		return
	}
	now := s.now()
	key := "user:" + a.Username
	if !s.limiter.allowed(now, key) {
		httpjson.Error(w, http.StatusTooManyRequests, "слишком много попыток: подождите минуту")
		return
	}
	if a.PasswordHash != "" && !CheckPassword(a.PasswordHash, req.Current) {
		s.limiter.fail(now, key)
		httpjson.Error(w, http.StatusForbidden, "текущий пароль не подходит")
		return
	}
	if err := CheckPasswordPolicy(req.New); err != nil {
		httpjson.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if a.PasswordHash, err = HashPassword(req.New); err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.b.Users.UpdateUser(r.Context(), a); err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.b.Sessions.DeleteUserSessions(r.Context(), a.ID)
	if err := s.startSession(w, r, a, SessionPassword); err != nil {
		httpjson.Error(w, http.StatusInternalServerError, "сессия не создана")
		return
	}
	s.log.Info("auth: password changed", "user", a.Username)
	httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
}

// maxBody caps the request body of the login and users API.
const maxBody = 16 << 10
