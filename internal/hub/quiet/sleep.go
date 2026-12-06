// sleep.go — the sleep timer: «выключи музыку через 30 минут». During the last sleepFade the
// station's volume and the noise smoothly go to zero, then the MEDIA channel stops (music pauses on
// its PlaybackFinished, noise ends), and the volume is restored: in the morning the speaker talks as
// it did yesterday. The timer lives in the hub: the station knows nothing about it, a hub restart
// loses it.
package quiet

import (
	"context"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
)

const (
	sleepFade      = 30 * time.Second
	sleepFadeSteps = 15 // a volume step every 2 s: the speaker shows each one
)

type sleepTimer struct {
	at     time.Time
	cancel context.CancelFunc
}

// SetSleepTimer — the sleep timer of station st after `after`; 0 cancels it. Returns when it turns off.
func (q *Quiet) SetSleepTimer(ctx context.Context, st *stations.Station, after time.Duration) time.Time {
	device := st.DeviceID
	q.media.mu.Lock()
	if old := q.media.sleep[device]; old != nil {
		old.cancel()
		delete(q.media.sleep, device)
		q.metrics.Features().AddSleepTimer(ctx, st.Name, "cancelled")
	}
	if after <= 0 {
		q.media.mu.Unlock()
		return time.Time{}
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	t := &sleepTimer{at: time.Now().Add(after), cancel: cancel}
	if q.media.sleep == nil {
		q.media.sleep = map[string]*sleepTimer{}
	}
	q.media.sleep[device] = t
	q.media.mu.Unlock()
	q.metrics.Features().AddSleepTimer(ctx, st.Name, "set")
	q.log.InfoContext(ctx, "sleep timer set", "device", device, "after", after.String())
	go q.runSleepTimer(runCtx, st, t)
	return t.at
}

// SleepTimerAt — when the station's music turns off; zero means no timer.
func (q *Quiet) SleepTimerAt(device string) time.Time {
	q.media.mu.Lock()
	defer q.media.mu.Unlock()
	if t := q.media.sleep[device]; t != nil {
		return t.at
	}
	return time.Time{}
}

// CancelSleepTimer — cancels the timer without a trace in the "cancelled" metric ("stop" itself already turned everything off).
func (q *Quiet) CancelSleepTimer(device string) {
	q.media.mu.Lock()
	if t := q.media.sleep[device]; t != nil {
		t.cancel()
		delete(q.media.sleep, device)
	}
	q.media.mu.Unlock()
}

func (q *Quiet) runSleepTimer(ctx context.Context, st *stations.Station, t *sleepTimer) {
	fade := min(sleepFade, time.Until(t.at))
	if !sleepWait(ctx, time.Until(t.at)-fade) {
		return
	}
	device := st.DeviceID
	start, known := q.host.Volume(device)
	step := fade / sleepFadeSteps
	for i := 1; i <= sleepFadeSteps; i++ {
		if !sleepWait(ctx, step) {
			// Cancelled in the middle of the fade: put things back as they were.
			q.setNoiseGain(device, 1)
			if known {
				q.sendVolume(device, start)
			}
			return
		}
		left := float64(sleepFadeSteps-i) / sleepFadeSteps
		q.setNoiseGain(device, left)
		if known {
			q.sendVolume(device, uint32(float64(start)*left))
		}
	}
	q.media.mu.Lock()
	if q.media.sleep[device] == t {
		delete(q.media.sleep, device)
	}
	q.media.mu.Unlock()
	q.stopMedia(device)
	q.metrics.Features().AddSleepTimer(context.Background(), st.Name, "fired")
	q.log.Info("sleep timer fired", "device", device)
	if known {
		// The stream is taken down, so the volume can be restored: there is nothing left to play.
		time.Sleep(time.Second)
		q.sendVolume(device, start)
	}
}

// stopMedia — silence on the station's MEDIA channel: noise, music (its pause comes with PlaybackFinished).
func (q *Quiet) stopMedia(device string) {
	q.StopNoise(device, false)
	if err := q.host.Send(device, &stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		Kind: &stationv1.Command_Stop{Stop: &stationv1.StopStream{Channel: stationv1.Channel_CHANNEL_MEDIA}},
	}}}); err != nil {
		q.log.Warn("sleep timer: media not stopped", "device", device, "err", err)
	}
	if q.music != nil {
		q.music.OnVoiceCommand(device, "pause") // in case the stop echo does not come
	}
}

func sleepWait(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
