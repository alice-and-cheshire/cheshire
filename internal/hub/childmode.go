// childmode.go — the turn's child mode: simpler and safer answers, search without adult topics,
// no purchases and no home security (locks, alarm system); the agent does this
// (agent.Request.Child). The hub decides when it is on:
//
//   - a profile with the "child" flag is recognised (the People page): always;
//   - an adult profile is recognised: no; a name by voice is more reliable than the age
//     classifier, and a false child mode for an adult means refusing to "open the door" to the
//     owner;
//   - the voice is not recognised: by the speaker's classifier (SpeechEnded.traits) when it is
//     sure: child_score at least CHESHIRE_CHILD_SCORE (0.8; the speaker's own "child" threshold
//     is 0.6, in between is doubt, and the mode does not turn on there);
//   - no fingerprint at all (speech under a second, cut off, the speaker did not make it): the
//     mode of this speaker's previous turn, if it was a child's no more than childSticky ago: a
//     child's short «открой дверь!» right after their own question stays a child's.
//
// No fingerprint, no inherited mode, and the home has child profiles: the turn is "unverified"
// (agent.Request.Unverified): the agent gives home security and purchases only to a recognised
// voice, the rest as usual. Otherwise any short command from a child would pass as an adult's.
package hub

import (
	"context"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// defaultChildScore — the classifier confidence at which an unknown voice is a child.
const defaultChildScore = 0.8

// Why a turn is in child mode (Turn.child_mode, a metric label).
const (
	childByProfile  = "profile"
	childByVoice    = "voice"
	childByPrevious = "previous"
)

// childSticky — how long a speaker's child mode survives turns without a fingerprint.
const childSticky = 3 * time.Minute

// childMemo — the child mode of the speaker's last turn (stationSession.child).
type childMemo struct {
	mu   sync.Mutex
	mode string
	at   time.Time
}

// carry — this turn's mode taking the previous one into account: a child's mode is remembered, a
// recognised adult or a sure classifier clears it, a turn without a fingerprint inherits a fresh child's mode.
func (c *childMemo) carry(rep *turnReport, now time.Time) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case rep.childMode != "":
		c.mode, c.at = rep.childMode, now
		return rep.childMode
	case rep.speakerID != "" || rep.in.traits.GetAdultConfident():
		c.mode = ""
	case !rep.voiceprint && c.mode != "" && now.Sub(c.at) <= childSticky:
		c.at = now
		return childByPrevious
	}
	return ""
}

// childScore — the classifier threshold; 0 in Config means the default.
func (v *voices) childScore() float64 {
	if v.cfg.ChildScore > 0 {
		return v.cfg.ChildScore
	}
	return defaultChildScore
}

// childMode — whether the turn's child mode is on, and why ("" — no).
func (v *voices) childMode(rep *turnReport) string {
	switch {
	case rep.speakerID != "" && rep.speakerChild:
		return childByProfile
	case rep.speakerID != "":
		return ""
	case v.cfg.ChildByVoiceOff:
		return ""
	}
	return childByTraits(rep.in.traits, v.childScore())
}

// childByTraits — whether the speaker's classifier is sure a child is speaking.
func childByTraits(t *stationv1.SpeakerTraits, threshold float64) string {
	if t == nil || t.GetAdultConfident() || float64(t.GetChildScore()) < threshold {
		return ""
	}
	return childByVoice
}

// unverified — a turn without a recognised voice where there are children: home security and
// purchases only for a recognised adult (agent.Request.Unverified). A sure "adult" from the classifier is enough.
func (v *voices) unverified(rep *turnReport) bool {
	return rep.childMode == "" && rep.speakerID == "" && !rep.in.traits.GetAdultConfident() && v.people.Voices.HasChild()
}

// noteChildMode — child mode into the metric (by station and reason).
func (v *voices) noteChildMode(ctx context.Context, sess *stationSession, rep *turnReport) {
	if rep.childMode != "" {
		v.metrics.Features().AddChildMode(ctx, sess.st.Name, rep.childMode)
	}
}
