package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	"pier/internal/platform/executor"
)

var (
	webID = strings.Repeat("a", 64)
	dbID  = strings.Repeat("b", 64)
)

// 200 ticks of host CPU time over 4 CPUs is 2 s of CPU per 0.5 s window.
const cgroupHostRow = "host 1000 1200 4 8000000"

func TestCgroupUsageMatchesDockerStatsText(t *testing.T) {
	output := cgroupHostRow + "\n" +
		webID + " 1000000 1250000 60000000 12288 134217728 2048 1234567\n" +
		dbID + " 5 5 60000000 12288 max 999999 0\n"
	usage, err := parseCgroupUsage(output, []string{webID, dbID}, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	want := cgroupUsage{CPUPercent: "50.00%", MemoryUsage: "57.21MiB / 128MiB", MemoryPercent: "44.69%", NetworkIO: "2.05kB / 1.23MB"}
	if usage[webID] != want {
		t.Fatalf("limited container: %+v", usage[webID])
	}
	// No limit: docker shows the host memory, and go-units' %.3g quirk.
	want = cgroupUsage{CPUPercent: "0.00%", MemoryUsage: "57.21MiB / 7.629GiB", MemoryPercent: "0.73%", NetworkIO: "1e+03kB / 0B"}
	if usage[dbID] != want {
		t.Fatalf("unlimited container: %+v", usage[dbID])
	}
}

func TestCgroupUsageReportsNoTrafficOnTheHostNetwork(t *testing.T) {
	output := cgroupHostRow + "\n" + webID + " 0 0 1 0 max - -\n"
	usage, err := parseCgroupUsage(output, []string{webID}, map[string]bool{webID: true})
	if err != nil || usage[webID].NetworkIO != "0B / 0B" {
		t.Fatalf("host network: %+v %v", usage, err)
	}
}

func TestCgroupUsageRefusesIncompleteCounters(t *testing.T) {
	for name, output := range map[string]string{
		"missing cgroup":   "missing " + webID,
		"unreadable value": cgroupHostRow + "\n" + webID + " 1 2 - 0 max 0 0",
		"no network":       cgroupHostRow + "\n" + webID + " 1 2 3 0 max - -",
		"counter reset":    cgroupHostRow + "\n" + webID + " 9 2 3 0 max 0 0",
		"no host row":      webID + " 1 2 3 0 max 0 0",
		"host clock":       "host 1200 1000 4 8000000\n" + webID + " 1 2 3 0 max 0 0",
	} {
		if _, err := parseCgroupUsage(output, []string{webID}, map[string]bool{}); !errors.Is(err, errCgroupUsage) {
			t.Errorf("%s: want errCgroupUsage, got %v", name, err)
		}
	}
}

func TestCgroupUsageNeverPutsAnUnexpectedIDInTheCommand(t *testing.T) {
	ex := executor.NewFake()
	_, err := readCgroupUsage(context.Background(), ex, []string{webID, "x'; reboot #"})
	if !errors.Is(err, errCgroupUsage) || len(ex.Commands) != 0 {
		t.Fatalf("invalid id must stop before running anything: %v %v", err, ex.Commands)
	}
}

func TestSizesFollowDockerUnits(t *testing.T) {
	for _, c := range []struct {
		got, want string
	}{
		{binarySize(0), "0B"}, {binarySize(1023), "1023B"}, {binarySize(540 * 1024), "540KiB"},
		{binarySize(1 << 30), "1GiB"}, {decimalSize(999), "999B"}, {decimalSize(2048), "2.05kB"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

func managedRow(id, name, state string) string {
	return id + "\t" + name + "\tnginx\t" + state + "\tUp 1h\tapplication\tapp-" + name + "\tdep"
}

func TestContainerUsageReadsCgroupsWithoutDockerStats(t *testing.T) {
	ex := executor.NewFake().
		On("ps -a", managedRow(webID, "web", "running")+"\n"+managedRow(dbID, "old", "exited"), 0).
		On("awk", cgroupUsageMarker+"\n"+cgroupHostRow+"\n"+webID+" 1000000 1250000 60000000 12288 134217728 2048 1234567", 0)
	usage, err := readContainerUsage(context.Background(), ex)
	if err != nil || len(usage) != 2 || usage[0].CPUPercent != "50.00%" || usage[0].NetworkIO != "2.05kB / 1.23MB" {
		t.Fatalf("usage %+v %v", usage, err)
	}
	if usage[1].CPUPercent != "" || ex.Ran("docker stats") {
		t.Fatalf("stopped containers have no usage and docker stats must not run: %v", ex.Commands)
	}
	if len(ex.Commands) != 2 {
		t.Fatalf("the listing and one command for the counters: %v", ex.Commands)
	}
	if awk := ex.Commands[1]; !strings.Contains(awk, webID) || strings.Contains(awk, dbID) || !strings.Contains(awk, "network=host") {
		t.Fatalf("only running containers are read, with the host network listing: %s", awk)
	}
}

func TestContainerUsageFallsBackToStatsOfManagedContainers(t *testing.T) {
	ex := executor.NewFake().
		On("ps -a", managedRow(webID, "web", "running"), 0).
		On("awk", cgroupUsageMarker+"\nmissing "+webID, 0).
		On("docker stats", "web\t1.50%\t10MiB / 1GiB\t0.98%\t1kB / 2kB\nother\t90%\t1GiB / 1GiB\t99%\t0B / 0B", 0)
	usage, err := readContainerUsage(context.Background(), ex)
	if err != nil || usage[0].CPUPercent != "1.50%" || usage[0].NetworkIO != "1kB / 2kB" {
		t.Fatalf("usage %+v %v", usage, err)
	}
	if !strings.HasSuffix(ex.Commands[len(ex.Commands)-1], " web") {
		t.Fatalf("docker stats must name the managed containers: %v", ex.Commands)
	}
}

func TestContainerUsageRetriesStatsForTheWholeHost(t *testing.T) {
	ex := executor.NewFake().
		On("ps -a", managedRow(webID, "web", "running"), 0).
		On("awk", "", 1).
		On("docker stats", "web\t2%\t1MiB / 1GiB\t0.1%\t0B / 0B", 0).
		On("NetIO}}' web", "Error: No such container: web", 1)
	usage, err := readContainerUsage(context.Background(), ex)
	if err != nil || usage[0].CPUPercent != "2%" {
		t.Fatalf("a container that stopped after the listing must not hide the others: %+v %v", usage, err)
	}
}

func TestContainerUsageSkipsStatsWithoutRunningContainers(t *testing.T) {
	ex := executor.NewFake().On("ps -a", managedRow(webID, "web", "exited"), 0)
	usage, err := readContainerUsage(context.Background(), ex)
	if err != nil || len(usage) != 1 || len(ex.Commands) != 1 {
		t.Fatalf("only the listing should run: %+v %v %v", usage, err, ex.Commands)
	}
}

func TestCgroupUsageListsTheHostNetworkInTheSameCommand(t *testing.T) {
	ex := executor.NewFake().On("awk", webID+"\n"+cgroupUsageMarker+"\n"+cgroupHostRow+"\n"+webID+" 0 0 1 0 max 5 5", 0)
	usage, err := readCgroupUsage(context.Background(), ex, []string{webID})
	if err != nil || usage[webID].NetworkIO != "0B / 0B" || len(ex.Commands) != 1 {
		t.Fatalf("host network: %+v %v %v", usage, err, ex.Commands)
	}
}

func TestCgroupUsageNeedsTheHostNetworkListing(t *testing.T) {
	for name, output := range map[string]string{
		"listing failed":  "",
		"no counters":     webID,
		"marker mid-line": "x " + cgroupUsageMarker + " " + cgroupHostRow,
	} {
		code := 0
		if name == "listing failed" {
			code = 1
		}
		ex := executor.NewFake().On("awk", output, code)
		if _, err := readCgroupUsage(context.Background(), ex, []string{webID}); !errors.Is(err, errCgroupUsage) {
			t.Errorf("%s: want errCgroupUsage, got %v", name, err)
		}
	}
}
