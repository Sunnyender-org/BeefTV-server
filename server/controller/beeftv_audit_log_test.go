package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBeefTVAuditLogsMembershipAndCloudSync(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.Task{}))
	resetCloudSyncLimitLogDebounceForTest()

	buyer := &model.User{Username: "audit_buyer", Password: "hashedpassword", AffCode: "AUDITBUY1"}
	require.NoError(t, db.Create(buyer).Error)

	// 1. Standalone Pro membership purchase -> LogTypeTopup, Quota=0, enterprise market, structured other
	proOrder := &model.BeefTVMembershipOrder{
		TradeNo:       "BTM202612130001",
		UserID:        buyer.Id,
		Action:        model.BeefTVMembershipOrderActionSubscribe,
		PlanCode:      model.BeefTVPlanPro,
		PlanName:      "Pro 会员",
		BillingCycle:  model.BeefTVBillingCycleMonthly,
		AmountFen:     2990,
		Money:         29.90,
		PaymentMethod: "wechat_native",
	}
	proRes := &model.BeefTVSubscribeResult{
		Membership: &model.BeefTVMembership{
			StorageLimitBytes:    100 * 1024 * 1024 * 1024,
			MonthlyDownloadBytes: 500 * 1024 * 1024 * 1024,
		},
	}
	recordBeefTVMembershipPurchaseLog(proOrder, proRes, "微信支付")

	// 2. Studio team seat expansion -> LogTypeTopup, Quota=0, team details included
	seatOrder := &model.BeefTVMembershipOrder{
		TradeNo:       "BTM202612130002",
		UserID:        buyer.Id,
		Action:        model.BeefTVMembershipOrderActionAddSeats,
		PlanCode:      model.BeefTVPlanStudio,
		PlanName:      "Studio 团队版",
		BillingCycle:  model.BeefTVBillingCycleMonthly,
		TeamPublicID:  "team_demo_01",
		TeamName:      "后期工坊",
		AddSeats:      3,
		AmountFen:     14970,
		Money:         149.70,
		PaymentMethod: "alipay_direct",
	}
	seatRes := &model.BeefTVSubscribeResult{
		Team: &model.BeefTVTeam{PublicID: "team_demo_01", Name: "后期工坊"},
		Membership: &model.BeefTVMembership{
			StorageLimitBytes:    1024 * 1024 * 1024 * 1024,
			MonthlyDownloadBytes: 5 * 1024 * 1024 * 1024 * 1024,
			SeatLimit:            8,
		},
	}
	recordBeefTVMembershipPurchaseLog(seatOrder, seatRes, "支付宝")

	// 3. Cloud-sync limit rejection with 5-minute debounce and structured quota payload
	quotaErr := &service.CloudSyncError{
		HTTPStatus: http.StatusRequestEntityTooLarge,
		Code:       "sync_quota_exceeded",
		Message:    "云空间容量已满，请先清理回收站或扩容",
		Data: &service.CloudSyncQuotaExceededData{
			QuotaBytes:     100 * 1024 * 1024 * 1024,
			UsedBytes:      99 * 1024 * 1024 * 1024,
			RequestedBytes: 2 * 1024 * 1024 * 1024,
			RemainingBytes: 1 * 1024 * 1024 * 1024,
		},
	}
	recordCloudSyncLimitLog(buyer.Id, "", quotaErr)
	recordCloudSyncLimitLog(buyer.Id, "", quotaErr) // debounced!
	// Same user but team space is NOT debounced
	recordCloudSyncLimitLog(buyer.Id, "team_demo_01", quotaErr)
	// Same user & personal space but different error code is NOT debounced
	dlErr := &service.CloudSyncError{
		HTTPStatus: http.StatusTooManyRequests,
		Code:       "sync_download_quota_exceeded",
		Message:    "本月下载流量已用尽",
		Data: &service.CloudSyncDownloadQuotaExceededData{
			MonthlyLimitBytes: 500 * 1024 * 1024 * 1024,
			UsedBytes:         500 * 1024 * 1024 * 1024,
			RequestedBytes:    50 * 1024 * 1024,
			UsageMonth:        "2026-12",
		},
	}
	recordCloudSyncLimitLog(buyer.Id, "", dlErr)

	// 4. Verify stored logs
	var logs []model.Log
	require.NoError(t, db.Order("id asc").Find(&logs).Error)
	require.Len(t, logs, 5)

	// Check Pro purchase row
	require.Equal(t, model.LogTypeTopup, logs[0].Type)
	require.Equal(t, 0, logs[0].Quota)
	require.Equal(t, model.WalletMarketEnterprise, logs[0].Market)
	require.Contains(t, logs[0].Content, "BTM202612130001")
	require.Contains(t, logs[0].Content, "实付 ¥29.90")
	require.Contains(t, logs[0].Content, "100 GB")
	other0, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	require.Equal(t, logCategoryBeefTVMembershipPurchase, other0["category"])
	require.EqualValues(t, 2990, other0["amount_fen"])

	// Check seat expansion row
	require.Equal(t, model.LogTypeTopup, logs[1].Type)
	require.Contains(t, logs[1].Content, "增购 3 席位")
	require.Contains(t, logs[1].Content, "实付 ¥149.70")
	require.Contains(t, logs[1].Content, "8 席位")

	// Check 3 limit logs (1 debounced away) with error_code & quota payload
	for _, row := range logs[2:] {
		require.Equal(t, model.LogTypeManage, row.Type)
		require.Equal(t, model.WalletMarketEnterprise, row.Market)
		other, parseErr := common.StrToMap(row.Other)
		require.NoError(t, parseErr)
		require.Equal(t, logCategoryBeefTVCloudSyncLimit, other["category"])
		require.NotEmpty(t, other["error_code"])
	}
	limitOther0, err := common.StrToMap(logs[2].Other)
	require.NoError(t, err)
	require.Equal(t, "sync_quota_exceeded", limitOther0["error_code"])
	require.EqualValues(t, 100*1024*1024*1024, limitOther0["quota_bytes"])
	require.EqualValues(t, 99*1024*1024*1024, limitOther0["used_bytes"])
	require.Contains(t, logs[2].Content, "已用 99 GB / 上限 100 GB")

	// 4b. Token-bound team key without team_id query/header must attribute limit log to team space
	resetCloudSyncLimitLogDebounceForTest()
	tokenReq := httptest.NewRequest(http.MethodPost, "/v1/beeftv/sync/blobs/presign-upload", nil)
	tokenW := httptest.NewRecorder()
	tokenCtx, _ := gin.CreateTestContext(tokenW)
	tokenCtx.Request = tokenReq
	tokenCtx.Set("id", buyer.Id)
	tokenCtx.Set(string(constant.ContextKeyTeamPublicId), "team_bound_99")
	writeCloudSyncError(tokenCtx, quotaErr)
	require.Equal(t, http.StatusRequestEntityTooLarge, tokenW.Code)
	var latest model.Log
	require.NoError(t, db.Order("id desc").First(&latest).Error)
	latestOther, err := common.StrToMap(latest.Other)
	require.NoError(t, err)
	require.Equal(t, "team", latestOther["space_type"])
	require.Equal(t, "team_bound_99", latestOther["team_public_id"])
	require.Contains(t, latest.Content, "team_bound_99")

	// Verify UTF-8 truncation helper never splits multibyte runes or exceeds maxBytes
	longCN := "恢复自 v1 " + strings.Repeat("云同步测试文案", 60)
	truncated := truncateAuditTextUTF8(longCN, 240)
	require.LessOrEqual(t, len(truncated), 240)
	require.True(t, strings.HasPrefix(truncated, "恢复自 v1 "))

	// 5. Verify HTTP /api/log/?view=overview returns all 5 logs while view=requests returns 0
	r := gin.New()
	r.Use(middleware.SiteContext())
	r.GET("/api/log/", GetAllLogs)
	r.GET("/api/log/self/", func(c *gin.Context) {
		c.Set("id", buyer.Id)
		GetUserLogs(c)
	})

	fetchCount := func(path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "beeftv.cn"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var parsed struct {
			Success bool `json:"success"`
			Data    struct {
				Total int `json:"total"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
		require.True(t, parsed.Success)
		return parsed.Data.Total
	}

	require.Equal(t, 6, fetchCount("/api/log/?view=overview&market=enterprise&type=0"))
	require.Equal(t, 0, fetchCount("/api/log/?view=requests&market=enterprise&type=0"))
	require.Equal(t, 2, fetchCount("/api/log/?view=overview&market=enterprise&type=1"))
	require.Equal(t, 4, fetchCount("/api/log/?view=overview&market=enterprise&type=3"))
	require.Equal(t, 6, fetchCount("/api/log/self/?view=overview&type=0"))
	require.Equal(t, 0, fetchCount("/api/log/self/?view=requests&type=0"))

	// Verify debounce expires after window
	require.True(t, shouldEmitCloudSyncLimitLog("k1", time.Now().Unix()))
	require.False(t, shouldEmitCloudSyncLimitLog("k1", time.Now().Unix()))
	require.True(t, shouldEmitCloudSyncLimitLog("k2", 1000))
	require.False(t, shouldEmitCloudSyncLimitLog("k2", 1200))
	require.True(t, shouldEmitCloudSyncLimitLog("k2", 1000+cloudSyncLimitLogDebounceSec))
}
