package server

import (
	"context"
	"fmt"
	"strings"

	"pier/internal/docker"
	"pier/internal/platform/executor"
	"pier/internal/platform/shell"
)

// readContainerUsage lists the managed containers and the usage of the
// running ones. Usage comes from cgroup v2 when every counter is readable,
// else from `docker stats`, never a mix of both in one collection.
func readContainerUsage(ctx context.Context, ex executor.Executor) ([]ContainerUsage, error) {
	managed, err := docker.ListManaged(ctx, ex)
	if err != nil {
		return nil, err
	}
	running := runningContainers(managed)
	stats := map[string]cgroupUsage{}
	if len(running) > 0 {
		if stats, err = readRunningUsage(ctx, ex, running); err != nil {
			return nil, err
		}
	}
	usage := make([]ContainerUsage, 0, len(managed))
	for _, container := range managed {
		item := ContainerUsage{Name: container.Name, ResourceType: container.Type, ResourceID: container.ResourceID,
			State: container.State, Status: container.Status}
		if values, ok := stats[container.ID]; ok && container.State == "running" {
			item.CPUPercent, item.MemoryUsage, item.MemoryPercent = values.CPUPercent, values.MemoryUsage, values.MemoryPercent
			item.NetworkIO = values.NetworkIO
		}
		usage = append(usage, item)
	}
	return usage, nil
}

func runningContainers(managed []docker.Container) []docker.Container {
	running := make([]docker.Container, 0, len(managed))
	for _, container := range managed {
		if container.State == "running" {
			running = append(running, container)
		}
	}
	return running
}

// readRunningUsage returns the usage of the running containers by ID.
func readRunningUsage(ctx context.Context, ex executor.Executor, running []docker.Container) (map[string]cgroupUsage, error) {
	ids := make([]string, len(running))
	for i, container := range running {
		ids[i] = container.ID
	}
	if usage, err := readCgroupUsage(ctx, ex, ids); err == nil {
		return usage, nil
	}
	return readDockerStats(ctx, ex, running)
}

// hostNetworkContainers returns the managed containers on the host network.
func hostNetworkContainers(ctx context.Context, ex executor.Executor) (map[string]bool, error) {
	output, err := ex.Run(ctx, shell.Join("docker", "ps", "-q", "--no-trunc",
		"--filter", "label="+docker.LabelManaged+"=true", "--filter", "network=host"))
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, id := range strings.Fields(output) {
		ids[id] = true
	}
	return ids, nil
}

var dockerStatsFormat = docker.FormatColumns("{{.Name}}", "{{.CPUPerc}}", "{{.MemUsage}}", "{{.MemPerc}}", "{{.NetIO}}")

// readDockerStats asks the daemon only for the managed containers: stats for
// the whole host cost the daemon CPU for containers Pier does not show. A
// container that stopped since the listing fails the filtered call, so the
// unfiltered one is the last resort.
func readDockerStats(ctx context.Context, ex executor.Executor, running []docker.Container) (map[string]cgroupUsage, error) {
	names := make([]string, len(running))
	byName := make(map[string]string, len(running))
	for i, container := range running {
		names[i] = container.Name
		byName[container.Name] = container.ID
	}
	args := append([]string{"docker", "stats", "--no-stream", "--format", dockerStatsFormat}, names...)
	output, err := ex.Run(ctx, shell.Join(args...))
	if err != nil {
		output, err = ex.Run(ctx, shell.Join("docker", "stats", "--no-stream", "--format", dockerStatsFormat))
	}
	if err != nil {
		return nil, fmt.Errorf("docker stats: %w", err)
	}
	usage := make(map[string]cgroupUsage, len(running))
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Split(line, "\t")
		id, managed := byName[fields[0]]
		if len(fields) < 4 || !managed {
			continue
		}
		values := cgroupUsage{CPUPercent: fields[1], MemoryUsage: fields[2], MemoryPercent: fields[3]}
		if len(fields) > 4 {
			values.NetworkIO = fields[4]
		}
		usage[id] = values
	}
	return usage, nil
}
