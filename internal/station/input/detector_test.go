package input

import (
	"testing"
	"time"
)

const ms = time.Millisecond

// t0 is a nominal "kernel clock" (evdev timestamps, seconds since boot).
var t0 = time.Unix(1000, 0)

// recorded is an emitted gesture with the moment of emission.
type recorded struct {
	gesture Gesture
	at      time.Time
}

// newRecordingDetector returns a detector that records emissions.
func newRecordingDetector(long, double time.Duration) (*gestureDetector, *[]recorded) {
	var recs []recorded
	d := &gestureDetector{
		long:   long,
		double: double,
		emit: func(g Gesture, at time.Time) {
			recs = append(recs, recorded{gesture: g, at: at})
		},
	}
	return d, &recs
}

func assertGestures(t *testing.T, recs *[]recorded, want ...recorded) {
	t.Helper()
	got := *recs
	if len(got) != len(want) {
		t.Fatalf("emitted %d gestures %+v, expected %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("gesture #%d: %+v, expected %+v", i, got[i], want[i])
		}
	}
}

func mustDeadline(t *testing.T, dl time.Time, ok bool, want time.Time, what string) {
	t.Helper()
	if !ok || !dl.Equal(want) {
		t.Fatalf("%s: deadline %v,%v; want %v,true", what, dl, ok, want)
	}
}

func mustNoDeadline(t *testing.T, dl time.Time, ok bool, what string) {
	t.Helper()
	if ok {
		t.Fatalf("%s: there must be no deadlines, got %v", what, dl)
	}
}

// Short press: press is emitted only when the double window ends.
func TestDetectorPress(t *testing.T) {
	d, recs := newRecordingDetector(600*ms, 300*ms)

	dl, ok := d.Feed(true, t0)
	mustDeadline(t, dl, ok, t0.Add(600*ms), "press")
	dl, ok = d.Feed(false, t0.Add(50*ms))
	mustDeadline(t, dl, ok, t0.Add(350*ms), "release")

	// An early timer "tick" emits nothing.
	dl, ok = d.Expire(t0.Add(349 * ms))
	mustDeadline(t, dl, ok, t0.Add(350*ms), "early Expire")
	dl, ok = d.Expire(t0.Add(350 * ms))
	mustNoDeadline(t, dl, ok, "after press was emitted")
	assertGestures(t, recs, recorded{gesture: GesturePress, at: t0.Add(50 * ms)})
}

// Long press: long is emitted by the timer at the threshold, and the release
// adds nothing after that.
func TestDetectorLong(t *testing.T) {
	d, recs := newRecordingDetector(600*ms, 300*ms)

	dl, ok := d.Feed(true, t0)
	mustDeadline(t, dl, ok, t0.Add(600*ms), "press")
	dl, ok = d.Expire(t0.Add(599 * ms))
	mustDeadline(t, dl, ok, t0.Add(600*ms), "early Expire")
	dl, ok = d.Expire(t0.Add(600 * ms))
	mustNoDeadline(t, dl, ok, "after long was emitted")

	// a repeated press while the button is still held, and a release: silence
	d.Feed(true, t0.Add(650*ms))
	d.Feed(false, t0.Add(700*ms))
	assertGestures(t, recs, recorded{gesture: GestureLong, at: t0.Add(600 * ms)})
}

// A long press released before the timer fired: long is emitted anyway
// (on the release), at the same threshold moment.
func TestDetectorLongOnLateRelease(t *testing.T) {
	d, recs := newRecordingDetector(600*ms, 300*ms)

	d.Feed(true, t0)
	_, ok := d.Feed(false, t0.Add(700*ms))
	mustNoDeadline(t, time.Time{}, ok, "after long was emitted on release")
	assertGestures(t, recs, recorded{gesture: GestureLong, at: t0.Add(600 * ms)})
}

// Double: two taps within the window → double on the second release, the first press
// is cancelled (never emitted).
func TestDetectorDouble(t *testing.T) {
	d, recs := newRecordingDetector(600*ms, 300*ms)

	d.Feed(true, t0)
	d.Feed(false, t0.Add(50*ms))
	dl, ok := d.Feed(true, t0.Add(100*ms))
	mustDeadline(t, dl, ok, t0.Add(700*ms), "second press")
	_, ok = d.Feed(false, t0.Add(150*ms))
	mustNoDeadline(t, time.Time{}, ok, "after double was emitted")
	assertGestures(t, recs, recorded{gesture: GestureDouble, at: t0.Add(150 * ms)})
}

// Triple press: double + press (the third tap starts a new series).
func TestDetectorTriple(t *testing.T) {
	d, recs := newRecordingDetector(600*ms, 300*ms)

	d.Feed(true, t0)
	d.Feed(false, t0.Add(50*ms))
	d.Feed(true, t0.Add(100*ms))
	d.Feed(false, t0.Add(150*ms))
	d.Feed(true, t0.Add(200*ms))
	d.Feed(false, t0.Add(250*ms))
	d.Expire(t0.Add(600 * ms))
	assertGestures(t, recs,
		recorded{gesture: GestureDouble, at: t0.Add(150 * ms)},
		recorded{gesture: GesturePress, at: t0.Add(250 * ms)},
	)
}

// The second tap is outside the window: the pending press of the first is emitted right at the
// second press, and the second becomes a press itself.
func TestDetectorSecondTapAfterWindow(t *testing.T) {
	d, recs := newRecordingDetector(600*ms, 300*ms)

	d.Feed(true, t0)
	d.Feed(false, t0.Add(50*ms))
	// a press exactly on the window boundary (50+300) is no longer a double
	dl, ok := d.Feed(true, t0.Add(350*ms))
	mustDeadline(t, dl, ok, t0.Add(950*ms), "press after the window")
	d.Feed(false, t0.Add(400*ms))
	d.Expire(t0.Add(800 * ms))
	assertGestures(t, recs,
		recorded{gesture: GesturePress, at: t0.Add(50 * ms)},
		recorded{gesture: GesturePress, at: t0.Add(400 * ms)},
	)
}

// The second press started within the window but was released outside it
// (held shorter than long): it is still a double; what matters is that the tap STARTED
// within the window.
func TestDetectorSecondTapHeldPastWindow(t *testing.T) {
	d, recs := newRecordingDetector(600*ms, 300*ms)

	d.Feed(true, t0)
	d.Feed(false, t0.Add(50*ms))
	d.Feed(true, t0.Add(100*ms))
	d.Feed(false, t0.Add(400*ms)) // held 300 ms < long
	assertGestures(t, recs, recorded{gesture: GestureDouble, at: t0.Add(400 * ms)})
}

// The second press grew into a long one: long wins, the pending press of the first
// is dropped.
func TestDetectorSecondTapHeldLong(t *testing.T) {
	d, recs := newRecordingDetector(600*ms, 300*ms)

	d.Feed(true, t0)
	d.Feed(false, t0.Add(50*ms))
	d.Feed(true, t0.Add(100*ms))
	d.Expire(t0.Add(700 * ms)) // the long threshold of the second: 100+600
	d.Feed(false, t0.Add(750*ms))
	assertGestures(t, recs, recorded{gesture: GestureLong, at: t0.Add(700 * ms)})
}

// Bounce/lost events: duplicate presses and releases are ignored,
// one physical tap gives exactly one press.
func TestDetectorBounce(t *testing.T) {
	d, recs := newRecordingDetector(600*ms, 300*ms)

	d.Feed(true, t0)             // press
	d.Feed(true, t0.Add(5*ms))   // bounce: a repeated press
	d.Feed(false, t0.Add(10*ms)) // release
	d.Feed(false, t0.Add(12*ms)) // bounce: a repeated release
	d.Expire(t0.Add(400 * ms))
	assertGestures(t, recs, recorded{gesture: GesturePress, at: t0.Add(10 * ms)})

	// a release without a press and Expire at rest: silence
	d.Feed(false, t0.Add(500*ms))
	d.Expire(t0.Add(600 * ms))
	assertGestures(t, recs, recorded{gesture: GesturePress, at: t0.Add(10 * ms)})
}
