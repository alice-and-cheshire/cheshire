// light.go — the ring colour for the answer. It reaches the speaker before the answer itself and
// applies when it starts speaking: commands go in one stream, so the ring has no time to flash the
// usual colour.
package hub

import stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

// Answer colours the hub knows without the model.
const (
	lightFailure = "alarm"   // a failure
	lightDone    = "success" // a sound instead of a voice
)

// answerLight — the colour of the next answer; empty means the usual. If it did not arrive, the answer matters more than the colour.
func (tr *turnRunner) answerLight(sess *stationSession, rep *turnReport, scene string) {
	if scene == "" {
		return
	}
	rep.light = scene
	if err := sess.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		CommandId: cmdLeds,
		Kind:      &stationv1.Command_Leds{Leds: &stationv1.LedScene{Scene: scene, ForAnswer: true}},
	}}}); err != nil {
		tr.log.Debug("answer color not delivered", "device", sess.st.DeviceID, "err", err)
	}
}
