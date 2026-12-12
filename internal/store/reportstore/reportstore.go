// Package reportstore keeps problem reports (internal/reports) in the hub's database, table
// reports (migration 0005). A sub-package of the store rather than more methods on store.Conn: it
// is one small aggregate that nothing else in the store touches, so it shares only the database and
// its placeholders (store.Store.DB, Rebind) and the copy list (store/copy.go).
package reportstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/reports"
	"github.com/alice-and-cheshire/cheshire/internal/store"
)

// Repo is the reports table as reports.Store.
type Repo struct {
	db     *sql.DB
	rebind func(string) string
}

// New returns the repository over st's database.
func New(st *store.Store) *Repo { return &Repo{db: st.DB(), rebind: st.Rebind} }

const columns = `id, created_at, updated_at, station, source, turn_id, status, complaint, title, body, issue_url, error`

// PutReport inserts r or replaces the row with its id.
func (r *Repo) PutReport(ctx context.Context, rep reports.Report) error {
	if rep.ID == "" {
		return errors.New("reportstore: report without id")
	}
	if !rep.Status.Valid() {
		return fmt.Errorf("reportstore: bad status %q", rep.Status)
	}
	q := `INSERT INTO reports (` + columns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET updated_at = excluded.updated_at, station = excluded.station, source = excluded.source,
turn_id = excluded.turn_id, status = excluded.status, complaint = excluded.complaint, title = excluded.title,
body = excluded.body, issue_url = excluded.issue_url, error = excluded.error`
	_, err := r.db.ExecContext(ctx, r.rebind(q), rep.ID, rep.CreatedAt.UnixMilli(), rep.UpdatedAt.UnixMilli(), rep.Station,
		rep.Source, rep.TurnID, string(rep.Status), rep.Complaint, rep.Title, rep.Body, rep.IssueURL, rep.Error)
	if err != nil {
		return fmt.Errorf("reportstore: put: %w", err)
	}
	return nil
}

type scanner interface{ Scan(...any) error }

func scan(row scanner) (reports.Report, error) {
	var rep reports.Report
	var created, updated int64
	var status string
	err := row.Scan(&rep.ID, &created, &updated, &rep.Station, &rep.Source, &rep.TurnID, &status, &rep.Complaint,
		&rep.Title, &rep.Body, &rep.IssueURL, &rep.Error)
	rep.CreatedAt, rep.UpdatedAt, rep.Status = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC(), reports.Status(status)
	return rep, err
}

// GetReport returns the report or reports.ErrNotFound.
func (r *Repo) GetReport(ctx context.Context, id string) (reports.Report, error) {
	rep, err := scan(r.db.QueryRowContext(ctx, r.rebind(`SELECT `+columns+` FROM reports WHERE id = ?`), id))
	if errors.Is(err, sql.ErrNoRows) {
		return reports.Report{}, reports.ErrNotFound
	}
	if err != nil {
		return reports.Report{}, fmt.Errorf("reportstore: get: %w", err)
	}
	return rep, nil
}

// ListReports returns the newest first; limit ≤ 0 means all.
func (r *Repo) ListReports(ctx context.Context, limit int) ([]reports.Report, error) {
	q := `SELECT ` + columns + ` FROM reports ORDER BY created_at DESC, id DESC`
	var args []any
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := r.db.QueryContext(ctx, r.rebind(q), args...)
	if err != nil {
		return nil, fmt.Errorf("reportstore: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []reports.Report
	for rows.Next() {
		rep, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("reportstore: list: %w", err)
		}
		out = append(out, rep)
	}
	return out, rows.Err()
}

// DeleteReport deletes the report; a missing one is reports.ErrNotFound.
func (r *Repo) DeleteReport(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, r.rebind(`DELETE FROM reports WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("reportstore: delete: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return reports.ErrNotFound
	}
	return nil
}
