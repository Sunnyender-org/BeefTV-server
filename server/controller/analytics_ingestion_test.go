package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAnalyticsIngestionTestDB(t *testing.T, migrate bool) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	if migrate {
		require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}))
	}
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = previousDB
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
}

func postAnalyticsBatch(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/api/analytics/events/batch", RecordAnalyticsEvents)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/analytics/events/batch", bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)
	return recorder
}

func TestRecordAnalyticsEventsRejectsInvalidEventWithReal4xx(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)
	recorder := postAnalyticsBatch(t, `{"events":[{"event_id":"invalid","event_type":"not-supported"}]}`)

	require.Equal(t, http.StatusUnprocessableEntity, recorder.Code)
	require.Contains(t, recorder.Body.String(), `"success":false`)
}

func TestRecordAnalyticsEventsReturns5xxWhenPersistenceFails(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, false)
	recorder := postAnalyticsBatch(t, `{"events":[{"event_id":"db-failure","event_type":"page_view"}]}`)

	require.Equal(t, http.StatusInternalServerError, recorder.Code)
	require.Contains(t, recorder.Body.String(), `"success":false`)
}

func TestRecordAnalyticsEventsPersistsLongClientIDWithoutDatabaseOverflow(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)
	longID := strings.Repeat("long-path-segment/", 16)
	recorder := postAnalyticsBatch(t, `{"events":[{"event_id":"`+longID+`","event_type":"page_view"}]}`)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Body.String(), `"success":true`)
	var event model.AnalyticsEvent
	require.NoError(t, model.DB.First(&event).Error)
	require.LessOrEqual(t, len(event.EventID), 128)
	require.NotEqual(t, longID, event.EventID)
}

func TestAnalyticsBatchPersistsResolvedSiteAndClientMetadata(t *testing.T) {
	for _, tc := range []struct{ host, market string }{
		{"global.beefapi.com", "global"},
		{"beefapi.com", "domestic"},
	} {
		t.Run(tc.market, func(t *testing.T) {
			setupAnalyticsIngestionTestDB(t, true)
			router := gin.New()
			router.POST("/api/analytics/events/batch", RecordAnalyticsEvents)
			body := `{"events":[{"event_id":"site-object","event_type":"page_view","metadata":{"page":"pricing","market":"wrong","entry_host":"wrong.example"}},{"event_id":"site-string","event_type":"click","metadata_text":"{\"label\":\"Docs\"}"}]}`
			req := httptest.NewRequest(http.MethodPost, "https://"+tc.host+"/api/analytics/events/batch", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var events []model.AnalyticsEvent
			require.NoError(t, model.DB.Order("id").Find(&events).Error)
			require.Len(t, events, 2)
			for i, event := range events {
				var metadata map[string]any
				require.NoError(t, common.UnmarshalJsonStr(event.MetadataText, &metadata))
				require.Equal(t, tc.market, metadata["market"])
				require.Equal(t, tc.host, metadata["entry_host"])
				if i == 0 {
					require.Equal(t, "pricing", metadata["page"])
				} else {
					require.Equal(t, "Docs", metadata["label"])
				}
			}
		})
	}
}

func TestAnalyticsBatchPreservesLegacyMetadataText(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)
	rec := postAnalyticsBatch(t, `{"events":[{"event_id":"legacy","event_type":"page_view","metadata_text":"old unstructured note"},{"event_id":"normal","event_type":"click","metadata":{"label":"Docs"}}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var events []model.AnalyticsEvent
	require.NoError(t, model.DB.Order("id").Find(&events).Error)
	require.Len(t, events, 2)
	var metadata map[string]any
	require.NoError(t, common.UnmarshalJsonStr(events[0].MetadataText, &metadata))
	require.Equal(t, "old unstructured note", metadata["legacy_metadata_text"])
	require.Contains(t, metadata, "market")
}
