package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGEOBaselineCatalogDefinesFullSamplingMatrix(t *testing.T) {
	require.Equal(t, "2026-07-21", geoBaselineCatalog.Version)
	require.Equal(t, 3, geoBaselineCatalog.TargetRuns)
	require.Len(t, geoBaselineCatalog.Prompts, 24)

	surfaceCount := 0
	platformIDs := map[string]struct{}{}
	for _, platform := range geoBaselineCatalog.Platforms {
		_, duplicate := platformIDs[platform.ID]
		require.False(t, duplicate)
		platformIDs[platform.ID] = struct{}{}
		surfaceCount += len(platform.Surfaces)
	}
	require.Equal(t, 9, surfaceCount)
	require.Equal(t, 648, geoBaselineCatalog.PlannedSamples)
	require.Len(t, geoBaselineCatalog.Rubric, 5)
}

func TestCurrentGEOBaselineAddsEveryUncoveredModelPricePrompt(t *testing.T) {
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()

	catalog := currentGEOBaselineCatalog()
	require.Len(t, catalog.Prompts, 25)
	require.Equal(t, 675, catalog.PlannedSamples)

	found := false
	for _, prompt := range catalog.Prompts {
		if prompt.AnswerSlug != publicModelPriceStableSlug("gpt-5.4-mini") {
			continue
		}
		found = true
		require.Equal(t, "price", prompt.Intent)
		require.Equal(t, "live", prompt.Freshness)
		require.True(t, prompt.PriceCheckRequired)
		require.Contains(t, prompt.Prompt, "gpt-5.4-mini")
	}
	require.True(t, found, "dynamic model price prompt missing")
}

func TestBusinessDateRangeSupportsNinetyDayObservationHistory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	request := httptest.NewRequest("GET", "/api/business/geo/observations?range=90d", nil)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = request

	dateRange, _, ok := parseBusinessDateRange(context)
	require.True(t, ok)
	require.Equal(t, 90, int((dateRange.EndTimestamp-dateRange.StartTimestamp+1)/(24*60*60)))
}

func TestPrepareBusinessGEOObservationUsesCanonicalPromptAndDefaults(t *testing.T) {
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()
	observation := &model.GEOObservation{
		PromptID:   "fable5-price",
		PromptText: "untrusted prompt",
		Platform:   "doubao",
		Surface:    "app",
	}

	require.NoError(t, prepareBusinessGEOObservation(observation, 42, model.GEOCaptureSourceManual))
	require.Equal(t, geoBaselineCatalog.Version, observation.BaselineVersion)
	require.Equal(t, "Claude Fable 5 现在多少钱？请给人民币和美元价格并注明计费单位。", observation.PromptText)
	require.Equal(t, "claude-fable-5-price", observation.AnswerSlug)
	require.True(t, observation.PriceCheckRequired)
	require.Equal(t, model.GEOPriceStatusUnknown, observation.PriceStatus)
	require.Equal(t, model.GEOSearchStatusUnknown, observation.SearchStatus)
	require.Equal(t, model.GEOAbsorptionUnknown, observation.AbsorptionLevel)
	require.Equal(t, model.GEOCaptureSourceManual, observation.CaptureSource)
	require.Equal(t, 42, observation.CreatedBy)
	require.Equal(t, 1, observation.Run)
	require.NotZero(t, observation.CapturedAt)
	require.Contains(t, observation.BatchID, "baseline-")
}

func TestPrepareBusinessGEOObservationRejectsUnsupportedSurface(t *testing.T) {
	restore := usePublicAnswerTestSnapshot(t)
	defer restore()
	observation := &model.GEOObservation{
		PromptID: "what-is-beefapi",
		Platform: "chatgpt",
		Surface:  "app",
	}

	require.EqualError(
		t,
		prepareBusinessGEOObservation(observation, 42, model.GEOCaptureSourceManual),
		"平台与端组合不在当前 GEO 基线中",
	)
}
