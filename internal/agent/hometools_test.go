package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/agent/hometools"
	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"google.golang.org/genai"

	"google.golang.org/adk/v2/tool"
)

// fakeServices is an HA that records service calls.
func fakeServices(t *testing.T) (*hass.Client, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		mu.Lock()
		calls = append(calls, r.URL.Path+" "+string(raw))
		mu.Unlock()
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	return &hass.Client{URL: srv.URL, Token: "t", HTTP: srv.Client()}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
}

func known(ids ...string) func(string) bool {
	return func(id string) bool { return slices.Contains(ids, id) }
}

// The whole path: the device snapshot in the prompt, the model calls home_control with an entity_id from it,
// the HA service is called, the turn journal sees the call.
func TestHomeControlThroughTheAgent(t *testing.T) {
	home, calls := fakeServices(t)
	hc := &hometools.Control{Home: home, Known: known("light.desk")}
	refreshed := make(chan struct{}, 1)
	hc.Refresh = func() { refreshed <- struct{}{} }
	tl, err := hc.Tool()
	if err != nil {
		t.Fatal(err)
	}
	m := &roundModel{rounds: [][]*genai.Part{
		{call("c1", "home_control", map[string]any{"entity_ids": []any{"light.desk"}, "action": "on"})},
		{text("Включила.")},
	}}
	a, err := New(Config{Model: m, Tools: []tool.Tool{tl}, Idle: time.Minute, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "включи лампу",
		HomeDevices: "Кабинет: Лампа (light.desk) off"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sys := joinText(m.requests[0].Config.SystemInstruction.Parts)
	if !strings.Contains(sys, "Лампа (light.desk) off") || !strings.Contains(sys, "home_control") {
		t.Fatalf("the snapshot must be in the prompt:\n%s", sys)
	}
	if got := calls(); len(got) != 1 || !strings.Contains(got[0], "light.desk") {
		t.Fatalf("service calls %v", got)
	}
	if len(resp.Calls) != 1 || resp.Calls[0].Name != "home_control" || !strings.Contains(resp.Calls[0].Result, `"ok":true`) {
		t.Fatalf("calls %+v", resp.Calls)
	}
	select {
	case <-refreshed:
	case <-time.After(time.Second):
		t.Fatal("the inventory must be refreshed after a change")
	}
}
