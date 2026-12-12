package reporting

// views.go — the JSON of the reports API (docs/ui-api.md, "Problem reports"); web/ gets its types
// from here (make ui-types, tygo.yaml).

import "time"

// ReportView — one report for the «Жалобы» page.
type ReportView struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Station   string    `json:"station,omitempty"`
	// Source — voice | ui.
	Source string `json:"source"`
	TurnID string `json:"turn_id,omitempty"`
	// Status — draft | sent | failed | discarded.
	Status    string `json:"status"`
	Complaint string `json:"complaint,omitempty"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	IssueURL  string `json:"issue_url,omitempty"`
	Error     string `json:"error,omitempty"`
	// Editable — a draft or a failed report: it can be edited, sent or discarded.
	Editable bool `json:"editable"`
}

// ReportsList — GET /ui/api/reports.
type ReportsList struct {
	Reports []ReportView `json:"reports"`
	// Configured — a GitHub token is set: reports can be sent.
	Configured bool `json:"configured"`
	// Review — CHESHIRE_ISSUES_REVIEW: new reports wait for an admin.
	Review bool   `json:"review"`
	Repo   string `json:"repo"`
}

// CreateRequest — POST /ui/api/reports/create: a report from a turn.
type CreateRequest struct {
	TurnID  string `json:"turn_id"`
	Comment string `json:"comment,omitempty"`
}

// SaveRequest — POST /ui/api/reports/save: an edit of a draft.
type SaveRequest struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

// IDRequest — POST /ui/api/reports/send, discard, delete.
type IDRequest struct {
	ID string `json:"id"`
}
