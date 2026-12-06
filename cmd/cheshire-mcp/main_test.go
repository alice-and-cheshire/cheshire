package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestList(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"list"}, &out, &out); code != 0 {
		t.Fatal(code)
	}
	for _, want := range []string{"NAME", "calc", "Калькулятор"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("list misses %q:\n%s", want, out.String())
		}
	}
	if code := run([]string{"serve"}, &out, &out); code != 2 {
		t.Fatal("serve without a name")
	}
	if code := run([]string{"serve", "nope"}, &out, &out); code != 2 {
		t.Fatal("unknown server")
	}
	// Weather, currency rates, transport and the rest are external servers (docs/mcp.md).
	if code := run([]string{"serve", "weather"}, &out, &out); code != 2 {
		t.Fatal("weather is not built in any more")
	}
}

// Over HTTP with a token: 401 without it, the server's tools with it.
func TestHTTPWithToken(t *testing.T) {
	srv, err := build("calc", nil)
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(requireToken("s3cret", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)))
	defer h.Close()

	resp, err := http.Post(h.URL, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without token: %d", resp.StatusCode)
	}

	client := &http.Client{Transport: bearer{"s3cret"}}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: h.URL, HTTPClient: client}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(res.Tools) != 1 || res.Tools[0].Name != "calc" {
		t.Fatalf("tools %+v %v", res, err)
	}
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}
