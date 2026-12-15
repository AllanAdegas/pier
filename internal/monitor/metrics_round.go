package monitor

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"pier/internal/server"
)

// recordRound writes hosts once and application totals once, after all collectors
// finish. Destination subjects are internal, never accepted from an API parameter.
// A missing destination leaves a gap in the total rather than an understated sum.
func (s *Sampler) recordRound(ctx context.Context, at time.Time, results map[string]server.Metrics) {
	applications, err := s.Store.roundApplications(ctx)
	if err != nil {
		s.Logger.Warn("metrics: inventory", "error", err)
		return
	}
	samples := map[string]Sample{}
	ids := make([]string, 0, len(results))
	for id := range results {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		samples[SubjectKey("server", id)] = hostSample(results[id])
		for subject, point := range resourceSamples(results[id].Containers) {
			if strings.HasPrefix(subject, "application:") {
				appID := strings.TrimPrefix(subject, "application:")
				app := applications[appID]
				index, trusted := slices.BinarySearch(app.destinations, id)
				if !trusted {
					continue
				}
				app.points[index] = point
				// JSON encoding is unambiguous even when IDs contain punctuation.
				key, _ := json.Marshal([]string{appID, id})
				samples["application_destination:"+string(key)] = point
			} else {
				samples[subject] = point
			}
		}
	}
	for appID, app := range applications {
		var cpu float64
		var memory int64
		cpuOK, memOK := true, true
		for _, point := range app.points {
			if point.CPU == nil {
				cpuOK = false
			} else {
				cpu += *point.CPU
			}
			if point.MemUsed == nil {
				memOK = false
			} else {
				memory += *point.MemUsed
			}
		}
		total := Sample{}
		if cpuOK {
			total.CPU = &cpu
		}
		if memOK {
			total.MemUsed = &memory
		}
		samples[SubjectKey("application", appID)] = total
	}
	if err := s.Store.Record(ctx, at, samples); err != nil {
		s.Logger.Warn("metrics: record round", "error", err)
	}
}

// The sorted destinations and their points share an index. An unreported
// destination keeps its zero Sample, so the corresponding totals stay absent.
type roundApplication struct {
	destinations []string
	points       []Sample
}

// Read placement once per round so membership checks and totals use the same
// inventory. The primary always counts, but a build-only server does not.
func (h *HistoryStore) roundApplications(ctx context.Context) (map[string]roundApplication, error) {
	rows, err := h.DB.QueryContext(ctx, `SELECT a.id, a.server_id, COALESCE(p.destinations,'[]')
		FROM applications a LEFT JOIN application_placements p ON p.application_id=a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	apps := make(map[string]roundApplication)
	for rows.Next() {
		var id, primary, raw string
		if err := rows.Scan(&id, &primary, &raw); err != nil {
			return nil, err
		}
		var destinations []string
		if raw != "[]" && json.Unmarshal([]byte(raw), &destinations) != nil {
			continue // An unreadable placement cannot establish membership.
		}
		destinations = append(destinations, primary)
		slices.Sort(destinations)
		destinations = slices.Compact(destinations)
		apps[id] = roundApplication{destinations: destinations, points: make([]Sample, len(destinations))}
	}
	return apps, rows.Err()
}
