package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/letthemplay/Strata/internal/agent/api"
	"github.com/letthemplay/Strata/internal/buildctl"
)

// Host build routes (design addendum §13.2). Registered only where
// hostBuildAPI is set (test builds before 5b-8). Every route goes through
// buildctl: none can start realization without the workflow's final check.

// BuildErrorResponse is a host-build error: §13.1's {error, code} plus the
// blocking build and the conditions not established, where they apply.
type BuildErrorResponse struct {
	Error      string   `json:"error"`
	Code       string   `json:"code"`
	BuildID    string   `json:"buildId,omitempty"`
	Conditions []string `json:"conditions,omitempty"`
}

func writeBuildError(w http.ResponseWriter, err error) {
	code, kind := buildError(err)
	resp := BuildErrorResponse{Error: err.Error(), Code: kind}
	var r *buildctl.Refusal
	if errors.As(err, &r) {
		resp.BuildID, resp.Conditions = r.BlockingBuild, r.Conditions
	}
	writeJSON(w, code, resp)
}

// decodeEmpty reads `{}` (or an empty body) with no field allowed.
func decodeEmpty(w http.ResponseWriter, r *http.Request) bool {
	b, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err == nil && len(b) > 0 {
		var v struct{}
		dec := json.NewDecoder(bytesReader(b))
		dec.DisallowUnknownFields()
		err = dec.Decode(&v)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "request: " + err.Error(), Code: "invalid"})
		return false
	}
	return true
}

func (s *Server) buildRoutes(mux *http.ServeMux) {
	b := s.Controller.Builds
	node := func(w http.ResponseWriter, r *http.Request) bool {
		if err := s.Controller.CheckNode(r.PathValue("node")); err != nil {
			writeBuildError(w, err)
			return false
		}
		return true
	}
	uid := func(r *http.Request) int64 { u, _ := api.CallerUID(r); return int64(u) }
	mux.HandleFunc("POST /api/v1/nodes/{node}/builds", func(w http.ResponseWriter, r *http.Request) {
		if !node(w, r) {
			return
		}
		var req struct {
			Expect *buildctl.Expect `json:"expect"`
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err == nil && len(body) > 0 {
			dec := json.NewDecoder(bytesReader(body))
			dec.DisallowUnknownFields()
			err = dec.Decode(&req)
		}
		if err != nil || (req.Expect != nil && !gitID(req.Expect.Commit)) {
			writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "request: invalid body or expect", Code: "invalid"})
			return
		}
		sum, err := b.Create(r.Context(), uid(r), req.Expect)
		if err != nil {
			writeBuildError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, sum)
	})
	mux.HandleFunc("GET /api/v1/nodes/{node}/builds", func(w http.ResponseWriter, r *http.Request) {
		if !node(w, r) {
			return
		}
		limit := 20
		if l := r.URL.Query().Get("limit"); l != "" {
			n, err := strconv.Atoi(l)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "limit: " + err.Error(), Code: "invalid"})
				return
			}
			limit = n
		}
		list, next, err := b.List(limit, r.URL.Query().Get("before"))
		if err != nil {
			writeBuildError(w, err)
			return
		}
		var nextP *string
		if next != "" {
			nextP = &next
		}
		writeJSON(w, http.StatusOK, map[string]any{"builds": list, "next": nextP})
	})
	mux.HandleFunc("GET /api/v1/nodes/{node}/builds/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !node(w, r) {
			return
		}
		rec, err := b.Show(r.PathValue("id"))
		if err != nil {
			writeBuildError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rec)
	})
	mux.HandleFunc("POST /api/v1/nodes/{node}/builds/{id}/resolve", func(w http.ResponseWriter, r *http.Request) {
		if !node(w, r) || !decodeEmpty(w, r) {
			return
		}
		res, err := b.Resolve(r.Context(), r.PathValue("id"), uid(r))
		if err != nil {
			writeBuildError(w, err)
			return
		}
		res.ID = r.PathValue("id")
		writeJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("POST /api/v1/nodes/{node}/builds/{id}/recover-root", func(w http.ResponseWriter, r *http.Request) {
		if !node(w, r) || !decodeEmpty(w, r) {
			return
		}
		res, err := b.RecoverRoot(r.Context(), r.PathValue("id"), uid(r))
		if err != nil {
			writeBuildError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
}
