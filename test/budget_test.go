package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"
)

// The budgets hold the CLI to what it is for: a binary small enough to
// download without thinking, that starts fast enough to be run hundreds of
// times in a session.
const (
	maxBinaryBytes = 12 << 20
	// maxStartup is generous: a shared CI machine is several times slower
	// than a laptop, where the binary starts in a few milliseconds.
	maxStartup = 60 * time.Millisecond
)

// buildBinary builds the CLI as a release is built, and answers its path.
func buildBinary(t testing.TB, dir string) string {
	t.Helper()
	name := "battlemat"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	build := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w -X main.version=test", "-o", path, "../cmd/battlemat")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("the binary does not build: %v\n%s", err, out)
	}
	return path
}

func TestBudget(t *testing.T) {
	if os.Getenv("BATTLEMAT_BUDGET") == "" {
		t.Skip("set BATTLEMAT_BUDGET=1 to check the binary's size and start-up time")
	}
	binary := buildBinary(t, t.TempDir())

	info, err := os.Stat(binary)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the binary is %.1f MB", float64(info.Size())/(1<<20))
	if info.Size() > maxBinaryBytes {
		t.Errorf("the binary is %d bytes, over the budget of %d: what was added?", info.Size(), maxBinaryBytes)
	}

	// Start-up: the median of many runs of a command that does nothing but
	// start, so that one slow run does not fail the build.
	config := filepath.Join(t.TempDir(), "none.json")
	run := func() time.Duration {
		cmd := exec.Command(binary, "version")
		cmd.Env = []string{"BATTLEMAT_CONFIG=" + config}
		start := time.Now()
		if out, err := cmd.Output(); err != nil || len(out) == 0 {
			t.Fatalf("version failed: %v", err)
		}
		return time.Since(start)
	}
	run() // the first run pays for reading the file
	times := make([]time.Duration, 41)
	for i := range times {
		times[i] = run()
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	median := times[len(times)/2]
	t.Logf("it starts in %s (median of %d; fastest %s)", median, len(times), times[0])
	if median > maxStartup {
		t.Errorf("the binary takes %s to start, over the budget of %s: is something read or contacted at start-up?", median, maxStartup)
	}
}
