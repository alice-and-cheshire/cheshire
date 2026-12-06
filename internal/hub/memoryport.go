// memoryport.go — the agent's memory tool (hubtools.memoryTool) over internal/people (memory.go):
// the person is whoever was recognised in this turn (ctx, persona.go). The log gets only how many
// facts, not their text.
package hub

import (
	"context"

	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
)

func (r *TurnRouter) Remember(ctx context.Context, text string) (hubtools.MemoryFact, error) {
	who := turnPersonFrom(ctx)
	if who.ID == "" {
		return hubtools.MemoryFact{}, hubtools.ErrUnknownSpeaker
	}
	f, err := r.people.Memory.Add(who.ID, text)
	if err != nil {
		return hubtools.MemoryFact{}, err
	}
	r.metrics.Features().AddPersonalMemory(ctx, "saved")
	r.log.InfoContext(ctx, "personal memory saved", "name", who.Name, "fact", f.ID, "facts", r.people.Memory.Count(who.ID))
	return hubtools.MemoryFact{ID: f.ID, Text: f.Text}, nil
}

func (r *TurnRouter) Memories(ctx context.Context) ([]hubtools.MemoryFact, error) {
	who := turnPersonFrom(ctx)
	if who.ID == "" {
		return nil, hubtools.ErrUnknownSpeaker
	}
	out := []hubtools.MemoryFact{}
	for _, f := range r.people.Memory.Facts(who.ID) {
		out = append(out, hubtools.MemoryFact{ID: f.ID, Text: f.Text})
	}
	return out, nil
}

func (r *TurnRouter) Forget(ctx context.Context, id string, all bool) (int, error) {
	who := turnPersonFrom(ctx)
	if who.ID == "" {
		return 0, hubtools.ErrUnknownSpeaker
	}
	n := 1
	var err error
	if all {
		n, err = r.people.Memory.ForgetAll(who.ID)
	} else {
		_, err = r.people.Memory.Forget(who.ID, id)
	}
	if err != nil {
		return 0, err
	}
	r.metrics.Features().AddPersonalMemory(ctx, "forgotten")
	r.log.InfoContext(ctx, "personal memory forgotten", "name", who.Name, "forgotten", n, "all", all,
		"facts", r.people.Memory.Count(who.ID), "source", "voice")
	return n, nil
}
