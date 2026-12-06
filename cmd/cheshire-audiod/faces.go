// faces.go: the audiod pipeline's dependencies behind interfaces: on the speaker they are
// yevil/alsa/opus/output, in tests fakes, so the utterance turn logic runs on
// a dev machine without hardware (AGENTS.md, SOLID).
package main

import (
	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

type captureFace interface {
	// Read is one pipeline chunk: capChans channels × chunk frames,
	// interleaved (int16, S16_LE).
	Read(pcm []int16) error
}

type vqeFace interface {
	// Process takes a chunk of microphones and reference (float, interleaved), then Out.
	Process(mics, spk []float32) error
	// Out is a VQE output channel; the data lives until the next Process. A second
	// Out of the same channel within a period returns nothing: see vqeOutputs.
	Out(t yevil.OutputChannelType, index int) ([]float32, error)
}

type spotterFace interface {
	Submit(pcm []int16) (consumed bool, err error)
	Next() (ev yevil.Event, ok bool, err error)
	// PhraseID is the ID of the recognised phrase (after confirmation): the local
	// remote. -1 means the library cannot (degrading to a plain stop word).
	PhraseID() (int, error)
}

// encodeFace encodes one 20 ms frame (320 samples @16 kHz) into a packet.
type encodeFace = turn.Encoder

// rnntFace is the opt-in local ASR on the speaker. The turn does not need partial text:
// PushPCM only fills the beam, and Flush returns the result for SpeechEnded.
type rnntFace interface {
	PushPCM(pcm []int16) (string, error)
	Flush() (string, error)
	Reset()
}

// playingFace is the signs of our own sound (the tts blocker).
type playingFace interface {
	// Sounding reports whether anything is playing and whether it is speech (TTS). Only speech mutes
	// the wake spotter (it would catch our own «Алиса» from the loudspeaker); AEC cuts MEDIA music
	// out of the feed, so wake is audible during music (the speaker's stock behaviour,
	// 2026-10-27: "the command was not heard" under music). The audio thread
	// asks once per tick.
	Sounding() (any, tts bool)
	// SetListening: a turn is active: duck MEDIA (music), since the microphone and
	// STT need speech and AEC does not cut the track out completely.
	SetListening(on bool)
}

// alertFace is the optional part of playingFace: whether the speaker's ring is ringing (the ALERT channel).
// Separate from Sounding so that fakes that do not need the ring do not know about it.
type alertFace interface {
	Alerting() bool
}

// stopFace is what to turn off when a person interrupts the speaker. Both methods report
// whether there was anything to interrupt (the interruptions telemetry).
type stopFace interface {
	// StopSpeechAndMedia is the stop word: the answer and the music.
	StopSpeechAndMedia() bool
	// StopSpeech: a person started talking over the answer: speech only.
	StopSpeech() bool
}

// volFace is the local volume for "louder"/"quieter" from the remote.
type volFace interface {
	VolStep(delta int)
}
