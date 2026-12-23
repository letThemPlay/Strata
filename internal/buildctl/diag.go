//go:build linux && (amd64 || arm64)

package buildctl

import (
	"time"
)

// Root-release diagnostics (5b-8a final hardening). The journal is the
// only durable state, and a failed journal write may be exactly what
// stopped a release, so what this controller run knows beyond the journal
// is kept in memory: whether a build's workflow or resolution is running
// now, and the last release error of this run. It is reported beside the
// journal-derived record (Show, List), never in record.json, and never
// changes rootRelease, settled, admission or any root.

// Release diagnostic conditions (rootReleaseDiagnostic.condition).
const (
	// ReleaseRunning: this controller is running the build's workflow or
	// resolution, which releases the roots.
	ReleaseRunning = "running"
	// ReleaseFailed: the release failed in this controller run before its
	// intent was journaled: no root was removed.
	ReleaseFailed = "failed"
	// ReleaseUncertain: the release's intent is journaled, its completion
	// isn't, and nothing is running it: links it names may already be
	// removed (the release was permitted), the rest are still roots.
	ReleaseUncertain = "uncertain"
	// ReleaseAwaitingRecovery: pending, nothing running it and no intent:
	// every root is still held; startup recovery releases them.
	ReleaseAwaitingRecovery = "awaiting-recovery"
	// ReleaseIncomplete: rootRelease incomplete (durable): links that
	// couldn't be removed are kept; startup recovery retries.
	ReleaseIncomplete = "incomplete"
)

// MaxDiagnosticError bounds the reported error text.
const MaxDiagnosticError = 512

// ReleaseDiagnostic is reported while rootRelease is pending or incomplete.
type ReleaseDiagnostic struct {
	Condition string `json:"condition"`
	// InProgress: the build's workflow or resolution is running now.
	InProgress bool `json:"inProgress"`
	// IntentJournaled: ROOTS_RELEASE_INTENT without ROOTS_RELEASED.
	IntentJournaled bool `json:"intentJournaled"`
	// Error is the release's last error in this controller run (in
	// memory, not durable: lost at a restart); bounded.
	Error    string    `json:"error,omitempty"`
	ErrorAt  time.Time `json:"errorAt,omitzero"`
	Guidance string    `json:"guidance"`
}

// Guidance texts. Never remove roots, links or store paths by hand.
const (
	guideRunning    = "the release is running; wait (strata host show ID)"
	guideFailed     = "no root was removed: they still protect their paths. Restart the controller (systemctl restart strata-controller) once the cause (above, and in its log) is fixed: startup recovery retries the release. Don't remove roots or store paths by hand"
	guideUncertain  = "the release's intent is journaled but its completion isn't: links it names may already be removed (the release was permitted), the others still protect their paths. Restart the controller (systemctl restart strata-controller) once the cause is fixed: startup recovery completes the same release. Don't remove roots or store paths by hand"
	guideAwaiting   = "every root is still held; nothing is releasing them in this controller run. Restart the controller (systemctl restart strata-controller): startup recovery releases them. Don't remove roots or store paths by hand"
	guideIncomplete = "some links couldn't be removed and are kept (still roots); startup recovery retries at every controller start. Check the kept links in the record's root reports. Don't remove store paths by hand"
)

// live is what this controller run knows about one build beyond its
// journal.
type live struct {
	active int    // running workflows or resolutions of the build
	gen    uint64 // incremented at every start and end of one
	err    string
	errAt  time.Time
}

func (m *Manager) liveLocked(id string) *live {
	if m.lives == nil {
		m.lives = map[string]*live{}
	}
	l := m.lives[id]
	if l == nil {
		l = &live{}
		m.lives[id] = l
	}
	return l
}

// begin marks an operation of build id running; the returned func ends it.
func (m *Manager) begin(id string) func() {
	m.diagMu.Lock()
	l := m.liveLocked(id)
	l.active++
	l.gen++
	m.diagMu.Unlock()
	return func() {
		m.diagMu.Lock()
		l.active--
		l.gen++
		m.diagMu.Unlock()
	}
}

// noteReleaseError records a release error of this run (bounded).
func (m *Manager) noteReleaseError(id string, err error) {
	m.diagMu.Lock()
	defer m.diagMu.Unlock()
	l := m.liveLocked(id)
	l.err, l.errAt = truncate(err.Error(), MaxDiagnosticError), m.now().UTC()
}

func (m *Manager) liveOf(id string) live {
	m.diagMu.Lock()
	defer m.diagMu.Unlock()
	if l := m.lives[id]; l != nil {
		return *l
	}
	return live{}
}

// diagnose adds the release diagnostic to s. before and after are the
// build's live state read before and after the journal snapshot s was
// derived from: if an operation ran at either read or started or ended in
// between, the snapshot may be mid-operation and the condition is
// running (never a stuck condition the next poll would contradict).
func diagnose(s *Summary, before, after live) {
	if s.RootRelease != RootReleasePending && s.RootRelease != RootReleaseIncomplete {
		return
	}
	d := &ReleaseDiagnostic{IntentJournaled: s.pendingIntent, Error: after.err, ErrorAt: after.errAt}
	d.InProgress = before.active > 0 || after.active > 0 || before.gen != after.gen
	switch {
	case s.RootRelease == RootReleaseIncomplete:
		d.Condition, d.Guidance = ReleaseIncomplete, guideIncomplete
	case d.InProgress:
		d.Condition, d.Guidance = ReleaseRunning, guideRunning
	case d.IntentJournaled:
		d.Condition, d.Guidance = ReleaseUncertain, guideUncertain
	case d.Error != "":
		d.Condition, d.Guidance = ReleaseFailed, guideFailed
	default:
		d.Condition, d.Guidance = ReleaseAwaitingRecovery, guideAwaiting
	}
	s.RootReleaseDiagnostic = d
}
