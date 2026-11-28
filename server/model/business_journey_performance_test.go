package model

import (
	"fmt"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// Opt-in repeatable fixture, not a claim about production p95. Keep the dataset
// size in the receipt so a tiny fixture cannot masquerade as production load.
func TestJourneyV1PerformanceFixture(t *testing.T) {
	if os.Getenv("JOURNEY_PERFORMANCE") != "1" {
		t.Skip("opt-in 20k-event latency fixture")
	}
	truncateTables(t)
	start := time.Now().UTC().AddDate(0, 0, -12).Truncate(24 * time.Hour)
	for i := 0; i < 100; i++ {
		journeyV1User(t, 1000+i, common.RoleCommonUser)
	}
	events := make([]AnalyticsEvent, 0, 20000)
	for i := 0; i < 100; i++ {
		for j := 0; j < 200; j++ {
			kind := AnalyticsEventPageView
			if j == 1 {
				kind = AnalyticsEventRegister
			}
			events = append(events, AnalyticsEvent{EventID: fmt.Sprintf("perf:%d:%d", i, j), UserID: 1000 + i, VisitorID: fmt.Sprintf("perf-v%d", i), SessionID: fmt.Sprintf("perf-s%d", i), EventType: kind, Market: "global", Path: "/console", CreatedAt: start.Unix() + int64(j*60), OccurredAtMS: (start.Unix() + int64(j*60)) * 1000, Sequence: int64(j + 1)})
		}
	}
	require.NoError(t, DB.CreateInBatches(events, 200).Error)
	q := journeyV1Query(start, start.AddDate(0, 0, 1).Add(-time.Second))
	for _, name := range []string{"list", "insights", "timeline"} {
		durations := []time.Duration{}
		for i := 0; i < 20; i++ {
			begin := time.Now()
			switch name {
			case "list":
				_, err := BuildBusinessJourney(q)
				require.NoError(t, err)
			case "insights":
				_, err := BuildBusinessJourneyInsights(q, time.UTC, time.Now().Unix())
				require.NoError(t, err)
			case "timeline":
				_, err := BuildBusinessJourneyTimelineQuery(BusinessJourneyTimelineQuery{DateRange: q.DateRange, Market: "global", UserID: 1001, Limit: 100})
				require.NoError(t, err)
			}
			durations = append(durations, time.Since(begin))
		}
		sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
		p95 := durations[18]
		t.Logf("20,000 events / 100 users, %s p95=%s (20 samples)", name, p95)
		target := time.Second
		if name == "timeline" {
			target = 300 * time.Millisecond
		}
		require.Less(t, p95, target)
	}
}
