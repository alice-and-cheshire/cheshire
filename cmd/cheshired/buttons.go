// buttons.go: the case buttons: gesture → speaker action, plus an event to the hub.
// The decision is a pure function, routeButton: what each button does is tested without
// evdev and without the daemon.
package main

import (
	"context"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/alarm"
	"github.com/alice-and-cheshire/cheshire/internal/station/input"
)

// buttonAction is what the speaker does by itself, before the hub.
type buttonAction int

const (
	actNone       buttonAction = iota
	actToggleMute              // mute: microphone on/off
	actListen                  // action: open the microphone without a wake word
	actStopAll                 // double action: stop everything that is playing
	actVolumeUp                // +volumeStep
	actVolumeDown              // −volumeStep
	actStopRing                // ring: stop
	actSnoozeRing              // ring: snooze for alarm.DefaultSnooze
)

// volumeStep is the volume buttons' step, as in the stock firmware.
const volumeStep = 10

// routeButton is the local reaction to a gesture. A long "action" does nothing yet
// (assistant settings, phase 6), but the hub still sees it as an event. While something rings,
// the action button is the alarm button: a press stops it, a long press snoozes.
func routeButton(p input.Press, ringing bool) buttonAction {
	if ringing && p.Button == input.ButtonAction {
		switch p.Gesture {
		case input.GesturePress, input.GestureDouble:
			return actStopRing
		case input.GestureLong:
			return actSnoozeRing
		}
	}
	switch {
	case p.Button == input.ButtonMute && p.Gesture == input.GesturePress:
		return actToggleMute
	case p.Button == input.ButtonAction && p.Gesture == input.GesturePress:
		return actListen
	case p.Button == input.ButtonAction && p.Gesture == input.GestureDouble:
		return actStopAll
	case p.Button == input.ButtonVolumeUp && p.Gesture == input.GesturePress:
		return actVolumeUp
	case p.Button == input.ButtonVolumeDown && p.Gesture == input.GesturePress:
		return actVolumeDown
	}
	return actNone
}

// onButton runs the action and sends an event to the hub (HA sees every press, even without an action).
func (d *daemon) onButton(p input.Press) {
	d.log.Info("button", "button", p.Button, "gesture", p.Gesture)
	act := routeButton(p, d.ringer.Ringing())
	if act == actListen && d.repeatPairingCode() {
		act = actNone // the speaker is waiting to be paired: there is nobody to listen, the button repeats the code
	}
	switch act {
	case actStopRing:
		d.ringer.Stop("", alarm.ByButton)
	case actSnoozeRing:
		d.ringer.Snooze("", alarm.ByButton, alarm.DefaultSnooze)
	case actToggleMute:
		d.toggleMute()
	case actListen:
		d.startListening(stationv1.ListenReason_LISTEN_REASON_BUTTON, 0)
	case actStopAll:
		d.aud.Stop(&stationv1.StopStream{StreamId: 0})
	case actVolumeUp:
		d.volumeDelta(+volumeStep)
	case actVolumeDown:
		d.volumeDelta(-volumeStep)
	}
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_Button{Button: &stationv1.ButtonPressed{
		Button: string(p.Button), Gesture: stationv1.Gesture(p.Gesture),
	}}})
}

// runInput: buttons/sensor: gestures go to the hub, mute silences the microphone locally.
func (d *daemon) runInput(ctx context.Context) {
	mgr := input.NewManager(input.DefaultDeviceMap())
	mgr.OnPress(d.onButton)
	if err := mgr.Start(ctx); err != nil {
		d.log.Warn("buttons unavailable", "err", err)
	}
	<-ctx.Done()
}
