// turnrouter.go — the turn's station for the agent's tools. Tools are registered in the agent
// config before it is built, and the hub gets the agent in New: the tool target is built before
// both (NewTurnRouter) together with everything it needs: the session layer (core) and the station
// services over it (phrases outside a turn, schedules, quiet, speech, people, the HA snapshot), and
// the hub takes these from it (Deps.Router). Before, the hub was built first and got the agent
// through a setter, then the tool target was tied to the hub; and before that it was an interface
// of ten methods (TurnTools) that main spread out again into stationtools' function fields; now
// the router's methods are those functions. TurnStation and TurnPerson are the turn's station and
// person from its ctx: from them main builds the turn context for MCP servers (internal/turnmeta)
// and the turn's station for music.
package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
)

// stationServices — the session layer (core) and the station services over it: phrases outside a
// turn, schedules and rings, quiet, speech out, people, the HA snapshot. Built once (NewTurnRouter,
// before the agent: the tools need it before the hub) and shared by the tool target and the hub:
// the hub gets it whole (New) rather than moving the router's fields over.
type stationServices struct {
	c       *core
	log     *slog.Logger
	metrics *telemetry.Metrics
	spans   *hubSpans
	clock   homeClock
	say     *announcer
	sched   *schedules
	quiet   Quiet
	out     *speechout.Out
	people  *people.People
	inv     Devices
	// started — when the services were built, i.e. the hub came up (uptime in the UI overview).
	started time.Time
}

// TurnRouter — the target of the hub agent's tools: commands, frames and drawings for the turn's
// station, its schedules and rings, the HA device snapshot, the turn context for MCP servers and
// the hub's tool ports (hubtools). The turn's station comes from the tool's ctx (withTurnStation),
// so turns of different stations do not get mixed up. It builds the session layer and the station
// services (stationServices); the hub takes them from it (New).
type TurnRouter struct {
	*stationServices
}

// NewTurnRouter — the router with everything the tools need, built from cfg and d (the same ones
// New gets later): main builds it before the agent and hands it to the hub in Deps.Router.
func NewTurnRouter(log *slog.Logger, cfg Config, d Deps) *TurnRouter {
	if d.Quiet == nil {
		panic("hub: Deps.Quiet is required")
	}
	c := newCore(log, d)
	r := &TurnRouter{&stationServices{c: c, log: log, metrics: d.Metrics, spans: &hubSpans{}, clock: homeClock{d.Location},
		inv: d.Devices, started: time.Now(),
		// Memory only for live profiles; orphans from the previous run are deleted (people.New).
		people: people.New(d.People.OrFiles(cfg.VoiceDir, log), log)}}
	if r.inv == nil {
		r.inv = noDevices{}
	}
	r.out = speechout.New(speechout.Config{Log: log, Metrics: d.Metrics, Tracer: r.spans.tracer, STT: d.STT, TTS: d.TTS,
		LLMProvider: cfg.Providers.LLM, NotConfigured: cfg.Providers.NotConfigured, LLMCheck: cfg.LLMCheck,
		PhraseDir: cfg.PhraseDir, Voice: cfg.TTSVoice, Phrases: fixedPhrases()})
	r.quiet = d.Quiet(QuietHost{c: c, clock: r.clock})
	r.say = &announcer{log: log, metrics: d.Metrics, spans: r.spans, out: r.out, dnd: r.quiet.DND, c: c}
	r.sched = &schedules{log: log, metrics: d.Metrics, people: r.people, ha: c.haFace,
		session: c.snapshotSession, send: c.sendToStation, announce: r.say.announce, announceTimer: r.say.announceTimer,
		// timersMirror.byID is filled here: a zero timers gives a nil map,
		// and the very first TimersListed crashed Connect (found on 2026-10-25)
		timersMirror: timers{byID: map[string][]*stationv1.TimerInfo{}}}
	if d.Metrics != nil {
		d.Metrics.Features().SetVoiceProfiles(context.Background(), r.people.Voices.Count())
	}
	return r
}

// Command — a command to the current turn's station: timer, volume, stopwatch. Errors are Russian:
// the model reads them.
func (r *TurnRouter) Command(ctx context.Context, cmd *stationv1.Command) error {
	s := turnStation(ctx)
	if s == nil {
		return fmt.Errorf("станция хода неизвестна")
	}
	if err := s.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: cmd}}); err != nil {
		return err
	}
	r.sched.noteScheduleCommand(ctx, s.st.DeviceID, cmd)
	switch cmd.Kind.(type) {
	case *stationv1.Command_StartStopwatch:
		s.stopwatch.Store(true)
	case *stationv1.Command_StopStopwatch:
		s.stopwatch.Store(false)
	}
	return nil
}

// Display — a display frame for the turn's station (the display tool). Outside a turn, for every connected one.
func (r *TurnRouter) Display(ctx context.Context, show *stationv1.DisplayShow) error {
	if s := turnStation(ctx); s != nil {
		return s.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Display{Display: show}})
	}
	return r.c.ShowDisplay(show)
}

// Draw — a drawing on the turn station's display (the draw tool). lifetime 0 means together with
// the answer, otherwise exactly that long: the person asked to show it longer than the answer, and
// a new turn does not get in the way.
func (r *TurnRouter) Draw(ctx context.Context, show *stationv1.DisplayShow, lifetime time.Duration) error {
	s := turnStation(ctx)
	if s == nil {
		return errNoTurnStation
	}
	// The turn is already cancelled: the hub has already seen its end, and nobody would turn the drawing off.
	if err := ctx.Err(); err != nil {
		return err
	}
	if lifetime > 0 {
		s.drawnAt.Store(0)
		show.DurationMs = int32(lifetime.Milliseconds())
	} else {
		s.drawnAt.Store(time.Now().UnixNano())
		show.DurationMs = int32(drawingCeiling.Milliseconds())
	}
	return s.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Display{Display: show}})
}

// Timers — the active schedules of the turn's station, by kind.
func (r *TurnRouter) Timers(ctx context.Context, kind string) ([]*stationv1.TimerInfo, error) {
	return r.sched.turnTimers(ctx, kind)
}

// AlarmControl — stops (ALARM_ACTION_STOP) or snoozes (ALARM_ACTION_SNOOZE) the ring of the turn's
// station. timerID "" means the one ringing now: then without a ring it is the error «сейчас ничего
// не звонит» and the command is not sent. snooze 0 means as stock (9 minutes).
func (r *TurnRouter) AlarmControl(ctx context.Context, timerID string, action stationv1.AlarmAction, snooze time.Duration) error {
	return r.sched.alarmControlTurn(ctx, timerID, action, snooze)
}

// ScheduleOwners — who set the turn station's schedules: id → name (owners.go).
func (r *TurnRouter) ScheduleOwners(ctx context.Context) map[string]string {
	return r.sched.scheduleOwners(ctx)
}

// TurnSpeaker — who is speaking in the turn (recognised by voice); "" if not recognised.
func (r *TurnRouter) TurnSpeaker(ctx context.Context) string { return turnPersonFrom(ctx).Name }

// RefreshInventory — an extra HA device snapshot (an alias was changed by voice).
func (r *TurnRouter) RefreshInventory() { r.inv.Refresh() }

// KnownDevice — the entity is in the device list the model saw (the home_control tool).
func (r *TurnRouter) KnownDevice(entityID string) bool { return r.inv.Known(entityID) }

// HubTools — the ports of the hub's tools (hubtools.Tools).
func (r *TurnRouter) HubTools() hubtools.Ports {
	return hubtools.Ports{Intercom: r, DND: r, Sleep: r, Noise: r, Memory: r}
}

// TurnStation — the station of ctx's turn; nil outside a turn.
func (r *TurnRouter) TurnStation(ctx context.Context) *stations.Station {
	if s := turnStation(ctx); s != nil {
		return s.st
	}
	return nil
}

// TurnPerson — the person of ctx's turn, recognised by voice: id, name, whether a child; empty if
// not recognised or outside a turn.
func (r *TurnRouter) TurnPerson(ctx context.Context) (id, name string, child bool) {
	p := turnPersonFrom(ctx)
	return p.ID, p.Name, p.Child
}

// Person — the person's name by id (voice profile); false if there is none.
func (r *TurnRouter) Person(id string) (string, bool) {
	v, ok := r.people.Voices.Get(id)
	return v.Name, ok
}

// The hub's tools (hubtools): the sleep timer and noise on the turn's station (internal/hub/quiet).

func turnSession(ctx context.Context) (*stationSession, error) {
	s := turnStation(ctx)
	if s == nil {
		return nil, errors.New("станция хода неизвестна")
	}
	return s, nil
}

func (r *TurnRouter) SleepTimer(ctx context.Context, after time.Duration) (time.Time, error) {
	s, err := turnSession(ctx)
	if err != nil {
		return time.Time{}, err
	}
	return r.quiet.Sleep.SetSleepTimer(ctx, s.st, after), nil
}

func (r *TurnRouter) SleepTimerStatus(ctx context.Context) time.Time {
	s := turnStation(ctx)
	if s == nil {
		return time.Time{}
	}
	return r.quiet.Sleep.SleepTimerAt(s.st.DeviceID)
}

func (r *TurnRouter) Noise(ctx context.Context, color string, forAt time.Duration) error {
	s, err := turnSession(ctx)
	if err != nil {
		return err
	}
	if color == "" {
		if !r.quiet.Noise.StopNoise(s.st.DeviceID, true) {
			return errors.New("шум не играет")
		}
		return nil
	}
	if err := r.quiet.Noise.StartNoise(ctx, s.st, s.send, color); err != nil {
		return err
	}
	if forAt > 0 {
		r.quiet.Sleep.SetSleepTimer(ctx, s.st, forAt)
	}
	return nil
}
