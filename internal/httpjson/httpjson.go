// Package httpjson is the hub's JSON-over-HTTP API plumbing: a response, an error {"error": "…"},
// {"ok": true}, body parsing and protection of POST from other sites. Every API (hub UI, login,
// providers, MCP, settings, Spotify) used to have its own copy (plan step 7); the responses are
// byte for byte the same.
package httpjson

import (
	"encoding/json"
	"mime"
	"net/http"
)

// BadJSON is the start of the error text Read returns for a body it could not parse. The web UI
// shows API errors verbatim, so the text stays Russian ("invalid JSON: ").
const BadJSON = "некорректный JSON: "

// Write sends v as JSON with the given status; the response is not cached.
func Write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Error sends {"error": text} with the given status.
func Error(w http.ResponseWriter, status int, text string) {
	Write(w, status, map[string]string{"error": text})
}

// OK — {"ok": true}.
func OK(w http.ResponseWriter) {
	Write(w, http.StatusOK, map[string]bool{"ok": true})
}

// Read parses the request body into v: at most limit bytes, unknown fields are an error. On
// failure it answers 400 {"error": "некорректный JSON: …"} and returns false.
func Read(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	return ReadWith(w, r, v, limit, BadJSON)
}

// ReadWith is Read with its own error prefix: the provider and MCP server pages word it their
// own way, and clients see the same text as before.
func ReadWith(w http.ResponseWriter, r *http.Request, v any, limit int64, badPrefix string) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		Error(w, http.StatusBadRequest, badPrefix+err.Error())
		return false
	}
	return true
}

// Guard protects POST on every JSON API of the hub: the request must not come from another site
// (Sec-Fetch-Site) and the body must be JSON (a plain form on someone else's page cannot send
// that). Other methods pass through.
func Guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && !sameSiteJSON(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameSiteJSON is Guard's check for one request: false means the response (403 or 415) is sent.
func sameSiteJSON(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		// Shown verbatim in the UI: "request from another site".
		Error(w, http.StatusForbidden, "запрос с чужого сайта")
		return false
	}
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		// Shown verbatim in the UI: "Content-Type: application/json required".
		Error(w, http.StatusUnsupportedMediaType, "нужен Content-Type: application/json")
		return false
	}
	return true
}
