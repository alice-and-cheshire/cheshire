// uiapi.go — Spotify accounts in the UI (docs/ui-api.md): the list, linking, the person, "default",
// unlinking and pairing the personal device. Roles: an admin can do everything; a member sees and
// touches only their person's account (the user is linked to a person): link their own, relink it,
// connect the speakers and unlink. Assigning an account to another person or making it the default
// is for the admin only. Error texts are Russian: the UI shows them verbatim.
package music

import (
	"errors"
	"net/http"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
)

// uiAccount — an account on the Spotify page and in People; no tokens go out.
type uiAccount struct {
	ID            string     `json:"id"`
	DisplayName   string     `json:"display_name,omitempty"`
	SpotifyUserID string     `json:"spotify_user_id,omitempty"`
	Label         string     `json:"label"`
	PersonID      string     `json:"person_id,omitempty"`
	PersonName    string     `json:"person_name,omitempty"`
	Default       bool       `json:"default"`
	TokenOK       bool       `json:"token_ok"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty"`
	// Device — the personal Connect device («Cheshire · Тася»); empty for the default account: it plays
	// through the stations' devices.
	Device string `json:"device,omitempty"`
	// Paired — the personal device has logged in to the account at least once: the account can play on the speakers.
	Paired bool `json:"paired"`
	// Running — the personal bundle is up; PairingUntil — it waits for pairing until then.
	Running      bool       `json:"running"`
	PairingUntil *time.Time `json:"pairing_until,omitempty"`
	// Station — where the personal bundle plays.
	Station string `json:"station,omitempty"`
}

type uiAccounts struct {
	Configured bool        `json:"configured"`
	Accounts   []uiAccount `json:"accounts"`
	// CanManage — an admin: assigning people and "default".
	CanManage bool `json:"can_manage"`
}

// MountUI — /ui/api/spotify/*: protect is the UI login, guard the POST protection (httpjson.Guard). A
// nil manager (Spotify not configured) answers «не настроен».
func (s *Spotify) MountUI(mux *http.ServeMux, protect, guard func(http.Handler) http.Handler) {
	member := func(pattern string, fn http.HandlerFunc) {
		mux.Handle(pattern, guard(protect(auth.Require(auth.RoleMember, fn))))
	}
	admin := func(pattern string, fn http.HandlerFunc) {
		mux.Handle(pattern, guard(protect(auth.Require(auth.RoleAdmin, fn))))
	}
	member("GET /ui/api/spotify/accounts", s.handleAccounts)
	member("POST /ui/api/spotify/link", s.handleLink)
	admin("POST /ui/api/spotify/accounts/save", s.handleAccountSave)
	member("POST /ui/api/spotify/accounts/delete", s.handleAccountDelete)
	member("POST /ui/api/spotify/accounts/pair", s.handleAccountPair)
}

func (s *Spotify) configured() bool { return s != nil && s.auth != nil && s.accounts != nil }

// mine — the request's user may touch the account of person personID.
func mine(r *http.Request, personID string) bool {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		return false
	}
	return u.Role == auth.RoleAdmin || (personID != "" && personID == u.PersonID)
}

func isAdmin(r *http.Request) bool {
	u, ok := auth.UserFrom(r.Context())
	return ok && u.Role == auth.RoleAdmin
}

func (s *Spotify) handleAccounts(w http.ResponseWriter, r *http.Request) {
	out := uiAccounts{Accounts: []uiAccount{}, CanManage: isAdmin(r)}
	if !s.configured() {
		httpjson.Write(w, http.StatusOK, out)
		return
	}
	out.Configured = true
	personal, routes := s.personalBundles()
	now := time.Now()
	for _, a := range s.accounts.List() {
		if mine(r, a.PersonID) {
			out.Accounts = append(out.Accounts, s.accountView(a, personal[a.ID], routes[a.ID], now))
		}
	}
	httpjson.Write(w, http.StatusOK, out)
}

// personalBundle — the account's personal bundle: whether it is running and until when it waits for pairing.
type personalBundle struct {
	running bool
	until   time.Time
}

// personalBundles — personal bundles by account and where they play; under music's lock.
func (s *Spotify) personalBundles() (map[string]personalBundle, map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	personal := map[string]personalBundle{}
	for key, b := range s.bundles {
		if key.personal() {
			personal[key.account] = personalBundle{running: true, until: b.pairUntil}
		}
	}
	routes := map[string]string{}
	for k, v := range s.routes {
		routes[k] = v
	}
	return personal, routes
}

// accountView — an account in the UI; for a personal one, its bundle l and the station route it plays into.
func (s *Spotify) accountView(a musicaccounts.Account, l personalBundle, route string, now time.Time) uiAccount {
	v := uiAccount{ID: a.ID, DisplayName: a.DisplayName, SpotifyUserID: a.SpotifyUserID, Label: a.Label(),
		PersonID: a.PersonID, Default: a.Default, TokenOK: a.RefreshToken != ""}
	if a.PersonID != "" {
		v.PersonName, _ = s.stations.Person(a.PersonID)
	}
	if !a.UpdatedAt.IsZero() {
		v.UpdatedAt = new(a.UpdatedAt.UTC())
	}
	if a.Default {
		v.Paired = true // the stations' devices; they are visible in the bundles table
		return v
	}
	v.Device = a.DeviceName
	v.Paired = s.paired(bundleKey{account: a.ID})
	v.Running = l.running
	if l.until.After(now) && !v.Paired {
		v.PairingUntil = new(l.until.UTC())
	}
	if route != "" && l.running {
		v.Station = s.DeviceName(route)
	}
	return v
}

// handleLink — starts linking: the address of Spotify's login page, which the UI navigates to itself.
func (s *Spotify) handleLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID string `json:"account_id"`
		PersonID  string `json:"person_id"`
		Default   bool   `json:"default"`
	}
	if !s.ready(w) || !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	link := linkRequest{AccountID: req.AccountID, PersonID: req.PersonID, MakeDefault: req.Default, Admin: isAdmin(r)}
	if code, msg := s.checkLink(r, &link); code != 0 {
		httpjson.Error(w, code, msg)
		return
	}
	to, err := s.auth.begin(link, time.Now())
	if err != nil {
		httpjson.Error(w, beginStatus(err), err.Error())
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]string{"url": to})
}

// checkLink — whether this login may start such a linking; the person of an existing account is
// filled into link. A refusal is a response code and a text; 0 means allowed.
func (s *Spotify) checkLink(r *http.Request, link *linkRequest) (int, string) {
	if link.AccountID != "" {
		acc, ok := s.accounts.Get(link.AccountID)
		if !ok {
			return http.StatusNotFound, errNoAccount.Error()
		}
		if !mine(r, acc.PersonID) {
			return http.StatusForbidden, "это не ваш аккаунт Spotify"
		}
		if link.PersonID == "" {
			link.PersonID = acc.PersonID
		}
	}
	// A member links only themselves and does not touch "default".
	if !link.Admin && (link.PersonID == "" || !mine(r, link.PersonID) || link.MakeDefault) {
		return http.StatusForbidden, "участник привязывает только свой аккаунт Spotify"
	}
	if link.PersonID != "" {
		if _, ok := s.stations.Person(link.PersonID); !ok {
			return http.StatusBadRequest, "нет такого человека"
		}
	}
	return 0, ""
}

// handleAccountSave — admin: the account's person (person_id, "" — nobody) and/or "default"
// (default: true; it cannot be cleared, only another account can be made the default).
func (s *Spotify) handleAccountSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID       string  `json:"id"`
		PersonID *string `json:"person_id"`
		Default  bool    `json:"default"`
	}
	if !s.ready(w) || !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if _, ok := s.accounts.Get(req.ID); !ok {
		httpjson.Error(w, http.StatusNotFound, errNoAccount.Error())
		return
	}
	if req.PersonID != nil {
		if *req.PersonID != "" {
			if _, ok := s.stations.Person(*req.PersonID); !ok {
				httpjson.Error(w, http.StatusBadRequest, "нет такого человека")
				return
			}
		}
		if err := s.accounts.SetPerson(req.ID, *req.PersonID); err != nil {
			httpjson.Error(w, http.StatusConflict, err.Error())
			return
		}
	}
	if req.Default {
		if err := s.accounts.SetDefault(req.ID); err != nil {
			httpjson.Error(w, http.StatusConflict, err.Error())
			return
		}
	}
	httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Spotify) handleAccountDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !s.ready(w) || !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	acc, ok := s.accounts.Get(req.ID)
	if !ok {
		httpjson.Error(w, http.StatusNotFound, errNoAccount.Error())
		return
	}
	if !mine(r, acc.PersonID) {
		httpjson.Error(w, http.StatusForbidden, "это не ваш аккаунт Spotify")
		return
	}
	if acc.Default && !isAdmin(r) {
		httpjson.Error(w, http.StatusForbidden, "аккаунт по умолчанию отвязывает администратор")
		return
	}
	if err := s.accounts.Delete(req.ID); err != nil {
		httpjson.Error(w, http.StatusConflict, err.Error())
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Spotify) handleAccountPair(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !s.ready(w) || !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	acc, ok := s.accounts.Get(req.ID)
	if !ok {
		httpjson.Error(w, http.StatusNotFound, errNoAccount.Error())
		return
	}
	if !mine(r, acc.PersonID) {
		httpjson.Error(w, http.StatusForbidden, "это не ваш аккаунт Spotify")
		return
	}
	p, err := s.Pair(req.ID)
	if err != nil {
		status := http.StatusConflict
		if errors.Is(err, errBusy) {
			status = http.StatusServiceUnavailable
		}
		httpjson.Error(w, status, err.Error())
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"device": p.Device, "until": p.Until.UTC()})
}

// ready — Spotify is configured; otherwise 409.
func (s *Spotify) ready(w http.ResponseWriter) bool {
	if s.configured() {
		return true
	}
	httpjson.Error(w, http.StatusConflict, "Spotify не настроен: нужны ключи приложения и Soloist")
	return false
}

// maxBody — the ceiling of a Spotify API request body.
const maxBody = 16 << 10
