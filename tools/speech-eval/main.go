// speech-eval measures the hub's TTS and STT quality with a round trip: corpus text →
// rutext.Speech (as in the hub) → qwen3-tts-ru → whisper → comparison with the reference
// (WER/CER), plus sound heuristics without listening (ms per letter, share of silence,
// longest pause, clipping). People's commands are degraded before STT like the station's
// microphone (noise, 16 kHz, Opus); noise without speech checks for hallucinations.
//
//	go run ./tools/speech-eval -tts $TTS -stt $STT -out /tmp/eval/base.json            # corpus
//	go run ./tools/speech-eval -tts $TTS -stt $STT -real /tmp/real -out /tmp/eval/r.json  # live recordings
//
// Synthesis is cached by text (-cache): a rerun with different STT parameters
// does not touch the cache. Needs ffmpeg and your own TTS and STT (-tts, -stt).
package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
)

var noiseAmp = flag.String("noise", "0.02", "amplitude of pink noise in commands (0.02 ≈ SNR 20 dB, 0.06 ≈ 10 dB)")

type entry struct {
	Kind, ID, Input, Ref string
}

// variant is a set of whisper request parameters.
type variant struct {
	Name     string
	Prompt   string
	Hotwords string
	VAD      string // "", "true", "false"
	Lang     string
	Client   bool // the hub's real speech.Speaches (prompt, filter, retry)
}

type result struct {
	ID, Kind, Variant string
	Sent              string  // what went to TTS
	Ref, Hyp          string  // reference and recognised text
	WER, CER          float64 // over normalised words/letters
	Errs, Words       int
	Audio             *audioStats `json:",omitempty"`
	Segs              []segment   `json:",omitempty"`
}

type audioStats struct {
	Seconds     float64
	MsPerChar   float64
	SilenceFrac float64 // share of 20 ms frames quieter than -45 dBFS
	LongestGap  float64 // longest pause inside the speech, s
	Clipped     int     // samples at full scale
	PeakDBFS    float64
	LeadSilence float64
}

func main() {
	corpus := flag.String("corpus", "tools/speech-eval/corpus.txt", "corpus")
	ttsURL := flag.String("tts", "", "WS TTS, for example wss://tts.example.lan/v1/audio/speech/stream (required)")
	sttURL := flag.String("stt", "", "speaches /v1, for example https://whisper.example.lan/v1 (required)")
	model := flag.String("model", "deepdml/faster-whisper-large-v3-turbo-ct2", "whisper model")
	cache := flag.String("cache", "/tmp/speech-eval/cache", "synthesis cache")
	out := flag.String("out", "", "JSON with the results")
	variants := flag.String("variants", "hub", "comma-separated STT variants (see variantSet)")
	kinds := flag.String("kinds", "say,cmd,noise", "which corpus lines to run")
	real := flag.String("real", "", "directory of live recordings <id>.ogg + refs.txt (\"id | reference\"): run them instead of the corpus")
	raw := flag.Bool("raw", false, "say: send the input to TTS as is, without rutext.Speech")
	only := flag.String("only", "", "only these comma-separated ids")
	rescore := flag.String("rescore", "", "recompute the WER of a saved JSON against the references of the current corpus")
	flag.Parse()
	if err := os.MkdirAll(*cache, 0o755); err != nil {
		log.Fatal(err)
	}
	var vs []variant
	for _, n := range strings.Split(*variants, ",") {
		v, ok := variantSet[n]
		if !ok {
			log.Fatalf("no variant %q", n)
		}
		v.Name = n
		vs = append(vs, v)
	}
	// There are no default addresses: every mode except rescoring needs STT, the corpus needs TTS.
	if *rescore == "" && (*sttURL == "" || (*real == "" && *ttsURL == "")) {
		log.Fatal("-stt and (except with -real) -tts are required: the addresses of your whisper and TTS")
	}
	stt := &sttClient{base: strings.TrimRight(*sttURL, "/"), model: *model}

	var results []result
	if *rescore != "" {
		results = rescoreFile(*rescore, *corpus)
		vs = nil
	} else if *real != "" {
		results = runReal(*real, stt, vs)
	} else {
		es, err := readCorpus(*corpus)
		if err != nil {
			log.Fatal(err)
		}
		keep := map[string]bool{}
		for _, k := range strings.Split(*kinds, ",") {
			keep[k] = true
		}
		ids := map[string]bool{}
		for _, id := range strings.Split(*only, ",") {
			if id != "" {
				ids[id] = true
			}
		}
		tts := speech.NewTTS(*ttsURL, "")
		for _, e := range es {
			if !keep[e.Kind] || (len(ids) > 0 && !ids[e.ID]) {
				continue
			}
			sent := e.Input
			if e.Kind == "say" && !*raw {
				sent = rutext.Speech(e.Input)
			}
			audio, st, err := clip(tts, e, sent, *cache)
			if err != nil {
				log.Printf("%s: %v", e.ID, err)
				continue
			}
			for _, v := range vs {
				hyp, segs, err := stt.transcribeSegs(audio, v)
				if err != nil {
					log.Printf("%s/%s: %v", e.ID, v.Name, err)
					continue
				}
				r := score(e.ID, e.Kind, v.Name, sent, e.Ref, hyp)
				r.Audio, r.Segs = st, segs
				results = append(results, r)
			}
		}
	}
	report(results, vs)
	if *out != "" {
		b, _ := json.MarshalIndent(results, "", " ")
		if err := os.WriteFile(*out, b, 0o644); err != nil {
			log.Fatal(err)
		}
	}
}

// variantSet is what gets compared (docs/speech-quality.md). hub is the hub's request before
// 2026-11-29, client is the real speech.Speaches (new prompt, explicit VAD,
// loop filter, retry without the prompt on echo).
var variantSet = map[string]variant{
	"hub":      {Lang: "ru", Prompt: hubPrompt},
	"client":   {Client: true},
	"noprompt": {Lang: "ru"},
	"auto":     {},
	"novad":    {Lang: "ru", Prompt: hubPrompt, VAD: "false"},
	"hotwords": {Lang: "ru", Hotwords: "Алиса шторы подсветка прихожая кухня спальня кабинет громкость погода таймер"},
	// one complex command instead of a list: better on live recordings, worse on short
	// commands in noise and with the echo «Громкость 70, погода в Праге» instead of «стоп»
	"compound": {Lang: "ru", Prompt: "Алиса, открой шторы в спальне и включи подсветку на кухне. Громкость 70, погода в Праге."},
	// a vocabulary as a list: in noise whisper copies the style and loops «ты, ты, ты»
	"list": {Lang: "ru", Prompt: "Алиса, Яндекс. Шторы, подсветка, свет, прихожая, кухня, спальня, кабинет, детская, гостиная. " +
		"Громкость 70, погода в Праге, таймер, будильник, следующий трек."},
}

// hubPrompt is the hub's prompt before 2026-11-29 (the measurement baseline).
const hubPrompt = "Алиса, включи музыку. Алиса, громкость 70. Алиса, громче. " +
	"Алиса, тише. Алиса, пауза. Алиса, дальше. Алиса, какая погода? " +
	"Алиса, какая погода в Праге? Алиса, погода в Лиссабоне на неделю. " +
	"Алиса, включи свет на кухне."

func readCorpus(path string) ([]entry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var es []entry
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "|")
		if len(f) != 4 {
			return nil, fmt.Errorf("line %q: want 4 fields", line)
		}
		es = append(es, entry{
			Kind: strings.TrimSpace(f[0]), ID: strings.TrimSpace(f[1]),
			Input: strings.ReplaceAll(strings.TrimSpace(f[2]), `\n`, "\n"), Ref: strings.TrimSpace(f[3]),
		})
	}
	return es, nil
}

// clip returns the sound of a corpus line for STT (WAV or Ogg) and the synthesis heuristics.
func clip(tts *speech.TTS, e entry, sent, cache string) ([]byte, *audioStats, error) {
	if e.Kind == "noise" {
		return noise(e.ID, e.Input, cache)
	}
	key := "v1|" + sent
	if us := speech.Utterances(sent, speech.MaxUtterance); len(us) > 1 {
		key = "v2|" + strings.Join(us, "|") // synthesis by phrase (TTSSession.Speak)
	}
	sum := sha1.Sum([]byte(key))
	wav := filepath.Join(cache, hex.EncodeToString(sum[:8])+".wav")
	pcm, err := readWAV(wav)
	if err != nil {
		pcm, err = synth(tts, sent)
		if err != nil {
			return nil, nil, err
		}
		if err := os.WriteFile(wav, wavBytes(pcm, 24000), 0o644); err != nil {
			return nil, nil, err
		}
	}
	st := stats(pcm, 24000, letters(e.Ref))
	if e.Kind != "cmd" {
		b, err := os.ReadFile(wav)
		return b, st, err
	}
	b, err := degrade(wav)
	return b, st, err
}

func synth(tts *speech.TTS, text string) ([]int16, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	s, err := tts.Session(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = s.Close() }()
	var pcm []int16
	err = s.Speak(ctx, text, func(p []byte) error { pcm = append(pcm, pcmle.DecodeInt16(p)...); return nil })
	return pcm, err
}

// degrade imitates the station's microphone: room noise (SNR ≈ 20 dB), a light echo, 16 kHz,
// Opus 24 kbit/s in Ogg, half a second of silence at the edges (the wake preroll and the VAD tail).
func degrade(wav string) ([]byte, error) {
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-i", wav,
		"-f", "lavfi", "-i", "anoisesrc=color=pink:amplitude="+*noiseAmp+":sample_rate=24000:seed=7",
		"-filter_complex",
		"[0:a]adelay=500,apad=pad_dur=0.5,aecho=0.8:0.5:40:0.25,volume=0.7[s];[s][1:a]amix=inputs=2:duration=first:normalize=0,highpass=f=120,lowpass=f=7000",
		"-ar", "16000", "-ac", "1", "-c:a", "libopus", "-b:a", "24k", "-f", "ogg", "-")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %v: %s", err, errb.String())
	}
	return out.Bytes(), nil
}

// noise is a signal without speech: ids n-silence* are near silence (noise at -70 dBFS), n-pink/brown/white
// are room noise at -35 dBFS.
func noise(id, secs, cache string) ([]byte, *audioStats, error) {
	color, amp := "pink", "0.02"
	switch {
	case strings.Contains(id, "silence"):
		amp = "0.0003"
	case strings.Contains(id, "brown"):
		color = "brown"
	case strings.Contains(id, "white"):
		color, amp = "white", "0.01"
	}
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi",
		"-i", fmt.Sprintf("anoisesrc=color=%s:amplitude=%s:sample_rate=16000:duration=%s:seed=3", color, amp, secs),
		"-ac", "1", "-c:a", "libopus", "-b:a", "24k", "-f", "ogg", "-")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, nil, fmt.Errorf("ffmpeg: %v: %s", err, errb.String())
	}
	return out.Bytes(), nil, nil
}

type sttClient struct {
	base, model string
}

type segment struct {
	Text             string  `json:"text"`
	NoSpeechProb     float64 `json:"no_speech_prob"`
	AvgLogprob       float64 `json:"avg_logprob"`
	CompressionRatio float64 `json:"compression_ratio"`
}

func (c *sttClient) transcribe(audio []byte, v variant) (string, error) {
	if v.Client {
		return speech.NewSpeaches(c.base, c.model, "").Transcribe(context.Background(), bytes.NewReader(audio))
	}
	hyp, _, err := c.transcribeSegs(audio, v)
	return hyp, err
}

func (c *sttClient) transcribeSegs(audio []byte, v variant) (string, []segment, error) {
	if v.Client {
		hyp, err := c.transcribe(audio, v)
		return hyp, nil, err
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	h := make(textproto.MIMEHeader)
	name, ctype := "audio.wav", "audio/wav"
	if bytes.HasPrefix(audio, []byte("OggS")) {
		name, ctype = "audio.ogg", "audio/ogg"
	}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+name+`"`)
	h.Set("Content-Type", ctype)
	p, _ := mw.CreatePart(h)
	_, _ = p.Write(audio)
	field := func(k, val string) {
		if val != "" {
			_ = mw.WriteField(k, val)
		}
	}
	field("model", c.model)
	field("language", v.Lang)
	field("prompt", v.Prompt)
	field("hotwords", v.Hotwords)
	field("vad_filter", v.VAD)
	field("response_format", "verbose_json")
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, c.base+"/audio/transcriptions", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return "", nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, b)
	}
	var out struct {
		Text     string    `json:"text"`
		Segments []segment `json:"segments"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return "", nil, err
	}
	if os.Getenv("SEGMENTS") != "" {
		for _, s := range out.Segments {
			fmt.Fprintf(os.Stderr, "    seg ns=%.2f lp=%.2f cr=%.2f %q\n", s.NoSpeechProb, s.AvgLogprob, s.CompressionRatio, s.Text)
		}
	}
	return strings.TrimSpace(out.Text), out.Segments, nil
}

func rescoreFile(path, corpus string) []result {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	var old []result
	if err := json.Unmarshal(b, &old); err != nil {
		log.Fatal(err)
	}
	refs := map[string]string{}
	if es, err := readCorpus(corpus); err == nil {
		for _, e := range es {
			refs[e.ID] = e.Ref
		}
	}
	out := make([]result, 0, len(old))
	for _, r := range old {
		ref, ok := refs[r.ID]
		if !ok {
			ref = r.Ref
		}
		n := score(r.ID, r.Kind, r.Variant, r.Sent, ref, r.Hyp)
		n.Audio, n.Segs = r.Audio, r.Segs
		out = append(out, n)
	}
	return out
}

func runReal(dir string, stt *sttClient, vs []variant) []result {
	b, err := os.ReadFile(filepath.Join(dir, "refs.txt"))
	if err != nil {
		log.Fatal(err)
	}
	var out []result
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		id, ref, _ := strings.Cut(line, "|")
		id, ref = strings.TrimSpace(id), strings.TrimSpace(ref)
		audio, err := os.ReadFile(filepath.Join(dir, id+".ogg"))
		if err != nil {
			log.Printf("%s: %v", id, err)
			continue
		}
		for _, v := range vs {
			hyp, segs, err := stt.transcribeSegs(audio, v)
			if err != nil {
				log.Printf("%s/%s: %v", id, v.Name, err)
				continue
			}
			kind := "real"
			if ref == "" {
				kind = "real-noise"
			}
			r := score(id, kind, v.Name, "", ref, hyp)
			r.Segs = segs
			out = append(out, r)
		}
	}
	return out
}

// score compares with the reference; " / " in the reference separates acceptable variants
// (whisper writes numbers as digits, names sometimes in Latin, sometimes in Cyrillic); the
// closest one is taken.
func score(id, kind, vname, sent, ref, hyp string) result {
	best := result{}
	for k, alt := range strings.Split(ref, " / ") {
		r := score1(id, kind, vname, sent, alt, hyp)
		if k == 0 || r.Errs < best.Errs || (r.Errs == best.Errs && r.Words > best.Words) {
			best = r
		}
	}
	best.Ref = ref
	return best
}

func score1(id, kind, vname, sent, ref, hyp string) result {
	r, h := words(ref), words(hyp)
	e := editDistance(r, h)
	rc, hc := []rune(strings.Join(r, " ")), []rune(strings.Join(h, " "))
	ce := editDistance(rc, hc)
	res := result{ID: id, Kind: kind, Variant: vname, Sent: sent, Ref: ref, Hyp: hyp, Errs: e, Words: len(r)}
	if len(r) > 0 {
		res.WER = float64(e) / float64(len(r))
		res.CER = float64(ce) / float64(len(rc))
	} else {
		res.WER = float64(len(h)) // noise: every "heard" word is an error
		res.CER = float64(len(hc))
	}
	return res
}

func report(rs []result, vs []variant) {
	type agg struct{ errs, words, n, noiseWords, noiseN int }
	byKV := map[string]*agg{}
	for _, r := range rs {
		k := r.Kind + "/" + r.Variant
		a := byKV[k]
		if a == nil {
			a = &agg{}
			byKV[k] = a
		}
		a.n++
		if r.Words == 0 {
			a.noiseN++
			a.noiseWords += len(words(r.Hyp))
			continue
		}
		a.errs += r.Errs
		a.words += r.Words
	}
	keys := make([]string, 0, len(byKV))
	for k := range byKV {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Println("| kind/variant | clips | WER | words hallucinated on no-speech clips |")
	fmt.Println("|---|---|---|---|")
	for _, k := range keys {
		a := byKV[k]
		wer := "—"
		if a.words > 0 {
			wer = fmt.Sprintf("%.1f%% (%d/%d)", 100*float64(a.errs)/float64(a.words), a.errs, a.words)
		}
		fmt.Printf("| %s | %d | %s | %d in %d clips |\n", k, a.n, wer, a.noiseWords, a.noiseN)
	}
	fmt.Println()
	sorted := append([]result(nil), rs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].WER > sorted[j].WER })
	fmt.Println("worst:")
	for _, r := range sorted {
		if r.WER == 0 {
			break
		}
		fmt.Printf("  %-14s %-12s WER %.2f  ref=%q\n      hyp=%q\n", r.ID, r.Variant, r.WER, r.Ref, r.Hyp)
	}
	fmt.Println("\naudio flags (ms/char outside 45..110, gap > 0.9 s, clipping, lead > 0.6 s):")
	seen := map[string]bool{}
	for _, r := range rs {
		if r.Audio == nil || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		a := r.Audio
		var flags []string
		if a.MsPerChar > 110 || a.MsPerChar < 45 {
			flags = append(flags, fmt.Sprintf("%.0f ms/char", a.MsPerChar))
		}
		if a.LongestGap > 0.9 {
			flags = append(flags, fmt.Sprintf("gap %.1f s", a.LongestGap))
		}
		if a.Clipped > 0 {
			flags = append(flags, fmt.Sprintf("%d clipped", a.Clipped))
		}
		if a.LeadSilence > 0.6 {
			flags = append(flags, fmt.Sprintf("lead %.1f s", a.LeadSilence))
		}
		if len(flags) > 0 {
			fmt.Printf("  %-14s %.1f s, silence %.0f%%: %s\n", r.ID, a.Seconds, 100*a.SilenceFrac, strings.Join(flags, ", "))
		}
	}
}

// words normalises for comparison: case, ё→е, digits as words (nominative:
// whisper writes «23 ноября», the case cannot be checked from digits), no punctuation.
func words(s string) []string {
	s = rutext.Fold(s)
	var b strings.Builder
	var num strings.Builder
	flush := func() {
		if num.Len() > 0 {
			d := num.String()
			for len(d) > 1 && d[0] == '0' { // «05» — «ноль пять»
				b.WriteString(" ноль ")
				d = d[1:]
			}
			var n int
			_, _ = fmt.Sscanf(d, "%d", &n)
			b.WriteString(" " + rutext.Num2WordsInt(n) + " ")
			num.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			num.WriteRune(r)
		case r == '%':
			flush()
			b.WriteString(" процент ")
		case isLetter(r):
			flush()
			b.WriteRune(r)
		default:
			flush()
			b.WriteRune(' ')
		}
	}
	flush()
	return strings.Fields(b.String())
}

func isLetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'а' && r <= 'я') || r == 'ё'
}

func letters(s string) int {
	n := 0
	for _, r := range strings.ToLower(s) {
		if isLetter(r) {
			n++
		}
	}
	return n
}

func editDistance[T comparable](a, b []T) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func stats(pcm []int16, rate, chars int) *audioStats {
	st := &audioStats{Seconds: float64(len(pcm)) / float64(rate)}
	if chars > 0 {
		st.MsPerChar = 1000 * st.Seconds / float64(chars)
	}
	frame := rate / 50
	var peak float64
	silent, total := 0, 0
	gap, longest := 0, 0
	started := false
	lead := 0
	for i := 0; i+frame <= len(pcm); i += frame {
		var sum float64
		for _, s := range pcm[i : i+frame] {
			v := float64(s)
			sum += v * v
			if math.Abs(v) > peak {
				peak = math.Abs(v)
			}
			if s >= 32700 || s <= -32700 {
				st.Clipped++
			}
		}
		db := 10 * math.Log10(sum/float64(frame)/(32768*32768)+1e-12)
		total++
		if db < -45 {
			silent++
			if started {
				gap++
			} else {
				lead++
			}
			continue
		}
		if started && gap > longest {
			longest = gap
		}
		started, gap = true, 0
	}
	if total > 0 {
		st.SilenceFrac = float64(silent) / float64(total)
	}
	st.LongestGap = float64(longest) * 0.02
	st.LeadSilence = float64(lead) * 0.02
	st.PeakDBFS = 20 * math.Log10(peak/32768+1e-12)
	return st
}

func wavBytes(pcm []int16, rate int) []byte {
	var b bytes.Buffer
	data := len(pcm) * 2
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+data))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(data))
	_ = binary.Write(&b, binary.LittleEndian, pcm)
	return b.Bytes()
}

func readWAV(path string) ([]int16, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) < 44 {
		return nil, fmt.Errorf("short WAV")
	}
	pcm := make([]int16, (len(b)-44)/2)
	_ = binary.Read(bytes.NewReader(b[44:]), binary.LittleEndian, pcm)
	return pcm, nil
}
