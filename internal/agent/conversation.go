package agent

// conversation.go holds the agent's conversations: one per hub station or Yandex device.
// A conversation keeps an ADK session with the utterance history, and neither should live
// forever: a device that went silent for good (replaced, thrown away, a new Alice
// app id) would otherwise leave both the conversation and its whole history in memory.

import (
	"context"
	"sync"
	"time"

	"google.golang.org/adk/v2/session"
)

// sweepEvery is how often to look for abandoned conversations: there are dozens, the sweep is cheap,
// but there is no need on every turn.
const sweepEvery = time.Minute

// conversation is the state of one conversation: the ADK session behind it and the HA conversation
// for local intents. One turn at a time (mutex).
type conversation struct {
	mu        sync.Mutex
	sessionID string
	haConvID  string
	last      time.Time
	// unanswered means the last model request broke off before the answer. ADK puts the utterance into
	// the history before the request, so the next turn sees a question nobody answered.
	unanswered bool

	// Under Agent.mu: how many turns hold the conversation now and when the last one let go.
	// While users > 0 the conversation is not evicted; otherwise a second turn of the same device
	// would get a new conversation and run in parallel with the first.
	users    int
	released time.Time
}

// acquire returns the conversation by id (a new one if missing), held until release.
func (a *Agent) acquire(id string) *conversation {
	now := time.Now()
	var stale []evicted
	a.mu.Lock()
	if now.Sub(a.swept) >= sweepEvery {
		stale = a.evictIdleLocked(now)
	}
	c := a.convs[id]
	if c == nil {
		c = &conversation{}
		a.convs[id] = c
	}
	c.users++
	a.mu.Unlock()
	a.dropSessions(stale)
	return c
}

// release lets go of the conversation after a turn.
func (a *Agent) release(c *conversation) {
	a.mu.Lock()
	c.users--
	c.released = time.Now()
	a.mu.Unlock()
}

// evicted is an evicted conversation: its ADK session must be deleted.
type evicted struct {
	userID, sessionID string
}

// evictIdleLocked evicts conversations idle longer than Idle: the next turn on them would
// start over anyway (Run: stale), so nothing is lost. Under a.mu.
func (a *Agent) evictIdleLocked(now time.Time) []evicted {
	a.swept = now
	var out []evicted
	for id, c := range a.convs {
		if c.users > 0 || now.Sub(c.released) <= a.idle {
			continue
		}
		delete(a.convs, id)
		if c.sessionID != "" {
			out = append(out, evicted{userID: id, sessionID: c.sessionID})
		}
	}
	return out
}

// dropSessions deletes the sessions of evicted conversations. An error does no harm: the in-memory
// service does not fail, and a session without a conversation is visible to nobody.
func (a *Agent) dropSessions(list []evicted) {
	for _, e := range list {
		_ = a.sessions.Delete(context.Background(), &session.DeleteRequest{AppName: appName, UserID: e.userID, SessionID: e.sessionID})
	}
}

// conversations is how many conversations are in memory; for tests and metrics.
func (a *Agent) conversations() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.convs)
}
