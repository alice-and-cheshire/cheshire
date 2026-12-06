package state

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)

func tick(at time.Time) Event { return Event{Kind: KindTick, At: at} }

func TestFullTurn(t *testing.T) {
	m := New(Config{})
	// wake → listening
	s, ch := m.Apply(Event{Kind: KindWakeDetected, TurnID: 1, At: t0})
	if s != Listening || !ch {
		t.Fatalf("wake: state=%v changed=%v", s, ch)
	}
	// end of speech → thinking
	s, ch = m.Apply(Event{Kind: KindSpeechEnded, TurnID: 1, At: t0.Add(2 * time.Second)})
	if s != Thinking || !ch {
		t.Fatalf("speech_end: state=%v changed=%v", s, ch)
	}
	// the hub's answer → speaking
	s, _ = m.Apply(Event{Kind: KindPlayStarted, At: t0.Add(3 * time.Second)})
	if s != Speaking {
		t.Fatalf("play: state=%v", s)
	}
	// end of the answer, no follow-up → idle
	s, ch = m.Apply(Event{Kind: KindPlaybackFinished, At: t0.Add(5 * time.Second)})
	if s != Idle || !ch {
		t.Fatalf("playback_done: state=%v changed=%v", s, ch)
	}
	if m.turn != 0 {
		t.Fatalf("the turn must close, turn=%d", m.turn)
	}
}

func TestNoSpeechClosesTurn(t *testing.T) {
	m := New(Config{})
	m.Apply(Event{Kind: KindWakeDetected, TurnID: 3, At: t0})
	s, _ := m.Apply(Event{Kind: KindSpeechEnded, TurnID: 3, NoSpeech: true, At: t0.Add(1 * time.Second)})
	if s != Idle {
		t.Fatalf("no_speech must close the turn, got %v", s)
	}
}

func TestMute(t *testing.T) {
	m := New(Config{})
	m.Apply(Event{Kind: KindWakeDetected, TurnID: 1, At: t0})
	s, _ := m.Apply(Event{Kind: KindMuteChanged, Muted: true, At: t0.Add(time.Second)})
	if s != Muted {
		t.Fatalf("mute: state=%v", s)
	}
	if m.turn != 0 {
		t.Fatalf("mute must close the turn, turn=%d", m.turn)
	}
	// wake while muted is not listened to
	if _, ch := m.Apply(Event{Kind: KindWakeDetected, TurnID: 2, At: t0.Add(2 * time.Second)}); ch || m.State() == Listening {
		t.Fatalf("wake while muted must not open the microphone, state=%v", m.State())
	}
	// unmute → idle
	if s, _ = m.Apply(Event{Kind: KindMuteChanged, Muted: false, At: t0.Add(3 * time.Second)}); s != Idle {
		t.Fatalf("unmute: state=%v", s)
	}
}

func TestSpeechEndedForeignTurnIgnored(t *testing.T) {
	m := New(Config{})
	m.Apply(Event{Kind: KindWakeDetected, TurnID: 5, At: t0})
	m.Apply(Event{Kind: KindPlayStarted, At: t0.Add(time.Second)})
	// someone else's turn (an old hub timeout) must not kill speaking
	if s, _ := m.Apply(Event{Kind: KindSpeechEnded, TurnID: 99, At: t0.Add(2 * time.Second)}); s != Speaking {
		t.Fatalf("someone else's speech_end must not change the state, got %v", s)
	}
}

func TestWantTick(t *testing.T) {
	m := New(Config{ListenGiveUp: 10 * time.Second})
	if d := m.WantTick(t0); d != 0 {
		t.Fatalf("idle needs no tick, got %v", d)
	}
	m.Apply(Event{Kind: KindWakeDetected, TurnID: 1, At: t0})
	if d := m.WantTick(t0.Add(2 * time.Second)); d != 8*time.Second {
		t.Fatalf("want tick = %v, want 8s", d)
	}
}

// Music ending mid-turn does not close the turn: the ring must not go dark while the person
// talks or the hub thinks.
func TestPlaybackEndDoesNotBreakTurn(t *testing.T) {
	m := New(Config{})
	m.Apply(Event{Kind: KindWakeDetected, TurnID: 1, At: t0})
	if s, _ := m.Apply(Event{Kind: KindPlaybackFinished, At: t0.Add(time.Second)}); s != Listening {
		t.Fatalf("listening broken by the end of audio: %v", s)
	}
	// and neither does stopping an old answer cancelled by a new wake
	if s, _ := m.Apply(Event{Kind: KindPlaybackFinished, Interrupted: true, At: t0.Add(time.Second)}); s != Listening {
		t.Fatalf("listening broken by stopping the old answer: %v", s)
	}
	m.Apply(Event{Kind: KindSpeechEnded, TurnID: 1, At: t0.Add(2 * time.Second)})
	if s, _ := m.Apply(Event{Kind: KindPlaybackFinished, At: t0.Add(3 * time.Second)}); s != Thinking {
		t.Fatalf("thinking broken by the end of music: %v", s)
	}
}

// The hub closed the turn without an answer (empty STT, cancel): StopStream → Interrupted. The ring
// stops spinning "thinking" right away, not after a timeout (17 s in the live case of 2026-11-05).
func TestHubClosesThinkingTurn(t *testing.T) {
	m := New(Config{})
	m.Apply(Event{Kind: KindWakeDetected, TurnID: 1, At: t0})
	m.Apply(Event{Kind: KindSpeechEnded, TurnID: 1, At: t0.Add(time.Second)})
	if s, _ := m.Apply(Event{Kind: KindPlaybackFinished, Interrupted: true, At: t0.Add(2 * time.Second)}); s != Idle {
		t.Fatalf("turn not closed: %v", s)
	}
	if m.turn != 0 {
		t.Fatalf("turn = %d", m.turn)
	}
}

// An audiod failure while muted: the error shows, but afterwards the speaker returns to mute, not
// to idle, since the microphone is still off (Faulted used to overwrite mute forever).
func TestMuteSurvivesFault(t *testing.T) {
	m := New(Config{ErrorGiveUp: 5 * time.Second})
	m.Apply(Event{Kind: KindMuteChanged, Muted: true, At: t0})
	if s, _ := m.Apply(Event{Kind: KindFaulted, At: t0.Add(time.Second)}); s != Error {
		t.Fatalf("fault: %v", s)
	}
	if !m.Muted() {
		t.Fatal("fault cleared mute")
	}
	if s, ch := m.Apply(tick(t0.Add(10 * time.Second))); s != Muted || !ch {
		t.Fatalf("after the error: %v changed=%v", s, ch)
	}
}

// An answer while muted (alarm, announcement): the speaker talks, then mute again.
func TestMuteSurvivesPlayback(t *testing.T) {
	m := New(Config{})
	m.Apply(Event{Kind: KindMuteChanged, Muted: true, At: t0})
	if s, _ := m.Apply(Event{Kind: KindPlayStarted, At: t0.Add(time.Second)}); s != Speaking {
		t.Fatalf("play while muted: %v", s)
	}
	if s, _ := m.Apply(Event{Kind: KindPlaybackFinished, At: t0.Add(2 * time.Second)}); s != Muted {
		t.Fatalf("after the answer: %v", s)
	}
	if s, _ := m.Apply(Event{Kind: KindMuteChanged, Muted: false, At: t0.Add(3 * time.Second)}); s != Idle {
		t.Fatalf("unmute: %v", s)
	}
}

// Mute during an answer does not break it: the speaker finishes talking and then shows mute.
func TestMuteDuringSpeechKeepsSpeaking(t *testing.T) {
	m := New(Config{})
	m.Apply(Event{Kind: KindPlayStarted, At: t0})
	if s, _ := m.Apply(Event{Kind: KindMuteChanged, Muted: true, At: t0}); s != Speaking {
		t.Fatalf("mute cut the answer: %v", s)
	}
	if s, _ := m.Apply(Event{Kind: KindPlaybackFinished, At: t0.Add(time.Second)}); s != Muted {
		t.Fatalf("after the answer: %v", s)
	}
}
