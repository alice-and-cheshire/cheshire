// turndump.go records turns per channel to choose the recognition channel (CHESHIRE_TURN_DUMP_DIR).
//
// The hub recognises the AEC output, and on the Midi it is quiet and smears consonants: «закрой» → «затрой»,
// «анекдот» → «о ней тут», with any whisper model and at any volume (2026-12-01). Which
// channel is better for a live voice in a live room (with a TV) shows only in recordings of
// real turns. The owner allowed recording ~30 bedroom turns; it is turned on only by
// the variable, writes at most CHESHIRE_TURN_DUMP_MAX turns and only the turn itself with its preroll.
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

// dumpPreroll is how much audio before the turn opens: the «Алиса» itself.
const dumpPreroll = 1500 * time.Millisecond

// dumpMaxTurn: a longer turn is not recorded (the buffers are allocated once).
const dumpMaxTurn = 12 * time.Second

type dumpChan struct {
	name string
	t    yevil.OutputChannelType
	idx  int
}

// dumpVQE are the VQE outputs the tick computes anyway (pm0, mixed in readOutputs; aec is the speech
// channel; pm3 for comparison). The first version also took pm1, pm2, omni and copied the whole preroll
// ring on every tick: the Midi tick grew from 20 to 35 ms with a budget of 32, audio
// got lost, and the spotter did not hear «Алиса» (2026-12-01).
var dumpVQE = []dumpChan{
	{"aec", yevil.OutputAECSpeech, 0},
	{"pm0", yevil.OutputProcessedMic, 0},
	{"pm3", yevil.OutputProcessedMic, 3},
	{"mixed", yevil.OutputMixed, 0},
}

// dumpTrack is a channel: the preroll ring and the turn buffer, both allocated once.
type dumpTrack struct {
	name string
	rate int
	// chans > 1 means interleaved channels (that is how raw microphones sit in the tick buffer); when written
	// they are split into name0..nameN-1. The first version cut the buffer into pieces as if it were flat, and the channels
	// got mixed up (2026-12-01).
	chans int
	ring  []float32
	pos   int  // the next write into the ring
	full  bool // the ring has already wrapped
	cur   []float32
}

func (t *dumpTrack) push(v []float32, inTurn bool) {
	if inTurn {
		if room := cap(t.cur) - len(t.cur); room > 0 {
			t.cur = append(t.cur, v[:min(len(v), room)]...)
		}
		return
	}
	for len(v) > 0 {
		n := copy(t.ring[t.pos:], v)
		v = v[n:]
		t.pos += n
		if t.pos == len(t.ring) {
			t.pos, t.full = 0, true
		}
	}
}

// open: a turn started: the turn buffer starts with the preroll (one copy per turn).
func (t *dumpTrack) open() {
	t.cur = t.cur[:0]
	if t.full {
		t.cur = append(t.cur, t.ring[t.pos:]...)
	}
	t.cur = append(t.cur, t.ring[:t.pos]...)
}

type turnDump struct {
	dir     string
	left    int
	tracks  []*dumpTrack // per dumpVQE, then uplink, then the microphones
	turnID  uint32
	started time.Time
	playing bool
	busy    bool // the previous turn is still being written to disk: the buffers are taken
	done    chan struct{}
}

func newTurnDump(dir string, max int) *turnDump {
	if dir == "" || max <= 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil
	}
	n, _ := filepath.Glob(filepath.Join(dir, "turn-*"))
	return &turnDump{dir: dir, left: max - len(n), done: make(chan struct{}, 1)}
}

func newDumpTrack(name string, rate int) *dumpTrack {
	pre := int(dumpPreroll.Seconds() * float64(rate))
	return &dumpTrack{name: name, rate: rate, ring: make([]float32, pre),
		cur: make([]float32, 0, pre+int(dumpMaxTurn.Seconds()*float64(rate)))}
}

// tick is a tick: channels go into the preroll ring or the turn buffer; the end of a turn is written to disk.
func (d *turnDump) tick(e *engine, b *tickBuffers, uplink []float32) {
	if d == nil {
		return
	}
	select {
	case <-d.done:
		d.busy = false
	default:
	}
	if d.tracks == nil && !d.init(e, b, uplink) {
		return
	}
	var id uint32
	if e.turn != nil {
		id = e.turn.ID()
	}
	if d.turnID != 0 && id != d.turnID {
		d.flush()
	}
	if id != 0 && d.turnID == 0 && d.left > 0 && !d.busy {
		d.turnID, d.started, d.playing = id, time.Now(), e.sound.any
		for _, t := range d.tracks {
			t.open()
		}
	}
	in := d.turnID != 0
	for i, c := range dumpVQE {
		if v, err := b.out.get(c.t, c.idx); err == nil {
			d.tracks[i].push(v, in)
		}
	}
	d.tracks[len(dumpVQE)].push(uplink, in)
	d.tracks[len(dumpVQE)+1].push(b.mics, in)
}

// init creates the tracks from the lengths of the first tick (the microphone rate comes from the ratio to VQE).
func (d *turnDump) init(e *engine, b *tickBuffers, uplink []float32) bool {
	if e.micsN == 0 || len(uplink) == 0 {
		return false
	}
	for _, c := range dumpVQE {
		d.tracks = append(d.tracks, newDumpTrack(c.name, 16000))
	}
	d.tracks = append(d.tracks, newDumpTrack("uplink", 16000))
	micRate := 16000 * (len(b.mics) / e.micsN) / len(uplink)
	mics := newDumpTrack("raw", micRate*e.micsN)
	mics.rate, mics.chans = micRate, e.micsN
	d.tracks = append(d.tracks, mics)
	return true
}

// flush writes the turn to disk in its own goroutine: the audio thread does not wait for eMMC. While it writes, a new turn
// is not recorded (its buffers are taken).
func (d *turnDump) flush() {
	id, started, playing := d.turnID, d.started, d.playing
	d.turnID, d.busy = 0, true
	d.left--
	tracks := d.tracks
	dir := filepath.Join(d.dir, fmt.Sprintf("turn-%s-%d", started.UTC().Format("20060102T150405"), id))
	go func() {
		defer func() { d.done <- struct{}{} }()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return
		}
		for _, t := range tracks {
			if t.chans <= 1 {
				_ = writeFloatWAV(filepath.Join(dir, t.name+".wav"), t.cur, t.rate)
				continue
			}
			ch := make([]float32, len(t.cur)/t.chans)
			for c := 0; c < t.chans; c++ {
				for i := range ch {
					ch[i] = t.cur[i*t.chans+c]
				}
				_ = writeFloatWAV(filepath.Join(dir, fmt.Sprintf("%s%d.wav", t.name, c)), ch, t.rate)
			}
		}
		meta, _ := json.Marshal(map[string]any{"turn": id, "started": started.UTC(), "playing": playing})
		_ = os.WriteFile(filepath.Join(dir, "meta.json"), meta, 0o600)
	}()
}

// writeFloatWAV writes a mono IEEE float32 WAV: the channel levels differ, and int16 would clip the quiet ones.
func writeFloatWAV(path string, s []float32, rate int) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	n := uint32(len(s) * 4)
	hdr := []any{[4]byte{'R', 'I', 'F', 'F'}, 36 + n, [4]byte{'W', 'A', 'V', 'E'},
		[4]byte{'f', 'm', 't', ' '}, uint32(16), uint16(3), uint16(1), uint32(rate), uint32(rate * 4), uint16(4), uint16(32),
		[4]byte{'d', 'a', 't', 'a'}, n}
	for _, h := range hdr {
		if err := binary.Write(f, binary.LittleEndian, h); err != nil {
			return err
		}
	}
	_, err = f.Write(pcmle.Float32Bytes(s))
	return err
}
