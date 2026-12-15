package config

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// AgentMode selects a source for host and disk readings on an SSH server.
type AgentMode string

const (
	AgentOff    AgentMode = "off"
	AgentShadow AgentMode = "shadow"
	AgentPrefer AgentMode = "prefer"
)

var agentServerID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

func loadMetricsAgents() (map[string]AgentMode, error) {
	switch os.Getenv("PIER_METRICS_AGENT") {
	case "", "0":
		return nil, nil // The global switch also overrides an invalid pilot list.
	case "1":
	default:
		return nil, fmt.Errorf("PIER_METRICS_AGENT must be 0 or 1")
	}
	raw := strings.TrimSpace(os.Getenv("PIER_METRICS_AGENT_SERVERS"))
	if raw == "" {
		return nil, nil
	}
	modes := make(map[string]AgentMode)
	for i, entry := range strings.Split(raw, ",") {
		key, value, _ := strings.Cut(entry, "=")
		id, mode := strings.TrimSpace(key), AgentMode(strings.TrimSpace(value))
		if !agentServerID.MatchString(id) || (mode != AgentOff && mode != AgentShadow && mode != AgentPrefer) {
			return nil, fmt.Errorf("PIER_METRICS_AGENT_SERVERS entry %d must be server_id=off, server_id=shadow or server_id=prefer", i+1)
		}
		if _, found := modes[id]; found {
			return nil, fmt.Errorf("PIER_METRICS_AGENT_SERVERS entry %d repeats a server", i+1)
		}
		modes[id] = mode
	}
	return modes, nil
}
