package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func relayMediaTestConfig() common.RelayIngressLimitConfig {
	return common.RelayIngressLimitConfig{
		MediaLimitEnabled: true,
		MediaSoftImages:   32,
		MediaHardImages:   64,
		MediaSoftSizeMB:   48,
		MediaHardSizeMB:   96,
		MediaInflightMB:   192,
	}
}

func TestInspectRelayMediaCountsImagesAndInlineBytesWithoutDecoding(t *testing.T) {
	inline := "data:image/png;base64," + strings.Repeat("a", 1024)
	meta := &types.TokenCountMeta{Files: []*types.FileMeta{
		types.NewImageFileMeta(types.NewBase64FileSource(inline, "image/png"), "high"),
		types.NewImageFileMeta(types.NewURLFileSource("https://example.test/image.png"), "high"),
		types.NewFileMeta(types.FileTypeFile, types.NewBase64FileSource(strings.Repeat("b", 512), "application/pdf")),
	}}

	stats := InspectRelayMedia(meta)
	require.Equal(t, 2, stats.ImageCount)
	require.Equal(t, int64(1536), stats.InlineMediaBytes)
}

func TestEvaluateRelayMediaRecommendsThenRejects(t *testing.T) {
	cfg := relayMediaTestConfig()
	require.Equal(t, RelayMediaDecision{}, EvaluateRelayMedia(RelayMediaStats{ImageCount: 31}, cfg))
	require.Equal(t, RelayMediaDecision{RecommendNewConversation: true}, EvaluateRelayMedia(RelayMediaStats{ImageCount: 32}, cfg))
	require.Equal(t, RelayMediaDecision{RecommendNewConversation: true}, EvaluateRelayMedia(RelayMediaStats{ImageCount: 64}, cfg))
	require.Equal(t, RelayMediaDecision{RecommendNewConversation: true, Reject: true}, EvaluateRelayMedia(RelayMediaStats{ImageCount: 65}, cfg))
}

func TestRelayMediaZeroValuesDisableIndividualLimits(t *testing.T) {
	cfg := relayMediaTestConfig()
	cfg.MediaSoftImages = 0
	cfg.MediaHardImages = 0
	cfg.MediaSoftSizeMB = 0
	cfg.MediaHardSizeMB = 0
	cfg.MediaInflightMB = 0
	stats := RelayMediaStats{ImageCount: 10_000, InlineMediaBytes: 10_000 * bytesPerMiB}

	require.Equal(t, RelayMediaDecision{}, EvaluateRelayMedia(stats, cfg))
	release, ok := TryAcquireRelayMediaBudget(stats, cfg)
	require.True(t, ok)
	require.NotNil(t, release)
	release()
}

func TestRelayMediaInflightBudgetReleasesExactlyOnce(t *testing.T) {
	relayMediaInflightBytes.Store(0)
	cfg := relayMediaTestConfig()
	cfg.MediaInflightMB = 10
	stats := RelayMediaStats{InlineMediaBytes: 6 * bytesPerMiB}

	release, ok := TryAcquireRelayMediaBudget(stats, cfg)
	require.True(t, ok)
	_, ok = TryAcquireRelayMediaBudget(stats, cfg)
	require.False(t, ok)
	release()
	release()

	releaseAgain, ok := TryAcquireRelayMediaBudget(stats, cfg)
	require.True(t, ok)
	releaseAgain()
	require.Zero(t, relayMediaInflightBytes.Load())
}
