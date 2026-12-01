// Package hostbuild holds the pure, side-effect-free parts of PR 5b host
// builds (docs/architecture/host-build-design-addendum.md, stage 5b-1):
// the evidence snapshot schema, its strict decoder, the one build-outcome
// classifier (§2) and the D10 admission decision (§9.4).
//
// Nothing in this package reads the clock, the filesystem, /proc or the Nix
// store, or starts a process. Evidence is collected elsewhere (later
// stages); this package only decides what committed evidence means.
package hostbuild

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
)

// EvidenceSchema is the schema identifier of an evidence snapshot (§2).
const EvidenceSchema = "strata-host-build-evidence/1"

// MaxEvidenceBytes bounds an evidence snapshot read from disk.
const MaxEvidenceBytes = 1 << 20

// Evidence is one committed evidence snapshot (§2, `evidence/<n>.json`).
//
// Pointer fields distinguish "not recorded" (nil) from a recorded value.
// Classify treats a required field that is not recorded, or that is
// internally inconsistent, as missing or ambiguous evidence (row 1).
type Evidence struct {
	Schema string `json:"schema"`

	// ControllerRestartedBeforeEvidenceComplete is true only when startup
	// recovery found a BUILDING build without a committed EVIDENCE record;
	// the live path writes false.
	ControllerRestartedBeforeEvidenceComplete bool `json:"controllerRestartedBeforeEvidenceComplete"`

	CommittedAt          time.Time `json:"committedAt"`
	ControllerInvocation string    `json:"controllerInvocation"`
	BootID               string    `json:"bootId"`

	Client *Client `json:"client"`

	// KillReason is why Strata killed the client: "" (not killed),
	// KillDeadline, KillViolation or another recorded reason.
	KillReason string `json:"killReason"`

	Monitor *Monitor `json:"monitor"`

	// Observations are the T2–T4 observations of the re-observation window
	// (§2.1), in order. Termination is the final one.
	Observations []Observation `json:"observations"`
	Termination  *Termination  `json:"termination"`

	DaemonInvocation *DaemonInvocation `json:"daemonInvocation"`
	Output           *Output           `json:"output"`
	Root             *Root             `json:"root"`
}

// Kill reasons with their own classification rows (§2 rows 8, 9).
const (
	KillDeadline  = "deadline"
	KillViolation = "violation"
)

// Client is the build client and its T1 evidence (§9).
type Client struct {
	Identity *ClientIdentity `json:"identity"` // null if never recorded
	Gate     *Gate           `json:"gate"`
	T1       *T1             `json:"t1"`
}

// ClientIdentity identifies the client process (§9.1).
type ClientIdentity struct {
	PID        int    `json:"pid"`
	StartTicks uint64 `json:"startTicks"`
	BootID     string `json:"bootId"`
}

// Gate records the client start gate (§9.1).
type Gate struct {
	Released bool `json:"released"`
}

// T1 paths.
const (
	T1PathA    = "A"    // cmd.Wait returned for this client (§9.1)
	T1PathB    = "B"    // startup recovery, B1–B6 (§9.2)
	T1PathNone = "none" // neither path established T1
)

// T1 is the evidence that Strata's client exited.
type T1 struct {
	Path  string      `json:"path"`
	Exit  *ClientExit `json:"exit"`  // Path A only
	PathB *PathB      `json:"pathB"` // Path B only
}

// ClientExit is the client's exit status or terminating signal; exactly
// one is recorded.
type ClientExit struct {
	Code   *int   `json:"code"`
	Signal string `json:"signal"`
}

// B5 scan outcomes (§9.2).
const (
	B5Clean     = "clean"
	B5Found     = "found"
	B5Ambiguous = "ambiguous"
)

// PathB is the startup-recovery T1 result (§9.2).
type PathB struct {
	Established bool   `json:"established"`
	B5          string `json:"b5"`
}

// Monitor statuses (§6).
const (
	MonitorComplete    = "complete"
	MonitorInvalid     = "invalid"
	MonitorIncomplete  = "incomplete"
	MonitorCrashed     = "crashed"
	MonitorInterrupted = "interrupted"
)

// Monitor is the final status of the internal-json monitor (§6).
type Monitor struct {
	Status             string `json:"status"`
	Records            int    `json:"records"`
	EvidenceSha256     string `json:"evidenceSha256"`
	BuildStarts        *int   `json:"buildStarts"`
	UnbalancedStarts   *int   `json:"unbalancedStarts"`
	MissingListMatches *bool  `json:"missingListMatches"`
	Violation          string `json:"violation"` // "" if none observed
}

// Condition is one termination condition (T2, T3 or T4) as observed.
type Condition struct {
	Established bool   `json:"established"`
	Reason      string `json:"reason"`
}

// Observation is one T2–T4 observation (§2.1).
type Observation struct {
	At time.Time      `json:"at"`
	T2 *Condition     `json:"t2"`
	T3 *Condition     `json:"t3"`
	T4 *T4Observation `json:"t4"`
}

// T4Observation is the planned-output-lock observation (§8.1–8.4).
type T4Observation struct {
	Established     bool      `json:"established"`
	Reason          string    `json:"reason"`
	Locks           []LockObs `json:"locks"`
	StoreMountID    uint64    `json:"storeMountId"`
	StoreMountDev   string    `json:"storeMountDev"`
	ProcLocksBytes  int       `json:"procLocksBytes"`
	DeviceLockCount int       `json:"deviceLockCount"`
}

// LockObs is one planned lock path as observed.
type LockObs struct {
	Path    string `json:"path"`
	Present bool   `json:"present"`
	MntID   uint64 `json:"mntId"`
	Inode   uint64 `json:"inode"`
	Held    bool   `json:"held"`
}

// Termination is the final observation, used for classification.
type Termination struct {
	T2 *Condition `json:"t2"`
	T3 *Condition `json:"t3"`
	T4 *Condition `json:"t4"`
}

// DaemonInvocation is the nix-daemon InvocationID before the client start
// and after its exit.
type DaemonInvocation struct {
	BeforeStart string `json:"beforeStart"`
	AfterExit   string `json:"afterExit"`
}

// Output is the client's printed root and the T5 validity check (SC8).
type Output struct {
	// PrintedRoot is what the client printed: nil if not recorded, "" if
	// it printed nothing.
	PrintedRoot *string `json:"printedRoot"`
	// Readlink is the target of the printed root link: nil if not
	// recorded, "" if the link was absent.
	Readlink  *string   `json:"readlink"`
	Valid     *bool     `json:"valid"`
	CheckedAt time.Time `json:"checkedAt"`
}

// Root is the build root and its verification V(link, path) (§11.3). Link
// is the expected root link (`<gcroots>/builds/<id>`) and Path the exact
// expected output path, both taken from the build's registration.
type Root struct {
	Verified *bool  `json:"verified"`
	Link     string `json:"link"`
	Path     string `json:"path"`
}

var tokenPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// DecodeEvidence strictly decodes an evidence snapshot: known fields only,
// exactly one JSON value, the expected schema, and well-formed enumerations.
// It does not judge completeness; Classify does.
func DecodeEvidence(data []byte) (Evidence, error) {
	var e Evidence
	if len(data) > MaxEvidenceBytes {
		return e, fmt.Errorf("evidence is %d bytes, more than %d", len(data), MaxEvidenceBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&e); err != nil {
		return Evidence{}, fmt.Errorf("decoding evidence: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Evidence{}, errors.New("decoding evidence: trailing data after the JSON value")
	}
	if e.Schema != EvidenceSchema {
		return Evidence{}, fmt.Errorf("evidence schema %q, want %q", e.Schema, EvidenceSchema)
	}
	if e.KillReason != "" && !tokenPattern.MatchString(e.KillReason) {
		return Evidence{}, fmt.Errorf("invalid kill reason %q", e.KillReason)
	}
	return e, nil
}

// EncodeEvidence returns the canonical encoding of a snapshot (the bytes
// whose SHA-256 the EVIDENCE journal record commits, §12.2).
func EncodeEvidence(e Evidence) ([]byte, error) {
	if e.Schema != EvidenceSchema {
		return nil, fmt.Errorf("evidence schema %q, want %q", e.Schema, EvidenceSchema)
	}
	data, err := json.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("encoding evidence: %w", err)
	}
	return data, nil
}
