package hostbuild

import (
	"strings"
	"testing"
)

// TestRefusalCodesDistinct: refusal codes are unique and never collide with
// a build state or a classifier outcome, so a refusal can't be mistaken for
// a build result (N14).
func TestRefusalCodesDistinct(t *testing.T) {
	outcomes := map[string]bool{
		OutcomeEvidenceIncomplete: true, OutcomeControllerRestart: true, OutcomeDaemonRestarted: true,
		OutcomeBuilt: true, OutcomeAlreadyPresent: true, OutcomeCompletionNotObserved: true,
		OutcomeTerminationUnproven: true, OutcomePolicyViolation: true, OutcomeTimedOut: true,
		OutcomeBuildFailed: true, OutcomeInterrupted: true, OutcomeUnclassified: true,
		StateSucceeded: true, StateFailed: true, StateUncertain: true,
	}
	seen := map[string]bool{}
	for _, c := range RefusalCodes() {
		if seen[c] || outcomes[c] || strings.HasPrefix(c, "monitor-") {
			t.Errorf("refusal code %q is duplicated or collides with an outcome", c)
		}
		seen[c] = true
	}
	if len(seen) != 10 {
		t.Errorf("%d codes", len(seen))
	}
}
