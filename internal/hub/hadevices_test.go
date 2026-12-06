package hub

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/agent"
)

type fakeLookup struct {
	found map[string]string
	err   error
}

func (f fakeLookup) DevicesByIdentifier(_ context.Context, domain string, ids []string) (map[string]string, error) {
	if domain != "mqtt" {
		return nil, errors.New("not mqtt")
	}
	return f.found, f.err
}

// captureAgent — an agent that remembers the turn's requests.
type captureAgent struct {
	mu   sync.Mutex
	reqs []agent.Request
}

func (a *captureAgent) Run(_ context.Context, req agent.Request, _ func(string) error) (agent.Response, error) {
	a.mu.Lock()
	a.reqs = append(a.reqs, req)
	a.mu.Unlock()
	return agent.Response{Text: "Готово.", Route: agent.RouteLLM}, nil
}

func (a *captureAgent) last() (agent.Request, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.reqs) == 0 {
		return agent.Request{}, false
	}
	return a.reqs[len(a.reqs)-1], true
}

func TestHADeviceIDReachesAgent(t *testing.T) {
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, включи свет.", 0 }), tts.url, &scriptModel{reply: answering("x")})
	ag := &captureAgent{}
	env.h.setAgent(ag)
	if env.h.c.resolveHADevices(context.Background(), fakeLookup{err: errors.New("HA is down")}) {
		t.Fatal("a registry error is not \"all found\"")
	}
	if !env.h.c.resolveHADevices(context.Background(), fakeLookup{found: map[string]string{"cheshire_teststation": "ha-dev-1"}}) {
		t.Fatal("station not found")
	}
	env.speakTurn(t, 1)
	waitFor(t, "turn at the agent", func() bool { _, ok := ag.last(); return ok })
	if req, _ := ag.last(); req.DeviceID != "ha-dev-1" {
		t.Fatalf("DeviceID %q", req.DeviceID)
	}
	if ov := env.h.overview(); ov.Stations[0].HADeviceID != "ha-dev-1" {
		t.Fatalf("overview: %q", ov.Stations[0].HADeviceID)
	}
}
