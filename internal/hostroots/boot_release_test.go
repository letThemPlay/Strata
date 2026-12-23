package hostroots

import (
	"strings"
	"testing"
)

// TestRecoverCompletesPendingBuildRootRelease (S8-BOOT2): a SUCCEEDED
// build with no unreleased input root, interrupted after the durable
// ROOTS_RELEASE_INTENT of its build root (as retention journals it) and
// before ROOTS_RELEASED. The link is still a root until the release
// completes; startup recovery completes the same release once (step 2:
// step 4 releases only unreleased input roots of a SUCCEEDED build, so it
// wouldn't); TERMINAL is unchanged; a further recovery changes nothing.
func TestRecoverCompletesPendingBuildRootRelease(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	j, link := e.succeeded(ctx, KindBuild)
	e.append(j, "ROOTS_RELEASE_INTENT", map[string]any{"links": []string{link}})
	if !exists(link) || !e.nix.alive(ctx, pA) {
		t.Fatal("premise: the build root must still protect its output before the release completes")
	}
	before := types(j)

	j, rep := e.recover(ctx, j)
	got := strings.TrimPrefix(types(j), before)
	if strings.TrimSpace(got) != "ROOTS_RELEASED" {
		t.Fatalf("records after recovery: %q (all: %s)", got, types(j))
	}
	if exists(link) {
		t.Errorf("%s still exists after the completed release", link)
	}
	if r := rootState(rep, link); r.State != "released" {
		t.Errorf("build root %+v", r)
	}
	if strings.Count(types(j), "TERMINAL") != 1 {
		t.Errorf("TERMINAL rewritten: %s", types(j))
	}

	after := types(j)
	j, _ = e.recover(ctx, j)
	if types(j) != after {
		t.Errorf("a second recovery appended: %q", strings.TrimPrefix(types(j), after))
	}
}
