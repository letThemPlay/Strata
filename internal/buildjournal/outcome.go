package buildjournal

import (
	"errors"
	"fmt"
)

// Append outcomes and journal states (R-S slices 3 and 4).
//
// Every Append has exactly one outcome. Only OutcomeCommitted (a nil
// error) permits the caller's dependent side effect; every other outcome
// is an *AppendError, which callers inspect with errors.Is / errors.As
// through any number of %w wrappers, never by the record, the error's
// presence alone, or its text.
//
//   - OutcomeCommitted: the record is durable (written and fsynced: its
//     durability point) and head.json durably names it (updated, or
//     repaired synchronously after a failed update). Append returns the
//     record and nil, and the journal is StateUsable.
//   - OutcomeNotCommitted (ErrNotCommitted): proven not committed: the
//     attempt was refused before anything was written (an unknown type, an
//     invalid payload, an encoding error, the journal file couldn't be
//     opened), or (R-S slice 5a) its record write or record fsync failed
//     and the verified cleanup proved and removed every attempted byte
//     (AppendError.Cleanup "verified"; Journal.cleanupLocked). The journal
//     stays as it was, usable.
//   - OutcomeIndeterminate (ErrIndeterminate, and ErrJournalRefused): the
//     record may be durable and that can't be established, or the append
//     didn't complete as a whole: a write or fsync error whose cleanup
//     couldn't prove the attempted bytes absent (any failed or
//     inconsistent cleanup step; bytes may be in the file), or head.json's update and
//     its synchronous repair both failed after the record's fsync
//     (AppendError.Durable: the record is durable and in Records; a new
//     Open adopts it, but this caller never receives COMMITTED). The
//     journal becomes Refused in the same call.
//   - OutcomeRefused (ErrJournalRefused): nothing of the record was
//     written because the journal object refuses every append: it was
//     refused earlier in this process (an indeterminate outcome, a size
//     drift or a failed head.json repair, the last two refusing it now),
//     or it is corrupt (the cause then also matches ErrCorrupt); or (R-S
//     slice 5a) the journal path is a symbolic link, the opened file
//     can't be stat'ed, isn't a regular file or isn't the file this object
//     verified (refusing it now).
//
// Journal states (State), for the life of one Journal object:
//
//   - StateUsable: verified at Open with head.json current.
//   - StateMetadataDegraded: verified at Open with exactly one valid
//     record beyond head.json, or no head.json and one record (a crash
//     between a record's fsync and its head update). Nothing is written
//     in this state: RepairHead adopts the record (→ StateUsable, or
//     StateRefused if the repair fails), and an Append repairs the same
//     way before writing. Startup recovery repairs before anything else.
//     Only Open produces it (an Append never returns with head.json
//     lagging).
//   - StateRefused: after an indeterminate outcome, a size drift, a
//     failed head.json repair, or a journal file that is a symbolic link,
//     not a regular file or not the verified file.
//     Permanent for the object: every later Append returns OutcomeRefused
//     having written nothing (no bytes, no head.json). Never persisted: a
//     restart opens a new object from the files.
//   - StateCorrupt: Open found an invalid record followed by valid ones,
//     or an inconsistent head.json (§12.3). Never appended to; distinct
//     from StateRefused (it is a property of the files, persisted as
//     journal-corrupt, and blocks admission as such).

// Outcome is an Append's outcome (above).
type Outcome int

// The append outcomes.
const (
	OutcomeCommitted Outcome = iota
	OutcomeNotCommitted
	OutcomeIndeterminate
	OutcomeRefused
)

func (o Outcome) String() string {
	switch o {
	case OutcomeCommitted:
		return "COMMITTED"
	case OutcomeNotCommitted:
		return "NOT_COMMITTED"
	case OutcomeIndeterminate:
		return "INDETERMINATE"
	case OutcomeRefused:
		return "REFUSED"
	}
	return fmt.Sprintf("Outcome(%d)", int(o))
}

// The outcome sentinels.
var (
	ErrNotCommitted   = errors.New("journal: record not committed")
	ErrIndeterminate  = errors.New("journal: record commit status indeterminate")
	ErrJournalRefused = errors.New("journal: refused; no further appends in this process")
)

// AppendError is every non-committed Append outcome.
type AppendError struct {
	Outcome Outcome
	Type    string // the record's type
	Seq     int64  // the sequence number the record has or would have had
	// Stage is where the attempt ended: "validate", "open", "stat",
	// "identity", "size", "write", "fsync", "head", "repair", "refused" or
	// "corrupt".
	Stage string
	// Durable is set for an indeterminate outcome at stage "head": the
	// record was written and fsynced (and is in Records); head.json is not
	// current.
	Durable bool
	// Cleanup is set after a write or fsync error (stage "write" or
	// "fsync", R-S slice 5a): "verified" (NOT_COMMITTED: the attempted
	// bytes were proven and removed) or "failed at <cleanup stage>"
	// (INDETERMINATE).
	Cleanup string
	// Quarantine is the forensic copy of the attempted bytes made by the
	// cleanup (a file name in the build directory), "" if none. Evidence
	// only: nothing reads it.
	Quarantine string
	Cause      error
}

func (e *AppendError) Error() string {
	s := fmt.Sprintf("journal append %s (seq %d): %s at %s", e.Type, e.Seq, e.Outcome, e.Stage)
	if e.Durable {
		s += " (record durable, head.json not updated)"
	}
	if e.Cleanup != "" {
		s += " (cleanup " + e.Cleanup
		if e.Quarantine != "" {
			s += ", forensic copy " + e.Quarantine
		}
		s += ")"
	}
	if e.Cause != nil {
		s += ": " + e.Cause.Error()
	}
	return s
}

// Unwrap exposes the outcome's sentinel(s) and the cause: an indeterminate
// outcome also matches ErrJournalRefused (the journal is refused in the
// same call); a refusal of a corrupt journal also matches ErrCorrupt
// through its cause.
func (e *AppendError) Unwrap() []error {
	var s []error
	switch e.Outcome {
	case OutcomeNotCommitted:
		s = []error{ErrNotCommitted}
	case OutcomeIndeterminate:
		s = []error{ErrIndeterminate, ErrJournalRefused}
	case OutcomeRefused:
		s = []error{ErrJournalRefused}
	}
	if e.Cause != nil {
		s = append(s, e.Cause)
	}
	return s
}

// OutcomeOf is err's append outcome: OutcomeCommitted for nil; the
// outcome of an *AppendError anywhere in err's chain; ok false for any
// other error (not an append outcome).
func OutcomeOf(err error) (o Outcome, ok bool) {
	if err == nil {
		return OutcomeCommitted, true
	}
	var ae *AppendError
	if errors.As(err, &ae) {
		return ae.Outcome, true
	}
	return 0, false
}

// State is a Journal object's usability.
type State int

// The journal states.
const (
	StateUsable State = iota
	StateMetadataDegraded
	StateRefused
	StateCorrupt
)

func (s State) String() string {
	switch s {
	case StateUsable:
		return "usable"
	case StateMetadataDegraded:
		return "metadata-degraded"
	case StateRefused:
		return "refused"
	case StateCorrupt:
		return "corrupt"
	}
	return fmt.Sprintf("State(%d)", int(s))
}

// State returns the journal's current state.
func (j *Journal) State() State {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.stateLocked()
}

func (j *Journal) stateLocked() State {
	switch {
	case j.corrupt != "":
		return StateCorrupt
	case j.refused != "":
		return StateRefused
	case j.headStale:
		return StateMetadataDegraded
	}
	return StateUsable
}

// Refused returns the reason the journal object refuses appends, or "".
func (j *Journal) Refused() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.refused
}

// Writable returns nil if an append may be attempted (StateUsable, or
// StateMetadataDegraded: the append repairs first), else the
// OutcomeRefused error an Append would return, having written nothing. It
// writes nothing. Operations with side effects outside the journal (root
// links, the start gate) use RepairHead instead, which also refuses while
// head.json lags: no side effect follows a refused, corrupt or
// unrepaired journal, also where the side effect rests on a record
// committed before.
func (j *Journal) Writable() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.writableLocked("")
}

func (j *Journal) writableLocked(typ string) error {
	seq := int64(len(j.records) + 1)
	switch {
	case j.corrupt != "":
		return &AppendError{Outcome: OutcomeRefused, Type: typ, Seq: seq, Stage: "corrupt", Cause: fmt.Errorf("%w: %s", ErrCorrupt, j.corrupt)}
	case j.refused != "":
		return &AppendError{Outcome: OutcomeRefused, Type: typ, Seq: seq, Stage: "refused", Cause: errors.New(j.refused)}
	}
	return nil
}

// refuseLocked makes the object refuse every later append (permanent).
func (j *Journal) refuseLocked(reason string) {
	if j.refused == "" {
		j.refused = reason
	}
}
