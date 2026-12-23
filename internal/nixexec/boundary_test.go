package nixexec

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The Nix execution boundary (design addendum §2.2, the "G" source test):
// no package other than internal/nixexec may start a Nix process, name a
// Nix executable, set NIX_REMOTE or open the daemon socket. It checks the
// capability (process launch), not only command strings:
//
//  1. Process launch (os/exec, os.StartProcess, syscall/unix exec and fork
//     functions and system call numbers, cgo, plugins) is permitted only in
//     the packages and functions listed in launchSites. A new launch site
//     anywhere fails.
//  2. A string literal naming a Nix executable (by value or path base),
//     the daemon socket or NIX_REMOTE is permitted only in nixexec and the
//     approved exceptions in nixNames. This also catches a helper that
//     would pass "nix" to an approved launch site of another package.
//  3. A shell as a program (sh, bash, …, /usr/bin/env) is not permitted in
//     production code anywhere: a shell could run Nix.
//  4. NixOS modules: only the approved files may put a Nix client on a
//     service's PATH or command line (moduleNix). Activation tools in
//     module text are configuration of the OS, not Strata processes, and
//     are covered by rule 2 in Go.
//
// Exempt, as test-only (never in a production closure): _test.go files and
// nix/tests. Limits: an obfuscated name ("ni"+"x") computed at run time is
// not detected by rule 2; rule 1 still confines where it could be run, and
// those sites are reviewed with their fixed programs.

// launchSites: package → functions that may start a process, and why.
var launchSites = map[string]struct {
	funcs  []string
	reason string
}{
	"internal/nixexec": {[]string{"execSpec", "startGate"}, "the Nix execution boundary: every controller Nix process " +
		"(§2.2); startGate starts the controller's own binary in gate mode (§9.1)"},
	"internal/gitops":    {[]string{"git"}, "git and ssh for repository synchronization; no Nix"},
	"internal/hostsetup": {[]string{"runCommand"}, "strata-host setup tools (pvs); runs as root, no Nix"},
	"internal/install": {[]string{"execCommand", "HashPassword"}, "approved exception: the installer (live ISO, root, " +
		"before Strata runs) runs nix and nixos-install to install a host; never part of the controller"},
	"internal/nixattest": {[]string{"run"}, "systemctl, and approved exception N19: the root-only attestation " +
		"producer runs the daemon's own binary (`nix config show`, §10.2 step 6); the controller-side trust check uses nixexec (N24)"},
}

// nixNames: packages that may name a Nix executable, and why.
var nixNames = map[string]string{
	"internal/nixexec": "the boundary itself",
	"internal/install": "approved exception: the installer's nix and nixos-install (see launchSites)",
	"internal/nixattest": "approved exception N19: the producer resolves <package>/bin/nix and checks the daemon's " +
		"ExecStart (<package>/bin/nix-daemon) and argv",
}

// nixTools are Nix client and daemon executables, and activation tools.
var nixTools = map[string]bool{
	"nix": true, "nix-store": true, "nix-instantiate": true, "nix-build": true, "nix-env": true,
	"nix-shell": true, "nix-daemon": true, "nix-collect-garbage": true, "nix-copy-closure": true,
	"nix-hash": true, "nix-prefetch-url": true, "nix-channel": true, "nixos-rebuild": true,
	"nixos-install": true, "switch-to-configuration": true,
}

var shells = map[string]bool{"sh": true, "bash": true, "dash": true, "zsh": true, "ash": true, "ksh": true, "busybox": true}

// launchSelectors: package path → functions and constants that start or
// fork a process.
var launchSelectors = map[string]map[string]bool{
	"os": {"StartProcess": true},
	"syscall": {
		"ForkExec": true, "Exec": true, "StartProcess": true,
		"SYS_EXECVE": true, "SYS_EXECVEAT": true, "SYS_FORK": true, "SYS_VFORK": true, "SYS_CLONE": true, "SYS_CLONE3": true,
	},
	"golang.org/x/sys/unix": {
		"Exec": true, "ForkExec": true,
		"SYS_EXECVE": true, "SYS_EXECVEAT": true, "SYS_FORK": true, "SYS_VFORK": true, "SYS_CLONE": true, "SYS_CLONE3": true,
	},
}

// checkGoSource returns the violations in one non-test Go file of pkg
// (module-relative directory).
func checkGoSource(pkg, name string, src []byte) []string {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return []string{name + ": " + err.Error()}
	}
	var out []string
	bad := func(n ast.Node, format string, a ...any) {
		out = append(out, fset.Position(n.Pos()).String()+": "+sprintf(format, a...))
	}
	site, launchOK := launchSites[pkg]
	// Local names of imported packages.
	local := map[string]string{}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		n := path.Base(p)
		if imp.Name != nil {
			n = imp.Name.Name
		}
		switch {
		case p == "os/exec" && !launchOK:
			bad(imp, "imports os/exec: process launch is confined to %v", sortedKeys(launchSites))
		case p == "C":
			bad(imp, "uses cgo, which can start processes outside the boundary")
		case p == "plugin":
			bad(imp, "loads plugins")
		}
		if n == "." && (p == "os/exec" || launchSelectors[p] != nil) {
			bad(imp, "dot-imports %s", p)
		}
		local[n] = p
	}
	allowedFunc := func(fn string) bool {
		for _, s := range site.funcs {
			if s == fn {
				return true
			}
		}
		return false
	}
	for _, decl := range f.Decls {
		fn := ""
		if fd, ok := decl.(*ast.FuncDecl); ok {
			fn = fd.Name.Name
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				id, ok := x.X.(*ast.Ident)
				if !ok {
					return true
				}
				p := local[id.Name]
				switch {
				case p == "os/exec" && x.Sel.Name == "Cmd" && pkg == "internal/nixexec":
					// The boundary may hold *exec.Cmd values (BuildProcess);
					// processes are still created only by its launch sites.
				case p == "os/exec" && (x.Sel.Name == "Command" || x.Sel.Name == "CommandContext" || x.Sel.Name == "Cmd"):
					if !launchOK || !allowedFunc(fn) {
						bad(x, "starts a process (exec.%s) in %s, not an approved launch site", x.Sel.Name, fnName(fn))
					}
				case launchSelectors[p][x.Sel.Name] && !execException(pkg, fn, p, x.Sel.Name):
					bad(x, "starts or forks a process (%s.%s)", p, x.Sel.Name)
				}
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				v, err := strconv.Unquote(x.Value)
				if err != nil {
					return true
				}
				if what := nixLiteral(v); what != "" {
					if _, ok := nixNames[pkg]; !ok {
						bad(x, "names %s (%q): Nix is run only through internal/nixexec", what, v)
					}
				}
				if shellLiteral(v) {
					bad(x, "names a shell (%q): no production code starts a shell", v)
				}
			}
			return true
		})
	}
	return out
}

// execException: the one approved execve, the start gate's replacement of
// the gate process by the build client (nixexec gateExec, §9.1).
func execException(pkg, fn, imp, sel string) bool {
	return pkg == "internal/nixexec" && fn == "gateExec" && imp == "syscall" && sel == "Exec"
}

func fnName(fn string) string {
	if fn == "" {
		return "a package-level declaration"
	}
	return fn
}

var nixRemote = regexp.MustCompile(`(^|[^A-Za-z0-9_])NIX_REMOTE($|[^A-Za-z0-9_])`)

// nixLiteral reports what Nix element a string literal names, or "".
func nixLiteral(v string) string {
	switch {
	case strings.Contains(v, "daemon-socket"):
		return "the nix-daemon socket"
	case nixRemote.MatchString(v):
		return "NIX_REMOTE"
	}
	// A program name: one word, a Nix tool by itself or as a path's last
	// element ("/nix", the store's parent directory, is not one). Prose
	// (messages, log keys) has spaces and can't name a program.
	if v != "/nix" && !strings.ContainsAny(v, " \t\n") && nixTools[path.Base(v)] {
		return "a Nix executable"
	}
	return ""
}

// shellLiteral: a shell by name or path, or /usr/bin/env.
func shellLiteral(v string) bool {
	if v == "/usr/bin/env" || v == "/bin/env" {
		return true
	}
	return shells[v] || (strings.Contains(v, "/") && shells[path.Base(v)])
}

// moduleNix: NixOS module files that may put a Nix client on a service's
// PATH or command line, and why.
var moduleNix = map[string]string{
	"nix/modules/gitops/default.nix": "strata-controller-eval@'s PATH (config.nix.package): the service is " +
		"strata-controller eval-service, whose Nix processes are nixexec's evaluation operations",
	"nix/modules/gitops/nix-attest.nix": "approved exception N19: the root-only attestation producer " +
		"(ExecStartPost of nix-daemon.service) is given the daemon's package to resolve and run",
}

var moduleNixRef = regexp.MustCompile(`nix\.package|pkgs\.nix\b|/bin/nix\b|\bnix-(store|instantiate|build|env|shell|collect-garbage|copy-closure|daemon)\b`)

// checkNixModule returns the violations in one module file.
func checkNixModule(rel string, src []byte) []string {
	if _, ok := moduleNix[rel]; ok {
		return nil
	}
	var out []string
	for i, l := range strings.Split(string(src), "\n") {
		code, _, _ := strings.Cut(l, "#")
		if moduleNixRef.MatchString(code) {
			out = append(out, sprintf("%s:%d: names a Nix client (%q); only %v may", rel, i+1, strings.TrimSpace(code), sortedKeys(moduleNix)))
		}
	}
	return out
}

func sprintf(format string, a ...any) string {
	if len(a) == 0 {
		return format
	}
	return strings.TrimSpace(fmt.Sprintf(format, a...))
}

func sortedKeys[V any](m map[string]V) []string {
	k := make([]string, 0, len(m))
	for key := range m {
		k = append(k, key)
	}
	sort.Strings(k)
	return k
}

// moduleRoot is the repository root (where go.mod is).
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

// TestNixExecutionBoundary applies the rules to the repository.
func TestNixExecutionBoundary(t *testing.T) {
	root := moduleRoot(t)
	var violations []string
	goFiles, modules := 0, 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch rel {
			case ".git", "nix/tests", "web", "result":
				return filepath.SkipDir
			}
			if strings.HasPrefix(d.Name(), ".") && rel != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // symbolic links (result) and special files
		}
		src, err := os.ReadFile(p) //nolint:gosec // repository files
		if err != nil {
			return err
		}
		switch {
		case strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go"):
			goFiles++
			violations = append(violations, checkGoSource(path.Dir(rel), rel, src)...)
		case strings.HasSuffix(rel, ".nix") && (strings.HasPrefix(rel, "nix/") || strings.HasPrefix(rel, "installer/")):
			modules++
			violations = append(violations, checkNixModule(rel, src)...)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if goFiles < 50 {
		t.Fatalf("checked only %d Go files", goFiles)
	}
	// The package build's source has no .nix files (a filtered tree); the
	// module rule applies wherever the modules are present (make test).
	if _, err := os.Stat(filepath.Join(root, "nix", "modules")); err == nil && modules < 5 {
		t.Fatalf("checked only %d Nix files", modules)
	} else if err != nil {
		t.Logf("no nix/modules in this source tree: the module rule is not applied here")
	}
	for _, v := range violations {
		t.Error(v)
	}
}

// TestBoundaryDetectsBypasses is the mutation check of the source test:
// each representative bypass, placed in an ordinary package, is detected;
// the clean control is not.
func TestBoundaryDetectsBypasses(t *testing.T) {
	file := func(imports, body string) []byte {
		return []byte("package x\n\nimport (\n" + imports + "\n)\n\nfunc f() {\n" + body + "\n}\n")
	}
	cases := map[string][]byte{
		"exec.Command of nix":       file(`"os/exec"`, `_ = exec.Command("nix", "build")`),
		"exec of a variable":        file(`"os/exec"`, `bin := "x"; _ = exec.CommandContext(nil, bin)`),
		"aliased os/exec":           file(`run "os/exec"`, `_ = run.Command("x")`),
		"dot-imported os/exec":      file(`. "os/exec"`, `_ = Command("x")`),
		"exec.Cmd literal":          file(`"os/exec"`, `_ = &exec.Cmd{Path: "/x"}`),
		"os.StartProcess":           file(`"os"`, `_, _ = os.StartProcess("/x", nil, nil)`),
		"syscall.ForkExec":          file(`"syscall"`, `_, _ = syscall.ForkExec("/x", nil, nil)`),
		"syscall.Exec":              file(`"syscall"`, `_ = syscall.Exec("/x", nil, nil)`),
		"raw execve":                file(`"syscall"`, `_, _, _ = syscall.Syscall(syscall.SYS_EXECVE, 0, 0, 0)`),
		"raw clone":                 file(`"syscall"`, `_, _, _ = syscall.RawSyscall(syscall.SYS_CLONE, 0, 0, 0)`),
		"x/sys/unix Exec":           file(`"golang.org/x/sys/unix"`, `_ = unix.Exec("/x", nil, nil)`),
		"aliased x/sys/unix execve": file(`u "golang.org/x/sys/unix"`, `_ = u.SYS_EXECVEAT`),
		"cgo":                       file(`"C"`, ``),
		"plugin":                    file(`"plugin"`, `_, _ = plugin.Open("x")`),
		"shell via helper":          file(``, `run("/bin/sh", "-c", "x")`),
		"bare sh":                   file(``, `run("sh", "-c", "x")`),
		"env wrapper":               file(``, `run("/usr/bin/env", "x")`),
		"nix-store path via helper": file(``, `run("/run/current-system/sw/bin/nix-store", "--gc")`),
		"nix name in a field":       file(``, `_ = struct{ Name string }{Name: "nix"}`),
		"nix-instantiate":           file(``, `_ = "nix-instantiate"`),
		"nixos-rebuild":             file(``, `_ = "nixos-rebuild"`),
		"nix in a slice":            file(``, `_ = []string{"/nix/store/aaaa-nix-2.35.6/bin/nix", "build"}`),
		"daemon socket":             file(`"net"`, `_, _ = net.Dial("unix", "/nix/var/nix/daemon-socket/socket")`),
		"NIX_REMOTE":                file(``, `_ = []string{"NIX_REMOTE=daemon"}`),
		"launch at package level":   []byte("package x\n\nimport \"os/exec\"\n\nvar c = exec.Command(\"x\")\n"),
	}
	for name, src := range cases {
		if v := checkGoSource("internal/somepackage", "x.go", src); len(v) == 0 {
			t.Errorf("%s: not detected", name)
		}
	}
	// An approved package launching from another function is detected too.
	if v := checkGoSource("internal/gitops", "x.go", file(`"os/exec"`, `_ = exec.Command("git")`)); len(v) == 0 {
		t.Error("launch outside gitops's approved function not detected")
	}
	// syscall.Exec is allowed only in nixexec's gateExec.
	if v := checkGoSource("internal/nixexec", "x.go", file(`"syscall"`, `_ = syscall.Exec("/x", nil, nil)`)); len(v) != 1 {
		t.Errorf("nixexec execve outside gateExec: %v", v)
	}
	if v := checkGoSource("internal/gitops", "x.go", []byte("package x\n\nimport \"syscall\"\n\nfunc gateExec() { _ = syscall.Exec(\"/x\", nil, nil) }\n")); len(v) != 1 {
		t.Errorf("gateExec outside nixexec: %v", v)
	}
	// nixexec itself may name Nix, but not launch outside execSpec.
	if v := checkGoSource("internal/nixexec", "x.go", file(`"os/exec"`, `_ = exec.Command("nix")`)); len(v) != 1 {
		t.Errorf("nixexec launch outside execSpec: %v", v)
	}
	// Controls: ordinary code, words that merely contain "nix", JSON keys.
	clean := file(`"strings"`, `_ = strings.ToUpper("nix-command flakes"); _ = "/nix/store/x"; _ = "env"; _ = "nixosConfigurations"; _ = "nix.conf"; _ = "phoenix"`)
	if v := checkGoSource("internal/somepackage", "x.go", clean); len(v) != 0 {
		t.Errorf("false positive: %v", v)
	}
	for name, src := range map[string]string{
		"nix.package on a PATH": "{ path = [ config.nix.package ]; }",
		"nix-store in a script": "{ script = \"nix-store --gc\"; }",
		"pkgs.nix":              "{ environment.systemPackages = [ pkgs.nix ]; }",
		"nix-daemon binary":     "{ ExecStart = \"${pkg}/bin/nix-daemon\"; }",
	} {
		if v := checkNixModule("nix/modules/x/default.nix", []byte(src)); len(v) == 0 {
			t.Errorf("module %s: not detected", name)
		}
	}
	if v := checkNixModule("nix/modules/x/default.nix", []byte("{ nix.settings.substituters = [ ]; } # nix-store in a comment")); len(v) != 0 {
		t.Errorf("module false positive: %v", v)
	}
}
