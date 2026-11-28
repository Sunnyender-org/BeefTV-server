package openai

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRealtimeAnalyticsRequiresCompletedOutputAndCountsResponses(t *testing.T) {
	old := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	t.Cleanup(func() { model.DB = old; sqlDB, _ := db.DB(); _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(common.RequestIdKey, "connection-1")
	c.Set("market", "global")
	info := &relaycommon.RelayInfo{UserId: 101, WalletMarket: "global"}
	for _, body := range []string{
		`{"type":"response.done","response":{"id":"one","status":"completed","usage":{"output_tokens":5}}}`,
		`{"type":"response.done","response":{"id":"two","status":"completed","output":[{"type":"message","content":[{"transcript":"hello"}]}]}}`,
		`{"type":"response.done","response":{"id":"one","status":"completed","usage":{"output_tokens":5}}}`,
		`{"type":"response.done","response":{"id":"failed","status":"failed","usage":{"output_tokens":5}}}`,
		`{"type":"response.done","response":{"id":"partial","status":"incomplete","usage":{"output_tokens":5}}}`,
		`{"type":"response.done","response":{"id":"empty","status":"completed","usage":{"output_tokens":0}}}`,
		`{"type":"response.done","response":{"id":"tool","status":"completed","usage":{"output_tokens":5},"output":[{"type":"function_call"}]}}`,
		`{"type":"session.created"}`,
	} {
		recordRealtimeAnalyticsSuccess(c, info, []byte(body))
	}
	var rows []model.AnalyticsEvent
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.Equal(t, 101, row.UserID)
		require.Equal(t, "global", row.Market)
		require.Equal(t, "model_success", row.EventType)
		require.NotContains(t, row.MetadataText, "hello")
	}
}
