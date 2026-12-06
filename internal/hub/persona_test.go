package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/agent/stationtools"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
	"github.com/alice-and-cheshire/cheshire/internal/people"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestAddressedPhrases(t *testing.T) {
	u, ok := ringUtterance("reminder", "позвонить маме", false, "Глаша")
	if !ok || u.Text != "Глаша, напоминание: позвонить маме." || u.Generic != phraseReminder {
		t.Fatalf("reminder: %+v", u)
	}
	if u, ok := ringUtterance("alarm", "", false, "Федя"); !ok || u.Text != "Федя, будильник." {
		t.Fatalf("alarm without a label: %+v %v", u, ok)
	}
	if _, ok := ringUtterance("alarm", "", false, ""); ok {
		t.Fatal("nobody's alarm without a label spoke")
	}
	if _, ok := ringUtterance("reminder", "x", true, "Глаша"); ok {
		t.Fatal("a repeat after snooze spoke")
	}
	if u := addressed(timerUtterance("timer", ""), "Глаша"); u.Text != "Глаша, время вышло!" && !strings.HasPrefix(u.Text, "Глаша, ") {
		t.Fatalf("timer: %+v", u)
	}
}

func traitsOf(child, female float32) *stationv1.SpeakerTraits {
	return &stationv1.SpeakerTraits{ChildScore: child, FemaleScore: female, Child: child > 0.6, Female: female > 0.55,
		AdultConfident: child < 0.25, ModelVersion: "test"}
}

func TestChildModeDecision(t *testing.T) {
	h := newTestHub(discardLog(), Config{}, testRegistry(t))
	for _, c := range []struct {
		name   string
		rep    turnReport
		want   string
		config Config
	}{
		{"child profile", turnReport{speakerID: "p", speakerChild: true, in: turnInput{traits: traitsOf(0.1, 0.5)}}, childByProfile, Config{}},
		{"an adult profile beats the classifier", turnReport{speakerID: "p", in: turnInput{traits: traitsOf(0.95, 0.5)}}, "", Config{}},
		{"unknown confident child", turnReport{in: turnInput{traits: traitsOf(0.9, 0.5)}}, childByVoice, Config{}},
		{"doubt is not a child", turnReport{in: turnInput{traits: traitsOf(0.7, 0.5)}}, "", Config{}},
		{"no estimate", turnReport{}, "", Config{}},
		{"classifier off", turnReport{in: turnInput{traits: traitsOf(0.99, 0.5)}}, "", Config{ChildByVoiceOff: true}},
		{"own threshold", turnReport{in: turnInput{traits: traitsOf(0.7, 0.5)}}, childByVoice, Config{ChildScore: 0.65}},
	} {
		h.turn.voices.cfg = c.config
		if got := h.turn.voices.childMode(&c.rep); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// speechWith — a turn with a fingerprint and an age estimate from the speaker.
func (e *replyEnv) speechWith(t *testing.T, id uint32, vp []float32, tr *stationv1.SpeakerTraits) {
	t.Helper()
	e.event(t, &stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: id, StreamId: id, CaScore: new(float32(9.5))}}})
	if err := e.cl.AudioFrame(&stationv1.AudioFrame{StreamId: id, Data: []byte{1, 2, 3}}); err != nil {
		t.Fatal(err)
	}
	se := &stationv1.SpeechEnded{TurnId: id, Reason: stationv1.EndReason_END_REASON_SILENCE, Traits: tr, SpeechEnhancement: "blend"}
	if vp != nil {
		se.Voiceprint = encodePrint(vp)
	}
	e.event(t, &stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: se}})
}

// The agent gets the name, memory and a greeting (once), child mode by the profile flag and by a
// confident classifier for an unknown voice; the turn journal gets the estimates and score.
func TestPersonaReachesAgent(t *testing.T) {
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, что на ужин?", 0 }), tts.url, &scriptModel{reply: answering("x")})
	ag := &captureAgent{}
	env.h.setAgent(ag)
	glasha, _ := env.h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	fedya, _ := env.h.turn.voices.people.Voices.Add("Федя", "", [][]float32{print32(5, 6, 0.1)})
	if _, err := env.h.turn.voices.people.Memory.Add(glasha.ID, "не ест мясо"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.h.turn.voices.people.Voices.SetChild(fedya.ID, true); err != nil {
		t.Fatal(err)
	}
	turn := func(id uint32, vp []float32, tr *stationv1.SpeakerTraits) agent.Request {
		t.Helper()
		ag.mu.Lock()
		n := len(ag.reqs)
		ag.mu.Unlock()
		env.speechWith(t, id, vp, tr)
		waitFor(t, "turn at the agent", func() bool { ag.mu.Lock(); defer ag.mu.Unlock(); return len(ag.reqs) > n })
		waitFor(t, "turn in the journal", func() bool { return journalLen(env.h) >= int(id) })
		env.playbackFinished(t, false)
		req, _ := ag.last()
		return req
	}

	req := turn(1, print32(0, 2, 0.1), traitsOf(0.9, 0.9))
	if req.Speaker != "Глаша" || !req.Greet || req.Child || len(req.SpeakerFacts) != 1 || req.SpeakerFacts[0].Text != "не ест мясо" {
		t.Fatalf("Glasha: %+v", req)
	}
	rec := lastTurn(t, env.h)
	if rec.Traits == nil || rec.Traits.ChildScore != 0.9 || rec.ChildMode != "" || rec.SpeechEnhancement != "blend" ||
		rec.CAScore == nil || *rec.CAScore != 9.5 {
		t.Fatalf("journal: %+v %q %q %v", rec.Traits, rec.ChildMode, rec.SpeechEnhancement, rec.CAScore)
	}
	if req := turn(2, print32(0, 2, 0.1), nil); req.Greet {
		t.Fatal("a greeting twice in a row")
	}
	if req := turn(3, print32(5, 7, 0.1), traitsOf(0.1, 0.1)); req.Speaker != "Федя" || !req.Child {
		t.Fatalf("Fedya is a child by profile: %+v", req)
	}
	if rec := lastTurn(t, env.h); rec.ChildMode != childByProfile {
		t.Fatalf("child_mode %q", rec.ChildMode)
	}
	if req := turn(4, print32(20, 21, 0.1), traitsOf(0.93, 0.5)); req.Speaker != "" || !req.Child || req.SpeakerFacts != nil {
		t.Fatalf("unknown child: %+v", req)
	}
	if rec := lastTurn(t, env.h); rec.ChildMode != childByVoice {
		t.Fatalf("child_mode %q", rec.ChildMode)
	}
}

// personaEnv — a hub with an agent on the hub's tools (memory) and reminders: the agent is built
// after the hub, as in main.
func personaEnv(t *testing.T, stt func() (string, int), m model.LLM) *replyEnv {
	t.Helper()
	tts := newFakeTTS(t)
	// main's order: the tool target (with stations, schedules and people), tools, the agent, then
	// the hub, which gets the agent and takes the stations from the target.
	cfg := Config{SpeachesURL: fakeSTT(t, stt), TTSURL: tts.url, VoiceDir: t.TempDir()}
	tt := newTestRouter(discardLog(), cfg, Deps{Stations: testRegistry(t)})
	own, err := hubtools.Tools(tt.HubTools(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	rem, err := (&stationtools.ReminderCommander{Send: tt.Command, List: tt.Timers,
		People: stationtools.People{Owners: tt.ScheduleOwners, Speaker: tt.TurnSpeaker}}).Tool()
	if err != nil {
		t.Fatal(err)
	}
	ag, err := agent.New(agent.Config{Model: m, Location: time.UTC, Idle: time.Minute, Log: discardLog(),
		Tools: append([]tool.Tool{rem}, own...), PrivateTools: hubtools.PrivateTools, MemoryTool: hubtools.MemoryTool})
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHubWith(discardLog(), cfg, Deps{Agent: ag, Router: tt})
	addr := serveHub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st := &recordingStation{}
	cl := connectStation(t, ctx, addr, st)
	waitFor(t, "station connected", func() bool { return h.c.snapshotSession(testDevice) != nil && cl.Connected() })
	return &replyEnv{h: h, addr: addr, station: st, cl: cl, cancel: cancel}
}

// «Запомни, что я не ем мясо»: the fact goes to the recognised person, the turn is personal, with
// no text in the journal. For a stranger, a tool error and no memory.
func TestPersonalMemoryTool(t *testing.T) {
	m := &scriptModel{reply: func(_ context.Context, n int) (*model.LLMResponse, error) {
		if n%2 == 1 {
			return callTool(hubtools.MemoryTool, map[string]any{"action": "save", "text": "не ест мясо"}), nil
		}
		return say("Запомнила."), nil
	}}
	env := personaEnv(t, func() (string, int) { return "Алиса, запомни, что я не ем мясо.", 0 }, m)
	glasha, _ := env.h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	env.speechWith(t, 1, print32(0, 2, 0.1), nil)
	waitFor(t, "turn in the journal", func() bool { return journalLen(env.h) == 1 })
	env.playbackFinished(t, false)
	if f := env.h.turn.voices.people.Memory.Facts(glasha.ID); len(f) != 1 || f[0].Text != "не ест мясо" {
		t.Fatalf("memory: %+v", f)
	}
	rec := lastTurn(t, env.h)
	if !rec.Private || rec.Text != redacted || rec.Answer != redacted || rec.HasAudio || len(rec.Tools) != 1 {
		t.Fatalf("journal: %+v", rec)
	}
	if args := string(rec.Tools[0].Args); strings.Contains(args, "мяс") || !strings.Contains(args, `"action":"save"`) {
		t.Fatalf("arguments in the journal: %s", args)
	}
	if strings.Contains(rec.Tools[0].Result, "мяс") {
		t.Fatalf("result in the journal: %s", rec.Tools[0].Result)
	}

	env.speechWith(t, 2, print32(20, 21, 0.1), nil) // voice not recognised
	waitFor(t, "second turn in the journal", func() bool { return journalLen(env.h) == 2 })
	if rec := lastTurn(t, env.h); len(rec.Tools) != 1 || !strings.Contains(rec.Tools[0].Error, "голос не узнан") {
		t.Fatalf("stranger: %+v", rec.Tools)
	}
	if env.h.turn.voices.people.Memory.Count(glasha.ID) != 1 {
		t.Fatal("memory changed from a stranger's voice")
	}
}

// A reminder from a recognised voice remembers its owner: «мои напоминания» shows only theirs, and
// the ring calls them by name.
func TestReminderOwner(t *testing.T) {
	var listResult string
	m := &scriptModel{reply: func(_ context.Context, n int) (*model.LLMResponse, error) {
		switch n {
		case 1:
			return callTool("reminder", map[string]any{"action": "set", "in_seconds": 600, "text": "выключить духовку"}), nil
		case 3:
			return callTool("reminder", map[string]any{"action": "list", "mine": true}), nil
		}
		return say("Хорошо."), nil
	}}
	env := personaEnv(t, func() (string, int) {
		return "Алиса, напомни мне через десять минут выключить духовку.", 0
	}, m)
	glasha, _ := env.h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	env.speechWith(t, 1, print32(0, 2, 0.1), nil)
	waitFor(t, "SetTimer", func() bool { return env.station.count(isSetTimer) == 1 })
	waitFor(t, "turn in the journal", func() bool { return journalLen(env.h) == 1 })
	env.playbackFinished(t, false)
	var id string
	owners := env.h.turn.voices.people.Owners.All(testDevice)
	for tid, person := range owners {
		if person == glasha.ID {
			id = tid
		}
	}
	if id == "" {
		t.Fatalf("owner not recorded: %+v", owners)
	}
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_Timers{Timers: &stationv1.TimersListed{Timers: []*stationv1.TimerInfo{
		{Id: id, Kind: "reminder", Label: "выключить духовку", At: timestamppb.New(time.Now().Add(10 * time.Minute))},
		{Id: "r-other", Kind: "reminder", Label: "чужое", At: timestamppb.New(time.Now().Add(time.Hour))},
	}}}})
	waitFor(t, "mirror", func() bool { return len(env.h.sched.timersMirror.all(testDevice)) == 2 })

	env.speechWith(t, 2, print32(0, 3, 0.1), nil)
	waitFor(t, "second turn in the journal", func() bool { return journalLen(env.h) == 2 })
	env.playbackFinished(t, false)
	rec := lastTurn(t, env.h)
	if len(rec.Tools) == 1 {
		listResult = rec.Tools[0].Result
	}
	if !strings.Contains(listResult, `"owner":"Глаша"`) || strings.Contains(listResult, "чужое") {
		t.Fatalf("my reminders: %s", listResult)
	}

	env.fire(t, &stationv1.TimerFired{TimerId: id, Kind: "reminder", Label: "выключить духовку", Ringing: true})
	waitFor(t, "ring", func() bool { return env.h.sched.rings.any(testDevice) })
	if r := env.h.overview().Stations[0].Ringing; len(r) != 1 || r[0].Owner != "Глаша" {
		t.Fatalf("ringing: %+v", r)
	}
}

func isSetTimer(c *stationv1.Command) bool {
	_, ok := c.Kind.(*stationv1.Command_SetTimer)
	return ok
}

// People: the child flag, memory in the list, deleting a fact, all facts and the whole person.
func TestPeopleUI(t *testing.T) {
	h, _, ui := newUIHub(t)
	p, _ := h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	f, _ := h.turn.voices.people.Memory.Add(p.ID, "не ест мясо")
	_, _ = h.turn.voices.people.Memory.Add(p.ID, "любит джаз")
	h.turn.voices.people.Owners.Set(testDevice, "r1", people.ScheduleOwner{Person: p.ID, SetAt: time.Now()})
	body := uiGet(t, ui, "/ui/api/voices").Body.String()
	if !strings.Contains(body, `"child":false`) || !strings.Contains(body, `"text":"не ест мясо"`) || !strings.Contains(body, `"child_score":0.8`) {
		t.Fatalf("voices: %s", body)
	}
	if r := uiPost(t, ui, "/ui/api/voices/child", `{"id":"`+p.ID+`","child":true}`); r.Code != 200 {
		t.Fatalf("child: %d %s", r.Code, r.Body.String())
	}
	if got, _ := h.turn.voices.people.Voices.Get(p.ID); !got.Child {
		t.Fatal("flag not written")
	}
	if r := uiPost(t, ui, "/ui/api/voices/child", `{"id":"nope","child":true}`); r.Code != 404 {
		t.Fatalf("child of someone else: %d", r.Code)
	}
	if r := uiPost(t, ui, "/ui/api/voices/memory/delete", `{"id":"`+p.ID+`","fact_id":"`+f.ID+`"}`); r.Code != 200 || h.turn.voices.people.Memory.Count(p.ID) != 1 {
		t.Fatalf("fact: %d %s", r.Code, r.Body.String())
	}
	if r := uiPost(t, ui, "/ui/api/voices/memory/delete", `{"id":"`+p.ID+`","fact_id":"f99"}`); r.Code != 404 {
		t.Fatalf("a fact that does not exist: %d", r.Code)
	}
	if r := uiPost(t, ui, "/ui/api/voices/memory/delete", `{"id":"`+p.ID+`"}`); r.Code != 400 {
		t.Fatalf("without fact_id: %d", r.Code)
	}
	if r := uiPost(t, ui, "/ui/api/voices/memory/delete", `{"id":"`+p.ID+`","all":true}`); r.Code != 200 || h.turn.voices.people.Memory.Count(p.ID) != 0 {
		t.Fatalf("all facts: %d", r.Code)
	}
	_, _ = h.turn.voices.people.Memory.Add(p.ID, "встаёт в семь")
	if r := uiPost(t, ui, "/ui/api/voices/delete", `{"id":"`+p.ID+`"}`); r.Code != 200 {
		t.Fatalf("delete: %d", r.Code)
	}
	if h.turn.voices.people.Memory.Count(p.ID) != 0 || len(h.turn.voices.people.Owners.All(testDevice)) != 0 {
		t.Fatal("memory or labels remained after the person was deleted")
	}
}

func TestPersonalPhrase(t *testing.T) {
	for text, want := range map[string]bool{
		"Алиса, запомни, что я не ем мясо.": true,
		"Что ты обо мне знаешь?":            true,
		"забудь это":                        true,
		"запомни мой голос":                 false,
		"какая погода":                      false,
	} {
		if personalPhrase(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
}

func journalLen(h *Hub) int {
	list, _ := h.turn.turns.memory.List(context.Background(), turnlogQuery(200))
	return len(list)
}

// «Перезапиши мой голос» records anew rather than adding (the fingerprint itself: people.Voices.Rewrite).
func TestVoiceRewritePhrases(t *testing.T) {
	for text, want := range map[string]bool{
		"Алиса, перезапиши мой голос, меня зовут Глаша": true,
		"запомни мой голос заново, я Глаша":             true,
		"запомни мой голос, меня зовут Глаша":           false,
	} {
		if reRewrite.MatchString(text) != want || !reEnroll.MatchString(text) {
			t.Errorf("%q: rewrite %v", text, !want)
		}
	}
}
