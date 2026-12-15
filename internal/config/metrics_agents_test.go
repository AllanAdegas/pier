package config

import (
	"maps"
	"testing"
)

func TestMetricsAgentConfiguration(t *testing.T) {
	t.Setenv("PIER_METRICS_AGENT_SERVERS", "invalid")
	for _, disabled := range []string{"", "0"} {
		t.Setenv("PIER_METRICS_AGENT", disabled)
		if cfg, err := Load(); err != nil || len(cfg.MetricsAgents) != 0 {
			t.Fatalf("disabled pilot: %v %v", cfg.MetricsAgents, err)
		}
	}
	t.Setenv("PIER_METRICS_AGENT", "true")
	if _, err := Load(); err == nil {
		t.Fatal("accepted invalid global switch")
	}
	t.Setenv("PIER_METRICS_AGENT", "1")
	for _, bad := range []string{"a", "a=other", "*=prefer", "=shadow", "a=off,a=prefer", "a=prefer,"} {
		t.Setenv("PIER_METRICS_AGENT_SERVERS", bad)
		if _, err := Load(); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	t.Setenv("PIER_METRICS_AGENT_SERVERS", "one=off, two=shadow,three = prefer")
	cfg, err := Load()
	if err != nil || !maps.Equal(cfg.MetricsAgents, map[string]AgentMode{"one": AgentOff, "two": AgentShadow, "three": AgentPrefer}) {
		t.Fatalf("pilot: %v %v", cfg.MetricsAgents, err)
	}
}
