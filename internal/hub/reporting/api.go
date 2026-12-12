package reporting

// api.go — the «Жалобы» page and «Сообщить о проблеме» on a turn page (docs/ui-api.md): admin only,
// like the turn journal the reports come from.

import (
	"context"
	"errors"
	"net/http"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hubtools"
	"github.com/alice-and-cheshire/cheshire/internal/reports"
)

const (
	maxBody    = 256 << 10
	listLimit  = 200
	maxComment = 2000
)

// Mount mounts /ui/api/reports*. protect — the UI login.
func (s *Service) Mount(mux *http.ServeMux, protect func(http.Handler) http.Handler) {
	admin := func(pattern string, fn http.HandlerFunc) {
		mux.Handle(pattern, protect(httpjson.Guard(auth.Require(auth.RoleAdmin, fn))))
	}
	admin("GET /ui/api/reports", s.handleList)
	admin("GET /ui/api/reports/{id}", s.handleGet)
	admin("POST /ui/api/reports/create", s.handleCreate)
	admin("POST /ui/api/reports/save", s.handleSave)
	admin("POST /ui/api/reports/send", s.byID(s.Send))
	admin("POST /ui/api/reports/discard", s.byID(s.Discard))
	admin("POST /ui/api/reports/delete", s.handleDelete)
}

func view(r reports.Report) ReportView {
	return ReportView{ID: r.ID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Station: r.Station, Source: r.Source,
		TurnID: r.TurnID, Status: string(r.Status), Complaint: r.Complaint, Title: r.Title, Body: r.Body,
		IssueURL: r.IssueURL, Error: r.Error, Editable: r.Status.Editable()}
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := s.d.Store.ListReports(r.Context(), listLimit)
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg := s.config(r.Context())
	out := ReportsList{Reports: []ReportView{}, Configured: cfg.configured(), Review: cfg.review, Repo: cfg.repo}
	for _, rep := range list {
		out.Reports = append(out.Reports, view(rep))
	}
	httpjson.Write(w, http.StatusOK, out)
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	rep, err := s.d.Store.GetReport(r.Context(), r.PathValue("id"))
	if err != nil {
		reportError(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, view(rep))
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req CreateRequest
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if req.TurnID == "" || len(req.Comment) > maxComment {
		httpjson.Error(w, http.StatusBadRequest, "нужен turn_id, комментарий не длиннее 2000 символов")
		return
	}
	rep, err := s.CreateFromTurn(r.Context(), req.TurnID, req.Comment)
	if rep.ID == "" {
		reportError(w, err)
		return
	}
	// Built and stored; a failed delivery is in the report's status and error.
	httpjson.Write(w, http.StatusOK, view(rep))
}

func (s *Service) handleSave(w http.ResponseWriter, r *http.Request) {
	var req SaveRequest
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	rep, err := s.Save(r.Context(), req.ID, req.Title, req.Body)
	if err != nil {
		reportError(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, view(rep))
}

// byID — send and discard: the report after the action. A failed delivery answers 502 with the
// report in its failed state.
func (s *Service) byID(fn func(ctx context.Context, id string) (reports.Report, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req IDRequest
		if !httpjson.Read(w, r, &req, maxBody) {
			return
		}
		rep, err := fn(r.Context(), req.ID)
		if err != nil && rep.Status == reports.Failed {
			httpjson.Write(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "report": view(rep)})
			return
		}
		if err != nil {
			reportError(w, err)
			return
		}
		httpjson.Write(w, http.StatusOK, view(rep))
	}
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	var req IDRequest
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	if err := s.d.Store.DeleteReport(r.Context(), req.ID); err != nil {
		reportError(w, err)
		return
	}
	httpjson.OK(w)
}

func reportError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, reports.ErrNotFound):
		httpjson.Error(w, http.StatusNotFound, "нет такой жалобы или хода")
	case errors.Is(err, hubtools.ErrReportsOff):
		httpjson.Error(w, http.StatusConflict, "Отправка жалоб не настроена: нужен токен GitHub (Интеграции → GitHub)")
	case errors.Is(err, ErrPrivate):
		httpjson.Error(w, http.StatusForbidden, err.Error())
	default:
		httpjson.Error(w, http.StatusBadRequest, err.Error())
	}
}
