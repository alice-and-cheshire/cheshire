package main

import (
	"errors"
	"sync"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// fakeHub is a hub session: while there is no link, Send is an error.
type fakeHub struct {
	mu        sync.Mutex
	online    bool
	sent      []*stationv1.Uplink
	telemetry []*stationv1.Telemetry
}

func (f *fakeHub) Connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.online
}

func (f *fakeHub) setOnline(v bool) {
	f.mu.Lock()
	f.online = v
	f.mu.Unlock()
}

func (f *fakeHub) Send(m *stationv1.Uplink) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.online {
		return errors.New("no stream")
	}
	f.sent = append(f.sent, m)
	return nil
}

func (f *fakeHub) Telemetry(t *stationv1.Telemetry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.online {
		return errors.New("no stream")
	}
	f.telemetry = append(f.telemetry, t)
	return nil
}

func (f *fakeHub) NextCommandID() uint64 { return 1 }

// events returns the sent events in order.
func (f *fakeHub) events() []*stationv1.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*stationv1.Event
	for _, m := range f.sent {
		if ev := m.GetEvent(); ev != nil {
			out = append(out, ev)
		}
	}
	return out
}

// results returns the command results.
func (f *fakeHub) results() []*stationv1.CommandResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*stationv1.CommandResult
	for _, m := range f.sent {
		if r := m.GetResult(); r != nil {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeHub) snapshot() []*stationv1.Uplink {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*stationv1.Uplink(nil), f.sent...)
}

// fakeAudio is audiod without a socket: remembers commands, Play answers with playErr.
type fakeAudio struct {
	mu        sync.Mutex
	offline   bool
	playErr   error
	plays     []*stationv1.PlayStream
	stops     []*stationv1.StopStream
	listens   []fakeListen
	mutes     []bool
	volumes   []uint32
	deltas    []int32
	configs   int
	frames    int
	lastEnded bool // the last frame had Last set
	stopListn []uint32
}

type fakeListen struct {
	turn, stream uint32
	reason       stationv1.ListenReason
	windowMs     uint32
}

func (f *fakeAudio) Play(p *stationv1.PlayStream) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.playErr != nil {
		return f.playErr
	}
	f.plays = append(f.plays, p)
	return nil
}

func (f *fakeAudio) Frame(fr *stationv1.AudioFrame) {
	f.mu.Lock()
	f.frames++
	f.lastEnded = fr.GetLast()
	f.mu.Unlock()
}
func (f *fakeAudio) Stop(s *stationv1.StopStream) {
	f.mu.Lock()
	f.stops = append(f.stops, s)
	f.mu.Unlock()
}
func (f *fakeAudio) Listen(turn, stream uint32, reason stationv1.ListenReason, windowMs uint32) {
	f.mu.Lock()
	f.listens = append(f.listens, fakeListen{turn, stream, reason, windowMs})
	f.mu.Unlock()
}
func (f *fakeAudio) StopListening(turn uint32, _ stationv1.EndReason) {
	f.mu.Lock()
	f.stopListn = append(f.stopListn, turn)
	f.mu.Unlock()
}
func (f *fakeAudio) SetVolume(l uint32) { f.mu.Lock(); f.volumes = append(f.volumes, l); f.mu.Unlock() }
func (f *fakeAudio) VolumeDelta(d int32) {
	f.mu.Lock()
	f.deltas = append(f.deltas, d)
	f.mu.Unlock()
}
func (f *fakeAudio) SetMute(m bool) { f.mu.Lock(); f.mutes = append(f.mutes, m); f.mu.Unlock() }
func (f *fakeAudio) Configure(*stationv1.StationConfig) {
	f.mu.Lock()
	f.configs++
	f.mu.Unlock()
}
func (f *fakeAudio) Connected() bool { f.mu.Lock(); defer f.mu.Unlock(); return !f.offline }
