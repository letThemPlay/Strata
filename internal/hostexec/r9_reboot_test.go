package hostexec

// S8-R9: boot identity after a reboot, per observation (design addendum
// §9.2, §15; S8 proposal §1.2 S8-R9). A malformed GATE identity or an
// unknown current boot ID establishes nothing; B1/B2 compare controller
// invocations, independently of the boot; a changed boot ID establishes B3
// and B4 only, never B5; recovery stays row 2 UNCERTAIN; a resolve still
// needs T1–T5 in the new boot.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/hostbuild"
	"github.com/letthemplay/Strata/internal/hostroots"
)

const (
	r9InvOld = "0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a"
	r9InvNew = "0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b"
)

// r9Rebooted is a Path B input after a reboot (GATE on boot-1, now boot-2)
// whose same-boot evidence would refuse B3 and B4: the old client PID is
// still in the unit cgroup and a process with the recorded PID and start
// ticks exists. Only the boot change can establish B3 and B4.
func r9Rebooted(b5 B5Scan) PathBInput {
	return PathBInput{
		Gate:       &GateRecord{PID: 4242, StartTicks: 12413, BootID: "boot-1", Invocation: r9InvOld},
		Invocation: r9InvNew, UnitInvocation: r9InvNew, BootID: "boot-2",
		OwnCgroupProcs: []int{7, 4242}, Self: 7,
		ClientTicks: func(int) (uint64, error) { return 12413, nil },
		B5:          b5,
	}
}

// U1: a malformed or unavailable identity establishes none of B1–B4 and
// not Path B, even with a changed (valid) current boot ID; B5 is the
// independent scan's outcome, reported as scanned.
func TestR9FailClosedIdentity(t *testing.T) {
	for name, mut := range map[string]func(in *PathBInput){
		"GATE pid missing":           func(in *PathBInput) { in.Gate.PID = 0 },
		"GATE pid negative":          func(in *PathBInput) { in.Gate.PID = -1 },
		"GATE start ticks missing":   func(in *PathBInput) { in.Gate.StartTicks = 0 },
		"GATE boot ID missing":       func(in *PathBInput) { in.Gate.BootID = "" },
		"GATE invocation missing":    func(in *PathBInput) { in.Gate.Invocation = "" },
		"GATE invocation malformed":  func(in *PathBInput) { in.Gate.Invocation = "inv-old" },
		"GATE invocation upper-case": func(in *PathBInput) { in.Gate.Invocation = strings.ToUpper(r9InvOld) },
		"no GATE":                    func(in *PathBInput) { in.Gate = nil },
		"current boot ID missing":    func(in *PathBInput) { in.BootID = "" },
	} {
		for _, b5 := range []string{hostbuild.B5Clean, hostbuild.B5Ambiguous} {
			t.Run(name+"/B5 "+b5, func(t *testing.T) {
				in := r9Rebooted(B5Scan{Outcome: b5})
				// Same-boot evidence that would hold too: nothing but
				// the identity check stands between the input and B1–B4.
				in.OwnCgroupProcs = []int{7}
				in.ClientTicks = func(int) (uint64, error) { return 0, errVanished }
				g := *in.Gate
				in.Gate = &g
				mut(&in)
				if in.Gate != nil && in.BootID != "" && in.Gate.BootID == in.BootID {
					t.Fatal("premise: the case must keep the boot changed")
				}
				r := EvaluatePathB(in)
				if r.B1 || r.B2 || r.B3 || r.B4 || r.Established {
					t.Fatalf("established something: %+v", r)
				}
				if len(r.Reasons) == 0 || !strings.Contains(r.Reasons[0], "GATE record or current boot ID missing or malformed") {
					t.Fatalf("reason: %q", r.Reasons)
				}
				if r.B5.Outcome != b5 {
					t.Fatalf("B5 not the scan's outcome: %+v", r.B5)
				}
			})
		}
	}
}

// U2: B1/B2 compare controller invocations; a changed boot ID never
// establishes them.
func TestR9InvocationIndependentOfBoot(t *testing.T) {
	for name, mut := range map[string]func(in *PathBInput){
		"old invocation still current": func(in *PathBInput) { in.Invocation, in.UnitInvocation = r9InvOld, r9InvOld },
		"unit invocation mismatch":     func(in *PathBInput) { in.UnitInvocation = strings.Repeat("0c", 16) },
		"unit invocation unreadable":   func(in *PathBInput) { in.UnitInvocation = "" },
	} {
		t.Run(name, func(t *testing.T) {
			in := r9Rebooted(B5Scan{Outcome: hostbuild.B5Clean})
			mut(&in)
			r := EvaluatePathB(in)
			if r.B1 || r.B2 {
				t.Fatalf("B1/B2 from the boot change: %+v", r)
			}
			if !r.B3 || !r.B4 || r.Established {
				t.Fatalf("%+v", r)
			}
			if !slices.ContainsFunc(r.Reasons, func(s string) bool { return strings.HasPrefix(s, "B1/B2") }) {
				t.Fatalf("reasons %q", r.Reasons)
			}
		})
	}
}

// U3: after a reboot the same-boot process evidence (an old PID in the
// cgroup, a process with the recorded PID and start ticks) is of another
// boot: B3 and B4 hold by the boot change.
func TestR9RebootEstablishesB3B4(t *testing.T) {
	in := r9Rebooted(B5Scan{Outcome: hostbuild.B5Clean})
	r := EvaluatePathB(in)
	if !r.B1 || !r.B2 || !r.B3 || !r.B4 || !r.Established || len(r.Reasons) != 0 {
		t.Fatalf("%+v", r)
	}
	// Premise: the same evidence in the same boot refuses B3 and B4.
	in.BootID = "boot-1"
	if r := EvaluatePathB(in); r.B3 || r.B4 || r.Established {
		t.Fatalf("premise: same-boot evidence holds: %+v", r)
	}
}

// U4: a changed boot ID never establishes B5: anything but a clean scan
// refuses Path B, and the scan's outcome is kept as is.
func TestR9RebootNeverEstablishesB5(t *testing.T) {
	for _, b5 := range []B5Scan{
		{Outcome: hostbuild.B5Found, Reason: "marker process 4300", InScope: 1, Confirmed: 1},
		{Outcome: hostbuild.B5Ambiguous, Reason: "listing failed"},
		{}, // no scan outcome
	} {
		name := b5.Outcome
		if name == "" {
			name = "no outcome"
		}
		t.Run("B5 "+name, func(t *testing.T) {
			r := EvaluatePathB(r9Rebooted(b5))
			if !r.B1 || !r.B2 || !r.B3 || !r.B4 {
				t.Fatalf("B1–B4: %+v", r)
			}
			if r.Established {
				t.Fatalf("established without a clean B5: %+v", r)
			}
			if r.B5 != b5 {
				t.Fatalf("B5 changed: %+v, scanned %+v", r.B5, b5)
			}
			if !slices.ContainsFunc(r.Reasons, func(s string) bool { return strings.HasPrefix(s, "B5: "+b5.Outcome+":") }) {
				t.Fatalf("reasons %q", r.Reasons)
			}
		})
	}
}

// r9Env: a build with a durable GATE on boot-1 (no EVIDENCE) and its
// input roots created, the controller now in boot-2 under a new
// invocation; *b5 is the B5 scan of each Path B evaluation.
func r9Env(t *testing.T, b5 *B5Scan) *env {
	t.Helper()
	e := newEnv(t, "", 0)
	if _, err := e.j.Append("GATE", "test", 0, map[string]any{
		"pid": 4242, "startTicks": 12413, "bootId": "boot-1", "invocation": r9InvOld,
	}); err != nil {
		t.Fatal(err)
	}
	e.x.BootID, e.x.Invocation = "boot-2", r9InvNew
	e.x.PathB = func(_ string, g *GateRecord) PathBInput {
		in := r9Rebooted(*b5)
		in.Gate = g
		return in
	}
	return e
}

func r9Record(t *testing.T, j *buildjournal.Journal, typ string) buildjournal.Record {
	t.Helper()
	var out []buildjournal.Record
	for _, r := range j.Records() {
		if r.Type == typ {
			out = append(out, r)
		}
	}
	if len(out) != 1 {
		t.Fatalf("%d %s records: %v", len(out), typ, types(j))
	}
	return out[0]
}

// r9Protected: the journal holds no resolution and no release; every root
// is created (none released); admission is blocked by this build.
func r9Protected(t *testing.T, e *env) {
	t.Helper()
	for _, ty := range []string{"RESOLUTION", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED"} {
		if slices.Contains(types(e.j), ty) {
			t.Fatalf("%s journaled: %v", ty, types(e.j))
		}
	}
	if len(e.roots.released) != 0 {
		t.Fatalf("roots released: %v", e.roots.released)
	}
	m := &hostroots.Manager{}
	rep, err := m.Status(e.j)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Resolution || len(rep.Roots) == 0 {
		t.Fatalf("status %+v", rep)
	}
	for _, r := range rep.Roots {
		if r.State != "created" {
			t.Fatalf("root %+v", r)
		}
	}
	a, err := m.Admission([]*buildjournal.Journal{e.j})
	if err != nil || a.State != hostbuild.AdmissionBlocked || a.BlockingBuild != buildX {
		t.Fatalf("admission %+v %v", a, err)
	}
}

// U5: recovery after a reboot journals PATH_B with both boot IDs and the
// independent B1–B5, commits evidence with the restart flag and classifies
// row 2 UNCERTAIN controller-restart, whether or not Path B is established;
// nothing is resolved or released.
func TestR9RecoverAfterReboot(t *testing.T) {
	for _, tc := range []struct {
		b5          B5Scan
		established bool
	}{
		{B5Scan{Outcome: hostbuild.B5Clean, Listed: 3, InScope: 1, Read: 1}, true},
		{B5Scan{Outcome: hostbuild.B5Ambiguous, Reason: "listing failed"}, false},
	} {
		t.Run("B5 "+tc.b5.Outcome, func(t *testing.T) {
			b5 := tc.b5
			e := r9Env(t, &b5)
			res, err := e.x.Recover(e.j)
			if err != nil || res.Decision != DecisionPathB || res.Classification == nil {
				t.Fatalf("%+v %v", res, err)
			}
			if got := strings.Join(after(e.j, "GATE"), " "); got != "GATE PATH_B EVIDENCE TERMINAL STATE" {
				t.Fatalf("records %s", got)
			}
			pb := r9Record(t, e.j, "PATH_B")
			if pb.Str("recordedBootId") != "boot-1" || pb.Str("bootId") != "boot-2" {
				t.Fatalf("boot IDs %v", pb.Payload)
			}
			if pb.Str("recordedInvocation") != r9InvOld || pb.Str("invocation") != r9InvNew || pb.Str("unitInvocation") != r9InvNew {
				t.Fatalf("invocations %v", pb.Payload)
			}
			if !pb.Bool("b1") || !pb.Bool("b2") || !pb.Bool("b3") || !pb.Bool("b4") {
				t.Fatalf("B1–B4 %v", pb.Payload)
			}
			if pb.Str("b5") != tc.b5.Outcome || pb.Bool("established") != tc.established {
				t.Fatalf("B5/established %v", pb.Payload)
			}
			evr := r9Record(t, e.j, "EVIDENCE")
			n, ok := evr.Payload["n"].(int64)
			if !ok {
				t.Fatalf("EVIDENCE n %T", evr.Payload["n"])
			}
			ev, err := readCommitted(e.j.Dir(), n, evr.Str("sha256"))
			if err != nil {
				t.Fatalf("%v (payload %v)", err, evr.Payload)
			}
			if !ev.ControllerRestartedBeforeEvidenceComplete {
				t.Fatal("evidence restart flag not set")
			}
			if t1 := ev.Client.T1; t1.Path != hostbuild.T1PathB || t1.PathB.Established != tc.established || t1.PathB.B5 != tc.b5.Outcome {
				t.Fatalf("T1 %+v %+v", t1, t1.PathB)
			}
			term := r9Record(t, e.j, "TERMINAL")
			if term.Str("state") != hostbuild.StateUncertain || term.Str("outcome") != hostbuild.OutcomeControllerRestart {
				t.Fatalf("TERMINAL %v", term.Payload)
			}
			if c := res.Classification; c.State != hostbuild.StateUncertain || c.Outcome != hostbuild.OutcomeControllerRestart || c.Row != 2 {
				t.Fatalf("classification %+v", c)
			}
			r9Protected(t, e)
			// A second recovery changes nothing.
			n0 := len(e.j.Records())
			if r, err := e.x.Recover(e.j); err != nil || r.Decision != DecisionUnchanged || len(e.j.Records()) != n0 {
				t.Fatalf("second recovery %+v %v %v", r, err, types(e.j))
			}
		})
	}
}

// U6: a resolve after the reboot observes T1 (Path B, the reboot the only
// source of B3/B4), the T2–T4 window and T5 afresh: a non-clean B5 or a
// window not held refuses it (only RESOLVE_REFUSED appended; earlier
// records, classification and roots unchanged); all of them holding
// resolves it (RESOLUTION, then the roots released).
func TestR9ResolveAfterReboot(t *testing.T) {
	ctx := t.Context()
	recovered := func(t *testing.T, b5 B5Scan) (*env, *B5Scan) {
		t.Helper()
		s := b5
		e := r9Env(t, &s)
		if r, err := e.x.Recover(e.j); err != nil || r.Classification.State != hostbuild.StateUncertain {
			t.Fatalf("%+v %v", r, err)
		}
		e.x.ResolveBound = WindowInterval
		return e, &s
	}
	refused := func(t *testing.T, e *env, want, notWant string) {
		t.Helper()
		before := slices.Clone(e.j.Records())
		_, err := e.x.Resolve(ctx, e.j, e.plan, 1000)
		var re *ResolveError
		if !errors.As(err, &re) || re.Code != ResolveNotEstablished {
			t.Fatalf("not refused: %v", err)
		}
		if !strings.Contains(err.Error(), want) || notWant != "" && strings.Contains(err.Error(), notWant) {
			t.Fatalf("refusal %q (want %q, not %q)", err, want, notWant)
		}
		got := e.j.Records()
		if len(got) != len(before)+1 || got[len(got)-1].Type != "RESOLVE_REFUSED" {
			t.Fatalf("appended %v", types(e.j)[len(before):])
		}
		for i := range before {
			if got[i].Seq != before[i].Seq || got[i].Type != before[i].Type || got[i].Prev != before[i].Prev {
				t.Fatalf("record %d changed", i)
			}
		}
		if ts := terminalState(t, e); !slices.Equal(ts, []string{hostbuild.StateUncertain + " " + hostbuild.OutcomeControllerRestart}) {
			t.Fatalf("classification %v", ts)
		}
		r9Protected(t, e)
	}
	t.Run("B5 ambiguous → refused at T1 (Path B)", func(t *testing.T) {
		e, _ := recovered(t, B5Scan{Outcome: hostbuild.B5Ambiguous, Reason: "listing failed"})
		refused(t, e, "T1 (Path B): B5: ambiguous: listing failed", "B3")
	})
	t.Run("B5 clean, T2–T4 window not held → refused", func(t *testing.T) {
		e, _ := recovered(t, B5Scan{Outcome: hostbuild.B5Clean})
		e.obs.procs = func(int) []int { return []int{100, 555} }
		e.obs.t4 = false
		refused(t, e, "T2", "T1")
		if !slices.ContainsFunc(r9Observations(e), func(s string) bool { return strings.HasPrefix(s, "T4") }) {
			t.Fatalf("T4 not refused: %v", r9Observations(e))
		}
	})
	t.Run("B5 clean, T5 not answered → refused", func(t *testing.T) {
		e, _ := recovered(t, B5Scan{Outcome: hostbuild.B5Clean})
		e.nix.validErr = errors.New("daemon unreachable")
		refused(t, e, "T5", "T1")
	})
	t.Run("T1–T5 observed afresh → RESOLUTION, then the roots released", func(t *testing.T) {
		e, s := recovered(t, B5Scan{Outcome: hostbuild.B5Ambiguous, Reason: "listing failed"})
		// A first attempt refused; the next is a new attempt that observes
		// everything again (nothing of the refused one is reused).
		refused(t, e, "T1 (Path B)", "")
		*s = B5Scan{Outcome: hostbuild.B5Clean, Listed: 2, InScope: 1, Read: 1}
		calls := e.obs.calls
		n0 := len(e.j.Records())
		res, err := e.x.Resolve(ctx, e.j, e.plan, 1000)
		if err != nil || !res.Resolved || !res.RootsReleased || res.Existing {
			t.Fatalf("%+v %v", res, err)
		}
		if e.obs.calls == calls {
			t.Fatal("the window was not observed in this attempt")
		}
		if got := types(e.j)[n0:]; !slices.Equal(got, []string{"RESOLUTION"}) {
			t.Fatalf("appended %v", got)
		}
		resn := r9Record(t, e.j, "RESOLUTION")
		if resn.Attempt != 2 {
			t.Fatalf("attempt %d", resn.Attempt)
		}
		if len(e.roots.released) != 1 || !slices.Equal(e.roots.released[0], []string{hostroots.KindInput, hostroots.KindBuild}) {
			t.Fatalf("released %v", e.roots.released)
		}
		if at := e.roots.atRelease[0]; at[len(at)-1] != "RESOLUTION" {
			t.Fatalf("released after %v", at)
		}
		ev := r9Resolution(t, e)
		if ev.T1 == nil || ev.T1.Path != hostbuild.T1PathB || !ev.T1.PathB.Established || ev.T1.PathB.B5 != hostbuild.B5Clean {
			t.Fatalf("T1 %+v", ev.T1)
		}
		if ev.PathB == nil || !ev.PathB.B1 || !ev.PathB.B3 || !ev.PathB.B4 || ev.PathB.B5.Listed != 2 {
			t.Fatalf("Path B %+v", ev.PathB)
		}
		last := ev.Observations[len(ev.Observations)-1]
		if !last.T2.Established || !last.T3.Established || !last.T4.Established || ev.T5 == nil || ev.T5.Valid == nil {
			t.Fatalf("T2–T5 %+v %+v", last, ev.T5)
		}
		if ts := terminalState(t, e); !slices.Equal(ts, []string{hostbuild.StateUncertain + " " + hostbuild.OutcomeControllerRestart}) {
			t.Fatalf("classification %v", ts)
		}
	})
}

func r9Last(e *env) buildjournal.Record {
	rs := e.j.Records()
	return rs[len(rs)-1]
}

func r9Observations(e *env) []string {
	switch v := r9Last(e).Payload["observations"].(type) {
	case []string:
		return v
	case []any:
		var out []string
		for _, x := range v {
			s, _ := x.(string)
			out = append(out, s)
		}
		return out
	}
	return nil
}

// r9Resolution reads the committed resolution evidence of the build's
// RESOLUTION record, checked against its digest.
func r9Resolution(t *testing.T, e *env) ResolutionEvidence {
	t.Helper()
	r := r9Record(t, e.j, "RESOLUTION")
	n, ok := r.Payload["n"].(int64)
	if !ok {
		t.Fatalf("RESOLUTION n %T", r.Payload["n"])
	}
	data, err := os.ReadFile(filepath.Join(e.j.Dir(), "resolution", strconv.FormatInt(n, 10)+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != r.Str("sha256") {
		t.Fatalf("resolution %d digest %x, recorded %s", n, sum, r.Str("sha256"))
	}
	var ev ResolutionEvidence
	if err := json.Unmarshal(data, &ev); err != nil {
		t.Fatal(err)
	}
	return ev
}
