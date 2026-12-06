package hub

import (
	"context"
	"errors"
	"testing"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/agent"

	"google.golang.org/adk/v2/model"
)

func moodConfig(m model.LLM) agent.Config {
	cfg := doneSoundConfig(m)
	cfg.Moods = true
	return cfg
}

// lights — ring commands and their order relative to the first PlayStream.
func (s *recordingStation) lights() (scenes []string, beforePlay bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	beforePlay = true
	played := false
	for _, c := range s.commands {
		switch k := c.Kind.(type) {
		case *stationv1.Command_Play:
			played = true
		case *stationv1.Command_Leds:
			if !k.Leds.ForAnswer {
				continue
			}
			scenes = append(scenes, k.Leds.Scene)
			beforePlay = beforePlay && !played
		}
	}
	return scenes, beforePlay
}

func TestAnswerLightComesBeforeVoice(t *testing.T) {
	m := &scriptModel{reply: answering("[радость] Поздравляю!")}
	tts := newFakeTTS(t)
	env := newReplyEnvWith(t, fakeSTT(t, func() (string, int) { return "Алиса, у меня день рождения.", 0 }), tts.url, moodConfig(m))
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	scenes, before := env.station.lights()
	if len(scenes) != 1 || scenes[0] != "joy" || !before {
		t.Fatalf("scenes %v, before the voice %v", scenes, before)
	}
}

func TestPlainAnswerKeepsUsualLight(t *testing.T) {
	m := &scriptModel{reply: answering("Сейчас двенадцать градусов.")}
	env := newReplyEnvWith(t, fakeSTT(t, func() (string, int) { return "Алиса, привет.", 0 }), newFakeTTS(t).url, moodConfig(m))
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	if scenes, _ := env.station.lights(); len(scenes) != 0 {
		t.Fatalf("scenes %v", scenes)
	}
}

func TestDoneSoundIsGreen(t *testing.T) {
	m := &scriptModel{reply: answering("[сделано]")}
	env := newReplyEnvWith(t, fakeSTT(t, func() (string, int) { return "Алиса, включи свет.", 0 }), newFakeTTS(t).url, moodConfig(m))
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	scenes, before := env.station.lights()
	if len(scenes) != 1 || scenes[0] != lightDone || !before {
		t.Fatalf("scenes %v, before the sound %v", scenes, before)
	}
}

// The model did not answer: the hub sets the colour, there is no asking its opinion here.
func TestFailureIsAlarm(t *testing.T) {
	m := &scriptModel{reply: func(context.Context, int) (*model.LLMResponse, error) { return nil, errors.New("failed") }}
	env := newReplyEnvWith(t, fakeSTT(t, func() (string, int) { return "Алиса, привет.", 0 }), newFakeTTS(t).url, moodConfig(m))
	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	scenes, before := env.station.lights()
	if len(scenes) != 1 || scenes[0] != lightFailure || !before {
		t.Fatalf("scenes %v, before the voice %v", scenes, before)
	}
}
