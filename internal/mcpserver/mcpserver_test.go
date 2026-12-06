package mcpserver

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/mcpserver/mcptest"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// The names of the servers and their tools are a contract: the registry, `cheshire-mcp serve
// <name>`, the prompt, child mode and the turn log know them by name.
func TestCatalog(t *testing.T) {
	var names []string
	for _, b := range List() {
		names = append(names, b.Name)
	}
	if !slices.Equal(names, []string{"calc"}) {
		t.Fatalf("built-ins: %v", names)
	}
	if b, ok := Lookup("calc"); !ok || !slices.Equal(b.Tools, []string{"calc"}) {
		t.Fatalf("calc: %+v", b)
	}
	for _, gone := range []string{"weather", "currency", "todo", "transport", "events", "anekdot"} {
		if _, err := New(gone, Deps{}); err == nil {
			t.Errorf("%s is an external server now", gone)
		}
	}
}

// Every built-in server builds and serves exactly its own tools over MCP.
func TestEveryBuiltinServes(t *testing.T) {
	d := Deps{Now: func() time.Time { return time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC) }}
	for _, b := range List() {
		t.Run(b.Name, func(t *testing.T) {
			s, err := New(b.Name, d)
			if err != nil {
				t.Fatal(err)
			}
			cs := mcptest.Connect(t, s)
			var got []string
			for name := range mcptest.Tools(t, cs) {
				got = append(got, name)
			}
			if !slices.Equal(got, b.Tools) {
				t.Fatalf("tools %v, want %v", got, b.Tools)
			}
			if info := cs.InitializeResult().ServerInfo; info.Name != "cheshire-"+b.Name {
				t.Fatalf("server info %+v", info)
			}
		})
	}
	// The call goes all the way through.
	s, _ := New("calc", d)
	res := mcptest.Call(t, mcptest.Connect(t, s), "calc", map[string]any{"action": "eval", "expr": "6*7"})
	if got := mcptest.Result[map[string]any](t, res); got["text"] != "42" {
		t.Fatalf("calc: %v", got)
	}
}

func TestRegistrations(t *testing.T) {
	regs, err := Registrations(settings.Map{})
	if err != nil {
		t.Fatal(err)
	}
	if len(regs) != 1 || regs[0].ID != "calc" || !regs[0].Enabled {
		t.Fatalf("without HA only calc, on: %+v", regs)
	}
	r := regs[0]
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if r.Origin != mcpreg.OriginBuiltin || !r.SendTurnContext || !r.SharePerson || r.Transport != mcpreg.TransportBuiltin {
		t.Fatalf("builtin %+v", r)
	}

	regs, err = Registrations(settings.Map{"HASS_URL": "http://ha.example.lan:8123/", "HASS_TOKEN": "secret",
		"CHESHIRE_MCP_CALC": "false"})
	if err != nil {
		t.Fatal(err)
	}
	ha := regs[0]
	if ha.ID != HomeAssistantID || ha.URL != "http://ha.example.lan:8123/api/mcp" || ha.Headers["Authorization"] != "Bearer secret" ||
		!ha.DisableSSE || ha.SendTurnContext || ha.Validate() != nil {
		t.Fatalf("home assistant %+v", ha)
	}
	if len(regs) != 2 || regs[1].ID != "calc" || regs[1].Enabled {
		t.Fatalf("calc switched off: %+v", regs)
	}

	if _, err := Registrations(settings.Map{"CHESHIRE_MCP_CALC": "maybe"}); err == nil || !strings.Contains(err.Error(), "CHESHIRE_MCP_CALC") {
		t.Fatalf("bad bool: %v", err)
	}
	if _, err := Registrations(settings.Map{"HASS_TOKEN": "x"}); err == nil {
		t.Fatal("token without URL")
	}
}
