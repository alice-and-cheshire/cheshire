package ringtone

import (
	"crypto/sha256"
	"math"
	"slices"
	"testing"
	"time"
)

func peakOf(pcm []int16) int {
	p := 0
	for _, v := range pcm {
		p = max(p, int(math.Abs(float64(v))))
	}
	return p
}

// The ring is synthesized, not read from a file: the same pattern gives the same samples.
func TestRenderIsDeterministic(t *testing.T) {
	for _, p := range []Pattern{Timer(), Alarm(), Reminder(), Offline()} {
		a, b := p.Render(), p.Render()
		if !slices.Equal(a, b) {
			t.Fatalf("%s: two renders differ", p.Name)
		}
		if len(a) != int(p.Cycle*Rate/time.Second) {
			t.Fatalf("%s: %d samples per cycle %v", p.Name, len(a), p.Cycle)
		}
	}
}

// The cycle peak is exactly Peak: louder clips in the mixer, quieter and the ring is not heard.
func TestRenderPeakAndEdges(t *testing.T) {
	for _, p := range []Pattern{Timer(), Alarm(), Reminder(), Offline()} {
		pcm := p.Render()
		want := int(math.Round(p.Peak * 32767))
		if got := peakOf(pcm); got < want-1 || got > want {
			t.Fatalf("%s: peak %d, want %d", p.Name, got, want)
		}
		// The start and end of a cycle are silent: no click where repeats join.
		if pcm[0] != 0 || pcm[len(pcm)-1] != 0 {
			t.Fatalf("%s: cycle edges %d…%d", p.Name, pcm[0], pcm[len(pcm)-1])
		}
		// An attack without a step: the first millisecond is barely audible, not at the peak right away.
		for i := range samples(time.Millisecond) {
			if math.Abs(float64(pcm[i])) > 0.2*32767*p.Peak {
				t.Fatalf("%s: sample %d = %d at the very start of the attack", p.Name, i, pcm[i])
			}
		}
	}
}

// Each kind has its own ring: you can hear whether it is a timer or an alarm.
func TestKindsSoundDifferent(t *testing.T) {
	seen := map[[32]byte]string{}
	for _, kind := range []string{"timer", "alarm", "reminder"} {
		sum := sha256.Sum256(Bytes(ForKind(kind).Render()))
		if other, dup := seen[sum]; dup {
			t.Fatalf("%s sounds like %s", kind, other)
		}
		seen[sum] = kind
	}
	if ForKind("").Name != "timer" || ForKind("something").Name != "timer" {
		t.Fatal("an unknown kind rings like a timer")
	}
}

// Loop continues where it stopped and wraps around; volume is linear between the chunk edges.
func TestLoopContinuesAndRamps(t *testing.T) {
	p := Timer()
	cycle := p.Render()
	l := NewLoop(p)
	whole := make([]int16, len(cycle)+500)
	for off := 0; off < len(whole); off += 480 {
		l.Read(whole[off:min(off+480, len(whole))], 1, 1)
	}
	if !slices.Equal(whole[:len(cycle)], cycle) || !slices.Equal(whole[len(cycle):], cycle[:500]) {
		t.Fatal("in chunks and wrapping around, the ring does not match the cycle")
	}

	l = NewLoop(p)
	half := make([]int16, len(cycle))
	l.Read(half, 0.5, 0.5)
	for i, v := range half {
		if want := int16(math.Round(float64(cycle[i]) * 0.5)); v != want {
			t.Fatalf("sample %d: %d, want %d", i, v, want)
		}
	}

	l = NewLoop(p)
	ramp := make([]int16, len(cycle))
	l.Read(ramp, 0, 1)
	if ramp[0] != 0 || ramp[len(ramp)-1] != cycle[len(cycle)-1] {
		t.Fatal("fade-in edges")
	}
	// the middle of the fade-in is about half volume
	mid := len(cycle) / 2
	if peakOf(ramp[:mid]) >= peakOf(cycle[:mid]) {
		t.Fatal("the fade-in does not soften the start")
	}
}

func TestOnceAndBytes(t *testing.T) {
	pcm := Once(Offline(), 1920)
	if len(pcm) != 1920+len(Offline().Render()) || peakOf(pcm[:1920]) != 0 {
		t.Fatal("silence before the signal")
	}
	b := Bytes([]int16{1, -2, 0x1234})
	if !slices.Equal(b, []byte{1, 0, 0xFE, 0xFF, 0x34, 0x12}) {
		t.Fatalf("S16LE %v", b)
	}
	var empty Loop
	buf := []int16{5, 5}
	empty.Read(buf, 1, 1)
	if buf[0] != 0 {
		t.Fatal("an empty ring is silence")
	}
}
