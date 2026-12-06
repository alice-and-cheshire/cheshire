package agent

import (
	"slices"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

func TestSentenceStream(t *testing.T) {
	s := &sentenceStream{}
	if got := s.add("Канберра — сто"); len(got) != 0 {
		t.Fatalf("nothing is ready yet: %q", got)
	}
	got := s.add("лица Австралии. А ещё ")
	if !slices.Equal(got, []string{"Канберра — столица Австралии."}) {
		t.Fatalf("finished sentence: %q", got)
	}
	if got := s.add("немного."); len(got) != 0 {
		t.Fatalf("the last sentence waits for more: %q", got)
	}
	if got := s.flush(); got != "А ещё немного." {
		t.Fatalf("flush returns the tail as is: %q", got)
	}
	if got := s.flush(); got != "" {
		t.Fatalf("flush resets the buffer: %q", got)
	}
}

func TestSentenceStreamDecimals(t *testing.T) {
	s := &sentenceStream{}
	if got := s.add("Площадь — 3."); len(got) != 0 {
		t.Fatalf("a decimal fraction must not be cut: %q", got)
	}
	if got := s.add("5 километра. Да"); !slices.Equal(got, []string{"Площадь — 3.5 километра."}) {
		t.Fatalf("a sentence ends after a number: %q", got)
	}
}

func TestSentenceStreamMarks(t *testing.T) {
	s := &sentenceStream{}
	got := s.add("Что?! Да. ")
	if !slices.Equal(got, []string{"Что?!"}) {
		t.Fatalf("a run of terminators is one sentence end: %q", got)
	}
	if got := s.flush(); got != "Да." {
		t.Fatalf("tail: %q", got)
	}
}

func TestSentenceStreamMatchesSpeechSplitter(t *testing.T) {
	// Sentences from the stream are the same as the shared splitting of the finished text gives:
	// the hub sends each sentence to TTS in one piece, and the agent's and the hub's splitting
	// rules must match.
	text := "Первое предложение. Второе: «так?!» И последнее без точки"
	var stream []string
	s := &sentenceStream{}
	for _, delta := range []string{"Первое предложение. ", "Второе: «", "так?!» И последнее", " без точки"} {
		stream = append(stream, s.add(delta)...)
	}
	if tail := s.flush(); tail != "" {
		stream = append(stream, tail)
	}
	if !slices.Equal(stream, rutext.SplitSentences(text)) {
		t.Fatalf("stream %q, whole %q", stream, rutext.SplitSentences(text))
	}
}

func TestSentenceStreamDrop(t *testing.T) {
	s := &sentenceStream{}
	s.add("Секун")
	s.drop()
	if got := s.flush(); got != "" {
		t.Fatalf("drop clears the buffer: %q", got)
	}
	if got := s.add("ну."); len(got) != 0 {
		t.Fatalf("dropped text does not come back: %q", got)
	}
	if got := s.flush(); got != "ну." {
		t.Fatalf("after drop only new text follows: %q", got)
	}
}
