//go:build faultinject && linux

package buildjournal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// R-S slice 5b: crash consistency of the failed-append cleanup (slice 5a)
// at every cleanup crash point, same boot (a real SIGKILL of a separate
// process, then a fresh Open as a new process's startup would make it).
// The VM suites repeat this with the controller and, in the boot suite,
// with a hard VM stop.

const crashHelperEnv = "STRATA_CLEANUP_CRASH_HELPER"

// cleanupPoints are the crash points in cleanup order, each with the last
// cleanup step (slice 5a stage) consulted before it ("" none).
var cleanupPoints = []struct{ point, lastStep string }{
	{"begin", ""},
	{"after-stat", FaultCleanupStat},
	{"after-read", FaultCleanupRead},
	{"after-quarantine-create", FaultQuarantineCreate},
	{"quarantine-partial", FaultQuarantineWrite},
	{"after-quarantine-write", FaultQuarantineWrite},
	{"after-quarantine-fsync", FaultQuarantineFsync},
	{"after-quarantine-close", FaultQuarantineClose},
	{"after-quarantine-dirsync", FaultQuarantineDirSync},
	{"after-truncate", FaultCleanupTruncate},
	{"after-truncate-fsync", FaultCleanupFsync},
	{"after-verify", FaultCleanupVerify},
}

// TestCleanupCrashHelper is the child of TestCleanupCrashPoints (not a
// test by itself): it opens the journal, records each cleanup step it
// reaches (the stage hook, to a log outside the build directory), and
// appends one STATE record with STRATA_FAULTPOINT set by the parent.
// Reaching the end means the fault point was not hit.
func TestCleanupCrashHelper(t *testing.T) {
	dir := os.Getenv(crashHelperEnv)
	if dir == "" {
		t.Skip("helper process only")
	}
	j, _, err := Open(dir, time.Now, "boot")
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.OpenFile(dir+".steps", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // the parent test's temporary directory
	if err != nil {
		t.Fatal(err)
	}
	SetAppendHooksForTest(j, nil, func(stage string, _ *os.File) {
		_, _ = log.WriteString(stage + "\n")
	})
	_, err = j.Append("STATE", "s", 0, map[string]any{"to": "crash"})
	_ = os.WriteFile(dir+".returned", []byte(fmt.Sprint(err)), 0o600) //nolint:gosec // the parent test's temporary directory
}

func listing(t *testing.T, dir string) string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, e := range ents {
		d, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s %x\n", e.Name(), sha256.Sum256(d))
	}
	return b.String()
}

// TestCleanupCrashPoints: for each failure (record fsync error, record
// write error) and each cleanup crash point, a child process is killed
// (SIGKILL) exactly there; the parent inspects the state left behind,
// then recovers it as startup does (a fresh Open, RepairHead), and checks
// the safety envelope:
//
//   - the child was killed by SIGKILL and did not return; the last
//     cleanup step it consulted is the point's own (the next step did not
//     run), and the files show the point's operation done and the next
//     not;
//   - the bytes before s0 are never changed, no record before s0 is lost
//     or duplicated, head.json is unchanged at the kill;
//   - recovery: a complete attempted record left in the file (an fsync
//     error, killed before the truncation) is adopted once (the slice 4
//     rule: a valid record beyond head.json); a partial one (a write
//     error) is the torn tail (quarantined by Open, truncated); after the
//     truncation the journal is exactly the records before s0; the
//     forensic copy (complete, partial or empty) is never read, changed,
//     removed or counted;
//   - a second fresh Open and repair writes nothing, and the next append
//     continues the hash chain.
func TestCleanupCrashPoints(t *testing.T) {
	for _, failure := range []string{"fsync", "write"} {
		for _, cp := range cleanupPoints {
			name := cleanupCrashPoint(failure, cp.point, "STATE")
			t.Run(name, func(t *testing.T) {
				j, dir := newOutcomeJournal(t)
				appendN(t, j, 2)
				n := len(j.Records())
				prefix := journalBytes(t, dir)
				s0 := int64(len(prefix))
				headAt := files(t, dir)[len(JournalFile)+1+len(prefix)+1:]
				last := j.Records()[n-1]

				cmd := exec.Command(os.Args[0], "-test.run=^TestCleanupCrashHelper$", "-test.count=1") //nolint:gosec // this test binary
				cmd.Env = append(os.Environ(), crashHelperEnv+"="+dir, "STRATA_FAULTPOINT="+name, "STRATA_FAULTPOINT_ACTION=")
				out, err := cmd.CombinedOutput()
				var ee *exec.ExitError
				if !errors.As(err, &ee) {
					t.Fatalf("the child was not killed: %v\n%s", err, out)
				}
				ws, ok := ee.Sys().(syscall.WaitStatus)
				if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
					t.Fatalf("the child did not die of SIGKILL: %v\n%s", err, out)
				}
				if _, err := os.Stat(dir + ".returned"); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("the append returned: the crash point was not reached")
				}

				// The state at the kill, inspected independently.
				steps, err := os.ReadFile(dir + ".steps")
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				ss := strings.Fields(string(steps))
				gotLast := ""
				if len(ss) > 0 {
					gotLast = ss[len(ss)-1]
				}
				if gotLast != cp.lastStep {
					t.Fatalf("cleanup steps at the kill %v: last %q, want %q", ss, gotLast, cp.lastStep)
				}
				at := journalBytes(t, dir)
				if !bytes.HasPrefix(at, prefix) {
					t.Fatal("bytes before s0 changed")
				}
				truncated := slices.Contains([]string{"after-truncate", "after-truncate-fsync", "after-verify"}, cp.point)
				tail := at[s0:]
				switch {
				case truncated && len(tail) != 0:
					t.Fatalf("%d bytes after s0 past the truncation", len(tail))
				case !truncated && failure == "fsync" && (len(tail) == 0 || tail[len(tail)-1] != '\n' || bytes.Count(tail, []byte{'\n'}) != 1):
					t.Fatalf("not one complete attempted record after s0: %q", tail)
				case !truncated && failure == "write" && (len(tail) == 0 || bytes.IndexByte(tail, '\n') >= 0):
					t.Fatalf("not a partial attempted record after s0: %q", tail)
				}
				if got := files(t, dir)[len(JournalFile)+1+len(at)+1:]; got != headAt {
					t.Fatalf("head.json changed at the kill: %s", got)
				}
				qs := quarantines(t, dir)
				switch cp.point {
				case "begin", "after-stat", "after-read":
					if len(qs) != 0 {
						t.Fatalf("a forensic copy before its creation: %v", qs)
					}
				default:
					if len(qs) != 1 {
						t.Fatalf("forensic copies %v", qs)
					}
				}
				var qname string
				var q []byte
				for k, v := range qs {
					qname, q = k, v
				}
				if qname != "" && !strings.HasPrefix(qname, fmt.Sprintf("journal.append-%d-", n+1)) {
					t.Fatalf("forensic copy %q", qname)
				}
				switch {
				case cp.point == "after-quarantine-create":
					if len(q) != 0 {
						t.Fatalf("the copy written before its write: %q", q)
					}
				case cp.point == "quarantine-partial":
					if len(q) == 0 || !bytes.HasPrefix(tail, q) || len(q) >= len(tail) {
						t.Fatalf("partial copy %q of %q", q, tail)
					}
				case qname != "" && !truncated:
					if !bytes.Equal(q, tail) {
						t.Fatalf("copy %q, attempted bytes %q", q, tail)
					}
				case qname != "" && failure == "fsync":
					// The attempted record, complete and self-consistent.
					i := bytes.LastIndex(q, []byte(" sha256:"))
					sum := sha256.Sum256(q[:i])
					if i < 0 || q[len(q)-1] != '\n' || string(q[i+len(" sha256:"):len(q)-1]) != hex.EncodeToString(sum[:]) {
						t.Fatalf("copy %q", q)
					}
				case qname != "":
					if len(q) == 0 || bytes.IndexByte(q, '\n') >= 0 {
						t.Fatalf("copy %q", q)
					}
				}

				// Recovery, as the next process's startup.
				r, v, err := Open(dir, time.Now, "boot")
				if err != nil || v.Corrupt != "" {
					t.Fatalf("open: %v %+v", err, v)
				}
				adopt := failure == "fsync" && !truncated
				torn := failure == "write" && !truncated
				switch {
				case adopt:
					if r.State() != StateMetadataDegraded || v.Quarantined != "" || len(r.Records()) != n+1 {
						t.Fatalf("not adoptable: %v %+v %d", r.State(), v, len(r.Records()))
					}
				case torn:
					if r.State() != StateUsable || !strings.HasPrefix(filepath.Base(v.Quarantined), "journal.tail-") || len(r.Records()) != n {
						t.Fatalf("torn tail: %v %+v %d", r.State(), v, len(r.Records()))
					}
				default:
					if r.State() != StateUsable || v.Quarantined != "" || len(r.Records()) != n {
						t.Fatalf("clean: %v %+v %d", r.State(), v, len(r.Records()))
					}
				}
				if err := r.RepairHead(); err != nil || r.State() != StateUsable {
					t.Fatalf("repair: %v %v", err, r.State())
				}
				got := journalBytes(t, dir)
				wantLen := s0
				if adopt {
					wantLen = int64(len(at))
				}
				if !bytes.HasPrefix(got, prefix) || int64(len(got)) != wantLen || (adopt && !bytes.Equal(got, at)) {
					t.Fatalf("recovered journal %q", got)
				}
				for i, rec := range j.Records() {
					if r.Records()[i].Hash != rec.Hash {
						t.Fatalf("record %d changed", i+1)
					}
				}
				if adopt && (r.Records()[n].Prev != last.Hash || r.Records()[n].Str("to") != "crash") {
					t.Fatalf("adopted %+v", r.Records()[n])
				}
				if s, h := head(t, dir); s != int64(len(r.Records())) || h != r.Records()[len(r.Records())-1].Hash {
					t.Fatalf("head.json %d", s)
				}
				if after := quarantines(t, dir); fmt.Sprint(after) != fmt.Sprint(qs) {
					t.Fatalf("recovery changed the forensic copies: %v → %v", qs, after)
				}

				// A second startup writes nothing.
				before := listing(t, dir)
				r2, v2, err := Open(dir, time.Now, "boot")
				if err != nil || v2.Corrupt != "" || v2.Quarantined != "" || r2.State() != StateUsable || len(r2.Records()) != len(r.Records()) {
					t.Fatalf("second open: %v %+v %v", err, v2, r2.State())
				}
				if err := r2.RepairHead(); err != nil || listing(t, dir) != before {
					t.Fatalf("the second startup wrote: %v", err)
				}
				// The next append continues the chain.
				nr, err := r2.Append("STATE", "s", 0, map[string]any{"to": "next"})
				if err != nil || nr.Seq != int64(len(r.Records())+1) || nr.Prev != r.Records()[len(r.Records())-1].Hash {
					t.Fatalf("next append: %v %+v", err, nr)
				}
				if after := quarantines(t, dir); fmt.Sprint(after) != fmt.Sprint(qs) {
					t.Fatal("the next append changed the forensic copies")
				}
			})
		}
	}
}

// Every cleanup crash point name selects its trigger; other names none.
func TestCleanupCrashTrigger(t *testing.T) {
	for _, cp := range cleanupPoints {
		for _, f := range []string{"fsync", "write"} {
			t.Setenv("STRATA_FAULTPOINT", cleanupCrashPoint(f, cp.point, "DRYRUN"))
			if got := cleanupCrashTrigger("DRYRUN"); got != f {
				t.Fatalf("%s %s: %q", cp.point, f, got)
			}
			if got := cleanupCrashTrigger("STATE"); got != "" {
				t.Fatalf("another type triggered: %q", got)
			}
		}
	}
	for _, other := range []string{"", "journal-cleanup-", "journal-cleanup-bogus:DRYRUN", "journal-torn:DRYRUN", "journal-after-fsync:DRYRUN"} {
		t.Setenv("STRATA_FAULTPOINT", other)
		if got := cleanupCrashTrigger("DRYRUN"); got != "" {
			t.Fatalf("%q triggered %q", other, got)
		}
	}
}
