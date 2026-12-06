package auth_test

import (
	"io"
	"log/slog"
	"regexp"
	"testing"
)

func logger(w io.Writer) *slog.Logger { return slog.New(slog.NewTextHandler(w, nil)) }

var reSetup = regexp.MustCompile(`setup_token=(\S+)`)

func setupTokenFrom(t *testing.T, log string) string {
	t.Helper()
	m := reSetup.FindStringSubmatch(log)
	if m == nil {
		t.Fatalf("no setup token in the log: %s", log)
	}
	return m[1]
}
