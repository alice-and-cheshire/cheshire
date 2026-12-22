// pipeline.go is the audio thread: one tick = one VQE chunk (32 ms on cucumber,
// 16 ms on yandexmini; its length may differ from the ALSA period, see
// Capture.Read). The goroutine is locked to an OS thread: VQE/the spotter have internal caches, and
// a GC pause shorter than a period is smoothed out by the capture ring (design §10).
package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/dsp"
	"github.com/alice-and-cheshire/cheshire/internal/audio/vad"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// tickBuffers is the audio thread's memory between ticks: not a single allocation per tick,
// the garbage collector is the audio thread's main enemy on armv7 (design §10).
type tickBuffers struct {
	raw       []int16
	mics, spk []float32
	feed      []int16
	outs      [][]float32
	// running averages of the channels for the DC block (zero = mid-scale; converges in ~0.1 s)
	dcM, dcS []float64
	out      vqeOutputs
	chunks   int
}

func (e *engine) newTickBuffers() *tickBuffers {
	feedChN := max(len(e.spotterFeed), 3) // a buffer for both the stock triple and experiments
	return &tickBuffers{
		raw:  make([]int16, e.chunk*e.capChans),
		mics: make([]float32, e.chunk*e.micsN),
		spk:  make([]float32, e.chunk*e.spkN),
		feed: make([]int16, 512*feedChN), // feed channels × 512 samples @16 kHz
		outs: make([][]float32, len(e.spotterFeed)),
		dcM:  make([]float64, e.micsN),
		dcS:  make([]float64, e.spkN),
	}
}

// run is the audio thread, until ctx is done.
func (e *engine) run(ctx context.Context) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if e.asr != nil {
		go e.asr.run(ctx)
	}
	if e.vp != nil {
		go e.vp.run(ctx)
	}
	if e.us != nil {
		go e.us.run(ctx)
	}
	b := e.newTickBuffers()
	e.diag.start = time.Now()
	for ctx.Err() == nil {
		if err := e.cap.Read(b.raw); err != nil {
			if ctx.Err() != nil {
				return
			}
			e.applyControl() // commands do not wait for the microphones to be fixed
			e.captureFailed(ctx, err)
			continue
		}
		e.captureFails = 0
		b.chunks++
		e.applyControl()
		// There is no per-period log line even at trace: 31 lines a second from the audio thread is
		// 220 MB a day on eMMC and file writes in the middle of real time.
		if b.chunks <= captureTransientChks {
			continue
		}
		e.tick(b)
	}
}

// tick is one tick: the steps in order, each its own function.
func (e *engine) tick(b *tickBuffers) {
	start := time.Now()
	e.beginTick()
	e.prepareInput(b)
	e.us.push(b.mics)
	if b.chunks%e.diagEvery == 0 {
		e.diagnose(b, start)
	}
	if err := e.vqe.Process(b.mics, b.spk); err != nil {
		e.fault("vqe", err, false)
		return
	}
	b.out.reset(e.vqe)
	pm0, mixed, ok := e.readOutputs(b)
	if !ok {
		return
	}
	e.diag.vqe.Add(time.Since(start))
	speech := e.speechChannel(b, pm0)
	uplink := e.beamUplink(b, e.nrUplink(b, speech))
	if !e.muted {
		e.feedCommandModel(speech)
		e.feedWakeSpotter(b)
		e.feedSelfWakeGuard(b)
	}
	e.drainWakeSpotter()
	e.resolvePendingWake()
	e.settleWakeMiss(b)
	// extra models use the same VQE frame of this tick
	e.feedIntonationModels(pm0, mixed, speech)
	e.feedModelVAD(speech)
	e.speechStep(speech, uplink)
	if e.dump != nil {
		if uplink == nil {
			uplink = speech
		}
		e.dump.tick(e, b, uplink)
	}
	took := time.Since(start)
	e.diag.tick.Add(took)
	if e.nr != nil && e.nr.armed {
		e.nr.ticks.Add(took)
	}
}

// beginTick: what plays (once per tick) and ducking music for the duration of a turn:
// the microphone and STT hear speech over the track (AEC does not cut it out completely, 2026-10-27).
func (e *engine) beginTick() {
	e.woke = false
	e.sound.any, e.sound.tts = e.playing.Sounding()
	e.sound.alert = false
	if a, ok := e.playing.(alertFace); ok {
		e.sound.alert = a.Alerting()
	}
	if listening := e.turn != nil; listening != e.listening {
		e.listening = listening
		e.playing.SetListening(listening)
	}
	e.nrBeginTick()
}

// prepareInput turns capture channels into VQE inputs. DC block: the Mini's PDM microphones
// have a small offset (±5×10⁶). The offset of ~14% of the scale that made the block
// appear on 2026-10-25 came from stream restarts after overruns: without them it is gone
// (docs/mini-port.md). A one-pole EMA: subtract the running average, cutoff ~10 Hz.
func (e *engine) prepareInput(b *tickBuffers) {
	dsp.Deinterleave(b.raw, b.mics, b.spk, e.micsN, e.spkN, e.capChans)
	dsp.DCBlock(b.mics, b.dcM)
	dsp.DCBlock(b.spk, b.dcS)
}

// readOutputs reads the required VQE outputs (pm0, pm3, mixed) and the AEC probe.
func (e *engine) readOutputs(b *tickBuffers) (pm0, mixed []float32, ok bool) {
	c10, err10 := b.out.get(yevil.OutputProcessedMic, 0)
	c13, err13 := b.out.get(yevil.OutputProcessedMic, 3)
	cX, errX := b.out.get(yevil.OutputMixed, 0)
	if err10 != nil || err13 != nil || errX != nil {
		e.fault("vqe", fmt.Errorf("outputs: %v %v %v", err10, err13, errX), false)
		return nil, nil, false
	}
	e.diag.outRMS = [3]float64{dsp.RMS16(c10), dsp.RMS16(c13), dsp.RMS16(cX)}
	return c10, cX, true
}

// speechChannel is the speech channel: STT, the command model and VAD listen to it.
// AEC-cleaned speech: music is cut out of the feed, whisper hears speech under the track
// (aec0 probe: 1 with music, speech is a peak, 2026-10-27). Without the channel, as before,
// ProcessedMic. THE CHANNEL IS QUIET (speech 7-30 RMS versus 40-180 for ProcessedMic):
// raise it ×5 to the old scale, otherwise VAD (VADMin=25) lost quiet speech
// mid-phrase. The gain goes into a copy: the VQE buffer belongs to the library,
// in-place it poisoned the channel (2026-10-27).
func (e *engine) speechChannel(b *tickBuffers, pm0 []float32) []float32 {
	aec, err := b.out.get(yevil.OutputAECSpeech, 0)
	if err != nil {
		e.diag.aecRMS = -1 // the channel is not available on this platform
		return pm0
	}
	e.diag.aecRMS = int(dsp.RMS16(aec))
	if len(aec) == 0 {
		return pm0
	}
	const aecGain = 5.0
	e.aecScaled = dsp.Gain(e.aecScaled, aec, aecGain)
	return e.aecScaled
}

// feedWakeSpotter builds the feed of «Алиса» and the extra wake words. Under music and under our own
// answer the spotter listens if there is a watchdog of our own sound (self_wake.go): AEC does not cut
// the speaker's sound out of the feed completely, and the watchdog rejects «Алиса» from the loudspeaker.
func (e *engine) feedWakeSpotter(b *tickBuffers) {
	// We listen during our own answer only if there is a watchdog: it filters out «Алиса» from the loudspeaker. Without it
	// (a Mini without a reference, the watchdog off) the spotter is deaf during speech, as before.
	if e.sound.tts && !e.guarding() {
		return
	}
	for i, fc := range e.spotterFeed {
		d, err := b.out.get(fc.t, fc.idx)
		if err != nil {
			e.fault("vqe", fmt.Errorf("feed: %v", err), false)
			return
		}
		b.outs[i] = d
	}
	pcm, ok := dsp.Interleave(b.outs, b.feed)
	if !ok {
		// an empty feed channel or channels of different length: the spotter is deaf, and we need to know
		e.fault("spotter feed", fmt.Errorf("spotter feed not assembled: channels %v, lengths %v", e.spotterFeed, lengths(b.outs)), false)
		return
	}
	t := time.Now()
	consumed, err := e.sp.Submit(pcm)
	if err != nil {
		e.fault("spotter", err, false)
	}
	e.diag.spot.Add(time.Since(t))
	// rc=0 means the spotter's internal queue is full and the chunk is lost. If ALL
	// chunks go this way, the model is deaf (wrong submit size/pace).
	e.stats.SpotterFed(!consumed)
	e.feedWakeExtras(pcm)
}

func lengths(outs [][]float32) []int {
	n := make([]int, len(outs))
	for i, o := range outs {
		n[i] = len(o)
	}
	return n
}

// drainWakeSpotter reads the events of «Алиса»: a confirmation opens a turn (NPU on the Midi,
// the first stage on the Mini).
func (e *engine) drainWakeSpotter() {
	if err := drainSpotter(e.sp, func(ev yevil.Event) bool {
		if ev.IsConfirmedActivation() && !e.muted {
			e.log.Debug("wake event", "event", ev.String())
			e.noteWakeConfirmed()
			// the score right after confirmation, before the next Submit: the library keeps
			// the features only for the last detection.
			e.wakeHeard("alisa", e.wakeCAScore())
			return true
		}
		e.countSubhit("alisa", ev)
		e.noteWakeStage(ev)
		e.log.Debug("spotter event", "event", ev.String())
		return false
	}); err != nil {
		e.fault("spotter", err, false)
	}
}

// countSubhit counts a first stage without confirmation: a subhit or a verifier refusal.
func (e *engine) countSubhit(word string, ev yevil.Event) {
	if ev == yevil.EventSubhit || ev == yevil.EventRejectionNPU {
		e.stats.WakeSubhit(word)
	}
}

// speechStep: outside a turn frames accumulate in the preroll and refine the noise floor, within a turn
// frames go upstream and to VAD. uplink is the upstream audio after the noise reducer; nil means the speech channel itself.
func (e *engine) speechStep(speech, uplink []float32) {
	if len(speech) == 0 {
		return
	}
	if e.turn != nil && !e.muted {
		floor, v, err := e.turn.PeriodUplink(speech, uplink, e.noiseFloor, e.clock(), e.enc)
		e.noiseFloor = floor
		if err != nil {
			e.fault("opus", err, false)
		}
		if v.End {
			e.endTurn(v.Reason, v.Detector)
		}
		return
	}
	// The period's RMS goes with the frames: the turn arms on speech in the preroll, the hub
	// gets its RMS.
	rms := dsp.RMS16(speech)
	// The preroll uses the same channel as the turn: «Алиса» and the command sound the same on the hub.
	src := speech
	if uplink != nil {
		src = uplink
	}
	frames, err := e.idleCutter.Push(src, nil, e.enc)
	if err != nil {
		e.fault("opus", err, false)
	}
	for _, f := range frames {
		e.preroll.Push(f, uint32(rms))
	}
	if e.keepPCM() {
		e.pushPrerollPCM(speech)
	}
	e.noiseFloor = vad.NextFloor(e.noiseFloor, rms, time.Duration(len(speech))*time.Second/16000)
}

// How long to tolerate failed microphone reads. Read heals xruns by itself (snd_pcm_recover);
// an error that gets here comes back immediately and again, and without a pause the loop would spin the core,
// flooding the queue with failures. After ~5 s the process exits: the launcher brings up a new one, the kernel
// closes the PCM when the process dies (closing it by hand shuts down the PDM, hardware.md).
const (
	captureRetryPause = 50 * time.Millisecond
	captureMaxFails   = 100
)

// captureFailed is one failed read: a failure to the hub once per series, a pause, an exit
// on a long series.
func (e *engine) captureFailed(ctx context.Context, err error) {
	e.captureFails++
	if e.captureFails == 1 {
		e.fault("alsa", err, false)
		e.log.Warn("capture: read failed", "err", err)
	}
	if e.captureFails >= captureMaxFails {
		e.fault("alsa", fmt.Errorf("capture did not recover: %w", err), true)
		e.log.Error("capture did not recover, restarting process", "err", err)
		if e.exitFn != nil {
			e.exitFn()
			return
		}
		os.Exit(1)
	}
	pause := e.captureRetry
	if pause <= 0 {
		pause = captureRetryPause
	}
	select {
	case <-ctx.Done():
	case <-time.After(pause):
	}
}

// pushPrerollPCM keeps the ring of PCM of the last PrerollMs between turns (16 kHz).
func (e *engine) pushPrerollPCM(speech []float32) {
	e.prerollPCM.push(speech, e.cfg.PrerollMs*16)
}

// takePrerollPCM hands the ring to a turn and starts a new one.
func (e *engine) takePrerollPCM() []int16 {
	return e.prerollPCM.take()
}
