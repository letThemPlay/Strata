package buildjournal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// R-S slice 4 follow-up: the repair's journal fsync is a durability
// boundary. RepairHead (and Append's synchronous repair) must issue the
// real fsync(2) of the journal file after validating it and before
// publishing head.json, and a failed fsync must stop the publication and
// refuse the object.
//
// The seam (SetRepairSyncHookForTest) is called just before the real
// f.Sync(). It doesn't replace the fsync: to fail it, failRealSync
// re-points the journal's descriptor at a pipe (dup3), so that the
// kernel's fsync(2) of that descriptor returns EINVAL. A repair that
// skipped or ignored the fsync would therefore publish head.json, and
// TestRepairSyncFailure fails on that.

// syncProbe records each call of the repair sync hook: the head.json
// bytes and the fault stages seen so far at that moment, and whether the
// descriptor it is given is the journal file.
type syncProbe struct {
	t        *testing.T
	dir      string
	sf       *stageFaults
	fail     bool // make the real fsync fail (failRealSync)
	calls    int
	headAt   []string // head.json at each call ("<absent>" if missing)
	stagesAt [][]string
}

func (p *syncProbe) hook(f *os.File) {
	p.calls++
	if fi, err := f.Stat(); err != nil {
		p.t.Errorf("fstat of the synced descriptor: %v", err)
	} else if ji, err := os.Stat(filepath.Join(p.dir, JournalFile)); err != nil || !os.SameFile(fi, ji) {
		p.t.Errorf("the repair syncs %s, not the journal file (%v)", fi.Name(), err)
	}
	h, err := os.ReadFile(filepath.Join(p.dir, HeadFile))
	if errors.Is(err, os.ErrNotExist) {
		h = []byte("<absent>")
	} else if err != nil {
		p.t.Errorf("reading head.json: %v", err)
	}
	p.headAt = append(p.headAt, string(h))
	if p.sf != nil {
		p.stagesAt = append(p.stagesAt, p.sf.stages())
	}
	if p.fail {
		failRealSync(p.t, f)
	}
}

// failRealSync makes the next fsync(2) of f's descriptor fail in the
// kernel: the descriptor is replaced (dup3) by a pipe's, which doesn't
// support synchronization (EINVAL). f is left open (its owner closes it).
func failRealSync(t *testing.T, f *os.File) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Errorf("pipe: %v", err)
		return
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	if err := syscall.Dup3(int(r.Fd()), int(f.Fd()), syscall.O_CLOEXEC); err != nil {
		t.Errorf("dup3: %v", err)
	}
}

func headBytes(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, HeadFile))
	if errors.Is(err, os.ErrNotExist) {
		return []byte("<absent>")
	}
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// dirNames is the build directory's entries (to see stray temporary
// head files).
func dirNames(t *testing.T, dir string) string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var n []string
	for _, e := range es {
		n = append(n, e.Name())
	}
	return strings.Join(n, " ")
}

// degraded is an n-record journal whose head.json names record n-1 (or
// is absent, n == 1), opened fresh: metadata-degraded.
func degraded(t *testing.T, n int) (*Journal, string) {
	t.Helper()
	j, dir := newOutcomeJournal(t)
	appendN(t, j, n)
	lagOne(t, j, dir)
	d, v, err := Open(dir, time.Now, "boot")
	if err != nil || v.Corrupt != "" || d.State() != StateMetadataDegraded {
		t.Fatalf("%v %+v %v", err, v, d.State())
	}
	return d, dir
}

// A successful repair: validation, then the real fsync of the journal
// file, then head.json's publication; head.json then names exactly the
// last validated record, and the journal is usable only afterwards.
func TestRepairSyncOrdering(t *testing.T) {
	for _, n := range []int{1, 3} {
		t.Run(map[int]string{1: "head absent", 3: "head one behind"}[n], func(t *testing.T) {
			d, dir := degraded(t, n)
			want := journalBytes(t, dir)
			oldHead := string(headBytes(t, dir))
			last := d.Records()[n-1]
			sf := injectStages(t, dir, map[string]int{})
			p := &syncProbe{t: t, dir: dir, sf: sf}
			SetRepairSyncHookForTest(d, p.hook)
			if d.State() != StateMetadataDegraded || d.Writable() != nil {
				t.Fatalf("before the repair: %v", d.State())
			}
			if err := d.RepairHead(); err != nil {
				t.Fatal(err)
			}
			if p.calls != 1 {
				t.Fatalf("the repair reached the journal fsync %d times, want exactly once", p.calls)
			}
			// At the fsync, head.json was not yet touched: no head stage
			// had run, and its bytes were the old ones.
			if p.headAt[0] != oldHead {
				t.Fatalf("head.json was published before the journal fsync:\nat fsync %s\nbefore   %s", p.headAt[0], oldHead)
			}
			if got := strings.Join(p.stagesAt[0], " "); got != FaultRepairJournalFsync+":"+last.Type {
				t.Fatalf("stages before the journal fsync: %q, want only %s", got, FaultRepairJournalFsync)
			}
			// After it: the whole head.json update, in order.
			wantAll := []string{FaultRepairJournalFsync, FaultRepairWrite, FaultRepairFsync, FaultRepairRename, FaultRepairDirSync}
			for i := range wantAll {
				wantAll[i] += ":" + last.Type
			}
			if got := sf.stages(); strings.Join(got, " ") != strings.Join(wantAll, " ") {
				t.Fatalf("repair stages %v, want %v", got, wantAll)
			}
			if s, h := head(t, dir); s != last.Seq || h != last.Hash {
				t.Fatalf("head.json names %d %s, want %d %s", s, h, last.Seq, last.Hash)
			}
			if !bytes.Equal(journalBytes(t, dir), want) || d.State() != StateUsable {
				t.Fatalf("journal changed or not usable: %v", d.State())
			}
		})
	}
	// Validation first: a journal whose bytes differ from the validated
	// records is never synced or named.
	t.Run("validation gates the fsync", func(t *testing.T) {
		d, dir := degraded(t, 3)
		b := journalBytes(t, dir)
		b[len(b)-3] ^= 1 // same size, different bytes
		if err := os.WriteFile(filepath.Join(dir, JournalFile), b, 0o600); err != nil {
			t.Fatal(err)
		}
		oldHead := headBytes(t, dir)
		p := &syncProbe{t: t, dir: dir}
		SetRepairSyncHookForTest(d, p.hook)
		err := d.RepairHead()
		if ae := wantOutcome(t, err, OutcomeRefused); ae.Stage != "repair" {
			t.Fatalf("%+v", ae)
		}
		if p.calls != 0 || !bytes.Equal(headBytes(t, dir), oldHead) || d.State() != StateRefused {
			t.Fatalf("an unvalidated journal was synced (%d) or named; state %v", p.calls, d.State())
		}
	})
}

// A failed journal fsync: no head.json publication, the object refused
// for good, nothing written, no later append or repair on it.
func TestRepairSyncFailure(t *testing.T) {
	t.Run("RepairHead", func(t *testing.T) {
		d, dir := degraded(t, 3)
		want, oldHead, names := journalBytes(t, dir), headBytes(t, dir), dirNames(t, dir)
		p := &syncProbe{t: t, dir: dir, fail: true}
		SetRepairSyncHookForTest(d, p.hook)
		err := d.RepairHead()
		if err == nil {
			t.Fatalf("RepairHead succeeded although the journal's fsync failed; head.json now %s", headBytes(t, dir))
		}
		if p.calls != 1 {
			t.Fatalf("journal fsync reached %d times", p.calls)
		}
		if got := headBytes(t, dir); !bytes.Equal(got, oldHead) {
			t.Fatalf("head.json published after a failed journal fsync:\nbefore %s\nafter  %s", oldHead, got)
		}
		ae := wantOutcome(t, err, OutcomeRefused)
		if ae.Stage != "repair" || !errors.Is(err, syscall.EINVAL) {
			t.Fatalf("%+v: want stage repair caused by the kernel's fsync error", ae)
		}
		if !bytes.Equal(journalBytes(t, dir), want) || dirNames(t, dir) != names {
			t.Fatal("a failed repair changed the journal or the directory")
		}
		if d.State() != StateRefused || !strings.Contains(d.Refused(), "head.json repair failed") || len(d.Records()) != 3 {
			t.Fatalf("%v %q", d.State(), d.Refused())
		}
		wantRefusedForever(t, d, dir)
		// A second repair on the same object can't revive it, and doesn't
		// reach the fsync again.
		p.fail = false
		err = d.RepairHead()
		if ae := wantOutcome(t, err, OutcomeRefused); ae.Stage != "refused" || p.calls != 1 || d.State() != StateRefused {
			t.Fatalf("second repair: %+v calls %d state %v", ae, p.calls, d.State())
		}
		if !bytes.Equal(headBytes(t, dir), oldHead) || !bytes.Equal(journalBytes(t, dir), want) {
			t.Fatal("the second repair wrote")
		}
		// Only a fresh Open adopts the record (one record, one head).
		wantReopen(t, dir, 3, want, StateMetadataDegraded)
	})
	t.Run("append to a degraded journal", func(t *testing.T) {
		d, dir := degraded(t, 2)
		want, oldHead := journalBytes(t, dir), headBytes(t, dir)
		p := &syncProbe{t: t, dir: dir, fail: true}
		SetRepairSyncHookForTest(d, p.hook)
		_, err := d.Append("TERMINAL", "t", 0, map[string]any{"state": "FAILED"})
		if err == nil {
			t.Fatal("Append succeeded although the repair's journal fsync failed")
		}
		if p.calls != 1 || !bytes.Equal(headBytes(t, dir), oldHead) {
			t.Fatalf("head.json published after a failed journal fsync (calls %d)", p.calls)
		}
		ae := wantOutcome(t, err, OutcomeRefused)
		if ae.Stage != "repair" || !errors.Is(err, syscall.EINVAL) || !bytes.Equal(journalBytes(t, dir), want) {
			t.Fatalf("%+v: or the record was written", ae)
		}
		wantRefusedForever(t, d, dir)
		wantReopen(t, dir, 2, want, StateMetadataDegraded)
	})
	t.Run("append's synchronous repair", func(t *testing.T) {
		j, dir := newOutcomeJournal(t)
		appendN(t, j, 2)
		oldHead := headBytes(t, dir)
		injectStages(t, dir, map[string]int{FaultHeadWrite: 1})
		p := &syncProbe{t: t, dir: dir, fail: true}
		SetRepairSyncHookForTest(j, p.hook)
		rec, err := j.Append("TERMINAL", "t", 0, map[string]any{"state": "FAILED"})
		if err == nil {
			t.Fatal("Append reported COMMITTED although its head update and the repair's journal fsync failed")
		}
		if p.calls != 1 || !bytes.Equal(headBytes(t, dir), oldHead) {
			t.Fatalf("head.json published after a failed journal fsync (calls %d)", p.calls)
		}
		ae := wantOutcome(t, err, OutcomeIndeterminate)
		if !ae.Durable || ae.Stage != "head" || rec.Seq != 3 || j.State() != StateRefused {
			t.Fatalf("%+v %+v %v", ae, rec, j.State())
		}
		want := journalBytes(t, dir)
		wantRefusedForever(t, j, dir)
		wantReopen(t, dir, 3, want, StateMetadataDegraded)
	})
}

// setsHook matches an assignment of a test seam (the repair sync hook,
// R-S slice 4 follow-up; the append hooks, slice 5a) or a call of its
// setter.
var setsHook = regexp.MustCompile(`repairSyncHook\s*=[^=]|SetRepairSyncHookForTest\(|appendHooks\s*=[^=]|SetAppendHooksForTest\(`)

// The seams are test-only: no production file sets them or calls their
// setters.
func TestRepairSyncHookTestOnly(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, de os.DirEntry, err error) error {
			if err != nil || de.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			b, err := os.ReadFile(p) //nolint:gosec // the repository's own sources
			if err != nil {
				return err
			}
			s := string(b)
			if strings.HasSuffix(p, filepath.Join("buildjournal", "testfault.go")) {
				return nil // the setter itself
			}
			if setsHook.MatchString(s) {
				t.Errorf("%s sets the repair sync hook", p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
