//go:build faultinject

package version

import "testing"

// TestTestBuildReportsFaultInjection: a test build (the `faultinject` tag)
// reports it.
func TestTestBuildReportsFaultInjection(t *testing.T) {
	if !Get().FaultInjection {
		t.Fatal("a faultinject build doesn't report fault injection")
	}
}
