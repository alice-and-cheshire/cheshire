package auth

// tokens_api.go: one's own API tokens, for HA (HubService.Announce) and scripts. The value is shown
// once at creation; the token acts with its owner's role.

import (
	"net/http"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
)

// maxTokens is how many tokens one user may have.
const maxTokens = 50

type uiToken struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// realUser returns the user from the database (not the anonymous administrator of off mode).
func realUser(w http.ResponseWriter, r *http.Request) (User, bool) {
	u, _ := UserFrom(r.Context())
	if u.Open || u.ID == "" {
		httpjson.Error(w, http.StatusConflict, "вход выключен (CHESHIRE_AUTH=off): токены не нужны")
		return User{}, false
	}
	return u, true
}

func (s *Service) handleTokens(w http.ResponseWriter, r *http.Request) {
	u, ok := realUser(w, r)
	if !ok {
		return
	}
	list, err := s.b.APITokens.ListAPITokens(r.Context(), u.ID)
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]uiToken, 0, len(list))
	for _, t := range list {
		out = append(out, uiToken{ID: t.ID, Name: t.Name, CreatedAt: t.CreatedAt, LastUsedAt: timePtr(t.LastUsedAt), ExpiresAt: timePtr(t.ExpiresAt)})
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"tokens": out})
}

// handleTokenCreate takes {name, days}: days 0 means it never expires.
func (s *Service) handleTokenCreate(w http.ResponseWriter, r *http.Request) {
	u, ok := realUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
		Days int    `json:"days"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 64 || req.Days < 0 || req.Days > 3650 {
		httpjson.Error(w, http.StatusBadRequest, "нужно имя до 64 знаков и срок 0..3650 дней")
		return
	}
	if list, err := s.b.APITokens.ListAPITokens(r.Context(), u.ID); err != nil || len(list) >= maxTokens {
		httpjson.Error(w, http.StatusConflict, "слишком много токенов: удалите ненужные")
		return
	}
	value := NewAPIToken()
	now := s.now()
	t := APIToken{ID: newID(), UserID: u.ID, Name: req.Name, TokenHash: HashToken(value), CreatedAt: now}
	if req.Days > 0 {
		t.ExpiresAt = now.Add(time.Duration(req.Days) * 24 * time.Hour)
	}
	if err := s.b.APITokens.CreateAPIToken(r.Context(), t); err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log.Info("auth: api token created", "user", u.ID, "token", t.ID, "name", t.Name)
	httpjson.Write(w, http.StatusOK, map[string]any{"ok": true, "id": t.ID, "token": value})
}

func (s *Service) handleTokenDelete(w http.ResponseWriter, r *http.Request) {
	u, ok := realUser(w, r)
	if !ok {
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if err := s.b.APITokens.DeleteAPIToken(r.Context(), u.ID, req.ID); err != nil {
		httpjson.Error(w, http.StatusNotFound, "нет такого токена")
		return
	}
	s.log.Info("auth: api token deleted", "user", u.ID, "token", req.ID)
	httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
}
