//go:build faultinject

package faultpoint

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

const helperEnv = "STRATA_FAULTPOINT_TEST_HELPER"

// In the helper, the main goroutine (which only waits for the test) keeps
// the thread-group leader, so the leader sleeps while another thread hits
// the fault point: the kernel's choice of thread for a process-directed
// SIGSTOP is then not the caller's.
func init() {
	if os.Getenv(helperEnv) != "" {
		runtime.LockOSThread()
	}
}

// TestPauseHelper is the child of TestPauseIsExact (not a test by itself).
// The goroutine at the fault point runs on a thread that is not the
// thread-group leader, as in the controller, and writes one byte to fd 3
// right after Hit returns (the start gate's release, in the VM test).
func TestPauseHelper(t *testing.T) {
	if os.Getenv(helperEnv) == "" {
		t.Skip("helper process only")
	}
	out := os.NewFile(3, "out")
	for range 2 * runtime.NumCPU() { // a busy Go process
		go func() {
			for {
				runtime.Gosched()
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		time.Sleep(5 * time.Millisecond)
		Hit("pause-test")
		_, _ = out.Write([]byte{'x'})
		close(done)
	}()
	<-done
}

func stopped(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)) //nolint:gosec // our own child's /proc entry
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i > 0 && len(s) > i+2 && s[i+2] == 'T'
}

// TestPauseIsExact: with STRATA_FAULTPOINT_ACTION=pause, nothing after the
// fault point runs until the test continues the process. A self-directed
// SIGSTOP alone fails this: the calling thread kept running in 478 of 500
// trials on an idle host (implementation notes, Increment 16).
func TestPauseIsExact(t *testing.T) {
	if os.Getenv(helperEnv) != "" {
		t.Skip("in the helper")
	}
	for trial := range 20 {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestPauseHelper$") //nolint:gosec // the test binary itself
		cmd.Env = append(os.Environ(), helperEnv+"=1", "STRATA_FAULTPOINT=pause-test", "STRATA_FAULTPOINT_ACTION=pause")
		cmd.ExtraFiles = []*os.File{w}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		_ = w.Close()
		deadline := time.Now().Add(10 * time.Second)
		for !stopped(cmd.Process.Pid) {
			if time.Now().After(deadline) {
				_ = cmd.Process.Kill()
				t.Fatal("the helper never stopped")
			}
			time.Sleep(200 * time.Microsecond)
		}
		fd := int(r.Fd())
		if err := syscall.SetNonblock(fd, true); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 1)
		if n, _ := syscall.Read(fd, buf); n == 1 {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("trial %d: code after the fault point ran before the process was stopped", trial)
		}
		if err := cmd.Process.Signal(syscall.SIGCONT); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("trial %d: helper: %v", trial, err)
		}
		if n, _ := syscall.Read(fd, buf); n != 1 {
			t.Fatalf("trial %d: the helper did not continue after SIGCONT", trial)
		}
		_ = r.Close()
	}
}
