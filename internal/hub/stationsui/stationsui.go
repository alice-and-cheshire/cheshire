// Package stationsui is the station registry page (/ui/api/admin/stations*): add, rename, issue a
// new token, revoke it, remove, reorder, pair a waiting station by the code on its clock. The token
// is shown to the admin once and stored only as sha256; any token change or revocation drops the
// station's live session that came in with the old one. A registry from CHESHIRE_STATIONS is only
// read here.
//
// Separate from internal/store/admin: these routes do not touch the settings store; they need the
// registry (internal/stations), pairing requests and the hub's live sessions.
package stationsui

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
)

// maxBody — the ceiling of the request body (the registry order names every station).
const maxBody = 256 << 10

// ErrTokenChanged — the reason a session is dropped whose token was changed or revoked in the UI or
// whose station was removed: it will no longer get in with the old token.
var ErrTokenChanged = errors.New("the station's token was changed or revoked in the UI")

// Link — the station's live session (hub.StationLink): it can be dropped.
type Link interface {
	Kill(cause error)
}

// Sessions — the hub's live sessions by device_id: link returns a session or nil (main: over hub.Hub.Link).
type Sessions struct {
	link func(deviceID string) Link
}

// NewSessions — sessions over link; nil means no sessions (tests, a hub without stations).
func NewSessions(link func(deviceID string) Link) Sessions { return Sessions{link: link} }

// Online — the station is connected with a valid token.
func (s Sessions) Online(deviceID string) bool { return s.get(deviceID) != nil }

// Drop — drops the station's session that came in with a changed token: a station with pairing will
// come for a code, old firmware stays outside until a new token is written into it.
func (s Sessions) Drop(deviceID string) {
	if l := s.get(deviceID); l != nil {
		l.Kill(ErrTokenChanged)
	}
}

func (s Sessions) get(deviceID string) Link {
	if s.link == nil {
		return nil
	}
	return s.link(deviceID)
}

// Handler — the station registry routes.
type Handler struct {
	log      *slog.Logger
	reg      *stations.Registry
	pairs    *stations.Pairings
	sessions Sessions
}

// New — the registry page for reg with pairing requests pairs and the hub's live sessions.
func New(log *slog.Logger, reg *stations.Registry, pairs *stations.Pairings, sessions Sessions) *Handler {
	return &Handler{log: log, reg: reg, pairs: pairs, sessions: sessions}
}

// Mount — /ui/api/admin/stations*. protect — the UI login, guard — POST protection (httpjson.Guard).
func (h *Handler) Mount(mux *http.ServeMux, protect, guard func(http.Handler) http.Handler) {
	admin := func(pattern string, fn http.HandlerFunc) {
		mux.Handle(pattern, guard(protect(auth.Require(auth.RoleAdmin, fn))))
	}
	admin("GET /ui/api/admin/stations", h.handleList)
	admin("POST /ui/api/admin/stations/save", h.handleSave)
	admin("POST /ui/api/admin/stations/rotate", h.handleRotate)
	admin("POST /ui/api/admin/stations/delete", h.dropping("station deleted in the web UI", h.reg.DeleteStation))
	admin("POST /ui/api/admin/stations/order", h.handleOrder)
	admin("POST /ui/api/admin/stations/pair", h.handlePair)
	admin("POST /ui/api/admin/stations/revoke", h.dropping("station token revoked in the web UI", h.reg.RevokeStationToken))
}

type uiStation struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"name"`
	Room     string `json:"room"`
	// Token — the station has a token (false — revoked: it gets in only by pairing).
	Token bool `json:"token"`
}

// uiPending — a station waiting for pairing («Ожидает привязки»).
type uiPending struct {
	DeviceID  string    `json:"device_id"`
	Model     string    `json:"model,omitempty"`
	Platform  string    `json:"platform,omitempty"`
	Firmware  string    `json:"firmware,omitempty"`
	Peer      string    `json:"peer,omitempty"`
	Since     time.Time `json:"since"`
	ExpiresAt time.Time `json:"expires_at"`
	// Known — the device_id is already in the registry; HasToken — and that station has a valid
	// token, Online — it is connected right now. Both true, or at least HasToken, means the request
	// most likely did not come from it: approving would replace the real station's token.
	Known    bool `json:"known"`
	HasToken bool `json:"has_token"`
	Online   bool `json:"online"`
}

func (h *Handler) handleList(w http.ResponseWriter, _ *http.Request) {
	list := []uiStation{}
	for _, s := range h.reg.List() {
		list = append(list, uiStation{DeviceID: s.DeviceID, Name: s.Name, Room: s.Room, Token: s.HasToken()})
	}
	pending := []uiPending{}
	for _, p := range h.pairs.List() {
		st := h.reg.Get(p.DeviceID)
		pending = append(pending, uiPending{DeviceID: p.DeviceID, Model: p.Model, Platform: p.Platform, Firmware: p.Firmware,
			Peer: p.Peer, Since: p.Since.UTC(), ExpiresAt: p.Expires.UTC(), Known: p.Known,
			HasToken: st != nil && st.HasToken(), Online: h.sessions.Online(p.DeviceID)})
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"managed": h.reg.Managed(), "editable": h.reg.Editable(),
		"stations": list, "pending": pending})
}

// stationError — the response to a registry error.
func stationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, stations.ErrReadOnly):
		httpjson.Error(w, http.StatusConflict, err.Error())
	case errors.Is(err, stations.ErrNoStation), errors.Is(err, stations.ErrNoPairing):
		httpjson.Error(w, http.StatusNotFound, err.Error())
	case errors.Is(err, stations.ErrTooManyCodes):
		httpjson.Error(w, http.StatusTooManyRequests, err.Error())
	default:
		httpjson.Error(w, http.StatusBadRequest, err.Error())
	}
}

// deviceRequest — the body of requests that need only a device_id.
type deviceRequest struct {
	DeviceID string `json:"device_id"`
}

// logged — a log line about an edit from the UI, with who made it.
func (h *Handler) logged(r *http.Request, msg, deviceID string, args ...any) {
	u, _ := auth.UserFrom(r.Context())
	h.log.Info(msg, append([]any{"device", deviceID, "user", u.ID}, args...)...)
}

func (h *Handler) handleSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
		Name     string `json:"name"`
		Room     string `json:"room"`
		Token    string `json:"token"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	issued, err := h.reg.PutStation(req.DeviceID, req.Name, req.Room, req.Token)
	if err != nil {
		stationError(w, err)
		return
	}
	if req.Token != "" {
		h.sessions.Drop(req.DeviceID) // a token was written by hand: the old one is no longer valid
	}
	h.logged(r, "station saved in the web UI", req.DeviceID, "token_issued", issued != "", "token_set", req.Token != "")
	out := map[string]any{"ok": true}
	if issued != "" {
		out["token"] = issued
	}
	httpjson.Write(w, http.StatusOK, out)
}

// handleRotate — a new token for the station: shown to the admin once and never sent over the
// stream. Rotation answers a leaked token, and the session with it may be someone else's: the new
// token must not go to it, so it is dropped. A station with pairing then asks for a code on its clock.
func (h *Handler) handleRotate(w http.ResponseWriter, r *http.Request) {
	var req deviceRequest
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	tok, err := h.reg.RotateStationToken(req.DeviceID)
	if err != nil {
		stationError(w, err)
		return
	}
	h.sessions.Drop(req.DeviceID)
	h.logged(r, "station token rotated in the web UI", req.DeviceID)
	httpjson.Write(w, http.StatusOK, map[string]any{"ok": true, "token": tok})
}

// handlePair — the admin entered the code from a waiting station's clock, its name and room. A
// station with the same device_id that came in with the old token is dropped.
func (h *Handler) handlePair(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
		Code     string `json:"code"`
		Name     string `json:"name"`
		Room     string `json:"room"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if err := h.pairs.Approve(req.DeviceID, req.Code, req.Name, req.Room); err != nil {
		stationError(w, err)
		return
	}
	h.sessions.Drop(req.DeviceID)
	h.logged(r, "station paired in the web UI", req.DeviceID)
	httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
}

// dropping — an edit of a station by device_id (revoking the token, removal) after which its live
// session with the old token is dropped.
func (h *Handler) dropping(msg string, change func(deviceID string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req deviceRequest
		if !httpjson.Read(w, r, &req, maxBody) {
			return
		}
		if err := change(req.DeviceID); err != nil {
			stationError(w, err)
			return
		}
		h.sessions.Drop(req.DeviceID)
		h.logged(r, msg, req.DeviceID)
		httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (h *Handler) handleOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceIDs []string `json:"device_ids"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if err := h.reg.ReorderStations(req.DeviceIDs); err != nil {
		stationError(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
}
