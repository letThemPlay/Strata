package buildjournal

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// R-S slice 3: typed append outcomes and journal states.

func newOutcomeJournal(t *testing.T) (*Journal, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), id)
	j, err := Create(dir, Registration{BuildID: id, OutPath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-x"}, time.Now, "boot")
	if err != nil {
		t.Fatal(err)
	}
	return j, dir
}

// files is the journal's and head.json's bytes ("<absent>" if missing).
func files(t *testing.T, dir string) string {
	t.Helper()
	var b bytes.Buffer
	for _, n := range []string{JournalFile, HeadFile} {
		d, err := os.ReadFile(filepath.Join(dir, n))
		switch {
		case errors.Is(err, os.ErrNotExist):
			b.WriteString(n + ":<absent>\n")
		case err != nil:
			b.WriteString(n + ":<" + err.Error() + ">\n")
		default:
			b.WriteString(n + ":" + string(d) + "\n")
		}
	}
	return b.String()
}

func appendErr(t *testing.T, err error) *AppendError {
	t.Helper()
	var ae *AppendError
	if !errors.As(err, &ae) {
		t.Fatalf("not an *AppendError: %v", err)
	}
	return ae
}

// wantOutcome checks err's outcome and that it matches exactly its
// sentinels (and not the others) through three wrapping layers and a join.
func wantOutcome(t *testing.T, err error, o Outcome) *AppendError {
	t.Helper()
	wrapped := fmt.Errorf("caller: %w", fmt.Errorf("journal: %w", fmt.Errorf("op: %w", err)))
	joined := errors.Join(errors.New("other"), wrapped)
	ae := appendErr(t, joined)
	if ae.Outcome != o {
		t.Fatalf("outcome %s, want %s (%v)", ae.Outcome, o, err)
	}
	if got, ok := OutcomeOf(wrapped); !ok || got != o {
		t.Fatalf("OutcomeOf %v %v", got, ok)
	}
	want := map[error]bool{
		ErrNotCommitted:   o == OutcomeNotCommitted,
		ErrIndeterminate:  o == OutcomeIndeterminate,
		ErrJournalRefused: o == OutcomeIndeterminate || o == OutcomeRefused,
	}
	for s, w := range want {
		for _, e := range []error{err, wrapped, joined} {
			if errors.Is(e, s) != w {
				t.Fatalf("%s: errors.Is(%q) = %v, want %v", o, s, !w, w)
			}
		}
	}
	return ae
}

func TestOutcomeOf(t *testing.T) {
	if o, ok := OutcomeOf(nil); !ok || o != OutcomeCommitted {
		t.Fatal(o, ok)
	}
	if _, ok := OutcomeOf(errors.New("x")); ok {
		t.Fatal("a non-append error has an outcome")
	}
	for o, s := range map[Outcome]string{OutcomeCommitted: "COMMITTED", OutcomeNotCommitted: "NOT_COMMITTED", OutcomeIndeterminate: "INDETERMINATE", OutcomeRefused: "REFUSED"} {
		if o.String() != s {
			t.Fatal(o.String())
		}
	}
	for st, s := range map[State]string{StateUsable: "usable", StateMetadataDegraded: "metadata-degraded", StateRefused: "refused", StateCorrupt: "corrupt"} {
		if st.String() != s {
			t.Fatal(st.String())
		}
	}
}

func TestAppendCommitted(t *testing.T) {
	j, _ := newOutcomeJournal(t)
	rec, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"})
	if err != nil || rec.Seq != 1 || j.State() != StateUsable || j.Writable() != nil {
		t.Fatalf("%v %+v %v", err, rec, j.State())
	}
}

// NOT_COMMITTED: nothing written, the journal stays usable and appends.
func TestAppendNotCommitted(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stage string
		do    func(j *Journal, dir string) error
	}{
		{"unknown type", "validate", func(j *Journal, _ string) error {
			_, err := j.Append("NO_SUCH_TYPE", "s", 0, nil)
			return err
		}},
		{"invalid payload", "validate", func(j *Journal, _ string) error {
			_, err := j.Append("STATE", "s", 0, map[string]any{"x": 1.5})
			return err
		}},
		{"fault before write", "validate", func(j *Journal, dir string) error {
			restore := SetAppendFaultForTest(func(d, _, s string) error {
				if d == dir && s == FaultBeforeWrite {
					return errors.New("injected")
				}
				return nil
			})
			defer restore()
			_, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"})
			return err
		}},
		{"journal can't be opened", "open", func(j *Journal, dir string) error {
			p := filepath.Join(dir, JournalFile)
			if err := os.Rename(p, p+".away"); err != nil {
				return err
			}
			defer func() { _ = os.Rename(p+".away", p) }()
			_, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			if _, err := j.Append("ADMITTED", "a", 0, map[string]any{"uid": int64(1)}); err != nil {
				t.Fatal(err)
			}
			before := files(t, dir)
			err := tc.do(j, dir)
			ae := wantOutcome(t, err, OutcomeNotCommitted)
			if ae.Stage != tc.stage || ae.Seq != 2 || ae.Durable {
				t.Fatalf("%+v", ae)
			}
			if after := files(t, dir); after != before || len(j.Records()) != 1 {
				t.Fatalf("wrote:\n%s\n%s", before, after)
			}
			if j.State() != StateUsable || j.Refused() != "" || j.Writable() != nil {
				t.Fatalf("state %v %q", j.State(), j.Refused())
			}
			if rec, err := j.Append("STATE", "s", 0, map[string]any{"to": "Y"}); err != nil || rec.Seq != 2 {
				t.Fatalf("append after NOT_COMMITTED: %v %+v", err, rec)
			}
		})
	}
}

// wantRefusedForever: every later append (any type) is REFUSED, writes
// nothing (no bytes, no head.json), and the object stays refused.
func wantRefusedForever(t *testing.T, j *Journal, dir string) {
	t.Helper()
	before := files(t, dir)
	n := len(j.Records())
	if j.State() != StateRefused || j.Refused() == "" {
		t.Fatalf("state %v %q", j.State(), j.Refused())
	}
	if err := j.Writable(); err == nil || !errors.Is(err, ErrJournalRefused) || errors.Is(err, ErrCorrupt) {
		t.Fatalf("Writable: %v", err)
	}
	for _, typ := range []string{"STATE", "TERMINAL", "ROOT_INTENT", "ROOTS_RELEASE_INTENT", "RECOVERY", "NO_SUCH_TYPE"} {
		_, err := j.Append(typ, "s", 0, map[string]any{"to": "Z"})
		ae := wantOutcome(t, err, OutcomeRefused)
		if ae.Stage != "refused" || errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: %+v", typ, ae)
		}
	}
	if after := files(t, dir); after != before || len(j.Records()) != n || j.State() != StateRefused {
		t.Fatalf("refused journal changed:\n%s\n%s", before, after)
	}
}

// Size drift: REFUSED, nothing written, refused from now on.
func TestAppendSizeDriftRefuses(t *testing.T) {
	j, dir := newOutcomeJournal(t)
	if _, err := j.Append("ADMITTED", "a", 0, map[string]any{"uid": int64(1)}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, JournalFile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":`)
	_ = f.Close()
	before := files(t, dir)
	_, err = j.Append("STATE", "s", 0, map[string]any{"to": "X"})
	ae := wantOutcome(t, err, OutcomeRefused)
	if ae.Stage != "size" || !errors.Is(err, ErrSizeDrift) || errors.Is(err, ErrCorrupt) {
		t.Fatalf("%+v", ae)
	}
	if files(t, dir) != before {
		t.Fatal("size drift wrote")
	}
	wantRefusedForever(t, j, dir)
}

// The journal path a symbolic link to /dev/full. Until R-S slice 5a the
// write went through the link (ENOSPC) and was INDETERMINATE. Superseded
// (slice 5a, owner decision D4): the journal is opened O_NOFOLLOW, so the
// append is REFUSED at open with nothing written anywhere, and the object
// is refused from now on; the record isn't in Records. (A real write
// error on a regular journal: cleanup_test.go.)
func TestAppendWriteErrorIndeterminate(t *testing.T) {
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Fatalf("this test needs /dev/full: %v", err)
	}
	j, dir := newOutcomeJournal(t)
	p := filepath.Join(dir, JournalFile)
	if err := os.Rename(p, p+".away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/full", p); err != nil {
		t.Fatal(err)
	}
	_, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"})
	// The real (empty) journal back: /dev/full is never read.
	if rerr := os.Remove(p); rerr != nil {
		t.Fatal(rerr)
	}
	if rerr := os.Rename(p+".away", p); rerr != nil {
		t.Fatal(rerr)
	}
	ae := wantOutcome(t, err, OutcomeRefused)
	if ae.Stage != "open" || ae.Durable || ae.Cleanup != "" || len(j.Records()) != 0 || !errors.Is(err, syscall.ELOOP) {
		t.Fatalf("%+v %d", ae, len(j.Records()))
	}
	if _, err := os.Stat(filepath.Join(dir, HeadFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("head.json written: %v", err)
	}
	wantRefusedForever(t, j, dir)
}

// A head.json failure after the record's fsync (head.json is a directory:
// the rename fails): INDETERMINATE (not committed, never nil), Durable;
// refused from now on; a new object (restart) is metadata-degraded with
// the record, and appends.
func TestAppendHeadFailureIndeterminate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		inject func(t *testing.T, dir string) func()
	}{
		{"head.json not replaceable", func(t *testing.T, dir string) func() {
			h := filepath.Join(dir, HeadFile)
			prev, err := os.ReadFile(h)
			if err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(h)
			if err := os.Mkdir(h, 0o700); err != nil {
				t.Fatal(err)
			}
			return func() { // the head.json the failed replacement left: record 1
				_ = os.Remove(h)
				if err := os.WriteFile(h, prev, 0o600); err != nil { //nolint:gosec // the test's own temporary directory
					t.Fatal(err)
				}
			}
		}},
		{"fault after commit", func(_ *testing.T, dir string) func() {
			return SetAppendFaultForTest(func(d, _, s string) error {
				if d == dir && s == FaultAfterCommit {
					return errors.New("injected")
				}
				return nil
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			if _, err := j.Append("ADMITTED", "a", 0, map[string]any{"uid": int64(1)}); err != nil {
				t.Fatal(err)
			}
			undo := tc.inject(t, dir)
			rec, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"})
			ae := wantOutcome(t, err, OutcomeIndeterminate)
			if ae.Stage != "head" || !ae.Durable || rec.Seq != 2 || len(j.Records()) != 2 {
				t.Fatalf("%+v %+v %d", ae, rec, len(j.Records()))
			}
			wantRefusedForever(t, j, dir)
			undo()
			// Refusal is per object, never persisted: a new process opens
			// the files; the head lags one record (metadata-degraded).
			j2, _, err := Open(dir, time.Now, "boot")
			if err != nil || len(j2.Records()) != 2 || j2.State() != StateMetadataDegraded || j2.Refused() != "" || j2.Writable() != nil {
				t.Fatalf("reopen: %v %d %v", err, len(j2.Records()), j2.State())
			}
			if _, err := j2.Append("STATE", "s", 0, map[string]any{"to": "Y"}); err != nil || j2.State() != StateUsable {
				t.Fatalf("%v %v", err, j2.State())
			}
		})
	}
}

// Corrupt, refused and metadata-degraded are distinct.
func TestStatesDistinct(t *testing.T) {
	// Metadata-degraded: head.json one record behind; appends accepted.
	j, dir := newOutcomeJournal(t)
	for i := 0; i < 2; i++ {
		if _, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"}); err != nil {
			t.Fatal(err)
		}
	}
	r := j.Records()[0]
	if err := writeAtomic(dir, HeadFile, []byte(fmt.Sprintf(`{"seq":1,"hash":%q}`, r.Hash))); err != nil {
		t.Fatal(err)
	}
	d, _, err := Open(dir, time.Now, "boot")
	if err != nil || d.State() != StateMetadataDegraded || d.Corrupt() != "" || d.Refused() != "" || d.Writable() != nil {
		t.Fatalf("degraded: %v %v", err, d.State())
	}
	// No repair at Open: a second Open is still degraded (nothing written).
	if u, _, err := Open(dir, time.Now, "boot"); err != nil || u.State() != StateMetadataDegraded {
		t.Fatal(err)
	}

	// Corrupt: REFUSED with ErrCorrupt (and ErrJournalRefused), state
	// corrupt, never "refused" (Refused() empty); nothing written.
	if err := writeAtomic(dir, HeadFile, []byte(`{"seq":9,"hash":"x"}`)); err != nil {
		t.Fatal(err)
	}
	c, _, err := Open(dir, time.Now, "boot")
	if err != nil || c.State() != StateCorrupt || c.Refused() != "" {
		t.Fatalf("corrupt: %v %v", err, c.State())
	}
	before := files(t, dir)
	_, err = c.Append("STATE", "s", 0, map[string]any{"to": "X"})
	ae := wantOutcome(t, err, OutcomeRefused)
	if ae.Stage != "corrupt" || !errors.Is(err, ErrCorrupt) || !errors.Is(c.Writable(), ErrCorrupt) || files(t, dir) != before {
		t.Fatalf("%+v", ae)
	}
	if c.State() != StateCorrupt || c.Refused() != "" {
		t.Fatalf("corrupt became %v", c.State())
	}

	// Refused: not corrupt.
	j2, dir2 := newOutcomeJournal(t)
	restore := SetAppendFaultForTest(func(d, _, s string) error {
		if d == dir2 && s == FaultAfterCommit {
			return errors.New("injected")
		}
		return nil
	})
	_, err = j2.Append("STATE", "s", 0, map[string]any{"to": "X"})
	restore()
	if !errors.Is(err, ErrIndeterminate) || errors.Is(err, ErrCorrupt) || j2.State() != StateRefused || j2.Corrupt() != "" {
		t.Fatalf("refused: %v %v", err, j2.State())
	}
}
