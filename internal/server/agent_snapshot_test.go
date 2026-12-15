package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
)

const sampleAt = "2026-12-15T12:00:00Z"

func protocolFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../agent/protocol/v1/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAgentContractExamples(t *testing.T) {
	var schema jsonschema.Schema
	if err := json.Unmarshal(protocolFile(t, "metrics.schema"), &schema); err != nil {
		t.Fatal(err)
	}
	contract, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := time.Parse(time.RFC3339, sampleAt)
	for _, name := range []string{"complete", "partial", "invalid"} {
		t.Run(name, func(t *testing.T) {
			raw := protocolFile(t, "examples/"+name)
			var instance any
			if err := json.Unmarshal(raw, &instance); err != nil {
				t.Fatal(err)
			}
			if err := contract.Validate(instance); (err == nil) != (name != "invalid") {
				t.Fatalf("unexpected schema result: %v", err)
			}
			got := decodeAgent(raw, "/data/pier", at)
			if (got.host != nil) != (name != "invalid") || (got.disk != nil) != (name == "complete") {
				t.Fatalf("wrong sections for %s", name)
			}
			if name != "invalid" && !got.at.Equal(at) {
				t.Fatal("lost sample time")
			}
		})
	}
}

func TestAgentRejectsInvalidSnapshots(t *testing.T) {
	raw := string(protocolFile(t, "examples/complete"))
	now, _ := time.Parse(time.RFC3339, sampleAt)
	for _, tc := range []struct{ old, replacement string }{
		{`"version": 1`, `"version": 2`},
		{`"version": 1`, `"version": 1, "version": 1`},
		{`"sequence": 42`, `"sequence": 0`},
		{`"interval_seconds": 5`, `"interval_seconds": 16`},
		{"0123456789abcdef0123456789abcdef", "host"},
		{sampleAt, "2026-12-15T12:00:00+00:00"},
		{sampleAt, "2026-12-15T11:59:44Z"},
		{sampleAt, "2026-12-15T12:00:03Z"},
		{`"cpu_percent": 0`, `"cpu_percent": null`},
		{`"cpu_percent": 0`, `"cpu_percent": 1e500`},
		{`"swap_total_bytes": 0,`, ""},
		{`"swap_used_bytes": 0`, `"swap_used_bytes": 1`},
		{`"memory_available_bytes": 2097152`, `"memory_available_bytes": 9999999`},
		{`"uptime_seconds": 600.5`, `"uptime_seconds": -1`},
		{`"used_bytes": 31457280`, `"used_bytes": 9223372036854775808`},
		{`"available_bytes": 68157440`, `"available_bytes": 104857600`},
		{`"host": {`, `"host": {"error":"unavailable",`},
		{"0.5,", "null,"},
		{"1.5\n", "1.5, 2\n"},
		{"}\n", "}}\n"},
	} {
		mutated := strings.Replace(raw, tc.old, tc.replacement, 1)
		if mutated == raw {
			t.Fatalf("fixture does not contain %q", tc.old)
		}
		if got := decodeAgent([]byte(mutated), "/data/pier", now); got != (agentReading{}) {
			t.Errorf("accepted %q -> %q", tc.old, tc.replacement)
		}
	}
	extended := strings.Replace(raw, "{", `{"future":{"enabled":true},`, 1)
	if got := decodeAgent([]byte(extended), "/new/data", now); got.host == nil || got.disk != nil {
		t.Error("an additive field must work and a different data directory must disable only disk")
	}
}
