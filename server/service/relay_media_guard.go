package service

import (
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

const bytesPerMiB int64 = 1 << 20

// RelayMediaStats is intentionally based on encoded inline bytes. Those bytes
// already exist in the decoded JSON string and are the best cheap predictor of
// the temporary copies created by base64 decoding and media token inspection.
type RelayMediaStats struct {
	ImageCount       int
	InlineMediaBytes int64
}

type RelayMediaDecision struct {
	RecommendNewConversation bool
	Reject                   bool
}

var relayMediaInflightBytes atomic.Int64

func InspectRelayMedia(meta *types.TokenCountMeta) RelayMediaStats {
	var stats RelayMediaStats
	if meta == nil {
		return stats
	}
	for _, file := range meta.Files {
		if file == nil || file.Source == nil {
			continue
		}
		if file.FileType == types.FileTypeImage {
			stats.ImageCount++
		}
		if file.Source.IsURL() {
			continue
		}
		raw := file.Source.GetRawData()
		if comma := strings.IndexByte(raw, ','); strings.HasPrefix(raw, "data:") && comma >= 0 {
			raw = raw[comma+1:]
		}
		stats.InlineMediaBytes += int64(len(raw))
	}
	return stats
}

func EvaluateRelayMedia(stats RelayMediaStats, cfg common.RelayIngressLimitConfig) RelayMediaDecision {
	if !cfg.MediaLimitEnabled {
		return RelayMediaDecision{}
	}
	softSizeBytes := int64(cfg.MediaSoftSizeMB) * bytesPerMiB
	hardSizeBytes := int64(cfg.MediaHardSizeMB) * bytesPerMiB
	soft := (cfg.MediaSoftImages > 0 && stats.ImageCount >= cfg.MediaSoftImages) ||
		(softSizeBytes > 0 && stats.InlineMediaBytes >= softSizeBytes)
	hard := (cfg.MediaHardImages > 0 && stats.ImageCount > cfg.MediaHardImages) ||
		(hardSizeBytes > 0 && stats.InlineMediaBytes > hardSizeBytes)
	return RelayMediaDecision{RecommendNewConversation: soft, Reject: hard}
}

// TryAcquireRelayMediaBudget protects one process from several individually
// valid image-heavy requests arriving together. The returned release function
// must be deferred for the full request lifetime.
func TryAcquireRelayMediaBudget(stats RelayMediaStats, cfg common.RelayIngressLimitConfig) (func(), bool) {
	if !cfg.MediaLimitEnabled || cfg.MediaInflightMB <= 0 || stats.InlineMediaBytes <= 0 {
		return func() {}, true
	}
	limit := int64(cfg.MediaInflightMB) * bytesPerMiB
	weight := stats.InlineMediaBytes
	for {
		current := relayMediaInflightBytes.Load()
		if weight > limit || current > limit-weight {
			return nil, false
		}
		if relayMediaInflightBytes.CompareAndSwap(current, current+weight) {
			var released atomic.Bool
			return func() {
				if released.CompareAndSwap(false, true) {
					relayMediaInflightBytes.Add(-weight)
				}
			}, true
		}
	}
}
