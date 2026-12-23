package buildjournal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// R-S slice 4: the commit point, head.json repair and adoption of a durable
// record beyond head.json.

// stageFaults fails stages of dir's journal: each named stage fails the
// given number of times (-1: always). It records every stage consulted, in
// order ("<stage>:<type>").
type stageFaults struct {
	mu   sync.Mutex
	left map[string]int
	seen []string
}

func injectStages(t *testing.T, dir string, left map[string]int) *stageFaults {
	t.Helper()
	sf := &stageFaults{left: left}
	restore := SetAppendFaultForTest(func(d, typ, stage string) error {
		if d != dir {
			return nil
		}
		sf.mu.Lock()
		defer sf.mu.Unlock()
		sf.seen = append(sf.seen, stage+":"+typ)
		if n, ok := sf.left[stage]; ok && n != 0 {
			sf.left[stage] = n - 1
			return fmt.Errorf("injected at %s", stage)
		}
		return nil
	})
	t.Cleanup(restore)
	return sf
}

// set makes stage fail n more times (0: no longer).
func (sf *stageFaults) set(stage string, n int) {
	sf.mu.Lock()
	defer sf.mu.Unlock()
	sf.left[stage] = n
}

// clear removes every pending fault (stages are still recorded).
func (sf *stageFaults) clear() {
	sf.mu.Lock()
	defer sf.mu.Unlock()
	sf.left = map[string]int{}
}

func (sf *stageFaults) stages() []string {
	sf.mu.Lock()
	defer sf.mu.Unlock()
	return append([]string(nil), sf.seen...)
}

// head is head.json's {seq, hash}, or seq -1 if absent.
func head(t *testing.T, dir string) (int64, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, HeadFile))
	if errors.Is(err, os.ErrNotExist) {
		return -1, ""
	}
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		Seq  int64  `json:"seq"`
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatal(err)
	}
	return h.Seq, h.Hash
}

func journalBytes(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// lagOne makes head.json name record n-1 (a crash after record n's fsync,
// before its head update), or removes it when n == 1.
func lagOne(t *testing.T, j *Journal, dir string) {
	t.Helper()
	recs := j.Records()
	if len(recs) == 1 {
		if err := os.Remove(filepath.Join(dir, HeadFile)); err != nil {
			t.Fatal(err)
		}
		return
	}
	r := recs[len(recs)-2]
	if err := writeAtomic(dir, HeadFile, []byte(fmt.Sprintf(`{"seq":%d,"hash":%q}`, r.Seq, r.Hash))); err != nil {
		t.Fatal(err)
	}
}

func appendN(t *testing.T, j *Journal, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := j.Append("STATE", "s", 0, map[string]any{"to": fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
}

// wantReopen checks a fresh Open of dir: usable (or degraded, then
// repaired), exactly n records whose bytes are want, head.json naming n;
// and that a second fresh Open is usable with nothing written.
func wantReopen(t *testing.T, dir string, n int, want []byte, wantState State) {
	t.Helper()
	j, v, err := Open(dir, time.Now, "boot")
	if err != nil || v.Corrupt != "" || v.Quarantined != "" || len(j.Records()) != n || j.State() != wantState {
		t.Fatalf("reopen: %v %+v records=%d state=%v want %v", err, v, len(j.Records()), j.State(), wantState)
	}
	if err := j.RepairHead(); err != nil || j.State() != StateUsable {
		t.Fatalf("repair at reopen: %v %v", err, j.State())
	}
	if !bytes.Equal(journalBytes(t, dir), want) {
		t.Fatal("the journal's bytes changed at reopen or repair")
	}
	if s, h := head(t, dir); s != int64(n) || h != j.Records()[n-1].Hash {
		t.Fatalf("head.json names %d, want %d", s, n)
	}
	before := files(t, dir)
	j2, _, err := Open(dir, time.Now, "boot")
	if err != nil || j2.State() != StateUsable || len(j2.Records()) != n || j2.RepairHead() != nil || files(t, dir) != before {
		t.Fatalf("second reopen not idempotent: %v %v", err, j2.State())
	}
}

// The commit-point matrix at head.json's update (after the record's
// durability point): each stage failing once (the synchronous repair
// succeeds: COMMITTED, usable), or always (the repair fails too:
// INDETERMINATE, durable, refused); then a fresh Open adopts the record,
// never twice, and a second Open is idempotent.
func TestCommitPointHeadStages(t *testing.T) {
	stages := []struct {
		head, repair string
		renamed      bool // head.json replaced before the failure
	}{
		{FaultHeadWrite, FaultRepairWrite, false},
		{FaultHeadFsync, FaultRepairFsync, false},
		{FaultHeadRename, FaultRepairRename, false},
		{FaultHeadDirSync, FaultRepairDirSync, true},
	}
	for _, st := range stages {
		t.Run(st.head+"/once", func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			appendN(t, j, 2)
			sf := injectStages(t, dir, map[string]int{st.head: 1})
			rec, err := j.Append("TERMINAL", "t", 0, map[string]any{"state": "FAILED"})
			if err != nil || rec.Seq != 3 || j.State() != StateUsable || j.Writable() != nil {
				t.Fatalf("%v %+v %v", err, rec, j.State())
			}
			got := strings.Join(sf.stages(), " ")
			if !strings.Contains(got, st.head+":TERMINAL") || !strings.Contains(got, FaultRepairJournalFsync+":TERMINAL") {
				t.Fatalf("no synchronous repair: %s", got)
			}
			if s, h := head(t, dir); s != 3 || h != rec.Hash {
				t.Fatalf("head.json %d", s)
			}
			t.Logf("MATRIX %s once: record complete, head new, COMMITTED, usable", st.head)
			wantReopen(t, dir, 3, journalBytes(t, dir), StateUsable)
		})
		t.Run(st.head+"/always", func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			appendN(t, j, 2)
			sf := injectStages(t, dir, map[string]int{st.head: -1, st.repair: -1})
			before := journalBytes(t, dir)
			rec, err := j.Append("TERMINAL", "t", 0, map[string]any{"state": "FAILED"})
			ae := wantOutcome(t, err, OutcomeIndeterminate)
			if ae.Stage != "head" || !ae.Durable || rec.Seq != 3 || j.State() != StateRefused {
				t.Fatalf("%+v %v", ae, j.State())
			}
			after := journalBytes(t, dir)
			line, _ := encodeLine(rec)
			if !bytes.Equal(after, append(append([]byte(nil), before...), line...)) {
				t.Fatal("the journal is not the previous bytes plus exactly the record")
			}
			s, _ := head(t, dir)
			wantHead := int64(2)
			if st.renamed {
				wantHead = 3 // replaced, its directory entry's durability unknown
			}
			if s != wantHead {
				t.Fatalf("head.json names %d, want %d", s, wantHead)
			}
			wantRefusedForever(t, j, dir)
			if j.RepairHead() == nil || j.State() != StateRefused {
				t.Fatal("a refused object repaired (revived)")
			}
			sf.clear()
			// A new object: the record exists once; adopted if head.json
			// lags; never appended again.
			wantState := StateMetadataDegraded
			if st.renamed {
				wantState = StateUsable
			}
			t.Logf("MATRIX %s always: record complete, head %s, INDETERMINATE durable, refused; reopen %v", st.head, map[bool]string{false: "old", true: "new"}[st.renamed], wantState)
			wantReopen(t, dir, 3, after, wantState)
		})
	}
}

// The record's own write and fsync stages are not affected: a fault before
// the write is NOT_COMMITTED with nothing written; FaultAfterCommit (the
// head update and its repair failing) is INDETERMINATE without a repair
// attempt.
func TestCommitPointBeforeAndAfterCommitFaults(t *testing.T) {
	j, dir := newOutcomeJournal(t)
	appendN(t, j, 1)
	sf := injectStages(t, dir, map[string]int{FaultBeforeWrite: 1})
	before := files(t, dir)
	_, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"})
	_ = wantOutcome(t, err, OutcomeNotCommitted)
	if files(t, dir) != before || j.State() != StateUsable {
		t.Fatal("NOT_COMMITTED wrote or changed state")
	}
	sf.set(FaultAfterCommit, 1)
	_, err = j.Append("STATE", "s", 0, map[string]any{"to": "Y"})
	if ae := wantOutcome(t, err, OutcomeIndeterminate); !ae.Durable || ae.Stage != "head" {
		t.Fatalf("%+v", ae)
	}
	for _, s := range sf.stages() {
		if strings.HasPrefix(s, "head-") || strings.HasPrefix(s, "repair-") {
			t.Fatalf("head update or repair attempted after FaultAfterCommit: %v", sf.stages())
		}
	}
}

// A durable record beyond head.json (head one behind, or absent with one
// record) is adopted: Open reports it metadata-degraded and writes
// nothing; RepairHead verifies, fsyncs and repairs head.json, writes no
// record and changes no journal byte; the record keeps its seq, time,
// payload and bytes.
func TestRepairHeadAdoption(t *testing.T) {
	for _, n := range []int{1, 3} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			appendN(t, j, n)
			last := j.Records()[n-1]
			lagOne(t, j, dir)
			want := journalBytes(t, dir)
			headBefore := files(t, dir)
			a, v, err := Open(dir, time.Now, "boot")
			if err != nil || v.Corrupt != "" || a.State() != StateMetadataDegraded || a.Writable() != nil {
				t.Fatalf("%v %+v %v", err, v, a.State())
			}
			if files(t, dir) != headBefore {
				t.Fatal("Open wrote")
			}
			sf := injectStages(t, dir, map[string]int{})
			if err := a.RepairHead(); err != nil || a.State() != StateUsable {
				t.Fatalf("%v %v", err, a.State())
			}
			got := sf.stages()
			if len(got) == 0 || got[0] != FaultRepairJournalFsync+":"+last.Type {
				t.Fatalf("journal not fsynced before head.json: %v", got)
			}
			if !bytes.Equal(journalBytes(t, dir), want) || len(a.Records()) != n {
				t.Fatal("adoption changed the journal")
			}
			adopted := a.Records()[n-1]
			if adopted.Seq != last.Seq || adopted.At != last.At || adopted.Hash != last.Hash || adopted.Str("to") != last.Str("to") {
				t.Fatalf("adopted %+v, was %+v", adopted, last)
			}
			if s, h := head(t, dir); s != int64(n) || h != last.Hash {
				t.Fatalf("head.json %d", s)
			}
			// Nothing to repair now: nil, nothing written.
			after := files(t, dir)
			if err := a.RepairHead(); err != nil || files(t, dir) != after {
				t.Fatal("a second repair wrote")
			}
			// The next record continues the chain after the adopted one.
			r, err := a.Append("STATE", "s", 0, map[string]any{"to": "next"})
			if err != nil || r.Seq != int64(n+1) || r.Prev != last.Hash {
				t.Fatalf("%v %+v", err, r)
			}
			wantReopen(t, dir, n+1, journalBytes(t, dir), StateUsable)
		})
	}
}

// An append to a metadata-degraded journal repairs head.json first (every
// repair stage before the record's own head update), then writes; a failed
// repair writes nothing of the record and refuses the journal.
func TestAppendRepairsFirst(t *testing.T) {
	t.Run("repaired", func(t *testing.T) {
		j, dir := newOutcomeJournal(t)
		appendN(t, j, 2)
		lagOne(t, j, dir)
		d, _, err := Open(dir, time.Now, "boot")
		if err != nil || d.State() != StateMetadataDegraded {
			t.Fatal(err)
		}
		sf := injectStages(t, dir, map[string]int{})
		rec, err := d.Append("TERMINAL", "t", 0, map[string]any{"state": "FAILED"})
		if err != nil || rec.Seq != 3 || d.State() != StateUsable {
			t.Fatalf("%v %v", err, d.State())
		}
		want := []string{
			FaultBeforeWrite + ":TERMINAL",
			FaultRepairJournalFsync + ":STATE", FaultRepairWrite + ":STATE", FaultRepairFsync + ":STATE", FaultRepairRename + ":STATE", FaultRepairDirSync + ":STATE",
			FaultRecordFsync + ":TERMINAL", FaultAfterCommit + ":TERMINAL",
			FaultHeadWrite + ":TERMINAL", FaultHeadFsync + ":TERMINAL", FaultHeadRename + ":TERMINAL", FaultHeadDirSync + ":TERMINAL",
		}
		if got := sf.stages(); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("order\n got %v\nwant %v", got, want)
		}
	})
	for _, stage := range []string{FaultRepairJournalFsync, FaultRepairWrite, FaultRepairFsync, FaultRepairRename, FaultRepairDirSync} {
		t.Run("repair fails at "+stage, func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			appendN(t, j, 2)
			lagOne(t, j, dir)
			want := journalBytes(t, dir)
			d, _, err := Open(dir, time.Now, "boot")
			if err != nil {
				t.Fatal(err)
			}
			injectStages(t, dir, map[string]int{stage: 1})
			_, err = d.Append("TERMINAL", "t", 0, map[string]any{"state": "FAILED"})
			ae := wantOutcome(t, err, OutcomeRefused)
			if ae.Stage != "repair" || d.State() != StateRefused || !bytes.Equal(journalBytes(t, dir), want) {
				t.Fatalf("%+v %v", ae, d.State())
			}
			wantRefusedForever(t, d, dir)
			wantState := StateMetadataDegraded
			if stage == FaultRepairDirSync {
				wantState = StateUsable // renamed before the failure
			}
			wantReopen(t, dir, 2, want, wantState)
		})
	}
}

// RepairHead's failures: each stage refuses the journal (OutcomeRefused,
// stage repair), changes no journal byte, never advances head.json beyond
// the validated journal; the object stays refused (never revived; a later
// successful-looking state of the files doesn't change it); a new Open
// repairs.
func TestRepairHeadFailures(t *testing.T) {
	for _, stage := range []string{FaultRepairJournalFsync, FaultRepairWrite, FaultRepairFsync, FaultRepairRename, FaultRepairDirSync} {
		t.Run(stage, func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			appendN(t, j, 2)
			lagOne(t, j, dir)
			want := journalBytes(t, dir)
			d, _, err := Open(dir, time.Now, "boot")
			if err != nil {
				t.Fatal(err)
			}
			injectStages(t, dir, map[string]int{stage: 1})
			err = d.RepairHead()
			ae := wantOutcome(t, err, OutcomeRefused)
			if ae.Stage != "repair" || d.State() != StateRefused || !strings.Contains(d.Refused(), "head.json repair failed") {
				t.Fatalf("%+v %v %q", ae, d.State(), d.Refused())
			}
			if !bytes.Equal(journalBytes(t, dir), want) {
				t.Fatal("the journal changed")
			}
			if s, _ := head(t, dir); s > 2 {
				t.Fatalf("head.json advanced beyond the journal: %d", s)
			}
			// Never revived: the fault is spent, the repair would now
			// succeed, the object still refuses.
			if err := d.RepairHead(); !errors.Is(err, ErrJournalRefused) || d.State() != StateRefused {
				t.Fatalf("revived: %v %v", err, d.State())
			}
			wantRefusedForever(t, d, dir)
			wantState := StateMetadataDegraded
			if stage == FaultRepairDirSync {
				wantState = StateUsable
			}
			wantReopen(t, dir, 2, want, wantState)
		})
	}
}

// The repair validates the file against the records Open validated: a
// file that changed after Open (extra bytes, a valid record another writer
// appended, a changed byte of the adopted record) is never named by
// head.json; the journal is refused and nothing is written.
func TestRepairValidatesBeforeNaming(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, dir string, other *Journal)
	}{
		{"extra bytes", func(t *testing.T, dir string, _ *Journal) {
			f, err := os.OpenFile(filepath.Join(dir, JournalFile), os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString(`{"seq":3`)
			_ = f.Close()
		}},
		{"a valid record appended by another object", func(t *testing.T, _ string, other *Journal) {
			if _, err := other.Append("STATE", "s", 0, map[string]any{"to": "other"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"a changed byte of the adopted record (same size)", func(t *testing.T, dir string, _ *Journal) {
			p := filepath.Join(dir, JournalFile)
			b := journalBytes(t, dir)
			i := bytes.LastIndex(b, []byte(`"to":"1"`))
			if i < 0 {
				t.Fatal("record not found")
			}
			b[i+6] = '9'
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			appendN(t, j, 2)
			lagOne(t, j, dir)
			d, _, err := Open(dir, time.Now, "boot")
			if err != nil || d.State() != StateMetadataDegraded {
				t.Fatal(err)
			}
			other, _, err := Open(dir, time.Now, "boot")
			if err != nil {
				t.Fatal(err)
			}
			tc.change(t, dir, other)
			before := files(t, dir)
			err = d.RepairHead()
			_ = wantOutcome(t, err, OutcomeRefused)
			if d.State() != StateRefused {
				t.Fatal(d.State())
			}
			if files(t, dir) != before {
				t.Fatal("the repair wrote after a validation failure")
			}
		})
	}
}

// Open's head classification (unchanged by slice 4, now with the repair):
// only exactly one valid record beyond head.json (or none and one record)
// is adoptable; a head ahead, two behind, invalid, with another hash, or
// missing with several records is corrupt, never repaired; a torn tail is
// quarantined (distinct from adoption) and a valid record before it is
// adopted.
func TestOpenHeadClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		head func(recs []Record) string // "" removes head.json
		want State
	}{
		{"current", func(r []Record) string { return fmt.Sprintf(`{"seq":3,"hash":%q}`, r[2].Hash) }, StateUsable},
		{"one behind", func(r []Record) string { return fmt.Sprintf(`{"seq":2,"hash":%q}`, r[1].Hash) }, StateMetadataDegraded},
		{"two behind", func(r []Record) string { return fmt.Sprintf(`{"seq":1,"hash":%q}`, r[0].Hash) }, StateCorrupt},
		{"ahead", func(r []Record) string { return fmt.Sprintf(`{"seq":4,"hash":%q}`, r[2].Hash) }, StateCorrupt},
		{"other hash", func(r []Record) string { return fmt.Sprintf(`{"seq":2,"hash":%q}`, r[2].Hash) }, StateCorrupt},
		{"malformed", func([]Record) string { return `{"seq":3,` }, StateCorrupt},
		{"unknown field", func(r []Record) string { return fmt.Sprintf(`{"seq":3,"hash":%q,"x":1}`, r[2].Hash) }, StateCorrupt},
		{"missing, three records", func([]Record) string { return "" }, StateCorrupt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, dir := newOutcomeJournal(t)
			appendN(t, j, 3)
			h := filepath.Join(dir, HeadFile)
			if s := tc.head(j.Records()); s == "" {
				_ = os.Remove(h)
			} else if err := os.WriteFile(h, []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
			o, _, err := Open(dir, time.Now, "boot")
			if err != nil || o.State() != tc.want {
				t.Fatalf("%v %v, want %v", err, o.State(), tc.want)
			}
			if tc.want == StateCorrupt {
				before := files(t, dir)
				err := o.RepairHead()
				_ = wantOutcome(t, err, OutcomeRefused)
				if !errors.Is(err, ErrCorrupt) || files(t, dir) != before || o.State() != StateCorrupt {
					t.Fatal("a corrupt journal was repaired or written")
				}
			}
		})
	}
	t.Run("torn tail after a record beyond head.json", func(t *testing.T) {
		j, dir := newOutcomeJournal(t)
		appendN(t, j, 3)
		lagOne(t, j, dir)
		want := journalBytes(t, dir)
		f, err := os.OpenFile(filepath.Join(dir, JournalFile), os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString(`{"seq":4,"prev":"`)
		_ = f.Close()
		o, v, err := Open(dir, time.Now, "boot")
		if err != nil || v.Quarantined == "" || o.State() != StateMetadataDegraded || len(o.Records()) != 3 {
			t.Fatalf("%v %+v %v", err, v, o.State())
		}
		if err := o.RepairHead(); err != nil || !bytes.Equal(journalBytes(t, dir), want) {
			t.Fatalf("%v", err)
		}
		if s, _ := head(t, dir); s != 3 {
			t.Fatal(s)
		}
	})
}

// Two objects on one degraded journal (what the owner lock excludes;
// within the threat model a second object is never opened): both repairs
// name the same validated record; the first append makes the other
// object's append REFUSED (size drift), nothing written by it.
func TestCompetingObjectsRepair(t *testing.T) {
	j, dir := newOutcomeJournal(t)
	appendN(t, j, 2)
	lagOne(t, j, dir)
	a, _, err := Open(dir, time.Now, "boot")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := Open(dir, time.Now, "boot")
	if err != nil {
		t.Fatal(err)
	}
	if a.RepairHead() != nil || b.RepairHead() != nil {
		t.Fatal("repair")
	}
	if _, err := a.Append("STATE", "s", 0, map[string]any{"to": "a"}); err != nil {
		t.Fatal(err)
	}
	before := files(t, dir)
	_, err = b.Append("STATE", "s", 0, map[string]any{"to": "b"})
	if ae := wantOutcome(t, err, OutcomeRefused); ae.Stage != "size" || files(t, dir) != before {
		t.Fatalf("%+v", ae)
	}
	wantReopen(t, dir, 3, journalBytes(t, dir), StateUsable)
}

// Concurrent appends, repairs and state reads on one adopted-pending
// object (-race): every repair either repairs or finds nothing to do;
// appends are serialized after the repair; the result is one gap-free chain
// whose head.json names its last record.
func TestConcurrentAppendRepairState(t *testing.T) {
	j, dir := newOutcomeJournal(t)
	appendN(t, j, 2)
	lagOne(t, j, dir)
	d, _, err := Open(dir, time.Now, "boot")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 8; i++ {
		wg.Add(3)
		go func(i int) {
			defer wg.Done()
			if _, err := d.Append("STATE", "s", 0, map[string]any{"to": fmt.Sprint(i)}); err != nil {
				errs <- err
			}
		}(i)
		go func() {
			defer wg.Done()
			if err := d.RepairHead(); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if s := d.State(); s == StateRefused || s == StateCorrupt {
				errs <- fmt.Errorf("state %v", s)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if d.State() != StateUsable || len(d.Records()) != 10 {
		t.Fatalf("%v %d", d.State(), len(d.Records()))
	}
	wantReopen(t, dir, 10, journalBytes(t, dir), StateUsable)
}

// The record's fsync failing after its complete write. Never COMMITTED,
// never Durable, head.json untouched.
//
// Slice 4 expected INDETERMINATE and refused, the complete line left in
// the file for a new Open to adopt. Superseded (R-S slice 5a, owner
// decision D2): the verified cleanup proves the line is exactly the
// attempt, copies it, truncates and fsyncs: NOT_COMMITTED, usable. The
// slice 4 expectation still holds when the cleanup can't complete (here:
// its truncation fails): INDETERMINATE, refused, the line in the file, and
// a new Open adopts it as any surviving valid record (implementation
// notes, limitations).
func TestRecordFsyncFailure(t *testing.T) {
	t.Run("cleanup verified (slice 5a)", func(t *testing.T) {
		j, dir := newOutcomeJournal(t)
		appendN(t, j, 2)
		sf := injectStages(t, dir, map[string]int{FaultRecordFsync: 1})
		before := files(t, dir)
		rec, err := j.Append("GATE", "realization", 0, map[string]any{"pid": int64(1)})
		ae := wantOutcome(t, err, OutcomeNotCommitted)
		if ae.Stage != "fsync" || ae.Durable || ae.Cleanup != "verified" || rec.Seq != 0 || j.State() != StateUsable || len(j.Records()) != 2 {
			t.Fatalf("%+v %+v %v", ae, rec, j.State())
		}
		for _, s := range sf.stages() {
			if strings.HasPrefix(s, "head-") || strings.HasPrefix(s, "repair-") {
				t.Fatalf("head.json touched after a failed fsync: %v", sf.stages())
			}
		}
		if files(t, dir) != before {
			t.Fatal("the journal or head.json changed")
		}
		r, err := j.Append("STATE", "s", 0, map[string]any{"to": "after"})
		if err != nil || r.Seq != 3 {
			t.Fatalf("%v %+v", err, r)
		}
		sf.clear()
		wantReopen(t, dir, 3, journalBytes(t, dir), StateUsable)
	})
	t.Run("cleanup fails (slice 4 expectation)", func(t *testing.T) {
		j, dir := newOutcomeJournal(t)
		appendN(t, j, 2)
		sf := injectStages(t, dir, map[string]int{FaultRecordFsync: 1, FaultCleanupTruncate: 1})
		before := files(t, dir)
		rec, err := j.Append("GATE", "realization", 0, map[string]any{"pid": int64(1)})
		ae := wantOutcome(t, err, OutcomeIndeterminate)
		if ae.Stage != "fsync" || ae.Durable || ae.Cleanup != "failed at "+FaultCleanupTruncate || rec.Seq != 0 || j.State() != StateRefused || len(j.Records()) != 2 {
			t.Fatalf("%+v %+v %v", ae, rec, j.State())
		}
		if s, _ := head(t, dir); s != 2 {
			t.Fatal(s)
		}
		after := journalBytes(t, dir)
		if len(after) <= len(before) {
			t.Fatal("the written line is not in the file")
		}
		wantRefusedForever(t, j, dir)
		sf.clear()
		wantReopen(t, dir, 3, after, StateMetadataDegraded)
	})
}
