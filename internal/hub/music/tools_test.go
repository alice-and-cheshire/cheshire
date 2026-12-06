package music

import (
	"context"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/spotify"
)

func TestToolsBuild(t *testing.T) {
	tools, err := Tools(nil)
	if err != nil || len(tools) != 3 {
		t.Fatalf("tools %v %v", tools, err)
	}
}

func TestToolsWithoutSpotify(t *testing.T) {
	var s *Spotify
	ctx := context.Background()
	if r := s.play(ctx, spotifyPlayArgs{}); r.Ok || r.Error == "" {
		t.Fatalf("play without Spotify: %+v", r)
	}
	if r := s.controlTool(ctx, spotifyControlArgs{Action: "next"}); r.Ok {
		t.Fatalf("control without Spotify: %+v", r)
	}
	if r := s.now(ctx); r.Playing != "" {
		t.Fatalf("now without Spotify: %+v", r)
	}
}

func TestPlayOnTurnStation(t *testing.T) {
	api := &fakeAPI{devices: soloistDevices()}
	s := newTestSpotify(&fakeStations{turn: testDevice}, api)
	r := s.play(context.Background(), spotifyPlayArgs{Query: "Сплин", Kind: "artist"})
	if !r.Ok || r.Playing != "Сплин — Новые люди" {
		t.Fatalf("play: %+v", r)
	}
	if got := api.did(); len(got) != 1 || got[0] != "play:dev-1" || api.played[0].Query != "Сплин" {
		t.Fatalf("actions %v %+v", got, api.played)
	}
	if r := s.controlTool(context.Background(), spotifyControlArgs{Action: "pause"}); !r.Ok {
		t.Fatalf("control: %+v", r)
	}
	api.now = &spotify.NowPlaying{}
	api.now.Item.Name = "Новые люди"
	if r := s.now(context.Background()); r.Playing == "" {
		t.Fatalf("now: %+v", r)
	}
}

// Soloist has not come up yet: no device gives the model a clear error rather than silence.
func TestPlayWithoutSoloistDevice(t *testing.T) {
	s := newTestSpotify(&fakeStations{turn: testDevice}, &fakeAPI{})
	if r := s.play(context.Background(), spotifyPlayArgs{}); r.Ok || r.Error == "" {
		t.Fatalf("play without a device: %+v", r)
	}
}

// Outside a turn, the first online station; nobody, «нет колонок».
func TestTargetDeviceOutsideTurn(t *testing.T) {
	st := &fakeStations{}
	s := newTestSpotify(st, &fakeAPI{devices: soloistDevices()})
	if r := s.play(context.Background(), spotifyPlayArgs{}); r.Ok || r.Error != "нет колонок онлайн" {
		t.Fatalf("nobody online: %+v", r)
	}
	st.set(&recordingStation{})
	if s.targetDevice(context.Background()) != testDevice {
		t.Fatal("the online station was not picked")
	}
}

type roomStations struct{}

func (roomStations) TurnDevice(context.Context) string { return "a" }
func (roomStations) TurnPerson(context.Context) string { return "" }
func (roomStations) Person(string) (string, bool)      { return "", false }
func (roomStations) List() []StationInfo {
	return []StationInfo{{DeviceID: "a", Name: "Спальня"}, {DeviceID: "b", Name: "Ванная"}, {DeviceID: "c", Name: "Кабинет"}}
}
func (roomStations) Online(id string) Station {
	if id == "c" {
		return nil
	}
	return &recordingStation{}
}

// «Включи музыку в ванной» from the bedroom: the room in any case, offline and unknown ones give an error.
func TestResolveTargetRoom(t *testing.T) {
	s := newTestSpotify(&fakeStations{}, &fakeAPI{})
	s.stations = roomStations{}
	for room, want := range map[string]string{"в ванной": "b", "Ванная": "b", "спальне": "a", "на кабинете": "", "в гараже": ""} {
		if id, why := s.resolveTarget(context.Background(), room); id != want {
			t.Errorf("%q: speaker %q (%s), want %q", room, id, why, want)
		}
	}
}
