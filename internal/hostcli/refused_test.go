package hostcli

import (
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/cli"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// R-S slice 3: a build whose journal is refused in the controller's run is
// never reported as a result by --wait (settled or not), and show says so.
func TestJournalRefusedView(t *testing.T) {
	gets := func(b *buildAPI) int { b.mu.Lock(); defer b.mu.Unlock(); return b.gets }
	for _, st := range []string{hostbuild.StateSucceeded, hostbuild.StateSucceeded + ":pending", hostbuild.StateBuilding} {
		t.Run("--wait stops: "+st, func(t *testing.T) {
			b := &buildAPI{states: []string{st}, journal: "refused"}
			code, out, errOut := host(t, b.serve(t), "build", "--wait")
			if code != ExitStopped || strings.Contains(out, "Result:") || gets(b) != 1 ||
				!strings.Contains(errOut, "journal is refused in this controller run") ||
				!strings.Contains(out, "Journal:      REFUSED in this controller run") {
				t.Fatalf("%d %s %s", code, out, errOut)
			}
		})
	}
	t.Run("show", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateSucceeded}, journal: "refused"}
		code, out, _ := host(t, b.serve(t), "show", bid)
		if code != cli.ExitOK || !strings.Contains(out, "Journal:      REFUSED") || !strings.Contains(out, "journal-refused") ||
			!strings.Contains(out, "INDETERMINATE append of TERMINAL") {
			t.Fatalf("%d %s", code, out)
		}
	})
	t.Run("metadata-degraded doesn't stop --wait", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateSucceeded}, journal: "metadata-degraded"}
		code, out, _ := host(t, b.serve(t), "build", "--wait")
		if code != cli.ExitOK || !strings.Contains(out, "Result: SUCCEEDED") || !strings.Contains(out, "Journal:      metadata-degraded") ||
			!strings.Contains(out, "not yet adopted") || !strings.Contains(out, "journal-metadata-degraded") {
			t.Fatalf("%d %s", code, out)
		}
	})
	t.Run("usable: no journal line", func(t *testing.T) {
		b := &buildAPI{states: []string{hostbuild.StateSucceeded}}
		_, out, _ := host(t, b.serve(t), "show", bid)
		if strings.Contains(out, "Journal:") {
			t.Fatal(out)
		}
	})
}
