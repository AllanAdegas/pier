package main

import (
	"encoding/json/v2"
	"math"
	"os"
	"strings"
	"testing"
)

const fixture = "../../agent/protocol/v1/fixtures/proc"

func TestSharedLinuxFixture(t *testing.T) {
	h := readHost(fixture, readCPU(fixture+"/stat.previous"), readCPU(fixture+"/stat"))
	if h == nil || h.CPU != 50 || h.Total-h.Available != 614400 || h.SwapUsed != 51200 ||
		h.Load != [3]float64{0.25, 0.5, 0.75} || h.Uptime != 7200.5 {
		t.Fatalf("unexpected Linux counters: %+v", h)
	}
	if readHost(fixture, nil, &cpu{}) != nil {
		t.Fatal("invented missing CPU")
	}
}

func TestInvalidAndZeroCounters(t *testing.T) {
	for _, tc := range []struct{ before, after cpu }{
		{cpu{1}, cpu{}}, {cpu{}, cpu{}}, {cpu{}, cpu{math.MaxUint64, 1}},
	} {
		if _, ok := cpuPercent(&tc.before, &tc.after); ok {
			t.Fatal("invalid CPU delta")
		}
	}
	if n, ok := cpuPercent(&cpu{}, &cpu{0, 0, 0, 1}); !ok || n != 0 {
		t.Fatal("idle CPU should be zero")
	}
	raw, err := os.ReadFile(fixture + "/meminfo")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"1001", "-1", "9223372036854775807"} {
		if new(host).memory(strings.Replace(string(raw), "400", bad, 1)) {
			t.Fatal("invalid available memory", bad)
		}
	}
	var h host
	if !h.memory(strings.NewReplacer("200 kB", "0 kB", "150 kB", "0 kB").Replace(string(raw))) || h.SwapUsed != 0 {
		t.Fatal("disabled swap should be zero")
	}
	d := diskCounts("hash", 1024, 1000, 400, 350)
	if d == nil || d.Used != 614400 || d.Available != 358400 ||
		diskCounts("", 1024, 1, 2, 0) != nil || diskCounts("", 1024, math.MaxUint64, 1, 0) != nil {
		t.Fatal("invalid disk counters")
	}
}

func TestPublicationReplacesAnEntireSnapshot(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := publish(root, []byte("first")); err != nil {
		t.Fatal(err)
	}
	first, err := root.Stat(snapshotName)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result[disk](nil))
	if err != nil || string(data) != `{"error":"unavailable"}` {
		t.Fatalf("missing section: %s %v", data, err)
	}
	if err := publish(root, data); err != nil {
		t.Fatal(err)
	}
	next, err := root.Stat(snapshotName)
	if err != nil || os.SameFile(first, next) || next.Mode().Perm() != 0640 {
		t.Fatal("expected private replacement", err)
	}
	if err := root.WriteFile(tempName, []byte("busy"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publish(root, []byte("third")); err == nil {
		t.Fatal("reused existing temporary file")
	}
	got, err := root.ReadFile(snapshotName)
	if err != nil || string(got) != string(data) {
		t.Fatal("previous snapshot changed after failed publication")
	}
}
