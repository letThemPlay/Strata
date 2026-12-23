package hostexec

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
)

// R-S slice 5a, the GATE boundary after a failed record write or fsync.
// A verified cleanup (NOT_COMMITTED): the held client is aborted (Nix not
// started), no GATE exists, the journal stays usable. An uncertain cleanup
// (INDETERMINATE): aborted as well, the journal refused, nothing appended;
// a restart adopts the GATE if its line survived (Path B). Implementation
// evidence only: G3 stays open.
func TestGateFailedAppendCleanup(t *testing.T) {
	t.Run("cleanup verified", func(t *testing.T) {
		e := newEnv(t, buildStream(topDrv), 0)
		dir := e.j.Dir()
		gateFaults(t, dir, map[string]int{buildjournal.FaultRecordFsync: 1})
		_, err := e.x.Realize(context.Background(), e.j, e.plan)
		if err == nil || !strings.Contains(err.Error(), "Nix not started") || !errors.Is(err, buildjournal.ErrNotCommitted) ||
			errors.Is(err, buildjournal.ErrJournalRefused) || errors.Is(err, ErrPrecondition) {
			t.Fatalf("%v", err)
		}
		p := e.nix.proc
		if p.released || !p.aborted {
			t.Fatalf("released %v aborted %v", p.released, p.aborted)
		}
		n := len(e.j.Records())
		if len(after(e.j, "GATE")) != 0 || e.j.Records()[n-1].Type != "ROOT_INTENT" || e.j.State() != buildjournal.StateUsable {
			t.Fatalf("records %v state %v", types(e.j), e.j.State())
		}
		j2, v, err := buildjournal.Open(dir, e.clk.tick, "boot-1")
		if err != nil || v.Corrupt != "" || v.Quarantined != "" || len(j2.Records()) != n || j2.State() != buildjournal.StateUsable {
			t.Fatalf("reopen: %v %+v %d %v", err, v, len(j2.Records()), j2.State())
		}
		if m, _ := filepath.Glob(filepath.Join(dir, "journal.append-*.quarantine")); len(m) != 1 {
			t.Fatalf("forensic copy: %v", m)
		}
		if len(e.roots.released) != 0 {
			t.Fatalf("roots released by the executor: %v", e.roots.released)
		}
	})
	t.Run("cleanup uncertain", func(t *testing.T) {
		e := newEnv(t, buildStream(topDrv), 0)
		dir := e.j.Dir()
		left := map[string]int{buildjournal.FaultRecordFsync: 1, buildjournal.FaultCleanupTruncate: 1}
		gateFaults(t, dir, left)
		_, err := e.x.Realize(context.Background(), e.j, e.plan)
		if err == nil || !strings.Contains(err.Error(), "Nix not started") || !errors.Is(err, buildjournal.ErrIndeterminate) || errors.Is(err, ErrPrecondition) {
			t.Fatalf("%v", err)
		}
		p := e.nix.proc
		if p.released || !p.aborted || len(after(e.j, "GATE")) != 0 || e.j.Records()[len(e.j.Records())-1].Type != "ROOT_INTENT" || e.j.State() != buildjournal.StateRefused {
			t.Fatalf("released %v aborted %v records %v state %v", p.released, p.aborted, types(e.j), e.j.State())
		}
		if _, err := e.j.Append("MONITOR", "t", 0, map[string]any{"event": "x"}); !errors.Is(err, buildjournal.ErrJournalRefused) {
			t.Fatalf("append after refusal: %v", err)
		}
		// Restart: the complete GATE line survived; adopted, Path B.
		j2, v, err := buildjournal.Open(dir, e.clk.tick, "boot-1")
		if err != nil || v.Corrupt != "" || j2.State() != buildjournal.StateMetadataDegraded || j2.Records()[len(j2.Records())-1].Type != "GATE" {
			t.Fatalf("reopen: %v %+v %v", err, v, j2.State())
		}
		if err := j2.RepairHead(); err != nil {
			t.Fatal(err)
		}
		x2 := *e.x
		x2.Now = func() time.Time { return time.Unix(1_800_000_100, 0) }
		res, err := x2.Recover(j2)
		// Recovery only observes: the gate was started once (aborted), never
		// again, never released (Nix never run, retroactively or otherwise).
		if err != nil || res.Decision != DecisionPathB || e.nix.started != 1 || e.nix.proc.released {
			t.Fatalf("recovery %+v %v", res, err)
		}
	})
}
