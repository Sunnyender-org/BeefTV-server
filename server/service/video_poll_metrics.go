package service

import (
	"sync"
	"time"
)

// A bounded rolling hour, emitted to existing logs by the health loop. Restart
// resets process samples; the endpoint explicitly includes the sampling start.
// Durable backlog/funding truth is always read from Task and its outboxes.
type VideoPollMetric struct {
	ChannelID       int      `json:"channel_id"`
	Since           int64    `json:"since"`
	Samples         int64    `json:"samples"`
	Errors          int64    `json:"errors"`
	RateLimited     int64    `json:"rate_limited"`
	QueryDurationMS int64    `json:"query_duration_ms_sum"`
	DueDelayBuckets [7]int64 `json:"due_delay_buckets"`
}

var videoDueBounds = [7]int64{1000, 5000, 15000, 30000, 60000, 300000, 1 << 62}

type videoMetricMinute struct {
	at   int64
	data VideoPollMetric
}

var videoMetrics = struct {
	sync.Mutex
	channels map[int]*[60]videoMetricMinute
}{channels: make(map[int]*[60]videoMetricMinute)}

func observeVideoPollMetric(channelID int, now time.Time, elapsed, due int64, httpCode int, outcome string) {
	videoMetrics.Lock()
	defer videoMetrics.Unlock()
	slots := videoMetrics.channels[channelID]
	if slots == nil {
		// Configured channel IDs are bounded; old inactive channels cannot grow this indefinitely.
		if len(videoMetrics.channels) >= 2048 {
			return
		}
		slots = &[60]videoMetricMinute{}
		videoMetrics.channels[channelID] = slots
	}
	minute := now.Unix() / 60
	slot := &slots[minute%60]
	if slot.at != minute {
		*slot = videoMetricMinute{at: minute, data: VideoPollMetric{ChannelID: channelID, Since: now.Unix()}}
	}
	slot.data.Samples++
	slot.data.QueryDurationMS += elapsed
	if outcome != "" {
		slot.data.Errors++
	}
	if httpCode == 429 {
		slot.data.RateLimited++
	}
	for i, bound := range videoDueBounds {
		if due <= bound {
			slot.data.DueDelayBuckets[i]++
		}
	}
}
func VideoPollMetricSnapshot(now time.Time) []VideoPollMetric {
	videoMetrics.Lock()
	defer videoMetrics.Unlock()
	result := make([]VideoPollMetric, 0, len(videoMetrics.channels))
	minute := now.Unix() / 60
	for channel, slots := range videoMetrics.channels {
		total := VideoPollMetric{ChannelID: channel}
		for _, slot := range slots {
			if slot.at <= minute-60 || slot.at > minute || slot.data.Samples == 0 {
				continue
			}
			if total.Since == 0 || slot.data.Since < total.Since {
				total.Since = slot.data.Since
			}
			total.Samples += slot.data.Samples
			total.Errors += slot.data.Errors
			total.RateLimited += slot.data.RateLimited
			total.QueryDurationMS += slot.data.QueryDurationMS
			for i, n := range slot.data.DueDelayBuckets {
				total.DueDelayBuckets[i] += n
			}
		}
		if total.Samples > 0 {
			result = append(result, total)
		} else {
			delete(videoMetrics.channels, channel)
		}
	}
	return result
}
