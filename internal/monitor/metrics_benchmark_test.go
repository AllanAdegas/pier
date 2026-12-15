package monitor

import (
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"pier/internal/server"
)

// BenchmarkRecordRound measures aggregation and persistence after collection.
// Each iteration writes a new minute to a migrated, file-backed SQLite database.
func BenchmarkRecordRound(b *testing.B) {
	for _, tc := range []struct{ apps, hosts int }{{10, 1}, {100, 1}, {100, 2}, {1000, 1}} {
		b.Run(fmt.Sprintf("apps=%d/hosts=%d", tc.apps, tc.hosts), func(b *testing.B) {
			s := &Sampler{Store: testHistory(b), Logger: slog.Default()}
			results := roundFixture(b, s.Store, tc.apps, tc.hosts)
			at := bucketStart
			latencies := make([]time.Duration, b.N)
			b.ReportAllocs()
			b.ResetTimer()
			for i := range latencies {
				at = at.Add(time.Minute)
				start := time.Now()
				s.recordRound(b.Context(), at, results)
				latencies[i] = time.Since(start)
			}
			b.StopTimer()
			slices.Sort(latencies)
			b.ReportMetric(float64(latencies[(b.N-1)/2]), "p50-ns/op")
			b.ReportMetric(float64(latencies[(95*b.N-1)/100]), "p95-ns/op")
			// Check the output outside the timed region so a skipped write cannot win.
			want := b.N * (tc.hosts + tc.apps*(tc.hosts+1))
			var n int
			if err := s.Store.DB.QueryRow("SELECT COUNT(*) FROM metric_points_raw").Scan(&n); err != nil || n != want {
				b.Fatalf("stored %d points, want %d: %v", n, want, err)
			}
		})
	}
}

func roundFixture(t testing.TB, store *HistoryStore, apps, hosts int) map[string]server.Metrics {
	t.Helper()
	tx, err := store.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO projects(id,name,created_at) VALUES('p','p','x')")
	exec("INSERT INTO environments(id,project_id,name,created_at) VALUES('e','p','e','x')")
	containers := make([]server.ContainerUsage, apps)
	for i := range containers {
		id := fmt.Sprintf("app%d", i)
		containers[i] = server.ContainerUsage{ResourceType: "application", ResourceID: id, State: "running",
			CPUPercent: "1.50%", MemoryUsage: "10MiB / 1GiB"}
	}
	results := make(map[string]server.Metrics, hosts)
	for _, id := range []string{"a", "b"}[:hosts] {
		exec("INSERT INTO servers(id,name,kind,data_dir,created_at) VALUES(?,?,'local','/tmp','x')", id, id)
		results[id] = server.Metrics{CPUPercent: f(7), Containers: containers}
	}
	for _, c := range containers {
		exec(`INSERT INTO applications(id,environment_id,server_id,name,config,webhook_secret,created_at,updated_at)
			VALUES(?,'e','a',?,'{}','x','x','x')`, c.ResourceID, c.ResourceID)
		if hosts == 2 {
			exec(`INSERT INTO application_placements(application_id,destinations,updated_at) VALUES(?,'["b"]','x')`, c.ResourceID)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return results
}
