package main

import (
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

type fakeVolume struct{ steps []int }

func (v *fakeVolume) VolStep(d int) { v.steps = append(v.steps, d) }

// Remote routes: a command to the hub, a volume step, stop.
func TestVoiceCommandRouting(t *testing.T) {
	words := map[int]string{1: "дальше", 2: "назад", 3: "продолжи", 4: "громче", 5: "тише",
		6: "лайк", 7: "дизлайк", 8: "включи", 9: "пауза", 10: "влево", 11: "следующий", 12: "играй"}
	for id, want := range map[int]struct {
		command string
		vol     int
		stop    int32
	}{
		1: {"next", 0, 0}, 2: {"prev", 0, 0}, 3: {"resume", 0, 0}, 4: {"louder", 10, 0},
		5: {"quieter", -10, 0}, 6: {"like", 0, 0}, 7: {"dislike", 0, 0}, 8: {"", 0, 0},
		9: {"", 0, 1}, 10: {"", 0, 0}, 11: {"next", 0, 0}, 12: {"resume", 0, 0},
	} {
		vol, stopper := &fakeVolume{}, &fakeStopper{}
		st := stats.New(time.Now())
		e := testEngine(engineOptions{Stopper: stopper, Volume: vol, CmdWords: words, Stats: st,
			Models: engineModels{stopword: &fakeSpotter{phrase: id}}})
		e.voiceCommand()
		msgs := drain(e.out)
		got := ""
		if len(msgs) == 1 {
			got = msgs[0].GetVoiceCommand().GetCommand()
		}
		if got != want.command || stopper.all.Load() != want.stop {
			t.Errorf("%q: command %q, %d stops", words[id], got, stopper.all.Load())
		}
		if (want.vol == 0) != (len(vol.steps) == 0) || (want.vol != 0 && vol.steps[0] != want.vol) {
			t.Errorf("%q: volume %v", words[id], vol.steps)
		}
		if want.command != "" && st.Snapshot().VoiceCommands[want.command] != 1 {
			t.Errorf("%q: not counted", words[id])
		}
	}
}

// The model's words that have no action here do not cut the answer; an unknown ID is a stop.
func TestOnlyStopWordsStopAnswer(t *testing.T) {
	words := map[int]string{6: "влево", 12: "стоп", 13: "хватит", 14: "пауза"}
	for id, want := range map[int]int32{6: 0, 12: 1, 13: 1, 14: 1, 99: 1} {
		stopper := &fakeStopper{}
		e := testEngine(engineOptions{Stopper: stopper, CmdWords: words,
			Models: engineModels{stopword: &fakeSpotter{phrase: id}}})
		e.voiceCommand()
		if got := stopper.all.Load(); got != want {
			t.Errorf("phrase %d (%q): %d stops, want %d", id, words[id], got, want)
		}
	}
}

// Within a turn the hub parses the other remote words; «стоп» at the start of a turn («Алиса, стоп») closes
// the turn on the speaker, turns everything off and tells the hub, while a late one is already part of the request.
func TestStopWordDuringTurn(t *testing.T) {
	now := time.Unix(300, 0)
	newEngine := func(word string) (*engine, *fakeStopper) {
		stopper := &fakeStopper{}
		e := testEngine(engineOptions{Stopper: stopper, CmdWords: map[int]string{1: word},
			Models: engineModels{stopword: &fakeSpotter{phrase: 1}}})
		e.now = func() time.Time { return now }
		e.openWake("alisa")
		drain(e.out)
		return e, stopper
	}

	e, stopper := newEngine("громче")
	e.voiceCommand()
	if stopper.all.Load() != 0 || len(drain(e.out)) != 0 || e.turn == nil {
		t.Fatal("«громче» within a turn was executed locally")
	}

	e, stopper = newEngine("стоп")
	now = now.Add(time.Second)
	e.voiceCommand()
	msgs := drain(e.out)
	if e.turn != nil || stopper.all.Load() != 1 {
		t.Fatalf("«Алиса, стоп»: turn %v, %d stops", e.turn, stopper.all.Load())
	}
	var ended, reported bool
	for _, m := range msgs {
		if se := m.GetSpeechEnded(); se != nil {
			ended = se.GetReason() == stationv1.EndReason_END_REASON_CANCELLED && se.GetDetector() == "stop_word"
		}
		if vc := m.GetVoiceCommand(); vc != nil {
			reported = vc.GetCommand() == alarmStopCommand
		}
	}
	if !ended || !reported {
		t.Fatalf("the turn was not closed by the stop word or the hub did not learn: %v", msgs)
	}

	e, stopper = newEngine("стоп")
	now = now.Add(stopWordTurnWindow + time.Second)
	e.voiceCommand()
	if e.turn == nil || stopper.all.Load() != 0 {
		t.Fatal("«стоп» at the end of a long request closed the turn")
	}
}

func TestSelectedCommand(t *testing.T) {
	modern := &fakeSpotter{}
	ctx := map[string]spotterFace{"general": &fakeSpotter{}, "music": &fakeSpotter{}, "stop": &fakeSpotter{}}
	e := testEngine(engineOptions{Models: engineModels{stopword: modern, contextCommands: ctx}})
	for _, tc := range []struct {
		any, tts bool
		forced   string
		want     string
	}{
		{false, false, "", "general"},
		{true, false, "", "music"},
		{true, true, "", "stop"},
		{false, false, "music", "music"},
		{false, false, "navi", ""}, // there is no navi model: modern
	} {
		e.sound.any, e.sound.tts, e.commandContext = tc.any, tc.tts, tc.forced
		sp, got := e.selectedCommand()
		if got != tc.want || (tc.want == "" && sp != modern) {
			t.Errorf("%+v: context %q", tc, got)
		}
	}
	e.contextCommands = nil
	if sp, c := e.selectedCommand(); sp != modern || c != "" {
		t.Fatal("without context models: modern")
	}
}

// The TV says «включи» ("turn on") all the time: without «Алиса» the microphone does not open.
func TestGeneralContextListenCommand(t *testing.T) {
	general := &fakeSpotter{phrase: 1}
	general.push(yevil.EventConfirmationFirstStage)
	e := testEngine(engineOptions{Models: engineModels{contextCommands: map[string]spotterFace{"general": general}}})
	e.feedCommandModel([]float32{0.1})
	messages := drain(e.out)
	if len(messages) != 0 {
		t.Fatalf("«включи» without «Алиса» opened the microphone: %#v", messages)
	}
}

func TestMusicContextRoutesNextWithoutModernDuplicate(t *testing.T) {
	modern := &fakeSpotter{}
	music := &fakeSpotter{phrase: 2}
	music.push(yevil.EventConfirmationFirstStage)
	e := testEngine(engineOptions{Models: engineModels{stopword: modern, contextCommands: map[string]spotterFace{"music": music},
		contextWords: map[string]map[int]string{"music": {1: "включи", 2: "дальше"}}}})
	e.sound.any = true
	e.feedCommandModel([]float32{0.1})
	messages := drain(e.out)
	if len(messages) != 1 || messages[0].GetVoiceCommand().GetCommand() != "next" || messages[0].GetVoiceCommand().Phrase != "дальше" {
		t.Fatalf("expected one VoiceCommand next: %#v", messages)
	}
	if modern.fedCount() != 0 || music.fedCount() != 1 {
		t.Fatal("the context and modern models must not be fed at the same time")
	}
	unknown := &fakeSpotter{phrase: 99}
	e.voiceCommandFrom(unknown, "music")
	if len(drain(e.out)) != 0 {
		t.Fatal("an unknown context phrase has no action")
	}
}

// An alarm is ringing: «стоп» goes to cheshired as the word stop, mid-turn too; «пауза» does not.
func TestStopWordWhileAlerting(t *testing.T) {
	words := map[int]string{1: "стоп", 2: "пауза", 3: "хватит"}
	for id, want := range map[int]bool{1: true, 2: false, 3: true, 99: true} {
		stopper := &fakeStopper{}
		e := testEngine(engineOptions{Stopper: stopper, CmdWords: words,
			Models: engineModels{stopword: &fakeSpotter{phrase: id}}})
		e.openWake("alisa") // «Алиса, стоп» during a ring
		drain(e.out)
		e.sound.alert = true
		e.voiceCommand()
		got := false
		for _, m := range drain(e.out) {
			got = got || m.GetVoiceCommand().GetCommand() == alarmStopCommand
		}
		if got != want {
			t.Errorf("%q during a ring within a turn: stop to the hub %v, want %v", words[id], got, want)
		}
		// «Алиса, стоп» during a ring is about the ring: the music stays (issue #7).
		if want && stopper.all.Load() != 0 {
			t.Errorf("%q during a ring within a turn stopped the music", words[id])
		}
	}
	// outside a turn: the ring (cheshired) and the speech over it, not the music (issue #7)
	stopper := &fakeStopper{}
	e := testEngine(engineOptions{Stopper: stopper, CmdWords: words,
		Models: engineModels{stopword: &fakeSpotter{phrase: 1}}})
	e.sound.alert = true
	e.voiceCommand()
	if msgs := drain(e.out); len(msgs) != 1 || stopper.all.Load() != 0 || stopper.speech.Load() != 1 {
		t.Fatalf("outside a turn: %v, %d stops of everything, %d of speech", msgs, stopper.all.Load(), stopper.speech.Load())
	}
	// and without a ring «стоп» goes to the hub: it turns off Spotify music, noise and the sleep timer
	e.sound.alert = false
	e.voiceCommand()
	if msgs := drain(e.out); len(msgs) != 1 || msgs[0].GetVoiceCommand().GetCommand() != alarmStopCommand {
		t.Fatalf("without a ring: %v", msgs)
	}
	// the second «стоп», with nothing ringing, stops the music as before
	if stopper.all.Load() != 1 {
		t.Fatalf("second stop without a ring: %d stops of everything", stopper.all.Load())
	}
}

// During a ring the "stop" model listens, as during an answer.
func TestAlertSelectsStopContext(t *testing.T) {
	ctx := map[string]spotterFace{"general": &fakeSpotter{}, "music": &fakeSpotter{}, "stop": &fakeSpotter{}}
	e := testEngine(engineOptions{Models: engineModels{stopword: &fakeSpotter{}, contextCommands: ctx}})
	e.sound.any, e.sound.alert = true, true
	if _, c := e.selectedCommand(); c != "stop" {
		t.Fatalf("context %q", c)
	}
	if voiceRoutes["замолчи"].stat != "stop" {
		t.Fatal("«замолчи» of the stop context has no action")
	}
}
