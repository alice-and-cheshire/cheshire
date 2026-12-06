package speech

// openai_tts.go synthesises through the OpenAI-compatible POST /audio/speech (OpenAI, speaches,
// Kokoro-FastAPI, LocalAI…): response_format=pcm, the response body is raw PCM s16le mono,
// read as a stream, so the first sentence plays while the server synthesises the rest. The
// protocol has no session: Session opens nothing, each sentence is its own request.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

// DefaultOpenAITTSModel is the OpenAI /audio/speech model when TTS_MODEL is not set.
const DefaultOpenAITTSModel = "tts-1"

// DefaultOpenAITTSVoice is the voice when TTS_VOICE is not set: the field is required.
const DefaultOpenAITTSVoice = "alloy"

// openAIMaxInput is OpenAI's input ceiling (4096 characters) with a margin; longer text goes by sentence.
const openAIMaxInput = 3000

// OpenAITTS is the /audio/speech client.
type OpenAITTS struct {
	endpoint string
	model    string
	voice    string
	apiKey   string
	// rate is the PCM rate the server sends (OpenAI: 24 kHz); another one is resampled.
	rate int
	http *http.Client
}

// NewOpenAITTS creates the client. url is the API root (…/v1) or the full …/audio/speech; empty model and voice
// mean the defaults; rate 0 means 24 kHz.
func NewOpenAITTS(url, model, voice, apiKey string, rate int) *OpenAITTS {
	endpoint := strings.TrimRight(url, "/")
	if !strings.HasSuffix(endpoint, "/audio/speech") {
		endpoint += "/audio/speech"
	}
	if model == "" {
		model = DefaultOpenAITTSModel
	}
	if voice == "" {
		voice = DefaultOpenAITTSVoice
	}
	if rate <= 0 {
		rate = SynthSampleRate
	}
	return &OpenAITTS{endpoint: endpoint, model: model, voice: voice, apiKey: apiKey, rate: rate, http: &http.Client{}}
}

// Provider is the provider name for the UI, traces and metrics.
func (t *OpenAITTS) Provider() string { return "openai" }

// Session is a "session" without a connection: each sentence is its own request.
func (t *OpenAITTS) Session(context.Context) (SynthSession, error) { return &openAISession{t: t}, nil }

type openAISession struct{ t *OpenAITTS }

func (s *openAISession) Close() error { return nil }

// Speak sends a sentence in one request (a very long one in several), PCM goes to onPCM as it arrives.
func (s *openAISession) Speak(ctx context.Context, text string, onPCM func(pcm []byte) error) error {
	for _, u := range Utterances(text, openAIMaxInput) {
		if err := s.speakOne(ctx, u, onPCM); err != nil {
			return err
		}
	}
	return nil
}

type openAISpeechRequest struct {
	Model          string `json:"model"`
	Input          string `json:"input"`
	Voice          string `json:"voice"`
	ResponseFormat string `json:"response_format"`
}

func (s *openAISession) speakOne(ctx context.Context, text string, onPCM func(pcm []byte) error) error {
	resp, err := s.request(ctx, text)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := pcmResponse(resp); err != nil {
		return err
	}
	p := &pcmStream{rs: newResampler(s.t.rate, SynthSampleRate), onPCM: onPCM}
	return p.drain(ctx, resp.Body)
}

// drain reads the body to the end, handing out PCM as it arrives.
func (p *pcmStream) drain(ctx context.Context, body io.Reader) error {
	buf := make([]byte, 16<<10)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if err := p.write(buf[:n]); err != nil {
				return err
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("speech/openai-tts: cancelled: %w", ctx.Err())
			}
			return fmt.Errorf("speech/openai-tts: read: %w", rerr)
		}
	}
}

// request is POST /audio/speech with the sentence text; the caller closes the response body.
func (s *openAISession) request(ctx context.Context, text string) (*http.Response, error) {
	t := s.t
	raw, err := json.Marshal(openAISpeechRequest{Model: t.model, Input: text, Voice: t.voice, ResponseFormat: "pcm"})
	if err != nil {
		return nil, fmt.Errorf("speech/openai-tts: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("speech/openai-tts: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if t.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+t.apiKey)
	}
	resp, err := t.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("speech/openai-tts: cancelled: %w", ctx.Err())
		}
		return nil, fmt.Errorf("speech/openai-tts: request: %w", err)
	}
	return resp, nil
}

// pcmResponse returns an error if the response is not 2xx or not PCM.
func pcmResponse(resp *http.Response) error {
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("speech/openai-tts: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	// A server that did not understand pcm answers with a container (mp3, wav): that is no sound for a station.
	if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "audio/mpeg") || strings.HasPrefix(ct, "application/json") {
		return fmt.Errorf("speech/openai-tts: got %s instead of PCM (response_format=pcm not supported?)", ct)
	}
	return nil
}

// pcmStream turns the response body, chunk by chunk, into PCM for onPCM: a sample split by a chunk
// boundary waits for the next chunk, the rate is resampled to SynthSampleRate.
type pcmStream struct {
	rs    *resampler
	onPCM func(pcm []byte) error
	carry []byte // an odd byte at a chunk boundary
	total int
}

func (p *pcmStream) write(b []byte) error {
	p.total += len(b)
	if p.total > maxPCMBytes {
		return fmt.Errorf("speech/openai-tts: PCM exceeded %d MB", maxPCMBytes>>20)
	}
	data := append(p.carry, b...)
	even := len(data) &^ 1
	p.carry = append([]byte(nil), data[even:]...)
	if even == 0 {
		return nil
	}
	if pcm := p.rs.push(pcmle.DecodeInt16(data[:even])); len(pcm) > 0 {
		if err := p.onPCM(pcmle.Int16Bytes(pcm)); err != nil {
			return fmt.Errorf("speech/openai-tts: PCM receiver: %w", err)
		}
	}
	return nil
}
