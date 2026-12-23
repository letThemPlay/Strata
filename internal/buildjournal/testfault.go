package buildjournal

import (
	"os"
	"sync/atomic"
	"testing"
)

// Append fault stages (test-only fault injection at the journal boundary,
// R-S slice 2).
const (
	// FaultBeforeWrite fails Append before the journal file is opened:
	// nothing is written, the record is not committed.
	FaultBeforeWrite = "before-write"
	// FaultRecordFsync fails the record's fsync after its complete write
	// (the fsync is not called): INDETERMINATE, the bytes in the file
	// (R-S slice 4).
	FaultRecordFsync = "record-fsync"
	// FaultAfterCommit fails Append after the record is durable (written,
	// fsynced, in the journal's records) and before head.json is replaced,
	// as a head.json update whose synchronous repair also fails: Append
	// returns the record and an INDETERMINATE error (Durable) and the
	// journal object is refused; neither the head update nor the repair is
	// attempted.
	FaultAfterCommit = "after-commit"
)

// head.json update stages (R-S slice 4). An Append's own update uses the
// FaultHead* stages; its synchronous repair after a failed update, and
// RepairHead (adoption of a record beyond head.json), the FaultRepair*
// stages. For a repair, typ is the type of the record head.json is
// repaired to name.
const (
	// FaultHeadWrite fails the temporary file's write.
	FaultHeadWrite = "head-write"
	// FaultHeadFsync fails the temporary file's fsync.
	FaultHeadFsync = "head-fsync"
	// FaultHeadRename fails before the rename (head.json unchanged).
	FaultHeadRename = "head-rename"
	// FaultHeadDirSync fails the directory's fsync after the rename
	// (head.json already replaced, its directory entry not durable).
	FaultHeadDirSync = "head-dirsync"

	// FaultRepairJournalFsync fails the repair's fsync of the journal
	// file (before head.json is touched).
	FaultRepairJournalFsync = "repair-journal-fsync"
	// FaultRepairWrite, FaultRepairFsync, FaultRepairRename and
	// FaultRepairDirSync are the FaultHead* stages of the repair's
	// head.json update.
	FaultRepairWrite   = "repair-write"
	FaultRepairFsync   = "repair-fsync"
	FaultRepairRename  = "repair-rename"
	FaultRepairDirSync = "repair-dirsync"
)

// Failed-append cleanup stages (R-S slice 5a), consulted (with the
// instance hook's stage callback) before each cleanup step after a record
// write or record fsync error; an injected error skips the step (except
// FaultQuarantineClose: the copy is closed, then the error returned) and
// ends the cleanup INDETERMINATE.
const (
	// FaultCleanupStat: the fstat after the failure (and its checks).
	FaultCleanupStat = "cleanup-stat"
	// FaultCleanupRead: the read-back of [s0, s1).
	FaultCleanupRead = "cleanup-read"
	// FaultQuarantineCreate, FaultQuarantineWrite, FaultQuarantineFsync,
	// FaultQuarantineClose and FaultQuarantineDirSync: the forensic copy.
	FaultQuarantineCreate  = "quarantine-create"
	FaultQuarantineWrite   = "quarantine-write"
	FaultQuarantineFsync   = "quarantine-fsync"
	FaultQuarantineClose   = "quarantine-close"
	FaultQuarantineDirSync = "quarantine-dirsync"
	// FaultCleanupTruncate: the truncation to s0.
	FaultCleanupTruncate = "cleanup-truncate"
	// FaultCleanupFsync: the journal's fsync after the truncation.
	FaultCleanupFsync = "cleanup-fsync"
	// FaultCleanupVerify: the final fstat and read-back.
	FaultCleanupVerify = "cleanup-verify"
)

// FaultFunc decides one fault: dir is the journal's build directory, typ
// the record type, stage one of the stages above. A non-nil error fails
// that operation at that stage.
type FaultFunc func(dir, typ, stage string) error

var appendFault atomic.Pointer[FaultFunc] //nolint:gochecknoglobals // Test-only hook: nil in production; only a test binary can set it (SetAppendFaultForTest).

// SetAppendFaultForTest installs f for every Journal of this process and
// returns the function that removes it. It panics outside a test binary
// (testing.Testing): production code can't enable it, and no
// configuration, environment variable or flag reaches it. Disabled (the
// production state), Append is unchanged.
func SetAppendFaultForTest(f FaultFunc) (restore func()) {
	if !testing.Testing() {
		panic("buildjournal: append fault injection outside a test binary")
	}
	appendFault.Store(&f)
	return func() { appendFault.Store(nil) }
}

// fault is the installed fault's decision (nil: none installed).
func fault(dir, typ, stage string) error {
	if f := appendFault.Load(); f != nil {
		return (*f)(dir, typ, stage)
	}
	return nil
}

// SetRepairSyncHookForTest makes j call h with its journal file
// immediately before each head.json repair's real fsync of that file
// (RepairHead, and Append's synchronous repair), under j's mutex. h is
// called; the fsync then always runs, and its result alone decides
// whether the repair proceeds to publish head.json. Scoped to this one
// Journal object (no other object or process state changes); nil (the
// production state) removes it. It panics outside a test binary
// (testing.Testing): no configuration, environment variable, flag or API
// reaches it.
func SetRepairSyncHookForTest(j *Journal, h func(f *os.File)) {
	if !testing.Testing() {
		panic("buildjournal: repair sync hook outside a test binary")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.repairSyncHook = h
}

// appendHooks are SetAppendHooksForTest's seams (one Journal object).
type appendHooks struct {
	write func(f *os.File, line []byte) (int, error)
	stage func(stage string, f *os.File)
}

// SetAppendHooksForTest installs test seams on j's appends (R-S slice 5a),
// under j's mutex; nil functions (the production state) leave Append
// unchanged:
//
//   - write, if non-nil, replaces the record's write: it gets the
//     append's own descriptor and the encoded line and returns what a
//     write would (a test writes part of the line for real and returns an
//     error);
//   - stage, if non-nil, is called before each failed-append cleanup step
//     (the Fault* cleanup and quarantine stages) with the descriptor that
//     step uses (the journal's, the forensic copy's, the build
//     directory's, or nil before the copy is created); the real
//     step always runs after it (a test observes the order, changes the
//     file, or makes the real operation fail).
//
// Scoped to this one object. It panics outside a test binary
// (testing.Testing): no configuration, environment variable, flag or API
// reaches it.
func SetAppendHooksForTest(j *Journal, write func(f *os.File, line []byte) (int, error), stage func(stage string, f *os.File)) {
	if !testing.Testing() {
		panic("buildjournal: append hooks outside a test binary")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if write == nil && stage == nil {
		j.appendHooks = nil
		return
	}
	j.appendHooks = &appendHooks{write: write, stage: stage}
}
