package hub

import (
	"context"
	"encoding/binary"
	"math"
	"strings"
	"sync"
	"testing"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// print — a normalised fingerprint from a direction: basis i with a bit of j.
func print32(i, j int, mix float64) []float32 {
	v := make([]float32, 32)
	v[i] = float32(1 - mix)
	v[j] += float32(mix)
	var n float64
	for _, x := range v {
		n += float64(x) * float64(x)
	}
	for k := range v {
		v[k] /= float32(math.Sqrt(n))
	}
	return v
}

func encodePrint(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
	}
	return b
}

func TestEnrollName(t *testing.T) {
	for text, want := range map[string]string{
		"Запомни мой голос, меня зовут Глаша.": "Глаша",
		"запомни голос, я Инна Павловна":       "Инна Павловна",
		"Меня зовут Федя, запомни мой голос!":  "Федя",
		"запомни мой голос":                    "",
		"Запомни мой голос, это Гоша.":         "Гоша",
	} {
		if got := enrollName(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// speech — a turn with a fingerprint: the opening (a wake or a reply window), a frame, the end of the phrase.
func (e *replyEnv) speech(t *testing.T, id uint32, followup bool, vp []float32) {
	t.Helper()
	if followup {
		e.event(t, &stationv1.Event{Kind: &stationv1.Event_Listening{Listening: &stationv1.ListeningStarted{
			TurnId: id, StreamId: id, Reason: stationv1.ListenReason_LISTEN_REASON_FOLLOWUP,
		}}})
	} else {
		e.event(t, &stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: id, StreamId: id}}})
	}
	if err := e.cl.AudioFrame(&stationv1.AudioFrame{StreamId: id, Data: []byte{1, 2, 3}}); err != nil {
		t.Fatal(err)
	}
	e.event(t, &stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{
		TurnId: id, Reason: stationv1.EndReason_END_REASON_SILENCE, Voiceprint: encodePrint(vp),
	}}})
}

// script — STT that returns utterances in turn.
type script struct {
	mu    sync.Mutex
	lines []string
}

func (s *script) next() (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lines) == 0 {
		return "", 0
	}
	line := s.lines[0]
	s.lines = s.lines[1:]
	return line, 0
}

func TestEnrollByVoiceThenRecognise(t *testing.T) {
	stt := &script{lines: []string{
		"Алиса, запомни мой голос, меня зовут Глаша.",
		"Раз, два, три.",
		"Мама мыла раму.",
		"Алиса, кто я?",
		"Алиса, какие у меня планы?",
		"Алиса, забудь мой голос.",
	}}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, stt.next), tts.url, &scriptModel{reply: answering("Планов нет.")})
	answer := func(n int) string {
		var rec string
		waitFor(t, "the turn's answer", func() bool {
			list, _ := env.h.turn.turns.memory.List(context.Background(), turnlogQuery(n))
			if len(list) < n {
				return false
			}
			rec = list[0].Answer
			return true
		})
		env.playbackFinished(t, false)
		return rec
	}

	env.speech(t, 1, false, print32(0, 1, 0.1))
	if got := answer(1); got != "Глаша, скажите ещё какую-нибудь фразу." {
		t.Fatalf("recording start: %q", got)
	}
	waitFor(t, "window for the second phrase", func() bool { return env.station.count(isListen) == 1 })
	env.speech(t, 2, true, print32(0, 2, 0.1))
	if got := answer(2); got != phraseVoiceMore {
		t.Fatalf("second phrase: %q", got)
	}
	waitFor(t, "window for the third phrase", func() bool { return env.station.count(isListen) == 2 })
	env.speech(t, 3, true, print32(0, 3, 0.1))
	if got := answer(3); got != "Запомнила, Глаша." {
		t.Fatalf("recording end: %q", got)
	}
	if p := env.h.turn.voices.people.Voices.List(); len(p) != 1 || p[0].Samples != 3 {
		t.Fatalf("profile: %+v", p)
	}

	env.speech(t, 4, false, print32(0, 4, 0.12))
	if got := answer(4); got != "Вы — Глаша." {
		t.Fatalf("who am I: %q", got)
	}
	ag := &captureAgent{}
	env.h.setAgent(ag)
	env.speech(t, 5, false, print32(0, 4, 0.12))
	answer(5)
	if req, ok := ag.last(); !ok || req.Speaker != "Глаша" {
		t.Fatalf("the agent does not know who is speaking: %+v", req)
	}
	if rec := lastTurn(t, env.h); rec.Speaker != "Глаша" || rec.SpeakerScore == nil || *rec.SpeakerScore < 0.9 {
		t.Fatalf("journal: %q %v", rec.Speaker, rec.SpeakerScore)
	}
	env.speech(t, 6, false, print32(0, 4, 0.12))
	if got := answer(6); got != "Забыла ваш голос и всё, что вы просили запомнить, Глаша." || len(env.h.turn.voices.people.Voices.List()) != 0 {
		t.Fatalf("forget: %q, %d profiles", got, len(env.h.turn.voices.people.Voices.List()))
	}
}

// Old firmware without fingerprints: the recording does not start, «кто я» honestly does not know.
func TestEnrollWithoutVoiceprint(t *testing.T) {
	m := &scriptModel{reply: answering("x")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) {
		return "Алиса, запомни мой голос, меня зовут Глаша.", 0
	}), tts.url, m)
	env.speakTurn(t, 1)
	waitFor(t, "answer", env.station.hasLast)
	if rec := lastTurn(t, env.h); rec.Answer != phraseVoiceNoPrint || rec.Route != routeVoiceEnroll {
		t.Fatalf("turn: %q %q", rec.Route, rec.Answer)
	}
	if env.h.turn.voices.enroll.get(testDevice) != nil {
		t.Fatal("a recording started without a fingerprint")
	}
}

func TestVoicesUI(t *testing.T) {
	h, _, ui := newUIHub(t)
	p, _ := h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	body := uiGet(t, ui, "/ui/api/voices").Body.String()
	if !strings.Contains(body, `"name":"Глаша"`) || strings.Contains(body, "embedding") {
		t.Fatalf("voices: %s", body)
	}
	if r := uiPost(t, ui, "/ui/api/voices/enroll", `{"device_id":"`+testDevice+`","name":"Федя"}`); r.Code != 200 {
		t.Fatalf("enroll: %d %s", r.Code, r.Body.String())
	}
	if !strings.Contains(uiGet(t, ui, "/ui/api/voices").Body.String(), `"enrollments":[{"device_id":"`+testDevice+`","station":"Спальня","name":"Федя","samples":0,"needed":3`) {
		t.Fatal("the recording is not visible")
	}
	if r := uiPost(t, ui, "/ui/api/voices/cancel", `{"device_id":"`+testDevice+`"}`); r.Code != 200 {
		t.Fatalf("cancel: %d", r.Code)
	}
	if r := uiPost(t, ui, "/ui/api/voices/enroll", `{"device_id":"OFFLINE","name":"Федя"}`); r.Code != 409 {
		t.Fatalf("offline: %d", r.Code)
	}
	if r := uiPost(t, ui, "/ui/api/voices/enroll", `{"device_id":"`+testDevice+`","name":""}`); r.Code != 400 {
		t.Fatalf("without a name: %d", r.Code)
	}
	if r := uiPost(t, ui, "/ui/api/voices/delete", `{"id":"`+p.ID+`"}`); r.Code != 200 || len(h.turn.voices.people.Voices.List()) != 0 {
		t.Fatalf("delete: %d", r.Code)
	}
}

func turnlogQuery(n int) turnlog.Query { return turnlog.Query{Limit: n} }
