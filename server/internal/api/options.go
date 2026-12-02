package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/options"
)

// Administration › Settings › All options (owner-41): every option, for
// SuperAdmins only. A change goes through the save path of the option's
// own page, so its checks, its audit record and its effects are the same,
// and is made only over the versions the page showed.

// maxOptionsBody takes two certificates and what goes with them.
const maxOptionsBody = 64 << 10

func (s *Server) optionsRoutes() {
	s.handle("GET /api/v1/admin/options", "admin-options", s.getOptions)
	s.handle("PUT /api/v1/admin/options/{set}", "admin-options-update", s.putOptions)
}

func (s *Server) optionsAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !s.isSuperAdmin(r) {
		jsonError(w, http.StatusForbidden, "Only a SuperAdmin sees and changes the options.")
		return false
	}
	return true
}

func (s *Server) getOptions(w http.ResponseWriter, r *http.Request) {
	if !s.optionsAdmin(w, r) {
		return
	}
	v, err := s.opts.Options.View(r.Context())
	if err != nil {
		jsonError(w, optionsStatus(err), err.Error())
		return
	}
	writeValue(w, r, v)
}

func (s *Server) putOptions(w http.ResponseWriter, r *http.Request) {
	if !s.optionsAdmin(w, r) {
		return
	}
	var e options.Edit
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxOptionsBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&e); err != nil {
		jsonError(w, http.StatusBadRequest, "the change is not valid: "+err.Error())
		return
	}
	if e.Versions == nil {
		// Only a restore is made over whatever is there.
		jsonError(w, http.StatusBadRequest, "give the version of each option of the set you change, as you read it")
		return
	}
	e.Set = r.PathValue("set")
	ctx := context.WithValue(r.Context(), restoreRequestKey{}, r)
	if err := s.opts.Options.Save(ctx, s.author(r), e); err != nil {
		jsonError(w, optionsStatus(err), err.Error())
		return
	}
	s.getOptions(w, r)
}

// optionsStatus is the status of a refusal.
func optionsStatus(err error) int {
	switch {
	case errors.Is(err, options.ErrDenied):
		return http.StatusForbidden
	case errors.Is(err, options.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, options.ErrChanged):
		return http.StatusConflict
	case errors.Is(err, options.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, db.ErrUnavailable):
		return http.StatusServiceUnavailable
	}
	return settingsStatus(err, http.StatusInternalServerError)
}
