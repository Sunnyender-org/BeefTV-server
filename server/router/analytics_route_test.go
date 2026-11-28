package router

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var analyticsRouteTestIPCounter atomic.Uint64

func TestAnalyticsEventsDoNotConsumeGlobalAPIRateLimit(t *testing.T) {
	setupAnalyticsRouteTest(t)

	common.GlobalApiRateLimitEnable = true
	common.GlobalApiRateLimitNum = 1
	common.GlobalApiRateLimitDuration = 60

	engine := gin.New()
	SetApiRouter(engine)
	remoteAddr := newAnalyticsRouteTestRemoteAddr()

	analyticsRecorder := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events",
		`{"event_id":"analytics-global-seam","event_type":"page_view","path":"/console"}`,
		remoteAddr,
	)
	require.Equal(t, http.StatusOK, analyticsRecorder.Code, analyticsRecorder.Body.String())

	firstCoreRecorder := serveAnalyticsRouteRequest(engine, http.MethodGet, "/api/about", "", remoteAddr)
	require.Equal(t, http.StatusOK, firstCoreRecorder.Code, firstCoreRecorder.Body.String())

	secondCoreRecorder := serveAnalyticsRouteRequest(engine, http.MethodGet, "/api/about", "", remoteAddr)
	require.Equal(t, http.StatusTooManyRequests, secondCoreRecorder.Code, secondCoreRecorder.Body.String())
	requireRetryAfterInRange(t, secondCoreRecorder, common.GlobalApiRateLimitDuration)
}

func TestAnalyticsEventsUseIndependentRateLimit(t *testing.T) {
	setupAnalyticsRouteTest(t)

	common.GlobalApiRateLimitEnable = true
	common.GlobalApiRateLimitNum = 1
	common.GlobalApiRateLimitDuration = 60

	engine := gin.New()
	SetApiRouter(engine)
	remoteAddr := newAnalyticsRouteTestRemoteAddr()

	for requestNumber := 1; requestNumber <= 61; requestNumber++ {
		recorder := serveAnalyticsRouteRequest(
			engine,
			http.MethodPost,
			"/api/analytics/events",
			fmt.Sprintf(
				`{"event_id":"analytics-independent-%d","event_type":"page_view","path":"/console"}`,
				requestNumber,
			),
			remoteAddr,
		)
		if requestNumber <= 60 {
			require.Equal(t, http.StatusOK, recorder.Code, "request %d: %s", requestNumber, recorder.Body.String())
			continue
		}
		require.Equal(t, http.StatusTooManyRequests, recorder.Code, recorder.Body.String())
		requireRetryAfterInRange(t, recorder, common.AnalyticsRateLimitDuration)
	}

	coreRecorder := serveAnalyticsRouteRequest(engine, http.MethodGet, "/api/about", "", remoteAddr)
	require.Equal(t, http.StatusOK, coreRecorder.Code, coreRecorder.Body.String())
}

func TestAnalyticsRateLimitExposesRetryAfterToCrossOriginClients(t *testing.T) {
	setupAnalyticsRouteTest(t)

	common.AnalyticsRateLimitNum = 1
	common.AnalyticsRateLimitDuration = 60

	engine := gin.New()
	SetApiRouter(engine)
	remoteAddr := newAnalyticsRouteTestRemoteAddr()

	firstRecorder := serveAnalyticsRouteRequestWithOrigin(
		engine,
		`{"events":[{"event_id":"analytics-cors-1","event_type":"page_view","path":"/console"}]}`,
		remoteAddr,
	)
	require.Equal(t, http.StatusOK, firstRecorder.Code, firstRecorder.Body.String())

	limitedRecorder := serveAnalyticsRouteRequestWithOrigin(
		engine,
		`{"events":[{"event_id":"analytics-cors-2","event_type":"page_view","path":"/console"}]}`,
		remoteAddr,
	)
	require.Equal(t, http.StatusTooManyRequests, limitedRecorder.Code, limitedRecorder.Body.String())
	requireRetryAfterInRange(t, limitedRecorder, common.AnalyticsRateLimitDuration)
	require.Contains(
		t,
		strings.ToLower(limitedRecorder.Header().Get("Access-Control-Expose-Headers")),
		"retry-after",
	)
}

func TestAnalyticsBatchAllowsCrossOriginPreflight(t *testing.T) {
	setupAnalyticsRouteTest(t)
	common.AnalyticsRateLimitNum = 1
	common.AnalyticsRateLimitDuration = 60

	engine := gin.New()
	SetApiRouter(engine)
	remoteAddr := newAnalyticsRouteTestRemoteAddr()
	request := httptest.NewRequest(http.MethodOptions, "/api/analytics/events/batch", nil)
	request.Header.Set("Origin", "https://client.example")
	request.Header.Set("Access-Control-Request-Method", http.MethodPost)
	request.Header.Set("Access-Control-Request-Headers", "Content-Type")
	request.RemoteAddr = remoteAddr
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusNoContent, recorder.Code, recorder.Body.String())
	require.NotEmpty(t, recorder.Header().Get("Access-Control-Allow-Origin"))
	require.Contains(t, recorder.Header().Get("Access-Control-Allow-Methods"), http.MethodPost)

	firstPost := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events/batch",
		`{"events":[{"event_id":"analytics-after-preflight","event_type":"page_view"}]}`,
		remoteAddr,
	)
	require.Equal(t, http.StatusOK, firstPost.Code, firstPost.Body.String())
}

func TestAnalyticsBatchEndpointKeepsSingleEventCompatible(t *testing.T) {
	db := setupAnalyticsRouteTest(t)

	engine := gin.New()
	SetApiRouter(engine)
	remoteAddr := newAnalyticsRouteTestRemoteAddr()

	batchRecorder := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events/batch",
		`{"events":[{"event_id":"batch-event-1","event_type":"page_view","path":"/console"},{"event_id":"batch-event-2","event_type":"click","path":"/console"}]}`,
		remoteAddr,
	)
	require.Equal(t, http.StatusOK, batchRecorder.Code, batchRecorder.Body.String())
	var batchResponse struct {
		Success bool `json:"success"`
		Data    struct {
			Accepted int      `json:"accepted"`
			EventIDs []string `json:"event_ids"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(batchRecorder.Body.Bytes(), &batchResponse))
	require.True(t, batchResponse.Success)
	require.Equal(t, 2, batchResponse.Data.Accepted)
	require.Equal(t, []string{"batch-event-1", "batch-event-2"}, batchResponse.Data.EventIDs)

	singleRecorder := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events",
		`{"event_id":"single-event-compatible","event_type":"entry_view","path":"/console"}`,
		remoteAddr,
	)
	require.Equal(t, http.StatusOK, singleRecorder.Code, singleRecorder.Body.String())
	var singleResponse struct {
		Success bool `json:"success"`
		Data    struct {
			EventID string `json:"event_id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(singleRecorder.Body.Bytes(), &singleResponse))
	require.True(t, singleResponse.Success)
	require.Equal(t, "single-event-compatible", singleResponse.Data.EventID)

	var persisted int64
	require.NoError(t, db.Model(&model.AnalyticsEvent{}).Count(&persisted).Error)
	require.Equal(t, int64(3), persisted)
}

func TestAnalyticsBatchRejectsMoreThan25EventsBeforeWriting(t *testing.T) {
	db := setupAnalyticsRouteTest(t)

	engine := gin.New()
	SetApiRouter(engine)
	remoteAddr := newAnalyticsRouteTestRemoteAddr()

	events := make([]map[string]string, 0, 26)
	for index := 1; index <= 26; index++ {
		events = append(events, map[string]string{
			"event_id":   fmt.Sprintf("oversized-batch-%d", index),
			"event_type": "page_view",
			"path":       "/console",
		})
	}
	payload, err := common.Marshal(map[string]any{"events": events})
	require.NoError(t, err)
	recorder := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events/batch",
		string(payload),
		remoteAddr,
	)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.False(t, response.Success)
	require.Equal(t, "批量事件数量必须在 1 到 25 之间", response.Message)

	var persisted int64
	require.NoError(t, db.Model(&model.AnalyticsEvent{}).Count(&persisted).Error)
	require.Zero(t, persisted)
}

func TestAnalyticsBatchRejectsMixedValidAndInvalidEventsBeforeWriting(t *testing.T) {
	db := setupAnalyticsRouteTest(t)

	engine := gin.New()
	SetApiRouter(engine)
	recorder := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events/batch",
		`{"events":[{"event_id":"mixed-valid","event_type":"page_view","path":"/console"},{"event_id":"mixed-invalid","event_type":"unsupported_event","path":"/console"}]}`,
		newAnalyticsRouteTestRemoteAddr(),
	)

	require.Equal(t, http.StatusUnprocessableEntity, recorder.Code, recorder.Body.String())
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.False(t, response.Success)
	require.Equal(t, "不支持的事件类型", response.Message)

	var persisted int64
	require.NoError(t, db.Model(&model.AnalyticsEvent{}).Count(&persisted).Error)
	require.Zero(t, persisted)
}

func TestAnalyticsBatchRejectsEmptyBatchBeforeWriting(t *testing.T) {
	db := setupAnalyticsRouteTest(t)

	engine := gin.New()
	SetApiRouter(engine)
	recorder := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events/batch",
		`{"events":[]}`,
		newAnalyticsRouteTestRemoteAddr(),
	)

	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.False(t, response.Success)
	require.Equal(t, "批量事件数量必须在 1 到 25 之间", response.Message)

	var persisted int64
	require.NoError(t, db.Model(&model.AnalyticsEvent{}).Count(&persisted).Error)
	require.Zero(t, persisted)
}

func TestAnalyticsBatchTreatsDuplicateEventIDsIdempotently(t *testing.T) {
	db := setupAnalyticsRouteTest(t)

	engine := gin.New()
	SetApiRouter(engine)
	recorder := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events/batch",
		`{"events":[{"event_id":"duplicate-event","event_type":"page_view","path":"/console"},{"event_id":"duplicate-event","event_type":"click","path":"/console"}]}`,
		newAnalyticsRouteTestRemoteAddr(),
	)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Accepted int `json:"accepted"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Equal(t, 2, response.Data.Accepted)

	var persisted int64
	require.NoError(t, db.Model(&model.AnalyticsEvent{}).Count(&persisted).Error)
	require.Equal(t, int64(1), persisted)
}

func TestAnalyticsBatchRejectsRequestBodyLargerThan256KiB(t *testing.T) {
	db := setupAnalyticsRouteTest(t)

	engine := gin.New()
	SetApiRouter(engine)
	payload, err := common.Marshal(map[string]any{
		"events": []map[string]string{
			{
				"event_id":      "oversized-body",
				"event_type":    "page_view",
				"metadata_text": strings.Repeat("x", 256*1024),
			},
		},
	})
	require.NoError(t, err)
	require.Greater(t, len(payload), 256*1024)

	recorder := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events/batch",
		string(payload),
		newAnalyticsRouteTestRemoteAddr(),
	)

	require.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code, recorder.Body.String())
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.False(t, response.Success)
	require.Equal(t, "请求体过大", response.Message)

	var persisted int64
	require.NoError(t, db.Model(&model.AnalyticsEvent{}).Count(&persisted).Error)
	require.Zero(t, persisted)
}

func TestAnalyticsSingleRejectsRequestBodyLargerThan256KiB(t *testing.T) {
	db := setupAnalyticsRouteTest(t)
	payload, err := common.Marshal(map[string]any{
		"event_id":      "oversized-single-event",
		"event_type":    "page_view",
		"metadata_text": strings.Repeat("x", 256*1024),
	})
	require.NoError(t, err)
	require.Greater(t, len(payload), 256*1024)

	engine := gin.New()
	SetApiRouter(engine)
	recorder := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events",
		string(payload),
		newAnalyticsRouteTestRemoteAddr(),
	)

	require.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code, recorder.Body.String())
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.False(t, response.Success)
	require.Equal(t, "请求体过大", response.Message)

	var persisted int64
	require.NoError(t, db.Model(&model.AnalyticsEvent{}).Count(&persisted).Error)
	require.Zero(t, persisted)
}

func TestAnalyticsBatchReturnsGeneratedEventIDs(t *testing.T) {
	setupAnalyticsRouteTest(t)

	engine := gin.New()
	SetApiRouter(engine)
	recorder := serveAnalyticsRouteRequest(
		engine,
		http.MethodPost,
		"/api/analytics/events/batch",
		`{"events":[{"event_type":"page_view","path":"/console"}]}`,
		newAnalyticsRouteTestRemoteAddr(),
	)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			EventIDs []string `json:"event_ids"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Len(t, response.Data.EventIDs, 1)
	require.NotEmpty(t, response.Data.EventIDs[0])
}

func setupAnalyticsRouteTest(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)

	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousUsingSQLite := common.UsingSQLite
	previousUsingMySQL := common.UsingMySQL
	previousUsingPostgreSQL := common.UsingPostgreSQL
	previousRedisEnabled := common.RedisEnabled
	previousGlobalAPIRateLimitEnable := common.GlobalApiRateLimitEnable
	previousGlobalAPIRateLimitNum := common.GlobalApiRateLimitNum
	previousGlobalAPIRateLimitDuration := common.GlobalApiRateLimitDuration
	previousAnalyticsRateLimitEnable := common.AnalyticsRateLimitEnable
	previousAnalyticsRateLimitNum := common.AnalyticsRateLimitNum
	previousAnalyticsRateLimitDuration := common.AnalyticsRateLimitDuration

	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}))

	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.UsingSQLite = previousUsingSQLite
		common.UsingMySQL = previousUsingMySQL
		common.UsingPostgreSQL = previousUsingPostgreSQL
		common.RedisEnabled = previousRedisEnabled
		common.GlobalApiRateLimitEnable = previousGlobalAPIRateLimitEnable
		common.GlobalApiRateLimitNum = previousGlobalAPIRateLimitNum
		common.GlobalApiRateLimitDuration = previousGlobalAPIRateLimitDuration
		common.AnalyticsRateLimitEnable = previousAnalyticsRateLimitEnable
		common.AnalyticsRateLimitNum = previousAnalyticsRateLimitNum
		common.AnalyticsRateLimitDuration = previousAnalyticsRateLimitDuration
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	return db
}

func serveAnalyticsRouteRequest(engine http.Handler, method string, target string, body string, remoteAddr string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = remoteAddr
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func serveAnalyticsRouteRequestWithOrigin(engine http.Handler, body string, remoteAddr string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/analytics/events/batch", bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://client.example")
	request.RemoteAddr = remoteAddr
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func newAnalyticsRouteTestRemoteAddr() string {
	counter := analyticsRouteTestIPCounter.Add(1)
	host := fmt.Sprintf(
		"2001:db8:%x:%x::%x",
		uint64(os.Getpid())&0xffff,
		uint64(time.Now().UnixNano())&0xffff,
		counter,
	)
	return net.JoinHostPort(host, "4000")
}

func requireRetryAfterInRange(t *testing.T, recorder *httptest.ResponseRecorder, duration int64) {
	t.Helper()
	retryAfter, err := strconv.ParseInt(recorder.Header().Get("Retry-After"), 10, 64)
	require.NoError(t, err)
	require.GreaterOrEqual(t, retryAfter, int64(1))
	require.LessOrEqual(t, retryAfter, duration)
}
