package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// testTurn is turn i nanoseconds after the base: the list cursor is at in full precision.
func testTurn(i int, device, route, speakerID, text, answer string) turnlog.Turn {
	at := time.Date(2026, 12, 1, 10, 0, 0, i, time.UTC)
	return turnlog.Turn{ID: turnlog.NewID(at), At: at, DeviceID: device, Station: "Кухня", Route: route,
		Outcome: "ok", SpeakerID: speakerID, Text: text, Answer: answer,
		Tools:  []turnlog.ToolCall{{Name: "get_weather", Args: json.RawMessage(`{"city":"Берлин"}`), Result: "ok", MS: 12.5}},
		Tokens: &turnlog.Tokens{Input: 100, Cached: 80, Output: 7}}
}

func TestTurnsPutGetList(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		j := s.Turns()
		turns := []turnlog.Turn{
			testTurn(1, "A", "llm", "p1", "Какая погода?", "Солнечно"),
			testTurn(2, "B", "local_intent", "", "Включи свет", "Готово"),
			testTurn(3, "A", "llm", "p2", "ПОГОДА в Берлине", "Дождь"),
			testTurn(4, "A", "time", "p1", "Который час", "Десять"),
		}
		for _, tr := range turns {
			ok, err := j.Put(ctx, tr)
			if err != nil || !ok {
				t.Fatalf("put: %v %v", ok, err)
			}
		}
		// Repeating the same id changes nothing.
		dup := turns[0]
		dup.Answer = "something else"
		if ok, err := j.Put(ctx, dup); err != nil || ok {
			t.Fatalf("repeat: %v %v", ok, err)
		}
		got, err := j.Get(ctx, turns[0].ID)
		if err != nil || got == nil {
			t.Fatalf("get: %v %v", got, err)
		}
		if got.Answer != "Солнечно" || !got.At.Equal(turns[0].At) || got.Tokens == nil || got.Tokens.Cached != 80 ||
			len(got.Tools) != 1 || string(got.Tools[0].Args) != `{"city":"Берлин"}` || got.SpeakerID != "p1" {
			t.Fatalf("wrong record: %+v", got)
		}
		if got, err := j.Get(ctx, "nope"); err != nil || got != nil {
			t.Fatalf("no such turn: %v %v", got, err)
		}

		ids := func(q turnlog.Query) []int {
			t.Helper()
			list, err := j.List(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			var out []int
			for _, tr := range list {
				out = append(out, tr.At.Nanosecond())
			}
			return out
		}
		eq := func(name string, got []int, want ...int) {
			t.Helper()
			if len(got) != len(want) {
				t.Fatalf("%s: %v, want %v", name, got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("%s: %v, want %v", name, got, want)
				}
			}
		}
		eq("all", ids(turnlog.Query{}), 4, 3, 2, 1)
		eq("limit", ids(turnlog.Query{Limit: 2}), 4, 3)
		eq("before", ids(turnlog.Query{Before: turns[2].At}), 2, 1)
		eq("device", ids(turnlog.Query{DeviceID: "A"}), 4, 3, 1)
		eq("route", ids(turnlog.Query{Route: "llm"}), 3, 1)
		eq("speaker", ids(turnlog.Query{SpeakerID: "p1"}), 4, 1)
		// A case-insensitive substring, in Russian too.
		eq("q ru", ids(turnlog.Query{Q: "погода"}), 3, 1)
		eq("q answer", ids(turnlog.Query{Q: "ДОЖДЬ"}), 3)
		eq("q combined", ids(turnlog.Query{Q: "погода", DeviceID: "A", Before: turns[2].At}), 1)
		// LIKE pattern characters in the input are literal.
		eq("q percent", ids(turnlog.Query{Q: "%"}))
		eq("q underscore", ids(turnlog.Query{Q: "_"}))
		if n, err := s.CountTurns(ctx); err != nil || n != 4 {
			t.Fatalf("count %d %v", n, err)
		}
	})
}

func TestTurnsPrivateStaysRedacted(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		tr := testTurn(1, "A", "llm", "p1", "[личное]", "[личное]")
		tr.Private = true
		if _, err := s.PutTurn(ctx, tr); err != nil {
			t.Fatal(err)
		}
		// A private turn's text reaches the database neither as the body nor as the search string.
		var body, search string
		var private int
		if err := s.queryRow(ctx, `SELECT body, search, private FROM turns WHERE id = ?`, tr.ID).Scan(&body, &search, &private); err != nil {
			t.Fatal(err)
		}
		if private != 1 || search != "[личное]\n[личное]" {
			t.Fatalf("private=%d search=%q", private, search)
		}
		got, err := s.GetTurn(ctx, tr.ID)
		if err != nil || !got.Private || got.Text != "[личное]" {
			t.Fatalf("%+v %v", got, err)
		}
	})
}

func TestTurnsRetention(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		j := s.Turns()
		now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		old := testTurn(1, "A", "llm", "", "old", "")
		old.At = now.Add(-100 * 24 * time.Hour)
		fresh := testTurn(2, "A", "llm", "", "fresh", "")
		fresh.At = now.Add(-time.Hour)
		if n, err := s.PutTurns(ctx, []turnlog.Turn{old, fresh, old}); err != nil || n != 2 {
			t.Fatalf("put turns: %d %v", n, err)
		}
		if n, err := j.Prune(ctx, 0, now); err != nil || n != 0 {
			t.Fatalf("keep=0 keeps everything: %d %v", n, err)
		}
		if n, err := j.Prune(ctx, 90*24*time.Hour, now); err != nil || n != 1 {
			t.Fatalf("prune: %d %v", n, err)
		}
		list, err := j.List(ctx, turnlog.Query{})
		if err != nil || len(list) != 1 || list[0].ID != fresh.ID {
			t.Fatalf("after prune: %v %v", list, err)
		}
	})
}

func TestTurnsRunRetentionStopsWithContext(t *testing.T) {
	s := openSQLite(t, testKey)
	ctx, cancel := context.WithCancel(context.Background())
	old := testTurn(1, "A", "llm", "", "old", "")
	old.At = time.Now().Add(-48 * time.Hour)
	if _, err := s.PutTurn(ctx, old); err != nil {
		t.Fatal(err)
	}
	done := make(chan int64, 1)
	go s.Turns().RunRetention(ctx, 24*time.Hour, time.Hour, func(n int64, err error) {
		if err == nil {
			done <- n
		}
	})
	select {
	case n := <-done:
		if n != 1 {
			t.Fatalf("deleted %d", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first cleanup did not run at once")
	}
	cancel()
}
