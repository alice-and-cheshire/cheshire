package main

// spotify.go — the hub's music: Spotify accounts and Soloist. Accounts live in the hub's store
// (state.spotify, docs/architecture.md §4.3); without a store, in SPOTIFY_DATA_DIR/accounts.json.

import (
	"context"
	"log/slog"
	"net/http"
	"os"

	"github.com/alice-and-cheshire/cheshire/internal/hub"
	"github.com/alice-and-cheshire/cheshire/internal/hub/music"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/store/hubstate"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"

	"google.golang.org/adk/v2/tool"
)

// soloistBinary — the headless Spotify client in the hub image (the same path as music.supervisor).
// It is proprietary and goes into the image only if it is in out/ at build time: without it music
// is "not configured", as without SPOTIFY_CLIENT_ID.
const soloistBinary = "/usr/local/bin/soloist"

// newSpotify — music, if it is configured; nil means off (its MountUI answers the UI with «не
// настроен», the tools with «не настроен»). Built before the hub: the hub gets it in hub.Deps.Music.
// guard — who may start linking (/spotify/login): a UI login with the admin role.
func newSpotify(log *slog.Logger, cfg hub.Config, accounts *hubstate.Adapter, guard func(http.Handler) http.Handler,
	metrics *telemetry.Metrics) (*music.Auth, *music.Spotify) {
	sc := cfg.Spotify
	auth := music.NewAuthWith(sc.ClientID, sc.ClientSecret, sc.PublicURL, sc.DataDir, accounts)
	if _, err := os.Stat(soloistBinary); auth != nil && err != nil {
		log.Warn("Spotify is configured, but the Soloist binary is not in this image: music is off", "path", soloistBinary)
		auth = nil
	}
	if auth == nil {
		return nil, nil
	}
	auth.Guard = guard
	return auth, music.New(auth, sc.SoloistKey, log, metrics)
}

// startSpotify — music over the hub's stations, if there is music.
func startSpotify(ctx context.Context, log *slog.Logger, auth *music.Auth, spot *music.Spotify, stations musicStations) {
	if spot != nil {
		spot.Start(ctx, stations)
		log.Info("Spotify is running", "accounts", len(auth.Accounts().List()), "linked", auth.Accounts().Linked(), "redirect_uri", auth.RedirectURI())
	}
}

// musicStations — the hub's stations as music sees them (music.Stations): the registry, the hub's
// live sessions, the turn's station and person from the tool's ctx.
type musicStations struct {
	reg    *stations.Registry
	hub    *hub.Hub
	router *hub.TurnRouter
}

func (m musicStations) List() []music.StationInfo {
	list := m.reg.List()
	out := make([]music.StationInfo, 0, len(list))
	for _, st := range list {
		out = append(out, music.StationInfo{DeviceID: st.DeviceID, Name: st.Name})
	}
	return out
}

// Online — the station's live session; a nil from the hub stays a nil music interface (interface to interface).
func (m musicStations) Online(deviceID string) music.Station { return m.hub.Link(deviceID) }

func (m musicStations) TurnDevice(ctx context.Context) string {
	if st := m.router.TurnStation(ctx); st != nil {
		return st.DeviceID
	}
	return ""
}

// TurnPerson — the person of the turn recognised by voice: music picks the Spotify account by it.
func (m musicStations) TurnPerson(ctx context.Context) string {
	id, _, _ := m.router.TurnPerson(ctx)
	return id
}

// Person — the person's name (voice profile).
func (m musicStations) Person(id string) (string, bool) { return m.router.Person(id) }

// spotifyStatus — music in the UI overview (uiapi.MusicStatus).
type spotifyStatus struct{ spot *music.Spotify }

func (s spotifyStatus) Spotify() uiapi.Spotify {
	ms := s.spot.Status()
	out := uiapi.Spotify{Configured: ms.Configured, Linked: ms.Linked, Accounts: ms.Accounts, Streams: []uiapi.SpotifyStream{}}
	if !ms.UpdatedAt.IsZero() {
		out.UpdatedAt = new(ms.UpdatedAt.UTC())
	}
	for _, st := range ms.Streams {
		out.Streams = append(out.Streams, uiapi.SpotifyStream{DeviceID: st.DeviceID, AccountID: st.AccountID,
			Device: st.Device, Personal: st.Personal, Running: st.Running,
			Playing: st.Playing, FramesSent: st.FramesSent, FramesDropped: st.FramesDropped, Restarts: st.Restarts})
	}
	return out
}

// spotifyTools — music tools for the agent (without music, tools that answer "not configured").
// They need stations only during a turn: startSpotify hands them to music after the hub is built.
func spotifyTools(log *slog.Logger, spot *music.Spotify) []tool.Tool {
	tools, err := music.Tools(spot)
	if err != nil {
		log.Warn("spotify tools unavailable", "err", err)
	}
	return tools
}
