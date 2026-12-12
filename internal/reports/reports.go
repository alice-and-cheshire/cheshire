// Package reports holds the record of a problem report: what a person complained about by voice
// («пожалуйся разработчикам, что…») or an admin from a turn page, built into a GitHub issue for
// the project (internal/hub/reporting builds and sends it, internal/store/reportstore keeps it).
//
// A kernel package: the store adapter and the hub both name the record, so it lives below both and
// imports nothing of the module. Only scrubbed text ever reaches a Report: the raw complaint and the
// turns it came from stay where they were (the turn journal).
package reports

import (
	"context"
	"errors"
	"time"
)

// Status is where a report is in its life.
type Status string

const (
	// Draft waits for an admin to read it and press «Отправить» (CHESHIRE_ISSUES_REVIEW=true).
	Draft Status = "draft"
	// Sent is an issue on GitHub: IssueURL points to it.
	Sent Status = "sent"
	// Failed: delivery failed (Error says why); an admin may edit it and send again.
	Failed Status = "failed"
	// Discarded: an admin decided it is not worth an issue.
	Discarded Status = "discarded"
)

// Valid reports whether s is one of the statuses above.
func (s Status) Valid() bool {
	switch s {
	case Draft, Sent, Failed, Discarded:
		return true
	}
	return false
}

// Editable reports whether a report in this status can still be edited and sent.
func (s Status) Editable() bool { return s == Draft || s == Failed }

// Source says who started a report.
const (
	SourceVoice = "voice"
	SourceUI    = "ui"
)

// Report is one problem report.
type Report struct {
	ID        string
	CreatedAt time.Time
	UpdatedAt time.Time
	// Station is the station's name for the admin's list ("" for a report without one).
	Station string
	// Source is SourceVoice or SourceUI; TurnID is the turn the report was made from, if any.
	Source string
	TurnID string
	Status Status
	// Complaint is the person's words after scrubbing.
	Complaint string
	// Title and Body are the issue as it goes (or went) to GitHub.
	Title string
	Body  string
	// IssueURL is the created issue (Sent); Error is why delivery failed (Failed).
	IssueURL string
	Error    string
}

// ErrNotFound: no report with this id.
var ErrNotFound = errors.New("report not found")

// Store keeps reports. Put inserts or replaces by ID.
type Store interface {
	PutReport(ctx context.Context, r Report) error
	// GetReport returns ErrNotFound when there is none.
	GetReport(ctx context.Context, id string) (Report, error)
	// ListReports returns the newest first, at most limit (≤ 0: all).
	ListReports(ctx context.Context, limit int) ([]Report, error)
	DeleteReport(ctx context.Context, id string) error
}
