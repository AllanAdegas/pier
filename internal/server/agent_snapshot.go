package server

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"pier/internal/platform/executor"
)

const (
	agentSnapshotPath = "/run/pier-agent/metrics-v1.json"
	agentMaxBytes     = 1 << 20
	agentReadTimeout  = time.Second
	agentMaxAge       = 15 * time.Second
	agentClockSkew    = 2 * time.Second
)

// The wire types follow agent/protocol/v1. Pointers distinguish a measured
// zero (including disabled swap) from missing or null counters.
type agentSnapshot struct {
	Version         int     `json:"version"`
	BootID          string  `json:"boot_id"`
	Sequence        uint64  `json:"sequence"`
	CollectedAt     string  `json:"collected_at"`
	IntervalSeconds float64 `json:"interval_seconds"`
	Capabilities    struct {
		Host *agentSection[agentHost] `json:"host"`
		Disk *agentSection[agentDisk] `json:"disk"`
	} `json:"capabilities"`
}

type agentSection[T any] struct {
	Data  *T     `json:"data"`
	Error string `json:"error"`
}

func (s *agentSection[T]) valid() bool {
	return s == nil || (s.Data != nil && s.Error == "") || (s.Data == nil && s.Error == "unavailable")
}

type agentHost struct {
	CPU       *float64   `json:"cpu_percent"`
	Total     *int64     `json:"memory_total_bytes"`
	Available *int64     `json:"memory_available_bytes"`
	SwapTotal *int64     `json:"swap_total_bytes"`
	SwapUsed  *int64     `json:"swap_used_bytes"`
	Uptime    *float64   `json:"uptime_seconds"`
	Load      []*float64 `json:"load_average"`
}

type agentDisk struct {
	DataDirHash string `json:"data_dir_sha256"`
	Total       *int64 `json:"total_bytes"`
	Used        *int64 `json:"used_bytes"`
	Available   *int64 `json:"available_bytes"`
}

type agentReading struct {
	at   time.Time
	host *agentHost
	disk *agentDisk
}

var bootIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func readAgent(ctx context.Context, ex executor.Executor, dir string) agentReading {
	ctx, cancel := context.WithTimeout(ctx, agentReadTimeout)
	defer cancel()
	f, err := ex.ReadFile(ctx, agentSnapshotPath)
	if err != nil {
		return agentReading{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, agentMaxBytes+1))
	if err != nil || len(raw) > agentMaxBytes || ctx.Err() != nil {
		return agentReading{}
	}
	return decodeAgent(raw, dir, time.Now())
}

// A bad envelope invalidates the snapshot. Unavailable sections fall back
// independently. Never include the remote payload or its errors in logs.
func decodeAgent(raw []byte, dir string, now time.Time) agentReading {
	var snap agentSnapshot
	if json.Unmarshal(raw, &snap) != nil || snap.Version != 1 || !bootIDPattern.MatchString(snap.BootID) ||
		snap.Sequence == 0 || snap.IntervalSeconds <= 0 || snap.IntervalSeconds > agentMaxAge.Seconds() {
		return agentReading{}
	}
	at, err := time.Parse(time.RFC3339Nano, snap.CollectedAt)
	if err != nil || !strings.HasSuffix(snap.CollectedAt, "Z") || now.Sub(at) > agentMaxAge || at.Sub(now) > agentClockSkew {
		return agentReading{}
	}
	host, disk := snap.Capabilities.Host, snap.Capabilities.Disk
	if !host.valid() || !disk.valid() {
		return agentReading{}
	}
	var result agentReading
	if host != nil && host.Data != nil {
		h := host.Data
		if h.CPU == nil || *h.CPU < 0 || *h.CPU > 100 || h.Uptime == nil || *h.Uptime < 0 ||
			h.Total == nil || *h.Total <= 0 || !withinCapacity(h.Available, *h.Total) ||
			h.SwapTotal == nil || !withinCapacity(h.SwapUsed, *h.SwapTotal) || len(h.Load) != 3 {
			return agentReading{}
		}
		for _, load := range h.Load {
			if load == nil || *load < 0 {
				return agentReading{}
			}
		}
		result.host = h
	}
	if disk != nil && disk.Data != nil {
		d := disk.Data
		if d.Total == nil || *d.Total <= 0 || !withinCapacity(d.Used, *d.Total) || !withinCapacity(d.Available, *d.Total-*d.Used) {
			return agentReading{}
		}
		// Reject readings for another filesystem after a data directory change.
		if d.DataDirHash == fmt.Sprintf("%x", sha256.Sum256([]byte(dir))) {
			result.disk = d
		}
	}
	if result.host != nil || result.disk != nil {
		result.at = at
	}
	return result
}

func withinCapacity(value *int64, total int64) bool {
	return value != nil && *value >= 0 && *value <= total
}

func (h *agentHost) apply(m *Metrics) {
	used := *h.Total - *h.Available
	m.CPUPercent, m.UptimeSeconds = h.CPU, h.Uptime
	m.MemoryTotalBytes, m.MemoryUsedBytes, m.MemoryAvailableBytes = *h.Total, &used, h.Available
	m.SwapTotalBytes, m.SwapUsedBytes = h.SwapTotal, h.SwapUsed
	m.LoadAverage = []float64{*h.Load[0], *h.Load[1], *h.Load[2]}
}
