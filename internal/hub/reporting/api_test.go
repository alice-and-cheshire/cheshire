package reporting

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

type apiFixture struct {
	*fixture
	mux *http.ServeMux
}

func newAPI(t *testing.T, role auth.Role) *apiFixture {
	f := &apiFixture{fixture: newFixture(t), mux: http.NewServeMux()}
	protect := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "u1", Role: role})))
		})
	}
	f.svc.Mount(f.mux, protect)
	return f
}

func (f *apiFixture) do(t *testing.T, method, path, body string, out any) int {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if out != nil {
		_ = json.Unmarshal(w.Body.Bytes(), out)
	}
	return w.Code
}

func TestAPIFlow(t *testing.T) {
	f := newAPI(t, auth.RoleAdmin)
	f.src[settings.IssuesReview] = "true"
	f.addTurns()

	var list ReportsList
	if code := f.do(t, "GET", "/ui/api/reports", "", &list); code != 200 || !list.Configured || !list.Review ||
		list.Repo != settings.DefaultIssues || list.Reports == nil {
		t.Fatalf("%d %+v", code, list)
	}
	var v ReportView
	if code := f.do(t, "POST", "/ui/api/reports/create", `{"turn_id":"T1","comment":"лампа не включилась"}`, &v); code != 200 ||
		v.Status != "draft" || !v.Editable || v.TurnID != "T1" {
		t.Fatalf("create: %d %+v", code, v)
	}
	clean(t, "created view", v.Title+v.Body+v.Complaint)
	if code := f.do(t, "GET", "/ui/api/reports/"+v.ID, "", &v); code != 200 || v.Status != "draft" {
		t.Fatalf("get: %d", code)
	}
	if code := f.do(t, "POST", "/ui/api/reports/save", `{"id":"`+v.ID+`","title":"New title","body":"New body"}`, &v); code != 200 ||
		v.Title != "New title" {
		t.Fatalf("save: %d %+v", code, v)
	}
	f.gh.status = 403
	var failed struct {
		Error  string     `json:"error"`
		Report ReportView `json:"report"`
	}
	if code := f.do(t, "POST", "/ui/api/reports/send", `{"id":"`+v.ID+`"}`, &failed); code != 502 ||
		failed.Report.Status != "failed" || !failed.Report.Editable {
		t.Fatalf("send failing: %d %+v", code, failed)
	}
	f.gh.status = 0
	if code := f.do(t, "POST", "/ui/api/reports/send", `{"id":"`+v.ID+`"}`, &v); code != 200 || v.Status != "sent" || v.IssueURL == "" {
		t.Fatalf("send: %d %+v", code, v)
	}
	if code := f.do(t, "POST", "/ui/api/reports/discard", `{"id":"`+v.ID+`"}`, nil); code != 400 {
		t.Fatalf("discard sent: %d", code)
	}
	if code := f.do(t, "POST", "/ui/api/reports/delete", `{"id":"`+v.ID+`"}`, nil); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if code := f.do(t, "GET", "/ui/api/reports/"+v.ID, "", nil); code != 404 {
		t.Fatalf("deleted: %d", code)
	}
}

func TestAPIErrors(t *testing.T) {
	f := newAPI(t, auth.RoleAdmin)
	f.addTurns()
	for _, c := range []struct {
		path, body string
		code       int
	}{
		{"/ui/api/reports/create", `{}`, 400},
		{"/ui/api/reports/create", `{"turn_id":"T2"}`, 403},
		{"/ui/api/reports/create", `{"turn_id":"nope"}`, 404},
		{"/ui/api/reports/save", `{"id":"nope","title":"t"}`, 404},
		{"/ui/api/reports/send", `{"id":"nope"}`, 404},
		{"/ui/api/reports/discard", `{"id":"nope"}`, 404},
		{"/ui/api/reports/delete", `{"id":"nope"}`, 404},
		{"/ui/api/reports/delete", `not json`, 400},
	} {
		if code := f.do(t, "POST", c.path, c.body, nil); code != c.code {
			t.Errorf("%s %s: %d, want %d", c.path, c.body, code, c.code)
		}
	}
	// A draft without a token: sending says what to set up.
	delete(f.src, settings.GitHubToken)
	var v ReportView
	if code := f.do(t, "POST", "/ui/api/reports/create", `{"turn_id":"T1"}`, &v); code != 200 || v.Status != "draft" {
		t.Fatalf("draft without a token: %d %+v", code, v)
	}
	var e map[string]any
	if code := f.do(t, "POST", "/ui/api/reports/send", `{"id":"`+v.ID+`"}`, &e); code != 409 ||
		!strings.Contains(e["error"].(string), "GitHub") {
		t.Fatalf("send without a token: %d %v", code, e)
	}
	if code := f.do(t, "POST", "/ui/api/reports/discard", `{"id":"`+v.ID+`"}`, &v); code != 200 || v.Status != "discarded" || v.Editable {
		t.Fatalf("discard: %d %+v", code, v)
	}
}

// Reports hold what people said: members do not see them.
func TestAPIAdminOnly(t *testing.T) {
	f := newAPI(t, auth.RoleMember)
	if code := f.do(t, "GET", "/ui/api/reports", "", nil); code != 403 {
		t.Fatalf("member: %d", code)
	}
}
