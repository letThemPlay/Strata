package buildctl

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestRecoverKilledResolveLeftovers (S8-R10-b, U-b): a resolve killed
// after writing its evidence file (and another attempt's temporary file),
// before RESOLUTION, left no record. A restart — the controller's real
// startup recovery (buildctl and hostroots) — appends nothing, reads
// neither file, keeps both byte-identical, and leaves the build unresolved
// UNCERTAIN with its roots and admission blocked; again after a second
// restart. (The retry's numbering is hostexec's: TestResolveEvidenceFaultPoint.)
func TestRecoverKilledResolveLeftovers(t *testing.T) {
	e := newEnv(t)
	j, id := uncertainBuild(t, e)
	dir := filepath.Join(j.Dir(), "resolution")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	left := map[string][]byte{
		"1.json":     []byte(`{"schema":"strata-host-build-resolution/1","conclusion":"a killed attempt's uncommitted evidence"}`),
		"2.json.tmp": []byte("a killed attempt's temporary file"),
	}
	for f, b := range left {
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := types(j)
	for i := range 2 {
		e.m = e.manager()
		if err := e.m.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
		j, _ = e.m.journal(id)
		if got := types(j); !slices.Equal(got, before) {
			t.Fatalf("restart %d appended %v", i+1, got[len(before):])
		}
		for f, b := range left {
			if got, err := os.ReadFile(filepath.Join(dir, f)); err != nil || !bytes.Equal(got, b) {
				t.Fatalf("restart %d: %s changed (%v)", i+1, f, err)
			}
		}
		rec := unresolvedProtected(t, e, id)
		if rec.LastResolve != nil {
			t.Fatalf("restart %d: a resolve outcome from no record: %+v", i+1, rec.LastResolve)
		}
	}
}
