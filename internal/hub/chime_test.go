package hub

import (
	"context"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

func doneSoundConfig(m model.LLM) agent.Config {
	return agent.Config{Model: m, Location: time.UTC, Idle: time.Minute, Log: discardLog(), DoneSound: true}
}

// A user request on 2026-11-06: turning something on and off needs no phrase. The sound goes as a
// live stream, so the turn closes as usual and the ring is not left spinning.
func TestDoneAnswerPlaysChimeInsteadOfVoice(t *testing.T) {
	m := &scriptModel{reply: answering("[сделано]")}
	tts := newFakeTTS(t)
	env := newReplyEnvWith(t, fakeSTT(t, func() (string, int) { return "Алиса, включи свет.", 0 }), tts.url, doneSoundConfig(m))

	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	if tts.spoken.Load() != 0 {
		t.Fatalf("%d syntheses, want none", tts.spoken.Load())
	}
	if env.station.count(isPlay) != 1 {
		t.Fatalf("PlayStream: %d", env.station.count(isPlay))
	}
	env.station.mu.Lock()
	var got []byte
	for i, f := range env.station.frames {
		if f.Seq != uint32(i) {
			t.Errorf("frame %d: seq %d", i, f.Seq)
		}
		if len(f.Data) > 9600 { // a live stream frame is no longer than 200 ms (speechout)
			t.Errorf("frame %d: %d bytes", i, len(f.Data))
		}
		got = append(got, f.Data...)
	}
	env.station.mu.Unlock()
	if string(got) != string(speechout.ChimePCM) {
		t.Fatalf("played %d bytes, the sound has %d", len(got), len(speechout.ChimePCM))
	}
	// There is no need for the person to answer a sound: the follow-up window does not open.
	env.playbackFinished(t, false)
	time.Sleep(100 * time.Millisecond)
	if env.station.count(isListen) != 0 {
		t.Fatal("a follow-up window opened after the sound")
	}
}

// A failure and a question cannot be replaced by a sound: the person has something to hear.
func TestWordsStayVoice(t *testing.T) {
	m := &scriptModel{reply: answering("Лампа на кухне не отвечает.")}
	tts := newFakeTTS(t)
	env := newReplyEnvWith(t, fakeSTT(t, func() (string, int) { return "Алиса, включи свет.", 0 }), tts.url, doneSoundConfig(m))

	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	if tts.spoken.Load() != 1 {
		t.Fatalf("%d syntheses, want one", tts.spoken.Load())
	}
}

// The sound does not depend on synthesis: the action is done, and a failed TTS does not undo it.
func TestChimePlaysWithoutTTS(t *testing.T) {
	m := &scriptModel{reply: answering("[сделано]")}
	env := newReplyEnvWith(t, fakeSTT(t, func() (string, int) { return "Алиса, включи свет.", 0 }), "ws://127.0.0.1:1", doneSoundConfig(m))

	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
}

// A joke often ends with a question, but the person does not have to answer it: the window does
// not open. The tool goes the whole way through the agent.
func TestJokeWithQuestionOpensNoFollowup(t *testing.T) {
	// In the hub jokes come from an external MCP server (mcp-anekdot); here it is an ADK tool with the
	// same name and answer.
	type jokeArgs struct {
		Topic string `json:"topic,omitempty"`
	}
	type jokeResult struct {
		Ok   bool   `json:"ok"`
		Text string `json:"text,omitempty"`
	}
	jokes, err := functiontool.New(functiontool.Config{Name: "anekdot", Description: "Анекдот на тему."},
		func(adkagent.Context, jokeArgs) (jokeResult, error) {
			return jokeResult{Ok: true, Text: "Кто там?"}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	m := &scriptModel{reply: func(_ context.Context, n int) (*model.LLMResponse, error) {
		if n == 1 {
			return callTool("anekdot", map[string]any{"topic": "кот"}), nil
		}
		return say("Кто там?"), nil
	}}
	tts := newFakeTTS(t)
	cfg := doneSoundConfig(m)
	cfg.Tools = []tool.Tool{jokes}
	env := newReplyEnvWith(t, fakeSTT(t, func() (string, int) { return "Алиса, расскажи анекдот про кота.", 0 }), tts.url, cfg)

	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	env.playbackFinished(t, false)
	time.Sleep(100 * time.Millisecond)
	if env.station.count(isListen) != 0 {
		t.Fatal("a follow-up window opened after the joke")
	}
}
