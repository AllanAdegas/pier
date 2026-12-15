package main

import (
	"bufio"
	"math"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type host struct {
	CPU       float64    `json:"cpu_percent"`
	Total     int64      `json:"memory_total_bytes"`
	Available int64      `json:"memory_available_bytes"`
	SwapTotal int64      `json:"swap_total_bytes"`
	SwapUsed  int64      `json:"swap_used_bytes"`
	Uptime    float64    `json:"uptime_seconds"`
	Load      [3]float64 `json:"load_average"`
}

type disk struct {
	Hash      string `json:"data_dir_sha256"`
	Total     int64  `json:"total_bytes"`
	Used      int64  `json:"used_bytes"`
	Available int64  `json:"available_bytes"`
}

type cpu [8]uint64

func readCPU(path string) *cpu {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	// The aggregate line is enough. Guest counters are part of user/nice.
	line, err := bufio.NewReaderSize(f, 1024).ReadString('\n')
	if err != nil {
		return nil
	}
	fields := strings.Fields(line)
	var c cpu
	if len(fields) < len(c)+1 || fields[0] != "cpu" {
		return nil
	}
	for i := range c {
		c[i], err = strconv.ParseUint(fields[i+1], 10, 64)
		if err != nil {
			return nil
		}
	}
	return &c
}

func cpuPercent(before, after *cpu) (float64, bool) {
	if before == nil || after == nil {
		return 0, false
	}
	var total, busy uint64
	for i, start := range before {
		if after[i] < start {
			return 0, false
		}
		delta := after[i] - start
		if delta > math.MaxUint64-total {
			return 0, false
		}
		total += delta
		if i != 3 && i != 4 {
			busy += delta
		}
	}
	if total == 0 {
		return 0, false
	}
	return math.Round(float64(busy)*1000/float64(total)) / 10, true
}

func (h *host) memory(text string) bool {
	var seen int
	for line := range strings.Lines(text) {
		name, rest, _ := strings.Cut(line, ":")
		var target *int64
		switch name {
		case "MemTotal":
			target = &h.Total
			seen |= 1
		case "MemAvailable":
			target = &h.Available
			seen |= 2
		case "SwapTotal":
			target = &h.SwapTotal
			seen |= 4
		case "SwapFree":
			target = &h.SwapUsed
			seen |= 8
		default:
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) != 2 || fields[1] != "kB" {
			return false
		}
		n, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || n < 0 || n > math.MaxInt64/1024 {
			return false
		}
		*target = n * 1024
	}
	h.SwapUsed = h.SwapTotal - h.SwapUsed
	return seen == 15 && h.Total > 0 && h.Available <= h.Total && h.SwapUsed >= 0
}

func readings(path string, out []float64) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for field := range strings.FieldsSeq(string(raw)) {
		n, err := strconv.ParseFloat(field, 64)
		if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return false
		}
		out[0] = n
		out = out[1:]
		if len(out) == 0 {
			return true
		}
	}
	return false
}

func readHost(proc string, before, after *cpu) *host {
	pct, ok := cpuPercent(before, after)
	if !ok {
		return nil
	}
	h := &host{CPU: pct}
	memory, err := os.ReadFile(proc + "/meminfo")
	var uptime [1]float64
	if err != nil || !h.memory(string(memory)) || !readings(proc+"/uptime", uptime[:]) || !readings(proc+"/loadavg", h.Load[:]) {
		return nil
	}
	h.Uptime = uptime[0]
	return h
}

func diskCounts(hash string, size int64, blocks, free, available uint64) *disk {
	if size <= 0 || blocks == 0 || blocks > uint64(math.MaxInt64/size) || free > blocks || available > free {
		return nil
	}
	return &disk{hash, int64(blocks) * size, int64(blocks-free) * size, int64(available) * size}
}

func readDisk(dir, hash string) *disk {
	var fs unix.Statfs_t
	if unix.Statfs(dir, &fs) != nil {
		return nil
	}
	size := int64(fs.Frsize)
	if size == 0 {
		size = int64(fs.Bsize)
	}
	return diskCounts(hash, size, fs.Blocks, fs.Bfree, fs.Bavail)
}
