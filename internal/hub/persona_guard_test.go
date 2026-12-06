package hub

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/people"
)

// A turn started before «забудь меня» does not bring back the memory and labels of the deleted
// profile; a memory file without a profile left from the previous run is deleted at start.
func TestMemoryOfRemovedPerson(t *testing.T) {
	dir := t.TempDir()
	h := newTestHub(discardLog(), Config{VoiceDir: dir}, testRegistry(t))
	p, err := h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.turn.voices.people.Memory.Add(p.ID, "любит джаз"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.turn.voices.forgetPerson(context.Background(), p.ID, "ui"); err != nil {
		t.Fatal(err)
	}
	// the memory tool of the same turn, already after the deletion
	if _, err := h.turn.voices.people.Memory.Add(p.ID, "не ест мясо"); !errors.Is(err, people.ErrNoOwner) {
		t.Fatalf("memory for a deleted profile: %v", err)
	}
	h.turn.voices.people.Memory.Seen(p.ID, time.Now())
	file := filepath.Join(dir, "memory", p.ID+".json")
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("the memory file came back: %v", err)
	}
	ctx := withTurnPerson(context.Background(), turnPerson{ID: p.ID, Name: "Глаша"})
	h.sched.noteScheduleCommand(ctx, testDevice, &stationv1.Command{Kind: &stationv1.Command_SetTimer{SetTimer: &stationv1.SetTimer{
		TimerId: "t1", When: &stationv1.SetTimer_After{After: durationpb.New(time.Minute)}}}})
	if _, ok := h.turn.voices.people.Owners.Get(testDevice, "t1"); ok {
		t.Fatal("a schedule label for a deleted profile")
	}

	// an orphan on disk: no profile, so after the start there is no file either
	if err := os.WriteFile(file, []byte(`{"facts":[{"id":"f1","text":"секрет"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h2 := newTestHub(discardLog(), Config{VoiceDir: dir}, testRegistry(t))
	if _, err := os.Stat(file); !os.IsNotExist(err) || h2.turn.voices.people.Memory.Count(p.ID) != 0 {
		t.Fatalf("the orphan stayed: %v", err)
	}
}

func TestChildMemo(t *testing.T) {
	var c childMemo
	now := time.Now()
	child := &turnReport{childMode: childByProfile, speakerID: "p", voiceprint: true}
	noPrint := &turnReport{}
	if got := c.carry(child, now); got != childByProfile {
		t.Fatalf("child: %q", got)
	}
	if got := c.carry(noPrint, now.Add(time.Minute)); got != childByPrevious {
		t.Fatalf("no fingerprint right after a child's turn: %q", got)
	}
	if got := c.carry(noPrint, now.Add(time.Minute+childSticky+time.Second)); got != "" {
		t.Fatalf("long ago: %q", got)
	}
	c.carry(child, now)
	if got := c.carry(&turnReport{speakerID: "adult", voiceprint: true}, now.Add(time.Second)); got != "" {
		t.Fatalf("recognised adult: %q", got)
	}
	if got := c.carry(noPrint, now.Add(2*time.Second)); got != "" {
		t.Fatalf("an adult cleared the mode, and it came back: %q", got)
	}
	// an unknown voice with a fingerprint but no confidence does not inherit: the classifier decides it
	c.carry(child, now)
	if got := c.carry(&turnReport{voiceprint: true}, now.Add(time.Second)); got != "" {
		t.Fatalf("unknown with a fingerprint: %q", got)
	}
}

// A short command without a fingerprint in a home with children: home security is closed; without
// child profiles, as before.
func TestUnverifiedTurn(t *testing.T) {
	h := newTestHub(discardLog(), Config{}, testRegistry(t))
	rep := &turnReport{}
	if h.turn.voices.unverified(rep) {
		t.Fatal("no children, yet the turn is unverified")
	}
	p, _ := h.turn.voices.people.Voices.Add("Федя", "", [][]float32{print32(5, 6, 0.1)})
	_, _ = h.turn.voices.people.Voices.SetChild(p.ID, true)
	for _, c := range []struct {
		name string
		rep  turnReport
		want bool
	}{
		{"no fingerprint", turnReport{}, true},
		{"unknown voice", turnReport{voiceprint: true}, true},
		{"recognised adult", turnReport{speakerID: "a", voiceprint: true}, false},
		{"confident adult by voice", turnReport{voiceprint: true, in: turnInput{traits: traitsOf(0.1, 0.5)}}, false},
		{"already a child", turnReport{childMode: childByPrevious}, false},
	} {
		if got := h.turn.voices.unverified(&c.rep); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// The speaker's agent conversation: after a personal turn another voice starts a new one.
func TestConvMemo(t *testing.T) {
	var c convMemo
	first := c.id("d", "glasha")
	if first != "station:d" {
		t.Fatalf("first: %s", first)
	}
	c.done("glasha", true)
	if got := c.id("d", "glasha"); got != first {
		t.Fatalf("the same person: %s", got)
	}
	second := c.id("d", "")
	if second == first {
		t.Fatal("a stranger continued Glasha's personal conversation")
	}
	c.done("", true) // a stranger has no personal turn: they have no memory
	if got := c.id("d", "fedya"); got != second {
		t.Fatalf("without a personal turn the conversation does not change: %s", got)
	}
}

// Nobody can become someone else by voice: a stranger's voice does not rewrite a profile, a
// recognised one does not create a second under another name, a child does not forget themselves,
// and a recording in child mode is a child's.
func TestVoiceEnrollGuards(t *testing.T) {
	stt := &script{}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, stt.next), tts.url, &scriptModel{reply: answering("x")})
	glasha, _ := env.h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	fedya, _ := env.h.turn.voices.people.Voices.Add("Федя", "", [][]float32{print32(5, 6, 0.1)})
	_, _ = env.h.turn.voices.people.Voices.SetChild(fedya.ID, true)
	n := 0
	say := func(text string, vp []float32, tr *stationv1.SpeakerTraits) string {
		t.Helper()
		n++
		stt.mu.Lock()
		stt.lines = append(stt.lines, text)
		stt.mu.Unlock()
		env.speechWith(t, uint32(n), vp, tr)
		var rec string
		waitFor(t, "answer", func() bool {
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
	if got := say("Алиса, запомни мой голос заново, меня зовут Глаша.", print32(20, 21, 0.1), nil); !strings.Contains(got, phraseVoiceRewriteUI) {
		t.Fatalf("a stranger's voice rewrites Glasha: %q", got)
	}
	if env.h.turn.voices.enroll.get(testDevice) != nil {
		t.Fatal("a recording started")
	}
	if got := say("Алиса, запомни мой голос, меня зовут Сеня.", print32(0, 2, 0.1), nil); !strings.Contains(got, "вы — Глаша") {
		t.Fatalf("Glasha under another name: %q", got)
	}
	if got := say("Алиса, забудь мой голос.", print32(5, 7, 0.1), nil); got != phraseVoiceChildForget {
		t.Fatalf("the child forgot themselves: %q", got)
	}
	if _, ok := env.h.turn.voices.people.Voices.Get(fedya.ID); !ok {
		t.Fatal("a child profile deleted by voice")
	}
	if _, ok := env.h.turn.voices.people.Voices.Get(glasha.ID); !ok {
		t.Fatal("Glasha's profile is gone")
	}

	// an unknown child records by voice, as a child from the start
	kid := print32(25, 26, 0.1)
	say("Алиса, запомни мой голос, меня зовут Толя.", kid, traitsOf(0.95, 0.5))
	waitFor(t, "second phrase window", func() bool { return env.station.count(isListen) >= 1 })
	for i := range 2 {
		n++
		stt.mu.Lock()
		stt.lines = append(stt.lines, "Раз два три.")
		stt.mu.Unlock()
		env.speech(t, uint32(n), true, print32(25, 27+i, 0.1))
		waitFor(t, "recording answer", func() bool { return journalLen(env.h) >= n })
		env.playbackFinished(t, false)
		if i == 0 {
			waitFor(t, "third phrase window", func() bool { return env.station.count(isListen) >= 2 })
		}
	}
	p, ok := env.h.turn.voices.people.Voices.ByName("Толя")
	if !ok || !p.Child {
		t.Fatalf("Tolya's profile: %+v %v", p, ok)
	}
}

func TestRememberPhrasesRedacted(t *testing.T) {
	for text, want := range map[string]bool{
		"Алиса, запомни: я вегетарианка":             true,
		"запомни мой день рождения — пятое мая":      true,
		"я не ем мясо, учти":                         true,
		"имей в виду, у меня аллергия на орехи":      true,
		"Алиса, запомни мой голос, меня зовут Глаша": false,
		"включи запоминалку":                         false,
	} {
		if personalPhrase(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
}
