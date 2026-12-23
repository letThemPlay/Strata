package hostbuild

import "testing"

// TestMissingListMatchesFlag (S8-MON9): missingListMatches records the
// executed-set comparison itself. Every list mismatch — an extra or a
// missing derivation, a different one, no list, a list interrupted or cut
// by the end of the stream, a build start before the list — sets it
// false; a violation that isn't about the list (an unapproved build start
// after a matching list) leaves it true, so the two are distinguishable in
// evidence. Either way the classification is never SUCCEEDED.
func TestMissingListMatchesFlag(t *testing.T) {
	mismatches := map[string]struct {
		approved []string
		lines    []string
		end      StreamEnd
	}{
		"extra derivation":             {[]string{drvA}, stream(missing(drvA, drvB), drvA), clean},
		"missing derivation":           {[]string{drvA, drvB}, stream(missing(drvA), drvA), clean},
		"different derivation":         {[]string{drvA}, stream(missing(drvB), drvA), clean},
		"no list":                      {[]string{drvA}, stream(nil, drvA), clean},
		"list interrupted":             {[]string{drvA, drvB}, stream(missing(drvA, drvB)[:2], drvA, drvB), clean},
		"stream ended inside the list": {[]string{drvA, drvB}, missing(drvA, drvB)[:2], StreamEnd{EOF: true, LastLineComplete: true}},
	}
	for name, c := range mismatches {
		mon, _ := run(buildCfg(c.approved...), c.lines, c.end)
		if mon.MissingListMatches == nil || *mon.MissingListMatches || mon.Violation == "" {
			t.Errorf("%s: missingListMatches %v, violation %q", name, mon.MissingListMatches, mon.Violation)
		}
		e := success()
		e.Monitor = &mon
		if got := Classify(e); got.State == StateSucceeded {
			t.Errorf("%s: classified SUCCEEDED", name)
		}
	}

	// A matching list, then an unapproved build start: a violation, but the
	// list comparison itself matched.
	mon, _ := run(buildCfg(drvA), stream(missing(drvA), drvA, drvX), clean)
	if mon.MissingListMatches == nil || !*mon.MissingListMatches || mon.Violation == "" {
		t.Errorf("unapproved start after a matching list: missingListMatches %v, violation %q", mon.MissingListMatches, mon.Violation)
	}
	// The exact set: matches, no violation.
	mon, _ = run(buildCfg(drvA, drvB), stream(missing(drvB, drvA), drvA, drvB), clean)
	if mon.MissingListMatches == nil || !*mon.MissingListMatches || mon.Violation != "" {
		t.Errorf("exact set: missingListMatches %v, violation %q", mon.MissingListMatches, mon.Violation)
	}
}
