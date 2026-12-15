package server

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"pier/internal/config"
	"pier/internal/platform/executor"
)

type pilotServer struct {
	*executor.Fake
	kind  Kind
	reads atomic.Int32
	stall bool
}

func (p *pilotServer) Executor(_ context.Context, id string) (executor.Executor, Server, error) {
	return p, Server{ID: id, Kind: p.kind, DataDir: "/data/pier"}, nil
}

func (p *pilotServer) Forget(string) {}

func (p *pilotServer) ReadFile(ctx context.Context, path string) (io.ReadCloser, error) {
	p.reads.Add(1)
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > time.Second || path != agentSnapshotPath {
		panic("unexpected snapshot path or missing read deadline")
	}
	if p.stall {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return p.Fake.ReadFile(ctx, path)
}

func pilotFixture(t *testing.T, mode config.AgentMode) (*Service, *pilotServer, *bytes.Buffer) {
	t.Helper()
	fake := executor.NewFake().
		On("info", "Linux\tx86_64\t4\t8000\t1\t15\t1\t0\t0", 0).
		On("/proc/stat", hostFixture, 0).
		On("df -Pk", "disk 1000 600 350 64% /data", 0).
		On("ps", "id1\tweb\tnginx\trunning\tUp 1h\tapp\tapp1\tid", 0).
		On("stats", "web\t12.5%\t100MiB / 1GiB\t9.7%", 0)
	target := &pilotServer{Fake: fake, kind: KindSSH}
	s := NewService(nil, nil, nil)
	s.connector = target
	var logs bytes.Buffer
	s.SetMetricsAgents(map[string]config.AgentMode{"pilot": mode}, slog.New(slog.NewTextHandler(&logs, nil)))
	return s, target, &logs
}

func snapshotAt(t *testing.T, name string, at time.Time) []byte {
	t.Helper()
	return bytes.Replace(protocolFile(t, "examples/"+name), []byte(sampleAt), []byte(at.UTC().Format(time.RFC3339Nano)), 1)
}

func TestMetricsSourceIsSharedAndOptIn(t *testing.T) {
	for _, tc := range []struct {
		name, id, snapshot      string
		mode                    config.AgentMode
		local, useHost, useDisk bool
		reads                   int32
	}{
		{"off", "pilot", "complete", config.AgentOff, false, false, false, 0},
		{"unlisted", "other", "complete", config.AgentPrefer, false, false, false, 0},
		{"local", "pilot", "complete", config.AgentPrefer, true, false, false, 0},
		{"shadow", "pilot", "complete", config.AgentShadow, false, false, false, 1},
		{"prefer", "pilot", "complete", config.AgentPrefer, false, true, true, 1},
		{"partial", "pilot", "partial", config.AgentPrefer, false, true, false, 1},
		{"invalid", "pilot", "invalid", config.AgentPrefer, false, false, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, remote, logs := pilotFixture(t, tc.mode)
			if tc.local {
				remote.kind = KindLocal
			}
			at := time.Now().UTC().Add(-time.Second)
			remote.Files[agentSnapshotPath] = snapshotAt(t, tc.snapshot, at)
			m, err := s.Metrics(t.Context(), tc.id)
			if err != nil || m.HostError != "" || m.DiskError != "" || m.CPUPercent == nil || m.MemoryUsedBytes == nil || m.DiskAvailableBytes == nil {
				t.Fatalf("incomplete metrics: %+v %v", m, err)
			}
			if len(m.Containers) != 1 || m.Containers[0].CPUPercent != "12.5%" || m.Images != 15 {
				t.Fatal("lost Docker inventory")
			}
			if remote.Ran("/proc/stat") == tc.useHost || remote.Ran("df -Pk") == tc.useDisk {
				t.Fatalf("unexpected commands %v", remote.Commands)
			}
			if tc.useHost {
				if !m.CollectedAt.Equal(at) || *m.CPUPercent != 0 || *m.MemoryUsedBytes != 6291456 || m.SwapUsedBytes == nil || *m.SwapUsedBytes != 0 || *m.UptimeSeconds != 600.5 || len(m.LoadAverage) != 3 {
					t.Fatalf("bad agent values: %+v", m)
				}
			} else if *m.CPUPercent != 50 || *m.MemoryUsedBytes != 614400 || m.CollectedAt.Equal(at) {
				t.Fatal("unexpected agent host values")
			}
			if tc.useDisk && *m.DiskAvailableBytes != 68157440 || !tc.useDisk && *m.DiskAvailableBytes != 358400 {
				t.Fatal("wrong disk source")
			}
			calls := len(remote.Commands)
			again, err := s.Metrics(t.Context(), tc.id)
			if err != nil || !again.CollectedAt.Equal(m.CollectedAt) || remote.reads.Load() != tc.reads || len(remote.Commands) != calls {
				t.Fatal("sources must share a single cached result")
			}
			if tc.mode == config.AgentShadow {
				if !strings.Contains(logs.String(), "cpu_points=50") || strings.Contains(logs.String(), "0123456789abcdef") {
					t.Fatalf("wrong shadow log: %s", logs)
				}
			} else if logs.Len() > 0 {
				t.Fatalf("unexpected log: %s", logs)
			}
		})
	}
}

func TestMetricsFallbackPreservesErrors(t *testing.T) {
	for _, test := range []string{"missing", "stale", "oversized", "truncated"} {
		t.Run(test, func(t *testing.T) {
			s, remote, logs := pilotFixture(t, config.AgentPrefer)
			raw := snapshotAt(t, "complete", time.Now())
			switch test {
			case "stale":
				remote.Files[agentSnapshotPath] = snapshotAt(t, "complete", time.Now().Add(-time.Minute))
			case "oversized":
				remote.Files[agentSnapshotPath] = append(raw, bytes.Repeat([]byte(" "), agentMaxBytes)...)
			case "truncated":
				remote.Files[agentSnapshotPath] = raw[:len(raw)-3]
			}
			remote.On("/proc/stat", "", 1).On("df -Pk", "", 1)
			m, err := s.Metrics(t.Context(), "pilot")
			if err != nil || m.HostError == "" || m.DiskError == "" || m.CPUPercent != nil || m.DiskAvailableBytes != nil || logs.Len() > 0 {
				t.Fatalf("missing data must stay unavailable: %+v %v", m, err)
			}
			if len(remote.Commands) != 5 || remote.reads.Load() != 1 {
				t.Fatalf("expected one fallback: %v", remote.Commands)
			}
		})
	}
}

func TestAgentCannotMaskDockerFailure(t *testing.T) {
	s, remote, _ := pilotFixture(t, config.AgentPrefer)
	remote.Files[agentSnapshotPath] = snapshotAt(t, "complete", time.Now())
	remote.On("stats", "", 1)
	if _, err := s.Metrics(t.Context(), "pilot"); err == nil {
		t.Fatal("Docker failure reported as success")
	}
}

func TestConcurrentMetricsShareOneTimedOutAgentRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, remote, _ := pilotFixture(t, config.AgentPrefer)
		remote.stall = true
		start := time.Now()
		var callers sync.WaitGroup
		for range 8 {
			callers.Go(func() {
				m, err := s.Metrics(t.Context(), "pilot")
				if err != nil || m.CPUPercent == nil || *m.CPUPercent != 50 || m.DiskUsedBytes != 614400 {
					t.Errorf("expected the built-in collector after timeout: %+v %v", m, err)
				}
			})
		}
		callers.Wait()
		if remote.reads.Load() != 1 || len(remote.Commands) != 5 || time.Since(start) != time.Second {
			t.Fatalf("reads=%d, commands=%d, elapsed=%v", remote.reads.Load(), len(remote.Commands), time.Since(start))
		}
	})
}

func TestShadowSkipsDifferentTimeWindows(t *testing.T) {
	s, remote, logs := pilotFixture(t, config.AgentShadow)
	remote.Files[agentSnapshotPath] = snapshotAt(t, "complete", time.Now().Add(-10*time.Second))
	if _, err := s.Metrics(t.Context(), "pilot"); err != nil || logs.Len() != 0 {
		t.Fatalf("shadow compared different windows: %s %v", logs, err)
	}
}
