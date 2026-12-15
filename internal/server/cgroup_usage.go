package server

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"pier/internal/docker"
	"pier/internal/platform/executor"
	"pier/internal/platform/shell"
)

// Container usage read straight from cgroup v2 and /proc, without asking the
// Docker daemon. `docker stats --no-stream` waits about two seconds and costs
// the daemon CPU for every container on the host; these files are world
// readable, so the SSH user needs neither the docker group nor the socket.
// The values follow the docker CLI on cgroup v2:
//   - CPU% = Δcontainer usage / Δhost CPU time × online CPUs × 100;
//   - memory = memory.current − inactive_file, against memory.max or the host total;
//   - network = the sum of the container's interfaces other than lo.

// errCgroupUsage means at least one counter could not be read; callers fall
// back to docker stats for every container so a page never mixes sources.
var errCgroupUsage = errors.New("cgroup usage unavailable")

var containerIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// cgroupWindow is the pause between the two CPU readings. Host CPU time is
// the sum of user to softirq in /proc/stat (as docker computes it), in 10 ms
// ticks over every CPU: half a second keeps the rounding below one point on
// a two-CPU server.
const cgroupWindow = "0.5"

// One awk process reads every file with getline (no process per container).
// The program only has a BEGIN block, so the IDs in ARGV are never opened.
// Output: "host <cpu1> <cpu2> <online> <memtotal>" then, per ID,
// "<id> <usage1> <usage2> <memory> <inactive> <limit> <rx> <tx>", "-" for a
// value it could not read; or only "missing <id>" when a cgroup is not found:
// that collection goes to docker stats anyway, so it skips the pause.
const cgroupUsageProgram = `
function word(path, name,   line, f, value) {
	value = "-"
	while ((getline line < path) > 0) {
		split(line, f, " ")
		if (f[1] == name) { value = f[2]; break }
	}
	close(path)
	return value
}
function first(path,   line, value) {
	value = "-"
	if ((getline line < path) > 0) value = line
	close(path)
	return value
}
function cgroup(id,   path) {
	path = "/sys/fs/cgroup/docker/" id
	if (first(path "/cpu.stat") != "-") return path
	path = "/sys/fs/cgroup/system.slice/docker-" id ".scope"
	if (first(path "/cpu.stat") != "-") return path
	return ""
}
function hostcpu(   line, f, i, total) {
	total = 0
	if ((getline line < "/proc/stat") > 0) {
		split(line, f, " ")
		for (i = 2; i <= 8; i++) total += f[i]
	}
	close("/proc/stat")
	return total
}
function online(   line, count) {
	count = 0
	while ((getline line < "/proc/stat") > 0) if (line ~ /^cpu[0-9]/) count++
	close("/proc/stat")
	return count
}
function network(pid,   path, line, f, rx, tx, rows) {
	if (pid !~ /^[0-9]+$/) return "- -"
	path = "/proc/" pid "/net/dev"
	rx = 0; tx = 0; rows = 0
	while ((getline line < path) > 0) {
		rows++
		if (rows <= 2) continue
		sub(/^[ \t]+/, "", line)
		split(line, f, /[: \t]+/)
		if (f[1] == "lo") continue
		rx += f[2]; tx += f[10]
	}
	close(path)
	if (rows < 2) return "- -"
	return sprintf("%.0f %.0f", rx, tx)
}
BEGIN {
	for (i = 1; i < ARGC; i++) {
		dir[i] = cgroup(ARGV[i])
		if (dir[i] == "") { print "missing", ARGV[i]; exit }
		before[i] = word(dir[i] "/cpu.stat", "usage_usec")
	}
	cpu1 = hostcpu()
	system("sleep ` + cgroupWindow + `")
	cpu2 = hostcpu()
	print "host", sprintf("%.0f", cpu1), sprintf("%.0f", cpu2), online(), word("/proc/meminfo", "MemTotal:")
	for (i = 1; i < ARGC; i++) {
		print ARGV[i], before[i], word(dir[i] "/cpu.stat", "usage_usec"), first(dir[i] "/memory.current"),
			word(dir[i] "/memory.stat", "inactive_file"), first(dir[i] "/memory.max"),
			network(first(dir[i] "/cgroup.procs"))
	}
}`

// cgroupUsage is the docker-stats-like text of one container.
type cgroupUsage struct {
	CPUPercent, MemoryUsage, MemoryPercent, NetworkIO string
}

// cgroupUsageMarker separates the host-network listing from the counters.
const cgroupUsageMarker = "pier-cgroup-usage"

// readCgroupUsage reads the running containers in one remote command, so a
// remote server costs a single SSH session (the listing that names the
// containers runs before it).
func readCgroupUsage(ctx context.Context, ex executor.Executor, ids []string) (map[string]cgroupUsage, error) {
	for _, id := range ids {
		if !containerIDPattern.MatchString(id) {
			return nil, fmt.Errorf("%w: invalid container id", errCgroupUsage)
		}
	}
	// Docker reports no traffic for containers on the host network, and their
	// /proc net counters are the whole server's.
	hostNetwork := shell.Join("docker", "ps", "-q", "--no-trunc",
		"--filter", "label="+docker.LabelManaged+"=true", "--filter", "network=host")
	counters := shell.Join(append([]string{"awk", cgroupUsageProgram}, ids...)...)
	output, err := ex.Run(ctx, hostNetwork+" && echo "+cgroupUsageMarker+" && "+counters)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errCgroupUsage, err)
	}
	listing, readings, found := strings.Cut(output, cgroupUsageMarker+"\n")
	if !found {
		return nil, fmt.Errorf("%w: no counters", errCgroupUsage)
	}
	onHostNetwork := map[string]bool{}
	for _, id := range strings.Fields(listing) {
		onHostNetwork[id] = true
	}
	return parseCgroupUsage(readings, ids, onHostNetwork)
}

func parseCgroupUsage(output string, ids []string, hostNetwork map[string]bool) (map[string]cgroupUsage, error) {
	rows := make(map[string][]string, len(ids)+1)
	for _, line := range strings.Split(output, "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			rows[fields[0]] = fields[1:]
		}
	}
	host, err := parseHostRow(rows["host"])
	if err != nil {
		return nil, err
	}
	usage := make(map[string]cgroupUsage, len(ids))
	for _, id := range ids {
		row, err := parseContainerRow(rows[id], hostNetwork[id])
		if err != nil {
			return nil, fmt.Errorf("%w: container %.12s: %v", errCgroupUsage, id, err)
		}
		usage[id] = row.format(host)
	}
	return usage, nil
}

type hostCounters struct {
	cpuTicks    uint64 // Δ of the first /proc/stat line, in USER_HZ ticks
	online      uint64
	memoryBytes uint64
}

func parseHostRow(row []string) (hostCounters, error) {
	values, err := parseCounters(row, 4)
	if err != nil || values[1] < values[0] || values[2] == 0 || values[3] == 0 {
		return hostCounters{}, fmt.Errorf("%w: host counters", errCgroupUsage)
	}
	return hostCounters{cpuTicks: values[1] - values[0], online: values[2], memoryBytes: values[3] * 1024}, nil
}

type containerCounters struct {
	usageMicros       uint64
	memory, inactive  uint64
	limit             uint64 // zero means memory.max is "max"
	received, sent    uint64
	sharesHostNetwork bool
}

func parseContainerRow(row []string, sharesHostNetwork bool) (containerCounters, error) {
	if len(row) != 7 {
		return containerCounters{}, errors.New("missing row")
	}
	if row[4] == "max" {
		row[4] = "0"
	}
	if sharesHostNetwork {
		row[5], row[6] = "0", "0"
	}
	values, err := parseCounters(row, 7)
	if err != nil {
		return containerCounters{}, err
	}
	if values[1] < values[0] {
		return containerCounters{}, errors.New("cpu counter went backwards")
	}
	return containerCounters{usageMicros: values[1] - values[0], memory: values[2], inactive: values[3],
		limit: values[4], received: values[5], sent: values[6], sharesHostNetwork: sharesHostNetwork}, nil
}

func parseCounters(row []string, want int) ([]uint64, error) {
	if len(row) != want {
		return nil, errors.New("wrong field count")
	}
	values := make([]uint64, want)
	for i, field := range row {
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("field %d: %q", i, field)
		}
		values[i] = value
	}
	return values, nil
}

// userHZ is the /proc/stat tick rate, fixed at 100 by the Linux ABI (docker
// makes the same assumption).
const userHZ = 100

func (c containerCounters) format(host hostCounters) cgroupUsage {
	cpu := 0.0
	if host.cpuTicks > 0 {
		hostMicros := float64(host.cpuTicks) * (1_000_000 / userHZ)
		cpu = float64(c.usageMicros) / hostMicros * float64(host.online) * 100
	}
	used := c.memory
	if c.inactive < used {
		used -= c.inactive
	}
	limit := c.limit
	if limit == 0 {
		limit = host.memoryBytes
	}
	memoryPercent := 0.0
	if limit > 0 {
		memoryPercent = float64(used) / float64(limit) * 100
	}
	return cgroupUsage{
		CPUPercent:    fmt.Sprintf("%.2f%%", cpu),
		MemoryUsage:   binarySize(float64(used)) + " / " + binarySize(float64(limit)),
		MemoryPercent: fmt.Sprintf("%.2f%%", memoryPercent),
		NetworkIO:     decimalSize(float64(c.received)) + " / " + decimalSize(float64(c.sent)),
	}
}

// binarySize and decimalSize reproduce github.com/docker/go-units BytesSize
// and HumanSizeWithPrecision(size, 3), which docker stats prints, so the
// panel and the history parser read the same text from either source.
func binarySize(size float64) string {
	return scaledSize("%.4g%s", size, 1024, []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB", "ZiB", "YiB"})
}

func decimalSize(size float64) string {
	return scaledSize("%.3g%s", size, 1000, []string{"B", "kB", "MB", "GB", "TB", "PB", "EB", "ZB", "YB"})
}

func scaledSize(format string, size, base float64, units []string) string {
	i := 0
	for size >= base && i < len(units)-1 {
		size /= base
		i++
	}
	return fmt.Sprintf(format, size, units[i])
}
