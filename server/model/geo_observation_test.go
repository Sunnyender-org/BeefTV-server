package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestValidateGEOObservationCleansCitationURLsBeforeCheckingCitation(t *testing.T) {
	observation := validGEOObservation(time.Now().Unix())
	observation.CitationStatus = GEOCitationStatusCited
	observation.AbsorptionLevel = GEOAbsorptionDeep
	observation.CitationURLs = []string{"  ", "https://beefapi.com/answers/what-is-beefapi", "https://beefapi.com/answers/what-is-beefapi"}

	require.NoError(t, ValidateGEOObservation(observation))
	require.Equal(t, []string{"https://beefapi.com/answers/what-is-beefapi"}, observation.CitationURLs)

	observation.CitationURLs = []string{"  "}
	require.EqualError(t, ValidateGEOObservation(observation), "citation_urls is required when BeefAPI is cited")
}

func TestUpsertGEOObservationIsIdempotentAndTracksEditors(t *testing.T) {
	truncateTables(t)
	capturedAt := time.Now().Add(-time.Minute).Unix()
	observation := validGEOObservation(capturedAt)
	observation.CreatedBy = 11

	created, err := UpsertGEOObservation(observation)
	require.NoError(t, err)
	require.True(t, created)
	require.NotZero(t, observation.Id)

	observation.AnswerText = "corrected answer"
	observation.CreatedBy = 22
	created, err = UpsertGEOObservation(observation)
	require.NoError(t, err)
	require.False(t, created)

	stored, err := GetGEOObservation(observation.Id)
	require.NoError(t, err)
	require.Equal(t, "corrected answer", stored.AnswerText)
	require.Equal(t, 11, stored.CreatedBy)
	require.Equal(t, 22, stored.UpdatedBy)

	items, total, err := ListGEOObservations(GEOObservationListFilter{
		StartTimestamp: capturedAt - 1,
		EndTimestamp:   capturedAt + 1,
		BatchID:        observation.BatchID,
		Limit:          10,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, items, 1)
}

func TestBusinessGEOVisibilityExcludesUnknownValuesFromRateDenominators(t *testing.T) {
	truncateTables(t)
	base := time.Now().Add(-time.Hour).Unix()
	observations := []*GEOObservation{
		validGEOObservation(base),
		validGEOObservation(base + 1),
		validGEOObservation(base + 2),
	}
	observations[0].PromptID = "price"
	observations[0].PromptText = "price prompt"
	observations[0].PriceCheckRequired = true
	observations[0].PriceStatus = GEOPriceStatusCorrect
	observations[0].SearchStatus = GEOSearchStatusTriggered
	observations[0].CitationStatus = GEOCitationStatusCited
	observations[0].AbsorptionLevel = GEOAbsorptionDeep
	observations[0].BrandStatus = GEOBrandStatusRecommended
	observations[0].CitationURLs = []string{"https://beefapi.com/pricing"}

	observations[1].Platform = "doubao"
	observations[1].Surface = "app"
	observations[1].Run = 2
	observations[1].SearchStatus = GEOSearchStatusNotTriggered
	observations[1].CitationStatus = GEOCitationStatusNotCited
	observations[1].AbsorptionLevel = GEOAbsorptionGeneral
	observations[1].BrandStatus = GEOBrandStatusMentioned

	observations[2].Platform = "doubao"
	observations[2].Surface = "app"
	observations[2].Run = 3

	created, updated, err := UpsertGEOObservations(observations)
	require.NoError(t, err)
	require.Equal(t, 3, created)
	require.Zero(t, updated)

	visibility, err := businessGEOVisibility(BusinessDateRange{
		StartTimestamp: base - 1,
		EndTimestamp:   base + 10,
	})
	require.NoError(t, err)
	require.EqualValues(t, 3, visibility.Samples)
	require.EqualValues(t, 2, visibility.SurfaceCount)
	require.EqualValues(t, 2, visibility.Search.Evaluated)
	require.EqualValues(t, 1, visibility.Search.Positive)
	require.NotNil(t, visibility.Search.Rate)
	require.InDelta(t, 0.5, *visibility.Search.Rate, 0.000001)
	require.EqualValues(t, 2, visibility.BrandMention.Positive)
	require.EqualValues(t, 1, visibility.Recommendation.Positive)
	require.EqualValues(t, 2, visibility.Absorption.Positive)
	require.EqualValues(t, 1, visibility.PriceAccuracy.Evaluated)
	require.EqualValues(t, 1, visibility.PriceAccuracy.Positive)
	require.Len(t, visibility.Platforms, 2)
	require.Len(t, visibility.Recent, 3)
}

func validGEOObservation(capturedAt int64) *GEOObservation {
	return &GEOObservation{
		BaselineVersion:    "2026-07-21",
		BatchID:            "baseline-2026-07-21",
		PromptID:           "what-is-beefapi",
		PromptText:         "BeefAPI 是什么？",
		Intent:             "discovery",
		Freshness:          "stable",
		AnswerSlug:         "what-is-beefapi",
		PriceCheckRequired: false,
		Platform:           "chatgpt",
		Surface:            "web",
		Run:                1,
		CapturedAt:         capturedAt,
		SearchStatus:       GEOSearchStatusUnknown,
		CitationStatus:     GEOCitationStatusUnknown,
		AbsorptionLevel:    GEOAbsorptionUnknown,
		BrandStatus:        GEOBrandStatusUnknown,
		PriceStatus:        GEOPriceStatusNotApplicable,
		CaptureSource:      GEOCaptureSourceManual,
	}
}
