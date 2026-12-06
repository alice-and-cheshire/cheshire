package telemetry

import (
	"context"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/metric"
)

// Features is what the hub does by itself, without the model: synthesis fallback, self-check,
// "do not disturb", alarm rings, HA notifications, people's voices, the sleep timer and noise.
type Features struct {
	ttsFallback     metric.Int64Counter
	phraseCache     metric.Float64Gauge
	selftestOK      metric.Float64Gauge
	selftestLatency metric.Float64Gauge
	selftestLast    metric.Float64Gauge
	dndActive       metric.Float64Gauge
	dndDropped      metric.Int64Counter
	alarmsRinging   metric.Float64Gauge
	alarmStops      metric.Int64Counter
	alarmControls   metric.Int64Counter
	notifications   metric.Int64Counter
	speakerMatches  metric.Int64Counter
	speakerTraits   metric.Int64Counter
	childMode       metric.Int64Counter
	personalMemory  metric.Int64Counter
	voiceProfiles   metric.Float64Gauge
	enrollments     metric.Int64Counter
	sleepTimers     metric.Int64Counter
	noise           metric.Int64Counter
}

func (f *Features) init(b *builder) {
	f.ttsFallback = b.counter("hub.tts.fallback", "Phrases the synthesis gave no audio for, by what played instead (cached, generic, earcon)")
	f.phraseCache = b.floatGauge("hub.phrase_cache.entries", "Fixed phrases in the cache, by state (cached, missing)", "")
	f.selftestOK = b.floatGauge("hub.selftest.ok", "Last self-test result by stage (tts, stt, roundtrip): 1 ok, 0 failed", "")
	f.selftestLatency = b.floatGauge("hub.selftest.latency", "Duration of the last self-test stage", "s")
	f.selftestLast = b.floatGauge("hub.selftest.last_run.timestamp", "Unix time of the last self-test", "s")
	f.dndActive = b.floatGauge("hub.dnd.active", "Do-not-disturb mode of a station: 1 on, 0 off", "")
	f.dndDropped = b.counter("hub.dnd.dropped", "Announcements and notifications dropped because of do-not-disturb, by kind")
	f.alarmsRinging = b.floatGauge("hub.alarms.ringing", "Alarms, timers and reminders ringing on a station right now", "")
	f.alarmStops = b.counter("hub.alarms.stopped", "Ringing alarms that ended, by kind, who stopped them and whether snoozed")
	f.alarmControls = b.counter("hub.alarm.controls", "Stop and snooze commands the hub sent, by action and source")
	f.notifications = b.counter("hub.notifications", "Home Assistant notifications by outcome (spoken, dnd, failed, offline)")
	f.speakerMatches = b.counter("hub.speaker.matches", "Turns by speaker recognition result (known, unknown, no_voiceprint)")
	f.speakerTraits = b.counter("hub.speaker.traits", "Turns with the station's age/gender estimate, by child and female")
	f.childMode = b.counter("hub.child_mode", "Turns answered in child mode, by reason (profile, voice)")
	f.personalMemory = b.counter("hub.personal_memory", "Personal memory changes by voice, by action (saved, forgotten)")
	f.voiceProfiles = b.floatGauge("hub.voice.profiles", "Stored voice profiles", "")
	f.enrollments = b.counter("hub.voice.enrollments", "Voice enrollments by outcome (saved, abandoned)")
	f.sleepTimers = b.counter("hub.sleep_timer", "Sleep timers by event (set, fired, cancelled)")
	f.noise = b.counter("hub.noise.streams", "Noise streams started, by color")
}

func (b *builder) floatGauge(name, desc, unit string) metric.Float64Gauge {
	g, err := b.meter.Float64Gauge(name, metric.WithDescription(desc), metric.WithUnit(unit))
	b.errs = append(b.errs, err)
	return g
}

// AddTTSFallback: synthesis gave no audio; kind is what played instead: cached | generic | earcon.
func (f *Features) AddTTSFallback(ctx context.Context, station, kind string) {
	f.ttsFallback.Add(ctx, 1, attrs("station", station, "kind", kind))
}

// SetPhraseCache records how many fixed phrases are cached and how many are not yet.
func (f *Features) SetPhraseCache(ctx context.Context, cached, missing int) {
	f.phraseCache.Record(ctx, float64(cached), attrs("state", "cached"))
	f.phraseCache.Record(ctx, float64(missing), attrs("state", "missing"))
}

// RecordSelfTest records the outcome of a self-check stage (tts | stt | roundtrip) and its duration.
func (f *Features) RecordSelfTest(ctx context.Context, stage string, ok bool, d time.Duration) {
	f.selftestOK.Record(ctx, boolValue(ok), attrs("stage", stage))
	f.selftestLatency.Record(ctx, d.Seconds(), attrs("stage", stage))
}

// SetSelfTestRun records when the self-check last ran.
func (f *Features) SetSelfTestRun(ctx context.Context, at time.Time) {
	f.selftestLast.Record(ctx, float64(at.Unix()))
}

// SetDND records a station's "do not disturb" mode.
func (f *Features) SetDND(ctx context.Context, station string, on bool) {
	f.dndActive.Record(ctx, boolValue(on), attrs("station", station))
}

// AddDNDDropped: a phrase did not play because of "do not disturb"; kind is announce | notify | intercom.
func (f *Features) AddDNDDropped(ctx context.Context, station, kind string) {
	f.dndDropped.Add(ctx, 1, attrs("station", station, "kind", kind))
}

// SetAlarmsRinging records how many schedules are ringing on a station.
func (f *Features) SetAlarmsRinging(ctx context.Context, station string, n int) {
	f.alarmsRinging.Record(ctx, float64(n), attrs("station", station))
}

// AddAlarmStopped: a ring ended; by is button | voice | hub | timeout (as the station sent it).
func (f *Features) AddAlarmStopped(ctx context.Context, station, kind, by string, snoozed bool) {
	s := "false"
	if snoozed {
		s = "true"
	}
	f.alarmStops.Add(ctx, 1, attrs("station", station, "kind", orUnknown(kind), "by", orUnknown(by), "snoozed", s))
}

// AddAlarmControl: the hub sent stop or snooze; source is voice | tool | ui | mqtt.
func (f *Features) AddAlarmControl(ctx context.Context, station, action, source string) {
	f.alarmControls.Add(ctx, 1, attrs("station", station, "action", action, "source", source))
}

// AddNotification counts an HA notification: outcome spoken | dnd | failed | offline.
func (f *Features) AddNotification(ctx context.Context, station, outcome string) {
	f.notifications.Add(ctx, 1, attrs("station", station, "outcome", outcome))
}

// AddSpeakerMatch records who spoke in a turn: known | unknown | no_voiceprint.
func (f *Features) AddSpeakerMatch(ctx context.Context, station, result string) {
	f.speakerMatches.Add(ctx, 1, attrs("station", station, "result", result))
}

// AddSpeakerTraits counts a turn with a gender and age estimate from the station. Only a count
// per station: who exactly is never recorded anywhere.
func (f *Features) AddSpeakerTraits(ctx context.Context, station string, child, female bool) {
	f.speakerTraits.Add(ctx, 1, attrs("station", station, "child", strconv.FormatBool(child), "female", strconv.FormatBool(female)))
}

// AddChildMode counts a turn in child mode; reason is profile (the profile flag) | voice (the classifier).
func (f *Features) AddChildMode(ctx context.Context, station, reason string) {
	f.childMode.Add(ctx, 1, attrs("station", station, "reason", reason))
}

// AddPersonalMemory: a person remembered or forgot something about themselves (saved |
// forgotten). Who and what is not recorded.
func (f *Features) AddPersonalMemory(ctx context.Context, action string) {
	f.personalMemory.Add(ctx, 1, attrs("action", action))
}

// SetVoiceProfiles records how many voices the hub knows.
func (f *Features) SetVoiceProfiles(ctx context.Context, n int) {
	f.voiceProfiles.Record(ctx, float64(n))
}

// AddEnrollment: a voice enrollment ended: saved | abandoned.
func (f *Features) AddEnrollment(ctx context.Context, outcome string) {
	f.enrollments.Add(ctx, 1, attrs("outcome", outcome))
}

// AddSleepTimer counts sleep timer events: set | fired | cancelled.
func (f *Features) AddSleepTimer(ctx context.Context, station, event string) {
	f.sleepTimers.Add(ctx, 1, attrs("station", station, "event", event))
}

// AddNoise: noise was switched on at a station: white | pink | brown.
func (f *Features) AddNoise(ctx context.Context, station, color string) {
	f.noise.Add(ctx, 1, attrs("station", station, "color", color))
}
