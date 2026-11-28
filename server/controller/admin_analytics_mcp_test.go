package controller

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAnalyticsMCPTestDB(t *testing.T) (int, int) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserWallet{},
		&model.Token{},
		&model.Channel{},
		&model.QuotaData{},
		&model.Log{},
		&model.Task{},
		&model.TopUp{},
		&model.AnalyticsEvent{},
		&model.AnalyticsUserAttribution{},
		&model.BusinessCostEntry{},
		&model.PaymentTransaction{},
		&model.PaymentEvent{},
		&model.GEOObservation{},
		&model.Redemption{},
		&model.UserRechargeDiscount{},
		&model.UserSubscription{},
		&model.SubscriptionPlan{},
		&model.SubscriptionOrder{},
		&model.SubscriptionRenewalCycle{},
		&model.SubscriptionRenewalAction{},
		&model.SubscriptionBonusClaim{},
		&model.PromotionClaim{},
		&model.GlobalTesterClaim{},
		&model.GlobalTesterGrant{},
		&model.AffiliateAward{},
		&model.AffiliateTransfer{},
		&model.AffiliateWithdrawal{},
		&model.AffiliateManualCredit{},
		&model.AffiliateFirstTopupReward{},
		&model.AffiliateWallet{},
		&model.AffiliateRateOverride{},
		&model.AffiliateAdminRefundFact{},
	))

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldSQLite, oldPG := common.UsingSQLite, common.UsingPostgreSQL
	model.DB = db
	model.LOG_DB = db
	common.UsingSQLite = true
	common.UsingPostgreSQL = false
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.UsingSQLite = oldSQLite
		common.UsingPostgreSQL = oldPG
	})

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	now := time.Now().In(loc)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, loc)
	ts := todayStart.Unix()

	accessTok := "CANARY_USER_ACCESS_TOKEN_32CHARS"
	alice := &model.User{
		Username:    "alice_creator",
		DisplayName: "Alice",
		Email:       "alice@example.com",
		Password:    "CANARY_USER_PASSWORD_HASH",
		AccessToken: &accessTok,
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "企业",
		Quota:       500000,
		UsedQuota:   100000,
		AffCode:     "ALICE1",
		Remark:      "VIP studio",
	}
	require.NoError(t, db.Create(alice).Error)
	bob := &model.User{
		Username:    "bob_studio",
		DisplayName: "Bob",
		Email:       "bob@example.com",
		Password:    "CANARY_BOB_PASSWORD_HASH",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "企业",
		AffCode:     "BOB002",
	}
	require.NoError(t, db.Create(bob).Error)

	require.NoError(t, db.Create(&model.UserWallet{
		UserID:       alice.Id,
		Market:       model.WalletMarketEnterprise,
		Quota:        50_000_000,  // 100 CNY
		UsedQuota:    125_000_000, // 250 CNY
		RequestCount: 42,
	}).Error)
	require.NoError(t, db.Create(&model.UserWallet{
		UserID:       bob.Id,
		Market:       model.WalletMarketEnterprise,
		Quota:        10_000_000, // 20 CNY
		UsedQuota:    25_000_000, // 50 CNY
		RequestCount: 10,
	}).Error)

	headerSecret := `{"Authorization":"Bearer CANARY_HEADER_SECRET"}`
	settingSecret := `{"secret_key":"CANARY_SETTING_SECRET"}`
	paramSecret := `{"api_secret":"CANARY_PARAM_SECRET"}`
	chTag := "volc-prod"
	chRemark := "Primary Seedance channel"
	ch := &model.Channel{
		Name:                "Volcengine-Seedance",
		Type:                1,
		Key:                 "CANARY_CHANNEL_API_KEY",
		Status:              common.ChannelStatusEnabled,
		Group:               "企业",
		Models:              "seedance-2.0-fast,seedream-5-0",
		ResponseTime:        320,
		CreatedTime:         ts - 86400,
		UsedQuotaEnterprise: 150_000_000,
		Tag:                 &chTag,
		Remark:              &chRemark,
		HeaderOverride:      &headerSecret,
		Setting:             &settingSecret,
		ParamOverride:       &paramSecret,
		Other:               "CANARY_OTHER_SECRET",
		OtherInfo:           "CANARY_OTHER_INFO_SECRET",
	}
	require.NoError(t, db.Create(ch).Error)

	require.NoError(t, db.Create(&model.QuotaData{
		UserID:    alice.Id,
		Username:  alice.Username,
		ModelName: "seedance-2.0-fast",
		CreatedAt: ts,
		Count:     10,
		Quota:     5_000_000, // 10 CNY
		TokenUsed: 12000,
		Market:    model.WalletMarketEnterprise,
	}).Error)
	require.NoError(t, db.Create(&model.QuotaData{
		UserID:    bob.Id,
		Username:  bob.Username,
		ModelName: "seedream-5-0",
		CreatedAt: ts + 3600,
		Count:     5,
		Quota:     2_500_000, // 5 CNY
		TokenUsed: 3000,
		Market:    model.WalletMarketEnterprise,
	}).Error)

	require.NoError(t, db.Create(&model.Log{
		UserId:           alice.Id,
		Username:         alice.Username,
		CreatedAt:        ts + 60,
		Type:             model.LogTypeConsume,
		ModelName:        "seedance-2.0-fast",
		ChannelId:        ch.Id,
		Quota:            5_000_000,
		PromptTokens:     8000,
		CompletionTokens: 4000,
		UseTime:          12,
		Group:            "企业",
		RequestId:        "req-ok-001",
		Market:           model.WalletMarketEnterprise,
		Content:          "ok",
	}).Error)
	require.NoError(t, db.Create(&model.Log{
		UserId:    bob.Id,
		Username:  bob.Username,
		CreatedAt: ts + 120,
		Type:      model.LogTypeError,
		ModelName: "seedance-2.0-fast",
		ChannelId: ch.Id,
		Group:     "企业",
		RequestId: "req-err-001",
		Market:    model.WalletMarketEnterprise,
		Content:   "upstream 502 bad gateway from media bridge",
	}).Error)

	require.NoError(t, db.Create(&model.Task{
		SiteMarket: model.WalletMarketEnterprise,
		TaskID:     "task-ok-1",
		Platform:   constant.TaskPlatform("doubao"),
		UserId:     alice.Id,
		Group:      "企业",
		ChannelId:  ch.Id,
		Quota:      2_000_000,
		Action:     "video",
		Status:     model.TaskStatusSuccess,
		SubmitTime: ts,
		StartTime:  ts + 2,
		FinishTime: ts + 42,
		CreatedAt:  ts,
		UpdatedAt:  ts + 42,
		Properties: model.Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: model.TaskPrivateData{
			Key:          "CANARY_TASK_PRIVATE_KEY",
			WalletMarket: model.WalletMarketEnterprise,
		},
	}).Error)
	require.NoError(t, db.Create(&model.Task{
		SiteMarket: model.WalletMarketEnterprise,
		TaskID:     "task-fail-1",
		Platform:   constant.TaskPlatform("doubao"),
		UserId:     bob.Id,
		Group:      "企业",
		ChannelId:  ch.Id,
		Quota:      0,
		Action:     "video",
		Status:     model.TaskStatusFailure,
		FailReason: "invalid reference image url (502)",
		SubmitTime: ts + 100,
		StartTime:  ts + 101,
		FinishTime: ts + 111,
		CreatedAt:  ts + 100,
		UpdatedAt:  ts + 111,
		Properties: model.Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: model.TaskPrivateData{
			Key:              "CANARY_TASK_PRIVATE_KEY_2",
			FailureErrorCode: "reference_fetch_502",
			WalletMarket:     model.WalletMarketEnterprise,
		},
	}).Error)

	// Mix CNY Epay order + USD international card order (anyway) + pending order.
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        alice.Id,
		Amount:        100,
		Money:         100,
		TradeNo:       "BEEFTV_ORDER_20261128_001",
		PaymentMethod: "wxpay",
		CreateTime:    ts,
		CompleteTime:  ts + 15,
		Status:        common.TopUpStatusSuccess,
		ProductType:   model.TopUpProductTypeEnterpriseCredit,
		ProductName:   "企业额度充值",
		BonusQuota:    5_000_000,
	}).Error)
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        alice.Id,
		Amount:        36_000_000, // quota units for enterprise-card-credit
		Money:         10,         // USD
		TradeNo:       "BEEFTV_ANYWAY_20261128_003",
		PaymentMethod: "anyway",
		CreateTime:    ts + 20,
		CompleteTime:  ts + 25,
		Status:        common.TopUpStatusSuccess,
		ProductType:   model.TopUpProductTypeEnterpriseCredit,
		ProductKey:    "enterprise-card-credit",
		ProductName:   "国际银行卡充值",
	}).Error)
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        bob.Id,
		Amount:        50,
		Money:         50,
		TradeNo:       "BEEFTV_ORDER_20261128_002",
		PaymentMethod: "alipay",
		CreateTime:    ts + 30,
		Status:        common.TopUpStatusPending,
		ProductType:   model.TopUpProductTypeEnterpriseCredit,
	}).Error)

	return alice.Id, ch.Id
}

func callAnalyticsMCP(t *testing.T, srv *httptest.Server, rpcPayload map[string]any) (int, http.Header, string) {
	t.Helper()
	raw, err := json.Marshal(rpcPayload)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, srv.URL, bytes.NewReader(raw))
	require.NoError(t, err)
	req.Host = "beeftv.cn"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, resp.Header, string(body)
}

func TestAdminAnalyticsMCPAllToolsAndZeroSecretLeakage(t *testing.T) {
	aliceID, chID := setupAnalyticsMCPTestDB(t)
	srv := httptest.NewServer(NewAdminAnalyticsMCPHandler())
	t.Cleanup(srv.Close)

	// 1. Initialize handshake behind loopback proxy with public Host + verify no-store header.
	code, hdr, body := callAnalyticsMCP(t, srv, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "codex-test", "version": "1.0"},
		},
	})
	require.Equal(t, http.StatusOK, code, "body=%s", body)
	require.Contains(t, body, `"name":"beeftv-analytics"`)
	require.Equal(t, "no-store, no-transform", hdr.Get("Cache-Control"))
	require.Equal(t, "noindex, nofollow", hdr.Get("X-Robots-Tag"))

	// 2. tools/list contains all 9 tools and marks every tool readOnlyHint=true.
	code, _, body = callAnalyticsMCP(t, srv, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	require.Equal(t, http.StatusOK, code, "body=%s", body)
	expectedTools := []string{
		"get_model_usage_timeseries",
		"get_user_usage_ranking",
		"get_business_summary",
		"get_business_overview_details",
		"get_business_journey",
		"query_usage_logs",
		"query_media_tasks",
		"query_topups",
		"query_users_and_channels",
	}
	for _, name := range expectedTools {
		require.Contains(t, body, `"`+name+`"`)
	}
	require.Contains(t, body, `"readOnlyHint":true`)

	canaries := []string{
		"CANARY_USER_PASSWORD_HASH",
		"CANARY_BOB_PASSWORD_HASH",
		"CANARY_USER_ACCESS_TOKEN_32CHARS",
		"CANARY_CHANNEL_API_KEY",
		"CANARY_HEADER_SECRET",
		"CANARY_SETTING_SECRET",
		"CANARY_PARAM_SECRET",
		"CANARY_OTHER_SECRET",
		"CANARY_OTHER_INFO_SECRET",
		"CANARY_TASK_PRIVATE_KEY",
		"CANARY_TASK_PRIVATE_KEY_2",
	}

	assertNoCanaries := func(t *testing.T, toolName, respBody string) {
		t.Helper()
		for _, c := range canaries {
			require.NotContains(t, respBody, c, "tool %s leaked secret %s", toolName, c)
		}
	}

	// 3. Exercise every tool and verify operational facts, currency separation, SQL JOIN safety, and zero secrets.
	toolCalls := []struct {
		name      string
		args      map[string]any
		mustMatch []string
	}{
		{
			name:      "get_model_usage_timeseries",
			args:      map[string]any{"range": "today", "granularity": "hour"},
			mustMatch: []string{"seedance-2.0-fast", "seedream-5-0", `"amount":15`, `"currency":"CNY"`, `"requests":15`},
		},
		{
			name:      "get_user_usage_ranking",
			args:      map[string]any{"range": "today", "include_daily_top_n": 2},
			mustMatch: []string{"alice_creator", "alice@example.com", `"enterprise_balance_cny":100`, `"top_model":"seedance-2.0-fast"`, `"daily_series":`},
		},
		{
			name:      "get_business_summary",
			args:      map[string]any{"range": "today", "market": "enterprise"},
			mustMatch: []string{`"topup_money_cny":100`, `"topup_money_usd":10`},
		},
		{
			name:      "get_business_overview_details",
			args:      map[string]any{"range": "today", "sections": []string{"funnel", "users", "renewals", "activities"}},
			mustMatch: []string{`"funnel":`, `"users":`, `"renewals":`, `"activities":`},
		},
		{
			name:      "get_business_journey",
			args:      map[string]any{"range": "today", "mode": "summary", "market": "enterprise", "cohort": "visit"},
			mustMatch: []string{`"mode":"summary"`},
		},
		{
			name:      "get_business_journey",
			args:      map[string]any{"range": "today", "mode": "insights", "market": "enterprise"},
			mustMatch: []string{`"mode":"insights"`},
		},
		{
			name:      "get_business_journey",
			args:      map[string]any{"range": "today", "mode": "timeline", "market": "enterprise", "user_id": aliceID},
			mustMatch: []string{`"mode":"timeline"`},
		},
		{
			name:      "query_usage_logs",
			args:      map[string]any{"range": "today", "mode": "list"},
			mustMatch: []string{"alice_creator", "req-ok-001", "req-err-001", "upstream 502 bad gateway"},
		},
		{
			name:      "query_usage_logs",
			args:      map[string]any{"range": "today", "mode": "error_breakdown"},
			mustMatch: []string{`"total_errors":1`, "Volcengine-Seedance", "upstream 502 bad gateway"},
		},
		{
			name:      "query_usage_logs",
			args:      map[string]any{"range": "today", "mode": "stat"},
			mustMatch: []string{`"stat_amount":10`, `"currency":"CNY"`},
		},
		{
			name:      "query_media_tasks",
			args:      map[string]any{"range": "today", "channel_id": chID, "include_items": true},
			mustMatch: []string{`"total_tasks":2`, `"success_tasks":1`, `"failure_tasks":1`, `"success_rate_pct":50`, "invalid reference image url (502)", "alice_creator", "bob_studio"},
		},
		{
			// Exact task_id lookup without date filter must scope BOTH summary and items strictly to that task.
			name:      "query_media_tasks",
			args:      map[string]any{"task_id": "task-ok-1"},
			mustMatch: []string{`"total_tasks":1`, `"success_tasks":1`, `"total_items":1`, `"task_id":"task-ok-1"`},
		},
		{
			// Currency separation: wxpay 100 CNY + anyway 10 USD must NEVER mix into one bucket.
			name:      "query_topups",
			args:      map[string]any{"range": "today", "include_items": true},
			mustMatch: []string{`"total_orders":3`, `"success_orders":2`, `"success_money_cny":100`, `"success_money_usd":10`, "BEEFTV_ORDER_20261128_001", "BEEFTV_ANYWAY_20261128_003", "alice@example.com"},
		},
		{
			// Regression: LEFT JOIN user_wallets + market=enterprise + numeric keyword MUST NOT fail with ambiguous id!
			name:      "query_users_and_channels",
			args:      map[string]any{"target": "users", "market": "enterprise", "sort_by": "enterprise_used", "keyword": "1"},
			mustMatch: []string{"alice_creator", "alice@example.com", "VIP studio", `"enterprise_balance_cny":100`},
		},
		{
			// Regression: case-insensitive channel search + exact group match.
			name:      "query_users_and_channels",
			args:      map[string]any{"target": "channels", "keyword": "volcengine", "group": "企业"},
			mustMatch: []string{"Volcengine-Seedance", "volc-prod"},
		},
	}

	for i, tc := range toolCalls {
		code, hdr, body := callAnalyticsMCP(t, srv, map[string]any{
			"jsonrpc": "2.0",
			"id":      100 + i,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      tc.name,
				"arguments": tc.args,
			},
		})
		require.Equal(t, http.StatusOK, code, "tool=%s body=%s", tc.name, body)
		require.Equal(t, "no-store, no-transform", hdr.Get("Cache-Control"))
		require.NotContains(t, body, `"isError":true`, "tool=%s returned error: %s", tc.name, body)
		for _, want := range tc.mustMatch {
			require.Contains(t, body, want, "tool=%s body=%s", tc.name, body)
		}
		assertNoCanaries(t, tc.name, body)
	}

	// 4. Security regression: task_id MUST NEVER match Task.PrivateData.Key (no credential oracle!).
	code, _, body = callAnalyticsMCP(t, srv, map[string]any{
		"jsonrpc": "2.0",
		"id":      800,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "query_media_tasks",
			"arguments": map[string]any{
				"task_id":       "CANARY_TASK_PRIVATE_KEY",
				"include_items": true,
			},
		},
	})
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `"total_tasks":0`)
	require.NotContains(t, body, `"task-ok-1"`)
	assertNoCanaries(t, "query_media_tasks_oracle", body)

	// 5. Validation errors: hourly > 31d, incompatible log_type in stat mode, page>1 in timeline, invalid sort_by.
	errorCases := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "get_model_usage_timeseries",
			args: map[string]any{"start_date": "2026-01-01", "end_date": "2026-03-01", "granularity": "hour"},
			want: "31 days",
		},
		{
			name: "query_usage_logs",
			args: map[string]any{"range": "today", "mode": "stat", "log_type": "error"},
			want: "consume and refund",
		},
		{
			name: "get_business_journey",
			args: map[string]any{"range": "today", "mode": "timeline", "user_id": aliceID, "page": 2},
			want: "cursor",
		},
		{
			name: "query_users_and_channels",
			args: map[string]any{"target": "users", "sort_by": "invalid_col"},
			want: "invalid sort_by",
		},
	}
	for i, ec := range errorCases {
		code, _, body := callAnalyticsMCP(t, srv, map[string]any{
			"jsonrpc": "2.0",
			"id":      900 + i,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      ec.name,
				"arguments": ec.args,
			},
		})
		require.Equal(t, http.StatusOK, code)
		require.Contains(t, body, `"isError":true`, "case=%s body=%s", ec.name, body)
		require.Contains(t, body, ec.want, "case=%s body=%s", ec.name, body)
	}
}
