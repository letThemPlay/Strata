//go:build faultinject

package hostexec

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostroots"
)

const resolveHelperEnv = "STRATA_HOSTEXEC_RESOLVE_HELPER"

// TestResolveFaultHelper is the child of TestResolveEvidenceFaultPoint (not
// a test by itself): an UNCERTAIN build (Path A) resolved with T1–T5
// established, in a process STRATA_FAULTPOINT may kill.
func TestResolveFaultHelper(t *testing.T) {
	if os.Getenv(resolveHelperEnv) == "" {
		t.Skip("helper process only")
	}
	e := uncertainLive(t.Context(), t)
	e.obs.t4, e.obs.procs = true, func(int) []int { return []int{100} }
	fmt.Fprintf(os.Stdout, "dir %s\n", e.j.Dir())
	res, err := e.x.Resolve(t.Context(), e.j, e.plan, 1000)
	fmt.Fprintf(os.Stdout, "returned %v %v\n", res.Resolved, err)
}

type resolveRun struct {
	killed   bool
	returned bool
	dir      string
}

func runResolveHelper(t *testing.T, fault string) resolveRun {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestResolveFaultHelper$") //nolint:gosec // the test binary itself
	tmp := t.TempDir()
	cmd.Env = append(os.Environ(), resolveHelperEnv+"=1", "STRATA_FAULTPOINT="+fault, "STRATA_FAULTPOINT_ACTION=", "TMPDIR="+tmp)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	h := resolveRun{}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		ws, ok := ee.Sys().(syscall.WaitStatus)
		h.killed = ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL
		if !h.killed {
			t.Fatalf("helper %q: %v\n%s", fault, err, out.String())
		}
	} else if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		l := sc.Text()
		if d, ok := strings.CutPrefix(l, "dir "); ok {
			h.dir = d
		}
		if strings.HasPrefix(l, "returned ") {
			h.returned = true
		}
	}
	if h.dir == "" {
		t.Fatalf("helper %q: no build directory\n%s", fault, out.String())
	}
	return h
}

func resolutionFiles(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(dir, "resolution"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// TestResolveEvidenceFaultPoint (S8-R10-b, U-b): the real resolve, killed
// (SIGKILL) at resolve-after-evidence-file, leaves a durable, complete
// resolution/1.json and no record of the attempt: no RESOLUTION, no
// RESOLVE_*, nothing released. The neighbouring boundaries are distinct:
// resolve-after-window (no evidence file) and resolve-after-resolution
// (RESOLUTION committed). Recovery settles nothing for the killed attempt;
// the build stays unresolved and blocking. A retry is attempt 1 (the
// killed attempt has no record), commits resolution/2.json and RESOLUTION
// {n: 2}, releases the roots only after it, and never reads or changes
// the uncommitted 1.json.
func TestResolveEvidenceFaultPoint(t *testing.T) {
	if os.Getenv(resolveHelperEnv) != "" {
		t.Skip("in the helper")
	}
	open := func(t *testing.T, dir string) *buildjournal.Journal {
		t.Helper()
		j, _, err := buildjournal.Open(dir, (&clock{}).tick, "boot-1")
		if err != nil || j.Corrupt() != "" {
			t.Fatalf("%v %q", err, j.Corrupt())
		}
		return j
	}
	resolveTypes := func(j *buildjournal.Journal) []string {
		var out []string
		for _, ty := range types(j) {
			if strings.HasPrefix(ty, "RESOLVE_") || ty == "RESOLUTION" || strings.HasPrefix(ty, "ROOTS_RELEASE") {
				out = append(out, ty)
			}
		}
		return out
	}

	// Neighbours.
	if h := runResolveHelper(t, "resolve-after-window"); !h.killed || h.returned || resolutionFiles(t, h.dir) != nil {
		t.Fatalf("resolve-after-window: %+v %v", h, resolutionFiles(t, h.dir))
	} else if got := resolveTypes(open(t, h.dir)); got != nil {
		t.Fatalf("resolve-after-window: %v", got)
	}
	if h := runResolveHelper(t, "resolve-after-resolution"); !h.killed || h.returned {
		t.Fatalf("resolve-after-resolution: %+v", h)
	} else if got := resolveTypes(open(t, h.dir)); !slices.Equal(got, []string{"RESOLUTION"}) {
		t.Fatalf("resolve-after-resolution: %v", got)
	}

	// The boundary itself.
	h := runResolveHelper(t, FaultResolveAfterEvidenceFile)
	if !h.killed || h.returned {
		t.Fatalf("not killed at the fault point: %+v", h)
	}
	if got := resolutionFiles(t, h.dir); !slices.Equal(got, []string{"1.json"}) {
		t.Fatalf("resolution files %v, want [1.json] (renamed, no temporary file)", got)
	}
	leftover, err := os.ReadFile(filepath.Join(h.dir, "resolution", "1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var lev ResolutionEvidence
	if err := json.Unmarshal(leftover, &lev); err != nil || lev.Schema != ResolutionSchema || lev.T5 == nil {
		t.Fatalf("the uncommitted file is not complete evidence: %v %+v", err, lev)
	}
	j := open(t, h.dir)
	if got := resolveTypes(j); got != nil {
		t.Fatalf("a killed attempt left records: %v", got)
	}

	// A restart: recovery settles nothing; unresolved, every root kept,
	// admission blocked.
	e := newEnv(t, "", 0)
	n0 := len(j.Records())
	if r, err := e.x.Recover(j); err != nil || r.Decision != DecisionUnchanged || len(j.Records()) != n0 {
		t.Fatalf("recovery: %+v %v %v", r, err, types(j))
	}
	m := &hostroots.Manager{}
	rep, err := m.Status(j)
	if err != nil || rep.Resolution {
		t.Fatalf("status %+v %v", rep, err)
	}
	for _, r := range rep.Roots {
		if r.State != "created" {
			t.Fatalf("root %+v", r)
		}
	}
	if a, err := m.Admission([]*buildjournal.Journal{j}); err != nil || a.State != "blocked" {
		t.Fatalf("admission %+v %v", a, err)
	}

	// The retry: a fresh attempt 1, evidence 2, the leftover untouched.
	res, err := e.x.Resolve(t.Context(), j, e.plan, 1001)
	if err != nil || !res.Resolved || !res.RootsReleased || res.Existing {
		t.Fatalf("retry: %+v %v", res, err)
	}
	rs := j.Records()
	last := rs[len(rs)-1]
	n, _ := last.Payload["n"].(int64)
	if last.Type != "RESOLUTION" || last.Attempt != 1 || n != 2 {
		t.Fatalf("retry committed %s attempt %d n %d (%v)", last.Type, last.Attempt, n, types(j))
	}
	if got := resolveTypes(j); !slices.Equal(got, []string{"RESOLUTION"}) {
		t.Fatalf("records %v", got)
	}
	if b, err := os.ReadFile(filepath.Join(h.dir, "resolution", "1.json")); err != nil || !bytes.Equal(b, leftover) {
		t.Fatalf("the uncommitted 1.json changed: %v", err)
	}
	if got := resolutionFiles(t, h.dir); !slices.Equal(got, []string{"1.json", "2.json"}) {
		t.Fatalf("resolution files %v", got)
	}
	if len(e.roots.released) != 1 || !slices.Equal(e.roots.released[0], []string{hostroots.KindInput, hostroots.KindBuild}) {
		t.Fatalf("released %v", e.roots.released)
	}
	if at := e.roots.atRelease[0]; at[len(at)-1] != "RESOLUTION" {
		t.Fatalf("released after %v", at)
	}
}
