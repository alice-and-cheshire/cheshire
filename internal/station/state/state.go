// Package state is the station's state machine: a turn from the wake word to
// the end of the answer, and service states (mute, error). Pure logic without
// I/O: cheshired maps protocol and audiod events to Event and
// applies them here; the state goes to the LED scenes and to Event.StateChanged.
//
// States and transitions: design.md §5.1, §6.2:
//
//	IDLE ──wake──▶ LISTENING ──speech_end──▶ THINKING ──play──▶ SPEAKING
//	 ▲                │  ▲                      │                  │
//	 │                │  └── start_listening ───┘                  │
//	 └── no_speech ───┘                           playback_done ─┘
//
// The hub opens the follow-up window with the StartListening command: the machine sees it as
// an ordinary ListeningStarted.
//
// MUTED is orthogonal to the turn: it is a flag, not a phase. A speaker with the microphone off
// still talks (an answer, an alarm) and can see an audiod failure; mute used to
// be a phase, and any Faulted or PlayStarted overwrote it: the ring showed
// idle or an error although the microphone stayed off, and the mute button then
// turned it "back" off once more. Now State() returns Muted only while the turn
// is at rest (phase Idle), and mute survives every other transition.
package state

import "time"

// State is the station's state (the values match cheshire.station.v1.State,
// so there are not two coordinate systems).
type State int

const (
	Unspecified State = 0
	Idle        State = 1
	Listening   State = 2
	Thinking    State = 3
	Speaking    State = 4
	Muted       State = 5
	Error       State = 6
)

func (s State) String() string {
	switch s {
	case Idle:
		return "idle"
	case Listening:
		return "listening"
	case Thinking:
		return "thinking"
	case Speaking:
		return "speaking"
	case Muted:
		return "muted"
	case Error:
		return "error"
	default:
		return "unspecified"
	}
}

// Listening reports whether the speaker is active (microphone open), whatever the detail
// (wake word, follow-up, button).
func (s State) Listening() bool { return s == Listening }

// Event is an input of the state machine. One input is one proto event or one audiod
// signal; the fields are optional, the machine takes only what it needs.
type Event struct {
	Kind Kind

	// TurnID: 0 means an event outside a turn (service commands, other streams).
	TurnID uint32

	// At is the moment of the event (for the follow-up window and timeouts).
	At time.Time

	// NoSpeech is SpeechEnded with END_REASON_NO_SPEECH: the turn ended empty.
	NoSpeech bool

	// Muted turns the microphone off/on with the button.
	Muted bool

	// Interrupted is PlaybackFinished caused by a stop, not by the end of the audio: a stop word,
	// or the hub closed a turn in which it has nothing to say.
	Interrupted bool
}

type Kind int

// String is the event's name for logs.
func (k Kind) String() string {
	switch k {
	case KindWakeDetected:
		return "wake"
	case KindListeningStarted:
		return "listening"
	case KindSpeechEnded:
		return "speech_end"
	case KindPlayStarted:
		return "play"
	case KindPlaybackFinished:
		return "playback_end"
	case KindMuteChanged:
		return "mute"
	case KindFaulted:
		return "fault"
	case KindTick:
		return "tick"
	default:
		return "none"
	}
}

const (
	KindNone Kind = iota
	KindWakeDetected
	KindListeningStarted
	KindSpeechEnded
	KindPlayStarted // the hub sent PlayStream (TTS/earcon)
	KindPlaybackFinished
	KindMuteChanged
	KindFaulted // audiod reported a fatal error
	KindTick    // timer: check windows and timeouts
)

// Config holds transition parameters; they come from the hub's StationConfig.
type Config struct {
	// ListenGiveUp is how long to wait for speech after the wake word before going back
	// to idle (a VAD safety net, StationConfig.max_utterance is not for this).
	ListenGiveUp time.Duration
	// ThinkGiveUp is how long to wait for the hub's answer (Play/error) before
	// going back to idle: STT/TTS may have failed, and PlaybackFinished will not come.
	ThinkGiveUp time.Duration
	// ErrorGiveUp is how long to show the error before going back to idle.
	ErrorGiveUp time.Duration
}

func (c Config) withDefaults() Config {
	if c.ListenGiveUp <= 0 {
		// With headroom over audiod's turn ceiling (12 s): audiod closes the turn, this is a safety net.
		c.ListenGiveUp = 15 * time.Second
	}
	if c.ThinkGiveUp <= 0 {
		// With headroom over the hub's turn ceiling: the hub closes a turn without an answer itself
		// (StopStream), and this is a safety net in case the hub died mid-turn.
		c.ThinkGiveUp = 30 * time.Second
	}
	if c.ErrorGiveUp <= 0 {
		c.ErrorGiveUp = 10 * time.Second
	}
	return c
}

// Machine is not goroutine-safe: cheshired applies events from one
// goroutine (the event multiplexer).
type Machine struct {
	cfg Config
	// phase is the phase of the turn (Idle, Listening, Thinking, Speaking, Error); never Muted.
	phase State
	// muted means the microphone is off; it survives every phase transition.
	muted bool
	turn  uint32

	// listenSince is when the microphone opened (for ListenGiveUp).
	listenSince time.Time
	// thinkSince is when Thinking was entered (for ThinkGiveUp).
	thinkSince time.Time
	// errorSince is when Error was entered (for ErrorGiveUp).
	errorSince time.Time
}

func New(cfg Config) *Machine {
	return &Machine{cfg: cfg.withDefaults(), phase: Idle}
}

// State is what is visible from outside (the ring, StateChanged to the hub): the turn phase, and
// Muted when at rest with the microphone off.
func (m *Machine) State() State {
	if m.muted && m.phase == Idle {
		return Muted
	}
	return m.phase
}

// Muted reports whether the microphone is off. Separate from State: during an answer State() is
// Speaking, but the mute button must know the microphone is already off.
func (m *Machine) Muted() bool { return m.muted }

// Apply applies an event and returns the new state (and true if it
// changed, for Event.StateChanged and the LEDs).
func (m *Machine) Apply(ev Event) (State, bool) {
	before := m.State()
	m.apply(ev)
	after := m.State()
	return after, after != before
}

func (m *Machine) apply(ev Event) {
	switch ev.Kind {
	case KindWakeDetected, KindListeningStarted:
		m.startTurn(ev)
	case KindSpeechEnded:
		m.speechEnded(ev)
	case KindPlayStarted:
		// The hub's answer or an earcon. If it answers our turn, we stay in
		// context; if it is someone else's announce, it is Speaking too (the LEDs are the same).
		m.phase = Speaking
	case KindPlaybackFinished:
		m.playbackFinished(ev)
	case KindMuteChanged:
		m.muteChanged(ev)
	case KindFaulted:
		m.phase = Error
		m.errorSince = ev.At
	case KindTick:
		m.tick(ev.At)
	}
}

// startTurn starts a new turn: the wake word starts a turn, and so do follow-up/button/hub
// (follow-up gets a new turn_id, the turn runs through for the agent's context).
func (m *Machine) startTurn(ev Event) {
	if m.muted && ev.Kind == KindWakeDetected {
		// the microphone is off, so the wake word physically cannot come; just in
		// case, do not open a turn
		return
	}
	m.phase = Listening
	m.turn = ev.TurnID
	m.listenSince = ev.At
}

func (m *Machine) speechEnded(ev Event) {
	if ev.TurnID != 0 && ev.TurnID != m.turn {
		return
	}
	if ev.NoSpeech {
		m.toIdle()
		return
	}
	m.phase = Thinking
	m.thinkSince = ev.At
}

// playbackFinished: audio also ends outside a turn. Music ending while the person
// talks or the hub thinks does not end the turn (the ring used to go dark mid
// phrase). Only a stop closes Thinking: the hub said there will be no answer.
func (m *Machine) playbackFinished(ev Event) {
	if m.phase != Speaking && (m.phase != Thinking || !ev.Interrupted) {
		return
	}
	m.toIdle()
}

func (m *Machine) muteChanged(ev Event) {
	m.muted = ev.Muted
	if ev.Muted && (m.phase == Listening || m.phase == Thinking) {
		// The microphone is off: a listening turn is closed (audiod cancels it itself with
		// CANCELLED). An answer in progress and an error stay: the speaker finishes talking.
		m.toIdle()
	}
}

// tick checks the timeout of the current phase.
func (m *Machine) tick(at time.Time) {
	switch m.phase {
	case Error:
		// The fault goes away: audiod reconnects by itself, a permanent red
		// is not needed. A new fault brings Error back.
		m.giveUpAfter(at, m.errorSince, m.cfg.ErrorGiveUp)
	case Thinking:
		// The hub did not answer (STT/TTS failed on its side): go back
		// to idle, the ring stops spinning "thinking".
		m.giveUpAfter(at, m.thinkSince, m.cfg.ThinkGiveUp)
	case Listening:
		// After the microphone opens, wait for speech no longer than ListenGiveUp.
		m.giveUpAfter(at, m.listenSince, m.cfg.ListenGiveUp)
	}
}

// giveUpAfter closes the turn if more than limit has passed since since (a tick without
// a time closes nothing).
func (m *Machine) giveUpAfter(at, since time.Time, limit time.Duration) {
	if !at.IsZero() && at.Sub(since) > limit {
		m.toIdle()
	}
}

func (m *Machine) toIdle() {
	m.phase = Idle
	m.turn = 0
}

// WantTick is when the machine has to be woken with KindTick (0 means never).
func (m *Machine) WantTick(now time.Time) time.Duration {
	switch m.phase {
	case Thinking:
		// The hub died mid-turn or does not answer: go back to idle
		// (the ring stops spinning "thinking").
		return m.thinkSince.Add(m.cfg.ThinkGiveUp).Sub(now)
	case Error:
		return m.errorSince.Add(m.cfg.ErrorGiveUp).Sub(now)
	case Listening:
		return m.listenSince.Add(m.cfg.ListenGiveUp).Sub(now)
	default:
		return 0
	}
}
