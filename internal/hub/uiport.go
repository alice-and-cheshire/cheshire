// uiport.go — the hub as the web interface sees it (internal/hub/uiapi): the read model (overview,
// telemetry history, turns, logs, voice thresholds) and UI actions on stations and people. HTTP,
// roles and the shape of responses are in uiapi; here is only what the hub knows. Errors meant for
// the UI stay in Russian: it shows them verbatim.
package hub

import (
	"context"
	"errors"
	"net/http"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// UI — the web interface ports over this hub: uiapi.Handler(log, metrics, h.UI()).
func (h *Hub) UI() uiapi.Ports {
	r := uiRead{c: h.c, cfg: h.cfg, startedAt: h.started, turn: h.turn, voices: h.turn.voices, sched: h.sched,
		quiet: h.quiet, out: h.out, inv: h.turn.inv, upd: h.upd, logs: &h.logs}
	a := uiActions{c: h.c, turn: h.turn, voices: h.turn.voices, sched: h.sched, quiet: h.quiet, say: h.say, upd: h.upd}
	return uiapi.Ports{Read: r, Stations: a, Controls: a, Enroller: a, Voices: h.people.Voices, Memory: h.people.Memory}
}

// uiRead — the UI read model (uiapi.ReadModel) over the hub's parts: sessions and their view, the
// turn (journal), voice thresholds, station schedules and quiet, speech, the HA snapshot, updates
// and station logs.
type uiRead struct {
	c         *core
	cfg       Config
	startedAt time.Time
	turn      *turnRunner
	voices    *voices
	sched     *schedules
	quiet     Quiet
	out       *speechout.Out
	inv       Devices
	upd       Updates
	logs      *logRing
}

// uiActions — UI actions on stations and people (uiapi.StationActions, Controls, Enroller):
// sessions, the turn ("stop"), voices, schedules, quiet, phrases and updates.
type uiActions struct {
	c      *core
	turn   *turnRunner
	voices *voices
	sched  *schedules
	quiet  Quiet
	say    *announcer
	upd    Updates
}

// haFreshFor — an HA snapshot no older than this means HA is connected: two snapshot periods (inventory.Period, 30 s).
const haFreshFor = time.Minute

func (p uiRead) Overview() uiapi.Overview {
	now := time.Now()
	out := uiapi.Overview{At: now.UTC(), Hub: p.hubBlock(now), Stations: []uiapi.Station{}}
	bundle := p.upd.Bundle()
	for _, st := range p.c.reg.List() {
		out.Stations = append(out.Stations, p.stationBlock(st, bundle))
	}
	return out
}

func (p uiRead) hubBlock(now time.Time) uiapi.HubInfo {
	b := uiapi.HubInfo{
		Version: p.cfg.Version, StartedAt: p.startedAt.UTC(), BundleVersion: p.upd.Bundle(),
		STTModel: p.cfg.SpeachesModel, TTSURL: p.cfg.TTSURL, LLMModel: p.cfg.LLMModel, LLMEffort: p.cfg.LLMEffort,
		MQTTConnected: p.c.haFace().Connected(), TurnStore: p.turn.turns.store.Name(),
		TTSFallbacks: p.out.Fallbacks(),
	}
	if r := p.out.LastSelfTest(); r != nil {
		b.SelfTest = new(uiapi.SelfTest(*r))
	}
	cached, total, warmed := p.out.PhraseStats()
	b.PhraseCache = uiapi.PhraseCache{Cached: cached, Total: total}
	if !warmed.IsZero() {
		b.PhraseCache.WarmedAt = new(warmed.UTC())
	}
	// The last turn's model takes precedence over the settings: the agent named it itself.
	if recent, _ := p.turn.turns.memory.List(context.Background(), turnlog.Query{Limit: 20}); len(recent) > 0 {
		for _, t := range recent {
			if t.Model != "" {
				b.LLMModel = t.Model
				if t.Effort != "" {
					b.LLMEffort = t.Effort
				}
				break
			}
		}
	}
	if at, n := p.inv.Status(); !at.IsZero() {
		b.InventoryAt, b.InventoryEntities = new(at.UTC()), n
		b.HAConnected = now.Sub(at) < haFreshFor
	}
	return b
}

func (p uiRead) stationBlock(st *stations.Station, bundle string) uiapi.Station {
	volumeCap, schedule := p.quiet.DND.DNDView(st)
	row := uiapi.Station{DeviceID: st.DeviceID, Name: st.Name, Room: st.Room, Timers: []uiapi.Timer{},
		Ringing: p.sched.rings.list(st.DeviceID), DND: uiapi.DND{On: p.quiet.DND.DNDOn(st.DeviceID), VolumeCap: volumeCap,
			Schedule: schedule},
		HADeviceID: p.c.haDeviceID(st.DeviceID), Noise: p.quiet.Noise.NoiseColor(st.DeviceID)}
	if at := p.quiet.Sleep.SleepTimerAt(st.DeviceID); !at.IsZero() {
		row.SleepAt = new(at.UTC())
	}
	sess, tm, tmAt := p.c.viewRow(&row)
	if sess != nil {
		p.sessionRow(&row, sess, bundle)
	}
	if tm != nil {
		row.SetReport(tmAt, tm)
	}
	if row.UpdateOfferedAt != nil && row.Outdated && (row.UpdateState == "" || row.UpdateState == "idle") {
		row.UpdateState = "offered" // the hub offered it, and the station has not started yet
	}
	for _, kind := range []string{"timer", "alarm", "reminder"} {
		for _, t := range p.sched.timersMirror.list(st.DeviceID, kind) {
			row.Timers = append(row.Timers, uiapi.Timer{ID: t.GetId(), Kind: t.GetKind(), Label: t.GetLabel(),
				FiresAt: t.GetAt().AsTime().UTC(), Weekdays: t.GetWeekdays(), Ringing: t.GetRinging(),
				Owner: p.sched.scheduleOwnerName(st.DeviceID, t.GetId())})
		}
	}
	return row
}

// sessionRow — the station's live session in an overview row: since when it is connected, the
// firmware, whether it is outdated and when it was offered a bundle.
func (p uiRead) sessionRow(row *uiapi.Station, sess *stationSession, bundle string) {
	row.Online = true
	row.ConnectedSince = new(sess.since.UTC())
	row.Firmware = sess.fw
	row.Outdated = p.upd.Newer(bundle, sess.fw)
	if at := sess.lastOffer(); !at.IsZero() {
		row.UpdateOfferedAt = new(at.UTC())
	}
}

func (p uiRead) History(deviceID string) ([]uiapi.HistoryPoint, bool) { return p.c.history(deviceID) }

func (p uiRead) Turns() (turnlog.Store, uiapi.TurnMemory) {
	return p.turn.turns.store, p.turn.turns.memory
}

func (p uiRead) Logs(limit int, deviceID string, minError bool) []uiapi.LogLine {
	return p.logs.newest(limit, deviceID, minError)
}

func (p uiRead) Voices() uiapi.VoiceSettings {
	th, mg := p.voices.voiceThresholds()
	return uiapi.VoiceSettings{Enrollments: p.voices.enrollmentStatus(), Threshold: th, Margin: mg,
		SamplesNeeded: enrollSamples, ChildScore: p.voices.childScore(), ChildByVoice: !p.cfg.ChildByVoiceOff}
}

func (p uiActions) Announce(ctx context.Context, deviceIDs []string, a uiapi.Announcement) ([]string, error) {
	want := map[string]bool{}
	for _, id := range deviceIDs {
		want[id] = true
	}
	var targets []*stationSession
	for _, s := range p.c.onlineInOrder() {
		if len(want) == 0 || want[s.st.DeviceID] {
			targets = append(targets, s)
		}
	}
	if len(targets) == 0 {
		return nil, uiapi.WithStatus(http.StatusConflict, errors.New("нет подходящих станций онлайн"))
	}
	names, errs := p.say.announceAll(ctx, targets, "announce",
		announcement{text: a.Text, chime: a.Chime, expectReply: a.ExpectReply})
	if len(names) == 0 {
		if allDND(errs) {
			return nil, uiapi.WithStatus(http.StatusConflict, errors.Join(errs...))
		}
		return nil, errors.Join(errs...)
	}
	return names, nil
}

func (p uiActions) Send(deviceID string, dn *stationv1.Downlink) error {
	return p.c.sendToStation(deviceID, dn)
}

func (p uiActions) Listen(deviceID string) error {
	return p.c.sendToStation(deviceID, &stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: listenCommand()}})
}

func (p uiActions) Stop(deviceID string) error {
	var targets []*stationSession
	if deviceID == "" {
		targets = p.c.onlineInOrder()
	} else if s := p.c.snapshotSession(deviceID); s != nil {
		targets = []*stationSession{s}
	}
	if len(targets) == 0 {
		return errOffline
	}
	for _, s := range targets {
		p.turn.stopEverything(s)
	}
	return nil
}

func (p uiActions) OfferUpdate(ctx context.Context, deviceID string) error {
	s := p.c.snapshotSession(deviceID)
	if s == nil {
		return errOffline
	}
	// The person is asking now: the pause between repeats does not apply here.
	return p.upd.OfferNow(ctx, s)
}

func (p uiActions) AlarmControl(ctx context.Context, deviceID, timerID string, action stationv1.AlarmAction, snooze time.Duration, source string) error {
	return p.sched.alarmControlDevice(ctx, deviceID, timerID, action, snooze, source)
}

func (p uiActions) SetDND(ctx context.Context, deviceID string, on bool, source string) error {
	return p.quiet.DND.SetDND(ctx, deviceID, on, source)
}

func (p uiActions) SleepTimer(ctx context.Context, deviceID string, after time.Duration) error {
	s := p.c.snapshotSession(deviceID)
	if s == nil {
		return errOffline
	}
	p.quiet.Sleep.SetSleepTimer(ctx, s.st, after)
	return nil
}

func (p uiActions) Noise(ctx context.Context, deviceID, color string) error {
	s := p.c.snapshotSession(deviceID)
	if s == nil {
		return errOffline
	}
	if color == "" {
		p.quiet.Noise.StopNoise(deviceID, true)
		return nil
	}
	if err := p.quiet.Noise.StartNoise(ctx, s.st, s.send, color); err != nil {
		return uiapi.WithStatus(http.StatusBadRequest, err)
	}
	return nil
}

func (p uiActions) StartEnrollment(ctx context.Context, deviceID, name string, rewrite bool) error {
	err := p.voices.StartEnrollment(ctx, deviceID, name, rewrite)
	if errors.Is(err, errBadName) {
		return uiapi.WithStatus(http.StatusBadRequest, err)
	}
	return err
}

func (p uiActions) CancelEnrollment(deviceID string) bool { return p.voices.CancelEnrollment(deviceID) }

func (p uiActions) ForgetPerson(ctx context.Context, id, source string) error {
	_, err := p.voices.forgetPerson(ctx, id, source)
	return err
}
