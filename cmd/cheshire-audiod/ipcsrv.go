// ipcsrv.go is the IPC server: accepts cheshired, parses ToAudio,
// sends FromAudio. One client at a time (design §4.4).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/output"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/logging"
	"github.com/alice-and-cheshire/cheshire/internal/station/ipc"
)

type socketServer struct {
	srv *ipc.Server
}

func newSocketServer(path string, log *slog.Logger) (*socketServer, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", dir, err)
		}
	}
	// an old socket from the previous audiod may be left over
	_ = os.Remove(path)
	srv, err := ipc.Listen(path)
	if err != nil {
		return nil, err
	}
	return &socketServer{srv: srv}, nil
}

func (s *socketServer) Close() error { return s.srv.Close() }

func (s *socketServer) accept(ctx context.Context) (*ipc.Conn, net.Conn, error) {
	type acc struct {
		c   *ipc.Conn
		nc  net.Conn
		err error
	}
	ch := make(chan acc, 1)
	go func() {
		conn, nc, err := s.srv.Accept()
		ch <- acc{conn, nc, err}
	}()
	select {
	case <-ctx.Done():
		go func() { _ = s.srv.Close() }() // do not leave the accept goroutine hanging
		return nil, nil, ctx.Err()
	case a := <-ch:
		return a.c, a.nc, a.err
	}
}

// serveClient is the life of one cheshired: the engine, the output, the message exchange.
func serveClient(ctx context.Context, srv *socketServer, log *slog.Logger, st *stats.Collector) error {
	conn, nc, err := srv.accept(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = nc.Close() }()

	eng, err := buildEngineParts(log, st)
	if err != nil {
		// the engine did not come up: report it and wait for the next client
		msg := &devicev1.FromAudio{Msg: &devicev1.FromAudio_Fault{Fault: &devicev1.Fault{
			Component: "engine", Error: err.Error(), Fatal: true}}}
		if werr := conn.WriteMessage(msg); werr != nil {
			log.Warn("failed to send fault", "err", werr)
		}
		return fmt.Errorf("engine: %w", err)
	}
	pb := eng.pb
	// Ready is the first message of every connection: what is attached and why not.
	eng.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_Ready{Ready: eng.ready}})
	// Volume goes right after Ready: audiod restores it from volume.json, and cheshired after
	// its own restart knows only what it was told. Without this it sent 0 to the hub in
	// every telemetry report until the volume was changed (2026-11-29: the UI showed 0 for everyone).
	eng.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_VolumeChanged{VolumeChanged: &stationv1.VolumeChanged{
		Level: pb.Volume(),
	}}})
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// self-healing: the tick counter is written in playback.run, the watchdog sees a hang
	lastTick := &atomic.Int64{}
	pb.SetTickCounter(lastTick)
	go pb.Run(runCtx)
	go writeWatchdog(runCtx, log, pb, lastTick)
	eng.ring.start(runCtx)
	// runDone signals the audio thread to stop: reading the microphones lives on its own thread,
	// the engine waits for a chunk from the ring and wakes right after cancel.
	runDone := make(chan struct{})
	go func() { defer close(runDone); eng.run(runCtx) }()
	// SIGTERM cancels ctx, but the read below waits for cheshired and does not wake by itself: without
	// closing the socket audiod hung after the signal until SIGKILL finished it
	// (Midi, 2026-11-29: over a minute, the launcher and the update waited).
	go func() {
		<-runCtx.Done()
		if ctx.Err() != nil {
			log.Info("signal received, closing the IPC connection")
		}
		_ = nc.Close()
	}()

	// writer: FromAudio of the engine and the output → cheshired
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		for {
			select {
			case <-runCtx.Done():
				return
			case m, ok := <-eng.out:
				if !ok {
					return
				}
				if err := conn.WriteMessage(m); err != nil {
					log.Warn("ipc write", "err", err)
					cancel()
					return
				}
			}
		}
	}()

	var to devicev1.ToAudio
	for {
		if err := conn.ReadMessage(&to); err != nil {
			// Stop sequence: writer → audio thread. CAPTURE IS NOT
			// CLOSED EXPLICITLY: snd_pcm_close on a live stream shuts down the amlogic
			// PDM block (Midi, 2026-10-25: after a graceful restart during
			// an update the microphones went silent until a kernel reboot, mic_rms=0).
			// The leaked handle heals itself: the next engine build gets
			// EBUSY → audiod exits (see run) → the launcher restarts it,
			// and the kernel closes the PCM when the process dies.
			cancel()
			<-writeDone
			select {
			case <-runDone:
			case <-time.After(2 * time.Second):
				log.Warn("audio thread did not stop within 2s")
			}
			return fmt.Errorf("ipc read: %w", err)
		}
		dispatch(&to, eng.engine, pb)
		to.Reset()
	}
}

func dispatch(m *devicev1.ToAudio, e *engine, p *output.Player) {
	if e.log.Enabled(context.Background(), logging.LevelTrace) {
		var size int
		if f, ok := m.Msg.(*devicev1.ToAudio_Frame); ok {
			size = len(f.Frame.Data)
		}
		e.log.Log(context.Background(), logging.LevelTrace, "ipc: ToAudio", "kind", fmt.Sprintf("%T", m.Msg), "bytes", size)
	}
	switch msg := m.Msg.(type) {
	case *devicev1.ToAudio_Config:
		e.applyConfig(msg.Config)
	case *devicev1.ToAudio_Play:
		if err := p.Add(msg.Play); err != nil {
			e.log.Warn("play", "err", err)
		}
	case *devicev1.ToAudio_Frame:
		if err := p.Frame(msg.Frame); err != nil {
			e.log.Debug("frame", "err", err)
		}
	case *devicev1.ToAudio_Stop:
		p.Stop(msg.Stop)
	case *devicev1.ToAudio_Listen:
		e.StartListening(msg.Listen.Reason, msg.Listen.TurnId, msg.Listen.StreamId, msg.Listen.WindowMs)
	case *devicev1.ToAudio_StopListening:
		e.StopListening(msg.StopListening.TurnId, msg.StopListening.Reason)
	case *devicev1.ToAudio_Mute:
		e.SetMute(msg.Mute.Muted)
	case *devicev1.ToAudio_Volume:
		if msg.Volume.Delta != 0 {
			p.VolStep(int(msg.Volume.Delta))
		} else {
			p.SetVolume(msg.Volume.Level)
		}
	}
}

func waitBackoff(attempt int) time.Duration {
	d := time.Duration(attempt+1) * time.Second
	if d > 5*time.Second {
		d = 5 * time.Second
	}
	return d
}
