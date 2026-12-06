package speech

// tts_options.go is the speech stream (WebSocket /v1/audio/speech/stream) with provider settings:
// language, rate, model and key (TTS_LANGUAGE, TTS_SAMPLE_RATE, TTS_MODEL, TTS_API_KEY,
// docs/providers.md). NewTTS is the same with what the hub has always sent.

// DefaultTTSLanguage is the speech stream language when TTS_LANGUAGE is not set.
const DefaultTTSLanguage = "Russian"

// TTSOptions are the speech stream settings.
type TTSOptions struct {
	// URL is the full ws(s)://…/v1/audio/speech/stream (http(s):// is accepted too).
	URL string
	// Voice is the voice; empty means the server's default.
	Voice string
	// Language is the language field; empty means DefaultTTSLanguage.
	Language string
	// SampleRate is the rate to ask for and in which the server sends PCM; 0 means 24 kHz.
	// Any other rate is resampled to SynthSampleRate.
	SampleRate int
	// Model is the model field; empty means not sent.
	Model string
	// APIKey is the Bearer on the handshake; empty means no header.
	APIKey string
}

// NewTTSWith creates a speech stream client with settings.
func NewTTSWith(o TTSOptions) *TTS {
	if o.Language == "" {
		o.Language = DefaultTTSLanguage
	}
	if o.SampleRate <= 0 {
		o.SampleRate = SynthSampleRate
	}
	return &TTS{url: o.URL, voice: o.Voice, language: o.Language, rate: o.SampleRate, model: o.Model, apiKey: o.APIKey}
}
