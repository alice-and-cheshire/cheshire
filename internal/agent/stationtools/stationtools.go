// Package stationtools holds the agent's tools that need a Cheshire station: timer,
// stopwatch, alarm, reminder, volume, display and drawing. Commands go to the
// current turn's station through callbacks the hub sets (Send, List): the agent only needs
// to know it was delivered, not a session client. The agent core does not need the station, so they
// live apart from it.
package stationtools

import (
	"fmt"
	"time"
)

// Turn state keys that the agent (Run) writes and the tools read.
const (
	// StateDisplay tells whether the turn's station has a display (Request.Display).
	StateDisplay = "has_display"
	// StateHeard is what the person said in this turn, without the station's notes: those must not stand in for their requests.
	StateHeard = "heard"
)

// nowID is a short timer id suffix: collisions do no harm, uniqueness
// within one station is enough.
func nowID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano()%1e6)
}
