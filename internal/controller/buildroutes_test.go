package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/letthemplay/Strata/internal/buildctl"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

// The host-build routes when host builds are configured (every build,
// since 5b-8a): authorization, validation and refusal codes through the
// real handlers. The full workflow through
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

// serveBody serves c's API (any caller authorized) with log, for requests
// with a body.
func serveBody(t *testing.T, c *Controller, log *slog.Logger) func(method, path, body string) (int, string) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "c.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Controller: c, Log: log}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}}
	return func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, "http://c"+path, strings.NewReader(body))
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
}

// evalNix is the verified client of hostEvaluated's evaluation; refusing
// planner ends an admitted build FAILED at planning (no Nix behind it).
type evalNix struct{}

func (evalNix) Client(context.Context) (string, string, error) { return evalClient, "2.35.6", nil }
func (evalNix) CheckValidity(context.Context, string) (bool, error) {
	return false, nil
}

type refusingPlanner struct{}

func (refusingPlanner) Plan(context.Context, hostbuild.TargetIdentity) (*hostbuild.BuildPlan, error) {
	return nil, errors.New("test: planning refused")
}

func (refusingPlanner) DryRun(context.Context, *hostbuild.BuildPlan, hostbuild.TargetIdentity) (*hostbuild.DryRunReport, error) {
	return nil, errors.New("test: unreachable")
}

// admittingBuilds is a Manager over an evaluated controller that admits a
// build (which then ends FAILED at planning).
func admittingBuilds(t *testing.T, c *Controller) *buildctl.Manager {
	t.Helper()
	hostEvaluated(t, c)
	dir := t.TempDir()
	m := &buildctl.Manager{
		Dir: dir, Source: c.BuildSource(), Nix: evalNix{}, Planner: refusingPlanner{},
		Roots:  &hostroots.Manager{StateDir: dir, AutoDir: dir, UID: os.Getuid()},
		Attest: func() (string, error) { return strings.Repeat("ab", 16), nil },
		Node:   "hv-01",
		Owner:  testOwner(t, dir),
	}
	if err := m.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestBuildRoutesCallerRequired (R6): without the caller's credentials
// the mutating routes refuse (403) and call nothing; nothing is ever
// attributed to UID 0 by default. (The authorization middleware refuses
// such a caller first; this is the handlers' own fail-closed check.)
func TestBuildRoutesCallerRequired(t *testing.T) {
	c, _, _ := hostController(t)
	c.Builds = admittingBuilds(t, c)
	mux := http.NewServeMux()
	(&Server{Controller: c}).buildRoutes(mux) // no middleware, no peer
	for _, p := range []string{"/builds", "/builds/hb-20261201T120000Z-abcdef/resolve", "/builds/hb-20261201T120000Z-abcdef/recover-root"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/nodes/hv-01"+p, strings.NewReader("{}")))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "forbidden") {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body.String())
		}
	}
	c.Builds.Wait()
	if list, _, _ := c.Builds.List(10, ""); len(list) != 0 {
		t.Fatalf("a build was created without the caller's identity: %+v", list)
	}
}

// TestBuildAuditLine (R7): the request's audit line carries the caller
// UID, method, path and status, plus the refusal code of a refused create
// and the ID of a created build; never the request body.
func TestBuildAuditLine(t *testing.T) {
	c, _, _ := hostController(t)
	c.Builds = admittingBuilds(t, c)
	var buf safeBuffer
	do := serveBody(t, c, slog.New(slog.NewJSONHandler(&buf, nil)))
	stale := `{"expect":{"commit":"` + strings.Repeat("9", 40) + `"}}`
	if code, body := do(http.MethodPost, "/api/v1/nodes/hv-01/builds", stale); code != 409 || !strings.Contains(body, hostbuild.RefusedStale) {
		t.Fatalf("%d %s", code, body)
	}
	code, body := do(http.MethodPost, "/api/v1/nodes/hv-01/builds", "{}")
	if code != 202 {
		t.Fatalf("%d %s", code, body)
	}
	var sum struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(body), &sum)
	c.Builds.Wait()
	type line struct {
		Msg    string `json:"msg"`
		UID    uint32 `json:"uid"`
		Method string `json:"method"`
		Path   string `json:"path"`
		Status int    `json:"status"`
		Code   string `json:"code"`
		Build  string `json:"build"`
	}
	var lines []line
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var x line
		if err := json.Unmarshal([]byte(l), &x); err == nil && x.Msg == "audit" {
			lines = append(lines, x)
		}
	}
	uid := uint32(os.Getuid()) //nolint:gosec // a UID
	want := []line{
		{"audit", uid, "POST", "/api/v1/nodes/hv-01/builds", 409, hostbuild.RefusedStale, ""},
		{"audit", uid, "POST", "/api/v1/nodes/hv-01/builds", 202, "", sum.ID},
	}
	if len(lines) != 2 || lines[0] != want[0] || lines[1] != want[1] || sum.ID == "" {
		t.Fatalf("audit lines %+v, want %+v", lines, want)
	}
	if strings.Contains(buf.String(), strings.Repeat("9", 40)) {
		t.Error("the request body reached the audit log")
	}
}

// TestCreateExpectDrvPath (R8): expect.drvPath is omitted or a store path
// of a .drv (Nix's grammar); anything else is 400 before admission.
func TestCreateExpectDrvPath(t *testing.T) {
	c, _, _ := hostController(t)
	c.Builds = admittingBuilds(t, c)
	do := serveBody(t, c, nil)
	h := "0123456789abcdfghijklmnpqrsvwxyz" // Nix base-32: no e, o, u, t
	stale := strings.Repeat("9", 40)
	for _, tc := range []struct {
		name, drv string
		valid     bool
	}{
		{"valid", "/nix/store/" + h + "-nixos-system-hv-01.drv", true},
		{"empty (omitted)", "", true},
		{"wrong store prefix", "/nix/var/" + h + "-x.drv", false},
		{"relative", "nix/store/" + h + "-x.drv", false},
		{"hash with letters outside base-32", "/nix/store/" + strings.Repeat("e", 32) + "-x.drv", false},
		{"short hash", "/nix/store/" + h[:31] + "-x.drv", false},
		{"no name", "/nix/store/" + h, false},
		{"invalid name character", "/nix/store/" + h + "-x y.drv", false},
		{"path traversal", "/nix/store/" + h + "-x.drv/../../etc/passwd", false},
		{"extra separator", "/nix/store//" + h + "-x.drv", false},
		{"not a .drv", "/nix/store/" + h + "-x", false},
	} {
		body := `{"expect":{"commit":"` + stale + `","drvPath":` + strconv.Quote(tc.drv) + `}}`
		code, resp := do(http.MethodPost, "/api/v1/nodes/hv-01/builds", body)
		// A valid request reaches admission: refused stale (409), never 400.
		if tc.valid && code != 409 || !tc.valid && (code != 400 || !strings.Contains(resp, "invalid")) {
			t.Errorf("%s: %d %s", tc.name, code, resp)
		}
	}
	if list, _, _ := c.Builds.List(10, ""); len(list) != 0 {
		t.Fatalf("created: %+v", list)
	}
}

// safeBuffer is a bytes.Buffer safe for the server's goroutines.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
