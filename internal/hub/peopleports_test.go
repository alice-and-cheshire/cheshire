package hub

import (
	"context"
	"errors"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
)

// The memory tool over internal/people: the person is whoever was recognised in the turn; without one, an error.
func TestMemoryPort(t *testing.T) {
	h := newTestHub(discardLog(), Config{}, testRegistry(t))
	port := h.turnRouter()
	if _, err := port.Remember(context.Background(), "любит джаз"); !errors.Is(err, hubtools.ErrUnknownSpeaker) {
		t.Fatalf("without a recognised voice: %v", err)
	}
	if _, err := port.Memories(context.Background()); !errors.Is(err, hubtools.ErrUnknownSpeaker) {
		t.Fatalf("without a recognised voice: %v", err)
	}
	if _, err := port.Forget(context.Background(), "f1", false); !errors.Is(err, hubtools.ErrUnknownSpeaker) {
		t.Fatalf("without a recognised voice: %v", err)
	}
	p, err := h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := withTurnPerson(context.Background(), turnPerson{ID: p.ID, Name: p.Name})
	f1, err := port.Remember(ctx, "любит джаз")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := port.Remember(ctx, "не ест мясо"); err != nil {
		t.Fatal(err)
	}
	if got, err := port.Memories(ctx); err != nil || len(got) != 2 || got[0].Text != "любит джаз" {
		t.Fatalf("memory: %+v %v", got, err)
	}
	if n, err := port.Forget(ctx, f1.ID, false); err != nil || n != 1 || h.turn.voices.people.Memory.Count(p.ID) != 1 {
		t.Fatalf("forget a fact: %d %v", n, err)
	}
	if _, err := port.Forget(ctx, "f99", false); err == nil {
		t.Fatal("a fact that does not exist was forgotten")
	}
	if n, err := port.Forget(ctx, "", true); err != nil || n != 1 || h.turn.voices.people.Memory.Count(p.ID) != 0 {
		t.Fatalf("forget everything: %d %v", n, err)
	}
	if got, err := port.Memories(ctx); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty memory is an empty list, not nil: %#v %v", got, err)
	}
}
