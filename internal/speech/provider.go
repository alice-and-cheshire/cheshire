package speech

// provider.go is what the hub knows about recognition and synthesis: two interfaces and a sound format.
// Speaches (OpenAI /audio/transcriptions) and TTS (a WebSocket speech stream) are their current
// implementations; other providers (docs/architecture.md §6) implement the same interfaces, and the hub
// does not know about them.

import (
	"context"
	"io"
)

// SynthSampleRate is the PCM rate synthesis hands to the hub: 16-bit, mono, 24 kHz (Qwen3-TTS native
// output and the pcm format of OpenAI /audio/speech). A provider with another rate
// resamples it itself: the hub and stations count time by this one.
const SynthSampleRate = 24000

// Transcriber recognises one utterance. audio is the turn's Ogg/Opus or the self-check WAV;
// the answer is text without normalisation (the hub does that).
type Transcriber interface {
	Transcribe(ctx context.Context, audio io.Reader) (string, error)
}

// Synthesizer is synthesis: a session per answer, sentences in it one at a time.
type Synthesizer interface {
	Session(ctx context.Context) (SynthSession, error)
}

// SynthSession is one synthesis session. Speak hands out PCM at SynthSampleRate as it is ready
// and returns when the sentence is over; an onPCM error aborts the sentence. Close is required.
// PCM is S16LE mono, as the station receives it (AudioFrame.data): everyone who listens to synthesis
// sends or collects exactly these bytes; the slice belongs to the receiver.
type SynthSession interface {
	Speak(ctx context.Context, text string, onPCM func(pcm []byte) error) error
	Close() error
}

// Named is a provider that knows its name: the cheshire.provider trace attribute, the provider
// metric label, the UI. Names are short and from a small set (openai, stream, none).
type Named interface {
	Provider() string
}

// ProviderName is the name of provider v; without Named, "custom" (test fakes, third-party implementations).
func ProviderName(v any) string {
	if n, ok := v.(Named); ok {
		return n.Provider()
	}
	return "custom"
}

var (
	_ Transcriber  = (*Speaches)(nil)
	_ SynthSession = (*TTSSession)(nil)
	_ Synthesizer  = (*OpenAITTS)(nil)
	_ Named        = (*Speaches)(nil)
	_ Named        = (*OpenAITTS)(nil)
	_ Named        = wsSynthesizer{}
)

// Provider: speaches speaks the OpenAI-compatible /audio/transcriptions.
func (s *Speaches) Provider() string { return "openai" }

// Synthesizer is TTS as a Synthesizer: Session returns a concrete *TTSSession, while the interface
// needs a SynthSession.
func (t *TTS) Synthesizer() Synthesizer { return wsSynthesizer{t} }

type wsSynthesizer struct{ t *TTS }

// Provider is a speech stream over WebSocket (the vLLM-Omni protocol).
func (wsSynthesizer) Provider() string { return "stream" }

func (w wsSynthesizer) Session(ctx context.Context) (SynthSession, error) {
	s, err := w.t.Session(ctx)
	if err != nil {
		return nil, err // not (*TTSSession)(nil) in the interface
	}
	return s, nil
}
