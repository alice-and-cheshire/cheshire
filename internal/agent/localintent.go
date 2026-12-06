package agent

// localintent.go is the turn's first path (design.md §5.2): the utterance goes to HA's conversation API,
// and HA executes «включи свет в спальне» itself within tens of milliseconds. The model
// is called only when HA did not understand or did not answer.

import (
	"context"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
)

// localIntentsTimeout: HA answers within tens of milliseconds. If it hangs, the model takes
// the turn; the person must not wait for the client timeout.
const localIntentsTimeout = 3 * time.Second

// localIntent tries to answer without the model. handled=false means the turn goes to the model; a
// conversation API error does not fail the turn, an error is returned only if HA's answer could not
// be spoken.
func (a *Agent) localIntent(ctx context.Context, c *conversation, req Request, t *turn) (resp Response, handled bool, err error) {
	haCtx, span := startLocalIntentSpan(ctx)
	haCtx, cancelHA := context.WithTimeout(haCtx, localIntentsTimeout)
	res, err := a.home.Converse(haCtx, hass.ConversationQuery{
		Text: req.Text, ConversationID: c.haConvID, Language: req.Locale, DeviceID: req.DeviceID,
	})
	cancelHA()
	endLocalIntentSpan(span, res, err)
	if err != nil {
		a.log.Warn("local intents failed, the model takes over", "conv", req.ConversationID, "err", err)
		return Response{}, false, nil
	}
	c.haConvID = res.ConversationID
	a.log.Debug("local intents", "conv", req.ConversationID, "handled", res.Handled,
		"type", res.ResponseType, "code", res.Code, "ms", time.Since(t.started).Milliseconds())
	if !res.Handled {
		return Response{}, false, nil
	}
	t.route = RouteLocalIntent
	text := strings.TrimSpace(res.Speech)
	if text != "" && t.onSentence != nil {
		if err := t.speak(text); err != nil {
			return t.response(), true, err
		}
	}
	// Empty speech stays empty: «отмена» needs no sound confirmation either.
	done := a.doneSound && text != "" && res.ResponseType == "action_done" && res.Failed == 0
	if done {
		text = ""
	}
	resp = t.response()
	resp.Text = text
	resp.ExpectFollowup = expectsReply(text)
	resp.Done = done
	return resp, true, nil
}
