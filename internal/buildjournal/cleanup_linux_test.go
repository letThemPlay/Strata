package buildjournal

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// R-S slice 5a: verified cleanup of a failed append. After a record write
// or record fsync error, Append returns NOT_COMMITTED (the journal usable)
// only if the cleanup proved the attempted bytes (exact size, read back,
// compared), copied them durably to a forensic file, truncated to exactly
// s0, fsynced and verified the result; anything else is INDETERMINATE and
// refuses the object. Real-syscall failures are produced by re-pointing a
// descriptor (dup3) at a file it can't operate on; synthetic ones by the
// Fault* cleanup stages.

var errWrite = errors.New("injected write error")

// dupOnto replaces f's descriptor by a new one of path opened with flags:
// the next operation on f is a real syscall on that file.
func dupOnto(t *testing.T, f *os.File, path string, flags int) {
	t.Helper()
	g, err := os.OpenFile(path, flags, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	if err := syscall.Dup3(int(g.Fd()), int(f.Fd()), syscall.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
}

// swapFD re-points f's descriptor at with's file until restore puts the
// original back: one real operation on f fails, and the steps after it
// see the original file again.
func swapFD(t *testing.T, f, with *os.File) (restore func()) {
	t.Helper()
	saved, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Dup3(int(with.Fd()), int(f.Fd()), syscall.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := syscall.Dup3(saved, int(f.Fd()), syscall.O_CLOEXEC); err != nil {
			t.Error(err)
		}
		_ = syscall.Close(saved)
	}
}

// transient fails the real operation of stage on its descriptor (made
// to refer to open()'s file) and restores the descriptor at the next
// stage.
func transient(stage, next string, open func(t *testing.T) *os.File) map[string]func(*testing.T, string, *os.File) {
	var restore func()
	return map[string]func(*testing.T, string, *os.File){
		stage: func(t *testing.T, _ string, f *os.File) {
			g := open(t)
			defer func() { _ = g.Close() }()
			restore = swapFD(t, f, g)
		},
		next: func(*testing.T, string, *os.File) {
			if restore != nil {
				restore()
			}
		},
	}
}

func devFull(t *testing.T) *os.File {
	f, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func pipeEnd(t *testing.T) *os.File {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	return r
}

// cleanupProbe records the cleanup stages reached (the instance hook) and
// runs a scenario's action at a stage. pre is the journal's bytes when the
// cleanup began (before any action).
type cleanupProbe struct {
	t      *testing.T
	dir    string
	stages []string
	at     map[string]func(t *testing.T, dir string, f *os.File)
	pre    []byte
	// at the truncation and at the fsync after it: the forensic copies
	// present and the journal's length.
	quarantinesAtTruncate map[string][]byte
	lenAtTruncate         int
	lenAtFsync            int
}

func (p *cleanupProbe) hook(stage string, f *os.File) {
	if len(p.stages) == 0 {
		p.pre = journalBytes(p.t, p.dir)
	}
	p.stages = append(p.stages, stage)
	switch stage {
	case FaultCleanupTruncate:
		p.quarantinesAtTruncate = quarantines(p.t, p.dir)
		p.lenAtTruncate = len(journalBytes(p.t, p.dir))
	case FaultCleanupFsync:
		p.lenAtFsync = len(journalBytes(p.t, p.dir))
	}
	if a := p.at[stage]; a != nil {
		a(p.t, p.dir, f)
	}
}

// quarantines is the build directory's append forensic copies and their
// bytes.
func quarantines(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "journal.append-*.quarantine"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, p := range m {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(p)] = b
	}
	return out
}

var allCleanupStages = []string{
	FaultCleanupStat, FaultCleanupRead,
	FaultQuarantineCreate, FaultQuarantineWrite, FaultQuarantineFsync, FaultQuarantineClose, FaultQuarantineDirSync,
	FaultCleanupTruncate, FaultCleanupFsync, FaultCleanupVerify,
}

type cleanupCase struct {
	name   string
	stage  string                                                   // "write" or "fsync": the failure
	write  func(t *testing.T, f *os.File, line []byte) (int, error) // the write ("fsync": real)
	faults map[string]int                                           // synthetic stage faults
	at     map[string]func(t *testing.T, dir string, f *os.File)
	// want: NOT_COMMITTED, or INDETERMINATE failing at failAt.
	want   Outcome
	failAt string
	// copied: the attempt's bytes in the forensic copy (how many).
	copied int
	// after an INDETERMINATE: the journal as it is at the end; nil: as
	// it was when the cleanup began (nothing removed).
	end   func(committed, pre []byte) []byte
	cause error // matched with errors.Is, if set
}

func writeK(k int) func(*testing.T, *os.File, []byte) (int, error) {
	return func(t *testing.T, f *os.File, line []byte) (int, error) {
		if k < 0 {
			k = len(line) + k
		}
		if k > 0 {
			if _, err := f.Write(line[:k]); err != nil {
				t.Fatal(err)
			}
		}
		return k, errWrite
	}
}

// writeReport writes k bytes for real and reports r.
func writeReport(k, r int) func(*testing.T, *os.File, []byte) (int, error) {
	return func(t *testing.T, f *os.File, line []byte) (int, error) {
		if _, err := f.Write(line[:k]); err != nil {
			t.Fatal(err)
		}
		return r, errWrite
	}
}

// external opens the journal separately (as another writer would).
func external(t *testing.T, dir string, do func(*os.File)) {
	t.Helper()
	g, err := os.OpenFile(filepath.Join(dir, JournalFile), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	do(g)
}

func truncatedEnd(committed, _ []byte) []byte { return committed }

func cleanupCases() []cleanupCase {
	var cs []cleanupCase
	fs := func(c cleanupCase) { c.stage = "fsync"; cs = append(cs, c) }
	wr := func(c cleanupCase) { c.stage = "write"; cs = append(cs, c) }

	// Proven: NOT_COMMITTED.
	fs(cleanupCase{name: "fsync error, full line", want: OutcomeNotCommitted, copied: -1})
	wr(cleanupCase{name: "write error, no bytes", write: writeK(0), want: OutcomeNotCommitted})
	wr(cleanupCase{name: "write error, partial", write: writeK(17), want: OutcomeNotCommitted, copied: 17})
	wr(cleanupCase{name: "write error, all but one byte", write: writeK(-1), want: OutcomeNotCommitted, copied: -2})
	wr(cleanupCase{
		name: "write error with the whole line reported", want: OutcomeNotCommitted, copied: -1,
		write: func(t *testing.T, f *os.File, line []byte) (int, error) {
			if _, err := f.Write(line); err != nil {
				t.Fatal(err)
			}
			return len(line), errWrite
		},
	})

	// Write and fsync failures whose cleanup can't complete.
	wr(cleanupCase{
		name: "write error, no bytes, verification fsync fails", write: writeK(0),
		at:   map[string]func(*testing.T, string, *os.File){FaultCleanupFsync: func(t *testing.T, _ string, f *os.File) { failRealSync(t, f) }},
		want: OutcomeIndeterminate, failAt: FaultCleanupFsync, cause: syscall.EINVAL,
	})
	wr(cleanupCase{
		name: "real ENOSPC on a descriptor that is no longer the journal",
		write: func(t *testing.T, f *os.File, line []byte) (int, error) {
			dupOnto(t, f, "/dev/full", os.O_WRONLY)
			return f.Write(line)
		},
		want: OutcomeIndeterminate, failAt: FaultCleanupStat, cause: syscall.ENOSPC,
	})

	// Verification failures.
	wr(cleanupCase{name: "file larger than the write reported", write: writeReport(17, 16), want: OutcomeIndeterminate, failAt: FaultCleanupStat})
	wr(cleanupCase{name: "file smaller than the write reported", write: writeReport(17, 18), want: OutcomeIndeterminate, failAt: FaultCleanupStat})
	fs(cleanupCase{
		name: "file larger than the line", want: OutcomeIndeterminate, failAt: FaultCleanupStat,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupStat: func(t *testing.T, dir string, _ *os.File) {
			external(t, dir, func(g *os.File) { _, _ = g.WriteAt([]byte("x"), int64(len(journalBytes(t, dir)))) })
		}},
		end: func(_, pre []byte) []byte { return append(slices.Clone(pre), 'x') },
	})
	fs(cleanupCase{
		name: "file smaller than the line", want: OutcomeIndeterminate, failAt: FaultCleanupStat,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupStat: func(t *testing.T, dir string, _ *os.File) {
			external(t, dir, func(g *os.File) { _ = g.Truncate(int64(len(journalBytes(t, dir)) - 1)) })
		}},
		end: func(_, pre []byte) []byte { return pre[:len(pre)-1] },
	})
	fs(cleanupCase{
		name: "content mismatch", want: OutcomeIndeterminate, failAt: FaultCleanupRead,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupStat: func(t *testing.T, dir string, _ *os.File) {
			external(t, dir, func(g *os.File) { _, _ = g.WriteAt([]byte("#"), int64(len(journalBytes(t, dir))-5)) })
		}},
		end: func(_, pre []byte) []byte { b := slices.Clone(pre); b[len(b)-5] = '#'; return b },
	})
	fs(cleanupCase{
		name: "read-back fails (real EBADF)", want: OutcomeIndeterminate, failAt: FaultCleanupRead, cause: syscall.EBADF,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupRead: func(t *testing.T, dir string, f *os.File) {
			dupOnto(t, f, filepath.Join(dir, JournalFile), os.O_WRONLY)
		}},
	})
	fs(cleanupCase{name: "read-back fails (injected)", faults: map[string]int{FaultCleanupRead: 1}, want: OutcomeIndeterminate, failAt: FaultCleanupRead})
	fs(cleanupCase{
		name: "short read", want: OutcomeIndeterminate, failAt: FaultCleanupRead,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupRead: func(t *testing.T, dir string, _ *os.File) {
			external(t, dir, func(g *os.File) { _ = g.Truncate(int64(len(journalBytes(t, dir)) - 1)) })
		}},
		end: func(_, pre []byte) []byte { return pre[:len(pre)-1] },
	})
	fs(cleanupCase{name: "stat fails (injected)", faults: map[string]int{FaultCleanupStat: 1}, want: OutcomeIndeterminate, failAt: FaultCleanupStat})
	fs(cleanupCase{
		name: "identity changed (another regular file)", want: OutcomeIndeterminate, failAt: FaultCleanupStat,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupStat: func(t *testing.T, dir string, f *os.File) {
			c := filepath.Join(dir, "copy")
			if err := os.WriteFile(c, journalBytes(t, dir), 0o600); err != nil {
				t.Fatal(err)
			}
			dupOnto(t, f, c, os.O_RDWR)
		}},
	})
	fs(cleanupCase{
		name: "not a regular file any more", want: OutcomeIndeterminate, failAt: FaultCleanupStat,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupStat: func(t *testing.T, _ string, f *os.File) {
			dupOnto(t, f, "/dev/null", os.O_RDWR)
		}},
	})

	// Forensic copy failures: nothing truncated.
	for _, s := range []string{FaultQuarantineCreate, FaultQuarantineWrite, FaultQuarantineFsync, FaultQuarantineClose, FaultQuarantineDirSync} {
		fs(cleanupCase{name: s + " (injected)", faults: map[string]int{s: 1}, want: OutcomeIndeterminate, failAt: s})
	}
	fs(cleanupCase{
		name: "quarantine write fails (real EBADF)", want: OutcomeIndeterminate, failAt: FaultQuarantineWrite, cause: syscall.EBADF,
		at: map[string]func(*testing.T, string, *os.File){FaultQuarantineWrite: func(t *testing.T, _ string, q *os.File) {
			dupOnto(t, q, "/dev/null", os.O_RDONLY)
		}},
	})
	fs(cleanupCase{
		name: "quarantine write fails, its fsync then succeeds (real ENOSPC)", want: OutcomeIndeterminate, failAt: FaultQuarantineWrite, cause: syscall.ENOSPC,
		at: transient(FaultQuarantineWrite, FaultQuarantineFsync, devFull),
	})
	fs(cleanupCase{
		name: "fsync after truncate fails, the descriptor then intact (real EINVAL)", want: OutcomeIndeterminate, failAt: FaultCleanupFsync, cause: syscall.EINVAL, end: truncatedEnd,
		at: transient(FaultCleanupFsync, FaultCleanupVerify, pipeEnd),
	})
	wr(cleanupCase{
		name: "write error, no bytes, verification fsync fails, the descriptor then intact", write: writeK(0), want: OutcomeIndeterminate, failAt: FaultCleanupFsync, cause: syscall.EINVAL,
		at: transient(FaultCleanupFsync, FaultCleanupVerify, pipeEnd),
	})
	fs(cleanupCase{
		name: "quarantine directory fsync fails (real EINVAL)", want: OutcomeIndeterminate, failAt: FaultQuarantineDirSync, cause: syscall.EINVAL,
		at: map[string]func(*testing.T, string, *os.File){FaultQuarantineDirSync: func(t *testing.T, _ string, d *os.File) { failRealSync(t, d) }},
	})
	fs(cleanupCase{
		name: "quarantine fsync fails (real EINVAL)", want: OutcomeIndeterminate, failAt: FaultQuarantineFsync, cause: syscall.EINVAL,
		at: map[string]func(*testing.T, string, *os.File){FaultQuarantineFsync: func(t *testing.T, _ string, q *os.File) { failRealSync(t, q) }},
	})

	// Truncation and its fsync.
	fs(cleanupCase{name: "truncate fails (injected)", faults: map[string]int{FaultCleanupTruncate: 1}, want: OutcomeIndeterminate, failAt: FaultCleanupTruncate})
	fs(cleanupCase{
		name: "truncate fails (real EINVAL)", want: OutcomeIndeterminate, failAt: FaultCleanupTruncate, cause: syscall.EINVAL,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupTruncate: func(t *testing.T, dir string, f *os.File) {
			dupOnto(t, f, filepath.Join(dir, JournalFile), os.O_RDONLY)
		}},
	})
	fs(cleanupCase{name: "fsync after truncate fails (injected)", faults: map[string]int{FaultCleanupFsync: 1}, want: OutcomeIndeterminate, failAt: FaultCleanupFsync, end: truncatedEnd})
	fs(cleanupCase{
		name: "fsync after truncate fails (real EINVAL)", want: OutcomeIndeterminate, failAt: FaultCleanupFsync, cause: syscall.EINVAL, end: truncatedEnd,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupFsync: func(t *testing.T, _ string, f *os.File) { failRealSync(t, f) }},
	})
	fs(cleanupCase{name: "final stat fails (injected)", faults: map[string]int{FaultCleanupVerify: 1}, want: OutcomeIndeterminate, failAt: FaultCleanupVerify, end: truncatedEnd})
	fs(cleanupCase{
		name: "final size mismatch", want: OutcomeIndeterminate, failAt: FaultCleanupVerify,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupVerify: func(t *testing.T, dir string, _ *os.File) {
			external(t, dir, func(g *os.File) { _, _ = g.WriteAt([]byte("x"), int64(len(journalBytes(t, dir)))) })
		}},
		end: func(committed, _ []byte) []byte { return append(slices.Clone(committed), 'x') },
	})
	fs(cleanupCase{
		name: "bytes below s0 changed", want: OutcomeIndeterminate, failAt: FaultCleanupVerify,
		at: map[string]func(*testing.T, string, *os.File){FaultCleanupVerify: func(t *testing.T, dir string, _ *os.File) {
			external(t, dir, func(g *os.File) { _, _ = g.WriteAt([]byte("#"), 3) })
		}},
		end: func(committed, _ []byte) []byte { b := slices.Clone(committed); b[3] = '#'; return b },
	})
	return cs
}

// TestFailedAppendCleanup runs the cleanup fault matrix.
func TestFailedAppendCleanup(t *testing.T) {
	for _, c := range cleanupCases() {
		t.Run(c.name, func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			appendN(t, j, 2)
			committed, oldHead, names := journalBytes(t, dir), headBytes(t, dir), dirNames(t, dir)
			last := j.Records()[1]
			faults := map[string]int{}
			for k, v := range c.faults {
				faults[k] = v
			}
			if c.stage == "fsync" {
				faults[FaultRecordFsync] = 1
			}
			sf := injectStages(t, dir, faults)
			p := &cleanupProbe{t: t, dir: dir, at: c.at}
			var write func(*os.File, []byte) (int, error)
			var line []byte
			if c.write != nil {
				write = func(f *os.File, l []byte) (int, error) { line = slices.Clone(l); return c.write(t, f, l) }
			}
			SetAppendHooksForTest(j, write, p.hook)
			rec, err := j.Append("GATE", "realization", 0, map[string]any{"pid": int64(7)})
			if line == nil && len(p.pre) > len(committed) {
				line = p.pre[len(committed):]
			}
			if rec.Seq != 0 || len(j.Records()) != 2 {
				t.Fatalf("a failed append returned a record or changed Records: %+v", rec)
			}
			if len(p.stages) == 0 || p.stages[0] != FaultCleanupStat {
				t.Fatalf("no cleanup ran: %v", p.stages)
			}
			if !bytes.Equal(headBytes(t, dir), oldHead) {
				t.Fatal("head.json changed")
			}
			for _, s := range sf.stages() {
				if strings.HasPrefix(s, "head-") || strings.HasPrefix(s, "repair-") {
					t.Fatalf("head.json touched by a failed append: %v", sf.stages())
				}
			}
			end := journalBytes(t, dir)
			if !bytes.HasPrefix(end, committed[:3]) || (c.failAt != FaultCleanupVerify && !bytes.HasPrefix(end, committed)) {
				t.Fatal("a committed record's bytes changed")
			}
			if c.want == OutcomeNotCommitted {
				ae := wantOutcome(t, err, OutcomeNotCommitted)
				if ae.Stage != c.stage || ae.Cleanup != "verified" || ae.Durable || !errors.Is(err, ErrNotCommitted) || errors.Is(err, ErrJournalRefused) {
					t.Fatalf("%+v", ae)
				}
				if c.stage == "write" && !errors.Is(err, errWrite) {
					t.Fatalf("the write's cause lost: %v", err)
				}
				wantCleaned(t, j, dir, p, ae, committed, names, line, c.copied, last)
				return
			}
			if err == nil {
				t.Fatalf("NOT_COMMITTED-or-better although the cleanup was to fail at %s", c.failAt)
			}
			ae := wantOutcome(t, err, OutcomeIndeterminate)
			if j.State() != StateRefused {
				t.Fatalf("the journal is %v after an uncertain cleanup", j.State())
			}
			if ae.Stage != c.stage || ae.Cleanup != "failed at "+c.failAt || ae.Durable {
				t.Fatalf("%+v", ae)
			}
			if c.cause != nil && !errors.Is(err, c.cause) {
				t.Fatalf("not caused by %v: %v", c.cause, err)
			}
			want := p.pre
			if c.end != nil {
				want = c.end(committed, p.pre)
			}
			if !bytes.Equal(end, want) {
				t.Fatalf("journal after an uncertain cleanup:\n got %q\nwant %q", end, want)
			}
			if slices.Contains(p.stages, FaultCleanupTruncate) && slices.Index(allCleanupStages, c.failAt) < slices.Index(allCleanupStages, FaultCleanupTruncate) {
				t.Fatalf("truncation reached although the cleanup failed earlier: %v", p.stages)
			}
			wantRefusedForever(t, j, dir)
			before := files(t, dir)
			if err := j.RepairHead(); !errors.Is(err, ErrJournalRefused) || j.State() != StateRefused || files(t, dir) != before {
				t.Fatalf("RepairHead revived or wrote: %v %v", err, j.State())
			}
		})
	}
}

// wantCleaned: the journal is exactly the committed records again,
// usable, the forensic copy (if bytes were written) exactly those bytes,
// mode 0600, made durable before the truncation; the next append
// continues the chain; a new Open ignores the copy.
func wantCleaned(t *testing.T, j *Journal, dir string, p *cleanupProbe, ae *AppendError, committed []byte, names string, line []byte, copied int, last Record) {
	t.Helper()
	if j.State() != StateUsable || !bytes.Equal(journalBytes(t, dir), committed) {
		t.Fatalf("not restored to the committed records: %v", j.State())
	}
	if copied < 0 {
		copied += len(line) + 1
	}
	if line == nil || copied > len(line) {
		t.Fatalf("attempted line unknown (%d of %d)", copied, len(line))
	}
	q := quarantines(t, dir)
	wantStages := []string{FaultCleanupStat, FaultCleanupRead}
	if copied == 0 {
		if len(q) != 0 || ae.Quarantine != "" || dirNames(t, dir) != names {
			t.Fatalf("a forensic copy of nothing: %v %q", q, ae.Quarantine)
		}
	} else {
		wantStages = append(wantStages, FaultQuarantineCreate, FaultQuarantineWrite, FaultQuarantineFsync, FaultQuarantineClose, FaultQuarantineDirSync)
		if len(q) != 1 || !bytes.Equal(q[ae.Quarantine], line[:copied]) {
			t.Fatalf("forensic copy %q (%v), want %q", q[ae.Quarantine], ae.Quarantine, line[:copied])
		}
		fi, err := os.Lstat(filepath.Join(dir, ae.Quarantine))
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
			t.Fatalf("forensic copy mode %v %v", fi.Mode(), err)
		}
		if !strings.HasPrefix(ae.Quarantine, fmt.Sprintf("journal.append-%d-", last.Seq+1)) {
			t.Fatalf("name %q", ae.Quarantine)
		}
		// Durable before the truncation: complete at that point.
		if !bytes.Equal(p.quarantinesAtTruncate[ae.Quarantine], line[:copied]) {
			t.Fatalf("at the truncation the forensic copy was %q", p.quarantinesAtTruncate[ae.Quarantine])
		}
	}
	wantStages = append(wantStages, FaultCleanupTruncate, FaultCleanupFsync, FaultCleanupVerify)
	if strings.Join(p.stages, " ") != strings.Join(wantStages, " ") {
		t.Fatalf("cleanup order\n got %v\nwant %v", p.stages, wantStages)
	}
	if p.lenAtTruncate != len(committed)+copied || p.lenAtFsync != len(committed) {
		t.Fatalf("lengths at truncation %d, at its fsync %d (committed %d, copied %d)", p.lenAtTruncate, p.lenAtFsync, len(committed), copied)
	}
	SetAppendHooksForTest(j, nil, nil)
	r, err := j.Append("STATE", "s", 0, map[string]any{"to": "next"})
	if err != nil || r.Seq != last.Seq+1 || r.Prev != last.Hash {
		t.Fatalf("next append: %v %+v", err, r)
	}
	// A new Open: the copy (even a complete, hash-valid record) has no
	// authority and is left as it is.
	wantReopen(t, dir, int(last.Seq)+1, journalBytes(t, dir), StateUsable)
	if q2 := quarantines(t, dir); len(q2) != len(q) || (copied > 0 && !bytes.Equal(q2[ae.Quarantine], q[ae.Quarantine])) {
		t.Fatal("Open changed or removed a forensic copy")
	}
}

// An existing file at the forensic copy's name is never overwritten: the
// exclusive create fails, nothing is truncated, INDETERMINATE.
func TestQuarantineExclusive(t *testing.T) {
	at := time.Unix(1_800_000_000, 42)
	dir := filepath.Join(t.TempDir(), id)
	j, err := Create(dir, Registration{BuildID: id, OutPath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-x"}, func() time.Time { return at }, "boot")
	if err != nil {
		t.Fatal(err)
	}
	appendN(t, j, 2)
	name := fmt.Sprintf("journal.append-3-%d.quarantine", at.UnixNano())
	if err := os.WriteFile(filepath.Join(dir, name), []byte("earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	injectStages(t, dir, map[string]int{FaultRecordFsync: 1})
	committed := journalBytes(t, dir)
	_, err = j.Append("GATE", "realization", 0, map[string]any{"pid": int64(7)})
	ae := wantOutcome(t, err, OutcomeIndeterminate)
	if ae.Cleanup != "failed at "+FaultQuarantineCreate || !errors.Is(err, os.ErrExist) {
		t.Fatalf("%+v", ae)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != "earlier" {
		t.Fatalf("existing file overwritten: %q", b)
	}
	if end := journalBytes(t, dir); len(end) <= len(committed) || !bytes.HasPrefix(end, committed) {
		t.Fatal("truncated without a forensic copy")
	}
	wantRefusedForever(t, j, dir)
}

// A failure after the record's durability point (head.json) never enters
// the cleanup: the durable record is kept (slice 4 semantics unchanged).
func TestHeadFailureNoCleanup(t *testing.T) {
	for name, faults := range map[string]map[string]int{
		"after-commit":           {FaultAfterCommit: 1},
		"head and repair failed": {FaultHeadWrite: -1, FaultRepairWrite: -1},
		"head failed, repaired":  {FaultHeadRename: 1},
	} {
		t.Run(name, func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			appendN(t, j, 2)
			injectStages(t, dir, faults)
			p := &cleanupProbe{t: t, dir: dir}
			SetAppendHooksForTest(j, nil, p.hook)
			rec, err := j.Append("GATE", "realization", 0, map[string]any{"pid": int64(7)})
			if len(p.stages) != 0 || len(quarantines(t, dir)) != 0 {
				t.Fatalf("cleanup after the durability point: %v", p.stages)
			}
			if rec.Seq != 3 || len(j.Records()) != 3 || !bytes.HasSuffix(journalBytes(t, dir), []byte(rec.Hash+"\n")) {
				t.Fatalf("durable record not kept: %+v %v", rec, err)
			}
			if o, _ := OutcomeOf(err); o == OutcomeNotCommitted {
				t.Fatalf("a durable record reported NOT_COMMITTED: %v", err)
			}
		})
	}
}

// The journal file itself (owner decision D4): appends go only to the
// regular file this object verified, never through a symbolic link.
func TestAppendJournalFileIdentity(t *testing.T) {
	jp := func(dir string) string { return filepath.Join(dir, JournalFile) }
	t.Run("regular", func(t *testing.T) {
		j, _ := newOutcomeJournal(t)
		appendN(t, j, 2)
	})
	t.Run("symlink to the journal itself", func(t *testing.T) {
		j, dir := newOutcomeJournal(t)
		appendN(t, j, 2)
		real := filepath.Join(dir, "journal.real")
		if err := os.Rename(jp(dir), real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("journal.real", jp(dir)); err != nil {
			t.Fatal(err)
		}
		before := journalBytes(t, dir)
		_, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"})
		ae := wantOutcome(t, err, OutcomeRefused)
		if ae.Stage != "open" || !errors.Is(err, syscall.ELOOP) || j.State() != StateRefused {
			t.Fatalf("%+v %v", ae, j.State())
		}
		if b, _ := os.ReadFile(real); !bytes.Equal(b, before) {
			t.Fatal("written through the symbolic link")
		}
		wantRefusedForever(t, j, dir)
	})
	t.Run("not a regular file (FIFO)", func(t *testing.T) {
		j, dir := newOutcomeJournal(t)
		appendN(t, j, 2)
		if err := os.Rename(jp(dir), jp(dir)+".away"); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(jp(dir), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"})
		ae := wantOutcome(t, err, OutcomeRefused)
		if ae.Stage != "identity" || !strings.Contains(err.Error(), "not a regular file") || j.State() != StateRefused {
			t.Fatalf("%+v %v", ae, j.State())
		}
		_, err = j.Append("STATE", "s", 0, map[string]any{"to": "Y"})
		if ae := wantOutcome(t, err, OutcomeRefused); ae.Stage != "refused" {
			t.Fatalf("%+v", ae)
		}
	})
	t.Run("replaced by an identical copy", func(t *testing.T) {
		j, dir := newOutcomeJournal(t)
		appendN(t, j, 2)
		before := journalBytes(t, dir)
		c := filepath.Join(dir, "copy")
		if err := os.WriteFile(c, before, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(c, jp(dir)); err != nil {
			t.Fatal(err)
		}
		_, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"})
		ae := wantOutcome(t, err, OutcomeRefused)
		if ae.Stage != "identity" || !strings.Contains(err.Error(), "identity changed") || !bytes.Equal(journalBytes(t, dir), before) {
			t.Fatalf("%+v", ae)
		}
		wantRefusedForever(t, j, dir)
	})
	t.Run("opened through a symbolic link", func(t *testing.T) {
		j, dir := newOutcomeJournal(t)
		appendN(t, j, 2)
		real := filepath.Join(dir, "journal.real")
		if err := os.Rename(jp(dir), real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("journal.real", jp(dir)); err != nil {
			t.Fatal(err)
		}
		before := journalBytes(t, dir)
		j2, _, err := Open(dir, time.Now, "boot")
		if err != nil {
			t.Fatal(err)
		}
		_, err = j2.Append("STATE", "s", 0, map[string]any{"to": "X"})
		if o, _ := OutcomeOf(err); o != OutcomeRefused || !bytes.Equal(journalBytes(t, dir), before) {
			t.Fatalf("%v", err)
		}
	})
}
