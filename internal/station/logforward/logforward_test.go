package logforward

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// fakeHub is a session: while there is no link, Send is an error; failN Sends in a row break the link.
type fakeHub struct {
	online bool
	failN  int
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

func teeLogger(sink *Sink) (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(NewTee(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}), sink)), &buf
}

func TestLogTeeForwardsOnlyWarnings(t *testing.T) {
	sink := NewSink("cheshired")
	log, buf := teeLogger(sink)
	log.Debug("quiet")
	log.Info("normal")
	log.Warn("session interrupted", "err", "GOAWAY")
	log.With("device", "X").Error("failure", "code", 7)

	lines := sink.take()
	if len(lines) != 2 {
		t.Fatalf("lines for the hub: %d", len(lines))
	}
	if lines[0].Level != "warn" || !strings.Contains(lines[0].Text, "session interrupted err=GOAWAY") {
		t.Fatalf("line: %+v", lines[0])
	}
	if lines[1].Level != "error" || !strings.Contains(lines[1].Text, "device=X") || !strings.Contains(lines[1].Text, "code=7") {
		t.Fatalf("line: %+v", lines[1])
	}
	if lines[0].Process != "cheshired" {
		t.Fatalf("process: %q", lines[0].Process)
	}
	// everything goes to disk, as before
	if !strings.Contains(buf.String(), "normal") {
		t.Fatalf("main log: %s", buf.String())
	}
}

// A disconnect: memory is bounded, and the hub learns that lines were lost.
func TestLogBacklogIsBounded(t *testing.T) {
	sink := NewSink("cheshired")
	log, _ := teeLogger(sink)
	for i := range logBacklog + 10 {
		log.Warn(fmt.Sprintf("line %d", i))
	}
	lines := sink.take()
	if len(lines) != logBacklog+1 {
		t.Fatalf("lines: %d", len(lines))
	}
	if !strings.Contains(lines[0].Text, "line 10") {
		t.Fatalf("head: %q", lines[0].Text)
	}
	if !strings.Contains(lines[logBacklog].Text, "log lines dropped while disconnected: 10") {
		t.Fatalf("tail: %q", lines[logBacklog].Text)
	}
	// the telemetry counter is cumulative: take does not reset it
	if sink.Dropped() != 10 {
		t.Fatalf("Dropped = %d", sink.Dropped())
	}
}

func TestLogFlushKeepsLinesWithoutHub(t *testing.T) {
	sink := NewSink("cheshired")
	log, _ := teeLogger(sink)
	log.Warn("disconnect")

	hub := &fakeHub{}
	sink.flush(hub)
	if len(sink.lines) != 1 {
		t.Fatalf("line lost without a link: %d", len(sink.lines))
	}
	// the link is up but the write fails: the line comes back
	hub.online, hub.failN = true, 1
	sink.flush(hub)
	if len(sink.lines) != 1 {
		t.Fatalf("line lost on a broken link: %d", len(sink.lines))
	}
	hub.online = true
	sink.flush(hub)
	if len(sink.lines) != 0 || len(hub.sent) != 1 {
		t.Fatalf("queue %d, sent %d", len(sink.lines), len(hub.sent))
	}
	logs, ok := hub.sent[0].Msg.(*stationv1.Uplink_Logs)
	if !ok || len(logs.Logs.Lines) != 1 {
		t.Fatalf("message: %T", hub.sent[0].Msg)
	}
}

func TestLogTeeRespectsEnabled(t *testing.T) {
	sink := NewSink("cheshired")
	h := NewTee(slog.NewTextHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: slog.LevelWarn}), sink)
	if h.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("Enabled disagrees with the main handler")
	}
}

// Groups qualify keys the same way as in the local log: attributes before WithGroup have no
// prefix, after it they do, nested groups are joined with a dot; an empty group name is not a group.
func TestLogTeeQualifiesGroups(t *testing.T) {
	sink := NewSink("cheshired")
	log, _ := teeLogger(sink)
	log.With("device", "X").WithGroup("asr").With("model", "rnnt").WithGroup("").WithGroup("chunk").
		Warn("slow", "ms", 120)

	lines := sink.take()
	if len(lines) != 1 {
		t.Fatalf("lines for the hub: %d", len(lines))
	}
	if want := "slow device=X asr.model=rnnt asr.chunk.ms=120"; lines[0].Text != want {
		t.Fatalf("line %q, wanted %q", lines[0].Text, want)
	}
}
