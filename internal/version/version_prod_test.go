//go:build !faultinject

package version

import "testing"

// TestProductionBuildHasNoFaultInjection: a build without the test-only
// tag (the production package) reports fault injection unavailable.
func TestProductionBuildHasNoFaultInjection(t *testing.T) {
	if Get().FaultInjection {
		t.Fatal("a production build reports fault injection")
	}
}
