// persona.go — the person behind the turn: who is speaking (speaker.go recognised the voice), what
// to remember about them (internal/people, memory.go), whether to greet them and whether they are a
// child (childmode.go). The hub puts all of this into agent.Request and into the turn's ctx, so the
// tools (a reminder "for me", memory) see the same person.
package hub

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/people"
)

// greetAfter — the person has not been heard for this long, so the model may greet them by name.
// More often is annoying: a greeting in every turn sounds like an answering machine.
const greetAfter = 6 * time.Hour

// turnPerson — who is speaking in the turn, as the agent's tools see them; an empty ID means the voice was not recognised.
type turnPerson struct {
	ID, Name string
	// Child — the turn is in child mode (by profile or by voice).
	Child bool
}

type personKey struct{}

func withTurnPerson(ctx context.Context, p turnPerson) context.Context {
	return context.WithValue(ctx, personKey{}, p)
}

// turnPersonFrom — the turn's person from the tool's ctx; empty outside a turn.
func turnPersonFrom(ctx context.Context) turnPerson {
	p, _ := ctx.Value(personKey{}).(turnPerson)
	return p
}

// turnPerson — this turn's person.
func (r *turnReport) person() turnPerson {
	return turnPerson{ID: r.speakerID, Name: r.speaker, Child: r.childMode != ""}
}

// personalize — the person into the agent request: the name, what they asked to remember, the
// greeting and child mode. "Last heard" moves only with agent turns: «стоп» and «который час» do
// not use up the greeting.
func (v *voices) personalize(req *agent.Request, rep *turnReport) {
	req.Speaker = rep.speaker
	req.Child = rep.childMode != ""
	req.Unverified = rep.unverified
	if rep.speakerID == "" {
		return
	}
	for _, f := range v.people.Memory.Facts(rep.speakerID) {
		req.SpeakerFacts = append(req.SpeakerFacts, agent.Fact{ID: f.ID, Text: f.Text})
	}
	now := time.Now()
	prev := v.people.Memory.Seen(rep.speakerID, now)
	req.Greet = prev.IsZero() || now.Sub(prev) >= greetAfter
}

// forgetPerson — forgets a person entirely: voice, memory, schedule labels. source — voice | ui.
func (v *voices) forgetPerson(ctx context.Context, id, source string) (people.VoiceSummary, error) {
	p, err := v.people.Voices.Remove(id)
	if err != nil {
		return people.VoiceSummary{}, err
	}
	facts := v.people.Memory.Count(id)
	v.people.Owners.DropPerson(id)
	v.metrics.Features().SetVoiceProfiles(ctx, v.people.Voices.Count())
	if err := v.people.Memory.Remove(id); err != nil {
		// The voice is already forgotten but the memory stayed on disk: «всё забыла» would be untrue.
		v.log.WarnContext(ctx, "personal memory not removed", "person", id, "err", err)
		return p, err
	}
	v.log.InfoContext(ctx, "voice profile forgotten", "name", p.Name, "facts", facts, "source", source)
	return p, nil
}

// convMemo — the agent conversation of a speaker (agent.Request.ConversationID). The conversation
// history is shared by everyone who talks to the speaker and lives until 10 minutes of silence, and
// a personal turn («что ты обо мне знаешь», the memory tool) leaves the person's facts in it: the
// model would retell them to the next one who asks «повтори». So after a personal turn another
// voice (recognised, unknown or without a fingerprint) starts a new conversation.
type convMemo struct {
	mu  sync.Mutex
	gen int
	// privateBy — whose was the last personal turn ("" — no personal turn since the conversation started).
	privateBy string
}

// id — this turn's conversation.
func (c *convMemo) id(device, speakerID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.privateBy != "" && c.privateBy != speakerID {
		c.gen++
		c.privateBy = ""
	}
	if c.gen == 0 {
		return "station:" + device
	}
	return "station:" + device + "#" + strconv.Itoa(c.gen)
}

// done — the turn ended; a personal turn of a recognised person marks the conversation as theirs.
func (c *convMemo) done(speakerID string, private bool) {
	if !private || speakerID == "" {
		return
	}
	c.mu.Lock()
	c.privateBy = speakerID
	c.mu.Unlock()
}
