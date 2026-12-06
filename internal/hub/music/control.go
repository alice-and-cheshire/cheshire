// control.go — controlling what plays: a pause on the stop word and the local remote. Everything
// goes through the Web API to the station's Soloist Connect device (one place that finds the
// device: findDevice). Errors here reach the model and the UI, so they are in Russian.
package music

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
)

// controlTimeout — the ceiling of one Web API action outside a turn.
const controlTimeout = 10 * time.Second

// errNotLinked — Spotify is not linked (no token).
var errNotLinked = errors.New("Spotify не привязан")

// DeviceName — the station's Connect device name (soloist --device-name = the registry).
func (s *Spotify) DeviceName(deviceID string) string {
	for _, st := range s.stations.List() {
		if st.DeviceID == deviceID {
			return st.Name
		}
	}
	short := deviceID
	if len(short) > 8 {
		short = short[:8]
	}
	return "Cheshire " + short
}

// findDevice — the id of the bundle's Connect device in account api.
func (s *Spotify) findDevice(ctx context.Context, api WebAPI, key bundleKey) (string, error) {
	name := s.bundleName(key)
	devices, err := api.Devices(ctx)
	if err != nil {
		return "", err
	}
	for _, d := range devices {
		if name != "" && d.Name == name {
			return d.ID, nil
		}
	}
	if key.personal() {
		return "", fmt.Errorf("устройство Spotify Connect «%s» не вошло в аккаунт (его не подключили к колонкам или Soloist ещё стартует)", name)
	}
	return "", fmt.Errorf("устройство Spotify Connect «%s» не найдено (Soloist ещё стартует?)", name)
}

// stationAccount — whose music to control on the station: whoever it belongs to now, otherwise the
// default account.
func (s *Spotify) stationAccount(station string) (musicaccounts.Account, bool) {
	if id := s.ownerOf(station); id != "" {
		if acc, ok := s.accounts.Get(id); ok {
			return acc, true
		}
	}
	return s.accounts.Default()
}

// control — a Web API action on the station's device, with the account of whoever's music is on it.
func (s *Spotify) control(ctx context.Context, station, action string) error {
	acc, ok := s.stationAccount(station)
	if !ok {
		return errNotLinked
	}
	return s.controlAs(ctx, station, acc, action)
}

func (s *Spotify) controlAs(ctx context.Context, station string, acc musicaccounts.Account, action string) error {
	api := s.api(acc.ID)
	if api == nil {
		return errNotLinked
	}
	key := keyFor(station, acc)
	if key.personal() && s.route(acc.ID) != station {
		return fmt.Errorf("на этой колонке сейчас не играет музыка аккаунта «%s»", acc.Label())
	}
	id, err := s.findDevice(ctx, api, key)
	if err != nil {
		return err
	}
	return api.Control(ctx, action, id)
}

// kickCh — (created under the lock) the signal that the bundle's MEDIA stream died.
func (s *Spotify) kickCh(key bundleKey) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch, ok := s.kick[key]; ok {
		return ch
	}
	ch := make(chan struct{}, 1)
	s.kick[key] = ch
	return ch
}

func (s *Spotify) setMediaStream(station string, streamID uint32, key bundleKey) {
	s.mu.Lock()
	s.mediaStream[station] = mediaRef{streamID: streamID, key: key}
	s.mu.Unlock()
}

// dropMediaStream — the stream of bundle key on the station was closed by the station itself.
func (s *Spotify) dropMediaStream(station string, streamID uint32) {
	s.mu.Lock()
	if m, ok := s.mediaStream[station]; ok && m.streamID == streamID {
		delete(s.mediaStream, station)
	}
	s.mu.Unlock()
}

// OnMediaStopped — the speaker turned off the MEDIA stream (the stop word «стоп»/«хватит»/«пауза»:
// PlaybackFinished Interrupted). The local output is dead, but Soloist keeps playing into the FIFO,
// so Spotify's cloud state falsely says "playing". We pause the device of the bundle the stream
// belongs to and kick its pump to drop the stream (resume opens a fresh one, without the idle wait).
//
// starved — the speaker took the stream down itself because the sound stopped arriving: Soloist
// stumbled on the CDN (Mini 1, 2026-11-08). The person stopped nothing, and a pause turned a short
// hiccup into silence until a new request. In that case the stream is only dropped.
func (s *Spotify) OnMediaStopped(deviceID string, streamID uint32, starved bool) {
	s.mu.Lock()
	m, ok := s.mediaStream[deviceID]
	if !ok || m.streamID != streamID {
		// Not our stream (the TTS live stream from the stop word goes first, an earcon, an earlier
		// reap): do NOT touch the map: the real MEDIA one after it must match (2026-10-27: a delete on
		// any event ate the entry before the MEDIA pause).
		s.mu.Unlock()
		return
	}
	delete(s.mediaStream, deviceID)
	s.mu.Unlock()

	select {
	case s.kickCh(m.key) <- struct{}{}:
	default:
	}
	if starved {
		s.log.Warn("spotify: station stopped stream due to no audio, waiting for Soloist, not pausing",
			"station", s.DeviceName(deviceID))
		return
	}
	pause := s.pause
	if pause == nil {
		pause = s.pauseSoloist
	}
	go pause(deviceID)
}

// pauseSoloist — a pause on the station's Connect device (of the account whose music is on it).
func (s *Spotify) pauseSoloist(deviceID string) {
	ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
	defer cancel()
	name := s.DeviceName(deviceID)
	if err := s.control(ctx, deviceID, "pause"); err != nil {
		if !errors.Is(err, errNotLinked) {
			s.log.Warn("spotify: stop word, pause failed", "station", name, "err", err)
		}
		return
	}
	s.log.Info("spotify: stop word, Soloist paused", "station", name)
}

// voiceActions — a remote word → a Web API action.
var voiceActions = map[string]string{"next": "next", "prev": "previous", "resume": "resume", "pause": "pause"}

// OnVoiceCommand — a word of the local remote (the command model): carried out through the Web API
// on the station's device. The speaker has already applied the volume itself (louder/quieter come
// here only for the log). Like puts the current track into the «Любимые треки» of the account whose
// music plays on the station: the remote does not recognise voices. Does not block.
func (s *Spotify) OnVoiceCommand(deviceID, command string) {
	go s.voiceCommand(deviceID, command)
}

func (s *Spotify) voiceCommand(deviceID, command string) {
	ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
	defer cancel()
	acc, ok := s.stationAccount(deviceID)
	api := s.api(acc.ID)
	if !ok || api == nil {
		return
	}
	switch command {
	case "louder", "quieter":
		return
	case "like", "dislike":
		np, err := api.NowPlaying(ctx)
		if err != nil || np == nil || np.Item.URI == "" {
			s.log.Warn("remote: nothing to like", "cmd", command, "err", err)
			return
		}
		if command == "like" {
			err = api.Like(ctx, np.Item.URI)
		} else {
			err = api.Unlike(ctx, np.Item.URI)
		}
		if err != nil {
			s.log.Warn("remote: like failed", "err", err)
			return
		}
		s.log.Info("remote: like", "cmd", command, "track", np.TrackString())
		return
	}
	action := voiceActions[command]
	if action == "" {
		return
	}
	if err := s.controlAs(ctx, deviceID, acc, action); err != nil {
		s.log.Warn("remote: command failed", "cmd", command, "err", err)
		return
	}
	s.log.Info("remote: command", "cmd", command, "station", s.DeviceName(deviceID))
}
