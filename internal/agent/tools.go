package agent

import (
	"sync"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
)

// searchLimit caps web searches per turn. On an ambiguous question ("who won
// the last race?") models happily run eight searches in a row, ~14 s, and a
// spoken answer is not worth that wait. Counted per ADK invocation (one turn).
type searchLimit struct {
	max  int
	mu   sync.Mutex
	seen map[string]*searchCount
}

type searchCount struct {
	n  int
	at time.Time
}

func (l *searchLimit) before(ctx adkagent.Context, t tool.Tool, _ map[string]any) (map[string]any, error) {
	if t.Name() != "web_search" || l.max <= 0 {
		return nil, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	for id, c := range l.seen {
		if now.Sub(c.at) > 10*time.Minute {
			delete(l.seen, id)
		}
	}
	c := l.seen[ctx.InvocationID()]
	if c == nil {
		c = &searchCount{at: now}
		l.seen[ctx.InvocationID()] = c
	}
	c.n++
	if c.n > l.max {
		// A non-nil result replaces the call: the model reads this instead.
		return map[string]any{"error": "Лимит поисков на этот вопрос исчерпан. Ответь по уже найденному, а если данных не хватает, так и скажи."}, nil
	}
	return nil, nil
}
