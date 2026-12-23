package buildjournal

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// auditedAppendSites is the R-S slice 3 append audit (implementation
// notes, "R-S slice 3: append audit"): every production journal append,
// as file and record type ("<typ>" for a variable type), each audited to
// act on COMMITTED only, keep the outcome (%w) and append nothing after a
// refusal. A new, moved or removed append site fails this test until the
// audit (and this list) is updated: no append is added unaudited.
var auditedAppendSites = []string{
	// hostroots: appendRec (the wrapper) and its 26 callers.
	"hostroots/roots.go Append <typ>", // appendRec
	"hostroots/buildroot.go appendRec ROOT_INTENT",
	"hostroots/buildroot.go appendRec ROOT_FAILED",
	"hostroots/buildroot.go appendRec ROOT_CREATED",
	"hostroots/roots.go appendRec ROOT_INTENT",
	"hostroots/roots.go appendRec ROOT_CREATED",
	"hostroots/roots.go appendRec ROOT_FAILED",
	"hostroots/roots.go appendRec ROOTS_RELEASE_INTENT",
	"hostroots/roots.go appendRec ROOTS_RELEASED",
	"hostroots/roots.go appendRec RECOVERY",
	"hostroots/roots.go appendRec TMP_CLEANUP",
	"hostroots/recover.go appendRec STATE",
	"hostroots/recover.go appendRec TERMINAL",
	"hostroots/recover.go appendRec <typ>", // observe
	"hostroots/recover.go appendRec RECOVERY",
	"hostroots/recover.go appendRec ROOT_FAILED",
	"hostroots/recover.go appendRec ROOT_FAILED",
	"hostroots/recover.go appendRec RECOVERY",
	"hostroots/recover.go appendRec ROOT_FAILED",
	"hostroots/recover.go appendRec ROOT_CREATED",
	"hostroots/recover.go appendRec ROOT_REREGISTERED",
	"hostroots/output.go appendRec RECOVERY",
	"hostroots/output.go appendRec ROOT_RECOVERY_REFUSED",
	"hostroots/output.go appendRec RECOVERY",
	"hostroots/output.go appendRec ROOT_RECOVERED",
	"hostroots/output.go appendRec ROOT_RECOVERED",
	"hostroots/output.go appendRec ROOT_RECOVERY_REFUSED",
	// hostexec: 12.
	"hostexec/executor.go Append GATE",
	"hostexec/executor.go Append GATE_RELEASED",
	"hostexec/executor.go Append CLIENT_EXIT",
	"hostexec/executor.go Append MONITOR",
	"hostexec/executor.go Append EVIDENCE",
	"hostexec/executor.go Append TERMINAL",
	"hostexec/executor.go Append STATE",
	"hostexec/resolve.go Append RESOLVE_INTERRUPTED",
	"hostexec/resolve.go Append RESOLVE_REFUSED",
	"hostexec/resolve.go Append RESOLUTION",
	"hostexec/recover.go Append RECOVERY",
	"hostexec/recover.go Append PATH_B",
	// buildctl: 13.
	"buildctl/ops.go Append ROOT_RECOVERY_REFUSED",
	"buildctl/noop.go Append PLAN",
	"buildctl/noop.go Append NOOP",
	"buildctl/noop.go Append STATE",
	"buildctl/noop.go Append TERMINAL",
	"buildctl/view.go Append RECOVERY",
	"buildctl/buildctl.go Append ADMITTED",
	"buildctl/buildctl.go Append STATE",
	"buildctl/buildctl.go Append TERMINAL",
	"buildctl/buildctl.go Append STATE",
	"buildctl/buildctl.go Append DRYRUN",
	"buildctl/buildctl.go Append FINAL_CHECK",
	"buildctl/buildctl.go Append STATE",
}

// auditedRepairSites (R-S slice 4): every production RepairHead call. Each
// gates an effect outside the journal (a root link, the start gate) or
// startup recovery on head.json naming the last record, and stops on its
// error (the journal then refused).
var auditedRepairSites = []string{
	"hostroots/roots.go RepairHead",   // writable: every root operation's entry
	"hostexec/executor.go RepairHead", // preconditions
	"hostexec/executor.go RepairHead", // the GATE boundary: release or abort
	"hostexec/resolve.go RepairHead",  // Resolve's entry
	"hostexec/recover.go RepairHead",  // realization recovery's entry
	"buildctl/view.go RepairHead",     // startup adoption, before every recovery step
}

// TestAppendSiteInventory: the production append sites are exactly the
// audited ones (51 sites plus the appendRec wrapper's own call), and the
// RepairHead sites exactly auditedRepairSites.
func TestAppendSiteInventory(t *testing.T) {
	root := ".." // internal/
	var got, repairs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if strings.HasPrefix(rel, "buildjournal/") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := ""
			switch fn := c.Fun.(type) {
			case *ast.SelectorExpr:
				if fn.Sel.Name == "RepairHead" && len(c.Args) == 0 {
					repairs = append(repairs, rel+" RepairHead")
					return true
				}
				if fn.Sel.Name == "Append" && len(c.Args) == 4 {
					name = "Append"
				}
			case *ast.Ident:
				if fn.Name == "appendRec" {
					name = "appendRec"
				}
			}
			if name == "" {
				return true
			}
			arg := c.Args[0]
			if name == "appendRec" {
				arg = c.Args[1]
			}
			typ := "<typ>"
			if l, ok := arg.(*ast.BasicLit); ok && l.Kind == token.STRING {
				typ, _ = strconv.Unquote(l.Value)
			}
			got = append(got, rel+" "+name+" "+typ)
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(auditedAppendSites)
	slices.Sort(got)
	slices.Sort(want)
	if len(want) != 52 {
		t.Fatalf("audit list has %d entries, want 51 sites + the wrapper", len(want))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("append sites differ from the R-S slice 3 audit:\n got  %q\n want %q", got, want)
	}
	wantRepairs := slices.Clone(auditedRepairSites)
	slices.Sort(repairs)
	slices.Sort(wantRepairs)
	if !slices.Equal(repairs, wantRepairs) {
		t.Fatalf("RepairHead sites differ from the R-S slice 4 audit:\n got  %q\n want %q", repairs, wantRepairs)
	}
}
