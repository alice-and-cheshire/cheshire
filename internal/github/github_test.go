package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateIssue(t *testing.T) {
	var got Issue
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/owner-1/repo.x/issues" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer tok-123" || r.Header.Get("User-Agent") != "cheshire-hub/test" ||
			r.Header.Get("X-GitHub-Api-Version") == "" {
			t.Errorf("headers %v", r.Header)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"number": 7, "html_url": "https://github.com/owner-1/repo.x/issues/7"}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL + "/", Token: "tok-123", UserAgent: "cheshire-hub/test"}
	created, err := c.CreateIssue(context.Background(), "owner-1/repo.x", Issue{Title: "T", Body: "B", Labels: []string{"from-speaker"}})
	if err != nil || created.Number != 7 || created.URL != "https://github.com/owner-1/repo.x/issues/7" || created.LabelsDropped {
		t.Fatalf("%+v %v", created, err)
	}
	if got.Title != "T" || got.Body != "B" || len(got.Labels) != 1 {
		t.Fatalf("sent %+v", got)
	}
}

func TestLabelsRetriedWithout(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var in Issue
		_ = json.NewDecoder(r.Body).Decode(&in)
		if len(in.Labels) > 0 {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message": "Validation Failed"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"number": 1, "html_url": "https://github.com/o/r/issues/1"}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "t"}
	created, err := c.CreateIssue(context.Background(), "o/r", Issue{Title: "T", Labels: []string{"nope"}})
	if err != nil || !created.LabelsDropped || calls != 2 {
		t.Fatalf("%+v %v calls=%d", created, err, calls)
	}
}

func TestRefusals(t *testing.T) {
	for _, status := range []int{401, 403, 404, 410, 500} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			if status != 500 {
				_, _ = w.Write([]byte(`{"message": "Bad credentials"}`))
			}
		}))
		c := &Client{BaseURL: srv.URL, Token: "secret-token-value"}
		_, err := c.CreateIssue(context.Background(), "o/r", Issue{Title: "T"})
		var ge *Error
		if !errors.As(err, &ge) || ge.Status != status || strings.Contains(err.Error(), "secret-token-value") {
			t.Fatalf("%d: %v", status, err)
		}
		srv.Close()
	}
}

func TestBadInput(t *testing.T) {
	c := &Client{Token: "t"}
	if _, err := c.CreateIssue(context.Background(), "not a repo", Issue{}); err == nil {
		t.Fatal("bad repo accepted")
	}
	if _, err := (&Client{}).CreateIssue(context.Background(), "o/r", Issue{}); err == nil {
		t.Fatal("no token accepted")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`not json`))
	}))
	defer srv.Close()
	if _, err := (&Client{BaseURL: srv.URL, Token: "t"}).CreateIssue(context.Background(), "o/r", Issue{}); err == nil {
		t.Fatal("garbage accepted")
	}
	srv.Close()
	if _, err := (&Client{BaseURL: srv.URL, Token: "t"}).CreateIssue(context.Background(), "o/r", Issue{}); err == nil {
		t.Fatal("closed server accepted")
	}
}
