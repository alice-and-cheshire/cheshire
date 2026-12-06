package ipc

import (
	"bytes"
	"context"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

func TestRoundTripDeviceMessages(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audio.sock")
	srv, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	got := make(chan *devicev1.ToAudio, 4)
	go func() {
		conn, nc, err := srv.Accept()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = nc.Close() }()
		for {
			var msg devicev1.ToAudio
			if err := conn.ReadMessage(&msg); err != nil {
				return // io.EOF when the client closes
			}
			got <- &msg
		}
	}()

	cl, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()

	play := &stationv1.PlayStream{StreamId: 42, Channel: stationv1.Channel_CHANNEL_TTS}
	if err := cl.Send(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Play{Play: play}}); err != nil {
		t.Fatal(err)
	}
	frame := &devicev1.ToAudio_Frame{Frame: &stationv1.AudioFrame{StreamId: 42, Seq: 1, Data: []byte{1, 2, 3}}}
	if err := cl.Send(&devicev1.ToAudio{Msg: frame}); err != nil {
		t.Fatal(err)
	}

	recv := func() *devicev1.ToAudio {
		select {
		case m := <-got:
			return m
		case <-time.After(2 * time.Second):
			t.Fatal("message not delivered within 2 s")
			return nil
		}
	}
	if p, ok := recv().Msg.(*devicev1.ToAudio_Play); !ok || p.Play.StreamId != 42 {
		t.Fatal("play lost or corrupted")
	}
	if f, ok := recv().Msg.(*devicev1.ToAudio_Frame); !ok || f.Frame.Seq != 1 || !bytes.Equal(f.Frame.Data, []byte{1, 2, 3}) {
		t.Fatal("frame lost or corrupted")
	}
}

func TestFromAudioWake(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close() }()
	defer func() { _ = b.Close() }()
	ca, cb := NewConn(a), NewConn(b)
	wake := &devicev1.FromAudio{Msg: &devicev1.FromAudio_Wake{
		Wake: &stationv1.WakeDetected{TurnId: 9, StreamId: 5},
	}}
	go func() {
		if err := cb.WriteMessage(wake); err != nil {
			t.Error(err)
		}
	}()
	var in devicev1.FromAudio
	if err := ca.ReadMessage(&in); err != nil {
		t.Fatal(err)
	}
	if w, ok := in.Msg.(*devicev1.FromAudio_Wake); !ok || w.Wake.TurnId != 9 || w.Wake.StreamId != 5 {
		t.Fatalf("wake corrupted: %v", &in)
	}
}

func TestFramingGarbage(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close() }()
	defer func() { _ = b.Close() }()
	// overflowing varint
	go func() { _, _ = b.Write([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f}) }()
	ca := NewConn(a)
	var m devicev1.ToAudio
	if err := ca.ReadMessage(&m); err == nil {
		t.Fatal("garbage must give an error, not a silent success")
	}
}

func TestOversizeRejected(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close() }()
	defer func() { _ = b.Close() }()
	// net.Pipe is synchronous: the writer blocks until the reader takes the data.
	go func() { _, _ = io.Copy(io.Discard, b) }()
	ca := NewConn(a)
	// a small one passes
	if err := ca.WriteMessage(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Mute{
		Mute: &devicev1.Mute{Muted: true},
	}}); err != nil {
		t.Fatal(err)
	}
	// a frame with data above the limit is rejected
	big := make([]byte, MaxMessage+16)
	if err := ca.WriteMessage(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Frame{
		Frame: &stationv1.AudioFrame{Data: big},
	}}); err == nil {
		t.Fatal("oversize must be rejected on write")
	}
}

func TestEOFOnClose(t *testing.T) {
	a, b := net.Pipe()
	ca := NewConn(a)
	_ = b.Close()
	var m devicev1.ToAudio
	err := ca.ReadMessage(&m)
	if err == nil {
		t.Fatal("expected an error after close")
	}
	if err != io.EOF && !bytes.Contains([]byte(err.Error()), []byte("EOF")) {
		t.Logf("error after close: %v", err)
	}
}
