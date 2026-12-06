// announce.go — station phrases outside a turn: a fired timer, a stopped stopwatch, Announce from
// HA and the UI. A separate TTS session per phrase; the speaker has one live stream, so a phrase
// waits its turn (livestream.go): a timer that fires in the middle of an answer sounds right after
// it, not mixed in.
package hub

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// announcer — station phrases outside a turn: a fired schedule on old firmware, the stopwatch,
// Announce from HA and the UI, HA notifications, intercom, the start of a voice recording from the
// UI. Do-not-disturb silences those that are not an alarm and not an answer to a question.
type announcer struct {
	log     *slog.Logger
	metrics *telemetry.Metrics
	spans   *hubSpans
	out     *speechout.Out
	dnd     DNDSwitch
	c       *core // live sessions and the registry (notifyHA)
}

// errDND — the phrase was not played: do-not-disturb is on at the station. Russian: the UI and
// the model pass it on verbatim.
var errDND = errors.New("на станции режим «не беспокоить»")

// dndSilences — the mode silences a phrase of this kind: everything that is not an alarm, timer,
// reminder or an answer to a question.
func dndSilences(kind string) bool {
	switch kind {
	case "announce", "notify", "intercom":
		return true
	}
	return false
}

// announceTimeout — the ceiling of one phrase including the wait in the queue: the turn's answer
// before it can last up to a minute (a joke), the phrase itself seconds.
const announceTimeout = 2 * time.Minute

// announceTimer — announces a fired schedule by type (old stations that do not ring themselves):
// timer, alarm or reminder. The label is dynamic, so for the case without synthesis every phrase
// has a generic one from the cache. owner — who set it: «Глаша, напоминание: …».
func (a *announcer) announceTimer(ctx context.Context, sess *stationSession, kind, label, owner string) {
	if kind == "" {
		kind = "timer"
	}
	_ = a.announce(ctx, sess, kind, addressed(timerUtterance(kind, label), owner))
}

// timerUtterance — what to say about a fired schedule without a station ring.
func timerUtterance(kind, label string) utterance {
	switch kind {
	case "alarm":
		if label != "" {
			return utterance{Text: "Будильник! " + label + ".", Generic: phraseAlarm}
		}
		return utterance{Text: phraseAlarm}
	case "reminder":
		if label != "" {
			return utterance{Text: "Напоминание: " + label + ".", Generic: phraseReminder}
		}
		return utterance{Text: phraseReminder}
	default:
		if label != "" {
			return utterance{Text: "Время вышло: " + label + ".", Generic: phraseTimeUp}
		}
		return utterance{Text: phraseTimeUp}
	}
}

// announceStopwatch — how much the stopwatch has run.
func (a *announcer) announceStopwatch(ctx context.Context, sess *stationSession, elapsedSec int32) {
	_ = a.announce(ctx, sess, "stopwatch", utterance{Text: "Секундомер: " + rutext.Seconds(int(elapsedSec)) + "."})
}

// announce — one phrase into the station's live stream (no LLM: the texts are fixed, numbers come
// from rutext.Seconds with the right cases). ctx — the session's or the request's: a dropped
// connection cancels it. kind — announce | notify | intercom | timer | alarm | reminder | stopwatch
// (metric and span).
func (a *announcer) announce(ctx context.Context, sess *stationSession, kind string, u utterance) error {
	ctx, cancel := context.WithTimeout(ctx, announceTimeout)
	defer cancel()
	ctx, span := a.spans.tracer().Start(ctx, "announce",
		trace.WithAttributes(attrStation(sess.st.Name), attribute.String("cheshire.announce.kind", kind)))
	defer span.End()
	if dndSilences(kind) && a.dnd.DNDOn(sess.st.DeviceID) {
		span.SetAttributes(attribute.Bool("cheshire.dnd", true))
		a.metrics.Features().AddDNDDropped(ctx, sess.st.Name, kind)
		a.log.InfoContext(ctx, "announcement dropped: do not disturb", "device", sess.st.DeviceID, "kind", kind, "text", u.Text)
		return errDND
	}
	res, err := a.out.Say(ctx, sess, u)
	if res.Fallback != "" {
		span.SetAttributes(attribute.String("cheshire.tts.fallback", res.Fallback))
	}
	// An error sound or a generic phrase instead of the text means the message did not get through,
	// although the speaker was not silent: for the caller (Announce from HA) that is an error. The
	// same phrase from the cache means it did get through.
	if err != nil && res.Fallback != speechout.FallbackCached {
		spanError(span, err)
		a.log.ErrorContext(ctx, "event announcement", "device", sess.st.DeviceID, "kind", kind, "text", u.Text, "err", err)
		return err
	}
	a.metrics.Ops().AddAnnouncement(ctx, sess.st.Name, kind)
	a.log.InfoContext(ctx, "event announcement", "device", sess.st.DeviceID, "kind", kind, "text", u.Text, "fallback", res.Fallback)
	return nil
}
