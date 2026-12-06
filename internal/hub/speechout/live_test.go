package speechout

import (
	"context"
	"testing"
	"time"
)

func TestLiveStreamSerialisesSpeakers(t *testing.T) {
	l := NewLive()
	if err := l.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := make(chan struct{})
	go func() {
		if l.Acquire(context.Background()) == nil {
			close(got)
		}
	}()
	select {
	case <-got:
		t.Fatal("the second talker got in while the first is writing")
	case <-time.After(50 * time.Millisecond):
	}
	l.Release(time.Minute) // wrote a minute of sound: the speaker is still playing
	select {
	case <-got:
		t.Fatal("the second got in while the speaker is still playing")
	case <-time.After(50 * time.Millisecond):
	}
	l.Finished() // PlaybackFinished
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("the queue did not move after the sound ended")
	}
	l.Release(0)

	// Cancelling the wait gives the turn back: the next one does not get stuck.
	if err := l.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := l.Acquire(ctx); err == nil {
		t.Fatal("a cancelled ctx got in")
	}
	l.Release(0)
	if err := l.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	l.Release(0)
}

// PlaybackFinished got lost: the ceiling based on the sound's length does not hold the queue forever.
func TestLiveStreamDrainDeadline(t *testing.T) {
	l := NewLive()
	_ = l.Acquire(context.Background())
	l.Release(time.Millisecond)
	l.mu.Lock()
	l.deadline = time.Now().Add(20 * time.Millisecond)
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := l.Acquire(ctx); err != nil {
		t.Fatalf("the ceiling did not fire: %v", err)
	}
}
