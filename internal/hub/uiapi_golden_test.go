package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/golden"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The UI JSON API before and after moving into its own package (plan step 11): every GET and the
// POST refusals on the same hub give the same codes and bodies. Times in the responses are replaced
// with <time>, ids of people and turns with names.
func TestUIGolden(t *testing.T) {
	h, _, ui := newUIHub(t)
	h.c.setVolume(testDevice, 40, true)
	h.c.setStationState(testDevice, stationv1.State_STATE_LISTENING)
	h.upd.(*fakeUpdates).version = "20261129-1"
	now := time.Now()
	h.c.recordTelemetry(testDevice, &stationv1.Telemetry{
		WifiRssiDbm: -44, SystemUptime: durationpb.New(time.Hour), Volume: 40, Muted: true, UpdateState: "idle",
		Processes: []*stationv1.ProcessStats{{Name: "cheshired", RssBytes: 1 << 20, Threads: 4}},
		Models:    []*stationv1.ModelStatus{{Name: "alisa", Family: "activation", State: stationv1.ModelState_MODEL_STATE_ACTIVE}},
		Audio: &stationv1.AudioStats{StartedAt: timestamppb.Now(), Wakes: map[string]uint64{"alisa": 3},
			CaScores: 2, CaLastScore: 9.5, UltrasoundBandDb: []float32{-30, -41, -50}, MicRms: 28},
	}, now)
	h.sched.timersMirror.store(testDevice, &stationv1.TimersListed{Timers: []*stationv1.TimerInfo{
		{Id: "t1", Kind: "timer", Label: "чай", At: timestamppb.Now()},
		{Id: "a1", Kind: "alarm", At: timestamppb.Now(), Weekdays: []uint32{1, 2}},
	}})
	glasha, _ := h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	h.turn.voices.people.Owners.Set(testDevice, "t1", people.ScheduleOwner{Person: glasha.ID, Kind: "timer", SetAt: now})
	if _, err := h.turn.voices.people.Memory.Add(glasha.ID, "любит чай"); err != nil {
		t.Fatal(err)
	}
	h.c.snapshotSession(testDevice).OfferDue("20261129-1", now, time.Minute)
	base := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	var turnIDs []string
	for i, text := range []string{"какая погода", "включи свет"} {
		at := base.Add(time.Duration(i) * time.Second)
		id := turnlog.NewID(at)
		turnIDs = append(turnIDs, id)
		h.turn.turns.memory.Add(turnlog.Turn{ID: id, At: at, DeviceID: testDevice, Text: text, Route: "llm", Outcome: "ok",
			Model: "claude-sonnet-5-5", Tools: []turnlog.ToolCall{{Name: "home_control"}}}, []byte("OggS"))
	}
	h.logs.add(uiapi.LogLine{DeviceID: testDevice, Level: "WARN", Text: "a"})
	h.logs.add(uiapi.LogLine{DeviceID: testDevice, Level: "ERROR", Text: "b"})

	var out bytes.Buffer
	dump := func(method, path string, code int, body string) {
		fmt.Fprintf(&out, "%s %s\n%d %s\n\n", method, path, code, strings.TrimSpace(body))
	}
	for _, path := range []string{
		"/ui/api/overview",
		"/ui/api/stations/" + testDevice + "/history?minutes=60",
		"/ui/api/stations/" + testDevice + "/history?minutes=0",
		"/ui/api/stations/NOPE/history",
		"/ui/api/turns",
		"/ui/api/turns?limit=1&route=llm",
		"/ui/api/turns?limit=x",
		"/ui/api/turns?before=yesterday",
		"/ui/api/turns/" + turnIDs[0],
		"/ui/api/turns/" + turnIDs[0] + "/audio",
		"/ui/api/turns/nope",
		"/ui/api/logs",
		"/ui/api/logs?level=ERROR",
		"/ui/api/logs?level=x",
		"/ui/api/logs?limit=0",
		"/ui/api/voices",
		"/ui/api/nope",
	} {
		rec := uiGet(t, ui, path)
		dump("GET", path, rec.Code, rec.Body.String())
	}
	for _, p := range []struct{ path, body string }{
		{"/ui/api/announce", `{"text":""}`},
		{"/ui/api/announce", `{"text":"привет","device_ids":["OFFLINE"]}`},
		{"/ui/api/announce", `{"text":`},
		{"/ui/api/volume", `{"device_id":"` + testDevice + `","level":101}`},
		{"/ui/api/volume", `{"device_id":"OFFLINE","level":10}`},
		{"/ui/api/volume", `{"bogus":1}`},
		{"/ui/api/stop", `{"device_id":"OFFLINE"}`},
		{"/ui/api/display", `{"device_id":"` + testDevice + `","text":""}`},
		{"/ui/api/display", `{"device_id":"OFFLINE","text":"x"}`},
		{"/ui/api/listen", `{}`},
		{"/ui/api/update", `{"device_id":"OFFLINE"}`},
		{"/ui/api/alarm", `{"device_id":"` + testDevice + `","action":"x"}`},
		{"/ui/api/alarm", `{"device_id":"OFFLINE","action":"stop"}`},
		{"/ui/api/dnd", `{"device_id":"` + testDevice + `"}`},
		{"/ui/api/dnd", `{"device_id":"NOPE","on":true}`},
		{"/ui/api/sleep", `{"device_id":"` + testDevice + `","minutes":481}`},
		{"/ui/api/sleep", `{"device_id":"OFFLINE","minutes":5}`},
		{"/ui/api/noise", `{"device_id":"OFFLINE","color":"white"}`},
		{"/ui/api/noise", `{"device_id":"` + testDevice + `","color":"green"}`},
		{"/ui/api/voices/enroll", `{"device_id":"` + testDevice + `","name":""}`},
		{"/ui/api/voices/enroll", `{"device_id":"OFFLINE","name":"Федя"}`},
		{"/ui/api/voices/cancel", `{"device_id":"` + testDevice + `"}`},
		{"/ui/api/voices/delete", `{"id":"nope"}`},
		{"/ui/api/voices/child", `{"id":"nope","child":true}`},
		{"/ui/api/voices/memory/delete", `{"id":"nope","all":true}`},
		{"/ui/api/voices/memory/delete", `{"id":"` + glasha.ID + `"}`},
		{"/ui/api/voices/memory/delete", `{"id":"` + glasha.ID + `","fact_id":"nope"}`},
	} {
		rec := uiPost(t, ui, p.path, p.body)
		dump("POST", p.path+" "+p.body, rec.Code, rec.Body.String())
	}

	got := out.String()
	got = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`).ReplaceAllString(got, "<time>")
	got = strings.ReplaceAll(got, glasha.ID, "<glasha>")
	for i, id := range turnIDs {
		got = strings.ReplaceAll(got, id, fmt.Sprintf("<turn%d>", i))
	}
	if facts := h.turn.voices.people.Memory.Facts(glasha.ID); len(facts) == 1 {
		got = strings.ReplaceAll(got, facts[0].ID, "<fact>")
	}
	// JSON responses are one line each, as the server sends them; check that they are JSON.
	for _, block := range strings.Split(got, "\n\n") {
		lines := strings.SplitN(block, "\n", 2)
		if len(lines) == 2 && strings.HasPrefix(lines[1], "200 {") {
			if !json.Valid([]byte(strings.TrimPrefix(lines[1], "200 "))) {
				t.Fatalf("not JSON: %s", lines[1])
			}
		}
	}
	golden.Check(t, filepath.Join("testdata", "uiapi.golden.txt"), []byte(got))
}
