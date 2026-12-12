package reportstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/reports"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

func TestReportsRoundTrip(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		r := New(st)
		at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		a := reports.Report{ID: "r1", CreatedAt: at, UpdatedAt: at, Station: "Kitchen", Source: reports.SourceVoice,
			TurnID: "T1", Status: reports.Draft, Complaint: "не включила room-1", Title: "t", Body: "b"}
		b := reports.Report{ID: "r2", CreatedAt: at.Add(time.Minute), UpdatedAt: at.Add(time.Minute), Status: reports.Failed,
			Source: reports.SourceUI, Error: "github: 401"}
		for _, rep := range []reports.Report{a, b} {
			if err := r.PutReport(ctx, rep); err != nil {
				t.Fatal(err)
			}
		}
		got, err := r.GetReport(ctx, "r1")
		if err != nil || got != a {
			t.Fatalf("%+v %v", got, err)
		}
		a.Status, a.IssueURL, a.UpdatedAt = reports.Sent, "https://github.com/o/r/issues/1", at.Add(time.Hour)
		if err := r.PutReport(ctx, a); err != nil {
			t.Fatal(err)
		}
		list, err := r.ListReports(ctx, 0)
		if err != nil || len(list) != 2 || list[0].ID != "r2" || list[1] != a {
			t.Fatalf("%+v %v", list, err)
		}
		if one, _ := r.ListReports(ctx, 1); len(one) != 1 {
			t.Fatalf("limit: %+v", one)
		}
		if err := r.DeleteReport(ctx, "r2"); err != nil {
			t.Fatal(err)
		}
		if err := r.DeleteReport(ctx, "r2"); !errors.Is(err, reports.ErrNotFound) {
			t.Fatalf("delete twice: %v", err)
		}
		if _, err := r.GetReport(ctx, "r2"); !errors.Is(err, reports.ErrNotFound) {
			t.Fatalf("get deleted: %v", err)
		}
	})
}

func TestReportsRejectBadRecords(t *testing.T) {
	r := New(storetest.SQLite(t))
	if err := r.PutReport(context.Background(), reports.Report{Status: reports.Draft}); err == nil {
		t.Fatal("no id accepted")
	}
	if err := r.PutReport(context.Background(), reports.Report{ID: "x", Status: "lost"}); err == nil {
		t.Fatal("bad status accepted")
	}
}
