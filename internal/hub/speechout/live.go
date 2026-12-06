// live.go — the station's live stream (StreamID): the turn's answer, announcements, the confirmation sound.
//
// The speaker has one stream but several talkers: the turn's answer, a fired timer, Announce from
// HA. Before, each wrote PlayStream and frames itself, and a timer firing in the middle of an answer
// mixed two syntheses in one speaker buffer. Now the session's stream has an owner (Live): one
// talks, the next waits until it finishes writing and the speaker finishes playing (PlaybackFinished
// of the live stream or a ceiling based on the sound's length), so an announcement plays right after
// the answer, not over it.
package speechout

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"
	"github.com/alice-and-cheshire/cheshire/internal/speech"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// StreamID — the live stream: one output stream per session (v1).
const StreamID = 1000

// cmdPlayTTS — the id of the live stream's PlayStream command: its echo comes back in CommandResult.
const cmdPlayTTS = 5

// BytesPerSecond — the live stream's PCM: 24 kHz S16LE mono.
const BytesPerSecond = 24000 * 2

// drainSlack — a margin over the sound's length: the speaker's buffer, the network, its PlaybackFinished in transit.
const drainSlack = 3 * time.Second

// Live — the owner of one session's live stream.
type Live struct {
	token chan struct{} // capacity 1: whoever holds it writes to the stream

	mu       sync.Mutex
	draining chan struct{} // closed when the speaker has played the previous phrase; nil — not playing
	deadline time.Time     // the ceiling for waiting on draining
}

// NewLive — the owner of a free live stream.
func NewLive() *Live {
	l := &Live{token: make(chan struct{}, 1)}
	l.token <- struct{}{}
	return l
}

// Acquire — waits for its turn: the previous talker finishes writing, the speaker finishes playing.
// Cancelling ctx (barge-in, an announcement timeout) gives an error without acquiring.
func (l *Live) Acquire(ctx context.Context) error {
	select {
	case <-l.token:
	case <-ctx.Done():
		return ctx.Err()
	}
	l.mu.Lock()
	ch, deadline := l.draining, l.deadline
	l.mu.Unlock()
	if ch == nil {
		return nil
	}
	wait := time.NewTimer(time.Until(deadline))
	defer wait.Stop()
	select {
	case <-ch:
	case <-wait.C:
		l.Finished() // PlaybackFinished got lost: the ceiling passed, the speaker has long been silent
	case <-ctx.Done():
		l.token <- struct{}{}
		return ctx.Err()
	}
	return nil
}

// Release — the phrase is written; played — how much sound went out (the speaker plays it after).
func (l *Live) Release(played time.Duration) {
	if played > 0 {
		l.mu.Lock()
		if l.draining == nil {
			l.draining = make(chan struct{})
		}
		l.deadline = time.Now().Add(played + drainSlack)
		l.mu.Unlock()
	}
	l.token <- struct{}{}
}

// Finished — the speaker finished playing or dropped the live stream (PlaybackFinished, stop, a new turn).
func (l *Live) Finished() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.draining != nil {
		close(l.draining)
		l.draining = nil
	}
}

// Result — what went to the station.
type Result struct {
	PCMBytes   int
	Frames     uint32
	FirstAudio time.Time
	// Fallback — synthesis gave no sound, and whatever was at hand played: cached (the same phrase
	// from the cache), generic (a generic phrase from the cache and the error sound), earcon (only
	// the error sound).
	Fallback string
}

func (r Result) duration() time.Duration {
	return time.Duration(r.PCMBytes) * time.Second / BytesPerSecond
}

// Utterance — what to say regardless of whether synthesis is alive.
type Utterance struct {
	Text string
	// Generic — a phrase from the cache for when synthesis is down and Text is dynamic («Таймер «чай»
	// закончился» → «Таймер закончился»). Empty means only the error sound.
	Generic string
	// Lead — a sound before the phrase in the same stream (a notification, a recognition error).
	Lead []byte
}

// Say — a phrase on the live stream from start to the last marker, queued by the stream's owner. If
// synthesis gave not a single frame, the cache or the error sound plays (fallback.go): silence after
// a question is worse than any answer. An empty or soundless phrase closes the turn with StopStream:
// the speaker must not spin "thinking".
func (o *Out) Say(ctx context.Context, sess Session, u Utterance) (Result, error) {
	live := sess.Live()
	if err := live.Acquire(ctx); err != nil {
		return Result{}, err
	}
	w := &liveWriter{sess: sess}
	err := w.write(u.Lead)
	var ttsFrames uint32
	if err == nil {
		err = o.speakOnce(ctx, w, u.Text)
		ttsFrames = w.frames
		if len(u.Lead) > 0 {
			ttsFrames -= leadFrames(u.Lead)
		}
	}
	if err != nil && ttsFrames == 0 && ctx.Err() == nil && !errors.Is(err, ErrSessionClosed) {
		w.fallback = o.fallback(ctx, sess, w, u)
	}
	res := w.result()
	switch {
	case err != nil && res.Fallback == "":
		// Part may have gone out, and the speaker must not stay in "speaking but silent"; on barge-in
		// its buffer has to be dropped anyway.
		sess.StopTTS()
	case res.Frames == 0:
		// There turned out to be nothing to say (an answer of links only, synthesis without sound):
		// PlayStream did not go out or there will be no sound, and the last marker will not close the turn.
		sess.StopTTS()
	default:
		// The last marker: PlaybackFinished goes out when the speaker's buffer has played.
		if lerr := sess.Send(ttsLast(res.Frames)); lerr != nil && err == nil {
			err = fmt.Errorf("last: %w", lerr)
		}
	}
	live.Release(res.duration())
	return res, err
}

// liveWriter — one phrase in the live stream: PlayStream before the first frame, consecutive frame
// numbers. The error sound, the cache and synthesis write into one stream: a second PlayStream of
// the live stream is a soft reset of the speaker's buffer, and it would eat the sound before the phrase.
type liveWriter struct {
	sess     Session
	started  bool
	frames   uint32
	bytes    int
	first    time.Time
	fallback string
}

// write — PCM into the stream in frames no longer than chimeFrameBytes. Empty means nothing.
func (w *liveWriter) write(pcm []byte) error {
	for len(pcm) > 0 {
		n := min(len(pcm), chimeFrameBytes)
		if err := w.frame(pcm[:n]); err != nil {
			return err
		}
		pcm = pcm[n:]
	}
	return nil
}

// frame — one frame as is (synthesis frames are not cut).
func (w *liveWriter) frame(data []byte) error {
	if !w.started {
		// Before the first frame, PlayStream of the live stream: on the speaker this is
		// KindPlayStarted → Speaking → the ring "answering, breathing". Without it the speaker does not
		// know it is talking and spins "thinking" through the whole answer.
		if err := w.sess.Send(playLiveStream()); err != nil {
			return err
		}
		w.started = true
	}
	if w.first.IsZero() {
		w.first = time.Now()
	}
	seq := w.frames
	w.frames++
	w.bytes += len(data)
	return w.sess.Send(&stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: &stationv1.AudioFrame{
		StreamId: StreamID,
		Seq:      seq,
		Data:     data,
	}}})
}

func (w *liveWriter) result() Result {
	return Result{PCMBytes: w.bytes, Frames: w.frames, FirstAudio: w.first, Fallback: w.fallback}
}

// leadFrames — how many frames the sound before the phrase takes.
func leadFrames(pcm []byte) uint32 {
	return uint32((len(pcm) + chimeFrameBytes - 1) / chimeFrameBytes)
}

// speakOnce — one phrase into the station's live stream in its own TTS session. The TTS session is
// opened only now: the agent has already done everything, and a failed synthesis must not keep
// «включи свет» from happening; there is also no point holding an idle socket while the model thinks.
//
// The whole answer is one flush: gluing "the first phrase as a solo synthesis + the full text with a
// byte skip" gave a double sound (the prosody in the full text differs, the skip missed, 2026-10-25).
func (o *Out) speakOnce(ctx context.Context, w *liveWriter, text string) error {
	clean := rutext.Speech(text)
	if clean == "" {
		return nil
	}
	provider := speech.ProviderName(o.tts)
	ctx, span := o.tracer().Start(ctx, "tts", trace.WithAttributes(attribute.String("cheshire.provider", provider)))
	defer span.End()
	opened := time.Now()
	tts, err := o.tts.Session(ctx)
	if err != nil {
		o.metrics.Turns().RecordTTS(ctx, provider, 0, ctx.Err() == nil)
		spanError(span, err)
		return err
	}
	defer func() { _ = tts.Close() }()
	// A fixed phrase also goes into the cache: next time it plays even without synthesis.
	var keep []byte
	cacheable := o.phrases.wants(text)
	var firstPCM time.Time
	err = tts.Speak(ctx, clean, func(pcm []byte) error {
		if firstPCM.IsZero() {
			firstPCM = time.Now()
		}
		if cacheable {
			keep = append(keep, pcm...)
		}
		return w.frame(pcm)
	})
	var first time.Duration
	if !firstPCM.IsZero() {
		first = firstPCM.Sub(opened)
		// A separate "until the first sound" span: the trace shows how much of the answer is waiting for synthesis.
		_, fa := o.tracer().Start(ctx, "tts.first_audio", trace.WithTimestamp(opened))
		fa.End(trace.WithTimestamp(firstPCM))
	}
	failed := err != nil && ctx.Err() == nil
	o.metrics.Turns().RecordTTS(ctx, provider, first, failed)
	if failed {
		spanError(span, err)
	}
	if err == nil && cacheable && len(keep) > 0 {
		o.phrases.put(text, keep)
	}
	return err
}

// PlayPCM — a ready sound on the live stream, in the same queue as speech.
func (o *Out) PlayPCM(ctx context.Context, sess Session, pcm []byte) error {
	live := sess.Live()
	if err := live.Acquire(ctx); err != nil {
		return err
	}
	w := &liveWriter{sess: sess}
	err := w.write(pcm)
	if err == nil {
		err = sess.Send(ttsLast(w.frames))
	}
	if err != nil {
		sess.StopTTS()
	}
	live.Release(time.Duration(len(pcm)) * time.Second / BytesPerSecond)
	return err
}

func playLiveStream() *stationv1.Downlink {
	return &stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		CommandId: cmdPlayTTS,
		Kind: &stationv1.Command_Play{Play: &stationv1.PlayStream{
			StreamId: StreamID,
			Channel:  stationv1.Channel_CHANNEL_TTS,
		}},
	}}}
}

func ttsLast(seq uint32) *stationv1.Downlink {
	return &stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: &stationv1.AudioFrame{
		StreamId: StreamID, Seq: seq, Last: true,
	}}}
}

// spanError — a stage's error in the span: status Error and an exception event.
func spanError(span trace.Span, err error) {
	if err == nil {
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}
