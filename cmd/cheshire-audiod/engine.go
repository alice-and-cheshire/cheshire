// engine.go: the audio pipeline: capture → VQE → spotters → utterance turn → IPC.
//
// State ownership: everything about the turn (the current turn, mute, preroll,
// the noise floor, turn parameters, the ID counter) belongs to the audio thread. Commands from
// cheshired (Listen, StopListening, Mute, Config) come from the IPC thread and do not
// touch this state themselves; they are put into the control queue and executed at the
// start of the next tick. A turn used to be closed right from the IPC thread while
// the audio thread wrote frames into it: a race on seq/frames and frames after Last.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/heal"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
	"github.com/alice-and-cheshire/cheshire/internal/logging"
)

const (
	captureTransientChks = 2                        // hardware.md: the first ~0.5 s after opening is garbage
	speechChType         = yevil.OutputProcessedMic // the ASR channel: t1/0 (16 kHz)
	// defaultPeriod is the Midi tick (cucumber: 3072 frames @ 96 kHz); the Mini's is 16 ms.
	defaultPeriod = 32 * time.Millisecond
	// diagTarget is the diagnostics and telemetry window.
	diagTarget = 10 * time.Second
	// outQueue is the queue to cheshired: speech frames, events, failures.
	outQueue = 128
)

// feedChan is one channel of the spotter feed: a VQE output (type, index).
type feedChan struct {
	t   yevil.OutputChannelType
	idx int
}

// stockFeed is the Midi's stock layout: [PM0, PM3, Mixed] for channels {0,3,4}.
var stockFeed = []feedChan{{yevil.OutputProcessedMic, 0}, {yevil.OutputProcessedMic, 3}, {yevil.OutputMixed, 0}}

// engineModels are the optional Alice models; nil means the model is not on the platform
// or is turned off (see models.go).
type engineModels struct {
	// stopword is the command spotter (barge-in and the remote); nil means the speaker is deaf
	// during its own speech.
	stopword spotterFace
	// contextCommands are the phoneme models per playback state; contextWords are their
	// phrase_id → word maps (models.ContextWordsFile).
	contextCommands map[string]spotterFace
	contextWords    map[string]map[int]string
	wakeExtras      []wakeModel
	// vad is the neural end-of-phrase model; nil means RMS VAD only.
	vad spotterFace
	// uplinkBeam, beamBuf: the channel to the hub in silence (uplink.go).
	uplinkBeam bool
	beamBuf    []float32
	// dump records turns per channel (turndump.go); nil means off.
	dump *turnDump
	// vadHangover and vadEndAt: the delayed end of phrase of the neural VAD (vad_model.go).
	vadHangover time.Duration
	vadEndAt    time.Time
	// intonation/interruption: endpointing on the NPU and interrupting the answer.
	intonation, interruption spotterFace
	// rnnt is the local ASR; nil means plain Whisper on the hub.
	rnnt rnntFace
	// voiceprint is the ECAPA voiceprint of an utterance; nil means SpeechEnded without it.
	voiceprint voiceprintFace
	// traits is sex and age from the voiceprint; nil means SpeechEnded without them.
	traits traitsFace
}

// engineOptions is everything the engine is built from.
type engineOptions struct {
	Log     *slog.Logger
	Capture captureFace
	VQE     vqeFace
	Spotter spotterFace // «Алиса»
	Encoder encodeFace
	Playing playingFace
	Stopper stopFace
	Volume  volFace
	// CmdWords is words.txt of the command model: phrase ID → word. nil means degrading
	// to a plain stop word.
	CmdWords map[int]string
	Models   engineModels
	// Chunk is frames per channel per VQE Process (cucumber 3072, yandexmini
	// 768); MicsN/SpkN are the microphones and the reference from the VQE preset (4/4 and 4/2);
	// CapChans is the capture channels: 0..MicsN-1 are microphones, the LAST SpkN are
	// the reference, the middle is ignored.
	Chunk, MicsN, SpkN, CapChans int
	// SpotterFeed is which VQE outputs to interleave into the spotter feed and in what order:
	// Midi [PM0, PM3, Mixed] for channels {0,3,4}; Mini 1 [PM0, Mixed]
	// for {0,4}. Empty means the Midi stock layout.
	SpotterFeed []feedChan
	// Period is the tick length (the diagnostics window is ~10 s on any platform).
	Period time.Duration
	// HealReopen heals deafness by reopening the PCM instead of a restart.
	HealReopen bool
	// CommandContext forces the context of the command model (test/UI).
	CommandContext string
	// RNNTTimeout is how long to wait for local ASR before Whisper; 0 means rnntTimeout.
	RNNTTimeout time.Duration
	// VADHangover is how much silence confirms the neural VAD's end of phrase; 0 means right away.
	VADHangover time.Duration
	// TurnDumpDir, TurnDumpMax: recording turns per channel (CHESHIRE_TURN_DUMP_DIR/_MAX).
	TurnDumpDir string
	TurnDumpMax int
	// VoiceprintTimeout is how long to wait for the voiceprint; 0 means voiceprintTimeout.
	VoiceprintTimeout time.Duration
	// VoiceprintMaxSpeech is how much speech goes into the voiceprint; 0 means voiceprintMaxSpeech.
	VoiceprintMaxSpeech time.Duration
	// CAScore: read the counter-activation score on a confirmed «Алиса» (WakeDetected.ca_score).
	CAScore bool
	// SelfWake is the watchdog of our own sound: an «Алиса» spotter on the reference; nil means none.
	SelfWake spotterFace
	// SelfWakeLoopback is the VQE reference channel for the watchdog (audiodConfig.SelfWakeLoopback).
	SelfWakeLoopback int
	// NoiseReducer is the VQE neural noise reducer on the turn's audio (CHESHIRE_NR); off/"" means none.
	NoiseReducer nrMode
	// UplinkBeam: in silence the hub gets the pm3 array beam (uplink.go).
	UplinkBeam bool
	// Ultrasound is the ultrasound meter on the raw capture; nil means no telemetry.
	Ultrasound usFace
	Stats      *stats.Collector
}

type engine struct {
	log *slog.Logger

	cap     captureFace
	vqe     vqeFace
	sp      spotterFace
	enc     encodeFace
	playing playingFace
	stopper stopFace
	vol     volFace
	stats   *stats.Collector
	engineModels
	cmdWords       map[int]string
	commandContext string
	asr            *asrWorker
	vp             *voiceprintWorker
	caScore        bool
	caFailures     int // score errors in a row (caMaxFailures)
	selfWake       *selfWakeGuard
	nr             *noiseReducer
	us             *ultrasoundTap
	period         time.Duration

	chunk, micsN, spkN, capChans int
	spotterFeed                  []feedChan
	diagEvery                    int

	out    chan *devicev1.FromAudio
	ctrl   controlQueue
	faults faultLimiter
	// emitLogAt is when we last complained to the log about a full queue
	// (unix ns; emit is called from several threads).
	emitLogAt atomic.Int64

	// --- audio thread state ---
	cfg     turn.Config
	turn    *turn.Turn
	muted   bool
	preroll turn.Preroll
	// prerollPCM is the same last PrerollMs, but as PCM: the wake word for the voiceprint.
	prerollPCM pcmRing
	idleCutter turn.Cutter
	// noiseFloor is the VAD noise floor (int16 units): between turns the preroll
	// refines it, and a turn starts from it.
	noiseFloor float64
	// wakeSeq holds the IDs of wake word turns and uplink streams (see nextWakeID).
	wakeSeq uint32
	// woke means a wake word turn was already opened in this tick: a second word in the same tick
	// would push it out.
	woke bool
	// sound is what plays in this tick (one sample from the mixer per tick); alert is the speaker's
	// ring (the ALERT channel): during it the stop word turns the ring off.
	sound struct{ any, tts, alert bool }
	// wakeMiss: «Алиса» attempts under music that opened no turn (wake_miss.go)
	wakeMiss wakeMissMonitor
	// listening is the previous value of "turn active" (SetListening on a change).
	listening bool
	// model feed buffers: no allocations on the audio thread
	aecScaled                                        []float32
	stopFeed, vadFeed, intonationFeed, interruptFeed []int16
	// command model probe: the speech peak under our own answer
	ttsPeak        float64
	ttsPeakPeriods int
	diag           diagWindow
	lastMicHealth  []float32
	// captureFails is the number of failed capture reads in a row; captureRetry is the pause
	// between them, 0 means captureRetryPause (tests speed it up).
	captureFails int
	captureRetry time.Duration
	// healMon is the deafness probe (internal/audio/heal); healLim limits the
	// healing rate; exitFn is the exit point for tests (by default a planned
	// process restart); healReopen heals by reopening the PCM in-process
	// (CHESHIRE_HEAL_MODE=reopen).
	healMon    heal.Monitor
	healLim    *heal.Limiter
	exitFn     func()
	healReopen bool
	// now is the clock (synthetic in tests, step = period).
	now func() time.Time
}

func newEngine(o engineOptions) *engine {
	cfg := turn.DefaultConfig()
	if len(o.SpotterFeed) == 0 {
		o.SpotterFeed = stockFeed
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Period <= 0 {
		o.Period = defaultPeriod
	}
	e := &engine{
		log:            o.Log,
		cfg:            cfg,
		cap:            o.Capture,
		vqe:            o.VQE,
		sp:             o.Spotter,
		enc:            o.Encoder,
		playing:        o.Playing,
		stopper:        o.Stopper,
		vol:            o.Volume,
		stats:          o.Stats,
		engineModels:   o.Models,
		cmdWords:       o.CmdWords,
		commandContext: o.CommandContext,
		healReopen:     o.HealReopen,
		chunk:          o.Chunk,
		micsN:          o.MicsN,
		spkN:           o.SpkN,
		capChans:       o.CapChans,
		spotterFeed:    o.SpotterFeed,
		diagEvery:      stats.Window(o.Period, diagTarget),
		healMon:        heal.Monitor{MicsN: o.MicsN, SpkN: o.SpkN},
		noiseFloor:     200, // starting noise floor (int16 units), the preroll refines it
		out:            make(chan *devicev1.FromAudio, outQueue),
		preroll:        turn.NewPreroll(cfg.PrerollMs),
		now:            time.Now,
	}
	e.caScore = o.CAScore
	e.period = o.Period
	e.nr = newNoiseReducer(o.NoiseReducer, o.VQE)
	e.uplinkBeam = o.UplinkBeam
	if o.Ultrasound != nil {
		e.us = newUltrasoundTap(o.Ultrasound, o.MicsN, o.Chunk*o.MicsN, o.Period, o.Log)
	}
	if o.SelfWake != nil {
		e.selfWake = newSelfWakeGuard(o.SelfWake, len(o.SpotterFeed), o.SelfWakeLoopback)
	}
	e.vadHangover = o.VADHangover
	e.dump = newTurnDump(o.TurnDumpDir, o.TurnDumpMax)
	if o.Models.rnnt != nil {
		e.asr = newASRWorker(o.Models.rnnt, o.RNNTTimeout, e.stats, e.log)
	}
	if o.Models.voiceprint != nil {
		e.vp = newVoiceprintWorker(o.Models.voiceprint, o.Models.traits, o.VoiceprintTimeout, o.VoiceprintMaxSpeech, e.stats, e.log)
	}
	return e
}

// keepPCM reports whether to keep the turn's PCM: local ASR and the voiceprint need it.
func (e *engine) keepPCM() bool { return e.asr != nil || e.vp != nil }

// clock is the engine's clock; the zero engine of tests uses the real one.
func (e *engine) clock() time.Time {
	if e.now == nil {
		return time.Now()
	}
	return e.now()
}

// emit sends to cheshired (non-blocking: an overflow means cheshired is dead
// or cannot keep up, and audio does not wait). Losses are counted in telemetry, the log gets them
// at most once a second.
func (e *engine) emit(m *devicev1.FromAudio) {
	// Levels come 25 times a second for the whole song: nothing else would be visible in the log.
	if _, levels := m.Msg.(*devicev1.FromAudio_Levels); !levels && e.log.Enabled(context.Background(), logging.LevelTrace) {
		var last bool
		if f, ok := m.Msg.(*devicev1.FromAudio_Frame); ok {
			last = f.Frame.Last
		}
		e.log.Log(context.Background(), logging.LevelTrace, "ipc: FromAudio", "kind", fmt.Sprintf("%T", m.Msg), "last", last)
	}
	select {
	case e.out <- m:
	default:
		n := e.stats.EmitDropped()
		if now, last := time.Now().UnixNano(), e.emitLogAt.Load(); now-last >= int64(time.Second) &&
			e.emitLogAt.CompareAndSwap(last, now) {
			e.log.Warn("outbound queue full, message dropped", "kind", fmt.Sprintf("%T", m.Msg), "dropped_total", n)
		}
	}
}

// emitFrame is the turns' Sink.
func (e *engine) emitFrame(f *stationv1.AudioFrame) {
	e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_Frame{Frame: f}})
}
