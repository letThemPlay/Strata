package nixattest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"
)

const (
	// testPkg is the configured wrapper; testDaemonPkg the component its
	// bin/nix resolves to (as with the pinned nixpkgs).
	testPkg       = "/nix/store/1p2387dqm0plf5ijzi79rzzqc7sk31gn-nix-2.35.6"
	testDaemonPkg = "/nix/store/6nq4al4f7kbf8fs238h4vy38gnyl3g31-nix-2.35.6"
	testInv       = "d8c985de0f2a4b0e9d3c1a2b3c4d5e6f"
	testPID       = 1028
	testStartUS   = 1_795_717_000_000_000 // wall clock, µs
	testMonoUS    = 658_858_735
	testTicks     = 65885 // −8.7 ms from testMonoUS, as in K3
	testPath      = "/nix/store/aaaa-nix/bin:/nix/store/bbbb-openssl/bin"
	secret        = "canary-SECRET-123"
)

var errNotExist = fmt.Errorf("fake: %w", fs.ErrNotExist)

// fakeNode is one filesystem entry.
type fakeNode struct {
	mode    fs.FileMode
	target  string // symbolic links
	data    string // regular files
	ctimeNs int64
	noRead  bool
}

// fakeSys is a fake host for both the producer and the reader.
type fakeSys struct {
	files        map[string]*fakeNode
	props        UnitProps
	propsAfter   *UnitProps // returned from the second call on, if set
	propsCalls   int
	env          string
	cmdline      string
	exe          string
	exeAfter     map[int]string // call number → exe (polling)
	exeCalls     int
	ticks        uint64
	ticksAfter   uint64 // stat start ticks from the second read on, if set
	statCalls    int
	propsErr     error
	bootID       string
	offsetUS     int64
	home         string
	configShow   []byte
	configErr    error
	gotEnv       []string
	slept        time.Duration
	mutateAfter  func(*fakeSys) // after the first CollectSources-visible read of nix.conf
	readCount    int
	cgroupProcs  []int
	cgroupChild  bool
	storeInfo    string
	storeInfoErr error
	realPaths    map[string]string
}

func baseCtime() int64 { return (testStartUS - 60_000_000) * 1000 } // a minute before start

func newFakeSys() *fakeSys {
	old := baseCtime()
	return &fakeSys{
		files: map[string]*fakeNode{
			"/":                                    {mode: fs.ModeDir, ctimeNs: old},
			"/etc":                                 {mode: fs.ModeDir, ctimeNs: old},
			"/etc/nix":                             {mode: fs.ModeDir, ctimeNs: old},
			"/etc/nix/nix.conf":                    {mode: fs.ModeSymlink, target: "/etc/static/nix/nix.conf", ctimeNs: old},
			"/etc/static":                          {mode: fs.ModeSymlink, target: "/nix/store/eeee-etc/etc", ctimeNs: old},
			"/nix":                                 {mode: fs.ModeDir, ctimeNs: old},
			"/nix/store":                           {mode: fs.ModeDir, ctimeNs: old},
			"/nix/store/eeee-etc":                  {mode: fs.ModeDir, ctimeNs: old},
			"/nix/store/eeee-etc/etc":              {mode: fs.ModeDir, ctimeNs: old},
			"/nix/store/eeee-etc/etc/nix":          {mode: fs.ModeDir, ctimeNs: old},
			"/nix/store/eeee-etc/etc/nix/nix.conf": {mode: fs.ModeSymlink, target: "/nix/store/ffff-nix.conf", ctimeNs: old},
			"/nix/store/ffff-nix.conf":             {data: "sandbox = true\n# a comment\n!include /etc/nix/secret.conf\n", ctimeNs: old},
			"/etc/nix/secret.conf":                 {data: "access-tokens = example.com=" + secret + "\n", ctimeNs: old},
			"/root":                                {mode: fs.ModeDir, ctimeNs: old},
		},
		props: UnitProps{
			InvocationID: testInv, MainPID: testPID, ExecMainPID: testPID,
			ExecMainStartMonoUS: testMonoUS, ExecMainStartRealtimeUS: testStartUS,
			ExecStartPath: testDaemonPkg + "/bin/nix-daemon", ExecStartArgv: "nix-daemon --daemon",
			EnvPATH: testPath, ControlGroup: "/system.slice/nix-daemon.service",
		},
		env:         "INVOCATION_ID=" + testInv + "\x00LISTEN_FDS=1\x00PATH=" + testPath + "\x00LANG=C.UTF-8\x00",
		cmdline:     "nix-daemon\x00--daemon\x00",
		exe:         testDaemonPkg + "/bin/nix",
		ticks:       testTicks,
		bootID:      "8c5e2a1f-0000-4000-8000-000000000001",
		offsetUS:    -7,
		home:        "/root",
		configShow:  configShow(nil),
		cgroupProcs: []int{testPID},
		storeInfo:   `{"trusted":false,"url":"daemon","version":"2.35.6"}`,
		realPaths: map[string]string{
			testPkg + "/bin/nix":              testDaemonPkg + "/bin/nix",
			testDaemonPkg + "/bin/nix-daemon": testDaemonPkg + "/bin/nix",
		},
	}
}

// configShow returns `nix config show --json` output shaped like the
// pinned binary's, with overrides, and a planted secret.
func configShow(over map[string]any) []byte {
	v := map[string]any{
		"sandbox": true, "sandbox-fallback": false, "use-cgroups": false, "store": "auto",
		"builders": "", "external-builders": []any{}, "pre-build-hook": "", "post-build-hook": "",
		"build-hook": []any{testDaemonPkg + "/bin/nix", "__build-remote"}, "run-diff-hook": false,
		"impure-env": map[string]any{}, "allowed-impure-host-deps": []any{},
		"sandbox-paths":         map[string]any{"/bin/sh": map[string]any{"optional": false, "source": "/nix/store/n8dj-busybox/bin/busybox"}},
		"experimental-features": []any{"nix-command"}, "trusted-users": []any{"root"},
		"access-tokens": map[string]any{"example.com": secret},
	}
	for k, x := range over {
		if x == nil {
			delete(v, k)
		} else {
			v[k] = x
		}
	}
	out := map[string]any{}
	for k, x := range v {
		out[k] = map[string]any{"value": x, "defaultValue": x, "description": "…", "aliases": []any{}, "experimentalFeature": nil, "documentDefault": true}
	}
	b, _ := json.Marshal(out)
	return b
}

func (f *fakeSys) node(p string) (*fakeNode, error) {
	n, ok := f.files[p]
	if !ok {
		return nil, errNotExist
	}
	return n, nil
}

func (f *fakeSys) Lstat(p string) (StatInfo, error) {
	n, err := f.node(p)
	if err != nil {
		return StatInfo{}, err
	}
	return StatInfo{Mode: n.mode, Ino: uint64(len(p)), Size: int64(len(n.data)), CtimeNs: n.ctimeNs, MtimeNs: n.ctimeNs}, nil
}

func (f *fakeSys) Readlink(p string) (string, error) {
	n, err := f.node(p)
	if err != nil || n.mode&fs.ModeSymlink == 0 {
		return "", errors.New("not a link")
	}
	return n.target, nil
}

// ReadFile follows links like the kernel.
func (f *fakeSys) ReadFile(p string, _ int64) ([]byte, error) {
	for hops := 0; hops < 40; hops++ {
		// resolve the first symlink component
		parts := splitPath(p)
		cur := "/"
		resolved := true
		for i, c := range parts {
			next := path.Join(cur, c)
			n, err := f.node(next)
			if err != nil {
				return nil, err
			}
			if n.mode&fs.ModeSymlink != 0 {
				t := n.target
				if !path.IsAbs(t) {
					t = path.Join(cur, t)
				}
				p = path.Join(append([]string{t}, parts[i+1:]...)...)
				resolved = false
				break
			}
			cur = next
		}
		if resolved {
			n, _ := f.node(cur)
			if n.noRead || n.mode.IsDir() {
				return nil, errors.New("permission denied")
			}
			f.readCount++
			if f.readCount == 2 && f.mutateAfter != nil { // after the first pass
				f.mutateAfter(f)
			}
			return []byte(n.data), nil
		}
	}
	return nil, errors.New("too many links")
}

func (f *fakeSys) UnitProperties() (UnitProps, error) {
	f.propsCalls++
	if f.propsErr != nil {
		return UnitProps{}, f.propsErr
	}
	if f.propsCalls > 1 && f.propsAfter != nil {
		return *f.propsAfter, nil
	}
	return f.props, nil
}

func (f *fakeSys) ProcFile(pid int, name string) ([]byte, error) {
	if pid != f.props.MainPID {
		return nil, errNotExist
	}
	switch name {
	case "cmdline":
		return []byte(f.cmdline), nil
	case "environ":
		return []byte(f.env), nil
	case "stat":
		f.statCalls++
		ticks := f.ticks
		if f.statCalls > 1 && f.ticksAfter != 0 {
			ticks = f.ticksAfter
		}
		return []byte(fmt.Sprintf("%d (nix-daemon) S 1 %d %d 0 -1 4194560 1 2 3 4 5 6 7 8 20 0 1 0 %d 1000 100", pid, pid, pid, ticks)), nil
	}
	return nil, errNotExist
}

func (f *fakeSys) ProcExe(int) (string, error) {
	f.exeCalls++
	if e, ok := f.exeAfter[f.exeCalls]; ok {
		return e, nil
	}
	return f.exe, nil
}

func (f *fakeSys) RealPath(p string) (string, error) {
	if r, ok := f.realPaths[p]; ok {
		return r, nil
	}
	return "", errNotExist
}

func (f *fakeSys) BootID() (string, error)           { return f.bootID, nil }
func (f *fakeSys) BootMinusMonoUS() (int64, error)   { return f.offsetUS, nil }
func (f *fakeSys) RootHome() (string, error)         { return f.home, nil }
func (f *fakeSys) Sleep(d time.Duration)             { f.slept += d }
func (f *fakeSys) CgroupProcs(string) ([]int, error) { return f.cgroupProcs, nil }
func (f *fakeSys) CgroupChildExists(string, string) (bool, error) {
	return f.cgroupChild, nil
}

func (f *fakeSys) StoreInfo() ([]byte, error) { return []byte(f.storeInfo), f.storeInfoErr }

func (f *fakeSys) NixConfigShow(bin string, env []string) ([]byte, error) {
	if bin != testDaemonPkg+"/bin/nix" {
		return nil, errors.New("wrong binary")
	}
	f.gotEnv = env
	return f.configShow, f.configErr
}

func producerCfg() ProducerConfig {
	return ProducerConfig{NixPackage: testPkg, InvocationID: testInv, MainPID: testPID}
}

func contains(b []byte, s string) bool { return strings.Contains(string(b), s) }
