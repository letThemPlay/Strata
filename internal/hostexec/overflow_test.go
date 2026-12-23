package hostexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/hostbuild"
)

// TestReadStreamBoundary (S8-MON3): a stream of exactly the bound is
// complete and logged in full; one byte more overflows, is signaled once,
// is never logged beyond the bound, and is still read to EOF (the hash
// covers the whole stream).
func TestReadStreamBoundary(t *testing.T) {
	s := buildStream(topDrv)
	newMon := func() *hostbuild.StreamMonitor {
		return hostbuild.NewStreamMonitor(hostbuild.MonitorConfig{Activities: hostbuild.BuildClientActivities(), Approved: []string{topDrv}, CheckMissingList: true})
	}
	sum := sha256.Sum256([]byte(s))
	whole := hex.EncodeToString(sum[:])

	var log bytes.Buffer
	var reasons []string
	mon := newMon()
	r := readStream(strings.NewReader(s), mon, &log, int64(len(s)), func(r string) { reasons = append(reasons, r) })
	if r.Overflow || len(reasons) != 0 || log.String() != s || !r.End.EOF || !r.End.LastLineComplete || r.Sha256 != whole {
		t.Fatalf("exactly the bound: %+v %v %d", r, reasons, log.Len())
	}
	if m := mon.Finish(r.End); m.Status != hostbuild.MonitorComplete {
		t.Fatalf("exactly the bound: monitor %+v", m)
	}

	log.Reset()
	reasons = nil
	r = readStream(strings.NewReader(s), newMon(), &log, int64(len(s)-1), func(r string) { reasons = append(reasons, r) })
	if !r.Overflow || len(reasons) != 1 || reasons[0] != "monitor-overflow" || int64(log.Len()) > int64(len(s)-1) || r.Sha256 != whole || !r.End.EOF {
		t.Fatalf("one byte over: %+v %v %d", r, reasons, log.Len())
	}
}

// repeatReader yields line n times.
type repeatReader struct {
	line []byte
	n    int
	off  int
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.n == 0 {
		return 0, io.EOF
	}
	c := copy(p, r.line[r.off:])
	r.off += c
	if r.off == len(r.line) {
		r.off, r.n = 0, r.n-1
	}
	return c, nil
}

// TestRealizeMonitorOverflow (S8-MON3): a realization whose client stream
// exceeds MaxMonitorLog — otherwise valid, balanced and complete, and the
// client would exit 0 — is never SUCCEEDED: the client is killed
// (monitor-overflow), the monitor is incomplete, monitor.log stops at the
// bound, and the build is UNCERTAIN monitor-incomplete (row 3); no root is
// released.
func TestRealizeMonitorOverflow(t *testing.T) {
	s := buildStream(topDrv)
	cut := strings.Index(s, `@nix {"action":"stop","id":10}`)
	if cut < 0 {
		t.Fatal("stream layout")
	}
	line := []byte(`@nix {"action":"result","id":10,"type":101,"fields":["` + strings.Repeat("x", 64<<10) + `"]}` + "\n")
	n := int(MaxMonitorLog/int64(len(line))) + 16
	e := newEnv(t, "", 0)
	e.nix.proc.stream = io.MultiReader(strings.NewReader(s[:cut]), &repeatReader{line: line, n: n}, strings.NewReader(s[cut:]))
	c, err := e.x.Realize(context.Background(), e.j, e.plan)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != hostbuild.StateUncertain || c.Outcome != "monitor-"+hostbuild.MonitorIncomplete || c.Row != 3 {
		t.Fatalf("classification %+v", c)
	}
	if e.nix.proc.killed == 0 {
		t.Error("the client was not killed")
	}
	var events []string
	for _, r := range e.j.Records() {
		if r.Type == "MONITOR" {
			events = append(events, r.Str("event"))
		}
	}
	if !strings.Contains(strings.Join(events, "\n"), "kill: monitor-overflow") || !strings.HasPrefix(events[len(events)-1], "final: incomplete") {
		t.Errorf("MONITOR events %q", events)
	}
	v := view(e.j)
	ev, err := readCommitted(e.j.Dir(), v.evidenceN, v.evidenceH)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Monitor.Status != hostbuild.MonitorIncomplete || ev.KillReason != "monitor-overflow" {
		t.Errorf("evidence monitor %q kill %q", ev.Monitor.Status, ev.KillReason)
	}
	if st, err := os.Stat(filepath.Join(e.j.Dir(), "monitor.log")); err != nil || st.Size() > MaxMonitorLog || st.Size() < MaxMonitorLog-int64(len(line)) {
		t.Errorf("monitor.log: %v %v (bound %d)", st, err, MaxMonitorLog)
	}
	if len(e.roots.released) != 0 {
		t.Errorf("an UNCERTAIN build released roots: %v", e.roots.released)
	}
}
