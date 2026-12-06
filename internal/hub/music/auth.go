// auth.go — linking Spotify accounts: the OAuth login (golang.org/x/oauth2, spotify.OAuthConfig),
// the refresh token in musicaccounts.AccountStore (the hub's store or, without one,
// SPOTIFY_DATA_DIR/accounts.json); the hub picks it up without a restart. The callback is
// <CHESHIRE_PUBLIC_URL>/spotify/callback: this address is in the Spotify app's Redirect URIs.
//
// Linking starts in two ways: POST /ui/api/spotify/link (uiapi.go: the integrations and People
// pages, with roles and a person) and the old GET /spotify/login (admin only: relink the default
// account). Both issue a state: a random value that lives on the hub for ten minutes, is good once
// and remembers what the linking was started for: which account, which person, who started it.
// Without a state any GET /spotify/callback?code=x from the LAN reached the exchange, and a failed
// exchange wrote an empty token over a working one. A failure touches nothing and is shown on the
// result page. The result page and the link errors are what the user reads, so they stay in Russian.
package music

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/spotify"
	"golang.org/x/oauth2"
)

// CallbackPath — the callback path from the hub's public address (CHESHIRE_PUBLIC_URL).
const CallbackPath = "/spotify/callback"

// Auth — linking accounts.
type Auth struct {
	dataDir  string // /data/cheshire/spotify (PVC): Soloist's working files
	accounts *Accounts

	// Guard — who may start linking through /spotify/login: main puts the UI login with the admin
	// role here; nil means open. The callback is not closed: the state protects it.
	Guard func(http.Handler) http.Handler

	// oauth — the Spotify app and the redirect URI; meURL and http — the profile and the client to
	// Spotify (also for the code exchange); fields for the tests.
	oauth *oauth2.Config
	meURL string
	http  *http.Client

	mu sync.Mutex
	// states — issued states → what the linking is for and until when.
	states map[string]pendingLink
}

// linkRequest — what is being linked: a new account (AccountID empty) or an existing one again, to
// which person, and whether to make it the default. Admin — an admin started it; a member links only
// themselves (uiapi.go checks this before begin, the callback once more, by the profile).
type linkRequest struct {
	AccountID   string
	PersonID    string
	MakeDefault bool
	Admin       bool
}

type pendingLink struct {
	linkRequest
	exp time.Time
}

const (
	stateTTL  = 10 * time.Minute
	maxStates = 32 // open logins: more means someone is hammering /spotify/login
)

// NewAuthWith — linking with accounts in store; store nil means a file in dataDir. publicURL is
// CHESHIRE_PUBLIC_URL, the callback is it + CallbackPath; empty means linked accounts work (a token
// refresh needs no callback), and a new link answers ErrNoPublicURL. nil if Spotify is not
// configured (no client id/secret).
func NewAuthWith(clientID, clientSecret, publicURL, dataDir string, store musicaccounts.AccountStore) *Auth {
	if clientID == "" || clientSecret == "" || dataDir == "" {
		return nil
	}
	if store == nil {
		store = musicaccounts.FileAccounts{Dir: dataDir}
	}
	_ = os.MkdirAll(dataDir, 0o700)
	redirect := ""
	if publicURL = strings.TrimRight(publicURL, "/"); publicURL != "" {
		redirect = publicURL + CallbackPath
	}
	conf := spotify.OAuthConfig(clientID, clientSecret, redirect)
	newAPI := func(tok string, rotated func(string)) WebAPI { return spotify.New(conf, tok, nil, rotated) }
	accounts, err := NewAccounts(store, newAPI)
	if err != nil {
		// A broken file or database: no accounts, as "not linked". Before, a broken tokens.json meant
		// the same thing.
		accounts = &Accounts{store: store, newAPI: newAPI, now: time.Now, clients: map[string]cachedAPI{}}
	}
	return &Auth{
		dataDir:  dataDir,
		accounts: accounts,
		oauth:    conf,
		meURL:    "https://api.spotify.com/v1/me",
		http:     &http.Client{Timeout: 15 * time.Second},
		states:   map[string]pendingLink{},
	}
}

// ErrNoPublicURL — linking cannot start: the callback needs the hub's public address.
var ErrNoPublicURL = errors.New("привязка Spotify недоступна: не задан CHESHIRE_PUBLIC_URL (адрес колбэка)")

// RedirectURI — the callback address: the same one must go into the Spotify app's Redirect URIs;
// "" if CHESHIRE_PUBLIC_URL is not set.
func (a *Auth) RedirectURI() string { return a.oauth.RedirectURL }

// DataDir — the PVC directory: Soloist's sessions live there too.
func (a *Auth) DataDir() string { return a.dataDir }

// Accounts — the linked accounts; nil for unconfigured linking.
func (a *Auth) Accounts() *Accounts {
	if a == nil {
		return nil
	}
	return a.accounts
}

// Mount — /spotify/login and /spotify/callback. Accounts are under /ui/api/spotify/* (uiapi.go).
func (a *Auth) Mount(mux *http.ServeMux) {
	if a == nil {
		return
	}
	var login http.Handler = http.HandlerFunc(a.handleLogin)
	if a.Guard != nil {
		login = a.Guard(login)
	}
	mux.Handle("GET /spotify/login", login)
	mux.HandleFunc("GET "+CallbackPath, a.handleCallback)
}

// begin — a state for linking req and the address of Spotify's login page. show_dialog: a browser
// already logged in to Spotify would otherwise silently give the same account, and linking a second
// one would be impossible.
func (a *Auth) begin(req linkRequest, now time.Time) (string, error) {
	if a.oauth.RedirectURL == "" {
		return "", ErrNoPublicURL
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	state := hex.EncodeToString(b[:])
	a.mu.Lock()
	defer a.mu.Unlock()
	for s, p := range a.states {
		if now.After(p.exp) {
			delete(a.states, s)
		}
	}
	if len(a.states) >= maxStates {
		return "", errTooManyLogins
	}
	a.states[state] = pendingLink{linkRequest: req, exp: now.Add(stateTTL)}
	return a.oauth.AuthCodeURL(state, oauth2.SetAuthURLParam("show_dialog", "true")), nil
}

var errTooManyLogins = errors.New("слишком много незаконченных привязок: подождите десять минут")

// beginStatus — the response code for a begin refusal: no address gives 409 (configuration), otherwise 429.
func beginStatus(err error) int {
	if errors.Is(err, ErrNoPublicURL) {
		return http.StatusConflict
	}
	return http.StatusTooManyRequests
}

// takeState — the state was issued and has not expired; it is not good a second time.
func (a *Auth) takeState(state string, now time.Time) (linkRequest, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.states[state]
	delete(a.states, state)
	if !ok || state == "" || now.After(p.exp) {
		return linkRequest{}, false
	}
	return p.linkRequest, true
}

// handleLogin — the old admin login: relink the default account (or the first one). Another site
// cannot start linking by navigation: its Sec-Fetch-Site is cross-site.
func (a *Auth) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		renderResult(w, http.StatusForbidden, resultView{Error: "Привязку можно начать только со страницы хаба."})
		return
	}
	req := linkRequest{Admin: true, MakeDefault: true}
	if def, ok := a.accounts.Default(); ok {
		req.AccountID = def.ID
	}
	to, err := a.begin(req, time.Now())
	if err != nil {
		http.Error(w, err.Error(), beginStatus(err))
		return
	}
	http.Redirect(w, r, to, http.StatusFound)
}

func (a *Auth) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req, ok := a.takeState(q.Get("state"), time.Now())
	if !ok {
		renderResult(w, http.StatusBadRequest, resultView{Error: "Ссылка устарела или пришла не отсюда: начните привязку заново."})
		return
	}
	if e := q.Get("error"); e != "" {
		renderResult(w, http.StatusBadRequest, resultView{Error: "Spotify отказал: " + e})
		return
	}
	code := q.Get("code")
	if code == "" {
		renderResult(w, http.StatusBadRequest, resultView{Error: "Spotify не прислал код авторизации."})
		return
	}
	refresh, access, err := a.exchange(r.Context(), code)
	var p spotify.Profile
	if err == nil {
		p, err = a.profile(r.Context(), access)
	}
	var acc musicaccounts.Account
	if err == nil {
		acc, err = a.link(req, p, refresh)
	}
	if err != nil {
		renderResult(w, http.StatusBadGateway, resultView{Error: "Привязка не удалась: " + err.Error() + ". Прежние привязки не тронуты."})
		return
	}
	renderResult(w, http.StatusOK, resultView{Account: acc.Label(), Default: acc.Default, Device: acc.DeviceName})
}

// link — records linking req of Spotify account p with token refresh. Rules:
//   - an existing account can be relinked only with the same Spotify account (if its id is already
//     known): otherwise someone else's login would quietly swap the person's music;
//   - a new account that is already linked is not duplicated: the token is updated, and the person
//     is assigned only if the account is linked to nobody or to them already;
//   - the first account is the default.
func (a *Auth) link(req linkRequest, p spotify.Profile, refresh string) (musicaccounts.Account, error) {
	if p.ID == "" {
		return musicaccounts.Account{}, errors.New("Spotify не назвал аккаунт")
	}
	var out musicaccounts.Account
	now := a.accounts.now()
	err := a.accounts.update(func(list []musicaccounts.Account) ([]musicaccounts.Account, error) {
		i, err := linkTarget(list, req, p)
		if err != nil {
			return nil, err
		}
		if i < 0 {
			list = append(list, musicaccounts.Account{ID: newAccountID(), CreatedAt: now})
			i = len(list) - 1
		}
		if err := assignPerson(list, i, req.PersonID); err != nil {
			return nil, err
		}
		setLinked(list, i, req, p, refresh, now)
		out = list[i]
		return list, nil
	})
	if err != nil {
		return musicaccounts.Account{}, err
	}
	if acc, ok := a.accounts.Get(out.ID); ok {
		out = acc // normalize may have made it the default account (the first one)
	}
	return out, nil
}

// linkTarget — the index of the account being linked; -1 means a new account.
func linkTarget(list []musicaccounts.Account, req linkRequest, p spotify.Profile) (int, error) {
	if req.AccountID != "" {
		return relinkTarget(list, req.AccountID, p)
	}
	i := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.SpotifyUserID == p.ID })
	if i < 0 {
		return -1, nil
	}
	if req.PersonID != "" && list[i].PersonID != "" && list[i].PersonID != req.PersonID {
		return 0, fmt.Errorf("аккаунт Spotify %s уже привязан к другому человеку", p.ID)
	}
	if !req.Admin && list[i].PersonID != req.PersonID {
		return 0, fmt.Errorf("аккаунт Spotify %s уже привязан в хабе: его переназначает администратор", p.ID)
	}
	return i, nil
}

// relinkTarget — the index of existing account id, if it can be relinked with Spotify account p.
func relinkTarget(list []musicaccounts.Account, id string, p spotify.Profile) (int, error) {
	i := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.ID == id })
	if i < 0 {
		return 0, errNoAccount
	}
	if list[i].SpotifyUserID != "" && list[i].SpotifyUserID != p.ID {
		return 0, fmt.Errorf("вы вошли в другой аккаунт Spotify (%s), а привязывали «%s»", p.ID, list[i].Label())
	}
	if j := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.SpotifyUserID == p.ID }); j >= 0 && j != i {
		return 0, fmt.Errorf("аккаунт Spotify %s уже привязан как «%s»", p.ID, list[j].Label())
	}
	return i, nil
}

// assignPerson assigns account i to person person (empty — no change) if they have no other account.
func assignPerson(list []musicaccounts.Account, i int, person string) error {
	if person == "" || list[i].PersonID == person {
		return nil
	}
	if j := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.PersonID == person }); j >= 0 && j != i {
		return fmt.Errorf("у этого человека уже есть аккаунт Spotify «%s»: сначала отвяжите его", list[j].Label())
	}
	list[i].PersonID = person
	return nil
}

// setLinked writes login p into account i: the token, name, device and, at the admin's request,
// "default".
func setLinked(list []musicaccounts.Account, i int, req linkRequest, p spotify.Profile, refresh string, now time.Time) {
	list[i].SpotifyUserID, list[i].RefreshToken, list[i].UpdatedAt = p.ID, refresh, now
	if p.DisplayName != "" {
		list[i].DisplayName = p.DisplayName
	}
	if list[i].DeviceName == "" && list[i].ID != musicaccounts.LegacyAccountID {
		list[i].DeviceName = uniqueDeviceName(list, list[i].Label())
	}
	if req.MakeDefault && req.Admin {
		for j := range list {
			list[j].Default = j == i
		}
	}
}

// exchange — the authorization code → refresh and access tokens.
func (a *Auth) exchange(ctx context.Context, code string) (refresh, access string, err error) {
	tok, err := a.oauth.Exchange(spotify.WithHTTP(ctx, a.http), code)
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		// The response body is not needed on the result page: the code is enough.
		return "", "", fmt.Errorf("token endpoint: http %d", re.Response.StatusCode)
	}
	if err != nil {
		return "", "", err
	}
	if tok.RefreshToken == "" {
		return "", "", errors.New("token endpoint returned no refresh_token")
	}
	return tok.RefreshToken, tok.AccessToken, nil
}

// profile — who logged in: /v1/me with a fresh access token.
func (a *Auth) profile(ctx context.Context, access string) (spotify.Profile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.meURL, nil)
	if err != nil {
		return spotify.Profile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := a.http.Do(req)
	if err != nil {
		return spotify.Profile{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return spotify.Profile{}, fmt.Errorf("profile: http %d", resp.StatusCode)
	}
	var p spotify.Profile
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&p)
	return p, err
}

//go:embed auth.html
var resultHTML string

var resultTmpl = template.Must(template.New("result").Parse(resultHTML))

// resultView — the linking's result: an error or whose account was linked.
type resultView struct {
	Error   string
	Account string
	Default bool
	Device  string
}

// renderResult — the linking result page; html/template escapes the text.
func renderResult(w http.ResponseWriter, status int, v resultView) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = resultTmpl.Execute(w, v)
}
