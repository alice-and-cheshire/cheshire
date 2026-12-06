package hub

import (
	"context"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
	"github.com/alice-and-cheshire/cheshire/internal/hub/updates"
)

// uiRecordingDownlink — a session without a network: collects commands and display frames.
type uiRecordingDownlink struct {
	mu       sync.Mutex
	commands []*stationv1.Command
	displays []*stationv1.DisplayShow
	media    int // frames of streams other than the live one (noise)
}

func (s *uiRecordingDownlink) Send(d *stationv1.Downlink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cmd := d.GetCommand(); cmd != nil {
		s.commands = append(s.commands, cmd)
	}
	if show := d.GetDisplay(); show != nil {
		s.displays = append(s.displays, show)
	}
	if a := d.GetAudio(); a != nil && a.StreamId != speechout.StreamID {
		s.media++
	}
	return nil
}

func (s *uiRecordingDownlink) count(match func(*stationv1.Command) bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.commands {
		if match(c) {
			n++
		}
	}
	return n
}

func (s *uiRecordingDownlink) mediaFrames() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.media
}

// fakeUpdates — update distribution with a bundle of `version`, like internal/hub/updates: offers
// it to firmware older than the bundle no more than once a minute, on request at once.
type fakeUpdates struct{ version string }

func (f *fakeUpdates) Offer(_ context.Context, s otaSession) {
	if f.Newer(f.version, s.Firmware()) && s.OfferDue(f.version, time.Now(), time.Minute) {
		_ = s.Send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
			Kind: &stationv1.Command_Update{Update: &stationv1.UpdateAvailable{Version: f.version}}}}})
	}
}

func (f *fakeUpdates) OfferNow(ctx context.Context, s otaSession) error {
	if !f.Newer(f.version, s.Firmware()) {
		return updates.ErrNothingToOffer
	}
	s.ForgetOffer(f.version)
	f.Offer(ctx, s)
	return nil
}

func (f *fakeUpdates) Bundle() string { return f.version }

func (f *fakeUpdates) Newer(bundle, firmware string) bool {
	return (&updates.Updates{}).Newer(bundle, firmware)
}
