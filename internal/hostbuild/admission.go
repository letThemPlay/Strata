package hostbuild

import (
	"errors"
	"fmt"
	"sort"
)

// Admission states and reasons reported as `buildAdmission` (§13.2).
const (
	AdmissionOpen    = "open"
	AdmissionBusy    = "busy"
	AdmissionBlocked = "blocked"

	ReasonUnresolvedUncertain      = "unresolved-uncertain"
	ReasonResolutionReleasePending = "resolution-release-pending"
	ReasonJournalCorrupt           = "journal-corrupt"
	ReasonJournalRefused           = "journal-refused"
	ReasonJournalDegraded          = "journal-metadata-degraded"
)

// Refusal codes for a create request (§13.2).
const (
	RefusalBusy        = "busy"
	RefusalOrphanBuild = "refused-orphan-build"
)

// BuildStatus is what admission needs to know about one existing build in
// the build execution domain, as replayed from its journal (§12). It
// deliberately carries no T1–T4 status: admission does not depend on it.
type BuildStatus struct {
	ID string
	// State is the build's state from its journal replay.
	State string
	// Terminal is true once a TERMINAL record is journaled (§12.5).
	Terminal bool
	// Resolution is true once a RESOLUTION record is journaled (§9.3).
	Resolution bool
	// RootsReleased is true once ROOTS_RELEASED is journaled after the
	// RESOLUTION record (§9.3, §11.4).
	RootsReleased bool
	// JournalCorrupt is true when the journal failed verification with
	// valid records after an invalid one (§12.3).
	JournalCorrupt bool
	// JournalRefused is true when the build's journal object refuses every
	// append in this process (R-S slice 3: an indeterminate append outcome
	// or a size drift). It is in-process state, never persisted: a new
	// process opens the journal afresh from its files. Distinct from
	// JournalCorrupt (a property of the files) and from JournalDegraded.
	JournalRefused bool
	// JournalDegraded is true when the build's journal has a valid record
	// beyond head.json not yet adopted (metadata-degraded, R-S slice 4).
	// Startup recovery adopts it before the Manager serves anything, so
	// this is not expected to be observed; should it be, it blocks.
	JournalDegraded bool
}

// Admission is the D10 decision for the build execution domain.
type Admission struct {
	State         string `json:"state"`
	BlockingBuild string `json:"blockingBuild,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// Refusal returns the create-request refusal code, or "" if admitted.
func (a Admission) Refusal() string {
	switch a.State {
	case AdmissionBusy:
		return RefusalBusy
	case AdmissionBlocked:
		return RefusalOrphanBuild
	}
	return ""
}

// ErrInvalidBuildStatus reports a build status admission can't interpret.
// Callers must refuse admission on any error (fail closed).
var ErrInvalidBuildStatus = errors.New("invalid build status")

// Admit decides whether a new build may be admitted in the build execution
// domain (controller-wide today; never inferred from node IDs), given every
// existing build in it (§9.4, D10):
//
//  1. no build is in progress → otherwise busy;
//  2. no unresolved UNCERTAIN build exists, whatever its T1–T4 status →
//     otherwise blocked (refused-orphan-build);
//  3. no journal is journal-corrupt → otherwise blocked;
//  0. no journal is refused in this process → otherwise blocked
//     (journal-refused), checked before every other condition and
//     whatever the build's state (pending, in progress, terminal,
//     uncertain, resolved): its records can't be trusted to be complete,
//     and nothing more can be recorded for it until a restart.
//
// A blocking UNCERTAIN build stops blocking only when its resolution has
// completed: RESOLUTION and then ROOTS_RELEASED journaled. Nothing else
// (a refused or failed resolution, a reboot, a restart, a valid output,
// elapsed time) is an input, so nothing else can reopen admission.
//
// The result is deterministic: builds are considered in ID order. An error
// means the input could not be interpreted; the caller must refuse.
func Admit(builds []BuildStatus) (Admission, error) {
	sorted := append([]BuildStatus(nil), builds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })

	// Validate everything first so a malformed status can't be skipped by
	// an earlier match.
	for _, b := range sorted {
		if err := validateStatus(b); err != nil {
			return Admission{}, err
		}
	}
	// Condition 0: a refused journal blocks, whatever its state; so does
	// one whose head.json lags (not yet adopted, R-S slice 4).
	for _, b := range sorted {
		if b.JournalRefused {
			return Admission{State: AdmissionBlocked, BlockingBuild: b.ID, Reason: ReasonJournalRefused}, nil
		}
	}
	for _, b := range sorted {
		if b.JournalDegraded {
			return Admission{State: AdmissionBlocked, BlockingBuild: b.ID, Reason: ReasonJournalDegraded}, nil
		}
	}
	// Condition 1.
	for _, b := range sorted {
		if !b.JournalCorrupt && !b.Terminal {
			return Admission{State: AdmissionBusy, BlockingBuild: b.ID}, nil
		}
	}
	// Condition 3 is checked before the general condition 2 so that a
	// corrupt journal is reported as such; both refuse the same way. A
	// corrupt journal blocks whatever its replayed resolution fields say.
	for _, b := range sorted {
		if b.JournalCorrupt {
			return Admission{State: AdmissionBlocked, BlockingBuild: b.ID, Reason: ReasonJournalCorrupt}, nil
		}
	}
	// Condition 2.
	for _, b := range sorted {
		if b.State != StateUncertain || (b.Resolution && b.RootsReleased) {
			continue
		}
		reason := ReasonUnresolvedUncertain
		if b.Resolution {
			reason = ReasonResolutionReleasePending
		}
		return Admission{State: AdmissionBlocked, BlockingBuild: b.ID, Reason: reason}, nil
	}
	return Admission{State: AdmissionOpen}, nil
}

func validateStatus(b BuildStatus) error {
	if b.ID == "" {
		return fmt.Errorf("%w: empty build ID", ErrInvalidBuildStatus)
	}
	if b.JournalCorrupt || b.JournalRefused || b.JournalDegraded {
		return nil // its other fields are not trusted; it blocks
	}
	switch b.State {
	case StatePending, StateValidating, StatePlanning, StateBuilding:
		if b.Terminal {
			return fmt.Errorf("%w: %s: terminal record with non-terminal state %s", ErrInvalidBuildStatus, b.ID, b.State)
		}
	case StateSucceeded, StateFailed, StateUncertain:
	default:
		return fmt.Errorf("%w: %s: unknown state %q", ErrInvalidBuildStatus, b.ID, b.State)
	}
	if (b.Resolution || b.RootsReleased) && b.State != StateUncertain {
		return fmt.Errorf("%w: %s: resolution records on a %s build", ErrInvalidBuildStatus, b.ID, b.State)
	}
	if b.RootsReleased && !b.Resolution {
		// ROOTS_RELEASED without RESOLUTION is a release of another kind
		// (§11.4); RootsReleased here means the resolution's release.
		return fmt.Errorf("%w: %s: resolution release without a resolution", ErrInvalidBuildStatus, b.ID)
	}
	return nil
}
