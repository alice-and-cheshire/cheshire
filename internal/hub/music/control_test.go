package music

import (
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/spotify"
)

// Mini 1, 2026-11-08: Soloist stumbled on the CDN and went silent, the speaker took the stream down
// after 15 s, and the hub took that for the stop word and paused Spotify. A stuck stream is only dropped.
func TestStarvedStreamIsNotPaused(t *testing.T) {
	for _, c := range []struct {
		starved, paused bool
	}{{starved: true, paused: false}, {starved: false, paused: true}} {
		s := newTestSpotify(&fakeStations{}, nil)
		paused := make(chan string, 1)
		s.pause = func(device string) { paused <- device }
		s.mu.Lock()
		key := bundleKey{station: testDevice, account: defaultAccount}
		s.mediaStream = map[string]mediaRef{testDevice: {streamID: 7, key: key}}
		s.mu.Unlock()
		kick := s.kickCh(key)

		s.OnMediaStopped(testDevice, 7, c.starved)
		select {
		case <-kick:
		case <-time.After(time.Second):
			t.Fatalf("without sound %v: the stream is not dropped, a new one will not open", c.starved)
		}
		select {
		case <-paused:
			if !c.paused {
				t.Fatal("a source hiccup was taken for a stop: Spotify is paused")
			}
		case <-time.After(100 * time.Millisecond):
			if c.paused {
				t.Fatal("the stop word did not pause Spotify")
			}
		}
		s.mu.Lock()
		_, left := s.mediaStream[testDevice]
		s.mu.Unlock()
		if left {
			t.Fatal("the taken-down stream is still recorded for the station")
		}
	}
}

func soloistDevices() []spotify.Device {
	return []spotify.Device{{ID: "other", Name: "Кухня"}, {ID: "dev-1", Name: "Спальня"}}
}

func TestPauseSoloistFindsStationDevice(t *testing.T) {
	api := &fakeAPI{devices: soloistDevices()}
	s := newTestSpotify(&fakeStations{}, api)
	s.pauseSoloist(testDevice)
	if got := api.did(); len(got) != 1 || got[0] != "pause:dev-1" {
		t.Fatalf("actions %v", got)
	}
}

func TestVoiceCommands(t *testing.T) {
	api := &fakeAPI{devices: soloistDevices(), now: &spotify.NowPlaying{}}
	api.now.Item.URI = "spotify:track:1"
	s := newTestSpotify(&fakeStations{}, api)
	for _, cmd := range []string{"next", "prev", "louder", "resume", "like", "dislike", "nonsense"} {
		s.voiceCommand(testDevice, cmd)
	}
	got := api.did()
	want := []string{"next:dev-1", "previous:dev-1", "resume:dev-1"}
	if len(got) != len(want) {
		t.Fatalf("actions %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("actions %v", got)
		}
	}
	if len(api.liked) != 2 || api.liked[0] != "+spotify:track:1" || api.liked[1] != "-spotify:track:1" {
		t.Fatalf("likes %v", api.liked)
	}
	// not linked: quietly nothing
	newTestSpotify(&fakeStations{}, nil).voiceCommand(testDevice, "next")
}

// A short device_id does not crash the hub: deviceID[:8] used to panic.
func TestDeviceNameShortID(t *testing.T) {
	s := newTestSpotify(&fakeStations{}, nil)
	if got := s.DeviceName("AB"); got != "Cheshire AB" {
		t.Fatalf("%q", got)
	}
	if got := s.DeviceName(testDevice); got != "Спальня" {
		t.Fatalf("%q", got)
	}
}
