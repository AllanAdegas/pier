//go:build agentlab

package server

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"pier/internal/platform/shell"
)

func labSetup(t *testing.T) (int, time.Duration) {
	t.Helper()
	n, err := strconv.Atoi(os.Getenv("SAMPLES"))
	if err != nil || n < 1 || n > 1000 || os.Geteuid() == 0 {
		t.Fatal("invalid lab setup")
	}
	if os.Getenv("PIER_AGENT_INTERVAL_MS") == "250" {
		return n, time.Second / 4
	}
	return n, 5 * time.Second
}

func labLoad(t *testing.T) {
	t.Helper()
	if os.Getenv("LOAD") != "busy" {
		return
	}
	load := exec.CommandContext(t.Context(), "/bin/busybox", "yes")
	if err := load.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = load.Process.Kill(); _ = load.Wait() })
}

// TestAgentLabCurrent measures the commands Pier runs today for the same two
// sections. Process usage includes the shell's children, but not sshd.
func TestAgentLabCurrent(t *testing.T) {
	n, interval := labSetup(t)
	labLoad(t)
	disk := "df -Pk " + shell.Quote("/") + " | tail -n 1"
	var total time.Duration
	latencies := make([]float64, 0, n)
	for range n {
		time.Sleep(interval)
		started := time.Now()
		for _, command := range []string{hostMetricsCommand, disk} {
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", command)
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if command != disk {
				if err := parseHostMetrics(string(out), new(Metrics)); err != nil {
					t.Fatal(err)
				}
			}
			total += cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
		}
		latencies = append(latencies, float64(time.Since(started).Microseconds())/1000)
	}
	slices.Sort(latencies)
	t.Logf("current %s samples=%d cpu_us_per_sample=%.2f latency_p50_ms=%.2f latency_p95_ms=%.2f", os.Getenv("LOAD"), n, float64(total.Microseconds())/float64(n), latencies[n/2], latencies[(95*n-1)/100])
}

// TestAgentLab runs only in the disposable container started by agent/lab.sh.
// Measure the child process separately from this reader and the load generator.
func TestAgentLab(t *testing.T) {
	n, interval := labSetup(t)
	if _, err := os.Lstat(agentSnapshotPath); !os.IsNotExist(err) {
		t.Fatal("expected an empty runtime directory")
	}
	labLoad(t)
	cmd := exec.CommandContext(t.Context(), "/lab/collector")
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	// Linux dynamic process CPU clock (CPUCLOCK_SCHED) accounts for all threads.
	cpuTime := func() int64 {
		var ts unix.Timespec
		if err := unix.ClockGettime((^int32(pid)<<3)|2, &ts); err != nil {
			t.Fatal(err)
		}
		return ts.Nano()
	}
	rss := func() int {
		buf, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", pid))
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(buf)) {
			var kb int
			if _, err := fmt.Sscanf(line, "Rss: %d kB", &kb); err == nil {
				return kb
			}
		}
		t.Fatal("no RSS")
		return 0
	}
	var boot string
	var baseline int64
	var last time.Time
	resident, periods := make([]int, 0, n), make([]float64, 0, n)
	for i := 0; i <= n; i++ {
		time.Sleep(interval - 15*time.Millisecond)
		deadline := time.Now().Add(2 * time.Second)
		for {
			if time.Now().After(deadline) {
				t.Fatalf("missing snapshot %d", i+1)
			}
			raw, err := os.ReadFile(agentSnapshotPath)
			if os.IsNotExist(err) {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			var snap agentSnapshot
			if err := json.Unmarshal(raw, &snap); err != nil {
				t.Fatal(err)
			}
			if snap.Sequence == uint64(i) {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			sample := decodeAgent(raw, "/", time.Now())
			if sample.host == nil || sample.disk == nil || snap.Sequence != uint64(i+1) || !sample.at.After(last) {
				t.Fatalf("invalid or skipped snapshot %d", i+1)
			}
			last = sample.at
			if i == 0 {
				info, err := os.Stat(agentSnapshotPath)
				if err != nil || info.Mode().Perm() != 0640 {
					t.Fatal("wrong permissions")
				}
				boot, baseline = snap.BootID, cpuTime()
			} else {
				if boot != snap.BootID {
					t.Fatal("agent restarted")
				}
				resident = append(resident, rss())
				periods = append(periods, snap.IntervalSeconds*1000)
			}
			break
		}
	}
	ns := cpuTime() - baseline
	slices.Sort(resident)
	slices.Sort(periods)
	t.Logf("%s %s samples=%d cpu_us_per_sample=%.2f rss_kib=%d interval_p50_ms=%.2f interval_p95_ms=%.2f", os.Getenv("LABEL"), os.Getenv("LOAD"), n, float64(ns)/float64(n)/1000, resident[n/2], periods[n/2], periods[(95*n-1)/100])
}
