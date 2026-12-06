// ringing.go: the ring of a fired timer, alarm or reminder on the speaker
// itself (internal/station/alarm) and everything that stops it: the button, audiod's stop
// word, the hub's AlarmControl and CancelTimer, the duration ceiling. The ring does not need
// the hub: TimerFired and AlarmStopped go to it through the uplink journal and arrive after a reconnect.
package main

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/alarm"
	"github.com/alice-and-cheshire/cheshire/internal/station/ringtone"
	"github.com/alice-and-cheshire/cheshire/internal/station/timers"
)

// localStreamBase is the start of the stream_ids of the speaker's own sounds. The hub issues 1000 (speech) and
// 3000…12999 (music); cheshired's turn range (turnid, 1<<30) is outgoing and does not overlap
// with downstream streams, but we stay out of it too.
const (
	localStreamBase uint32 = 0x7A000000
	localStreamSpan uint32 = 0x01000000
)

// nextLocalStream returns a new stream_id for an own sound.
func (d *daemon) nextLocalStream() uint32 {
	return localStreamBase + d.localStreams.Add(1)%localStreamSpan
}

func isLocalStream(id uint32) bool {
	return id >= localStreamBase && id-localStreamBase < localStreamSpan
}

// startRing rings for a fired schedule.
func (d *daemon) startRing(rec timers.Record) {
	d.ringer.Start(alarm.Ring{Rec: rec, Snoozed: rec.Snooze != 0}, d.now())
	d.refreshScene()
}

// ringStopped: the ring ended (alarm.Config.OnStopped). A snoozed one goes into the
// schedule as a separate ring; the hub learns who stopped it and when it rings again.
func (d *daemon) ringStopped(r alarm.Ring, o alarm.Outcome) {
	rec := r.Rec
	rec.Snooze = 0
	var next time.Time
	if o.Snoozed() {
		until := d.now().Add(o.Snooze)
		if d.timers.Snooze(rec, until) {
			next = until
			d.clock.StartTimer(rec.ID, until)
		}
	} else if series, ok := d.timers.Get(rec.ID); ok {
		next = series.Due() // a repeat: the next day in the list
	}
	ev := &stationv1.AlarmStopped{TimerId: rec.ID, Kind: rec.Kind, Snoozed: o.Snoozed(), By: string(o.By)}
	if !next.IsZero() {
		ev.Next = timestamppb.New(next)
	}
	d.log.Info("alarm stopped", "id", rec.ID, "kind", rec.Kind, "by", string(o.By), "snoozed", o.Snoozed(), "next", next)
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_AlarmStopped{AlarmStopped: ev}})
	d.sendTimers()
	d.refreshScene()
}

// alarmControl is a hub command: «Алиса, стоп», «отложи на десять минут» ("stop", "snooze for ten minutes"), a button in HA.
func (d *daemon) alarmControl(ac *stationv1.AlarmControl) (bool, string) {
	id := ac.GetTimerId()
	switch ac.GetAction() {
	case stationv1.AlarmAction_ALARM_ACTION_STOP:
		if !d.ringer.Stop(id, alarm.ByHub) {
			return false, "nothing is ringing"
		}
	case stationv1.AlarmAction_ALARM_ACTION_SNOOZE:
		if !d.ringer.Snooze(id, alarm.ByHub, ac.GetSnooze().AsDuration()) {
			return false, "nothing is ringing"
		}
	default:
		return false, "unknown action"
	}
	return true, ""
}

// listedTimers returns the schedules for the hub with what is ringing right now: a one-off has already
// left the schedule, but the ring is going, and "stop" in HA must see it.
func (d *daemon) listedTimers() *stationv1.TimersListed {
	out := d.timers.Listed()
	r, ok := d.ringer.Current()
	if !ok {
		return out
	}
	for _, ti := range out.Timers {
		if ti.Id == r.Rec.ID {
			ti.Ringing = true
			return out
		}
	}
	info := r.Rec.Info()
	info.At, info.Ringing = timestamppb.New(r.Started), true
	out.Timers = append([]*stationv1.TimerInfo{info}, out.Timers...)
	return out
}

// playClip plays a short sound of the speaker whole, on the ALERT channel (over music and without
// ducking during a turn, since that is exactly when it plays). No audiod means silence.
func (d *daemon) playClip(pcm []int16) { d.playPCM(pcm, ringtone.Rate) }

// playPCM does the same for a sound at its own rate (the voice of the pairing code from the hub): frames of 500 ms.
// The queue to audiod (audioclient, 256 messages) does not block, and the frames go out at once: 20 s of the code's voice
// in 40 ms frames (500 frames) overflowed it: the middle of the phrase got lost, and with Last lost the
// ALERT stream hung until reapStuck. 500 ms is 24 KB at 24 kHz, far below ipc.MaxMessage; audiod's
// mixer holds 30 s per stream.
func (d *daemon) playPCM(pcm []int16, rate uint32) {
	id := d.nextLocalStream()
	err := d.aud.Play(&stationv1.PlayStream{StreamId: id, Channel: stationv1.Channel_CHANNEL_ALERT,
		Format: &stationv1.Format{Codec: stationv1.Codec_CODEC_PCM_S16LE, SampleRate: rate, Channels: 1}})
	if err != nil {
		d.log.Warn("local sound: audiod did not take the stream", "err", err)
		return
	}
	frame := max(int(rate)/2, 1)
	var seq uint32
	for off := 0; off < len(pcm); off += frame {
		end := min(off+frame, len(pcm))
		d.aud.Frame(&stationv1.AudioFrame{StreamId: id, Seq: seq, Data: ringtone.Bytes(pcm[off:end]), Last: end == len(pcm)})
		seq++
	}
}
