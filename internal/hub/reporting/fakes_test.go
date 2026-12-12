package reporting

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/accounts"
	"github.com/alice-and-cheshire/cheshire/internal/github"
	"github.com/alice-and-cheshire/cheshire/internal/hub/inventory"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/reports"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// memStore is reports.Store in memory.
type memStore struct {
	mu   sync.Mutex
	rows map[string]reports.Report
	fail error
}

func newMemStore() *memStore { return &memStore{rows: map[string]reports.Report{}} }

func (m *memStore) PutReport(_ context.Context, r reports.Report) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.rows[r.ID] = r
	return nil
}

func (m *memStore) GetReport(_ context.Context, id string) (reports.Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok {
		return reports.Report{}, reports.ErrNotFound
	}
	return r, nil
}

func (m *memStore) ListReports(context.Context, int) ([]reports.Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []reports.Report
	for _, r := range m.rows {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b reports.Report) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

func (m *memStore) DeleteReport(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.rows[id]; !ok {
		return reports.ErrNotFound
	}
	delete(m.rows, id)
	return nil
}

func (m *memStore) only(t *testing.T) reports.Report {
	t.Helper()
	list, _ := m.ListReports(context.Background(), 0)
	if len(list) != 1 {
		t.Fatalf("reports: %+v", list)
	}
	return list[0]
}

// fakeHub is the hub's read model: turns in the memory ring, station logs, the overview.
type fakeHub struct {
	turns *turnlog.Memory
	logs  []uiapi.LogLine
}

func (h *fakeHub) Overview() uiapi.Overview {
	return uiapi.Overview{
		Hub:      uiapi.HubInfo{Version: "20261212-1", LLMModel: "claude-haiku-5-5", LLMEffort: "low", STTModel: "whisper-large-v3"},
		Stations: []uiapi.Station{{DeviceID: "STATION-7F3A", Name: "Кухонная колонка", Platform: "yandexmidi", Firmware: "20261201-2"}},
	}
}

func (h *fakeHub) Turns() (turnlog.Store, uiapi.TurnMemory) { return h.turns, h.turns }

func (h *fakeHub) Logs(int, string, bool) []uiapi.LogLine { return h.logs }

type peopleList []people.VoiceSummary

func (l peopleList) List() []people.VoiceSummary { return l }

type userList []accounts.Account

func (l userList) ListUsers(context.Context) ([]accounts.Account, error) { return l, nil }

type devices inventory.Vocabulary

func (d devices) Vocabulary() inventory.Vocabulary { return inventory.Vocabulary(d) }

type turnStation struct{ st *stations.Station }

func (f turnStation) TurnStation(context.Context) *stations.Station { return f.st }

// llm answers with text (or err) and keeps the prompts it got.
type llm struct {
	mu      sync.Mutex
	answer  string
	err     error
	prompts []string
}

func (m *llm) Name() string { return "fake" }

func (m *llm) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		m.mu.Lock()
		for _, c := range req.Contents {
			for _, p := range c.Parts {
				m.prompts = append(m.prompts, p.Text)
			}
		}
		answer, err := m.answer, m.err
		m.mu.Unlock()
		if err != nil {
			yield(nil, err)
			return
		}
		yield(&model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "thinking about Маша", Thought: true}, {Text: answer}}}}, nil)
	}
}

// gh is a fake GitHub: every created issue, or a failure status.
type gh struct {
	mu     sync.Mutex
	issues []github.Issue
	status int
}

func (g *gh) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.status != 0 {
			w.WriteHeader(g.status)
			_, _ = w.Write([]byte(`{"message": "Bad credentials"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer gh-token" || r.URL.Path != "/repos/alice-and-cheshire/cheshire/issues" {
			t.Errorf("request %s %v", r.URL.Path, r.Header)
		}
		var in github.Issue
		_ = json.NewDecoder(r.Body).Decode(&in)
		g.issues = append(g.issues, in)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"number": len(g.issues),
			"html_url": "https://github.com/alice-and-cheshire/cheshire/issues/" + string(rune('0'+len(g.issues)))})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (g *gh) sent() []github.Issue {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.issues)
}

// fixture is a home with a kitchen station, people, a lamp in the bathroom and a turn journal.
type fixture struct {
	svc   *Service
	store *memStore
	hub   *fakeHub
	llm   *llm
	gh    *gh
	src   settings.Map
	st    *stations.Station
	at    time.Time
}

const leakyAnswer = `{"title": "Lamp in room-1 not turned on by Маша's request",
"what_happened": "person-1 asked «включи свет в ванной». home_control failed: dial tcp 192.168.1.59:8123 refused. Ping masha@example.ru.",
"expected": "light.entity-1 turns on.",
"context": "- tool home_control timed out\n- hub 20261212-1, claude-haiku-5-5",
"possible_cause": "Home Assistant at http://homeassistant.local:8123 was unreachable."}`

func newFixture(t *testing.T) *fixture {
	t.Helper()
	settleWait, settlePoll = 2*time.Second, 10*time.Millisecond
	reg, err := stations.ParseRegistry("STATION-7F3A:Кухонная колонка:кухня:tok;STATION-2:Спальня:спальня:tok2")
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{store: newMemStore(), llm: &llm{answer: leakyAnswer}, gh: &gh{}, at: time.Now(),
		src: settings.Map{settings.GitHubToken: "gh-token"}}
	f.st = reg.Get("STATION-7F3A")
	f.hub = &fakeHub{turns: turnlog.NewMemory()}
	srv := f.gh.server(t)
	f.svc = New(Deps{
		Store: f.store, Settings: f.src, LLM: f.llm, Stations: reg,
		Users: userList{{ID: "u1", Username: "ivanov", DisplayName: "Анна Иванова"}},
		Devices: devices{Areas: []string{"Ванная"}, Entities: []inventory.Entity{
			{ID: "light.bathroom_ceiling", Names: []string{"Лампа в ванной"}}}},
		Turn: turnStation{f.st}, TTS: "stream qwen3-tts", GitHubURL: srv.URL, UserAgent: "cheshire-hub/test",
	})
	f.svc.Attach(f.hub, peopleList{{ID: "p1", Name: "Маша"}, {ID: "p2", Name: "Пётр"}})
	return f
}

// addTurns fills the journal: an older public turn, a private one and the complaint's turn.
func (f *fixture) addTurns() {
	at := f.at
	f.hub.turns.Add(turnlog.Turn{ID: "T1", At: at.Add(-3 * time.Minute), DeviceID: "STATION-7F3A", Station: "Кухонная колонка",
		Room: "кухня", Start: "wake", Text: "Алиса, включи свет в ванной", Answer: "Не получилось, Маша.", Route: "llm",
		Outcome: "ok", Speaker: "Пётр", Model: "claude-haiku-5-5", Firmware: "20261201-2",
		Tools: []turnlog.ToolCall{{Name: "home_control", Args: json.RawMessage(`{"entity_id":"light.bathroom_ceiling"}`),
			Error: `Post "http://192.168.1.59:8123/api/services/light/turn_on": dial tcp 192.168.1.59:8123: connection refused`, MS: 3000}},
		Timing: turnlog.Timings{TotalMS: 4200, STTMS: 400, AgentMS: 3500}}, nil)
	f.hub.turns.Add(turnlog.Turn{ID: "T2", At: at.Add(-2 * time.Minute), DeviceID: "STATION-7F3A", Text: "запомни, что у меня диабет",
		Route: "llm", Outcome: "ok", Private: true}, nil)
	f.hub.turns.Add(turnlog.Turn{ID: "T3", At: at.Add(-time.Second), DeviceID: "STATION-7F3A", Station: "Кухонная колонка",
		Text: "запиши жалобу: ты не включила лампу в ванной", Route: "llm", Outcome: "ok", Speaker: "Пётр",
		Tools: []turnlog.ToolCall{{Name: "report_problem", Args: json.RawMessage(`{"complaint":"ты не включила лампу в ванной"}`)}}}, nil)
	f.hub.turns.Add(turnlog.Turn{ID: "T9", At: at.Add(-time.Minute), DeviceID: "STATION-2", Text: "другая колонка"}, nil)
}

var errBoom = errors.New("boom")
