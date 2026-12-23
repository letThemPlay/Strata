package nixattest

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestProduceAccepted(t *testing.T) {
	f := newFakeSys()
	f.env += "NOTIFY_SOCKET=/run/systemd/notify\x00"
	if _, err := Produce(f, producerCfg()); err == nil {
		t.Fatal("NOTIFY_SOCKET is not allowlisted, want incomplete")
	}
	f = newFakeSys()
	doc, err := Produce(f, producerCfg())
	if err != nil {
		t.Fatal(err)
	}
	if !doc.Complete || doc.InvocationID != testInv || doc.MainPID != testPID || doc.StartTicks != testTicks ||
		doc.NixPackage != testPkg || doc.DaemonNix != testDaemonPkg+"/bin/nix" || !reflect.DeepEqual(doc.Argv, DaemonArgv()) {
		t.Errorf("document identity: %+v", doc)
	}
	if !reflect.DeepEqual(doc.EnvNames, []string{"INVOCATION_ID", "LANG", "LISTEN_FDS", "PATH"}) {
		t.Errorf("env names %v", doc.EnvNames)
	}
	// The child ran with exactly the daemon's environment.
	if !reflect.DeepEqual(f.gotEnv, []string{"INVOCATION_ID=" + testInv, "LISTEN_FDS=1", "PATH=" + testPath, "LANG=C.UTF-8"}) {
		t.Errorf("child env %v", f.gotEnv)
	}
	// Sources: nix.conf through two links into the store, the !include,
	// and both user candidates missing (reverse order).
	var roles []string
	for _, s := range doc.Sources {
		roles = append(roles, s.Role+":"+s.Path)
	}
	want := []string{"nix.conf:/etc/nix/nix.conf", "!include:/etc/nix/secret.conf", "user:/etc/xdg/nix/nix.conf", "user:/root/.config/nix/nix.conf"}
	if !reflect.DeepEqual(roles, want) {
		t.Errorf("sources %v", roles)
	}
	nc := doc.Sources[0]
	if !nc.Store || nc.Real != "/nix/store/ffff-nix.conf" || len(nc.Links) != 3 {
		t.Errorf("nix.conf chain %+v", nc)
	}
	if doc.Sources[1].File == nil || doc.Sources[1].Store {
		t.Errorf("secret.conf: %+v", doc.Sources[1])
	}
	if m := doc.Sources[2].Missing; m == nil || m.Ancestor != "/etc" || m.FirstMissing != "/etc/xdg" {
		t.Errorf("missing xdg: %+v", doc.Sources[2])
	}
	if m := doc.Sources[3].Missing; m == nil || m.Ancestor != "/root" {
		t.Errorf("missing root user file: %+v", doc.Sources[3])
	}
	// Secret exclusion: the planted token is in the config show output and
	// in an included file, never in the document.
	data, _ := Encode(doc)
	if contains(data, secret) || contains(data, "access-tokens") || contains(data, testPath) {
		t.Error("the document carries a secret, a non-allowlisted setting or an environment value")
	}
	if v := CheckSettings(doc.Settings, Identity{User: "strata-controller", Groups: []string{"strata-controller", "strata-operators"}}); len(v) != 0 {
		t.Errorf("settings: %v", v)
	}
}

func TestProduceIncomplete(t *testing.T) {
	cases := map[string]func(f *fakeSys, c *ProducerConfig){
		"no INVOCATION_ID":          func(_ *fakeSys, c *ProducerConfig) { c.InvocationID = "" },
		"INVOCATION_ID differs":     func(_ *fakeSys, c *ProducerConfig) { c.InvocationID = "other" },
		"MAINPID differs":           func(_ *fakeSys, c *ProducerConfig) { c.MainPID = 7 },
		"ExecMainPID differs":       func(f *fakeSys, _ *ProducerConfig) { f.props.ExecMainPID = 7 },
		"package not a store path":  func(_ *fakeSys, c *ProducerConfig) { c.NixPackage = "/usr" },
		"ExecStart another package": func(f *fakeSys, _ *ProducerConfig) { f.props.ExecStartPath = "/nix/store/x-nix/bin/nix-daemon" },
		"--option in ExecStart": func(f *fakeSys, _ *ProducerConfig) {
			f.props.ExecStartArgv = "nix-daemon --daemon --option sandbox false"
		},
		"exe never the Nix binary":                           func(f *fakeSys, _ *ProducerConfig) { f.exe = "/nix/store/x-wrapper/bin/sh" },
		"exe is the wrapper's link, not the resolved binary": func(f *fakeSys, _ *ProducerConfig) { f.exe = testPkg + "/bin/nix" },
		"ExecStart names the wrapper, not the daemon binary's package": func(f *fakeSys, _ *ProducerConfig) {
			f.props.ExecStartPath = testPkg + "/bin/nix-daemon"
		},
		"bin/nix doesn't resolve": func(f *fakeSys, _ *ProducerConfig) { f.realPaths = nil },
		"bin/nix resolves outside a store package": func(f *fakeSys, _ *ProducerConfig) {
			f.realPaths[testPkg+"/bin/nix"] = "/usr/bin/nix"
		},
		"the unit's nix-daemon resolves elsewhere": func(f *fakeSys, _ *ProducerConfig) {
			f.realPaths[testDaemonPkg+"/bin/nix-daemon"] = "/nix/store/x-nix/bin/nix"
		},
		"NIX_CONFIG_HOME in environment":                   func(f *fakeSys, _ *ProducerConfig) { f.env += "NIX_CONFIG_HOME=/tmp\x00" },
		"PID reused mid-observation (start ticks changed)": func(f *fakeSys, _ *ProducerConfig) { f.ticksAfter = testTicks + 100 },
		"cmdline with an option":                           func(f *fakeSys, _ *ProducerConfig) { f.cmdline = "nix-daemon\x00--daemon\x00--option\x00x\x00" },
		"start ticks too early":                            func(f *fakeSys, _ *ProducerConfig) { f.ticks = testTicks - 7 },
		"start ticks too late":                             func(f *fakeSys, _ *ProducerConfig) { f.ticks = testTicks + 2 },
		"suspend changed the offset":                       func(f *fakeSys, _ *ProducerConfig) { f.offsetUS = 5_000_000 },
		"NIX_CONFIG in environment":                        func(f *fakeSys, _ *ProducerConfig) { f.env += "NIX_CONFIG=use-cgroups = true\x00" },
		"HOME in environment":                              func(f *fakeSys, _ *ProducerConfig) { f.env += "HOME=/root\x00" },
		"unknown variable":                                 func(f *fakeSys, _ *ProducerConfig) { f.env += "http_proxy=x\x00" },
		"PATH differs from the unit":                       func(f *fakeSys, _ *ProducerConfig) { f.props.EnvPATH = "/bin" },
		"duplicate variable":                               func(f *fakeSys, _ *ProducerConfig) { f.env += "LANG=C\x00" },
		"malformed environ":                                func(f *fakeSys, _ *ProducerConfig) { f.env += "garbage\x00" },
		"source changed after start": func(f *fakeSys, _ *ProducerConfig) {
			f.files["/etc/nix/secret.conf"].ctimeNs = (testStartUS + 1) * 1000
		},
		"link replaced after start": func(f *fakeSys, _ *ProducerConfig) {
			f.files["/etc/static"].ctimeNs = (testStartUS + 1) * 1000
		},
		"candidate created or deleted after start (ancestor ctime)": func(f *fakeSys, _ *ProducerConfig) {
			f.files["/root"].ctimeNs = (testStartUS + 1) * 1000
		},
		"mandatory include missing": func(f *fakeSys, _ *ProducerConfig) {
			f.files["/nix/store/ffff-nix.conf"].data = "include ./missing.conf\n"
		},
		"include unreadable": func(f *fakeSys, _ *ProducerConfig) { f.files["/etc/nix/secret.conf"].noRead = true },
		"include is a dangling link": func(f *fakeSys, _ *ProducerConfig) {
			f.files["/etc/nix/secret.conf"] = &fakeNode{mode: fs.ModeSymlink, target: "/nowhere", ctimeNs: baseCtime()}
		},
		"syntax error":           func(f *fakeSys, _ *ProducerConfig) { f.files["/nix/store/ffff-nix.conf"].data = "sandbox\n" },
		"include with two paths": func(f *fakeSys, _ *ProducerConfig) { f.files["/nix/store/ffff-nix.conf"].data = "include a b\n" },
		"include loop": func(f *fakeSys, _ *ProducerConfig) {
			f.files["/etc/nix/secret.conf"].data = "include /etc/nix/secret.conf\n"
		},
		"link loop": func(f *fakeSys, _ *ProducerConfig) {
			f.files["/etc/static"].target = "/etc/static"
		},
		"config show fails":        func(f *fakeSys, _ *ProducerConfig) { f.configErr = errors.New("exit 1") },
		"use-cgroups absent":       func(f *fakeSys, _ *ProducerConfig) { f.configShow = configShow(map[string]any{"use-cgroups": nil}) },
		"store key absent":         func(f *fakeSys, _ *ProducerConfig) { f.configShow = configShow(map[string]any{"store": nil}) },
		"sandbox unexpected value": func(f *fakeSys, _ *ProducerConfig) { f.configShow = configShow(map[string]any{"sandbox": 1}) },
		"trusted-users not a list": func(f *fakeSys, _ *ProducerConfig) {
			f.configShow = configShow(map[string]any{"trusted-users": "root"})
		},
		"config show not JSON": func(f *fakeSys, _ *ProducerConfig) { f.configShow = []byte("sandbox = true") },
		"sources change mid-observation": func(f *fakeSys, _ *ProducerConfig) {
			f.mutateAfter = func(f *fakeSys) { f.files["/etc/nix/secret.conf"].data = "x = y\n# grown\n" }
		},
		"daemon restarted mid-observation": func(f *fakeSys, _ *ProducerConfig) {
			p := f.props
			p.InvocationID = "new-invocation"
			f.propsAfter = &p
		},
		"daemon exe changed mid-observation": func(f *fakeSys, _ *ProducerConfig) {
			f.exeAfter = map[int]string{2: "/nix/store/x/bin/other"}
		},
	}
	for name, mut := range cases {
		f := newFakeSys()
		c := producerCfg()
		mut(f, &c)
		if doc, err := Produce(f, c); !errors.Is(err, ErrIncomplete) || doc != nil {
			t.Errorf("%s: err = %v", name, err)
		} else if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "use-cgroups = true") {
			t.Errorf("%s: error message carries a value: %v", name, err)
		}
	}
}

// TestProduceWaitsForExec: the producer polls /proc/<pid>/exe (up to 2 s)
// until the daemon has executed its binary.
func TestProduceWaitsForExec(t *testing.T) {
	f := newFakeSys()
	f.exeAfter = map[int]string{1: "/nix/store/x-systemd/lib/systemd/systemd-executor", 2: "/nix/store/x-systemd/lib/systemd/systemd-executor"}
	if _, err := Produce(f, producerCfg()); err != nil {
		t.Fatal(err)
	}
	if f.slept != 2*exePollStep {
		t.Errorf("slept %v", f.slept)
	}
}

func TestDeriveAndCheckSettings(t *testing.T) {
	ctl := Identity{User: "strata-controller", Groups: []string{"strata-controller", "strata-operators"}}
	cases := map[string]map[string]any{
		"sandbox false":            {"sandbox": false},
		"sandbox relaxed":          {"sandbox": "relaxed"},
		"sandbox-fallback":         {"sandbox-fallback": true},
		"use-cgroups true":         {"use-cgroups": true},
		"store local with root":    {"store": "local?root=/mnt"},
		"store daemon":             {"store": "daemon"},
		"builders":                 {"builders": "ssh://b x86_64-linux"},
		"builders machines file":   {"builders": "@/etc/nix/machines"},
		"external builders":        {"external-builders": []any{map[string]any{"systems": []any{"x"}}}},
		"pre-build-hook":           {"pre-build-hook": "/bin/hook"},
		"post-build-hook":          {"post-build-hook": "/bin/hook"},
		"build-hook other":         {"build-hook": []any{"/nix/store/x-nix/bin/nix", "__build-remote"}},
		"run-diff-hook":            {"run-diff-hook": true},
		"impure-env":               {"impure-env": map[string]any{"X": "y"}},
		"allowed impure host deps": {"allowed-impure-host-deps": []any{"/usr/lib"}},
		"non-store sandbox path":   {"sandbox-paths": map[string]any{"/etc/x": map[string]any{"optional": false, "source": "/etc/x"}}},
		"store-relative escape":    {"sandbox-paths": map[string]any{"/x": map[string]any{"optional": false, "source": "/nix/store/../etc"}}},
		"recursive-nix":            {"experimental-features": []any{"nix-command", "recursive-nix"}},
		"trusted controller":       {"trusted-users": []any{"root", "strata-controller"}},
		"trusted everyone":         {"trusted-users": []any{"*"}},
		"trusted operators group":  {"trusted-users": []any{"root", "@strata-operators"}},
	}
	for name, over := range cases {
		s, err := DeriveSettings(configShow(over), testDaemonPkg)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if v := CheckSettings(s, ctl); len(v) != 1 {
			t.Errorf("%s: violations %v, want exactly one", name, v)
		}
	}
	s, err := DeriveSettings(configShow(map[string]any{"store": "local", "trusted-users": []any{"root", "@wheel"}}), testDaemonPkg)
	if err != nil || len(CheckSettings(s, ctl)) != 0 {
		t.Errorf("store local and @wheel: %v %v", err, CheckSettings(s, ctl))
	}
	if _, err := DeriveSettings(configShow(map[string]any{"sandbox-paths": map[string]any{"/x": map[string]any{"source": "/nix/store/y"}}}), testPkg); err == nil {
		t.Error("sandbox path without optional accepted")
	}
}

func TestParseIncludes(t *testing.T) {
	inc, err := ParseIncludes("a = b # c\n  include   ../x.conf\t\n!include /abs.conf\n# include nope\n\nextra-x = y z\n", "/etc/nix/nix.conf")
	if err != nil {
		t.Fatal(err)
	}
	want := []Include{{Path: "/etc/x.conf"}, {Path: "/abs.conf", Optional: true}}
	if !reflect.DeepEqual(inc, want) {
		t.Errorf("%+v", inc)
	}
	for _, bad := range []string{"sandbox\n", "include\n", "include a b\n", "a b c\n", "!include a = b\n"} {
		if _, err := ParseIncludes(bad, "/etc/nix/nix.conf"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseStatAndStart(t *testing.T) {
	ticks, err := ParseStat([]byte("1028 (nix (dae) mon) S 1 1 1 0 -1 4194560 1 2 3 4 5 6 7 8 20 0 1 0 65885 1000 100\n"))
	if err != nil || ticks != 65885 {
		t.Errorf("ParseStat: %d %v", ticks, err)
	}
	if _, err := ParseStat([]byte("1028 (x) S 1 2")); err == nil {
		t.Error("short stat accepted")
	}
	// Window: −(1 tick + 50 ms) ≤ d ≤ 1 tick, ticks of 10 ms.
	mono := uint64(1_000_000_000)
	for _, c := range []struct {
		dUS  int64
		want bool
	}{{0, true}, {10_000, true}, {10_001, false}, {-60_000, true}, {-60_001, false}, {-8_700, true}} {
		// startMono = ticks*10000 − offset; choose ticks = mono/10000, offset = −dUS.
		got := StartMatches(mono/10_000, mono, -c.dUS)
		if got != c.want {
			t.Errorf("d=%d µs: %v", c.dUS, got)
		}
	}
}

func TestSplitEnvironmentAndUnitProperties(t *testing.T) {
	env, err := SplitEnvironment(`CURL_CA_BUNDLE=/etc/ssl/certs/ca-certificates.crt LOCALE_ARCHIVE=/nix/store/x/lib/locale/locale-archive PATH=/nix/store/a/bin:/nix/store/b/bin "TZDIR=/etc/zone info" Q="a\"b"`)
	if err != nil || env["PATH"] != "/nix/store/a/bin:/nix/store/b/bin" || env["TZDIR"] != "/etc/zone info" || env["Q"] != `a"b` {
		t.Errorf("%v %v", env, err)
	}
	for _, bad := range []string{`A="x`, `A=1 A=2`, `=x`, `A=\n`} {
		if _, err := SplitEnvironment(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	out := "InvocationID=" + testInv + "\nMainPID=1028\nExecMainPID=1028\n" +
		"ExecMainStartTimestamp=Thu 2026-11-26 18:11:29.123456 UTC\nExecMainStartTimestampMonotonic=658858735\n" +
		"ExecStart={ path=" + testPkg + "/bin/nix-daemon ; argv[]=nix-daemon --daemon ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }\n" +
		"Environment=LOCALE_ARCHIVE=/x PATH=" + testPath + " TZDIR=/y\nControlGroup=/system.slice/nix-daemon.service\n"
	p, err := ParseUnitProperties(out)
	if err != nil {
		t.Fatal(err)
	}
	if p.MainPID != 1028 || p.ExecStartPath != testPkg+"/bin/nix-daemon" || p.ExecStartArgv != "nix-daemon --daemon" ||
		p.EnvPATH != testPath || p.ExecMainStartRealtimeUS != 1795716689123456 || p.ExecMainStartMonoUS != 658858735 {
		t.Errorf("%+v", p)
	}
	for name, bad := range map[string]string{
		"two ExecStart": strings.Replace(out, "status=0/0 }", "status=0/0 } ; { path=/x ; argv[]=y ; }", 1),
		"duplicate key": out + "MainPID=1\n",
		"bad cgroup":    strings.Replace(out, "ControlGroup=/system.slice", "ControlGroup=../x", 1),
		"bad timestamp": strings.Replace(out, "Thu 2026-11-26 18:11:29.123456 UTC", "yesterday", 1),
	} {
		if _, err := ParseUnitProperties(bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// publishDir makes a directory the publisher accepts, owned by the test
// user (the real one is root:strata-controller 0750).
func publishDir(t *testing.T) (Publisher, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "attest")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o750); err != nil { //nolint:gosec // The real directory's mode.
		t.Fatal(err)
	}
	return Publisher{Dir: dir, UID: os.Getuid(), GID: os.Getgid()}, dir
}

func TestPublishAndInvalidate(t *testing.T) {
	pub, dir := publishDir(t)
	doc, err := Produce(newFakeSys(), producerCfg())
	if err != nil {
		t.Fatal(err)
	}
	if err := pub.Publish(doc, func(*Document) error { return nil }); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(filepath.Join(dir, FileName))
	if err != nil || fi.Mode().Perm() != 0o640 || !fi.Mode().IsRegular() {
		t.Fatalf("published file: %v %v", fi, err)
	}
	if tmps, _ := filepath.Glob(filepath.Join(dir, tmpPrefix+"*")); len(tmps) != 0 {
		t.Errorf("temporary files left: %v", tmps)
	}
	// A leftover temporary file from a killed producer (root 0600) and the
	// published file are both removed by invalidation.
	if err := os.WriteFile(filepath.Join(dir, tmpPrefix+"old"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pub.Invalidate(); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("left after invalidation: %v", ents)
	}
	if err := pub.Invalidate(); err != nil {
		t.Errorf("invalidating twice: %v", err)
	}
	// Refusals.
	inc := *doc
	inc.Complete = false
	if err := pub.Publish(&inc, func(*Document) error { return nil }); err == nil {
		t.Error("incomplete document published")
	}
	_ = os.Chmod(dir, 0o755) //nolint:gosec // A wrong mode, on purpose.
	if err := pub.Publish(doc, func(*Document) error { return nil }); err == nil {
		t.Error("published into a 0755 directory")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("refused publication left files: %v", ents)
	}
}

func readerCfg(dir string) ReaderConfig {
	return ReaderConfig{
		Path: filepath.Join(dir, FileName), UID: os.Getuid(), GID: os.Getgid(), NixPackage: testPkg,
		Controller: Identity{User: "strata-controller", Groups: []string{"strata-controller", "strata-operators"}},
	}
}

func published(t *testing.T, mut func(*Document)) (string, *fakeSys) {
	t.Helper()
	pub, dir := publishDir(t)
	f := newFakeSys()
	doc, err := Produce(f, producerCfg())
	if err != nil {
		t.Fatal(err)
	}
	if mut != nil {
		mut(doc)
	}
	if err := pub.Publish(doc, func(*Document) error { return nil }); err != nil {
		t.Fatal(err)
	}
	return dir, newFakeSys()
}

func TestReaderAccepts(t *testing.T) {
	dir, f := published(t, nil)
	doc, err := Read(f, readerCfg(dir))
	if err != nil || doc.InvocationID != testInv {
		t.Fatalf("%v", err)
	}
}

func TestReaderRefuses(t *testing.T) {
	sysCases := map[string]func(f *fakeSys){
		"stale invocation (daemon restarted)":       func(f *fakeSys) { f.props.InvocationID = "82cddc3a" },
		"invocation ID missing":                     func(f *fakeSys) { f.props.InvocationID = "" },
		"MainPID changed":                           func(f *fakeSys) { f.props.MainPID = 2000 },
		"ExecMainPID changed":                       func(f *fakeSys) { f.props.ExecMainPID = 2000 },
		"MainPID and ExecMainPID changed together":  func(f *fakeSys) { f.props.MainPID, f.props.ExecMainPID = 2000, 2000 },
		"daemon not running (MainPID 0)":            func(f *fakeSys) { f.props.MainPID, f.props.ExecMainPID = 0, 0 },
		"monotonic start changed":                   func(f *fakeSys) { f.props.ExecMainStartMonoUS++ },
		"wall-clock start changed":                  func(f *fakeSys) { f.props.ExecMainStartRealtimeUS++ },
		"monotonic start missing":                   func(f *fakeSys) { f.props.ExecMainStartMonoUS = 0 },
		"wall-clock start missing":                  func(f *fakeSys) { f.props.ExecMainStartRealtimeUS = 0 },
		"systemd properties unavailable":            func(f *fakeSys) { f.propsErr = errors.New("connection refused") },
		"ExecStart package differs":                 func(f *fakeSys) { f.props.ExecStartPath = "/nix/store/x-nix/bin/nix-daemon" },
		"configured package resolves elsewhere now": func(f *fakeSys) { f.realPaths[testPkg+"/bin/nix"] = "/nix/store/y-nix/bin/nix" },
		"the unit's nix-daemon resolves elsewhere": func(f *fakeSys) {
			f.realPaths[testDaemonPkg+"/bin/nix-daemon"] = "/nix/store/y-nix/bin/nix"
		},
		"rebooted (boot ID)":           func(f *fakeSys) { f.bootID = "other" },
		"daemon not in its cgroup":     func(f *fakeSys) { f.cgroupProcs = []int{1} },
		"nix-daemon child cgroup":      func(f *fakeSys) { f.cgroupChild = true },
		"controller trusted":           func(f *fakeSys) { f.storeInfo = `{"trusted":true,"url":"daemon","version":"2.35.6"}` },
		"trust status absent":          func(f *fakeSys) { f.storeInfo = `{"url":"daemon","version":"2.35.6"}` },
		"store info for another store": func(f *fakeSys) { f.storeInfo = `{"trusted":false,"url":"local","version":"2.35.6"}` },
		"store info unknown key":       func(f *fakeSys) { f.storeInfo = `{"trusted":false,"url":"daemon","x":1}` },
		"store info fails":             func(f *fakeSys) { f.storeInfoErr = errors.New("exit 1") },
	}
	for name, mut := range sysCases {
		dir, f := published(t, nil)
		mut(f)
		if _, err := Read(f, readerCfg(dir)); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	docCases := map[string]func(d *Document){
		"use-cgroups true":            func(d *Document) { d.Settings.UseCgroups = true },
		"controller in trusted-users": func(d *Document) { d.Settings.TrustedUsers = []string{"strata-controller"} },
		"store not default":           func(d *Document) { d.Settings.StoreDefault = false },
		"env name not allowlisted":    func(d *Document) { d.EnvNames = append(d.EnvNames, "NIX_CONFIG") },
		"no sources":                  func(d *Document) { d.Sources = nil },
		"source ctime after start":    func(d *Document) { d.Sources[1].File.CtimeNs = (testStartUS + 1) * 1000 },
		"argv differs":                func(d *Document) { d.Argv = []string{"nix-daemon"} },
		"package differs":             func(d *Document) { d.NixPackage = "/nix/store/x-nix" },
		"daemon binary differs":       func(d *Document) { d.DaemonNix = "/nix/store/x-nix/bin/nix" },
		"recorded start time inconsistent with the unit's start": func(d *Document) { d.StartTicks += 100 },
		"recorded clock offset inconsistent":                     func(d *Document) { d.BootMinusMonoUS = 5_000_000 },
		"recorded start ticks missing":                           func(d *Document) { d.StartTicks = 0 },
		"recorded monotonic start missing":                       func(d *Document) { d.ExecMainStartMonotonicUS = 0 },
		"recorded ExecMainPID missing":                           func(d *Document) { d.ExecMainPID = 0 },
		"recorded boot ID missing":                               func(d *Document) { d.BootID = "" },
	}
	for name, mut := range docCases {
		dir, f := published(t, mut)
		if _, err := Read(f, readerCfg(dir)); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestReaderFileChecks(t *testing.T) {
	dir, f := published(t, nil)
	cfg := readerCfg(dir)
	file := cfg.Path
	good, _ := os.ReadFile(file)
	write := func(data string, mode os.FileMode) {
		_ = os.Remove(file)
		if err := os.WriteFile(file, []byte(data), mode); err != nil { //nolint:gosec // A test directory.
			t.Fatal(err)
		}
		_ = os.Chmod(file, mode)
	}
	cases := map[string]func(){
		"missing":   func() { _ = os.Remove(file) },
		"mode 0644": func() { write(string(good), 0o644) },
		"mode 0600": func() { write(string(good), 0o600) },
		"symbolic link": func() {
			write(string(good), 0o640)
			_ = os.Rename(file, file+".real")
			_ = os.Symlink(file+".real", file)
		},
		"directory":     func() { _ = os.Remove(file); _ = os.Mkdir(file, 0o750) },
		"oversize":      func() { write(string(good)+strings.Repeat(" ", MaxBytes), 0o640) },
		"unknown field": func() { write(strings.Replace(string(good), `"schema"`, `"extra":1,"schema"`, 1), 0o640) },
		"other schema":  func() { write(strings.Replace(string(good), Schema, "strata-nix-attest/2", 1), 0o640) },
		"trailing data": func() { write(string(good)+"{}", 0o640) },
		"not complete":  func() { write(strings.Replace(string(good), `"complete":true`, `"complete":false`, 1), 0o640) },
		"truncated":     func() { write(string(good[:len(good)/2]), 0o640) },
	}
	for name, setup := range cases {
		_ = os.RemoveAll(file)
		_ = os.Remove(file + ".real")
		setup()
		if _, err := Read(f, cfg); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// Wrong group: only checkable when the test user has a second group.
	write(string(good), 0o640)
	cfg.GID = os.Getgid() + 1
	if _, err := Read(f, cfg); !errors.Is(err, ErrRefused) {
		t.Errorf("wrong group: %v", err)
	}
}

// TestDanglingSources: a dangling link is "existing" to Nix (lstat) and
// then unreadable, so it is incomplete for every role.
func TestDanglingSources(t *testing.T) {
	for _, p := range []string{"/etc/nix/secret.conf", "/root/.config"} {
		f := newFakeSys()
		f.files[p] = &fakeNode{mode: fs.ModeSymlink, target: "/nowhere", ctimeNs: baseCtime()}
		if _, err := Produce(f, producerCfg()); !errors.Is(err, ErrIncomplete) {
			t.Errorf("%s dangling: %v", p, err)
		}
	}
}

// TestN19Identity covers the identity contract directly: the matching
// current invocation, and a daemon restart between the producer's
// observation and its publication (the final check refuses and nothing is
// published).
func TestN19Identity(t *testing.T) {
	f := newFakeSys()
	doc, err := Produce(f, producerCfg())
	if err != nil {
		t.Fatal(err)
	}
	if doc.ExecMainPID != testPID || doc.BootMinusMonoUS != -7 || doc.StartTicks != testTicks {
		t.Fatalf("recorded identity: %+v", doc)
	}
	if err := IdentityMatches(doc, f.props); err != nil {
		t.Errorf("matching current invocation: %v", err)
	}
	noInv := *doc
	noInv.InvocationID = ""
	if err := IdentityMatches(&noInv, f.props); err == nil {
		t.Error("recorded invocation missing: accepted")
	}

	pub, dir := publishDir(t)
	restarted := f.props
	restarted.InvocationID, restarted.MainPID, restarted.ExecMainPID = "new-invocation", 2000, 2000
	verify := VerifyCurrent(func() (UnitProps, error) { return restarted, nil })
	if err := pub.Publish(doc, verify); err == nil || !strings.Contains(err.Error(), "changed before publication") {
		t.Errorf("restart before publication: %v", err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("files left after a refused publication: %v", ents)
	}
	unavailable := VerifyCurrent(func() (UnitProps, error) { return UnitProps{}, errors.New("no bus") })
	if err := pub.Publish(doc, unavailable); err == nil {
		t.Error("published with systemd unavailable")
	}
	if err := pub.Publish(doc, nil); err == nil {
		t.Error("published without a final identity check")
	}
	if err := pub.Publish(doc, VerifyCurrent(func() (UnitProps, error) { return f.props, nil })); err != nil {
		t.Errorf("publication for the current invocation: %v", err)
	}
	// After the daemon restarts, the published attestation is stale.
	dir2 := pub.Dir
	if _, err := Read(fakeWith(func(f *fakeSys) { f.props = restarted }), readerCfg(dir2)); !errors.Is(err, ErrRefused) ||
		!strings.Contains(err.Error(), "another nix-daemon invocation") {
		t.Errorf("stale after restart: %v", err)
	}
}

func fakeWith(mut func(*fakeSys)) *fakeSys {
	f := newFakeSys()
	mut(f)
	return f
}

// TestReaderHasNoProcAccess: the reader's system interface has no way to
// read a process's /proc entry (N19): the method doesn't exist.
func TestReaderHasNoProcAccess(t *testing.T) {
	typ := reflect.TypeOf((*ReaderSystem)(nil)).Elem()
	for i := 0; i < typ.NumMethod(); i++ {
		if m := typ.Method(i).Name; strings.HasPrefix(m, "Proc") {
			t.Errorf("ReaderSystem has %s", m)
		}
	}
}

func TestConfigShowArgs(t *testing.T) {
	want := []string{"--extra-experimental-features", "nix-command", "config", "show", "--json"}
	if !reflect.DeepEqual(ConfigShowArgs(), want) {
		t.Errorf("%v", ConfigShowArgs())
	}
}

// TestProducerRequiresRoot (N22): the subcommand refuses to run as any
// other user before touching anything.
func TestProducerRequiresRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, FileName)
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	code := ProducerCommand().Run(context.Background(), []string{"--dir", dir, "--invalidate"}, io.Discard, &stderr)
	if code == 0 || !strings.Contains(stderr.String(), "must run as root") {
		t.Errorf("exit %d, %q", code, stderr.String())
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("a non-root run changed the directory")
	}
}

// TestIncludeCases (N23): valid include, missing optional and mandatory
// includes, dangling symlink, unreadable include, NIX_CONFIG_HOME.
func TestIncludeCases(t *testing.T) {
	old := baseCtime()
	cases := map[string]struct {
		mut  func(*fakeSys)
		want bool // published
	}{
		"valid include": {func(f *fakeSys) {
			f.files["/nix/store/ffff-nix.conf"].data = "include /etc/nix/extra.conf\n"
			f.files["/etc/nix/extra.conf"] = &fakeNode{data: "max-jobs = 2\n", ctimeNs: old}
		}, true},
		"missing optional include": {func(f *fakeSys) {
			f.files["/nix/store/ffff-nix.conf"].data = "!include /etc/nix/absent.conf\n"
		}, true},
		"missing mandatory include": {func(f *fakeSys) {
			f.files["/nix/store/ffff-nix.conf"].data = "include /etc/nix/absent.conf\n"
		}, false},
		"dangling symlink include": {func(f *fakeSys) {
			f.files["/etc/nix/secret.conf"] = &fakeNode{mode: fs.ModeSymlink, target: "/etc/nix/gone", ctimeNs: old}
		}, false},
		"unreadable include":  {func(f *fakeSys) { f.files["/etc/nix/secret.conf"].noRead = true }, false},
		"NIX_CONFIG_HOME set": {func(f *fakeSys) { f.env += "NIX_CONFIG_HOME=/root/x\x00" }, false},
	}
	for name, c := range cases {
		f := newFakeSys()
		c.mut(f)
		doc, err := Produce(f, producerCfg())
		if (err == nil) != c.want {
			t.Errorf("%s: %v", name, err)
		}
		if c.want && name == "missing optional include" && doc.Sources[1].Missing == nil {
			t.Errorf("%s: not recorded as missing", name)
		}
	}
	if !slices.Contains(ForbiddenEnv(), "NIX_CONFIG_HOME") {
		t.Error("NIX_CONFIG_HOME not explicitly forbidden")
	}
}

// TestProduceUserFiles (S5 A03): user-file candidates, absent or present,
// are tracked as sources in Nix's order, and the derived values are the
// daemon binary's own resolution (its `nix config show`), never merged by
// the producer from the files. The pinned Nix 2.35.6 applies nix.conf,
// then the user files in reverse candidate order (globals.cc:111-136); a
// later plain setting replaces, `extra-` appends (configuration.cc:27-42).
// The fake's config show plays that binary; the VM test runs the real one.
func TestProduceUserFiles(t *testing.T) {
	old := baseCtime()
	const home = "trusted-users = a03-override\nextra-experimental-features = ca-derivations\n"
	const xdg = "extra-trusted-users = a03-xdg\n"
	withHome := func(f *fakeSys) {
		f.files["/root/.config"] = &fakeNode{mode: fs.ModeDir, ctimeNs: old}
		f.files["/root/.config/nix"] = &fakeNode{mode: fs.ModeDir, ctimeNs: old}
		f.files["/root/.config/nix/nix.conf"] = &fakeNode{data: home, ctimeNs: old}
	}
	withXDG := func(f *fakeSys) {
		f.files["/etc/xdg"] = &fakeNode{mode: fs.ModeDir, ctimeNs: old}
		f.files["/etc/xdg/nix"] = &fakeNode{mode: fs.ModeDir, ctimeNs: old}
		f.files["/etc/xdg/nix/nix.conf"] = &fakeNode{data: xdg, ctimeNs: old}
	}
	// What the pinned binary resolves for each case.
	resolved := configShow(map[string]any{
		"trusted-users":         []any{"a03-override"},
		"experimental-features": []any{"nix-command", "ca-derivations"},
	})
	cases := []struct {
		name         string
		mut          func(*fakeSys)
		show         []byte
		xdgSize      int64 // -1: missing
		homeSize     int64 // -1: missing
		trustedUsers []string
		features     []string
	}{
		{"both absent", func(*fakeSys) {}, configShow(nil), -1, -1, []string{"root"}, []string{"nix-command"}},
		{"home present", withHome, resolved, -1, int64(len(home)), []string{"a03-override"}, []string{"ca-derivations", "nix-command"}},
		{
			"both present", func(f *fakeSys) { withHome(f); withXDG(f) }, resolved, int64(len(xdg)), int64(len(home)),
			[]string{"a03-override"},
			[]string{"ca-derivations", "nix-command"},
		},
		// The files say otherwise; the binary's resolution is what counts.
		{
			"home present, binary reports the defaults", withHome, configShow(nil), -1, int64(len(home)),
			[]string{"root"},
			[]string{"nix-command"},
		},
	}
	for _, c := range cases {
		f := newFakeSys()
		c.mut(f)
		f.configShow = c.show
		doc, err := Produce(f, producerCfg())
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		var roles []string
		for _, s := range doc.Sources {
			roles = append(roles, s.Role+":"+s.Path)
		}
		want := []string{"nix.conf:/etc/nix/nix.conf", "!include:/etc/nix/secret.conf", "user:/etc/xdg/nix/nix.conf", "user:/root/.config/nix/nix.conf"}
		if !reflect.DeepEqual(roles, want) {
			t.Errorf("%s: sources %v", c.name, roles)
			continue
		}
		for i, size := range map[int]int64{2: c.xdgSize, 3: c.homeSize} {
			s := doc.Sources[i]
			switch {
			case size < 0 && (s.Missing == nil || s.File != nil || s.Real != ""):
				t.Errorf("%s: %s should be recorded missing: %+v", c.name, s.Path, s)
			case size >= 0 && (s.Missing != nil || s.File == nil || s.Real != s.Path || s.Store || s.File.Size != size || s.File.CtimeNs != old):
				t.Errorf("%s: %s should be tracked present: %+v", c.name, s.Path, s)
			}
		}
		if !reflect.DeepEqual(doc.Settings.TrustedUsers, c.trustedUsers) || !reflect.DeepEqual(doc.Settings.ExperimentalFeatures, c.features) {
			t.Errorf("%s: settings %v %v, want %v %v", c.name, doc.Settings.TrustedUsers, doc.Settings.ExperimentalFeatures, c.trustedUsers, c.features)
		}
		// The binary ran with exactly the daemon's environment (no HOME:
		// Nix takes root's home from passwd, as the producer does).
		if !reflect.DeepEqual(f.gotEnv, []string{"INVOCATION_ID=" + testInv, "LISTEN_FDS=1", "PATH=" + testPath, "LANG=C.UTF-8"}) {
			t.Errorf("%s: child env %v", c.name, f.gotEnv)
		}
	}
	// A present user file changed after the daemon started is incomplete.
	f := newFakeSys()
	withHome(f)
	f.files["/root/.config/nix/nix.conf"].ctimeNs = (testStartUS + 1) * 1000
	if _, err := Produce(f, producerCfg()); !errors.Is(err, ErrIncomplete) {
		t.Errorf("user file changed after start: %v", err)
	}
}
