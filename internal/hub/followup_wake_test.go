package hub

import (
	"context"
	"iter"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

	"google.golang.org/adk/v2/model"
)

// historyModel — scriptModel that also remembers how long each request's history was.
type historyModel struct {
	*scriptModel
	mu       sync.Mutex
	contents []int
}

func (m *historyModel) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	m.mu.Lock()
	m.contents = append(m.contents, len(req.Contents))
	m.mu.Unlock()
	return m.scriptModel.GenerateContent(ctx, req, stream)
}

// The turns of issue #6, in order: «Алиса, добавь жалобу.» → «Что записать?», then the reply
// without the name, on which the spotter fired.
const followupReply = "Когда ты говоришь временно, дисплей может отображаться другое время."

func complaintEnv(t *testing.T, firstAnswer string) (*replyEnv, *historyModel, *atomic.Int32) {
	t.Helper()
	m := &historyModel{scriptModel: &scriptModel{reply: func(ctx context.Context, n int) (*model.LLMResponse, error) {
		if n == 1 {
			return say(firstAnswer), nil
		}
		return say("Записала, отправлю разработчикам."), nil
	}}}
	var sttCalls atomic.Int32
	stt := fakeSTT(t, func() (string, int) {
		if sttCalls.Add(1) == 1 {
			return "Алиса, добавь жалобу.", 0
		}
		return followupReply, 0
	})
	return newReplyEnv(t, stt, newFakeTTS(t).url, m), m, &sttCalls
}

// Issue #6, turn [4]: after «Что записать?» the follow-up window opened, the spotter fired on the
// reply and the turn came as a wake without the name. It is the reply: it goes to the agent with
// the conversation, not to false_wake.
func TestWakeInFollowupWindowIsTheReply(t *testing.T) {
	env, m, _ := complaintEnv(t, "Что записать?")
	env.speakTurn(t, 1)
	waitFor(t, "question", env.station.hasLast)
	time.Sleep(50 * time.Millisecond) // PlaybackFinished comes after the last marker
	env.playbackFinished(t, false)
	waitFor(t, "follow-up window", func() bool { return env.station.count(isListen) == 1 })

	// The station opens the window, then the spotter supersedes it with a wake turn.
	const listenID = 1 << 30
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_Listening{Listening: &stationv1.ListeningStarted{
		TurnId: listenID, StreamId: listenID, Reason: stationv1.ListenReason_LISTEN_REASON_FOLLOWUP,
	}}})
	env.speakTurn(t, 2)

	waitFor(t, "the reply reached the agent", func() bool { return len(m.said()) == 2 })
	if got := m.said()[1]; got != followupReply {
		t.Fatalf("agent heard %q", got)
	}
	waitFor(t, "the reply's turn journaled", func() bool { return lastTurn(t, env.h).Text == followupReply })
	rec := lastTurn(t, env.h)
	if rec.Route == routeFalseWake || rec.FollowupDepth != 1 {
		t.Fatalf("route %q, depth %d", rec.Route, rec.FollowupDepth)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.contents) != 2 || m.contents[1] <= m.contents[0] {
		t.Fatalf("history lengths %v: the reply went without the conversation", m.contents)
	}
}

// The same words after an answer that asked nothing stay a false wake: the TV is not a reply.
func TestWakeWithoutQuestionStaysFalseWake(t *testing.T) {
	env, m, stt := complaintEnv(t, "Готово.")
	env.speakTurn(t, 1)
	waitFor(t, "answer", env.station.hasLast)
	time.Sleep(50 * time.Millisecond)
	env.playbackFinished(t, false)
	time.Sleep(50 * time.Millisecond)
	if env.station.count(isListen) != 0 {
		t.Fatal("a window without a question")
	}
	env.speakTurn(t, 2)
	waitFor(t, "second turn recognised", func() bool { return stt.Load() == 2 })
	waitFor(t, "false wake", func() bool {
		rec := lastTurn(t, env.h)
		return rec.Route == routeFalseWake
	})
	if len(m.said()) != 1 {
		t.Fatalf("model called for a false wake: %v", m.said())
	}
}

// The window is over (its turn ended with no speech): a later wake without the name is false again.
func TestWakeAfterClosedWindowIsFalseWake(t *testing.T) {
	env, m, stt := complaintEnv(t, "Что записать?")
	env.speakTurn(t, 1)
	waitFor(t, "question", env.station.hasLast)
	time.Sleep(50 * time.Millisecond)
	env.playbackFinished(t, false)
	waitFor(t, "follow-up window", func() bool { return env.station.count(isListen) == 1 })
	const listenID = 1 << 30
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_Listening{Listening: &stationv1.ListeningStarted{
		TurnId: listenID, StreamId: listenID, Reason: stationv1.ListenReason_LISTEN_REASON_FOLLOWUP,
	}}})
	env.event(t, &stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{
		TurnId: listenID, Reason: stationv1.EndReason_END_REASON_NO_SPEECH,
	}}})
	env.speakTurn(t, 2)
	waitFor(t, "second turn recognised", func() bool { return stt.Load() == 2 })
	waitFor(t, "false wake", func() bool { return lastTurn(t, env.h).Route == routeFalseWake })
	if len(m.said()) != 1 {
		t.Fatalf("model called after the window closed: %v", m.said())
	}
}
