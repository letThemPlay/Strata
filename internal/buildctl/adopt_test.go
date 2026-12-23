package buildctl

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
)

// R-S slice 4: startup recovery adopts a durable record beyond head.json
// (journal fsynced, head.json repaired, no record written) before any
// other recovery step; a failed adoption refuses the journal and stops
// recovery (host builds unavailable); the original append's INDETERMINATE
// outcome is never turned into COMMITTED.

func (e *env) headPath() string {
	return filepath.Join(filepath.Dir(e.journalPath()), buildjournal.HeadFile)
}

func (e *env) headSeq() int64 {
	e.t.Helper()
	b, err := os.ReadFile(e.headPath())
	if err != nil {
		e.t.Fatal(err)
	}
	var h struct {
		Seq int64 `json:"seq"`
	}
	if err := json.Unmarshal(b, &h); err != nil {
		e.t.Fatal(err)
	}
	return h.Seq
}

func (e *env) journalBytes() []byte {
	e.t.Helper()
	b, err := os.ReadFile(e.journalPath())
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// lagHead makes head.json name the next-to-last record (a crash after the
// last record's fsync, before its head update).
func (e *env) lagHead() {
	e.t.Helper()
	lines := bytes.Split(bytes.TrimSpace(e.journalBytes()), []byte("\n"))
	prev := lines[len(lines)-2]
	_, hash, _ := bytes.Cut(prev, []byte(" sha256:"))
	h := fmt.Sprintf(`{"seq":%d,"hash":%q}`, len(lines)-1, hash)
	if err := os.WriteFile(e.headPath(), []byte(h), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// A workflow record whose head.json update failed (INDETERMINATE: the
// caller's outcome; the journal refused, nothing after it): a restart
// adopts the durable record (once, its bytes unchanged), repairs head.json,
// then recovery settles the build; a second restart changes nothing.
func TestRecoveryAdoptsIndeterminateRecord(t *testing.T) {
	for _, typ := range []string{"PLAN", "DRYRUN", "FINAL_CHECK"} {
		t.Run(typ, func(t *testing.T) {
			e := newEnv(t)
			rule := e.inject(typ, buildjournal.FaultAfterCommit)
			id := startBuild(t, e)
			e.m.Wait()
			rule.hit(t)
			e.clearFaults()
			ts := e.fileTypes()
			if ts[len(ts)-1] != typ || e.headSeq() != int64(len(ts)-1) {
				t.Fatalf("records %v head %d", ts, e.headSeq())
			}
			e.wantJournalRefused(id) // the original caller's INDETERMINATE: never COMMITTED
			before := e.journalBytes()

			if err := e.restartRecover(); err != nil {
				t.Fatal(err)
			}
			j, _ := e.m.journal(id)
			after := e.journalBytes()
			if !bytes.HasPrefix(after, before) || countRec(j, typ, "") != 1 {
				t.Fatalf("the adopted %s rewritten or duplicated: %v", typ, e.fileTypes())
			}
			if j.State() != buildjournal.StateUsable || e.headSeq() != int64(len(j.Records())) {
				t.Fatalf("state %v head %d of %d", j.State(), e.headSeq(), len(j.Records()))
			}
			r := show(t, e.m, id)
			if r.State != hostbuild.StateFailed || !r.Settled || r.Journal != nil {
				t.Fatalf("%+v %+v", r.Summary, r.Journal)
			}
			if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
				t.Fatalf("%+v", a)
			}
			if err := e.restartRecover(); err != nil || !bytes.Equal(e.journalBytes(), after) {
				t.Fatalf("a second restart changed the journal: %v", err)
			}
		})
	}
}

// Adoption failing at each repair stage: recovery stops with the journal
// refused (host builds unavailable: no admission), no journal byte
// changed, head.json never beyond the journal; a later restart adopts.
func TestRecoveryAdoptionFails(t *testing.T) {
	for _, stage := range []string{buildjournal.FaultRepairJournalFsync, buildjournal.FaultRepairWrite, buildjournal.FaultRepairFsync, buildjournal.FaultRepairRename, buildjournal.FaultRepairDirSync} {
		t.Run(stage, func(t *testing.T) {
			e := newEnv(t)
			id := startBuild(t, e)
			e.m.Wait()
			if r := show(t, e.m, id); r.State != hostbuild.StateSucceeded || !r.Settled {
				t.Fatalf("%+v", r.Summary)
			}
			e.lagHead()
			before := e.journalBytes()
			ts := e.fileTypes()
			n := int64(len(ts))
			rule := e.inject(ts[len(ts)-1], stage)
			err := e.restartRecover()
			rule.hit(t)
			e.clearFaults()
			if err == nil || !strings.Contains(err.Error(), "adopting") || !errors.Is(err, buildjournal.ErrJournalRefused) {
				t.Fatalf("recovery: %v", err)
			}
			if _, aerr := e.m.Admission(); aerr == nil {
				t.Fatal("host builds usable after a failed adoption")
			}
			if !bytes.Equal(e.journalBytes(), before) || e.headSeq() > n {
				t.Fatalf("journal changed or head.json beyond it (%d of %d)", e.headSeq(), n)
			}
			if err := e.restartRecover(); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(e.journalBytes(), before) || e.headSeq() != n {
				t.Fatalf("after adoption: head %d of %d, %v", e.headSeq(), n, e.fileTypes())
			}
			if r := show(t, e.m, id); r.State != hostbuild.StateSucceeded || r.Journal != nil {
				t.Fatalf("%+v %+v", r.Summary, r.Journal)
			}
			if a, _ := e.m.Admission(); a.State != hostbuild.AdmissionOpen {
				t.Fatalf("%+v", a)
			}
		})
	}
}

// After adoption completed, a failure before the rest of recovery (a
// crash there): the next restart finds head.json current (nothing to
// adopt) and completes recovery; the adopted record is never written
// again.
func TestRecoveryStopsAfterAdoption(t *testing.T) {
	e := newEnv(t)
	rule := e.inject("DRYRUN", buildjournal.FaultAfterCommit)
	id := startBuild(t, e)
	e.m.Wait()
	rule.hit(t)
	e.clearFaults()
	n := len(e.fileTypes())
	stop := e.inject("STATE", buildjournal.FaultBeforeWrite) // recovery's first record
	err := e.restartRecover()
	stop.hit(t)
	e.clearFaults()
	if err == nil || strings.Contains(err.Error(), "adopting") {
		t.Fatalf("recovery: %v", err)
	}
	if e.headSeq() != int64(n) || len(e.fileTypes()) != n {
		t.Fatalf("adoption not complete before the stop: head %d of %d, %v", e.headSeq(), n, e.fileTypes())
	}
	adopted := e.journalBytes()
	if err := e.restartRecover(); err != nil {
		t.Fatal(err)
	}
	j, _ := e.m.journal(id)
	if countRec(j, "DRYRUN", "") != 1 || countRec(j, "TERMINAL", "") != 1 || !bytes.HasPrefix(e.journalBytes(), adopted) {
		t.Fatalf("%v", e.fileTypes())
	}
	if r := show(t, e.m, id); r.State != hostbuild.StateFailed || !r.Settled {
		t.Fatalf("%+v", r.Summary)
	}
}
