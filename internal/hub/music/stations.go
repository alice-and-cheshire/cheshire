// Package music is Spotify on the speakers through Soloist: the official headless Spotify client
// (developer.spotify.com/soloist) replaced librespot, whose audio keys Spotify rate-limited
// (librespot#1649). The scheme per station: pulseaudio (headless, a unix socket +
// module-pipe-sink into a 48 kHz S16LE FIFO) ← soloist (PULSE_SERVER) → the hub reads the FIFO →
// PlayStream PCM to the speaker. Control is through the Web API: Soloist shows up as an ordinary
// Connect device. The Soloist key is SOLOIST_API_KEY, Web API tokens are the accounts
// (accounts.go): a person may have their own account, the others play from the default account
// (bundles.go).
//
// Layout: supervisor.go is the process bundles, pump.go the pace and delivery of PCM, control.go
// the pause on the stop word and the remote, tools.go the agent's tools, auth.go OAuth linking,
// accounts.go the accounts, bundles.go which bundles live and whose music is on a station, uiapi.go
// the accounts in the UI. The package does not need the hub, only the stations (Stations), so music
// can be tested without gRPC sessions.
package music

import (
	"context"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// Station — the speaker's live session: where to send PCM and what to kill if writing is broken.
type Station interface {
	Send(*stationv1.Downlink) error
	// Kill drops the session: the speaker reconnects with a fresh stream.
	Kill(cause error)
}

// StationInfo — a registry station: Soloist's Connect device is named after it.
type StationInfo struct {
	DeviceID string
	Name     string
}

// Stations — what music needs from the hub.
type Stations interface {
	// List — the registry's stations in its order.
	List() []StationInfo
	// Online — the station's live session; nil if not connected.
	Online(deviceID string) Station
	// TurnDevice — the device_id of the current turn's station (from the tool's ctx); "" outside a turn.
	TurnDevice(ctx context.Context) string
	// TurnPerson — the id of the person the hub recognised by voice in the turn; "" if not
	// recognised or outside a turn. The Spotify account is chosen by it.
	TurnPerson(ctx context.Context) string
	// Person — the person's name by id; false if there is none (the UI links an account only to a live one).
	Person(id string) (string, bool)
}
