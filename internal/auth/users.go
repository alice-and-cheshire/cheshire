package auth

// users.go: the "Users" page (administrators only): list, create, edit the role, the link to a
// person, the password and disabling, delete. At least one enabled administrator always remains:
// otherwise nobody could sign in to the UI with rights again (recovery only through
// cheshire-hub user).

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
)

// ErrLastAdmin: the edit would leave the hub without an administrator.
// UI text: "at least one enabled administrator is required".
var ErrLastAdmin = errors.New("нужен хотя бы один включённый администратор")

// uiUser is a user for the UI: without the password hash.
type uiUser struct {
	ID          string       `json:"id"`
	Username    string       `json:"username"`
	DisplayName string       `json:"display_name"`
	Role        Role         `json:"role"`
	PersonID    string       `json:"person_id,omitempty"`
	Disabled    bool         `json:"disabled"`
	Password    bool         `json:"password"`
	OIDC        []uiIdentity `json:"oidc"`
	Self        bool         `json:"self"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
}

type uiIdentity struct {
	Issuer string `json:"issuer"`
	Email  string `json:"email,omitempty"`
}

func (s *Service) handleUsers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	me, _ := UserFrom(ctx)
	list, err := s.b.Users.ListUsers(ctx)
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	people, err := s.b.People.People(ctx)
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]uiUser, 0, len(list))
	for _, a := range list {
		u := uiUser{ID: a.ID, Username: a.Username, DisplayName: a.DisplayName, Role: a.Role, PersonID: a.PersonID,
			Disabled: a.Disabled, Password: a.PasswordHash != "", OIDC: []uiIdentity{}, Self: a.ID == me.ID,
			CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt}
		ids, err := s.b.Identities.ListIdentities(ctx, a.ID)
		if err != nil {
			httpjson.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, id := range ids {
			u.OIDC = append(u.OIDC, uiIdentity{Issuer: id.Issuer, Email: id.Email})
		}
		out = append(out, u)
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"users": out, "people": people, "oidc": s.oidc != nil, "password_login": s.password})
}

// handleUserSave creates (empty id) or edits a user. An empty password means "do not change" (a
// new user then has no password and signs in only through OIDC). Changing the password or the
// role, or disabling, closes the user's sessions.
func (s *Service) handleUserSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID          string `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Role        Role   `json:"role"`
		PersonID    string `json:"person_id"`
		Disabled    bool   `json:"disabled"`
		Password    string `json:"password"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	ctx := r.Context()
	req.Username = strings.TrimSpace(req.Username)
	switch {
	case req.Username == "" || len(req.Username) > 64 || strings.ContainsAny(req.Username, " :/\t\n"):
		httpjson.Error(w, http.StatusBadRequest, "имя: непустое, до 64 знаков, без пробелов, «:» и «/»")
		return
	case !req.Role.Valid():
		httpjson.Error(w, http.StatusBadRequest, "роль: admin или member")
		return
	case len(req.DisplayName) > 100:
		httpjson.Error(w, http.StatusBadRequest, "отображаемое имя длиннее 100 знаков")
		return
	}
	if req.PersonID != "" {
		ok, err := s.b.People.PersonExists(ctx, req.PersonID)
		if err != nil || !ok {
			httpjson.Error(w, http.StatusBadRequest, "нет такого человека")
			return
		}
	}
	if req.Password != "" {
		if !s.password {
			// A password nobody can sign in with is just an extra secret in the database; the
			// break-glass path is CHESHIRE_PASSWORD_LOGIN or `cheshire-hub user passwd`.
			httpjson.Error(w, http.StatusForbidden, "вход по паролю выключен: пароль не задать")
			return
		}
		if err := CheckPasswordPolicy(req.Password); err != nil {
			httpjson.Error(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	me, _ := UserFrom(ctx)
	a := Account{Username: req.Username, DisplayName: strings.TrimSpace(req.DisplayName), Role: req.Role,
		PersonID: req.PersonID, Disabled: req.Disabled}
	if req.ID == "" {
		created, err := s.createUser(ctx, a, req.Password)
		if err != nil {
			writeSaveError(w, err)
			return
		}
		s.log.Info("auth: user created", "user", created.Username, "role", string(created.Role), "by", me.ID)
		httpjson.Write(w, http.StatusOK, map[string]any{"ok": true, "id": created.ID})
		return
	}
	old, err := s.b.Users.UserByID(ctx, req.ID)
	if err != nil {
		httpjson.Error(w, http.StatusNotFound, "нет такого пользователя")
		return
	}
	a.ID, a.PasswordHash, a.CreatedAt = old.ID, old.PasswordHash, old.CreatedAt
	if req.Password != "" {
		if a.PasswordHash, err = HashPassword(req.Password); err != nil {
			httpjson.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := s.keepsAdmin(ctx, a.ID, &a); err != nil {
		httpjson.Error(w, http.StatusConflict, err.Error())
		return
	}
	if err := s.b.Users.UpdateUser(ctx, a); err != nil {
		writeSaveError(w, err)
		return
	}
	if a.Disabled || a.Role != old.Role || req.Password != "" {
		_ = s.b.Sessions.DeleteUserSessions(ctx, a.ID)
	}
	s.log.Info("auth: user updated", "user", a.Username, "role", string(a.Role), "disabled", a.Disabled,
		"password_changed", req.Password != "", "by", me.ID)
	httpjson.Write(w, http.StatusOK, map[string]any{"ok": true, "id": a.ID})
}

func (s *Service) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	ctx := r.Context()
	me, _ := UserFrom(ctx)
	if req.ID == me.ID {
		httpjson.Error(w, http.StatusConflict, "себя удалить нельзя")
		return
	}
	a, err := s.b.Users.UserByID(ctx, req.ID)
	if err != nil {
		httpjson.Error(w, http.StatusNotFound, "нет такого пользователя")
		return
	}
	if err := s.keepsAdmin(ctx, a.ID, nil); err != nil {
		httpjson.Error(w, http.StatusConflict, err.Error())
		return
	}
	if err := s.b.Users.DeleteUser(ctx, a.ID); err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log.Info("auth: user deleted", "user", a.Username, "by", me.ID)
	httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
}

// keepsAdmin reports whether an enabled administrator remains after user id is replaced by next
// (nil for a deletion).
func (s *Service) keepsAdmin(ctx context.Context, id string, next *Account) error {
	list, err := s.b.Users.ListUsers(ctx)
	if err != nil {
		return err
	}
	for _, a := range list {
		if a.ID == id {
			if next == nil {
				continue
			}
			a = *next
		}
		if a.Role == RoleAdmin && !a.Disabled {
			return nil
		}
	}
	return ErrLastAdmin
}

// writeSaveError: a taken name is 409, everything else 400.
func writeSaveError(w http.ResponseWriter, err error) {
	if strings.Contains(err.Error(), "already exists") {
		httpjson.Error(w, http.StatusConflict, "такое имя уже занято")
		return
	}
	httpjson.Error(w, http.StatusBadRequest, err.Error())
}
