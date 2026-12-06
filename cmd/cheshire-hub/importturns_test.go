package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// fakeTurnTable — ClickHouse HTTP with the old journal: JSONEachRow rows with a turn body, one
// foreign row and a repeat of one turn (the collector sometimes sent a record twice).
func fakeTurnTable(t *testing.T, n int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	base := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	var rows bytes.Buffer
	write := func(body string) {
		row, _ := json.Marshal(map[string]string{"Body": body})
		rows.Write(append(row, '\n'))
	}
	var first string
	for i := range n {
		at := base.Add(time.Duration(i) * time.Minute)
		tr := turnlog.Turn{ID: turnlog.NewID(at), At: at, DeviceID: "STATION-1", Route: "llm", Outcome: "ok",
			Text: "вопрос", Answer: "ответ"}
		if i == 1 {
			tr.Private, tr.Text, tr.Answer = true, "[личное]", "[личное]"
		}
		b, _ := json.Marshal(tr)
		if i == 0 {
			first = string(b)
		}
		write(string(b))
	}
	write(first)           // repeat
	write(`{"foreign":1}`) // a foreign record without an id
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-ClickHouse-User") != "cheshire" || r.Header.Get("X-ClickHouse-Key") != "ch-secret" {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(string(q), "SELECT Body FROM otel.cheshire_turns ") {
			http.Error(w, "query", http.StatusBadRequest)
			return
		}
		_, _ = w.Write(rows.Bytes())
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestImportTurnsFromClickHouseIsIdempotent(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		srv, calls := fakeTurnTable(t, importTurnsBatch+3) // more than one batch
		t.Setenv("CLICKHOUSE_URL", srv.URL)
		t.Setenv("CLICKHOUSE_USER", "cheshire")
		// The password is in the database, as after settings import-env: the environment over the database.
		t.Setenv("CLICKHOUSE_PASSWORD", "")
		if err := st.PutSetting(ctx, "CLICKHOUSE_PASSWORD", "ch-secret", ""); err != nil {
			t.Fatal(err)
		}
		run := func(args ...string) string {
			t.Helper()
			var out bytes.Buffer
			if err := importTurnsCommand(ctx, st, args, &out); err != nil {
				t.Fatal(err)
			}
			return out.String()
		}
		total := importTurnsBatch + 3
		want := func(verb string, imported, present int) string {
			return "turns-clickhouse: read " + strconv.Itoa(total+2) + ", " + verb + " " + strconv.Itoa(imported) +
				", already present " + strconv.Itoa(present) + ", unreadable 1\n"
		}
		if got := run("-dry-run"); got != want("would import", total, 1) {
			t.Fatalf("dry-run: %q", got)
		}
		if n, _ := st.CountTurns(ctx); n != 0 {
			t.Fatalf("dry-run wrote %d", n)
		}
		if got := run(); got != want("imported", total, 1) {
			t.Fatalf("import: %q", got)
		}
		if got := run(); got != want("imported", 0, total+1) {
			t.Fatalf("repeat: %q", got)
		}
		if n, _ := st.CountTurns(ctx); n != total {
			t.Fatalf("in the database: %d", n)
		}
		if calls.Load() != 3 {
			t.Fatalf("ClickHouse requests: %d", calls.Load())
		}
		// A private turn moved without text, as it was stored.
		list, err := st.ListTurns(ctx, turnlog.Query{Before: time.Date(2026, 11, 1, 9, 1, 0, 1, time.UTC)})
		if err != nil || len(list) != 2 || !list[0].Private || list[0].Text != "[личное]" || list[1].Text != "вопрос" {
			t.Fatalf("turns: %+v %v", list, err)
		}
	})
}

func TestImportTurnsNeedsClickHouseURL(t *testing.T) {
	st := storetest.SQLite(t)
	t.Setenv("CLICKHOUSE_URL", "")
	var usage usageError
	if err := importTurnsCommand(context.Background(), st, nil, io.Discard); !errors.As(err, &usage) {
		t.Fatalf("without CLICKHOUSE_URL: %v", err)
	}
	if err := importTurnsCommand(context.Background(), st, []string{"extra"}, io.Discard); !errors.As(err, &usage) {
		t.Fatalf("extra argument: %v", err)
	}
}
