// Package logforward sends WARN and above to the hub over the same stream (design §4.3). On
// the speaker logs live for hours, rotation overwrites them, and they can only be seen over ssh; on
// the hub they sit in one `kubectl logs` next to the turn they belong to.
package logforward

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// logBacklog is the number of lines in the queue: a disconnect must not eat memory and must not
	// flood the hub with memories.
	logBacklog = 64
	// logFlushEvery is how often to send: logs must not compete with audio.
	logFlushEvery = 5 * time.Second
	logMaxText    = 400
)

// Sender is what the lines go to the hub through (session.Client).
type Sender interface {
	Send(*stationv1.Uplink) error
	Connected() bool
}

// Sink collects lines for the hub.
type Sink struct {
	process string

	mu      sync.Mutex
	lines   []*stationv1.LogLine
	dropped int // pushed out since the last send: the hub learns about it from a line
	// total is the number pushed out since start: the logs_dropped telemetry counter.
	total atomic.Uint64
}

// NewSink returns a line queue of process process (the name is shown on the hub).
func NewSink(process string) *Sink { return &Sink{process: process} }

// Dropped is how many lines since start were pushed out before reaching the hub.
func (s *Sink) Dropped() uint64 { return s.total.Load() }

// add makes a line from record r: attrs already carry the prefixes of their groups (Tee.WithAttrs), the attributes
// of the record itself get the prefix of the open groups.
func (s *Sink) add(r slog.Record, attrs []slog.Attr, prefix string) {
	var b strings.Builder
	b.WriteString(r.Message)
	for _, a := range attrs {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
	}
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s%s=%v", prefix, a.Key, a.Value)
		return true
	})
	text := b.String()
	if runes := []rune(text); len(runes) > logMaxText {
		text = string(runes[:logMaxText]) + "…"
	}
	level := "warn"
	if r.Level >= slog.LevelError {
		level = "error"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lines) >= logBacklog {
		s.lines = s.lines[1:]
		s.dropped++
		s.total.Add(1)
	}
	s.lines = append(s.lines, &stationv1.LogLine{
		At: timestamppb.New(r.Time), Process: s.process, Level: level, Text: text,
	})
}

// take takes what has been collected; if lines were pushed out, the hub learns about it.
func (s *Sink) take() []*stationv1.LogLine {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := s.lines
	s.lines = nil
	if s.dropped > 0 {
		lines = append(lines, &stationv1.LogLine{
			At: timestamppb.Now(), Process: s.process, Level: "warn",
			Text: fmt.Sprintf("log lines dropped while disconnected: %d", s.dropped),
		})
		s.dropped = 0
	}
	return lines
}

// putBack returns what was not sent to the front, without exceeding the queue.
func (s *Sink) putBack(lines []*stationv1.LogLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(lines, s.lines...)
	if over := len(s.lines) - logBacklog; over > 0 {
		s.lines = s.lines[over:]
		s.dropped += over
		s.total.Add(uint64(over))
	}
}

// Run sends what has been collected while there is a link. It does not log by itself: a write error must not
// produce a new line to send. up is the current session or nil.
func (s *Sink) Run(ctx context.Context, up func() Sender) {
	t := time.NewTicker(logFlushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.flush(up())
	}
}

func (s *Sink) flush(sender Sender) {
	if sender == nil || !sender.Connected() {
		return
	}
	lines := s.take()
	if len(lines) == 0 {
		return
	}
	err := sender.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Logs{Logs: &stationv1.LogBatch{Lines: lines}}})
	if err != nil {
		s.putBack(lines)
	}
}

// Tee is an slog handler: everything goes to the main one as before, WARN and above to the queue as well.
// Keys in the queue are qualified by groups, as with the text handler: "asr.model".
type Tee struct {
	slog.Handler
	sink   *Sink
	attrs  []slog.Attr // with the prefixes of the groups open at the time of With
	prefix string      // open groups: "asr.chunk."
}

// NewTee: next writes as before, sink gets a copy of the warnings.
func NewTee(next slog.Handler, sink *Sink) *Tee {
	return &Tee{Handler: next, sink: sink}
}

func (t *Tee) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn {
		t.sink.add(r, t.attrs, t.prefix)
	}
	return t.Handler.Handle(ctx, r)
}

func (t *Tee) WithAttrs(attrs []slog.Attr) slog.Handler {
	own := t.attrs[:len(t.attrs):len(t.attrs)]
	for _, a := range attrs {
		a.Key = t.prefix + a.Key
		own = append(own, a)
	}
	return &Tee{Handler: t.Handler.WithAttrs(attrs), sink: t.sink, attrs: own, prefix: t.prefix}
}

// WithGroup with an empty name is not a group (the slog.Handler contract).
func (t *Tee) WithGroup(name string) slog.Handler {
	if name == "" {
		return t
	}
	return &Tee{Handler: t.Handler.WithGroup(name), sink: t.sink, attrs: t.attrs, prefix: t.prefix + name + "."}
}
