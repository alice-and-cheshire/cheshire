package hub

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"google.golang.org/adk/v2/model"
)

func TestPlaceMatching(t *testing.T) {
	bedroom := &stations.Station{DeviceID: "A1", Name: "Спальня", Room: "bedroom"}
	bath := &stations.Station{DeviceID: "B1", Name: "Ванная", Room: "bathroom"}
	study := &stations.Station{DeviceID: "C1", Name: "Кабинет", Room: "study"}
	for _, c := range []struct {
		place string
		st    *stations.Station
		want  bool
	}{
		{"в спальне", bedroom, true}, {"Спальня", bedroom, true}, {"bedroom", bedroom, true},
		{"в ванной", bath, true}, {"в кабинете", study, true}, {"на кухне", bedroom, false},
		{"в спальне", study, false}, {"", bedroom, false},
	} {
		if got := placeMatches(c.place, c.st); got != c.want {
			t.Errorf("%q ~ %s: %v", c.place, c.st.Name, got)
		}
	}
	for place, want := range map[string]bool{"всем": true, "везде": true, "на всех станциях": true, "в спальне": false, "": false} {
		if isEverywhere(place) != want {
			t.Errorf("everywhere(%q) != %v", place, want)
		}
	}
}

// twoStationEnv — a hub with two connected stations: «Спальня» (testDevice) and «Кабинет».
func twoStationEnv(t *testing.T, m model.LLM, ttsURL string) (*replyEnv, *recordingStation) {
	t.Helper()
	reg, err := stations.ParseRegistry(testDevice + ":Спальня:bedroom:" + testToken + ";STUDY:Кабинет:study:" + testToken)
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHub(discardLog(), Config{SpeachesURL: fakeSTT(t, func() (string, int) {
		return "Алиса, скажи в кабинете, что ужин готов.", 0
	}), TTSURL: ttsURL}, reg)
	own, err := hubtools.Tools(h.turnRouter().HubTools(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	ag, err := agent.New(agent.Config{Model: m, Location: time.UTC, Idle: time.Minute, Log: discardLog(), Tools: own})
	if err != nil {
		t.Fatal(err)
	}
	h.setAgent(ag)
	addr := serveHub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	here, there := &recordingStation{}, &recordingStation{}
	cl := connectStation(t, ctx, addr, here)
	cl2 := connectStationAs(t, ctx, addr, "STUDY", there)
	waitFor(t, "stations connected", func() bool { return len(h.c.onlineInOrder()) == 2 && cl.Connected() && cl2.Connected() })
	return &replyEnv{h: h, addr: addr, station: here, cl: cl, cancel: cancel}, there
}

func TestIntercomTool(t *testing.T) {
	var result string
	m := &scriptModel{reply: func(_ context.Context, n int) (*model.LLMResponse, error) {
		if n == 1 {
			return callTool("announce", map[string]any{"where": []any{"в кабинете", "в коридоре"}, "text": "Ужин готов."}), nil
		}
		return say("Передала."), nil
	}}
	tts := newFakeTTS(t)
	env, study := twoStationEnv(t, m, tts.url)
	env.speakTurn(t, 1)
	waitFor(t, "phrase in the study", study.hasLast)
	waitFor(t, "answer here", env.station.hasLast)
	rec := lastTurn(t, env.h)
	if len(rec.Tools) == 1 {
		result = rec.Tools[0].Result
	}
	for _, want := range []string{`"spoken":["Кабинет"]`, `"no_station_in":["в коридоре"]`} {
		if !strings.Contains(result, want) {
			t.Fatalf("tool result %s: missing %s", result, want)
		}
	}
}

func TestIntercomEverywhereSkipsHereAndDND(t *testing.T) {
	tts := newFakeTTS(t)
	env, _ := twoStationEnv(t, &scriptModel{reply: answering("ок")}, tts.url)
	ctx := withTurnStation(context.Background(), env.h.c.snapshotSession(testDevice))
	_ = env.h.quiet.DND.SetDND(ctx, "STUDY", true, "test")
	r, err := env.h.turnRouter().Intercom(ctx, []string{"всем"}, "Выходим.")
	if err != nil || len(r.Spoken) != 0 || !slices.Equal(r.DND, []string{"Кабинет"}) {
		t.Fatalf("everywhere: %+v %v", r, err)
	}
	names, err := env.h.turnRouter().SetDND(ctx, "в кабинете", false)
	if err != nil || !slices.Equal(names, []string{"Кабинет"}) || env.h.quiet.DND.DNDOn("STUDY") {
		t.Fatalf("SetDND: %v %v", names, err)
	}
	st, err := env.h.turnRouter().DNDStatus(ctx, "")
	if err != nil || len(st) != 1 || st["Спальня"] {
		t.Fatalf("DNDStatus: %v %v", st, err)
	}
	if _, err := env.h.turnRouter().SetDND(ctx, "в гараже", true); err == nil {
		t.Fatal("garage without a speaker")
	}
}
