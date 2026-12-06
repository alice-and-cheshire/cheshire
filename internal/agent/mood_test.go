package agent

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"

	"github.com/alice-and-cheshire/cheshire/internal/agent/stationtools"
	"github.com/alice-and-cheshire/cheshire/internal/station/leds"
)

func TestSettleMood(t *testing.T) {
	cases := []struct {
		name, text string
		tools      []string
		rest, mood string
	}{
		{name: "at the start", text: "[радость] Поздравляю!", rest: "Поздравляю!", mood: "joy"},
		{name: "no space", text: "[грусть]Жаль.", rest: "Жаль.", mood: "sad"},
		{name: "case and spaces", text: "[ Шутка ] Ха.", rest: "Ха.", mood: "joke"},
		{name: "at the end", text: "Холодно. [холод]", rest: "Холодно.", mood: "cold"},
		{name: "in the middle", text: "Раз. [успех] Два.", rest: "Раз. Два.", mood: "success"},
		{name: "first of two", text: "[радость] Да. [грусть]", rest: "Да.", mood: "joy"},
		{name: "no marker", text: "Просто ответ.", rest: "Просто ответ.", mood: ""},
		{name: "invented at the start", text: "[смех] Вот так.", rest: "Вот так.", mood: ""},
		{name: "English at the start", text: "[joy] Вот так.", rest: "Вот так.", mood: ""},
		{name: "brackets in text stay", text: "Ответ [см. выше] готов.", rest: "Ответ [см. выше] готов.", mood: ""},
		{name: "sound marker untouched", text: doneMarker, rest: doneMarker, mood: ""},
		{name: "marker and sound marker", text: "[успех] " + doneMarker, rest: doneMarker, mood: "success"},
		{name: "joke without a marker", text: "Приходит кот.", tools: []string{anekdotToolName}, rest: "Приходит кот.", mood: "joke"},
		{name: "marker beats the joke", text: "[грусть] Приходит кот.", tools: []string{anekdotToolName}, rest: "Приходит кот.", mood: "sad"},
		{name: "newlines survive", text: "[шутка] Раз.\nДва.", rest: "Раз.\nДва.", mood: "joke"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rest, mood := settleMood(c.text, c.tools)
			if rest != c.rest || mood != c.mood {
				t.Fatalf("%q, %q; want %q, %q", rest, mood, c.rest, c.mood)
			}
		})
	}
}

// Markers in the prompt and the table must not diverge from the scenes on the station.
func TestMoodsHaveScenes(t *testing.T) {
	for name, scene := range moods {
		if _, ok := leds.SceneByName(scene); !ok {
			t.Errorf("%s: scene %q does not exist on the station", name, scene)
		}
		if !strings.Contains(moodInstruction, "["+name+"]") {
			t.Errorf("marker %s is not in the prompt", name)
		}
	}
}

func moodAgent(t *testing.T, moodsOn bool, reply ...*genai.Part) (*Agent, *roundModel) {
	t.Helper()
	m := &roundModel{rounds: [][]*genai.Part{reply}}
	a, err := New(Config{Model: m, Location: time.UTC, Idle: time.Minute, DoneSound: true, Moods: moodsOn,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return a, m
}

func TestRunReportsMood(t *testing.T) {
	a, m := moodAgent(t, true, text("[радость] Поздравляю!"))
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "q"}, func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "Поздравляю!" || resp.Mood != "joy" {
		t.Fatalf("%+v", resp)
	}
	sys := joinText(m.requests[0].Config.SystemInstruction.Parts)
	if !strings.Contains(sys, "[радость]") {
		t.Fatal("no markers in the prompt")
	}
}

// Without a ring (Moods off) nothing changes in the answers.
func TestMoodsOffLeavesTextAlone(t *testing.T) {
	a, m := moodAgent(t, false, text("[радость] Поздравляю!"))
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "q"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Mood != "" || resp.Text != "[радость] Поздравляю!" {
		t.Fatalf("%+v", resp)
	}
	if strings.Contains(joinText(m.requests[0].Config.SystemInstruction.Parts), "[радость]") {
		t.Fatal("markers in the prompt without a ring")
	}
}

// A marker alone without words: nothing to say, a sound is enough, not "could not find what to say".
func TestBareMoodIsDone(t *testing.T) {
	a, _ := moodAgent(t, true, text("[успех]"))
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "q"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Done || resp.Text != "" {
		t.Fatalf("%+v", resp)
	}
}

// In an answer through draw the marker works the same.
func TestMoodInsideDrawAnswer(t *testing.T) {
	m := &roundModel{rounds: [][]*genai.Part{{drawCall("c1", "[радость] Вот улыбка.")}}}
	drawing := &stationtools.Drawing{}
	ts, err := stationtools.DisplayToolset(&stationtools.Display{}, drawing)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{Model: m, Location: time.UTC, Idle: time.Minute, Moods: true, Toolsets: []tool.Toolset{ts},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "q", Display: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "Вот улыбка." || resp.Mood != "joy" {
		t.Fatalf("%+v", resp)
	}
}

// joinText is the text of the parts without thinking: the request's system prompt.
func joinText(parts []*genai.Part) string {
	var b strings.Builder
	for _, p := range parts {
		if p != nil && !p.Thought {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}
