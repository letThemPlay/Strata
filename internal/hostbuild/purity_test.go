package hostbuild

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestPackageIsPure: the non-test sources of this package import only
// standard-library packages without I/O, processes, network or system
// calls, and no Strata package. Controller state, filesystem operations,
// process management, Nix execution, journal I/O and API handlers belong
// elsewhere (later stages).
func TestPackageIsPure(t *testing.T) {
	allowed := map[string]bool{
		"bytes": true, "crypto/sha256": true, "encoding/base64": true, "encoding/hex": true, "encoding/json": true, "errors": true,
		"fmt": true, "io": true, "regexp": true, "sort": true, "strconv": true,
		"strings": true, "time": true,
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(fset, f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !allowed[p] {
				t.Errorf("%s imports %q, which is not allowed in the pure package", f, p)
			}
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no sources checked")
	}
}
