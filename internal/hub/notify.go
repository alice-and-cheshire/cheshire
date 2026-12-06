// notify.go — phrases "from outside": Announce (HA, people, the UI) and HA notifications through
// MQTT notify. A notification sound before the text (chime) and a reply window after it
// (expect_reply): the speaker listens without the wake word, and the reply goes to the agent
// together with what the speaker asked («Выключить свет в коридоре?» → «да»). Do-not-disturb
// silences such phrases (dnd.go).
package hub

import (
	"context"
	"errors"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hamqtt"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"

	"google.golang.org/protobuf/types/known/durationpb"
)

// replyContextTTL — how long a reply to the speaker's question still counts as a reply: the
// listening window and a margin for recognition.
const replyContextTTL = followupWindow + 30*time.Second

// announcement — a phrase outside a turn.
type announcement struct {
	text        string
	chime       bool // a notification sound before the text
	expectReply bool // listen for a reply after the phrase
}

// pendingAsk — the speaker itself asked the person something; the agent waits for the reply.
type pendingAsk struct {
	text  string
	until time.Time
}

// takePendingAsk — the speaker's question, if it is still fresh; taken once.
func (s *stationSession) takePendingAsk() string {
	p := s.ask.Swap(nil)
	if p == nil || time.Now().After(p.until) {
		return ""
	}
	return p.text
}

// announceAll — a phrase on several stations in parallel: a station with a long answer going or a
// failed synthesis does not hold up the others. Returns the stations where the phrase played, in
// registry order, and the errors of the rest (per station, in targets order).
func (a *announcer) announceAll(ctx context.Context, targets []*stationSession, kind string, msg announcement) ([]string, []error) {
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	for i, sess := range targets {
		wg.Go(func() {
			errs[i] = a.announceOne(ctx, sess, kind, msg)
		})
	}
	wg.Wait()
	var names []string
	for i, sess := range targets {
		if errs[i] == nil {
			names = append(names, sess.st.Name)
		}
	}
	return names, errs
}

// announceOne — a phrase on one station and, if asked, a reply window after it.
func (a *announcer) announceOne(ctx context.Context, sess *stationSession, kind string, msg announcement) error {
	u := utterance{Text: msg.text}
	if kind == "notify" {
		u.Generic = phraseNotify
	}
	if msg.chime {
		u.Lead = speechout.NotifyPCM
	}
	if err := a.announce(ctx, sess, kind, u); err != nil {
		return err
	}
	if msg.expectReply {
		a.openReplyWindow(ctx, sess, msg.text)
	}
	return nil
}

// openReplyWindow — waits until the speaker finishes and listens for a reply without the wake word.
func (a *announcer) openReplyWindow(ctx context.Context, sess *stationSession, asked string) {
	sess.ask.Store(&pendingAsk{text: asked, until: time.Now().Add(replyContextTTL)})
	a.openListen(ctx, sess)
}

// openListen — once the speaker finishes, listen without the wake word (the followupWindow window).
func (a *announcer) openListen(ctx context.Context, sess *stationSession) {
	live := sess.Live()
	if err := live.Acquire(ctx); err != nil {
		return
	}
	live.Release(0)
	if err := sess.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		CommandId: cmdListen,
		Kind: &stationv1.Command_Listen{Listen: &stationv1.StartListening{
			Window: durationpb.New(followupWindow),
			Reason: stationv1.ListenReason_LISTEN_REASON_FOLLOWUP,
		}},
	}}}); err != nil {
		a.log.Warn("reply window not opened", "device", sess.st.DeviceID, "err", err)
		return
	}
	a.metrics.Turns().AddFollowup(ctx, sess.st.Name, "opened")
}

// askedContext — a note for the agent: what the person is replying to.
func askedContext(asked string) string {
	return "Перед этим колонка сама сказала человеку (уведомление умного дома): «" + asked + "». Эта реплика — ответ на него."
}

// notifyHA — an HA notification (MQTT notify): deviceID "" means every station in the registry.
func (a *announcer) notifyHA(ctx context.Context, deviceID string, n hamqtt.Notification) {
	var targets []*stationSession
	for _, st := range a.c.reg.List() {
		if deviceID != "" && st.DeviceID != deviceID {
			continue
		}
		sess := a.c.snapshotSession(st.DeviceID)
		if sess == nil {
			a.metrics.Features().AddNotification(ctx, st.Name, "offline")
			continue
		}
		targets = append(targets, sess)
	}
	_, errs := a.announceAll(ctx, targets, "notify", announcement{text: n.Text, chime: n.Chime, expectReply: n.ExpectReply})
	for i, sess := range targets {
		outcome := "spoken"
		switch {
		case errors.Is(errs[i], errDND):
			outcome = "dnd"
		case errs[i] != nil:
			outcome = "failed"
		}
		a.metrics.Features().AddNotification(ctx, sess.st.Name, outcome)
	}
}
