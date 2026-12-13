// followup.go — the end of an answer: the stop word, an answer that finished, and the dialogue continuation window.
package hub

import (
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"

	"google.golang.org/protobuf/types/known/durationpb"
)

// followupWindow — how long the station listens for a continuation after the answer without the
// wake word (design §5.1; on the speaker the same window serves as the turn's give-up). A person
// needs to hear the question, understand it and start a phrase: 5 s was not enough.
const followupWindow = 8 * time.Second

// followupWakeSlack — the window on the hub's clock is counted from sending StartListening; the
// station starts it a little later.
const followupWakeSlack = time.Second

// maxFollowupDepth — how many follow-up turns in a row are opened: a deeper chain is almost always
// noise ghosts (the loop of 2026-10-26: the speaker kept asking itself).
const maxFollowupDepth = 2

func (c *stationConn) onPlaybackFinished(pf *stationv1.PlaybackFinished) {
	h, device := c.h, c.sess.st.DeviceID
	// The stop word cut the MEDIA stream (Interrupted): music pauses Soloist (otherwise Spotify's
	// cloud state falsely says "playing").
	if h.music != nil && pf.Interrupted {
		go h.music.OnMediaStopped(device, pf.StreamId, pf.Starved)
	}
	if pf.StreamId != speechout.StreamID {
		h.quiet.Noise.NoiseFinished(device, pf.StreamId)
		return // the end of music has nothing to do with the dialogue
	}
	// The live stream is free: the next speaker (an announcement) may start.
	c.sess.Live().Finished()
	c.sess.answerEnded(pf.Interrupted)
	r := c.reply
	if r == nil {
		return
	}
	if pf.Interrupted {
		// The echo of our own StopStream: the turn it belongs to is already closed.
		if n := c.sess.ownStops.Load(); n > 0 {
			c.sess.ownStops.Add(-1)
			return
		}
		// The stop word: break the whole turn, not only what is already in the speaker's buffer.
		c.cancelReply(errStopWord)
		return
	}
	// The answer finished: if the agent asked something back, open the continuation window (stock
	// dialogue mode: the speaker listens without the wake word). The chain depth is limited.
	if !r.expect.CompareAndSwap(true, false) {
		return
	}
	if c.followupDepth >= maxFollowupDepth && !r.unlimited.Load() {
		h.log.Info("follow-up: chain closed", "device", device, "depth", c.followupDepth)
		return
	}
	c.sendAsync(&stationv1.Command{
		CommandId: cmdListen,
		Kind: &stationv1.Command_Listen{Listen: &stationv1.StartListening{
			Window: durationpb.New(followupWindow),
			Reason: stationv1.ListenReason_LISTEN_REASON_FOLLOWUP,
		}},
	})
	c.followupUntil = time.Now().Add(followupWindow + followupWakeSlack)
	h.metrics.Turns().AddFollowup(c.ctx, c.sess.st.Name, "opened")
	h.log.Info("follow-up: listening window opened",
		"device", device, "window", followupWindow.String(), "depth", c.followupDepth+1)
}
