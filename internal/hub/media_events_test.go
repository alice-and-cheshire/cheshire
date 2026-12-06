package hub

import (
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// The speaker tells the hub that a stream was taken down without sound, and the hub passes it on.
func TestStarvedFlagReachesMediaStopped(t *testing.T) {
	type stop struct {
		id      uint32
		starved bool
	}
	got := make(chan stop, 4)
	env := newReplyEnvMusic(t, "", "", &scriptModel{reply: answering("ок")},
		&fakeMusic{mediaStopped: func(_ string, id uint32, starved bool) { got <- stop{id, starved} }})
	for _, pf := range []*stationv1.PlaybackFinished{
		{StreamId: 3000, Interrupted: true, Starved: true},
		{StreamId: 3001, Interrupted: true},
	} {
		if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_PlaybackFinished{PlaybackFinished: pf}}); err != nil {
			t.Fatal(err)
		}
		select {
		case s := <-got:
			if s.id != pf.StreamId || s.starved != pf.Starved {
				t.Fatalf("got %+v, sent %+v", s, pf)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("MediaStopped not called")
		}
	}
}
