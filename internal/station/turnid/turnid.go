// Package turnid is the agreement on turn IDs between cheshired and audiod.
//
// Two parties start turns: audiod on the wake word, cheshired on the button, the follow-up window and
// the hub's StartListening. cheshired used to keep its own counter and audiod took its
// value as its own, so after one of the processes restarted their counters
// overlapped: the hub merged two different turns with one turn_id (the reply went to the
// wrong turn, and the uplink journal resent someone else's audio). Now the ranges do not overlap:
//
//	1 … StationBase-1       wake word turns, owned by audiod
//	StationBase … MaxUint32 turns of cheshired
//
// The stream_id of an outgoing stream follows turn_id by the same rule, so cheshired's
// single counter hands out one number for both.
package turnid

import "sync"

// StationBase is the first ID of a turn started by cheshired (1<<30). Below it are audiod's turns.
const StationBase uint32 = 1 << 30

// IsStation reports whether cheshired started the turn.
func IsStation(id uint32) bool { return id >= StationBase }

// Counter is cheshired's turn counter. Safe from any goroutine.
type Counter struct {
	mu   sync.Mutex
	last uint32
}

// Next returns cheshired's next turn (and stream) ID. After MaxUint32 it wraps to
// StationBase: by then the hub has long forgotten turns with these numbers, and it must not
// go into audiod's range or to 0 ("no turn").
func (c *Counter) Next() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last < StationBase || c.last == ^uint32(0) {
		c.last = StationBase
	} else {
		c.last++
	}
	return c.last
}
