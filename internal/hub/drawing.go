// drawing.go — the agent's drawing lives together with the answer: it appears while the model
// answers and goes dark when the answer has finished playing. The duration cannot be named up
// front: the model learns the answer's length later than it draws. So the speaker gets a ceiling,
// and the hub sends the end when it sees the end of the answer. If the connection drops or the hub
// restarts, the drawing goes dark at the ceiling and the clock returns.
package hub

import (
	"errors"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

const (
	// drawingCeiling — answers do not play longer: the longest, a joke, runs up to a minute.
	drawingCeiling = 90 * time.Second
	// drawingTail — how long the drawing stays on after the answer: the eye does not reach the display at once.
	drawingTail = 3 * time.Second
	// drawingAtLeast — how long the drawing stays on in total. «Вот котик» plays for a second, but
	// the person asked to look at the cat.
	drawingAtLeast = 10 * time.Second
)

var (
	errNoTurnStation = errors.New("станция хода неизвестна") // Russian: the model reads it
)

// answerEnded — the answer finished playing or was cut off (a new turn, the stop word). Called
// from the connection loop, so the write to the station bypasses it.
func (sess *stationSession) answerEnded(interrupted bool) {
	at := sess.drawnAt.Swap(0)
	if at == 0 {
		return
	}
	var after time.Duration
	if !interrupted {
		after = max(drawingTail, drawingAtLeast-time.Since(time.Unix(0, at)))
	}
	go sess.sendDrawingEnd(after)
}

// endDrawing — the drawing goes dark after `after`, whatever it was on for.
func (sess *stationSession) endDrawing(after time.Duration) {
	sess.drawnAt.Store(0)
	sess.sendDrawingEnd(after)
}

func (sess *stationSession) sendDrawingEnd(after time.Duration) {
	_ = sess.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Display{Display: &stationv1.DisplayShow{
		Expire:     true,
		DurationMs: int32(after.Milliseconds()),
	}}})
}
