// Package uplink sends to the hub in a way that survives a disconnect in the middle of a turn.
//
// The speaker keeps a journal of the unfinished turn: from wake to end of phrase. When the link drops
// (a routine GOAWAY from nginx every couple of hours, Wi-Fi), the hub of the old session will not hear the rest of the turn,
// and a new session throws away a piece without wake. So after Welcome the turn is sent
// whole and from the start: the person finished speaking and got the answer without noticing the disconnect.
//
// A stale turn must not be resent: "turn on the light" carried out a minute later is worse than
// not at all. Events outside a turn (a button, an alarm that went off) can wait.
//
// The journal lives until the end of phrase has been handed to the transport. If the link died silently right
// after it (Wi-Fi without RST), the turn is lost: the hub may have already carried out the command, and a retry
// would do it twice. The speaker shows an error and the person repeats.
package uplink

import (
	"sync"
	"sync/atomic"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

const (
	// maxQueued is the ceiling of the queue and the journal: ~18 s of audio at 50 frames per second,
	// with headroom over the speaker's turn ceiling (12 s).
	maxQueued = 900
	// turnStaleAfter: an utterance older than this is not resent.
	turnStaleAfter = 20 * time.Second
)

// Sender is what the queue uses to send to the hub (session.Client).
type Sender interface {
	Send(*stationv1.Uplink) error
	Connected() bool
}

type queuedUplink struct {
	msg *stationv1.Uplink
	at  time.Time
	// turn is part of a voice turn: it has an expiry.
	turn bool
}

// Queue is the queue and the turn journal. Methods are safe from any goroutine.
type Queue struct {
	now func() time.Time

	// sender is set once and read without mu: Connected must not wait for a write.
	sender atomic.Pointer[Sender]
	// dropped counts messages the hub will never get: pushed out of a full queue,
	// stale on resend, the postponed half of a turn replaced by a new turn.
	dropped atomic.Uint64

	// mu is held during a send too: message order matters most, and blocking
	// on a stuck write is the same as without a queue (Send waits for the stream anyway).
	mu      sync.Mutex
	journal []queuedUplink // the unfinished turn, starting with wake
	queue   []queuedUplink // waiting for the link
	// journalQueued means the journal is already queued; new frames are just appended.
	journalQueued bool
}

// New returns an empty queue without a session: everything piles up until Bind.
func New() *Queue {
	return &Queue{now: time.Now}
}

// Bind sets the hub session; called once it is created.
func (q *Queue) Bind(s Sender) { q.sender.Store(&s) }

// Dropped is how many messages since start the hub will never get (telemetry uplink_dropped).
func (q *Queue) Dropped() uint64 { return q.dropped.Load() }

func (q *Queue) currentSender() Sender {
	if s := q.sender.Load(); s != nil {
		return *s
	}
	return nil
}

// Connected reports whether the hub is on the line.
func (q *Queue) Connected() bool {
	s := q.currentSender()
	return s != nil && s.Connected()
}

// Push sends a message or postpones it until there is a link.
func (q *Queue) Push(m *stationv1.Uplink) {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := queuedUplink{msg: m, at: q.now()}
	kind := classifyUplink(m)
	item.turn = kind != uplinkOther
	sender := q.currentSender()
	online := sender != nil && sender.Connected()
	if kind == uplinkDisposable && !online {
		return // the hub needs the speaker's state only while it is live
	}

	switch kind {
	case uplinkTurnStart:
		q.journal = append(q.journal[:0], item)
		q.journalQueued = false
	case uplinkTurnAudio, uplinkTurnEnd:
		if len(q.journal) > 0 {
			// What was pushed out of the journal has already gone to the hub or will be pushed out of the queue too:
			// do not count it twice.
			q.journal, _ = appendBounded(q.journal, item)
		}
	}

	// The queue is not empty, so order wins: the new message goes behind it until Flush
	// drains it.
	if len(q.queue) == 0 && online {
		if err := sender.Send(m); err == nil {
			if kind == uplinkTurnEnd {
				q.journal = nil
			}
			return
		}
	}

	// No link. The hub throws away a piece of a turn without its start, so the whole
	// journal is queued instead of the part already sent; it replaces the turn's messages in the queue.
	switch {
	case kind == uplinkOther:
		q.enqueue(q.queue, item)
	case kind == uplinkDisposable || len(q.journal) == 0:
		// a one-off or a frame outside a turn: nothing to do
	case q.journalQueued:
		q.enqueue(q.queue, item)
	default:
		rest, replaced := dropTurn(q.queue)
		q.dropped.Add(uint64(replaced))
		q.enqueue(rest, q.journal...)
		q.journalQueued = true
	}
	if kind == uplinkTurnEnd {
		q.journal = nil
		q.journalQueued = false
	}
}

// Flush: the link is back (called from Welcome). Stale utterances are dropped,
// the rest goes out in order. If the link drops again, the remainder waits for the next time, and
// the turn in it stays whole: the next session needs the part already sent as well.
func (q *Queue) Flush() (sent, stale int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	sender := q.currentSender()
	if sender == nil {
		return 0, 0
	}
	now := q.now()
	var keep []queuedUplink
	for i, item := range q.queue {
		if item.turn && now.Sub(item.at) > turnStaleAfter {
			stale++
			q.dropped.Add(1)
			continue
		}
		if sender.Send(item.msg) != nil {
			q.queue = append(keep, q.queue[i:]...)
			return sent, stale
		}
		sent++
		if item.turn {
			keep = append(keep, item)
		}
	}
	q.queue = nil
	q.journalQueued = false
	return sent, stale
}

// enqueue queues with a ceiling; what is pushed out counts as lost.
func (q *Queue) enqueue(list []queuedUplink, items ...queuedUplink) {
	var lost int
	q.queue, lost = appendBounded(list, items...)
	q.dropped.Add(uint64(lost))
}

// appendBounded: the head of the turn is lost first, the tail matters more; the first element of the turn
// (wake) stays, without it the hub throws away the rest. Also returns the number pushed out.
func appendBounded(list []queuedUplink, items ...queuedUplink) ([]queuedUplink, int) {
	list = append(list, items...)
	lost := 0
	for len(list) > maxQueued {
		list = append(list[:1], list[2:]...)
		lost++
	}
	return list, lost
}

// dropTurn removes a postponed turn from the queue; also returns the number dropped.
func dropTurn(list []queuedUplink) ([]queuedUplink, int) {
	out := list[:0]
	dropped := 0
	for _, it := range list {
		if !it.turn {
			out = append(out, it)
		} else {
			dropped++
		}
	}
	return out, dropped
}

type uplinkKind int

const (
	uplinkOther      uplinkKind = iota // event outside a turn: may wait for the link
	uplinkDisposable                   // stale instantly: state, list of schedules
	uplinkTurnStart                    // wake, start of listening
	uplinkTurnAudio
	uplinkTurnEnd
)

func classifyUplink(m *stationv1.Uplink) uplinkKind {
	switch u := m.Msg.(type) {
	case *stationv1.Uplink_Audio:
		return uplinkTurnAudio
	case *stationv1.Uplink_Event:
		switch u.Event.Kind.(type) {
		case *stationv1.Event_Wake, *stationv1.Event_Listening:
			return uplinkTurnStart
		case *stationv1.Event_SpeechEnded:
			return uplinkTurnEnd
		case *stationv1.Event_State, *stationv1.Event_Timers:
			return uplinkDisposable // the hub gets the list of schedules on Welcome
		}
	}
	return uplinkOther
}
