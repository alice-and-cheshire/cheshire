package uplink

import (
	"errors"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// fakeHub is a session: while there is no link, Send is an error.
type fakeHub struct {
	online bool
	failN  int // this many Sends in a row fail while the link is up
	sent   []*stationv1.Uplink
}

func (f *fakeHub) Connected() bool { return f.online }

func (f *fakeHub) Send(m *stationv1.Uplink) error {
	if !f.online {
		return errors.New("no stream")
	}
	if f.failN > 0 {
		f.failN--
		f.online = false
		return errors.New("link lost")
	}
	f.sent = append(f.sent, m)
	return nil
}

func wake(id uint32) *stationv1.Uplink {
	return &stationv1.Uplink{Msg: &stationv1.Uplink_Event{Event: &stationv1.Event{
		Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: id}},
	}}}
}

func frame(seq uint32) *stationv1.Uplink {
	return &stationv1.Uplink{Msg: &stationv1.Uplink_Audio{Audio: &stationv1.AudioFrame{StreamId: 1, Seq: seq, Data: []byte{1}}}}
}

func speechEnd(id uint32) *stationv1.Uplink {
	return &stationv1.Uplink{Msg: &stationv1.Uplink_Event{Event: &stationv1.Event{
		Kind: &stationv1.Event_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{TurnId: id}},
	}}}
}

func button() *stationv1.Uplink {
	return &stationv1.Uplink{Msg: &stationv1.Uplink_Event{Event: &stationv1.Event{
		Kind: &stationv1.Event_Button{Button: &stationv1.ButtonPressed{Button: "mute"}},
	}}}
}

func stateEvent() *stationv1.Uplink {
	return &stationv1.Uplink{Msg: &stationv1.Uplink_Event{Event: &stationv1.Event{
		Kind: &stationv1.Event_State{State: &stationv1.StateChanged{}},
	}}}
}

// shape is a short notation of a sequence: w is wake, f a frame, e end of phrase,
// b a button.
func shape(list []*stationv1.Uplink) string {
	out := ""
	for _, m := range list {
		switch classifyUplink(m) {
		case uplinkTurnStart:
			out += "w"
		case uplinkTurnAudio:
			out += "f"
		case uplinkTurnEnd:
			out += "e"
		case uplinkOther:
			out += "b"
		default:
			out += "?"
		}
	}
	return out
}

func newQueue(hub *fakeHub) *Queue {
	q := New()
	q.Bind(hub)
	return q
}

func TestUplinkPassesThroughWhenOnline(t *testing.T) {
	hub := &fakeHub{online: true}
	q := newQueue(hub)
	for _, m := range []*stationv1.Uplink{wake(1), frame(0), speechEnd(1), button()} {
		q.Push(m)
	}
	if got := shape(hub.sent); got != "wfeb" {
		t.Fatalf("sent %q", got)
	}
	if len(q.queue) != 0 || len(q.journal) != 0 {
		t.Fatalf("leftovers: queue %d, journal %d", len(q.queue), len(q.journal))
	}
}

// No link for the whole turn: after Welcome it goes out whole.
func TestWholeTurnWaitsForHub(t *testing.T) {
	hub := &fakeHub{}
	q := newQueue(hub)
	for _, m := range []*stationv1.Uplink{wake(1), frame(0), frame(1), speechEnd(1)} {
		q.Push(m)
	}
	if len(hub.sent) != 0 {
		t.Fatalf("sent without a link: %q", shape(hub.sent))
	}
	hub.online = true
	if sent, stale := q.Flush(); sent != 4 || stale != 0 {
		t.Fatalf("Flush: %d, %d", sent, stale)
	}
	if got := shape(hub.sent); got != "wffe" {
		t.Fatalf("sent %q", got)
	}
}

// Disconnect in the middle of a phrase: the turn goes to the new session from the very start, or the hub throws away
// frames without wake (no GOAWAY from nginx may cost an utterance).
func TestTurnBrokenMidwayIsReplayedFromStart(t *testing.T) {
	hub := &fakeHub{online: true}
	q := newQueue(hub)
	q.Push(wake(1))
	q.Push(frame(0))
	hub.failN = 1 // the very next frame fails, the link is gone
	q.Push(frame(1))
	q.Push(frame(2))
	hub.sent = nil // the dead session saw this

	hub.online = true
	q.Flush()
	if got := shape(hub.sent); got != "wfff" {
		t.Fatalf("sent to the new session: %q", got)
	}
	// the turn continues directly
	q.Push(frame(3))
	q.Push(speechEnd(1))
	if got := shape(hub.sent); got != "wffffe" {
		t.Fatalf("after reconnect: %q", got)
	}
	if len(q.journal) != 0 {
		t.Fatalf("journal not cleared: %d", len(q.journal))
	}
}

// A minute-old utterance is stale: "turn on the light" a minute later is worse than never. But
// a button press will wait.
func TestStaleTurnIsDroppedButEventsSurvive(t *testing.T) {
	hub := &fakeHub{}
	q := newQueue(hub)
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	q.now = func() time.Time { return now }
	q.Push(wake(1))
	q.Push(frame(0))
	q.Push(speechEnd(1))
	q.Push(button())

	now = now.Add(time.Minute)
	hub.online = true
	if sent, stale := q.Flush(); sent != 1 || stale != 3 {
		t.Fatalf("Flush: sent %d, stale %d", sent, stale)
	}
	if got := shape(hub.sent); got != "b" {
		t.Fatalf("sent %q", got)
	}
	if q.Dropped() != 3 {
		t.Fatalf("Dropped = %d", q.Dropped())
	}
}

// The speaker's state does not pile up while offline: the hub needs it only live.
func TestStateIsNotQueued(t *testing.T) {
	hub := &fakeHub{}
	q := newQueue(hub)
	q.Push(stateEvent())
	if len(q.queue) != 0 {
		t.Fatalf("queue: %d", len(q.queue))
	}
}

// The link drops in the middle of a resend: the rest waits for the next Welcome.
func TestFlushInterruptedKeepsTail(t *testing.T) {
	hub := &fakeHub{}
	q := newQueue(hub)
	q.Push(button())
	q.Push(button())
	hub.online = true
	hub.failN = 1
	if sent, _ := q.Flush(); sent != 0 {
		t.Fatalf("sent %d", sent)
	}
	if len(q.queue) != 2 {
		t.Fatalf("queue %d", len(q.queue))
	}
	hub.online = true
	if sent, _ := q.Flush(); sent != 2 {
		t.Fatalf("sent %d", sent)
	}
}

// The link drops in the middle of resending a turn: the next session gets it from the start, or
// it throws away frames without wake.
func TestFlushInterruptedReplaysWholeTurn(t *testing.T) {
	hub := &fakeHub{}
	q := newQueue(hub)
	q.Push(wake(1))
	q.Push(frame(0))
	q.Push(frame(1))
	q.Push(speechEnd(1))

	hub.online = true
	q.Flush()
	hub.sent = nil
	if len(q.queue) != 0 {
		t.Fatalf("queue after resend: %d", len(q.queue))
	}

	hub.online = false
	q.Push(wake(2))
	q.Push(frame(2))
	q.Push(speechEnd(2))
	hub.online = true
	// fails on the second message: wake went to the dying session
	failing := &failAfter{fakeHub: hub, n: 1}
	q.Bind(failing)
	q.Flush()
	hub.sent = nil
	hub.online = true
	q.Bind(hub)
	q.Flush()
	if got := shape(hub.sent); got != "wfe" {
		t.Fatalf("sent to the new session: %q", got)
	}
}

// failAfter lets n messages through, then the link drops.
type failAfter struct {
	*fakeHub
	n int
}

func (f *failAfter) Send(m *stationv1.Uplink) error {
	if f.n == 0 {
		f.online = false
		return errors.New("link lost")
	}
	f.n--
	return f.fakeHub.Send(m)
}

// A new turn cancels the postponed half of the old one.
func TestNewTurnReplacesQueuedOne(t *testing.T) {
	hub := &fakeHub{}
	q := newQueue(hub)
	q.Push(wake(1))
	q.Push(frame(0))
	q.Push(wake(2))
	q.Push(frame(1))
	q.Push(speechEnd(2))
	hub.online = true
	q.Flush()
	if got := shape(hub.sent); got != "wfe" {
		t.Fatalf("sent %q", got)
	}
	if q.Dropped() != 2 {
		t.Fatalf("replaced half of the turn not counted: %d", q.Dropped())
	}
}

// A long turn: the head is lost, wake stays, memory is bounded.
func TestQueueIsBounded(t *testing.T) {
	hub := &fakeHub{}
	q := newQueue(hub)
	q.Push(wake(1))
	for i := range maxQueued * 2 {
		q.Push(frame(uint32(i)))
	}
	if len(q.queue) > maxQueued || len(q.journal) > maxQueued {
		t.Fatalf("queue %d, journal %d", len(q.queue), len(q.journal))
	}
	if classifyUplink(q.queue[0].msg) != uplinkTurnStart {
		t.Fatal("wake pushed out")
	}
	if got := q.queue[len(q.queue)-1].msg.GetAudio().GetSeq(); got != maxQueued*2-1 {
		t.Fatalf("tail lost: seq %d", got)
	}
	// 1 wake + 2·maxQueued frames, maxQueued are left in the queue
	if got := q.Dropped(); got != uint64(maxQueued+1) {
		t.Fatalf("Dropped = %d", got)
	}
}
