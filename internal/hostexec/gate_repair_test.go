package hostexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
)

// R-S slice 4: the GATE boundary. The held client is released only with
// GATE committed and the journal usable (head.json naming GATE); a GATE
// whose head.json update and repair fail is INDETERMINATE: the client is
// aborted (Nix not started), nothing is written after it, and recovery
// finds the durable GATE (Path B).

func headSeq(t *testing.T, dir string) int64 {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, buildjournal.HeadFile))
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		Seq int64 `json:"seq"`
	}
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatal(err)
	}
	return h.Seq
}

// gateFaults fails the GATE record's stages: each named stage n times
// (-1: always).
func gateFaults(t *testing.T, dir string, left map[string]int) {
	t.Helper()
	t.Cleanup(buildjournal.SetAppendFaultForTest(func(d, typ, s string) error {
		if d != dir || typ != "GATE" {
			return nil
		}
		if n, ok := left[s]; ok && n != 0 {
			left[s] = n - 1
			return fmt.Errorf("injected at %s", s)
		}
		return nil
	}))
}

// GATE's head.json update failing once at each stage: the synchronous
// repair makes it COMMITTED and usable; the client is released only then,
// with head.json on disk naming GATE.
func TestGateHeadFailureRepaired(t *testing.T) {
	for _, stage := range []string{buildjournal.FaultHeadWrite, buildjournal.FaultHeadFsync, buildjournal.FaultHeadRename, buildjournal.FaultHeadDirSync} {
		t.Run(stage, func(t *testing.T) {
			e := newEnv(t, buildStream(topDrv), 0)
			dir := e.j.Dir()
			gateFaults(t, dir, map[string]int{stage: 1})
			var atRelease string
			e.nix.proc.onRelease = func() {
				recs := e.j.Records()
				atRelease = fmt.Sprintf("%s state=%v head=%d/%d", recs[len(recs)-1].Type, e.j.State(), headSeq(t, dir), len(recs))
			}
			if _, err := e.x.Realize(context.Background(), e.j, e.plan); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(atRelease, "GATE state=usable head=") {
				t.Fatalf("released at %q", atRelease)
			}
			var h, n int
			if _, err := fmt.Sscanf(strings.TrimPrefix(atRelease, "GATE state=usable head="), "%d/%d", &h, &n); err != nil || h != n {
				t.Fatalf("released with head.json %d of %d records", h, n)
			}
			if g := after(e.j, "GATE"); !e.nix.proc.released || e.nix.proc.aborted || len(g) < 2 || g[1] != "GATE_RELEASED" {
				t.Fatalf("released %v aborted %v after GATE %v", e.nix.proc.released, e.nix.proc.aborted, after(e.j, "GATE"))
			}
			// G3-B: exactly one GATE, in the object and on a fresh open
			// (head.json naming the last record).
			j2, v, err := buildjournal.Open(dir, e.clk.tick, "boot-1")
			if err != nil || v.Corrupt != "" || j2.State() != buildjournal.StateUsable || headSeq(t, dir) != int64(len(j2.Records())) {
				t.Fatalf("reopen: %v %+v %v", err, v, j2.State())
			}
			for _, j := range []*buildjournal.Journal{e.j, j2} {
				if n := strings.Count(" "+strings.Join(types(j), " ")+" ", " GATE "); n != 1 {
					t.Fatalf("GATE %d times: %v", n, types(j))
				}
			}
		})
	}
}

// GATE's head.json update and its repair failing (each stage, and the
// after-commit fault): INDETERMINATE; the client aborted, never released;
// GATE the last record (durable, once); no compensating record; the
// journal refused. A new Open adopts GATE (never appended again) and
// recovery settles it by Path B.
func TestGateHeadFailureAborts(t *testing.T) {
	cases := map[string]map[string]int{
		"after-commit": {buildjournal.FaultAfterCommit: 1},
	}
	for _, p := range [][2]string{
		{buildjournal.FaultHeadWrite, buildjournal.FaultRepairWrite},
		{buildjournal.FaultHeadFsync, buildjournal.FaultRepairFsync},
		{buildjournal.FaultHeadRename, buildjournal.FaultRepairRename},
		{buildjournal.FaultHeadDirSync, buildjournal.FaultRepairDirSync},
		{buildjournal.FaultHeadRename, buildjournal.FaultRepairJournalFsync},
	} {
		cases[p[0]+"+"+p[1]] = map[string]int{p[0]: -1, p[1]: -1}
	}
	for name, left := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, buildStream(topDrv), 0)
			dir := e.j.Dir()
			gateFaults(t, dir, left)
			_, err := e.x.Realize(context.Background(), e.j, e.plan)
			if err == nil || !strings.Contains(err.Error(), "Nix not started") || !errors.Is(err, buildjournal.ErrIndeterminate) || errors.Is(err, ErrPrecondition) {
				t.Fatalf("%v", err)
			}
			p := e.nix.proc
			if p.released || !p.aborted {
				t.Fatalf("released %v aborted %v", p.released, p.aborted)
			}
			ts := types(e.j)
			if ts[len(ts)-1] != "GATE" || len(after(e.j, "GATE")) != 1 || e.j.State() != buildjournal.StateRefused {
				t.Fatalf("records %v state %v", ts, e.j.State())
			}
			if len(e.roots.released) != 0 {
				t.Fatalf("roots released %v", e.roots.released)
			}
			for k := range left { // a restart: no fault
				left[k] = 0
			}
			j2, v, err := buildjournal.Open(dir, e.clk.tick, "boot-1")
			if err != nil || v.Corrupt != "" {
				t.Fatalf("%v %+v", err, v)
			}
			gates := 0
			for _, r := range j2.Records() {
				if r.Type == "GATE" {
					gates++
				}
			}
			if gates != 1 || j2.Records()[len(j2.Records())-1].Type != "GATE" {
				t.Fatalf("GATE %d times", gates)
			}
			if err := j2.RepairHead(); err != nil || j2.State() != buildjournal.StateUsable || headSeq(t, dir) != int64(len(j2.Records())) {
				t.Fatalf("adoption: %v %v", err, j2.State())
			}
			x2 := *e.x
			x2.Now = func() time.Time { return time.Unix(1_800_000_100, 0) }
			res, err := x2.Recover(j2)
			// Recovery only observes: the gate was started once (aborted), never
			// again, never released (Nix never run, retroactively or otherwise).
			if err != nil || res.Decision != DecisionPathB || e.nix.started != 1 || e.nix.proc.released {
				t.Fatalf("recovery %+v %v (%v)", res, err, types(j2))
			}
		})
	}
}

// A journal whose head.json lags when Realize starts: the preconditions
// repair it first; a failed repair refuses it and Realize stops before any
// record or Nix start, not as a precondition refusal.
func TestRealizeDegradedJournal(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint("repair fails ", fail), func(t *testing.T) {
			e := newEnv(t, buildStream(topDrv), 0)
			dir := e.j.Dir()
			recs := e.j.Records()
			prev := recs[len(recs)-2]
			if err := os.WriteFile(filepath.Join(dir, buildjournal.HeadFile), []byte(fmt.Sprintf(`{"seq":%d,"hash":%q}`, prev.Seq, prev.Hash)), 0o600); err != nil {
				t.Fatal(err)
			}
			j, _, err := buildjournal.Open(dir, e.clk.tick, "boot-1")
			if err != nil || j.State() != buildjournal.StateMetadataDegraded {
				t.Fatalf("%v %v", err, j.State())
			}
			e.j, e.nix.proc.j = j, j
			n := len(j.Records())
			if fail {
				t.Cleanup(buildjournal.SetAppendFaultForTest(func(d, _, s string) error {
					if d == dir && s == buildjournal.FaultRepairRename {
						return errors.New("injected")
					}
					return nil
				}))
			}
			_, err = e.x.Realize(context.Background(), j, e.plan)
			if !fail {
				if g := after(j, "GATE"); err != nil || headSeq(t, dir) != int64(len(j.Records())) || len(g) < 2 || g[1] != "GATE_RELEASED" {
					t.Fatalf("%v %v", err, types(j))
				}
				return
			}
			if !errors.Is(err, buildjournal.ErrJournalRefused) || errors.Is(err, ErrPrecondition) {
				t.Fatalf("%v", err)
			}
			if len(j.Records()) != n || e.nix.started != 0 || headSeq(t, dir) != prev.Seq {
				t.Fatalf("wrote %v, started %d, head %d", types(j)[n:], e.nix.started, headSeq(t, dir))
			}
		})
	}
}
