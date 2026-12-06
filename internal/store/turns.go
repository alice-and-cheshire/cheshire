package store

// turns.go: the turn log (the turns table, migration 0003). The hub writes every finished turn
// here, the UI reads the list and a record; the one-off import from ClickHouse writes in batches.
// A record is written once per turn id: a repeat (importing again, a repeat by the OTLP collector
// in the old table) changes nothing. Human input (filters, substring) goes only as parameters.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// maxTurnsPage caps the turn list, like the in-memory ring.
const maxTurnsPage = turnlog.MemoryTurns

// turnRow holds the columns of a turns row from a record.
func turnRow(t turnlog.Turn) ([]any, error) {
	if t.ID == "" {
		return nil, errors.New("store: turn without id")
	}
	body, err := json.Marshal(t)
	if err != nil {
		return nil, fmt.Errorf("store: turn %s: %w", t.ID, err)
	}
	search := strings.ToLower(t.Text + "\n" + t.Answer)
	return []any{t.ID, t.At.UnixNano(), t.DeviceID, t.Station, t.Route, t.Outcome, t.SpeakerID, t.Speaker,
		boolInt(t.Private), search, string(body)}, nil
}

// insertTurn inserts one row; if it exists, 0 rows. Both databases understand ON CONFLICT DO NOTHING.
const insertTurn = `INSERT INTO turns (id, at, device_id, station, route, outcome, speaker_id, speaker, private, search, body)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`

// PutTurn writes a turn; false if a turn with this id already exists.
func (c *Conn) PutTurn(ctx context.Context, t turnlog.Turn) (bool, error) {
	args, err := turnRow(t)
	if err != nil {
		return false, err
	}
	res, err := c.exec(ctx, insertTurn, args...)
	if err != nil {
		return false, fmt.Errorf("store: put turn: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// PutTurns writes a batch of turns in one transaction; returns how many were new.
func (c *Conn) PutTurns(ctx context.Context, turns []turnlog.Turn) (int, error) {
	inserted := 0
	err := c.atomically(ctx, func(c *Conn) error {
		for _, t := range turns {
			ok, err := c.PutTurn(ctx, t)
			if err != nil {
				return err
			}
			if ok {
				inserted++
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return inserted, nil
}

// likePattern turns a substring into LIKE … ESCAPE '\': pattern characters from the input are literal.
func likePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(strings.ToLower(s)) + "%"
}

// ListTurns returns turns newest first, by the filters q; Limit ≤ 0 or above 200 means 200.
func (c *Conn) ListTurns(ctx context.Context, q turnlog.Query) ([]turnlog.Turn, error) {
	limit := q.Limit
	if limit <= 0 || limit > maxTurnsPage {
		limit = maxTurnsPage
	}
	var where []string
	var args []any
	if !q.Before.IsZero() {
		where, args = append(where, "at < ?"), append(args, q.Before.UnixNano())
	}
	if q.DeviceID != "" {
		where, args = append(where, "device_id = ?"), append(args, q.DeviceID)
	}
	if q.Route != "" {
		where, args = append(where, "route = ?"), append(args, q.Route)
	}
	if q.SpeakerID != "" {
		where, args = append(where, "speaker_id = ?"), append(args, q.SpeakerID)
	}
	if q.Q != "" {
		where, args = append(where, `search LIKE ? ESCAPE '\'`), append(args, likePattern(q.Q))
	}
	query := "SELECT body FROM turns"
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY at DESC, id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := c.query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list turns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []turnlog.Turn
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var t turnlog.Turn
		if err := json.Unmarshal([]byte(body), &t); err != nil {
			continue // a broken row must not fail the whole list
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetTurn returns a turn by id; nil, nil when there is none.
func (c *Conn) GetTurn(ctx context.Context, id string) (*turnlog.Turn, error) {
	var body string
	err := c.queryRow(ctx, `SELECT body FROM turns WHERE id = ?`, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: get turn: %w", err)
	}
	var t turnlog.Turn
	if err := json.Unmarshal([]byte(body), &t); err != nil {
		return nil, fmt.Errorf("store: turn %s: %w", id, err)
	}
	return &t, nil
}

// DeleteTurnsBefore deletes turns older than before; returns how many were deleted.
func (c *Conn) DeleteTurnsBefore(ctx context.Context, before time.Time) (int64, error) {
	res, err := c.exec(ctx, `DELETE FROM turns WHERE at < ?`, before.UnixNano())
	if err != nil {
		return 0, fmt.Errorf("store: delete turns: %w", err)
	}
	return res.RowsAffected()
}

// CountTurns returns how many turns the log holds.
func (c *Conn) CountTurns(ctx context.Context) (int, error) {
	var n int
	err := c.queryRow(ctx, `SELECT COUNT(*) FROM turns`).Scan(&n)
	return n, err
}

// TurnJournal is the database's turn log as turnlog.Store and turnlog.Recorder (the hub).
type TurnJournal struct {
	c *Conn
}

// Turns returns this database's turn log.
func (s *Store) Turns() *TurnJournal { return &TurnJournal{c: &s.Conn} }

// Name is database (the store field in UI responses).
func (j *TurnJournal) Name() string { return "database" }

// List returns turns newest first.
func (j *TurnJournal) List(ctx context.Context, q turnlog.Query) ([]turnlog.Turn, error) {
	return j.c.ListTurns(ctx, q)
}

// Get returns a turn by id.
func (j *TurnJournal) Get(ctx context.Context, id string) (*turnlog.Turn, error) {
	return j.c.GetTurn(ctx, id)
}

// Put writes a finished turn.
func (j *TurnJournal) Put(ctx context.Context, t turnlog.Turn) (bool, error) {
	return j.c.PutTurn(ctx, t)
}

// Prune deletes turns older than keep from now; keep ≤ 0 keeps everything.
func (j *TurnJournal) Prune(ctx context.Context, keep time.Duration, now time.Time) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	return j.c.DeleteTurnsBefore(ctx, now.Add(-keep))
}

// RunRetention runs Prune at startup and then every every while ctx is alive; what was deleted goes to the log.
func (j *TurnJournal) RunRetention(ctx context.Context, keep, every time.Duration, logf func(deleted int64, err error)) {
	if keep <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		n, err := j.Prune(ctx, keep, time.Now())
		if logf != nil && (n > 0 || err != nil) {
			logf(n, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
