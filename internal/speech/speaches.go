package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

// Speaches is the STT client for speaches 0.8.3 (OpenAI-compatible API,
// /v1/audio/transcriptions). The hub sends finished Ogg/Opus without
// re-encoding: ffmpeg inside speaches decodes it itself
// (design.md §5.4), the server only needs the model, language and prompt.
// Parameter measurements: docs/speech-quality.md.
type Speaches struct {
	// Language is the recognition hint, "ru" by default; an empty
	// string means the field is not sent at all.
	Language string
	// Prompt is whisper's initial prompt (the prompt field), by default
	// DefaultPrompt; an empty string means the field is not sent at all.
	Prompt string

	baseURL string
	model   string
	apiKey  string
	client  *http.Client
	// plain means the server rejected vad_filter or verbose_json (OpenAI-compatible, but not speaches):
	// later requests go without them, and the answer is json with a single text.
	plain atomic.Bool
}

// DefaultPrompt is the remote-control vocabulary for whisper. A turn is a short command
// without context, the AEC feed is quiet and smeared, and turbo without a prompt
// fills in words at random: «громкость 40/30» → «дрон 540», «дробь
// из 30» (live turn recordings, 2026-10-27; now the «Разговоры» page of the hub UI), «Алиса, открой шторы» →
// «Алиса, трое шторы», «что в списке покупок» → «что в списке погода»
// (2026-11-29: three weather phrases pulled too hard; one was replaced with lists). Without a prompt the command WER is twice as high
// (docs/speech-quality.md). The number is deliberately foreign (70), the cities are baits
// (Прага): they hold the slots «громкость N» and «погода в городе» without
// standing in for the real values. Phrases are sentences with digits: whisper
// copies the prompt's style (numbers as digits, the address followed by a comma).
//
// The flip side of a prompt is echo: on noise and fragments whisper
// returns one of its phrases («Алиса, включи свет на кухне» instead of «выключи везде
// свет», a loop of «Алиса, громкость 80» ×20). Against it Transcribe
// asks again without the prompt (echoesPrompt), so the actionable phrases
// here carry baits rather than the most frequent commands.
const DefaultPrompt = "Алиса, включи музыку. Алиса, громкость 70. Алиса, громче. Алиса, тише. Алиса, пауза. " +
	"Алиса, стоп. Алиса, дальше. Алиса, следующий трек. Алиса, открой шторы в спальне. Алиса, какая погода? " +
	"Алиса, какая погода в Праге? Алиса, добавь хлеб в список покупок. Алиса, что в списке дел? " +
	"Алиса, включи подсветку в прихожей."

// NewSpeaches creates the client. baseURL is the OpenAI API root (for example
// "http://stt.example.lan:8000/v1"); apiKey is optional, for a
// home whisper it is empty.
func NewSpeaches(baseURL, model, apiKey string) *Speaches {
	return &Speaches{
		Language: "ru",
		Prompt:   DefaultPrompt,
		baseURL:  strings.TrimRight(baseURL, "/"),
		model:    model,
		apiKey:   apiKey,
		client:   &http.Client{},
	}
}

// Segment is a speaches verbose_json segment with whisper's own scores.
type Segment struct {
	Text             string  `json:"text"`
	NoSpeechProb     float64 `json:"no_speech_prob"`
	AvgLogprob       float64 `json:"avg_logprob"`
	CompressionRatio float64 `json:"compression_ratio"`
}

type transcription struct {
	Text     string    `json:"text"`
	Segments []Segment `json:"segments"`
}

// Transcribe sends Ogg/Opus for recognition and returns the text. The timeout
// comes from the turn's ctx: long utterances on large-v3-turbo take
// fractions of a second, but a tail of silence must not hang the turn forever.
//
// The transcript is cleaned per segment (FilterSegments). If it repeats
// a prompt phrase (echoesPrompt), the recording is recognised a second time without the prompt:
// if they agree in meaning the first stays (its words are more accurate); if not, it
// was an echo and the second is right (usually empty or «Продолжение следует», which
// the hub drops). The second request happens only on such turns.
func (s *Speaches) Transcribe(ctx context.Context, ogg io.Reader) (string, error) {
	// The body is assembled in memory: one turn's Ogg is hundreds of kilobytes,
	// there is no need to retry or stream it.
	audio, err := io.ReadAll(ogg)
	if err != nil {
		return "", fmt.Errorf("speech/speaches: audio: %w", err)
	}
	res, err := s.request(ctx, audio, s.Prompt)
	if err != nil {
		return "", err
	}
	raw := JoinSegments(res.Segments)
	text := JoinSegments(FilterSegments(res.Segments))
	if len(res.Segments) == 0 {
		raw = strings.TrimSpace(res.Text) // a server without segments (old speaches, json)
		text = raw
	}
	if s.Prompt == "" || !(echoesPrompt(text, s.Prompt) || loopsPrompt(raw, s.Prompt)) {
		return text, nil
	}
	plain, err := s.request(ctx, audio, "")
	if err != nil {
		return text, nil // the second ask is a safeguard; without it the first transcript stays
	}
	second := JoinSegments(FilterSegments(plain.Segments))
	if len(plain.Segments) == 0 {
		second = strings.TrimSpace(plain.Text)
	}
	if sharesContent(text, second) {
		return text, nil
	}
	return second, nil
}

// httpStatusError means the server answered with a non-2xx status.
type httpStatusError struct {
	code int
	body string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("speech/speaches: HTTP %d: %s", e.code, e.body)
}

// request is one recognition request. A server that answers 400 to the speaches fields
// (vad_filter, verbose_json) gets the same request without them; if that works, it stays so.
func (s *Speaches) request(ctx context.Context, audio []byte, prompt string) (transcription, error) {
	if s.plain.Load() {
		return s.send(ctx, audio, prompt, true)
	}
	res, err := s.send(ctx, audio, prompt, false)
	var he *httpStatusError
	if err == nil || !errors.As(err, &he) || he.code != http.StatusBadRequest {
		return res, err
	}
	plain, perr := s.send(ctx, audio, prompt, true)
	if perr != nil {
		return res, err // a 400 on the full request is a reason worth showing
	}
	s.plain.Store(true)
	return plain, nil
}

func (s *Speaches) send(ctx context.Context, audio []byte, prompt string, plain bool) (transcription, error) {
	var res transcription
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	// CreateFormFile sets application/octet-stream, while speaches looks
	// at the part's name and type, so we build it by hand.
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="audio.ogg"`)
	h.Set("Content-Type", "audio/ogg")
	part, err := mw.CreatePart(h)
	if err != nil {
		return res, fmt.Errorf("speech/speaches: multipart: %w", err)
	}
	if _, err := part.Write(audio); err != nil {
		return res, fmt.Errorf("speech/speaches: audio: %w", err)
	}
	fields := [][2]string{
		{"model", s.model},
		{"language", s.Language},
		{"prompt", prompt},
		// VAD (Silero) cuts silence before the decoder: without it whisper
		// returns the prompt in a loop on noise. In speaches 0.8.3 it is on
		// by default anyway; the field states it explicitly in case the default changes.
		{"vad_filter", "true"},
		// verbose_json gives segments with compression_ratio for FilterSegments.
		{"response_format", "verbose_json"},
	}
	if plain {
		fields = [][2]string{{"model", s.model}, {"language", s.Language}, {"prompt", prompt}, {"response_format", "json"}}
	}
	for _, f := range fields {
		if f[1] == "" {
			continue
		}
		if err := mw.WriteField(f[0], f[1]); err != nil {
			return res, fmt.Errorf("speech/speaches: multipart: %w", err)
		}
	}
	if err := mw.Close(); err != nil {
		return res, fmt.Errorf("speech/speaches: multipart: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/audio/transcriptions", &body)
	if err != nil {
		return res, fmt.Errorf("speech/speaches: %w", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if s.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.apiKey)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return res, fmt.Errorf("speech/speaches: request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// The body is limited: this is diagnostics, not forwarding the whole
		// error page.
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return res, &httpStatusError{code: resp.StatusCode, body: strings.TrimSpace(string(b))}
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return res, fmt.Errorf("speech/speaches: parsing the response: %w", err)
	}
	return res, nil
}

// loopRatio is the compression_ratio above which a segment counts as a decoder
// loop (the same 2.4 threshold whisper itself uses to restart with
// temperature; speaches sends a single temperature, so there is no restart).
const loopRatio = 2.4

// FilterSegments cleans decoder loops out of segments: a phrase repeated in a row
// stays once («Алиса, громкость 80.» ×20 → one), and a segment
// that is still one word in a loop after that («ты, ты, ты…») is dropped
// entirely. Transcribe catches the prompt echo.
func FilterSegments(segs []Segment) []Segment {
	out := make([]Segment, 0, len(segs))
	for _, sg := range segs {
		text := strings.TrimSpace(sg.Text)
		if sg.CompressionRatio > loopRatio {
			text = collapseSentenceLoop(text)
			if wordLoop(text) {
				continue
			}
		}
		if text == "" {
			continue
		}
		sg.Text = text
		out = append(out, sg)
	}
	return out
}

// JoinSegments joins segment texts with spaces.
func JoinSegments(segs []Segment) string {
	parts := make([]string, 0, len(segs))
	for _, s := range segs {
		if t := strings.TrimSpace(s.Text); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

// collapseSentenceLoop turns identical consecutive sentences into one.
func collapseSentenceLoop(text string) string {
	parts := rutext.SplitSentences(text)
	out := parts[:0]
	for _, p := range parts {
		if len(out) > 0 && sameWords(out[len(out)-1], p) {
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, " ")
}

// wordLoop is the same word four or more times in a row.
func wordLoop(text string) bool {
	w := rutext.Words(text)
	run := 1
	for i := 1; i < len(w); i++ {
		if w[i] == w[i-1] {
			run++
			if run >= 4 {
				return true
			}
		} else {
			run = 1
		}
	}
	return false
}

func sameWords(a, b string) bool {
	return strings.Join(rutext.Words(a), " ") == strings.Join(rutext.Words(b), " ")
}

// wakeWords are forms of address that do not count as words when comparing with the prompt: wake
// names and how whisper writes them.
var wakeWords = func() map[string]bool {
	set := map[string]bool{"лиса": true, "алисса": true}
	for _, w := range rutext.WakeWords() {
		set[w] = true
	}
	return set
}()

func contentWords(s string) []string {
	var out []string
	for _, w := range rutext.Words(s) {
		if !wakeWords[w] {
			out = append(out, w)
		}
	}
	return out
}

// echoesPrompt reports whether the transcript looks like an echo of the prompt: it contains a whole
// prompt phrase of three or more words or with a number («открой шторы в
// спальне», «громкость 70»), a prompt bait, i.e. its number or proper
// name («Праге»), or a prompt phrase repeated in a loop. Short
// frequent commands («громче», «какая погода») are not worth asking again: their echo
// is harmless, and the extra request would cost time on every such turn.
func echoesPrompt(text, prompt string) bool {
	got := contentWords(text)
	if len(got) == 0 {
		return false
	}
	joined := " " + strings.Join(got, " ") + " "
	for _, sentence := range rutext.SplitSentences(prompt) {
		w := contentWords(sentence)
		hasDigit := strings.IndexFunc(sentence, unicode.IsDigit) >= 0
		if len(w) >= 3 || (hasDigit && len(w) >= 1) {
			if strings.Contains(joined, " "+strings.Join(w, " ")+" ") {
				return true
			}
		}
	}
	for _, bait := range promptBaits(prompt) {
		for _, g := range got {
			if g == bait || (len([]rune(bait)) > 4 && strings.HasPrefix(g, string([]rune(bait)[:4]))) {
				return true
			}
		}
	}
	return false
}

// loopsPrompt is a prompt phrase three or more times in a row: «Алиса, громче.» ×15
// from a 0.7 s recording (a live turn, 2026-11-28). whisper answers noise, not speech,
// with a loop on a prompt phrase, even if the phrase itself is a short command.
func loopsPrompt(raw, prompt string) bool {
	promptSet := map[string]bool{}
	for _, p := range rutext.SplitSentences(prompt) {
		promptSet[strings.Join(rutext.Words(p), " ")] = true
	}
	parts := rutext.SplitSentences(raw)
	run := 1
	for i := 1; i < len(parts); i++ {
		if !sameWords(parts[i], parts[i-1]) {
			run = 1
			continue
		}
		run++
		if run >= 3 && promptSet[strings.Join(rutext.Words(parts[i]), " ")] {
			return true
		}
	}
	return false
}

// promptBaits are the prompt's numbers and proper names (capitalised not at the start
// of a sentence and not the address): they almost never occur in a real utterance.
func promptBaits(prompt string) []string {
	var out []string
	for _, sentence := range rutext.SplitSentences(prompt) {
		fields := strings.Fields(sentence)
		for i, f := range fields {
			w := strings.TrimFunc(f, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
			if w == "" {
				continue
			}
			first, _ := utf8.DecodeRuneInString(w)
			lw := rutext.Fold(w)
			switch {
			case unicode.IsDigit(first):
				out = append(out, lw)
			case i > 0 && unicode.IsUpper(first) && !wakeWords[lw]:
				out = append(out, lw)
			}
		}
	}
	return out
}

// commandWords are common command words: a match on them does not mean two
// transcripts are about the same thing («включи подсветку в прихожей» and «включи свет на кухне»).
var commandWords = map[string]bool{"вклю": true, "выкл": true, "откр": true, "закр": true, "сдел": true,
	"пост": true, "како": true, "кака": true, "каки": true, "скаж": true, "расс": true, "найд": true,
	"запу": true, "оста": true, "пожа": true, "сейч": true}

// sharesContent reports whether two transcripts share a meaningful word (by the first
// four letters: «спальне» and «спальню» are the same word).
func sharesContent(a, b string) bool {
	stem := func(w string) string {
		r := []rune(w)
		if len(r) > 4 {
			r = r[:4]
		}
		return string(r)
	}
	seen := map[string]bool{}
	for _, w := range contentWords(a) {
		if (len([]rune(w)) >= 3 || unicode.IsDigit([]rune(w)[0])) && !commandWords[stem(w)] {
			seen[stem(w)] = true
		}
	}
	for _, w := range contentWords(b) {
		if seen[stem(w)] {
			return true
		}
	}
	return false
}
