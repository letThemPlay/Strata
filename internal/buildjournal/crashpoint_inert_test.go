//go:build !faultinject && linux

package buildjournal

import (
	"testing"

	"github.com/letthemplay/Strata/internal/faultpoint"
)

// R-S slice 5b: in a production build (no faultinject tag) the cleanup
// crash point names are inert: STRATA_FAULTPOINT set to any of them
// changes nothing, no failure is triggered and no cleanup runs.
func TestCleanupCrashPointsInertInProduction(t *testing.T) {
	if faultpoint.Enabled {
		t.Fatal("faultpoint enabled without the faultinject tag")
	}
	j, dir := newOutcomeJournal(t)
	appendN(t, j, 1)
	for _, f := range []string{"fsync", "write"} {
		for _, p := range []string{
			"begin", "after-stat", "after-read",
			"after-quarantine-create", "quarantine-partial", "after-quarantine-write",
			"after-quarantine-fsync", "after-quarantine-close", "after-quarantine-dirsync",
			"after-truncate", "after-truncate-fsync", "after-verify",
		} {
			t.Setenv("STRATA_FAULTPOINT", cleanupCrashPoint(f, p, "STATE"))
			t.Setenv("STRATA_FAULTPOINT_ACTION", "")
			n := len(j.Records())
			if r, err := j.Append("STATE", "s", 0, map[string]any{"to": p}); err != nil || r.Seq != int64(n+1) {
				t.Fatalf("%s %s: %v", f, p, err)
			}
		}
	}
	if q := quarantines(t, dir); len(q) != 0 {
		t.Fatalf("forensic copies %v", q)
	}
	wantReopen(t, dir, len(j.Records()), journalBytes(t, dir), StateUsable)
}
