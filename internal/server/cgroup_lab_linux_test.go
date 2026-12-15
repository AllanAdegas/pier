//go:build cgrouplab

package server

import (
	"os"
	"strings"
	"testing"
	"time"

	"pier/internal/platform/executor"
	"pier/internal/platform/shell"
)

// TestCgroupLab runs the real awk program against the host cgroups of the
// containers in CGROUP_IDS (see tools/cgrouplab.sh) and prints what the
// panel would show, to compare with `docker stats` taken at the same time.
func TestCgroupLab(t *testing.T) {
	ids := strings.Fields(os.Getenv("CGROUP_IDS"))
	if len(ids) == 0 || os.Geteuid() == 0 {
		t.Fatal("invalid lab setup")
	}
	command := shell.Join(append([]string{"awk", cgroupUsageProgram}, ids...)...)
	for round := range 3 {
		started := time.Now()
		output, err := executor.NewLocal().Run(t.Context(), command)
		if err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(started)
		usage, err := parseCgroupUsage(output, ids, map[string]bool{})
		if err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		for _, id := range ids {
			u := usage[id]
			t.Logf("round=%d id=%.12s cpu=%s mem=%s (%s) net=%s elapsed_ms=%d", round, id, u.CPUPercent, u.MemoryUsage,
				u.MemoryPercent, u.NetworkIO, elapsed.Milliseconds())
		}
	}
}
