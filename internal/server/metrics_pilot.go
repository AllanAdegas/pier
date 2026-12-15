package server

import (
	"context"
	"log/slog"
	"maps"
	"math"
	"time"

	"pier/internal/config"
	"pier/internal/platform/apperr"
	"pier/internal/platform/executor"
	"pier/internal/platform/i18n"
)

type metricsPilot struct {
	modes  map[string]config.AgentMode
	logger *slog.Logger
}

// SetMetricsAgents configures the optional SSH pilot once, before serving.
func (s *Service) SetMetricsAgents(modes map[string]config.AgentMode, logger *slog.Logger) {
	s.agents = metricsPilot{modes: maps.Clone(modes), logger: logger}
}

// collect runs inside Service.Metrics' shared load. Docker remains authoritative
// for container identity, usage and inventory regardless of the host source.
func (p metricsPilot) collect(ctx context.Context, ex executor.Executor, target Server) (Metrics, error) {
	mode := config.AgentOff
	if target.Kind == KindSSH {
		mode = p.modes[target.ID]
	}
	m, err := readDockerInfo(ctx, ex)
	if err != nil {
		return Metrics{}, apperr.Unavailable("Não foi possível consultar o servidor: %s", describeFailure(err))
	}
	started := time.Now().UTC()
	if mode != config.AgentPrefer {
		collectHostAndDisk(ctx, ex, target.DataDir, agentReading{}, &m)
	}
	m.Containers, err = readContainerUsage(ctx, ex)
	m.CollectedAt = time.Now().UTC()
	if err != nil {
		return m, err
	}
	switch mode {
	case config.AgentShadow:
		p.compare(ctx, m, readAgent(ctx, ex, target.DataDir), started)
	case config.AgentPrefer:
		// Read after docker stats so the file is still fresh when served.
		reading := readAgent(ctx, ex, target.DataDir)
		collectHostAndDisk(ctx, ex, target.DataDir, reading, &m)
		m.CollectedAt = started
		if !reading.at.IsZero() && reading.at.Before(started) {
			m.CollectedAt = reading.at
		}
	}
	return m, nil
}

func collectHostAndDisk(ctx context.Context, ex executor.Executor, dir string, reading agentReading, m *Metrics) {
	if reading.host != nil {
		reading.host.apply(m)
	} else if err := readHostMetrics(ctx, ex, m); err != nil {
		m.HostError = i18n.Instance().Sprintf("Métricas do host indisponíveis ou incompletas. A coleta requer /proc do Linux acessível no servidor.")
	}
	if d := reading.disk; d != nil {
		m.DiskTotalBytes, m.DiskUsedBytes, m.DiskAvailableBytes = *d.Total, *d.Used, d.Available
	} else if err := readDiskUsage(ctx, ex, dir, m); err != nil {
		m.DiskError = i18n.Instance().Sprintf("Não foi possível consultar o espaço do diretório de dados.")
	}
}

// Shadow never publishes a second sample. Only compare nearby measurements
// and report absolute differences, without identifiers or payloads.
func (p metricsPilot) compare(ctx context.Context, m Metrics, reading agentReading, started time.Time) {
	if p.logger == nil || reading.at.IsZero() || started.Sub(reading.at).Abs() > metricsTTL {
		return
	}
	var deltas []slog.Attr
	if h := reading.host; h != nil {
		if m.CPUPercent != nil {
			deltas = append(deltas, slog.Float64("cpu_points", math.Abs(*m.CPUPercent-*h.CPU)))
		}
		if m.MemoryUsedBytes != nil {
			deltas = append(deltas, slog.Int64("memory_bytes", byteDelta(*m.MemoryUsedBytes, *h.Total-*h.Available)))
		}
	}
	if d := reading.disk; d != nil && m.DiskError == "" {
		deltas = append(deltas, slog.Int64("disk_bytes", byteDelta(m.DiskUsedBytes, *d.Used)))
	}
	if len(deltas) > 0 {
		p.logger.LogAttrs(ctx, slog.LevelInfo, "metrics: shadow differences", deltas...)
	}
}

func byteDelta(a, b int64) int64 {
	return max(a, b) - min(a, b)
}
