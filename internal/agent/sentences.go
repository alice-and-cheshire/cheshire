package agent

import "github.com/alice-and-cheshire/cheshire/internal/rutext"

// sentenceStream cuts the model's growing text into sentences while generation
// is still running (design.md §5.2): the hub's TTS starts from the first finished
// sentence without waiting for the answer to end. The splitting itself is shared with the hub's
// TTS chain (rutext.SplitSentences); here there is only the incremental part: every sentence
// but the last is finished (past its boundary the buffer already has a space), while
// the last waits for more, because a full stop at the end of the buffer may still
// turn out to be "3.5".
type sentenceStream struct {
	buf string
	// spoken is how many of the buffer's sentences were already handed to the consumer.
	spoken int
}

// add appends a piece of text and returns the sentences that became ready.
func (s *sentenceStream) add(delta string) []string {
	s.buf += delta
	phrases := rutext.SplitSentences(s.buf)
	if s.spoken >= len(phrases)-1 {
		return nil
	}
	ready := phrases[s.spoken : len(phrases)-1]
	s.spoken = len(phrases) - 1
	return ready
}

// flush returns the last sentence, even without a terminator (end of the answer),
// and resets the buffer.
func (s *sentenceStream) flush() string {
	phrases := rutext.SplitSentences(s.buf)
	s.buf, s.spoken = "", 0
	if len(phrases) == 0 {
		return ""
	}
	return phrases[len(phrases)-1]
}

// drop throws away what has accumulated: text produced around a tool
// call is not part of the answer, and its unfinished piece must not
// be spoken.
func (s *sentenceStream) drop() { s.buf, s.spoken = "", 0 }
