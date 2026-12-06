package hubstate

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

// reopen returns a new adapter over the same database, like the hub after a restart.
func reopen(t *testing.T, st *store.Store) *Adapter {
	t.Helper()
	a, err := Open(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestPeopleMemoryOwnersSurviveRestart(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		a := reopen(t, st)
		at := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
		p := people.VoiceProfile{ID: "0123456789abcdef", Name: "Alice", Count: 2, Embedding: []float32{1, 2, 3}, Model: "m1", Child: true,
			CreatedAt: at, UpdatedAt: at}
		if err := a.SaveVoice(p); err != nil {
			t.Fatal(err)
		}
		facts := people.MemoryRecord{Facts: []people.Fact{{ID: "f1", Text: "likes jazz", CreatedAt: at}}, LastSeen: at.Add(time.Hour)}
		if err := a.SaveFacts(p.ID, facts); err != nil {
			t.Fatal(err)
		}
		if err := a.SaveLastSeen(p.ID, facts); err != nil {
			t.Fatal(err)
		}
		owners := map[string]map[string]people.ScheduleOwner{"STATION-1": {"t1": {Person: p.ID, Kind: "timer", Deadline: at, SetAt: at}}}
		if err := a.SaveOwners(owners); err != nil {
			t.Fatal(err)
		}

		b := reopen(t, st)
		voices, _ := b.LoadVoices()
		if len(voices) != 1 || voices[0].Name != "Alice" || !slices.Equal(voices[0].Embedding, p.Embedding) || voices[0].Count != 2 ||
			voices[0].Model != "m1" || !voices[0].Child || !voices[0].CreatedAt.Equal(at) {
			t.Fatalf("%+v", voices)
		}
		mem, _ := b.LoadMemory()
		if got := mem[p.ID]; len(got.Facts) != 1 || got.Facts[0].Text != "likes jazz" || !got.LastSeen.Equal(at.Add(time.Hour)) {
			t.Fatalf("%+v", mem)
		}
		own, _ := b.LoadOwners()
		if own["STATION-1"]["t1"] != owners["STATION-1"]["t1"] {
			t.Fatalf("%+v", own)
		}
		// Forgetting a person removes everything of theirs.
		if err := b.DeleteVoice(p.ID); err != nil {
			t.Fatal(err)
		}
		if err := b.DeleteMemory(p.ID); err != nil {
			t.Fatal(err)
		}
		c := reopen(t, st)
		voices, _ = c.LoadVoices()
		mem, _ = c.LoadMemory()
		own, _ = c.LoadOwners()
		if len(voices) != 0 || len(mem) != 0 || len(own) != 0 {
			t.Fatalf("left over: %v %v %v", voices, mem, own)
		}
	})
}

func TestStationsLiveRegistry(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		reg, err := reopen(t, st).Registry("")
		if err != nil {
			t.Fatal(err)
		}
		if !reg.Editable() || len(reg.List()) != 0 {
			t.Fatal("empty editable registry")
		}
		tok, err := reg.PutStation("STATION-1", "Kitchen", "kitchen", "")
		if err != nil || tok == "" {
			t.Fatal(tok, err)
		}
		if reg.Auth("STATION-1", tok) == nil || reg.Auth("STATION-1", "wrong") != nil {
			t.Fatal("new station not let in without a restart")
		}
		reg2, _ := reopen(t, st).Registry("")
		if got := reg2.Auth("STATION-1", tok); got == nil || got.Name != "Kitchen" {
			t.Fatal("registry did not survive the restart")
		}
		// CHESHIRE_STATIONS wins and is read-only.
		env, err := reopen(t, st).Registry("ENV-1:Hall:hall:token-from-env")
		if err != nil {
			t.Fatal(err)
		}
		if env.Editable() || env.Get("STATION-1") != nil || env.Auth("ENV-1", "token-from-env") == nil {
			t.Fatal("the environment does not win")
		}
		if _, err := env.PutStation("X", "", "", ""); !errors.Is(err, stations.ErrReadOnly) {
			t.Fatal(err)
		}
	})
}

// Spotify accounts through the adapter; a deleted person does not break the next write of the set.
func TestSpotifyAccounts(t *testing.T) {
	// The migrated token (store) and the Soloist directories of the old speakers (music) are one and the same account.
	if musicaccounts.LegacyAccountID != store.LegacySpotifyAccountID {
		t.Fatal("id of the former account diverged")
	}
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		a := reopen(t, st)
		if list, err := a.LoadAccounts(); err != nil || len(list) != 0 {
			t.Fatal(list, err)
		}
		ctx := context.Background()
		if err := st.SavePerson(ctx, store.Person{ID: "p1", Name: "Тася"}, nil); err != nil {
			t.Fatal(err)
		}
		at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		list := []musicaccounts.Account{
			{ID: musicaccounts.LegacyAccountID, Default: true, RefreshToken: "r0", CreatedAt: at},
			{ID: "x", PersonID: "p1", RefreshToken: "r1", DeviceName: "Cheshire · Тася", CreatedAt: at.Add(time.Second)},
		}
		if err := a.SaveAccounts(list); err != nil {
			t.Fatal(err)
		}
		got, err := a.LoadAccounts()
		if err != nil || len(got) != 2 || got[1].PersonID != "p1" || got[1].RefreshToken != "r1" || !got[0].Default {
			t.Fatal(got, err)
		}
		if err := st.DeletePerson(ctx, "p1"); err != nil {
			t.Fatal(err)
		}
		if err := a.SaveAccounts(list); err != nil {
			t.Fatalf("write with a deleted person: %v", err)
		}
		if got, _ := a.LoadAccounts(); got[1].PersonID != "" {
			t.Fatal(got)
		}
	})
}
