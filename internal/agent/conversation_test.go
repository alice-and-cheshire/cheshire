package agent

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// Regression: conversations were never evicted, and every device that went silent kept
// a conversation and a session with history in memory.
func TestIdleConversationsAreEvicted(t *testing.T) {
	m := &roundModel{rounds: [][]*genai.Part{{{Text: "Раз."}}, {{Text: "Два."}}}}
	a := newTestAgent(t, m, nil)
	for _, conv := range []string{"old", "busy"} {
		if _, err := a.Run(context.Background(), Request{ConversationID: conv, Text: "привет"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	oldSession := a.convs["old"].sessionID
	busy := a.acquire("busy") // a turn is running right now
	defer a.release(busy)

	a.mu.Lock()
	gone := a.evictIdleLocked(time.Now().Add(time.Hour))
	a.mu.Unlock()
	a.dropSessions(gone)

	if a.conversations() != 1 || a.convs["busy"] == nil {
		t.Fatalf("left %v: an idle conversation goes, a busy one stays", a.convs)
	}
	if _, err := a.sessions.Get(context.Background(), &session.GetRequest{AppName: appName, UserID: "old", SessionID: oldSession}); err == nil {
		t.Fatal("the evicted conversation's ADK session must be deleted")
	}
	// A device that comes back simply starts over.
	resp, err := a.Run(context.Background(), Request{ConversationID: "old", Text: "снова"}, nil)
	if err != nil || resp.Text != "сценарий кончился" {
		t.Fatalf("%+v %v", resp, err)
	}
}

// A fresh conversation is not evicted, and the sweep runs no more often than sweepEvery.
func TestRecentConversationsStay(t *testing.T) {
	a := newTestAgent(t, &fakeModel{final: "Да."}, nil)
	if _, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "q"}, nil); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	gone := a.evictIdleLocked(time.Now())
	a.mu.Unlock()
	if len(gone) != 0 || a.conversations() != 1 {
		t.Fatalf("evicted %v", gone)
	}
	a.mu.Lock()
	a.swept = time.Now().Add(-2 * sweepEvery)
	a.convs["c"].released = time.Now().Add(-time.Hour)
	a.mu.Unlock()
	a.release(a.acquire("other")) // the sweep on the way
	if a.convs["c"] != nil {
		t.Fatal("acquire must sweep once sweepEvery has passed")
	}
}

// searchModel calls web_search n times in a row, then answers.
type searchModel struct {
	mu    sync.Mutex
	n     int
	asked int
	last  *model.LLMRequest
}

func (m *searchModel) Name() string { return "search" }

func (m *searchModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		m.mu.Lock()
		m.asked++
		i := m.asked
		m.last = req
		m.mu.Unlock()
		if i <= m.n {
			yield(&model.LLMResponse{TurnComplete: true, Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
				call("s"+string(rune('0'+i)), "web_search", map[string]any{"query": "q"}),
			}}}, nil)
			return
		}
		yield(&model.LLMResponse{TurnComplete: true, Content: genai.NewContentFromText("Нашла.", genai.RoleModel)}, nil)
	}
}

// On an unclear question models search in circles: after ALICE_MAX_SEARCHES the search answers
// with a refusal and the tool itself is no longer called.
func TestSearchLimitPerTurn(t *testing.T) {
	var mu sync.Mutex
	searches := 0
	search, err := functiontool.New(functiontool.Config{Name: "web_search", Description: "поиск"},
		func(adkagent.Context, struct {
			Query string `json:"query"`
		}) (map[string]any, error) {
			mu.Lock()
			searches++
			mu.Unlock()
			return map[string]any{"answer": "a"}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ limit, calls, want int }{{3, 5, 3}, {0, 4, 4}} {
		searches = 0
		m := &searchModel{n: c.calls}
		a, err := New(Config{Model: m, Tools: []tool.Tool{search}, MaxSearches: c.limit, Idle: time.Minute,
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := a.Run(context.Background(), Request{ConversationID: "c", Text: "кто выиграл?"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if searches != c.want || len(resp.Tools) != c.calls {
			t.Fatalf("limit %d: searches %d (want %d), tools %v", c.limit, searches, c.want, resp.Tools)
		}
		if limited := strings.Contains(contentsJSON(m.last.Contents), "Лимит поисков"); limited != (c.limit > 0) {
			t.Fatalf("limit %d: the model must read why it got no results (limited=%v)", c.limit, limited)
		}
	}
}

func contentsJSON(contents []*genai.Content) string {
	raw, _ := json.Marshal(contents)
	return string(raw)
}
