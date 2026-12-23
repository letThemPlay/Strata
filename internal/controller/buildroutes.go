package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/letthemplay/Strata/internal/agent/api"
	"github.com/letthemplay/Strata/internal/buildctl"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// Host build routes (design addendum §13.2). Registered only when host
// builds are configured and recovered (server.go). Every route goes through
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
	auditNote(w, "code", kind)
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

// expectDrv: an expected derivation path is omitted ("") or a store path
// (Nix's store-path grammar, hostbuild.ValidStorePath) of a `.drv`.
func expectDrv(p string) bool {
	return p == "" || (hostbuild.ValidStorePath(p) && strings.HasSuffix(p, ".drv") && len(p) > len(".drv"))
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
	// The caller's UID is journaled with every mutating request. The
	// authorization middleware already refuses a caller without
	// credentials; this fails closed as well, so no request is ever
	// attributed to a UID it doesn't have (never 0 by default).
	uid := func(w http.ResponseWriter, r *http.Request) (int64, bool) {
		u, ok := api.CallerUID(r)
		if !ok {
			auditNote(w, "code", "forbidden")
			writeJSON(w, http.StatusForbidden, api.ErrorResponse{Error: "caller credentials unavailable", Code: "forbidden"})
			return 0, false
		}
		return int64(u), true
	}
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
		if err != nil || (req.Expect != nil && (!gitID(req.Expect.Commit) || !expectDrv(req.Expect.DrvPath))) {
			auditNote(w, "code", "invalid")
			writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "request: invalid body or expect", Code: "invalid"})
			return
		}
		caller, ok := uid(w, r)
		if !ok {
			return
		}
		sum, err := b.Create(r.Context(), caller, req.Expect)
		if err != nil {
			writeBuildError(w, err)
			return
		}
		auditNote(w, "build", sum.ID)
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
		caller, ok := uid(w, r)
		if !ok {
			return
		}
		res, err := b.Resolve(r.Context(), r.PathValue("id"), caller)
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
		caller, ok := uid(w, r)
		if !ok {
			return
		}
		res, err := b.RecoverRoot(r.Context(), r.PathValue("id"), caller)
		if err != nil {
			writeBuildError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
}
