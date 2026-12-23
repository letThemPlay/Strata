package nixexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain lets this test binary act as the gate process: invoked with
// `build-gate ...` it runs the real gate protocol, with an exec that
// prints what would be executed (and the marker) instead of replacing the
// process, then exits 7 as the "client".
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == GateCommand {
		os.Exit(gateMain(os.Args[2:], os.NewFile(3, "gate"), func(string) bool { return true },
			func(bin string, argv, env []string) error {
				marker := ""
				for _, e := range env {
					if strings.HasPrefix(e, MarkerVariable+"=") {
						marker = e
					}
				}
				fmt.Printf("EXEC %s %s %s\n", bin, strings.Join(argv, " "), marker)
				os.Exit(7)
				return nil
			}))
	}
	os.Exit(m.Run())
}

const gateTop = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-top.drv"

func gateRequest() RealizeRequest {
	return RealizeRequest{BuildID: "hb-20261130T120000Z-abcdef", TopDrv: gateTop, Link: "/var/lib/strata-controller/gcroots/builds/hb-20261130T120000Z-abcdef"}
}

// TestStartGateProtocol: the gate process waits for release; its identity
// (PID, start ticks, boot ID) is that of the live child; release runs the
// exact client command with the marker; abort runs nothing.
func TestStartGateProtocol(t *testing.T) {
	r, _ := scriptClient(t, "exit 0")
	ctx := context.Background()
	bp, err := r.StartRealization(ctx, gateRequest())
	if err != nil {
		t.Fatal(err)
	}
	ticks, err := StartTicks(bp.Identity.PID)
	boot, _ := BootID()
	if err != nil || ticks != bp.Identity.StartTicks || bp.Identity.BootID != boot || bp.Identity.PID <= 0 {
		t.Fatalf("identity %+v (ticks %d, %v)", bp.Identity, ticks, err)
	}
	// Not released: nothing has run; the slot is held.
	time.Sleep(100 * time.Millisecond)
	if _, err := r.StartRealization(ctx, gateRequest()); !errors.Is(err, ErrBuildSlotBusy) {
		t.Errorf("second build client: %v", err)
	}
	if err := bp.Release(); err != nil {
		t.Fatal(err)
	}
	if err := bp.Release(); err == nil {
		t.Error("released twice")
	}
	_, _ = io.Copy(io.Discard, bp.Stderr)
	ex, err := bp.Wait()
	if err != nil || ex.Code == nil || *ex.Code != 7 {
		t.Fatalf("exit %+v %v", ex, err)
	}
	const realiseFlag = "--realise" //nolint:misspell // Nix's flag
	want := "EXEC " + filepath.Join(filepath.Dir(r.Nix), "nix-store") + " nix-store " + realiseFlag + " " + gateTop + "!out --add-root " +
		gateRequest().Link + " --option substitute false --option builders  --log-format internal-json " + MarkerVariable + "=" + gateRequest().BuildID + "\n"
	if string(ex.Stdout) != want {
		t.Errorf("executed:\n%q\nwant\n%q", ex.Stdout, want)
	}

	// Abort: the gate exits without running anything; the slot is free.
	bp, err = r.StartRealization(ctx, gateRequest())
	if err != nil {
		t.Fatalf("slot not released after Wait: %v", err)
	}
	bp.Abort()
	_, _ = io.Copy(io.Discard, bp.Stderr)
	ex, _ = bp.Wait()
	if ex.Code == nil || *ex.Code != gateAborted || len(ex.Stdout) != 0 {
		t.Errorf("aborted gate: %+v %q", ex, ex.Stdout)
	}
	// Wait without release (e.g. GATE could not be journaled) aborts too
	// (the gate's stderr is empty; Wait closes it).
	bp, _ = r.StartRealization(ctx, gateRequest())
	if ex, _ := bp.Wait(); ex.Code == nil || *ex.Code != gateAborted || len(ex.Stdout) != 0 {
		t.Errorf("wait before release: %+v", ex)
	}
	// Kill while gated: signal, nothing run.
	bp, _ = r.StartRealization(ctx, gateRequest())
	if err := bp.Kill(); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, bp.Stderr)
	if ex, _ := bp.Wait(); ex.Signal == "" || len(ex.Stdout) != 0 {
		t.Errorf("killed gate: %+v", ex)
	}
}

func TestStartRealizationRefusals(t *testing.T) {
	r, _ := scriptClient(t, "exit 0")
	ctx := context.Background()
	for name, req := range map[string]RealizeRequest{
		"bad build ID":     {BuildID: "x", TopDrv: gateTop, Link: gateRequest().Link},
		"output, not .drv": {BuildID: gateRequest().BuildID, TopDrv: strings.TrimSuffix(gateTop, ".drv"), Link: gateRequest().Link},
		"with !out":        {BuildID: gateRequest().BuildID, TopDrv: gateTop + "!out", Link: gateRequest().Link},
		"relative link":    {BuildID: gateRequest().BuildID, TopDrv: gateTop, Link: "builds/x"},
		"unclean link":     {BuildID: gateRequest().BuildID, TopDrv: gateTop, Link: "/a/../b"},
	} {
		if bp, err := r.StartRealization(ctx, req); err == nil {
			bp.Abort()
			t.Errorf("%s: started", name)
		}
	}
	unverified := &Runner{Nix: "/nonexistent/nix", Home: "/", Gate: &Gate{}}
	if _, err := unverified.StartRealization(ctx, gateRequest()); !errors.Is(err, ErrNixVersion) {
		t.Errorf("unverified client: %v", err)
	}
}

// TestGateMainValidation: the gate refuses anything but the exact
// invocation StartRealization builds, and never execs without the byte.
func TestGateMainValidation(t *testing.T) {
	t.Setenv(MarkerVariable, gateRequest().BuildID)
	client := "/nix/store/6nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6/bin/nix-store"
	good := []string{"--client", client, "--top", gateTop, "--link", gateRequest().Link}
	run := func(args []string, release []byte) (int, []string) {
		rd, wr, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = wr.Write(release)
		_ = wr.Close()
		var got []string
		code := gateMain(args, rd, storeClientPattern.MatchString, func(bin string, argv, _ []string) error {
			got = append([]string{bin}, argv...)
			return nil
		})
		return code, got
	}
	if code, got := run(good, []byte{gateRelease}); code != 0 || got[0] != client || got[1] != "nix-store" || got[2] != "--realise" { //nolint:misspell // Nix's flag
		t.Fatalf("valid: %d %q", code, got)
	}
	cases := map[string]struct {
		args    []string
		release []byte
		code    int
	}{
		"no byte (closed)":      {good, nil, gateAborted},
		"wrong byte":            {good, []byte{'X'}, gateAborted},
		"non-store client":      {[]string{"--client", "/usr/bin/nix-store", "--top", gateTop, "--link", gateRequest().Link}, []byte{gateRelease}, gateUsage},
		"client is nix":         {[]string{"--client", strings.TrimSuffix(client, "-store"), "--top", gateTop, "--link", gateRequest().Link}, []byte{gateRelease}, gateUsage},
		"extra argument":        {append(append([]string{}, good...), "--impure"), []byte{gateRelease}, gateUsage},
		"duplicate flag":        {append([]string{"--top", gateTop}, good...), []byte{gateRelease}, gateUsage},
		"missing link":          {good[:4], []byte{gateRelease}, gateUsage},
		"top with !out":         {[]string{"--client", client, "--top", gateTop + "!out", "--link", gateRequest().Link}, []byte{gateRelease}, gateUsage},
		"unknown flag replaced": {[]string{"--client", client, "--top", gateTop, "--store", "/tmp"}, []byte{gateRelease}, gateUsage},
	}
	for name, c := range cases {
		if code, got := run(c.args, c.release); code != c.code || got != nil {
			t.Errorf("%s: code %d, executed %q", name, code, got)
		}
	}
	t.Setenv(MarkerVariable, "")
	if code, got := run(good, []byte{gateRelease}); code != gateUsage || got != nil {
		t.Errorf("no marker: %d %q", code, got)
	}
}

func TestParseStartTicks(t *testing.T) {
	line := "4710 (a (b) c) S 1 4710 4710 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 1 0 12413 1000 100 18446744073709551615\n"
	if v, err := ParseStartTicks([]byte(line)); err != nil || v != 12413 {
		t.Errorf("%d %v", v, err)
	}
	for _, bad := range []string{"", "1 (x) S 1 2", "1 x S"} {
		if _, err := ParseStartTicks([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
