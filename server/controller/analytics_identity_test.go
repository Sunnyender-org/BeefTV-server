package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const analyticsIdentityTestSecret = "synthetic-analytics-identity-secret"

// analyticsSessionCookie logs a synthetic session in and returns its cookie so
// the public ingestion endpoint can be exercised while logged in.
func analyticsSessionCookie(t *testing.T, values map[string]any) *http.Cookie {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(sessions.Sessions("session", cookie.NewStore([]byte(analyticsIdentityTestSecret))))
	router.GET("/login", func(c *gin.Context) {
		session := sessions.Default(c)
		for key, value := range values {
			session.Set(key, value)
		}
		require.NoError(t, session.Save())
		c.Status(http.StatusNoContent)
	})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/login", nil))
	require.NotEmpty(t, recorder.Result().Cookies())
	return recorder.Result().Cookies()[0]
}

func postAnalyticsBatchWithSession(t *testing.T, host, body string, session *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(sessions.Sessions("session", cookie.NewStore([]byte(analyticsIdentityTestSecret))))
	router.POST("/api/analytics/events/batch", RecordAnalyticsEvents)
	request := httptest.NewRequest(http.MethodPost, "https://"+host+"/api/analytics/events/batch", bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	if session != nil {
		request.AddCookie(session)
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func TestAnalyticsBatchPersistsResolvedMarketColumns(t *testing.T) {
	for _, tc := range []struct{ host, market string }{
		{"global.beefapi.com", "global"},
		{"beefapi.com", "domestic"},
	} {
		t.Run(tc.market, func(t *testing.T) {
			setupAnalyticsIngestionTestDB(t, true)
			recorder := postAnalyticsBatchWithSession(t, tc.host, `{"events":[{"event_id":"market-column","event_type":"page_view","path":"/"}]}`, nil)
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

			var event model.AnalyticsEvent
			require.NoError(t, model.DB.First(&event).Error)
			require.Equal(t, tc.market, event.Market)
			require.Equal(t, tc.host, event.EntryHost)
		})
	}
}

func TestAnalyticsBatchStampsSessionUserAndIgnoresClientUserID(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)
	session := analyticsSessionCookie(t, map[string]any{"id": 7, "username": "journey-user"})

	recorder := postAnalyticsBatchWithSession(t,
		"global.beefapi.com",
		`{"events":[{"event_id":"logged-in","event_type":"click","event_key":"Dashboard","user_id":9999,"visitor_id":"v-session"}]}`,
		session)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var event model.AnalyticsEvent
	require.NoError(t, model.DB.First(&event).Error)
	require.Equal(t, 7, event.UserID)
	require.Equal(t, "console_dashboard", event.EventKey)
	require.Equal(t, "global", event.Market)
}

func TestAnalyticsBatchLeavesAnonymousEventsUnattributed(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)

	recorder := postAnalyticsBatchWithSession(t, "beefapi.com", `{"events":[{"event_id":"anonymous","event_type":"page_view","visitor_id":"v-anon"}]}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var event model.AnalyticsEvent
	require.NoError(t, model.DB.First(&event).Error)
	require.Zero(t, event.UserID)
	require.Equal(t, "v-anon", event.VisitorID)
}

func TestAnalyticsBatchKeepsUnknownStepKeysButCanonicalisesAliases(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)

	recorder := postAnalyticsBatchWithSession(t, "beefapi.com",
		`{"events":[{"event_id":"alias","event_type":"entry_click","event_key":" Billing "},{"event_id":"custom","event_type":"entry_click","event_key":"Sales_Page_CTA"}]}`,
		nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var events []model.AnalyticsEvent
	require.NoError(t, model.DB.Order("id").Find(&events).Error)
	require.Len(t, events, 2)
	require.Equal(t, "topup", events[0].EventKey)
	require.Equal(t, "sales_page_cta", events[1].EventKey)
}

func TestCanonicalAnalyticsEntryKeyDoesNotCreateWhitespaceSteps(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)

	recorder := postAnalyticsBatchWithSession(t, "beefapi.com", `{"events":[{"event_id":"blank-key","event_type":"click","event_key":"   "}]}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var event model.AnalyticsEvent
	require.NoError(t, model.DB.First(&event).Error)
	require.Equal(t, "", strings.TrimSpace(event.EventKey))
}

// The public answer / discovery prerender path records page views server-side,
// so it must stamp the same site columns as the browser ingestion path.
func TestPublicPageRequestRecordsSite(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(middleware.SiteContext())
	router.GET("/answers/:slug", func(c *gin.Context) {
		recordPublicPageRequest(c, "public_discovery:home", "home", "首页", "html", false)
		c.Status(http.StatusOK)
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "https://global.beefapi.com/answers/home", nil)
	// This case is about site and market stamping. Use an explicit browser user
	// agent so it exercises the human page-view branch; a request without one is
	// machine traffic and is covered by the machine-client tests.
	request.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36")
	router.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code)

	var event model.AnalyticsEvent
	require.NoError(t, model.DB.First(&event).Error)
	require.Equal(t, model.AnalyticsEventPageView, event.EventType)
	require.Equal(t, "global", event.Market)
	require.Equal(t, "global.beefapi.com", event.EntryHost)
}
