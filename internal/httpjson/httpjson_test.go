package httpjson

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Responses are the same bytes and headers the per-API copies wrote.
func TestWrite(t *testing.T) {
	rec := httptest.NewRecorder()
	Error(rec, http.StatusConflict, "taken")
	if rec.Code != http.StatusConflict || rec.Body.String() != "{\"error\":\"taken\"}\n" ||
		rec.Header().Get("Content-Type") != "application/json; charset=utf-8" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("error: %d %q %v", rec.Code, rec.Body, rec.Header())
	}
	rec = httptest.NewRecorder()
	OK(rec)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"ok\":true}\n" {
		t.Fatalf("ok: %d %q", rec.Code, rec.Body)
	}
}

func TestRead(t *testing.T) {
	var v struct{ Name string }
	read := func(body string, limit int64, prefix string) (*httptest.ResponseRecorder, bool) {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		if prefix == "" {
			return rec, Read(rec, r, &v, limit)
		}
		return rec, ReadWith(rec, r, &v, limit, prefix)
	}
	if _, ok := read(`{"Name":"cat"}`, 64, ""); !ok || v.Name != "cat" {
		t.Fatalf("read: %v %+v", ok, v)
	}
	if rec, ok := read(`{"Age":3}`, 64, ""); ok || rec.Code != http.StatusBadRequest ||
		!strings.HasPrefix(rec.Body.String(), `{"error":"некорректный JSON: json: unknown field`) {
		t.Fatalf("unknown field: %v %q", ok, rec.Body)
	}
	if rec, ok := read(`{"Name":"`+strings.Repeat("x", 100)+`"}`, 16, "bad request body: "); ok ||
		!strings.Contains(rec.Body.String(), `"bad request body: http: request body too large"`) {
		t.Fatalf("limit: %v %q", ok, rec.Body)
	}
}

// POST must be JSON and same-site; GET passes through.
func TestGuard(t *testing.T) {
	h := Guard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { OK(w) }))
	for _, c := range []struct {
		method, ct, site string
		code             int
	}{
		{"GET", "", "cross-site", http.StatusOK},
		{"POST", "application/json", "same-origin", http.StatusOK},
		{"POST", "application/json; charset=utf-8", "", http.StatusOK},
		{"POST", "application/json", "cross-site", http.StatusForbidden},
		{"POST", "text/plain", "", http.StatusUnsupportedMediaType},
		{"POST", "", "", http.StatusUnsupportedMediaType},
	} {
		r := httptest.NewRequest(c.method, "/", strings.NewReader("{}"))
		if c.ct != "" {
			r.Header.Set("Content-Type", c.ct)
		}
		if c.site != "" {
			r.Header.Set("Sec-Fetch-Site", c.site)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != c.code {
			t.Errorf("%+v: %d %s", c, rec.Code, rec.Body)
		}
	}
}
