package controller

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildctl"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

func TestBuildSourceAdapter(t *testing.T) {
	ctx := context.Background()
	c, repo, _ := hostController(t)
	hostEvaluated(t, c)
	src := c.BuildSource()
	tg, err := src.Target()
	if err != nil || tg.Commit != c1 || tg.Generation != 1 || len(tg.Epoch) != 32 || tg.Node != "hv-01" {
		t.Fatalf("%+v %v", tg, err)
	}
	ev, err := src.Evaluation(evalClient)
	if err != nil || ev.Commit != c1 || ev.NixClient != evalClient || ev.EvaluationTarget != hostbuild.SystemTarget("hv-01") {
		t.Fatalf("%+v %v", ev, err)
	}
	ran := false
	if err := src.FinalCheck(ctx, tg, func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatal(err)
	}
	repo.head = c2
	c.Sync(ctx)
	var r *buildctl.Refusal
	if err := src.FinalCheck(ctx, tg, func() error { t.Fatal("ran on a moved target"); return nil }); !errors.As(err, &r) || r.Code != hostbuild.RefusedStale {
		t.Fatal(err)
	}
	// Not synchronized in this process: refused-target-state.
	c2c, _, _, _ := newController(t)
	if err := c2c.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c2c.BuildSource().Target(); !errors.As(err, &r) || r.Code != hostbuild.RefusedTargetState {
		t.Fatal(err)
	}
}

// buildsFor returns a Manager over c with no Nix behind it: enough for
// admission, listing and refusals before any Nix operation.
func buildsFor(t *testing.T, c *Controller) *buildctl.Manager {
	t.Helper()
	dir := t.TempDir()
	m := &buildctl.Manager{
		Dir: dir, Source: c.BuildSource(), Nix: clientOnly{},
		Roots:  &hostroots.Manager{StateDir: dir, AutoDir: dir, UID: os.Getuid()},
		Attest: func() (string, error) { return strings.Repeat("ab", 16), nil },
		Owner:  testOwner(t, dir),
	}
	if err := m.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m
}

type clientOnly struct{}

func (clientOnly) Client(context.Context) (string, string, error) {
	return "/nix/store/0000000000000000000000000000000z-nix-2.35.6/bin/nix", "2.35.6", nil
}
func (clientOnly) CheckValidity(context.Context, string) (bool, error) { return false, nil }

// buildRoutesAbsent: every host-build route is 404 (not registered) and
// the configuration resource has no build fields.
func buildRoutesAbsent(t *testing.T, c *Controller) {
	t.Helper()
	do := serveController(t, c)
	for _, r := range [][2]string{
		{http.MethodPost, "/api/v1/nodes/hv-01/builds"},
		{http.MethodGet, "/api/v1/nodes/hv-01/builds"},
		{http.MethodGet, "/api/v1/nodes/hv-01/builds/hb-20261201T120000Z-abcdef"},
		{http.MethodPost, "/api/v1/nodes/hv-01/builds/hb-20261201T120000Z-abcdef/resolve"},
		{http.MethodPost, "/api/v1/nodes/hv-01/builds/hb-20261201T120000Z-abcdef/recover-root"},
	} {
		code, body := do(r[0], r[1])
		// The mux's own 404 (no route), not the API's not_found.
		if code != http.StatusNotFound || strings.Contains(body, "not_found") {
			t.Errorf("%s %s: %d %s", r[0], r[1], code, body)
		}
	}
	if code, body := do(http.MethodGet, "/api/v1/nodes/hv-01/configuration"); code != 200 || strings.Contains(body, "buildAdmission") {
		t.Errorf("%d %s", code, body)
	}
}

// TestHostBuildRoutesNotConfigured: without host builds in the
// configuration (strata.gitops.hostBuild.enable unset), no build has the
// host-build routes (§13.1 Enablement): 404, whatever the build tags.
func TestHostBuildRoutesNotConfigured(t *testing.T) {
	c, _, _ := hostController(t)
	buildRoutesAbsent(t, c)
}

// TestHostBuildRoutesRecoveryFailed: configured, but startup recovery
// fails: host builds are unavailable (fail closed), the routes aren't
// registered, and the rest of the API is served.
func TestHostBuildRoutesRecoveryFailed(t *testing.T) {
	c, _, _ := hostController(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "builds"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c.Builds = &buildctl.Manager{
		Dir: dir, Source: c.BuildSource(), Nix: clientOnly{},
		Roots: &hostroots.Manager{StateDir: dir, AutoDir: dir, UID: os.Getuid()},
	}
	c.recoverBuilds(t.Context())
	if c.Builds != nil {
		t.Fatal("a failed recovery left host builds available")
	}
	buildRoutesAbsent(t, c)
	// R-S Finding A: the failed recovery kept the journals' ownership in
	// the Controller, for the process's life: with the Manager dropped and
	// the garbage collector run, nobody else can take it; only the
	// orderly shutdown releases it.
	for range 5 {
		runtime.GC()
	}
	if c.buildsOwner == nil || !c.buildsOwner.Held() {
		t.Fatal("a failed recovery released the ownership")
	}
	if _, err := buildctl.AcquireOwner(dir); !errors.Is(err, buildctl.ErrOwnerBusy) {
		t.Fatalf("ownership taken while the controller runs: %v", err)
	}
	c.releaseBuildsOwner()
	o, err := buildctl.AcquireOwner(dir)
	if err != nil {
		t.Fatalf("ownership not released at shutdown: %v", err)
	}
	_ = o.Close()
}

// TestRecoverBuildsOwnerBusy: another owner of the state directory (a
// second controller): host builds are unavailable and nothing is
// recovered or created.
func TestRecoverBuildsOwnerBusy(t *testing.T) {
	c, _, _ := hostController(t)
	dir := t.TempDir()
	other := testOwner(t, dir)
	c.Builds = &buildctl.Manager{
		Dir: dir, Source: c.BuildSource(), Nix: clientOnly{},
		Roots: &hostroots.Manager{StateDir: dir, AutoDir: dir, UID: os.Getuid()},
	}
	c.recoverBuilds(t.Context())
	if c.Builds != nil || c.buildsOwner != nil || !other.Held() {
		t.Fatalf("builds %v owner %v", c.Builds, c.buildsOwner)
	}
	if _, err := os.Stat(filepath.Join(dir, "builds")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("builds/ created without ownership: %v", err)
	}
	buildRoutesAbsent(t, c)
}

// testOwner owns dir for the test (a controller process's ownership).
func testOwner(t *testing.T, dir string) *buildctl.Owner {
	t.Helper()
	o, err := buildctl.AcquireOwner(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = o.Close() })
	return o
}
