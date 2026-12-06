// hub.go — the hub: stations in the registry, active sessions, shared operations on them.
// The session itself is in session.go, its loop in connect.go, the turn in reply.go.
package hub

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/hub/endspeech"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hamqtt"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// TurnAgent — what answers the turn: the Claude agent (internal/agent). An interface for the tests.
type TurnAgent interface {
	Run(ctx context.Context, req agent.Request, onSentence func(string) error) (agent.Response, error)
}

// Hub — the station server (StationService): the handshake, the session loop and its end, plus
// what main starts over the stations (the HA face, their devices in HA, update distribution, the
// self-test, the UI). NewTurnRouter builds the session layer (c) and the station services before
// the agent, and the agent's tools work with them; the hub takes them from the router in New,
// already with the agent, and builds the station turn (turn, turn.go). The hub hands each session
// what its loop works with (connParts).
type Hub struct {
	// stationServices — from the router (Deps.Router): c is the station sessions and their view for
	// the UI, the HA face and the stations' devices in HA (core.go); the services the session loop
	// hands station events and HA commands to (schedules and rings, quiet, phrases outside a turn);
	// speech out (out: main starts its self-test, StartSelfTest).
	*stationServices
	cfg Config
	// pair — the stream of a station asking for pairing (Deps.Pairing); nil means no pairing.
	pair Pairing
	// turn — the station turn: recognition, route, agent, answer and journal (turn.go).
	turn *turnRunner
	// music — music (Deps.Music; nil means not configured).
	music Music
	// upd — update distribution to stations (Deps.Updates).
	upd Updates
	// loop — how the session loop runs: liveness deadlines, the end-of-speech detector, the stations' phrase dispute.
	loop sessionLoop
	// logs — stations' WARN/ERROR for the UI (rings.go): the session loop writes them.
	logs logRing
}

// TurnSink — where a finished turn's record goes besides memory (turnlog.Emitter).
type TurnSink interface {
	Emit(ctx context.Context, t turnlog.Turn)
}

type nopSink struct{}

func (nopSink) Emit(context.Context, turnlog.Turn) {}

// New — the hub with settings cfg and dependencies d (deps.go). It gets the agent ready-made and
// builds the station turn with it (turnRunner with voices); the sessions and station services
// (stationServices: phrases, schedules, quiet, speech, people) it takes from the agent's tool router
// (d.Router), which main built from the same Deps before the agent. Without a router it panics:
// the tools get it, the hub gets the turn, and building core twice would mean two session layers.
func New(log *slog.Logger, cfg Config, d Deps) *Hub {
	r := d.Router
	if r == nil {
		panic("hub: Deps.Router is required (NewTurnRouter)")
	}
	journal := turnlog.NewMemory()
	ans := answers{out: r.out}
	h := &Hub{
		stationServices: r.stationServices, cfg: cfg, pair: d.Pairing, music: d.Music, upd: d.Updates,
		loop: sessionLoop{live: defaultLiveness(), endSilence: orDefaultEndSilence(cfg.endSilence), arb: newWakeArbiter(log)},
	}
	h.turn = &turnRunner{log: r.log, metrics: r.metrics, cfg: cfg, c: r.c, spans: r.spans, clock: r.clock, inv: r.inv,
		stt: d.STT, agent: d.Agent, answers: ans, sched: r.sched, quiet: r.quiet, music: d.Music,
		voices: &voices{log: r.log, metrics: r.metrics, cfg: cfg, c: r.c, say: r.say, people: r.people, answers: ans},
		turns:  turnJournal{memory: journal, store: journal, recorder: d.Recorder, sink: nopSink{}}}
	if h.upd == nil {
		h.upd = noUpdates{}
	}
	if d.TurnSink != nil {
		h.turn.turns.sink = d.TurnSink
	}
	if d.Turns != nil {
		h.turn.turns.store = d.Turns
	}
	return h
}

// sessionLoop — the session loop's settings (connect.go): liveness deadlines, the hub's
// end-of-speech detector (internal/hub/endspeech) and the arbiter that gives a phrase to one
// speaker (arbiter.go).
type sessionLoop struct {
	live       liveness
	endSilence endspeech.Config
	arb        *wakeArbiter
}

// orDefaultEndSilence — a zero detector (a Config from a test) means the defaults.
func orDefaultEndSilence(c endspeech.Config) endspeech.Config {
	if c == (endspeech.Config{}) {
		return endspeech.Defaults()
	}
	return c
}

// homeClock — the home clock: the hub in the cluster lives in UTC (Deps.Location); nil loc means the process's zone.
type homeClock struct{ loc *time.Location }

// now — the time at home now.
func (h homeClock) now() time.Time {
	if h.loc == nil {
		return time.Now()
	}
	return time.Now().In(h.loc)
}

// attach makes the session current for its station. A previous session of the same station is a
// zombie: the station has already reconnected, and the old stream may not have closed by itself
// (a Wi-Fi speaker died silently; TCP without RST hangs for minutes). It gets killed.
func (c *core) attach(s *stationSession, hello *stationv1.Hello) {
	c.mu.Lock()
	old := c.sessions[s.st.DeviceID]
	c.sessions[s.st.DeviceID] = s
	v := c.viewLocked(s.st.DeviceID)
	v.platform = hello.GetPlatform()
	v.bootID = hello.GetBootId()
	v.wakeWords = append([]string(nil), hello.GetCapabilities().GetWakeWords()...)
	v.lastSeen = time.Now()
	c.mu.Unlock()
	c.metrics.Stations().SetStationOnline(context.Background(), s.st.Name, true)
	c.metrics.Stations().SetStationFirmware(context.Background(), s.st.Name, s.fw)
	if old != nil && old != s {
		old.Kill(errSessionReplaced)
	}
}

// detach removes the session. A replaced session does not touch the station: it is already
// connected through the new one, and "offline" from the zombie would turn off a live device in HA.
// Publishing happens right here, under the lock (it only enqueues): a new session does attach
// first, then online, so the old one's offline never ends up after the new one's online. gone —
// what the station's services do with its end (noise, rings): under the same lock and only for a
// session that was not replaced.
func (c *core) detach(s *stationSession, gone func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessions[s.st.DeviceID] != s {
		return
	}
	delete(c.sessions, s.st.DeviceID)
	c.viewLocked(s.st.DeviceID).forgetLive()
	c.metrics.Stations().SetStationOnline(context.Background(), s.st.Name, false)
	c.ha.Offline(s.st.DeviceID)
	gone()
}

// sendToStation — a command to a station by device_id (UI, MQTT commands from HA, quiet).
func (c *core) sendToStation(deviceID string, dn *stationv1.Downlink) error {
	s := c.snapshotSession(deviceID)
	if s == nil {
		return fmt.Errorf("станция %s не на связи", deviceID) // Russian: the UI shows it verbatim
	}
	return s.send(dn)
}

// deviceByNode — device_id by its lowercase form (reverse lookup of topics).
func (c *core) deviceByNode(node string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.sessions {
		if hamqtt.NodeID(id) == node {
			return id, true
		}
	}
	return "", false
}

// snapshotSession — the station's live session (for the Spotify stream).
func (c *core) snapshotSession(deviceID string) *stationSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessions[deviceID]
}

// onlineInOrder — sessions in registry order (Announce, UI).
func (c *core) onlineInOrder() []*stationSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []*stationSession
	for _, st := range c.reg.List() {
		if s := c.sessions[st.DeviceID]; s != nil {
			out = append(out, s)
		}
	}
	return out
}

// StartSelfTest — the hub's voice self-test in the background (internal/hub/speechout); every 0 means off.
func (h *Hub) StartSelfTest(ctx context.Context, every time.Duration) {
	h.out.StartSelfTest(ctx, every)
}

// utterance — what to say (internal/hub/speechout): the text, a generic phrase for when there is no
// synthesis, the sound before it.
type utterance = speechout.Utterance

// msDuration — journal milliseconds as a time.Duration.
func msDuration(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }

func (c *core) snapshotSessions() []*stationSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*stationSession, 0, len(c.sessions))
	for _, s := range c.sessions {
		out = append(out, s)
	}
	return out
}

// turnKey — a context key: the station the turn comes from.
type turnKey struct{}

// withTurnStation puts the turn's station into the context: the agent's tools address commands to
// it (a timer is set where it was asked for). In the context, not in a hub field: there are several
// stations and their turns overlap, and a new wake starts a turn before the cancelled old one has
// finished.
func withTurnStation(ctx context.Context, s *stationSession) context.Context {
	return context.WithValue(ctx, turnKey{}, s)
}

func turnStation(ctx context.Context) *stationSession {
	s, _ := ctx.Value(turnKey{}).(*stationSession)
	return s
}

// ShowDisplay — a display frame to every connected station; stations without a display ignore it.
// An unreachable station does not get in the way of the others.
func (c *core) ShowDisplay(show *stationv1.DisplayShow) error {
	var firstErr error
	for _, s := range c.snapshotSessions() {
		if err := s.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Display{Display: show}}); err != nil {
			c.log.Warn("display: station unavailable", "device", s.st.DeviceID, "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
