// Package uiapi is the hub's web interface: the frontend from web/ (built into
// internal/hub/ui/dist and embedded in the binary) and its JSON API (docs/ui-api.md). Login is
// outside (internal/auth, state.Protect in main); here are the roles per route; on top of that POST
// is protected from other sites: application/json only (a plain form cannot send it) and a refusal
// on Sec-Fetch-Site: cross-site. Error texts in responses are Russian: the UI shows them verbatim.
//
// The hub is not imported here: it builds the responses itself through the ports declared here, the
// read model (ReadModel) and actions (StationActions, Controls, Enroller); the People page reads and
// edits people itself, through ports over internal/people (VoiceProfiles, PersonalMemory), and the
// overview takes music from music itself (MusicStatus). So the API is tested against fakes of the
// ports (the package's tests), and the hub with its own tests through the same Handler.
//
// Overview and history: overview.go, turns and logs: turns.go, actions: actions.go, People:
// voices.go.
package uiapi

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/hub/ui"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// ReadModel — what the UI reads from the hub.
type ReadModel interface {
	// Overview — the hub and stations in registry order; the overview takes music from Ports.Music.
	Overview() Overview
	// History — a station's telemetry history (a day), oldest points first; false means the station
	// is not in the registry.
	History(deviceID string) ([]HistoryPoint, bool)
	// Turns — where to read turns from (the database or the memory ring) and the hub's memory ring:
	// it also holds the sound recordings and the fallback list for when the database does not answer.
	Turns() (turnlog.Store, TurnMemory)
	// Logs — up to limit lines of station logs, newest first; deviceID "" means all, minError means
	// ERROR only.
	Logs(limit int, deviceID string, minError bool) []LogLine
	// Voices — recognition thresholds, child mode and voice recordings in progress.
	Voices() VoiceSettings
}

// TurnMemory — the ring of turns in the hub's memory (turnlog.Memory): the fallback list of turns
// and their sound recordings, which live only in this pod's memory.
type TurnMemory interface {
	turnlog.Store
	Audio(id string) ([]byte, bool)
	HasAudio(id string) bool
}

// VoiceProfiles — people's voice profiles (people.Voices).
type VoiceProfiles interface {
	List() []people.VoiceSummary
	Get(id string) (people.VoiceSummary, bool)
	// SetChild — the "child" flag; people.ErrNoProfile means there is no such profile.
	SetChild(id string, child bool) (people.VoiceSummary, error)
}

// PersonalMemory — what people asked to remember about themselves (people.Memory).
type PersonalMemory interface {
	Facts(person string) []people.Fact
	Count(person string) int
	// Forget — forgets a fact; people.ErrNoFact means there is no such fact.
	Forget(person, id string) (people.Fact, error)
	ForgetAll(person string) (int, error)
	// LastSeen — when the person was last recognised in a turn; zero means never.
	LastSeen(person string) time.Time
}

// StationActions — commands to stations. The error is text for the UI; the response code is the
// handler's (409, unless the port set its own through WithStatus).
type StationActions interface {
	// Announce — says something on stations deviceIDs (empty — on all connected ones); the names of
	// the stations where it was said.
	Announce(ctx context.Context, deviceIDs []string, a Announcement) ([]string, error)
	// Send — a message to station deviceID; an error means it is not connected.
	Send(deviceID string, dn *stationv1.Downlink) error
	// Listen — opens the station's microphone without the wake word.
	Listen(deviceID string) error
	// Stop — stops everything on the station ("" — on all connected ones).
	Stop(deviceID string) error
	// OfferUpdate — offers the station an update now.
	OfferUpdate(ctx context.Context, deviceID string) error
}

// Announcement — a phrase from the UI.
type Announcement struct {
	Text        string
	Chime       bool
	ExpectReply bool
}

// Controls — a station's rings, do-not-disturb, sleep timer and noise.
type Controls interface {
	AlarmControl(ctx context.Context, deviceID, timerID string, action stationv1.AlarmAction, snooze time.Duration, source string) error
	SetDND(ctx context.Context, deviceID string, on bool, source string) error
	// SleepTimer — a station's sleep timer (0 cancels it); an error means the station is not connected.
	SleepTimer(ctx context.Context, deviceID string, after time.Duration) error
	// Noise — noise on a station; color "" turns it off.
	Noise(ctx context.Context, deviceID, color string) error
}

// Enroller — voice recording and forgetting a person: what goes through the hub's stations and sessions.
type Enroller interface {
	StartEnrollment(ctx context.Context, deviceID, name string, rewrite bool) error
	// CancelEnrollment — false: there is no recording on the station.
	CancelEnrollment(deviceID string) bool
	// ForgetPerson — the person's voice, memory and schedule labels; people.ErrNoProfile means there is no such person.
	ForgetPerson(ctx context.Context, id, source string) error
}

// Ports — everything the UI needs from the hub (hub.UI builds them over itself).
type Ports struct {
	Read     ReadModel
	Stations StationActions
	Controls Controls
	Enroller Enroller
	// Voices and Memory — the hub's people (internal/people): the People page reads and edits them itself.
	Voices VoiceProfiles
	Memory PersonalMemory
	// Music — music in the overview (internal/hub/music); nil means not configured.
	Music MusicStatus
}

// MusicStatus — music as the overview sees it: Spotify and the stations' bundles.
type MusicStatus interface {
	Spotify() Spotify
}

// api — the JSON API handlers.
type api struct {
	log     *slog.Logger
	metrics *telemetry.Metrics
	p       Ports
}

// Handler — the frontend and /ui/api/. metrics nil means no metrics.
func Handler(log *slog.Logger, metrics *telemetry.Metrics, p Ports) http.Handler {
	a := &api{log: log, metrics: metrics, p: p}
	mux := http.NewServeMux()
	// Roles (docs/architecture.md §4.6): a member controls stations and sees their own person
	// (voices.go checks whose profile it is); the turn journal and logs are other people's words,
	// firmware updates are for the admin only. main's login (state.Protect) puts the user into ctx.
	member := func(pattern string, fn http.HandlerFunc) { mux.Handle(pattern, auth.Require(auth.RoleMember, fn)) }
	admin := func(pattern string, fn http.HandlerFunc) { mux.Handle(pattern, auth.Require(auth.RoleAdmin, fn)) }
	member("GET /ui/api/overview", a.handleOverview)
	member("GET /ui/api/stations/{device_id}/history", a.handleHistory)
	admin("GET /ui/api/turns", a.handleTurns)
	admin("GET /ui/api/turns/{id}", a.handleTurn)
	admin("GET /ui/api/turns/{id}/audio", a.handleTurnAudio)
	admin("GET /ui/api/logs", a.handleLogs)
	member("POST /ui/api/announce", a.handleAnnounce)
	member("POST /ui/api/volume", a.handleVolume)
	member("POST /ui/api/stop", a.handleStop)
	member("POST /ui/api/display", a.handleDisplay)
	member("POST /ui/api/listen", a.handleListen)
	admin("POST /ui/api/update", a.handleUpdate)
	member("POST /ui/api/alarm", a.handleAlarm)
	member("POST /ui/api/dnd", a.handleDND)
	member("POST /ui/api/sleep", a.handleSleep)
	member("POST /ui/api/noise", a.handleNoise)
	member("GET /ui/api/voices", a.handleVoices)
	member("POST /ui/api/voices/enroll", a.handleVoiceEnroll)
	member("POST /ui/api/voices/cancel", a.handleVoiceCancel)
	member("POST /ui/api/voices/delete", a.handleVoiceDelete)
	member("POST /ui/api/voices/child", a.handleVoiceChild)
	member("POST /ui/api/voices/memory/delete", a.handleVoiceMemoryDelete)
	mux.HandleFunc("/ui/api/", func(w http.ResponseWriter, _ *http.Request) {
		httpjson.Error(w, http.StatusNotFound, "нет такого метода API")
	})
	static := staticHandler(ui.Dist())
	guarded := httpjson.Guard(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/ui/api/") {
			guarded.ServeHTTP(w, r)
			return
		}
		static.ServeHTTP(w, r)
	})
}

// staticHandler — dist: /assets/* with hashes in the names are cached for a year; index.html without
// a cache (a new build is visible at once); an unknown path without an extension is index.html too (SPA).
func staticHandler(dist fs.FS) http.Handler {
	files := http.FileServerFS(dist)
	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		data, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		switch {
		case p == "" || p == "index.html":
			serveIndex(w, r)
			return
		case strings.HasPrefix(p, "assets/"):
			if _, err := fs.Stat(dist, p); err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			files.ServeHTTP(w, r)
			return
		}
		if _, err := fs.Stat(dist, p); err == nil {
			w.Header().Set("Cache-Control", "no-cache")
			files.ServeHTTP(w, r)
			return
		}
		if path.Ext(p) != "" {
			http.NotFound(w, r)
			return
		}
		serveIndex(w, r)
	})
}

// maxBody — the ceiling of a UI JSON API request body.
const maxBody = 64 << 10

// statusError — a port error with its own response code.
type statusError struct {
	code int
	err  error
}

func (e *statusError) Error() string { return e.err.Error() }
func (e *statusError) Unwrap() error { return e.err }

// WithStatus — error err that the UI answers with code instead of the handler's default code; the
// text is the same.
func WithStatus(code int, err error) error {
	if err == nil {
		return nil
	}
	return &statusError{code: code, err: err}
}

// writeErr — {"error": err's text} with the code from WithStatus or def.
func writeErr(w http.ResponseWriter, err error, def int) {
	code := def
	if se := (*statusError)(nil); errors.As(err, &se) {
		code = se.code
	}
	httpjson.Error(w, code, err.Error())
}
