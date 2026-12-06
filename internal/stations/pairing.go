package stations

// pairing.go: pairing a station from the UI instead of a hand-written token. A station without a
// valid token (new or revoked) asks for a code, shows it on the clock and says it aloud, and the
// admin sees it in the "Awaiting pairing" list and enters the code, a name and a room. The hub
// adds the station with a random token (the registry keeps only its sha256) and hands the token
// to it over the same stream.
//
// Requests live only in memory: a station without a token reconnects by itself and comes again.
// The limits guard against a stranger on the network who would like to flood the list or guess a
// code: requests at once, new codes per address, wrong codes per request and per minute for the
// whole hub.

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sync"
	"time"
)

const (
	// PairingTTL is how long a code lives. Once it expires the station's stream ends and it comes for a new one.
	PairingTTL = 10 * time.Minute
	// maxPending is the number of requests at once: nobody pairs that many speakers together.
	maxPending = 8
	// peerCodes is the number of codes per address within PairingTTL. A repeated request with the
	// same device_id also gets a new code and also counts: the old code is never handed to another stream.
	peerCodes = 5
	// codeAttempts is the number of wrong codes per request: after that it is dropped and the station comes for a new one.
	codeAttempts = 5
	// badCodesPerMinute is the number of wrong codes per minute for the whole hub: after that approval waits.
	badCodesPerMinute = 10
)

var (
	// ErrPairingBusy: too many requests (or from this address), the new one has to wait. It goes
	// to the station's stream and log only.
	ErrPairingBusy = errors.New("too many pairing requests: the station will ask for a code later")

	// The errors below are shown verbatim in the web UI, so they stay Russian.

	// ErrNoPairing: no such request; the code expired, the station disconnected or is already
	// paired ("no such pairing request: the code expired or the station disconnected").
	ErrNoPairing = errors.New("нет такой заявки на привязку: код истёк или станция отключилась")
	// ErrBadCode: wrong code ("wrong pairing code").
	ErrBadCode = errors.New("неверный код привязки")
	// ErrTooManyCodes: too many wrong codes within a minute ("too many wrong codes: wait a minute").
	ErrTooManyCodes = errors.New("слишком много неверных кодов: подождите минуту")
)

// Applicant is who asks for pairing: what the station said about itself in Hello and where it came from.
type Applicant struct {
	DeviceID string
	Model    string
	Platform string
	Firmware string
	// Peer is the station's address (X-Forwarded-For in front of the hub, or the connection address).
	Peer string
}

// Pending is a request in the UI list. It holds no code: only the station knows it.
type Pending struct {
	Applicant
	Since   time.Time
	Expires time.Time
	// Known: the device_id is already in the registry (the token was revoked or lost); pairing
	// issues a new one, and the name and room can stay.
	Known bool
}

// Grant is an approved pairing: the station token and what the station was named.
type Grant struct {
	Token string
	Name  string
	Room  string
}

type pendingEntry struct {
	Pending
	code  string
	fails int
	// wait is the station stream waiting for approval; closed when the request was dropped or a
	// new stream with the same device_id (and a new code) took it.
	wait chan Grant
}

// Ticket is a request as the station's stream sees it.
type Ticket struct {
	// Code is the six digits the station shows and says.
	Code    string
	Expires time.Time

	p        *Pairings
	deviceID string
	wait     chan Grant
}

// Granted delivers the approval. A channel closed without a value means the request was dropped
// (wrong codes) or a new stream with the same device_id took it: its code differs, and the old
// one no longer matches.
func (t *Ticket) Granted() <-chan Grant { return t.wait }

// Close: the stream ended; the request leaves the list if it is still this stream's.
func (t *Ticket) Close() {
	p := t.p
	p.mu.Lock()
	defer p.mu.Unlock()
	if e := p.pending[t.deviceID]; e != nil && e.wait == t.wait {
		delete(p.pending, t.deviceID)
	}
}

// Pairings holds pairing requests and their limits. One per hub (NewPairings in main): the
// station stream asks for a code (hub/pairing), the registry page approves (hub/stationsui).
type Pairings struct {
	reg *Registry
	now func() time.Time

	mu      sync.Mutex
	pending map[string]*pendingEntry // device_id →
	peers   map[string][]time.Time   // address → when it was given codes
	bad     []time.Time              // wrong codes entered in the UI
}

// NewPairings returns requests over the registry reg: an approved one joins it with a fresh token.
func NewPairings(r *Registry) *Pairings {
	return &Pairings{reg: r, now: time.Now, pending: map[string]*pendingEntry{}, peers: map[string][]time.Time{}}
}

// Request: a station without a valid token asks for a code. A repeated request with the same
// device_id while the old one is alive gets a NEW code: device_id is not a secret (it shows in
// HA and in logs), and another stream with it must not learn the code from the real station's
// clock, nor may the approval go to that stream. The old stream is released and its code no
// longer matches; after a Wi-Fi drop the station shows a new one. A repeat counts towards the
// address limit like a new request. A registry from the environment does not pair: ErrReadOnly.
func (p *Pairings) Request(a Applicant) (*Ticket, error) {
	if !p.reg.Editable() {
		return nil, ErrReadOnly
	}
	if a.DeviceID == "" || len(a.DeviceID) > 64 || !validStationField(a.DeviceID) {
		return nil, errors.New("station device_id is empty or not valid for the registry")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.sweep(now)
	old := p.pending[a.DeviceID]
	if len(p.peers[a.Peer]) >= peerCodes || (old == nil && len(p.pending) >= maxPending) {
		return nil, ErrPairingBusy
	}
	e := &pendingEntry{Pending: Pending{Applicant: a, Since: now, Expires: now.Add(PairingTTL)},
		code: p.newCode(), wait: make(chan Grant, 1)}
	if old != nil {
		close(old.wait)
		// Wrong codes accumulate per device_id; a repeated request does not reset them.
		e.Since, e.fails = old.Since, old.fails
	}
	p.pending[a.DeviceID] = e
	p.peers[a.Peer] = append(p.peers[a.Peer], now)
	return p.ticket(e), nil
}

func (p *Pairings) ticket(e *pendingEntry) *Ticket {
	return &Ticket{Code: e.code, Expires: e.Expires, p: p, deviceID: e.DeviceID, wait: e.wait}
}

// newCode returns six random digits not taken by another request (under mu).
func (p *Pairings) newCode() string {
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			panic(fmt.Sprintf("stations: crypto/rand: %v", err)) // cannot happen in Go 1.24+
		}
		code := fmt.Sprintf("%06d", n.Int64())
		if !slices.ContainsFunc(p.list(), func(e *pendingEntry) bool { return e.code == code }) {
			return code
		}
	}
}

// sweep drops expired requests and old limit marks (under mu). The stream of an expired request
// ends on its own timer.
func (p *Pairings) sweep(now time.Time) {
	for id, e := range p.pending {
		if !now.Before(e.Expires) {
			delete(p.pending, id)
		}
	}
	for peer, at := range p.peers {
		at = slices.DeleteFunc(at, func(t time.Time) bool { return now.Sub(t) >= PairingTTL })
		if len(at) == 0 {
			delete(p.peers, peer)
		} else {
			p.peers[peer] = at
		}
	}
	p.bad = slices.DeleteFunc(p.bad, func(t time.Time) bool { return now.Sub(t) >= time.Minute })
}

func (p *Pairings) list() []*pendingEntry {
	out := make([]*pendingEntry, 0, len(p.pending))
	for _, e := range p.pending {
		out = append(out, e)
	}
	return out
}

// List returns the requests, oldest first.
func (p *Pairings) List() []Pending {
	p.mu.Lock()
	p.sweep(p.now())
	entries := p.list()
	p.mu.Unlock()
	out := make([]Pending, 0, len(entries))
	for _, e := range entries {
		v := e.Pending
		v.Known = p.reg.Get(v.DeviceID) != nil
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b Pending) int { return a.Since.Compare(b.Since) })
	return out
}

// Approve: the admin entered the code from the clock of station deviceID, its name and room; the
// station joins the registry (a known one with a new token), and the token goes to its stream. A
// wrong code counts: codeAttempts per request drop it, badCodesPerMinute per hub stop approvals
// for a minute.
func (p *Pairings) Approve(deviceID, code, name, room string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.sweep(now)
	if len(p.bad) >= badCodesPerMinute {
		return ErrTooManyCodes
	}
	e := p.pending[deviceID]
	if e == nil {
		return ErrNoPairing
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(e.code)) != 1 {
		p.bad = append(p.bad, now)
		if e.fails++; e.fails >= codeAttempts {
			delete(p.pending, deviceID)
			close(e.wait)
		}
		return ErrBadCode
	}
	token, err := p.reg.Pair(deviceID, name, room)
	if err != nil {
		return err // the name or room is not valid: the code stays valid
	}
	st := p.reg.Get(deviceID)
	delete(p.pending, deviceID)
	e.wait <- Grant{Token: token, Name: st.Name, Room: st.Room}
	return nil
}
