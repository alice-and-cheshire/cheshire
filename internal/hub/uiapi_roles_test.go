package hub

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/people"
)

func asUser(u *auth.User, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u != nil {
			r = r.WithContext(auth.WithUser(r.Context(), *u))
		}
		next.ServeHTTP(w, r)
	})
}

// A member controls stations and sees only their own person; not the journal, logs or updates.
func TestUIRoles(t *testing.T) {
	h, _, _ := newUIHub(t)
	glasha, _ := h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	fedya, _ := h.turn.voices.people.Voices.Add("Федя", "", [][]float32{print32(5, 6, 0.1)})
	member := asUser(&auth.User{ID: "u1", Role: auth.RoleMember, PersonID: glasha.ID}, h.uiHandler())
	stranger := asUser(&auth.User{ID: "u2", Role: auth.RoleMember}, h.uiHandler())
	nobody := asUser(nil, h.uiHandler())

	for path, want := range map[string]int{"/ui/api/overview": 200, "/ui/api/turns": 403, "/ui/api/logs": 403, "/ui/api/voices": 200} {
		if rec := uiGet(t, member, path); rec.Code != want {
			t.Errorf("member GET %s: %d, want %d", path, rec.Code, want)
		}
	}
	if rec := uiGet(t, nobody, "/ui/api/overview"); rec.Code != 401 {
		t.Fatalf("without a user: %d", rec.Code)
	}
	if rec := uiPost(t, member, "/ui/api/update", `{"device_id":"`+testDevice+`"}`); rec.Code != 403 {
		t.Fatalf("update by a member: %d", rec.Code)
	}

	var got struct {
		Profiles []people.VoiceSummary `json:"profiles"`
	}
	_ = json.Unmarshal(uiGet(t, member, "/ui/api/voices").Body.Bytes(), &got)
	if len(got.Profiles) != 1 || got.Profiles[0].ID != glasha.ID {
		t.Fatalf("the member sees: %+v", got.Profiles)
	}
	_ = json.Unmarshal(uiGet(t, stranger, "/ui/api/voices").Body.Bytes(), &got)
	if len(got.Profiles) != 0 {
		t.Fatalf("sees without a link: %+v", got.Profiles)
	}
	if rec := uiPost(t, member, "/ui/api/voices/child", `{"id":"`+fedya.ID+`","child":true}`); rec.Code != 403 {
		t.Fatalf("someone else's flag: %d", rec.Code)
	}
	if rec := uiPost(t, member, "/ui/api/voices/delete", `{"id":"`+fedya.ID+`"}`); rec.Code != 403 {
		t.Fatalf("someone else's deletion: %d", rec.Code)
	}
	if rec := uiPost(t, member, "/ui/api/voices/child", `{"id":"`+glasha.ID+`","child":true}`); rec.Code != 200 {
		t.Fatalf("own flag: %d %s", rec.Code, rec.Body)
	}
	// A member cannot take child mode off themselves: the parents decide that.
	if rec := uiPost(t, member, "/ui/api/voices/child", `{"id":"`+glasha.ID+`","child":false}`); rec.Code != 403 {
		t.Fatalf("the member cleared their own child flag: %d", rec.Code)
	}
	if p, _ := h.turn.voices.people.Voices.Get(glasha.ID); !p.Child {
		t.Fatal("child flag cleared")
	}
	if rec := uiPost(t, member, "/ui/api/voices/enroll", `{"device_id":"`+testDevice+`","name":"Федя"}`); rec.Code != 403 {
		t.Fatalf("someone else's voice recording: %d", rec.Code)
	}
	if rec := uiPost(t, stranger, "/ui/api/voices/enroll", `{"device_id":"`+testDevice+`","name":"Кто-то"}`); rec.Code != 403 {
		t.Fatalf("recording without a link: %d", rec.Code)
	}
	if _, ok := h.turn.voices.people.Voices.Get(fedya.ID); !ok {
		t.Fatal("someone else's profile deleted")
	}
}
