package hub

import (
	"context"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
)

// The turn's station and person come from the tool's ctx: from them main builds the turn context
// for MCP and the turn's station for music.
func TestTurnContext(t *testing.T) {
	r := &TurnRouter{&stationServices{c: &core{}, clock: homeClock{time.UTC}, people: people.New(people.Backends{}, discardLog())}}
	if st := r.TurnStation(context.Background()); st != nil {
		t.Fatalf("outside a turn: %+v", st)
	}
	if id, name, child := r.TurnPerson(context.Background()); id != "" || name != "" || child {
		t.Fatal("a person outside a turn")
	}
	sess := &stationSession{st: &stations.Station{DeviceID: "STATION-1", Name: "Спальня", Room: "bedroom"}}
	ctx := withTurnPerson(withTurnStation(context.Background(), sess), turnPerson{ID: "p1", Name: "Глаша", Child: true})
	if st := r.TurnStation(ctx); st == nil || st.DeviceID != "STATION-1" {
		t.Fatalf("turn station: %+v", st)
	}
	if id, name, child := r.TurnPerson(ctx); id != "p1" || name != "Глаша" || !child || r.TurnSpeaker(ctx) != "Глаша" {
		t.Fatalf("turn person: %s %s %v", id, name, child)
	}
	glasha, _ := r.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	if name, ok := r.Person(glasha.ID); !ok || name != "Глаша" {
		t.Fatalf("person by id: %q %v", name, ok)
	}
	if _, ok := r.Person("nobody"); ok {
		t.Fatal("no such person")
	}
}

// The station's live session for music: a nil interface if the station is offline.
func TestLink(t *testing.T) {
	h := newTestHub(discardLog(), Config{}, testRegistry(t))
	if h.Link(testDevice) != nil {
		t.Fatal("a session for an offline station")
	}
	down := &uiRecordingDownlink{}
	h.c.attach(&stationSession{st: h.c.reg.Get(testDevice), stream: down}, nil)
	if l := h.Link(testDevice); l == nil || l.Send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: listenCommand()}}) != nil || down.count(isListen) != 1 {
		t.Fatal("session connected")
	}
}
