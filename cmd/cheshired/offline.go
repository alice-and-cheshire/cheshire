// offline.go: the speaker was called, but there is no hub. The turn used to open as usual, the ring
// lit up "listening", the person finished the phrase and got silence and a red error:
// from the outside that is indistinguishable from a breakdown. Now there is a short "no connection" signal right away
// and an amber pulse, and the turn is closed: there will be nobody to answer it.
package main

import (
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/ringtone"
)

const (
	// offlineGrace is how long the hub may be gone before the speaker says "no connection":
	// a turn survives a short session break (the uplink journal resends it after a reconnect).
	offlineGrace = 2 * time.Second
	// offlineSignalFor is how long the amber pulse stays on after the signal.
	offlineSignalFor = 3 * time.Second
	// offlineLead is the silence before the signal: audiod's output opens from zero.
	offlineLead = ringtone.Rate * 80 / 1000
)

// hubUnreachable decides to say there is no connection: the hub has been gone longer than offlineGrace.
// A zero offlineSince means the tick has not noticed the break yet, so it is younger than a second.
func hubUnreachable(connected bool, offlineSince, now time.Time) bool {
	return !connected && !offlineSince.IsZero() && now.Sub(offlineSince) >= offlineGrace
}

// offlineTurn: a turn started (wake, button, follow-up): without a hub, the signal and a cancel
// of the turn. true means the turn was cancelled.
func (d *daemon) offlineTurn(turnID uint32) bool {
	now := d.now()
	connected := d.up.Connected()
	d.mu.Lock()
	since := d.offlineSince
	d.mu.Unlock()
	if !hubUnreachable(connected, since, now) {
		return false
	}
	d.log.Warn("hub unreachable: turn cancelled, station signals no connection",
		"turn", turnID, "offline_for", now.Sub(since).Round(time.Second))
	d.aud.StopListening(turnID, stationv1.EndReason_END_REASON_CANCELLED)
	d.signalOffline(now)
	return true
}

// signalOffline plays the "no connection" signal and shows the amber pulse of the ring for offlineSignalFor.
func (d *daemon) signalOffline(now time.Time) {
	d.mu.Lock()
	d.offlineUntil = now.Add(offlineSignalFor)
	d.mu.Unlock()
	d.playClip(ringtone.Once(ringtone.Offline(), offlineLead))
	d.refreshScene()
}
