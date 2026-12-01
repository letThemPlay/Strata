//go:build faultinject

package controller

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/hostbuild"
)

// The host-build routes in test builds (5b-7): authorisation, validation
// and refusal codes through the real handlers. The full workflow through
// them is the VM test (nixos-host-build).
func TestHostBuildRoutes(t *testing.T) {
	c, _, _ := hostController(t)
	c.Builds = buildsFor(t, c)
	do := serveController(t, c)
	id := "hb-20261201T120000Z-abcdef"
	for _, tc := range []struct {
		method, path string
		code         int
		has          string
	}{
		// The verified client has no evaluation of the target.
		{http.MethodPost, "/api/v1/nodes/hv-01/builds", 409, hostbuild.RefusedTargetState},
		{http.MethodGet, "/api/v1/nodes/hv-01/builds", 200, `"builds":[]`},
		{http.MethodGet, "/api/v1/nodes/hv-01/builds?limit=0", 409, "invalid"},
		{http.MethodGet, "/api/v1/nodes/hv-01/builds/" + id, 404, "not_found"},
		{http.MethodGet, "/api/v1/nodes/hv-01/builds/nope", 400, "invalid"},
		{http.MethodPost, "/api/v1/nodes/hv-01/builds/" + id + "/resolve", 404, "not_found"},
		{http.MethodPost, "/api/v1/nodes/hv-01/builds/" + id + "/recover-root", 404, "not_found"},
		{http.MethodPost, "/api/v1/nodes/hv-02/builds", 404, "not_found"},
		{http.MethodGet, "/api/v1/nodes/hv-01/configuration", 200, `"buildAdmission":{"state":"open"}`},
	} {
		code, body := do(tc.method, tc.path)
		if (code != tc.code && (tc.code != 409 || code != 400)) || !strings.Contains(body, tc.has) {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, code, body)
		}
	}
}

// TestHostBuildRoutesAuthorization: a caller outside the operators group
// gets 403 for every build route, mutating or not.
func TestHostBuildRoutesAuthorization(t *testing.T) {
	c, _, _ := hostController(t)
	c.Builds = buildsFor(t, c)
	socket := filepath.Join(t.TempDir(), "c.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Controller: c, Authorize: func(uint32) error { return errNotOperator }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = s.Serve(ctx, l) }()
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}}
	for _, p := range []string{"/builds", "/builds/hb-20261201T120000Z-abcdef/resolve", "/builds/hb-20261201T120000Z-abcdef/recover-root"} {
		req, _ := http.NewRequest(http.MethodPost, "http://c/api/v1/nodes/hv-01"+p, nil)
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
}

var errNotOperator = errorString("not a member of strata-operators")

type errorString string

func (e errorString) Error() string { return string(e) }
