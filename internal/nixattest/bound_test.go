package nixattest

import (
	"os"
	"strings"
	"testing"
)

// TestRunOutputBound: the command output bound holds. Regression: an
// embedded bytes.Buffer gave the buffer ReadFrom, which os/exec's pipe
// copy used instead of Write, so the bound was never applied.
func TestRunOutputBound(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	loop := "i=0; while [ $i -lt 2000 ]; do echo 0123456789; i=$((i+1)); done"
	if _, err := run("/bin/sh", []string{"-c", loop}, nil, 1000); err == nil || !strings.Contains(err.Error(), "output larger than 1000 bytes") {
		t.Errorf("bound not applied: %v", err)
	}
	out, err := run("/bin/sh", []string{"-c", "echo ok"}, nil, 1000)
	if err != nil || string(out) != "ok\n" {
		t.Errorf("within the bound: %q %v", out, err)
	}
}
