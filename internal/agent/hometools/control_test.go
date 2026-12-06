package hometools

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

	"github.com/alice-and-cheshire/cheshire/internal/hass"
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

func TestControlAllAtOnce(t *testing.T) {
	home, calls := fakeServices(t)
	c := &Control{Home: home, Known: known("light.example_lamp", "switch.example_plug")}
	res := c.control(context.Background(), homeControlArgs{
		EntityIDs: []string{"light.example_lamp", "switch.example_plug"}, Action: "on",
	})
	if !res.Ok || len(res.Done) != 2 || len(res.Rejected) != 0 {
		t.Fatalf("result: %+v", res)
	}
	got := calls()
	want := `/api/services/homeassistant/turn_on {"entity_id":["light.example_lamp","switch.example_plug"]}`
	if len(got) != 1 || got[0] != want {
		t.Fatalf("service calls: %v, want one generic: %s", got, want)
	}
}

func TestControlBrightness(t *testing.T) {
	home, calls := fakeServices(t)
	c := &Control{Home: home, Known: known("light.a", "switch.b")}
	res := c.control(context.Background(), homeControlArgs{
		EntityIDs: []string{"light.a", "switch.b"}, Action: "on", BrightnessPct: 40,
	})
	if !res.Ok {
		t.Fatalf("result: %+v", res)
	}
	got := calls()
	slices.Sort(got) // the calls run concurrently
	want := []string{
		`/api/services/homeassistant/turn_on {"entity_id":["switch.b"]}`,
		`/api/services/light/turn_on {"brightness_pct":40,"entity_id":["light.a"]}`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("service calls: %v, want %v", got, want)
	}
}

// Voice must reach neither a lock nor what the model was not shown.
func TestControlRefuses(t *testing.T) {
	home, calls := fakeServices(t)
	c := &Control{Home: home, Known: known("light.a", "lock.door")}
	res := c.control(context.Background(), homeControlArgs{
		EntityIDs: []string{"lock.door", "light.hidden", "light.a"}, Action: "off",
	})
	if !res.Ok || !slices.Equal(res.Done, []string{"light.a"}) {
		t.Fatalf("result: %+v", res)
	}
	if res.Rejected["lock.door"] == "" || res.Rejected["light.hidden"] == "" {
		t.Fatalf("rejections: %+v", res.Rejected)
	}
	if got := calls(); len(got) != 1 {
		t.Fatalf("calls: %v", got)
	}

	home2, calls2 := fakeServices(t)
	c2 := &Control{Home: home2, Known: known("lock.door")}
	if res := c2.control(context.Background(), homeControlArgs{EntityIDs: []string{"lock.door"}, Action: "on"}); res.Ok || res.Error == "" {
		t.Fatalf("the lock opened: %+v", res)
	}
	if got := calls2(); len(got) != 0 {
		t.Fatalf("service called: %v", got)
	}
}

func TestControlBadAction(t *testing.T) {
	home, calls := fakeServices(t)
	c := &Control{Home: home, Known: known("light.a")}
	if res := c.control(context.Background(), homeControlArgs{EntityIDs: []string{"light.a"}, Action: "blink"}); res.Ok {
		t.Fatalf("result: %+v", res)
	}
	if got := calls(); len(got) != 0 {
		t.Fatalf("service called: %v", got)
	}
}

// The lamp did not confirm in time, but the command went out. "Not executed" would make
// the model repeat it, and toggle would undo everything.
func TestControlSlowDeviceIsNotAFailure(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)
	home := &hass.Client{URL: srv.URL, Token: "t", HTTP: srv.Client()}
	c := &Control{Home: home, Known: known("light.a")}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	res := c.control(ctx, homeControlArgs{EntityIDs: []string{"light.a"}, Action: "toggle"})
	if !res.Ok || res.Error != "" || res.Note == "" || !slices.Equal(res.Done, []string{"light.a"}) {
		t.Fatalf("result: %+v", res)
	}
}

// The light came on, the socket failed: the model knows what was done.
func TestControlPartialFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "homeassistant") {
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()
	home := &hass.Client{URL: srv.URL, Token: "t", HTTP: srv.Client()}
	c := &Control{Home: home, Known: known("light.a", "switch.b")}
	res := c.control(context.Background(), homeControlArgs{
		EntityIDs: []string{"light.a", "switch.b"}, Action: "on", BrightnessPct: 40,
	})
	if res.Ok || res.Error == "" || !slices.Equal(res.Done, []string{"light.a"}) {
		t.Fatalf("result: %+v", res)
	}
}

// Regression: a slow cloud lamp ate the deadline, and the socket went out on an expired
// context, or not at all, and still counted as "done".
func TestControlSlowLightDoesNotFakeTheSwitch(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	var reached []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reached = append(reached, r.URL.Path)
		mu.Unlock()
		if strings.Contains(r.URL.Path, "/light/") {
			<-release
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()
	defer close(release)
	home := &hass.Client{URL: srv.URL, Token: "t", HTTP: srv.Client()}
	c := &Control{Home: home, Known: known("light.a", "switch.b")}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	res := c.control(ctx, homeControlArgs{EntityIDs: []string{"light.a", "switch.b"}, Action: "on", BrightnessPct: 40})
	mu.Lock()
	got := slices.Clone(reached)
	mu.Unlock()
	if !slices.Contains(got, "/api/services/homeassistant/turn_on") {
		t.Fatalf("the switch command never reached HA: %v (result %+v)", got, res)
	}
	if !res.Ok || res.Note == "" || !slices.Equal(res.Done, []string{"light.a", "switch.b"}) {
		t.Fatalf("result %+v", res)
	}
}

// The turn's time is already up: nothing was sent, and "done" was not said.
func TestControlExpiredTurnSendsNothing(t *testing.T) {
	home, calls := fakeServices(t)
	c := &Control{Home: home, Known: known("light.a")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := c.control(ctx, homeControlArgs{EntityIDs: []string{"light.a"}, Action: "on"})
	if res.Ok || len(res.Done) != 0 || res.Error == "" || len(calls()) != 0 {
		t.Fatalf("result %+v, calls %v", res, calls())
	}
}
