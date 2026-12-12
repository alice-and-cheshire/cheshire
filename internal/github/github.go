// Package github is the small part of the GitHub REST API the hub needs: opening an issue
// (POST /repos/{owner}/{repo}/issues) for a problem report. The standard library is enough for one
// call, so there is no SDK. The token is a fine-grained personal access token with "Issues: Read and
// write" on the repository (or a classic one with public_repo for someone else's public
// repository); it is sent only to the API's base URL and never appears in an error.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// DefaultBaseURL is the public GitHub API.
const DefaultBaseURL = "https://api.github.com"

// Client opens issues.
type Client struct {
	// BaseURL is DefaultBaseURL unless set (tests, GitHub Enterprise).
	BaseURL string
	Token   string
	// HTTP is http.DefaultClient with a 30 s timeout unless set.
	HTTP *http.Client
	// UserAgent identifies the hub (GitHub refuses requests without one).
	UserAgent string
}

// Issue is what goes into a new issue.
type Issue struct {
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Labels []string `json:"labels,omitempty"`
}

// Created is the new issue.
type Created struct {
	Number int    `json:"number"`
	URL    string `json:"html_url"`
	// LabelsDropped: GitHub refused the labels (they do not exist and the token may not create
	// them), and the issue was opened without them.
	LabelsDropped bool `json:"-"`
}

// Error is a refusal by GitHub: the status and its message, without the token or the request.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	hint := ""
	switch e.Status {
	case http.StatusUnauthorized:
		hint = ": the token is wrong or expired"
	case http.StatusForbidden, http.StatusNotFound:
		hint = ": the token has no Issues write access to this repository, or it does not exist"
	case http.StatusGone:
		hint = ": issues are turned off in this repository"
	}
	return fmt.Sprintf("github: %d %s%s", e.Status, e.Message, hint)
}

var repoRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}$`)

// ValidRepo reports whether repo is "owner/name".
func ValidRepo(repo string) bool { return repoRe.MatchString(repo) }

// CreateIssue opens an issue in repo ("owner/name"). If GitHub rejects the labels (422), it
// tries once more without them.
func (c *Client) CreateIssue(ctx context.Context, repo string, issue Issue) (Created, error) {
	if !ValidRepo(repo) {
		return Created{}, fmt.Errorf("github: repository %q is not owner/name", repo)
	}
	if strings.TrimSpace(c.Token) == "" {
		return Created{}, errors.New("github: no token")
	}
	created, err := c.post(ctx, repo, issue)
	var ge *Error
	if len(issue.Labels) > 0 && errors.As(err, &ge) && ge.Status == http.StatusUnprocessableEntity {
		issue.Labels = nil
		created, err = c.post(ctx, repo, issue)
		created.LabelsDropped = err == nil
	}
	return created, err
}

func (c *Client) post(ctx context.Context, repo string, issue Issue) (Created, error) {
	body, err := json.Marshal(issue)
	if err != nil {
		return Created{}, err
	}
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/repos/"+repo+"/issues", bytes.NewReader(body))
	if err != nil {
		return Created{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Content-Type", "application/json")
	ua := c.UserAgent
	if ua == "" {
		ua = "cheshire-hub"
	}
	req.Header.Set("User-Agent", ua)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		// The URL holds no secret; the error of http.Client names only it.
		return Created{}, fmt.Errorf("github: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusCreated {
		var msg struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &msg)
		if msg.Message == "" {
			msg.Message = http.StatusText(resp.StatusCode)
		}
		return Created{}, &Error{Status: resp.StatusCode, Message: msg.Message}
	}
	var out Created
	if err := json.Unmarshal(raw, &out); err != nil || out.URL == "" {
		return Created{}, fmt.Errorf("github: unexpected answer to a created issue")
	}
	return out, nil
}
