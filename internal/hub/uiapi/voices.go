// voices.go — People: voice profiles, recording, the child flag, memory and deletion
// (docs/ui-api.md). Out go names, the number of utterances and what the person asked to remember
// about themselves; there are no fingerprints in the responses. A member (auth.RoleMember) sees and
// edits only the person their user is linked to; an admin sees everyone.
package uiapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/people"
)

// errNotYours — a member touches someone else's person. Russian: the UI shows it verbatim.
var errNotYours = errors.New("это не ваш профиль")

// personAllowed — the request's user may see and edit person id.
func personAllowed(r *http.Request, id string) bool {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		return false
	}
	if u.Role == auth.RoleAdmin {
		return true
	}
	return id != "" && id == u.PersonID
}

// denyPerson — 403 if person id is not the request user's.
func denyPerson(w http.ResponseWriter, r *http.Request, id string) bool {
	if personAllowed(r, id) {
		return false
	}
	httpjson.Error(w, http.StatusForbidden, errNotYours.Error())
	return true
}

// voice — a profile on the People page.
type voice struct {
	people.VoiceSummary
	// Facts — what the person asked to remember about themselves (internal/people, memory.go), oldest first.
	Facts []people.Fact `json:"facts"`
	// LastSeen — when they were last recognised in an agent turn; omitted if never.
	LastSeen *time.Time `json:"last_seen,omitempty"`
}

func (a *api) handleVoices(w http.ResponseWriter, r *http.Request) {
	vs := a.p.Read.Voices()
	profiles := []voice{}
	for _, p := range a.p.Voices.List() {
		if !personAllowed(r, p.ID) {
			continue
		}
		v := voice{VoiceSummary: p, Facts: a.p.Memory.Facts(p.ID)}
		if v.Facts == nil {
			v.Facts = []people.Fact{}
		}
		if at := a.p.Memory.LastSeen(p.ID); !at.IsZero() {
			v.LastSeen = new(at.UTC())
		}
		profiles = append(profiles, v)
	}
	httpjson.Write(w, http.StatusOK, map[string]any{
		"profiles": profiles, "enrollments": vs.Enrollments,
		"threshold": vs.Threshold, "margin": vs.Margin, "samples_needed": vs.SamplesNeeded,
		"child_score": vs.ChildScore, "child_by_voice": vs.ChildByVoice,
	})
}

func (a *api) handleVoiceEnroll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
		Name     string `json:"name"`
		Rewrite  bool   `json:"rewrite"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	// A member records only their own voice: the name is their person's, whatever came in the request.
	if u, _ := auth.UserFrom(r.Context()); u.Role != auth.RoleAdmin {
		p, ok := a.p.Voices.Get(u.PersonID)
		if u.PersonID == "" || !ok {
			httpjson.Error(w, http.StatusForbidden, "пользователь не связан с человеком: попросите администратора")
			return
		}
		if req.Name != "" && !strings.EqualFold(strings.TrimSpace(req.Name), p.Name) {
			httpjson.Error(w, http.StatusForbidden, errNotYours.Error())
			return
		}
		req.Name = p.Name
	}
	// A bad name gives 400 (the port returns it WithStatus), an offline station and the rest 409.
	if err := a.p.Enroller.StartEnrollment(r.Context(), req.DeviceID, req.Name, req.Rewrite); err != nil {
		writeErr(w, err, http.StatusConflict)
		return
	}
	httpjson.OK(w)
}

func (a *api) handleVoiceCancel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if !a.p.Enroller.CancelEnrollment(req.DeviceID) {
		httpjson.Error(w, http.StatusNotFound, "записи на этой станции нет")
		return
	}
	httpjson.OK(w)
}

// handleVoiceDelete — forgets a person: voice, memory and the labels of their schedules.
func (a *api) handleVoiceDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !httpjson.Read(w, r, &req, maxBody) || denyPerson(w, r, req.ID) {
		return
	}
	switch err := a.p.Enroller.ForgetPerson(r.Context(), req.ID, "ui"); {
	case errors.Is(err, people.ErrNoProfile):
		httpjson.Error(w, http.StatusNotFound, err.Error())
		return
	case err != nil:
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpjson.OK(w)
}

// handleVoiceChild — a profile's "child" flag: its turns go in child mode.
func (a *api) handleVoiceChild(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID    string `json:"id"`
		Child bool   `json:"child"`
	}
	if !httpjson.Read(w, r, &req, maxBody) || denyPerson(w, r, req.ID) {
		return
	}
	// The flag turns on the agent's child guard (locks, purchases, adult search), and the parents
	// take it off: a member can only turn it on for themselves, an admin turns it off.
	if u, _ := auth.UserFrom(r.Context()); !req.Child && u.Role != auth.RoleAdmin {
		httpjson.Error(w, http.StatusForbidden, "детский режим выключает администратор")
		return
	}
	p, err := a.p.Voices.SetChild(req.ID, req.Child)
	switch {
	case errors.Is(err, people.ErrNoProfile):
		httpjson.Error(w, http.StatusNotFound, err.Error())
		return
	case err != nil:
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.log.Info("voice profile child flag", "name", p.Name, "child", p.Child, "source", "ui")
	httpjson.OK(w)
}

// handleVoiceMemoryDelete — forgets a person's fact (fact_id) or all of them (all).
func (a *api) handleVoiceMemoryDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     string `json:"id"`
		FactID string `json:"fact_id"`
		All    bool   `json:"all"`
	}
	if !httpjson.Read(w, r, &req, maxBody) || denyPerson(w, r, req.ID) {
		return
	}
	p, ok := a.p.Voices.Get(req.ID)
	if !ok {
		httpjson.Error(w, http.StatusNotFound, people.ErrNoProfile.Error())
		return
	}
	n := 1
	var err error
	switch {
	case req.All:
		n, err = a.p.Memory.ForgetAll(req.ID)
	case req.FactID != "":
		_, err = a.p.Memory.Forget(req.ID, req.FactID)
	default:
		httpjson.Error(w, http.StatusBadRequest, "нужен fact_id или all")
		return
	}
	switch {
	case errors.Is(err, people.ErrNoFact):
		httpjson.Error(w, http.StatusNotFound, err.Error())
		return
	case err != nil:
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.metrics.Features().AddPersonalMemory(r.Context(), "forgotten")
	a.log.Info("personal memory forgotten", "name", p.Name, "forgotten", n, "all", req.All,
		"facts", a.p.Memory.Count(req.ID), "source", "ui")
	httpjson.OK(w)
}

// VoiceSettings — what the People page shows besides the profiles themselves.
type VoiceSettings struct {
	Enrollments   []Enrollment
	Threshold     float64
	Margin        float64
	SamplesNeeded int
	ChildScore    float64
	ChildByVoice  bool
}
