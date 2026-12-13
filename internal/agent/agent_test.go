package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/genai"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// blankEnv clears the agent's variables so the test does not depend on the machine.
func blankEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"HOME_TIMEZONE", "NEBIUS_API_KEY", "MODEL", "TOKENFACTORY_BASE_URL",
		"ANTHROPIC_API_KEY", "CLAUDE_MODEL", "CLAUDE_EFFORT",
		"LLM_PROVIDER", "LLM_API_KEY", "LLM_MODEL", "LLM_EFFORT", "LLM_BASE_URL",
		"TAVILY_API_KEY", "TAVILY_SEARCH_DEPTH", "HASS_URL", "HASS_TOKEN",
		"ALICE_CONVERSATION_IDLE", "ALICE_MAX_SEARCHES",
	} {
		t.Setenv(key, "")
	}
}

func TestConfigFrom(t *testing.T) {
	blankEnv(t)
	t.Setenv("NEBIUS_API_KEY", "key")
	t.Setenv("HOME_TIMEZONE", "UTC")
	t.Setenv("HASS_URL", "http://ha:8123/")
	t.Setenv("ALICE_CONVERSATION_IDLE", "5m")
	t.Setenv("ALICE_MAX_SEARCHES", "7")

	cfg, err := ConfigFrom(slog.New(slog.NewTextHandler(os.Stderr, nil)), settings.Env)
	if err != nil {
		t.Fatal(err)
	}
	// The caller sets the model (cmd/cheshire-hub; plan step 4).
	if cfg.Model != nil {
		t.Fatalf("model %T", cfg.Model)
	}
	// Without keys there are no tools: HA and weather reach the hub from the MCP registry.
	if len(cfg.Tools) != 0 || len(cfg.Toolsets) != 0 {
		t.Fatalf("without keys: %v %v", cfg.Tools, cfg.Toolsets)
	}
	if cfg.Home == nil || cfg.Home.URL != "http://ha:8123" || cfg.Home.Token != "" {
		t.Fatalf("trailing slash trimmed, token empty: %+v", cfg.Home)
	}
	if cfg.Idle != 5*time.Minute || cfg.MaxSearches != 7 {
		t.Fatalf("idle %v searches %v", cfg.Idle, cfg.MaxSearches)
	}
	if cfg.Location != time.UTC {
		t.Fatalf("location %v", cfg.Location)
	}
	if cfg.Instruction != nil {
		t.Fatal("the default prompt is used when none is given")
	}
}

func TestConfigFromErrors(t *testing.T) {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	blankEnv(t)
	t.Setenv("HOME_TIMEZONE", "Mars/Olympus")
	if _, err := ConfigFrom(log, settings.Env); !errors.Is(err, errEnv) {
		t.Fatalf("bad timezone, got %v", err)
	}

	t.Setenv("HOME_TIMEZONE", "UTC")
	t.Setenv("ALICE_CONVERSATION_IDLE", "soon")
	if _, err := ConfigFrom(log, settings.Env); !errors.Is(err, errEnv) {
		t.Fatalf("bad duration, got %v", err)
	}

	t.Setenv("ALICE_CONVERSATION_IDLE", "")
	t.Setenv("HASS_TOKEN", "token")
	if _, err := ConfigFrom(log, settings.Env); !errors.Is(err, errEnv) {
		t.Fatalf("HASS_TOKEN without HASS_URL, got %v", err)
	}

	t.Setenv("HASS_TOKEN", "")
	t.Setenv("ALICE_MAX_SEARCHES", "много")
	if _, err := ConfigFrom(log, settings.Env); !errors.Is(err, errEnv) {
		t.Fatalf("bad integer, got %v", err)
	}
}

// defaultInstruction is the prompt of a home without a named city, as the agent sees it without
// Config.Instruction.
func defaultInstruction(now time.Time, room string) string {
	return HomeInstruction("")(now, room)
}

func TestDefaultInstruction(t *testing.T) {
	now := time.Date(2026, 10, 25, 9, 5, 0, 0, time.UTC)
	s := defaultInstruction(now, "Спальня")
	for _, want := range []string{
		"25 октября 2026 года", "09:05", "воскресенье",
		"комнате «Спальня»", "Home Assistant", "«хватит»",
		// Tools that work without a station and what is new about alarms: Haiku does not call them unless they are mentioned.
		"calc", "weekdays", "snooze", "timer(action=stop)",
		// External servers in words: which ones are connected differs from home to home.
		"инструменты погоды, если они подключены", "инструменты курсов", "инструментами списков",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the prompt must mention %q:\n%s", want, s)
		}
	}
	// Names of tools that may not exist stay out of the prompt.
	for _, gone := range []string{"get_weather", "currency", "todo", "transport", "berlin_events", "биткоин"} {
		if strings.Contains(s, gone) {
			t.Errorf("the prompt names %q", gone)
		}
	}
	if plain := defaultInstruction(now, ""); strings.Contains(plain, "С тобой говорят через колонку") {
		t.Error("no room, no room line")
	}
}

// The home need not be in Berlin: the city and zone in the prompt come from the configuration.
func TestInstructionUsesHomeCityAndZone(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	s := HomeInstruction("Берлин")(time.Date(2026, 11, 29, 23, 30, 0, 0, berlin), "")
	for _, want := range []string{"дома в Берлине", "по местному времени (Europe/Berlin)", "без города — для города «Берлин»", "23:30"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	ny, _ := time.LoadLocation("America/New_York")
	s = HomeInstruction("Ярославль")(time.Date(2026, 11, 29, 17, 30, 0, 0, ny), "")
	if strings.Contains(s, "Берлин") || strings.Contains(s, "берлин") {
		t.Error("another home must not mention Berlin")
	}
	for _, want := range []string{"дома в городе Ярославль", "(America/New_York)", "17:30"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if s := defaultInstruction(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ""); strings.Contains(s, "Берлин") || !strings.Contains(s, "для дома") {
		t.Error("no city configured: no city in the prompt")
	}
	if z := zoneName(time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("", 3*3600))); z != "UTC+03:00" {
		t.Errorf("zone %q", z)
	}
}

// New renders the prompt in the home zone; station tools and weather get it from whoever builds them
// (cmd/cheshire-hub).
func TestNewSpreadsHomeLocation(t *testing.T) {
	msk, _ := time.LoadLocation("Europe/Moscow")
	m := &roundModel{rounds: [][]*genai.Part{{{Text: "Да."}}}}
	a, err := New(Config{Model: m, Instruction: HomeInstruction("Москва"), Location: msk, Idle: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "который час?"}, nil); err != nil {
		t.Fatal(err)
	}
	sys := joinText(m.requests[0].Config.SystemInstruction.Parts)
	if !strings.Contains(sys, "дома в Москве") || !strings.Contains(sys, "(Europe/Moscow)") {
		t.Fatalf("prompt:\n%s", sys)
	}
}

// Wind is spoken in metres per second with a word for its strength (issue #2): Open-Meteo's
// default is km/h, and the hub cannot reword a number the model already said.
func TestInstructionSpeaksWindInMetresPerSecond(t *testing.T) {
	s := HomeInstruction("")(time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), "")
	for _, want := range []string{"метрах в секунду", "раздели на 3,6", "штиль", "меньше 3,4 — слабый", "меньше 8 — умеренный",
		"меньше 13,9 — сильный", "меньше 20,8 — очень сильный", "штормовой"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestMaskPlace(t *testing.T) {
	a := &Agent{}
	in := `{"query":"рядом 52.520, 13.405"}`
	if a.maskPlace(in) != in {
		t.Fatal("no place")
	}
	a.place = func() (hass.Place, bool) { return hass.Place{}, false }
	if a.maskPlace(in) != in {
		t.Fatal("unknown place")
	}
	a.place = func() (hass.Place, bool) { return hass.Place{Lat: 52.520008, Lon: 13.404954}, true }
	if got := a.maskPlace(in); got != `{"query":"рядом <home>, <home>"}` {
		t.Fatal(got)
	}
}
