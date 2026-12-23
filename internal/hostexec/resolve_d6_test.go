package hostexec

import (
	"context"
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
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/nixexec"
)

// D6 (stage 5b-8a-D6): a controller shutdown interrupts a resolve; the
// attempt ends RESOLVE_INTERRUPTED, never RESOLVE_REFUSED or RESOLUTION,
// and only RESOLUTION precedes a release of roots.

func lastRec(j *buildjournal.Journal) buildjournal.Record {
	rs := j.Records()
	return rs[len(rs)-1]
}

func countType(j *buildjournal.Journal, typ string) int {
	n := 0
	for _, r := range j.Records() {
		if r.Type == typ {
			n++
		}
	}
	return n
}

// interruptedEnv is an UNCERTAIN build whose resolve observes with the full
// D9 bound (a fake clock), the controller's operation context ctx and its
// cancel (the shutdown).
func interruptedEnv(t *testing.T) (*env, context.Context, context.CancelFunc) {
	t.Helper()
	e := uncertainLive(t.Context(), t)
	e.x.ResolveBound = ResolveBound
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return e, ctx, cancel
}

// gateFree: the window's exclusive hold on nixGate was released.
func gateFree(t *testing.T, x *Executor) {
	t.Helper()
	release, err := x.Gate.Hold(nixexec.Exclusive)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestResolveInterrupted(t *testing.T) {
	busy := func(int) []int { return []int{100, 555} }
	idleProcs := func(int) []int { return []int{100} }
	for _, tc := range []struct {
		name  string
		arm   func(e *env, cancel context.CancelFunc, t5 *int)
		stage string
		// observed: the observations taken before the interruption.
		observed int64
	}{
		{"shutdown before the observation", func(_ *env, cancel context.CancelFunc, _ *int) {
			cancel()
		}, "before-observation", 0},
		{"shutdown after T1 and the attestation, before the first observation", func(e *env, cancel context.CancelFunc, _ *int) {
			att := e.x.Attestation
			e.x.Attestation = func() (Attested, error) { cancel(); return att() }
		}, "window", 0},
		{"shutdown during the window (third observation)", func(e *env, cancel context.CancelFunc, _ *int) {
			e.obs.procs = func(n int) []int {
				if n == 3 {
					cancel()
				}
				return busy(n)
			}
		}, "window", 3},
		{"shutdown after a complete window, before T5", func(e *env, cancel context.CancelFunc, _ *int) {
			e.obs.t4 = true
			e.obs.procs = func(n int) []int { cancel(); return idleProcs(n) }
		}, "before-t5", 1},
		{"shutdown during T5 (validity not answered)", func(e *env, cancel context.CancelFunc, t5 *int) {
			e.obs.t4, e.obs.procs = true, idleProcs
			e.nix.validity = func(ctx context.Context) (bool, error) {
				*t5++
				cancel()
				return false, ctx.Err()
			}
		}, "t5", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, ctx, cancel := interruptedEnv(t)
			before := terminalState(t, e)
			released := len(e.roots.released)
			t5 := 0
			if e.nix.validity == nil {
				e.nix.validity = func(context.Context) (bool, error) { t5++; return true, nil }
			}
			tc.arm(e, cancel, &t5)
			_, err := e.x.Resolve(ctx, e.j, e.plan, 1000)
			var re *ResolveError
			if !errors.As(err, &re) || re.Code != ResolveInterrupted || !strings.Contains(err.Error(), tc.stage) {
				t.Fatalf("%v", err)
			}
			r := lastRec(e.j)
			uid, _ := r.Payload["uid"].(int64)
			observed, _ := r.Payload["observed"].(int64)
			if r.Type != "RESOLVE_INTERRUPTED" || uid != 1000 || r.Str("reason") != InterruptedShutdown ||
				r.Str("stage") != tc.stage || observed != tc.observed || r.Attempt != 1 {
				t.Fatalf("%s %+v attempt %d", r.Type, r.Payload, r.Attempt)
			}
			// Never a refusal, never a resolution; nothing changed.
			if countType(e.j, "RESOLVE_REFUSED") != 0 || countType(e.j, "RESOLUTION") != 0 {
				t.Fatal(types(e.j))
			}
			if !slices.Equal(terminalState(t, e), before) || len(e.roots.released) != released {
				t.Fatal("an interrupted resolve changed the classification or released roots")
			}
			if _, err := os.Stat(filepath.Join(e.j.Dir(), "resolution")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("evidence written by an interrupted resolve: %v", err)
			}
			if tc.stage != "t5" && t5 != 0 {
				t.Fatal("T5 ran after an incomplete observation")
			}
			gateFree(t, e.x)

			// Retry: a fresh attempt, observing T1–T5 again.
			interruptedAt := time.Unix(0, r.At)
			calls := e.obs.calls
			e.obs.t4, e.obs.procs = true, idleProcs
			e.nix.validity = nil
			res, err := e.x.Resolve(t.Context(), e.j, e.plan, 1001)
			if err != nil || !res.Resolved || res.Existing || !res.RootsReleased {
				t.Fatalf("retry: %+v %v", res, err)
			}
			if e.obs.calls == calls {
				t.Fatal("the retry didn't observe")
			}
			ts := types(e.j)
			if count := countType(e.j, "RESOLVE_INTERRUPTED"); count != 1 || ts[len(ts)-1] != "RESOLUTION" {
				t.Fatalf("history: %v", ts)
			}
			res2 := lastRec(e.j)
			if res2.Attempt != 2 {
				t.Fatalf("retry attempt %d", res2.Attempt)
			}
			data, err := os.ReadFile(filepath.Join(e.j.Dir(), "resolution", "1.json"))
			if err != nil {
				t.Fatal(err)
			}
			var ev ResolutionEvidence
			if err := json.Unmarshal(data, &ev); err != nil || ev.UID != 1001 || len(ev.Observations) == 0 || ev.T5 == nil {
				t.Fatalf("%+v %v", ev, err)
			}
			for _, o := range ev.Observations {
				if !o.At.After(interruptedAt) {
					t.Fatalf("an observation (%s) predates the interruption (%s): partial evidence reused", o.At, interruptedAt)
				}
			}
		})
	}
}

// TestResolveCompleteBeforeShutdown: completeness, not the clock, decides.
// Evidence completed before the cancellation is committed; a window that
// completed without establishing the conditions is a refusal, not an
// interruption, even if the shutdown follows.
func TestResolveCompleteBeforeShutdown(t *testing.T) {
	t.Run("T1–T5 complete, then shutdown → RESOLUTION", func(t *testing.T) {
		e, ctx, cancel := interruptedEnv(t)
		e.obs.t4, e.obs.procs = true, func(int) []int { return []int{100} }
		e.nix.validity = func(context.Context) (bool, error) { cancel(); return true, nil }
		res, err := e.x.Resolve(ctx, e.j, e.plan, 1000)
		if err != nil || !res.Resolved || lastRec(e.j).Type == "RESOLVE_INTERRUPTED" || countType(e.j, "RESOLUTION") != 1 {
			t.Fatalf("%+v %v %v", res, err, types(e.j))
		}
	})
	t.Run("window complete, not established, then shutdown → RESOLVE_REFUSED", func(t *testing.T) {
		e, ctx, cancel := interruptedEnv(t)
		e.x.ResolveBound = WindowInterval // one observation
		e.obs.procs = func(int) []int { cancel(); return []int{100, 555} }
		_, err := e.x.Resolve(ctx, e.j, e.plan, 1000)
		var re *ResolveError
		if !errors.As(err, &re) || re.Code != ResolveNotEstablished || lastRec(e.j).Type != "RESOLVE_REFUSED" || countType(e.j, "RESOLVE_INTERRUPTED") != 0 {
			t.Fatalf("%v %v", err, types(e.j))
		}
	})
}

// TestResolveInterruptedNotPersisted: the process stops while appending
// RESOLVE_INTERRUPTED (here: the append is refused, then a torn tail). No
// record, nothing released; after a restart the build is unresolved
// UNCERTAIN, exactly as before the attempt.
func TestResolveInterruptedNotPersisted(t *testing.T) {
	e, ctx, cancel := interruptedEnv(t)
	cancel()
	n := len(e.j.Records())
	released := len(e.roots.released)
	jf := filepath.Join(e.j.Dir(), buildjournal.JournalFile)
	f, err := os.OpenFile(jf, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":` + "99") // a torn append (no LF)
	_ = f.Close()
	_, err = e.x.Resolve(ctx, e.j, e.plan, 1000)
	var re *ResolveError
	if err == nil || errors.As(err, &re) || !strings.Contains(err.Error(), "RESOLVE_INTERRUPTED") {
		t.Fatalf("%v", err)
	}
	if len(e.j.Records()) != n || len(e.roots.released) != released {
		t.Fatal("changed after a failed append")
	}
	j, ver, err := buildjournal.Open(e.j.Dir(), e.clk.tick, "boot-1")
	if err != nil || ver.Quarantined == "" || j.Corrupt() != "" || len(j.Records()) != n {
		t.Fatalf("%+v %v", ver, err)
	}
	v := viewResolve(j)
	if v.resolution != nil || v.terminalState == "" || v.attempts != 0 {
		t.Fatalf("%+v", v)
	}
	// The retry resolves (fresh attempt 1).
	e.obs.t4, e.obs.procs = true, func(int) []int { return []int{100} }
	if res, err := e.x.Resolve(t.Context(), j, e.plan, 1000); err != nil || !res.Resolved || lastRec(j).Attempt != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

// TestResolveStoppedAttemptLeftovers: an attempt stopped after writing its
// evidence file (or its temporary file) and before RESOLUTION left an
// uncommitted file. It is never evidence and never read; the retry commits
// the next unused number. (Before 5b-8a-D6 the fixed resolution/1.json
// made every retry fail: the build could never be resolved.)
func TestResolveStoppedAttemptLeftovers(t *testing.T) {
	for _, left := range [][]string{{"1.json.tmp"}, {"1.json"}, {"1.json", "2.json.tmp"}} {
		t.Run(strings.Join(left, "+"), func(t *testing.T) {
			e := uncertainLive(t.Context(), t)
			dir := filepath.Join(e.j.Dir(), "resolution")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, f := range left {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("stopped attempt"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			e.obs.t4, e.obs.procs = true, func(int) []int { return []int{100} }
			res, err := e.x.Resolve(t.Context(), e.j, e.plan, 1000)
			if err != nil || !res.Resolved || !res.RootsReleased {
				t.Fatalf("%+v %v", res, err)
			}
			r := lastRec(e.j)
			n, _ := r.Payload["n"].(int64)
			want := int64(len(left) + 1)
			if r.Type != "RESOLUTION" || n != want {
				t.Fatalf("%s n=%d, want %d", r.Type, n, want)
			}
			data, err := os.ReadFile(filepath.Join(dir, strconv.FormatInt(n, 10)+".json"))
			if err != nil {
				t.Fatal(err)
			}
			if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != r.Str("sha256") {
				t.Fatal("RESOLUTION's sha256 is not its file's")
			}
			for _, f := range left {
				if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != "stopped attempt" {
					t.Fatalf("%s changed", f)
				}
			}
		})
	}
}

// TestResolveAttempts: each ended attempt has one record, numbered in its
// attempt field; every attempt's record is kept, in order.
func TestResolveAttempts(t *testing.T) {
	e, ctx, cancel := interruptedEnv(t)
	e.x.ResolveBound = WindowInterval
	if _, err := e.x.Resolve(t.Context(), e.j, e.plan, 1000); err == nil { // refused
		t.Fatal("resolved")
	}
	cancel()
	if _, err := e.x.Resolve(ctx, e.j, e.plan, 1000); err == nil { // interrupted
		t.Fatal("resolved")
	}
	e.obs.t4, e.obs.procs = true, func(int) []int { return []int{100} }
	if _, err := e.x.Resolve(t.Context(), e.j, e.plan, 1000); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range e.j.Records() {
		if strings.HasPrefix(r.Type, "RESOLVE_") || r.Type == "RESOLUTION" {
			got = append(got, r.Type+"#"+strconv.FormatInt(r.Attempt, 10))
		}
	}
	if want := []string{"RESOLVE_REFUSED#1", "RESOLVE_INTERRUPTED#2", "RESOLUTION#3"}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
	// Idempotent afterwards: nothing appended.
	n := len(e.j.Records())
	if res, err := e.x.Resolve(t.Context(), e.j, e.plan, 1000); err != nil || !res.Existing || len(e.j.Records()) != n {
		t.Fatalf("%+v %v", res, err)
	}
}
