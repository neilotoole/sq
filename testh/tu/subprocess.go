package tu

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// EnvFreshProcess is the envar that InFreshProcess sets in the subprocess it
// starts, to the name of the test the subprocess runs.
const EnvFreshProcess = "SQ_TEST_FRESH_PROCESS"

// InFreshProcess runs the calling test again, alone, in a new process of the
// test binary, and reports whether the caller is that new process. Call it at
// the start of the test:
//
//	func TestColdCache(t *testing.T) {
//		if !tu.InFreshProcess(t) {
//			return // The subprocess ran the test; t failed if it failed.
//		}
//		// The test body runs here, in the subprocess.
//	}
//
// Use it for a test that needs process-wide state that the package's other
// tests would already have touched, such as a cache that must start cold. In
// the parent process, InFreshProcess waits for the subprocess, and fails t
// with the subprocess's output if it failed. The subprocess inherits the
// parent's environment, and a binary built with -race runs the subprocess
// under the race detector too.
//
// t must be a top-level test, not a subtest.
func InFreshProcess(t *testing.T) bool {
	t.Helper()

	if os.Getenv(EnvFreshProcess) == t.Name() {
		return true
	}

	if strings.Contains(t.Name(), "/") {
		t.Fatalf("tu.InFreshProcess: %s is a subtest; use it only in a top-level test", t.Name())
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("tu.InFreshProcess: %v", err)
	}

	args := []string{"-test.run=^" + regexp.QuoteMeta(t.Name()) + "$", "-test.count=1"}
	if testing.Verbose() {
		args = append(args, "-test.v")
	}
	if testing.Short() {
		args = append(args, "-test.short")
	}

	cmd := exec.CommandContext(t.Context(), exe, args...)
	cmd.Env = append(os.Environ(), EnvFreshProcess+"="+t.Name())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("tu.InFreshProcess: subprocess for %s failed: %v\n%s", t.Name(), err, out)
	}
	if testing.Verbose() {
		t.Logf("tu.InFreshProcess: subprocess output:\n%s", out)
	}
	return false
}
