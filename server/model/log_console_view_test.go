package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestConsoleOverviewLogsFoldTasksAndKeepTopupManage(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &Channel{}))

	task := Task{
		TaskID:    "vid-overview-1",
		UserId:    7,
		ChannelId: 301,
		Group:     "企业",
		Quota:     40,
		Status:    TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			WalletMarket:     WalletMarketEnterprise,
			TokenId:          12,
			FundingRequestID: "vid-overview-1",
			BillingState:     TaskBillingSettled,
		},
	}
	require.NoError(t, db.Create(&task).Error)

	videoOther := common.MapToJsonStr(map[string]interface{}{"video_submission": true, "task_id": "vid-overview-1"})
	reserveKey := "video-reserve:vid-overview-1"
	acceptKey := "video-accept:vid-overview-1"
	terminalKey := "video-terminal:vid-overview-1"
	require.NoError(t, db.Create(&Log{
		UserId: 7, Username: "alice", ChannelId: 301, TokenId: 12, Group: "企业", Market: WalletMarketEnterprise,
		CreatedAt: 1000, RequestId: "vid-overview-1", Type: LogTypeConsume, Quota: 100, Other: videoOther, BillingKey: &reserveKey,
	}).Error)
	require.NoError(t, db.Create(&Log{
		UserId: 7, Username: "alice", ChannelId: 301, TokenId: 12, Group: "企业", Market: WalletMarketEnterprise,
		CreatedAt: 1001, RequestId: "vid-overview-1", Type: LogTypeConsume, Quota: 0, Other: videoOther, BillingKey: &acceptKey,
	}).Error)
	require.NoError(t, db.Create(&Log{
		UserId: 7, Username: "alice", ChannelId: 301, TokenId: 12, Group: "企业", Market: WalletMarketEnterprise,
		CreatedAt: 1002, RequestId: "vid-overview-1", Type: LogTypeRefund, Quota: 60, Other: videoOther, BillingKey: &terminalKey,
	}).Error)

	// Non-consume activity logs that must appear in view=overview
	require.NoError(t, db.Create(&Log{
		UserId: 7, Username: "alice", Market: WalletMarketEnterprise,
		CreatedAt: 1010, Type: LogTypeTopup, Quota: 0,
		Content: "微信支付完成会员订单 BTM20261213001（Pro 会员 · 按月 · 个人空间，实付 ¥29.90）",
		Other:   `{"category":"beeftv_membership_purchase","amount_fen":2990}`,
	}).Error)
	require.NoError(t, db.Create(&Log{
		UserId: 7, Username: "alice", Market: WalletMarketEnterprise,
		CreatedAt: 1020, Type: LogTypeManage, Quota: 0,
		Content: "云空间删除画布（c-1，版本 v3，已移入回收站，个人空间）",
		Other:   `{"category":"beeftv_cloud_sync","action":"delete_canvas"}`,
	}).Error)
	require.NoError(t, db.Create(&Log{
		UserId: 7, Username: "alice", Market: WalletMarketEnterprise,
		CreatedAt: 1030, Type: LogTypeSystem, Quota: 0,
		Content: "系统维护通知",
	}).Error)

	// Admin view=overview with type=0 returns folded consume receipt + topup + manage + system (4 rows, NOT 6 raw rows).
	adminRows, adminTotal, err := GetAllConsoleLogs(LogTypeUnknown, 0, 0, "", "", "", 0, 20, 0, "", "", false, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 4, adminTotal)
	require.Len(t, adminRows, 4)

	typesSeen := map[int]int{}
	for _, row := range adminRows {
		typesSeen[row.Type]++
		if row.Type == LogTypeConsume {
			require.Equal(t, 40, row.Quota, "async video task receipt must still be folded to net 40")
		}
	}
	require.Equal(t, map[int]int{
		LogTypeConsume: 1,
		LogTypeTopup:   1,
		LogTypeManage:  1,
		LogTypeSystem:  1,
	}, typesSeen)

	// User view=overview with type=0 behaves identically and strips admin fields.
	userRows, userTotal, err := GetUserConsoleLogs(7, LogTypeUnknown, 0, 0, "", "", 0, 20, "", "", false, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 4, userTotal)
	require.Len(t, userRows, 4)

	// Filtering type=Consume on view=overview returns only the folded consume receipt.
	consumeRows, consumeTotal, err := GetAllConsoleLogs(LogTypeConsume, 0, 0, "", "", "", 0, 20, 0, "", "", false, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 1, consumeTotal)
	require.Len(t, consumeRows, 1)
	require.Equal(t, 40, consumeRows[0].Quota)

	// Legacy view=requests contract stays unchanged (excludes topup / manage / system).
	reqRows, reqTotal, err := GetUserUsageLogs(7, LogTypeUnknown, 0, 0, "", "", 0, 20, "", "", false, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 1, reqTotal)
	require.Len(t, reqRows, 1)
	require.Equal(t, LogTypeConsume, reqRows[0].Type)

	// Admin view=overview hides same-owner/same-request error rows paired with a video-reserve row,
	// while keeping unrelated error rows (and another user's error row reusing the same request_id).
	require.NoError(t, db.Create(&Log{
		UserId: 7, Username: "alice", Market: WalletMarketEnterprise,
		CreatedAt: 1003, RequestId: "vid-overview-1", Type: LogTypeError, Quota: 0,
		Content: "paired video submission error",
	}).Error)
	require.NoError(t, db.Create(&Log{
		UserId: 7, Username: "alice", Market: WalletMarketEnterprise,
		CreatedAt: 1004, RequestId: "unrelated-err-1", Type: LogTypeError, Quota: 0,
		Content: "unrelated error",
	}).Error)
	require.NoError(t, db.Create(&Log{
		UserId: 8, Username: "bob", Market: WalletMarketEnterprise,
		CreatedAt: 1005, RequestId: "vid-overview-1", Type: LogTypeError, Quota: 0,
		Content: "different user error",
	}).Error)

	adminErrRows, adminErrTotal, err := GetAllConsoleLogs(LogTypeUnknown, 0, 0, "", "", "", 0, 20, 0, "", "", false, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 6, adminErrTotal)
	require.Len(t, adminErrRows, 6)
	var errContents []string
	for _, row := range adminErrRows {
		if row.Type == LogTypeError {
			errContents = append(errContents, row.Content)
		}
	}
	require.ElementsMatch(t, []string{"unrelated error", "different user error"}, errContents)
}

func TestBusinessAnalyticsIncludesBeefTVMembershipOrders(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&TopUp{}, &PaymentTransaction{}, &SubscriptionPlan{}, &SubscriptionOrder{}, &BeefTVMembershipOrder{}))

	domPlan := &SubscriptionPlan{
		Title:         "基础月卡",
		PriceAmount:   30,
		Currency:      "CNY",
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		Enabled:       true,
		TotalAmount:   1000,
	}
	require.NoError(t, db.Create(domPlan).Error)

	now := time.Now().Unix()
	require.NoError(t, db.Create(&SubscriptionOrder{
		UserId: 10, PlanId: domPlan.Id, TradeNo: "dom-sub-1", PaymentMethod: "alipay",
		Money: 30, Status: common.TopUpStatusSuccess, CompleteTime: now - 100,
	}).Error)
	require.NoError(t, db.Create(&BeefTVMembershipOrder{
		TradeNo: "bt-pro-1", UserID: 20, Action: BeefTVMembershipOrderActionSubscribe,
		PlanCode: BeefTVPlanPro, PlanName: "Pro 会员", BillingCycle: BeefTVBillingCycleMonthly,
		AmountFen: 2990, Money: 29.9, PaymentMethod: "wechat_native",
		Status: common.TopUpStatusSuccess, CompleteTime: now - 90,
	}).Error)
	require.NoError(t, db.Create(&BeefTVMembershipOrder{
		TradeNo: "bt-seats-1", UserID: 20, Action: BeefTVMembershipOrderActionAddSeats,
		PlanCode: BeefTVPlanStudio, PlanName: "Studio 团队版", BillingCycle: BeefTVBillingCycleMonthly,
		AddSeats: 2, AmountFen: 9900, Money: 99, PaymentMethod: "alipay_direct",
		Status: common.TopUpStatusSuccess, CompleteTime: now - 80,
	}).Error)
	// Pending order must be ignored everywhere
	require.NoError(t, db.Create(&BeefTVMembershipOrder{
		TradeNo: "bt-pending-1", UserID: 20, Action: BeefTVMembershipOrderActionSubscribe,
		PlanCode: BeefTVPlanPro, PlanName: "Pro 会员", BillingCycle: BeefTVBillingCycleMonthly,
		AmountFen: 2990, Money: 29.9, PaymentMethod: "wechat_native",
		Status: common.TopUpStatusPending, CompleteTime: 0,
	}).Error)

	start := now - 200
	end := now

	// Enterprise scope sees only BeefTV membership orders
	entSub, err := businessSubscriptionsBetween(start, end, BusinessMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 2, entSub.Count)
	require.InDelta(t, 128.90, entSub.MoneyCNY, 0.0001)
	require.Len(t, entSub.Plans, 2)

	// Domestic scope sees only legacy subscription orders
	domSub, err := businessSubscriptionsBetween(start, end, BusinessMarketDomestic)
	require.NoError(t, err)
	require.EqualValues(t, 1, domSub.Count)
	require.InDelta(t, 30.0, domSub.MoneyCNY, 0.0001)

	// Global scope sees neither
	globSub, err := businessSubscriptionsBetween(start, end, BusinessMarketGlobal)
	require.NoError(t, err)
	require.Zero(t, globSub.Count)

	// Consolidated merges both
	allSub, err := businessSubscriptionsBetween(start, end, BusinessMarketConsolidated)
	require.NoError(t, err)
	require.EqualValues(t, 3, allSub.Count)
	require.InDelta(t, 158.90, allSub.MoneyCNY, 0.0001)

	// Payment breakdown in enterprise includes beeftv_membership payment methods
	entPay, err := businessPaymentBreakdown(start, end, 7.2, BusinessMarketEnterprise)
	require.NoError(t, err)
	payMap := map[string]float64{}
	for _, item := range entPay {
		payMap[item.Key] = item.AmountCNY
	}
	require.InDelta(t, 29.90, payMap["beeftv_membership:wechat_native"], 0.0001)
	require.InDelta(t, 99.00, payMap["beeftv_membership:alipay_direct"], 0.0001)

	// Journey payments include BeefTV membership purchases in enterprise & consolidated, exclude in domestic
	entJourney, err := loadJourneyPayments([]int{20}, BusinessMarketEnterprise, now)
	require.NoError(t, err)
	require.Len(t, entJourney[20], 2)
	require.InDelta(t, 128.90, entJourney[20][0].cny+entJourney[20][1].cny, 0.0001)

	domJourney, err := loadJourneyPayments([]int{20}, BusinessMarketDomestic, now)
	require.NoError(t, err)
	require.Empty(t, domJourney[20])

	// Consolidated journey payments must not double-count legacy SubscriptionOrder mirrored into top_ups
	require.NoError(t, db.Create(&TopUp{
		UserId: 10, Amount: 30, Money: 30, TradeNo: "dom-sub-1",
		PaymentMethod: "alipay", Status: common.TopUpStatusSuccess, CompleteTime: now - 100,
	}).Error)
	consJourney, err := loadJourneyPayments([]int{10, 20}, BusinessMarketConsolidated, now)
	require.NoError(t, err)
	require.Len(t, consJourney[10], 1, "mirrored legacy subscription topup must only be counted once")
	require.InDelta(t, 30.0, consJourney[10][0].cny, 0.0001)
	require.Len(t, consJourney[20], 2)
}

func TestCountAllLogsByExclusionMatchesRowFilter(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}, &Channel{}))
	// Non-postgres dialect must be a safe no-op.
	require.NoError(t, EnsureLogQueryIndexesWithDB(nil))
	require.NoError(t, EnsureLogQueryIndexesWithDB(db))

	reserveKey := "video-reserve:t-res-1"
	acceptKey := "video-accept:t-res-1"
	terminalKey := "video-terminal:t-res-1"
	deliveryRefundKey := "video-delivery-refund:t-res-1"
	overlapKey := "video-terminal:t-overlap"

	seed := []*Log{
		// Plain consume (kept in all modes)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1000, RequestId: "plain-1", Type: LogTypeConsume, Quota: 10, Other: `{}`},
		// Consume with NULL other (must stay visible and NOT be excluded)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1010, RequestId: "null-other-consume", Type: LogTypeConsume, Quota: 12, Other: `PLACEHOLDER`},
		// Consume with NULL request_id (must stay visible)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1015, RequestId: "NULL_REQ", Type: LogTypeConsume, Quota: 13, Other: `{"task_id":"t-null","actual_quota":13}`},
		// Deferred usage row (excluded only when includeDeferred == false)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1020, RequestId: "def-1", Type: LogTypeConsume, Quota: 5, Other: `{"usage_deferred":true}`},
		// Legacy task adjustment row (excluded in overview/requests)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1030, RequestId: "leg-1", Type: LogTypeRefund, Quota: 4, Other: `{"task_id":"t-leg","actual_quota":6}`},
		// Video reserve receipt (kept)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1040, RequestId: "vid-1", Type: LogTypeConsume, Quota: 50, BillingKey: &reserveKey, Other: `{"is_task":true,"video_submission":true,"task_id":"t-res-1"}`},
		// Typed video adjustment rows (excluded in overview/requests)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1041, RequestId: "vid-1", Type: LogTypeConsume, Quota: 0, BillingKey: &acceptKey, Other: `{}`},
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1042, RequestId: "vid-1", Type: LogTypeRefund, Quota: 10, BillingKey: &terminalKey, Other: `{}`},
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1043, RequestId: "vid-1", Type: LogTypeRefund, Quota: 5, BillingKey: &deliveryRefundKey, Other: `{}`},
		// Overlapping exclusion row: deferred AND legacy task adj AND typed video adjustment (must be subtracted once, never 3x)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1050, RequestId: "vid-overlap", Type: LogTypeRefund, Quota: 1, BillingKey: &overlapKey, Other: `{"usage_deferred":true,"task_id":"t-ov","actual_quota":0}`},
		// Paired error row (excluded in overview/requests because user 1 has video-reserve on vid-1)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1060, RequestId: "vid-1", Type: LogTypeError, Quota: 0, Other: `{}`},
		// Different user error row reusing same request_id (kept)
		{UserId: 2, Username: "bob", Market: WalletMarketEnterprise, CreatedAt: 1065, RequestId: "vid-1", Type: LogTypeError, Quota: 0, Other: `{}`},
		// Unrelated error row (kept)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1070, RequestId: "err-other", Type: LogTypeError, Quota: 0, Other: `{}`},
		// Topup and system rows (kept in raw/overview, excluded in requests)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1080, RequestId: "", Type: LogTypeTopup, Quota: 100, Other: `{}`},
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1090, RequestId: "", Type: LogTypeSystem, Quota: 0, Other: `{}`},
		// Row with NULL other and type=4 (matches prod id=1803132)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1100, RequestId: "null-other-sys", Type: LogTypeSystem, Quota: 0, Other: `PLACEHOLDER_SYS`},
		// Row with NULL type while matching legacy task adjustment JSON (must be kept consistently)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1110, RequestId: "null-type-leg", Type: LogTypeConsume, Quota: 7, Other: `{"task_id":"t-null-type","actual_quota":7}`},
		// Row with NULL type while matching a user video-reserve request_id (must be kept consistently)
		{UserId: 1, Username: "alice", Market: WalletMarketEnterprise, CreatedAt: 1120, RequestId: "vid-1", Type: LogTypeError, Quota: 0, Other: `PLACEHOLDER_NULL_TYPE_VID`},
	}
	require.NoError(t, db.Create(&seed).Error)
	require.NoError(t, db.Exec(`UPDATE logs SET other = NULL WHERE request_id IN ('null-other-consume', 'null-other-sys')`).Error)
	require.NoError(t, db.Exec(`UPDATE logs SET request_id = NULL WHERE request_id = 'NULL_REQ'`).Error)
	require.NoError(t, db.Exec(`UPDATE logs SET type = NULL WHERE request_id = 'null-type-leg' OR other = 'PLACEHOLDER_NULL_TYPE_VID'`).Error)

	modes := []logViewMode{logViewRaw, logViewOverview, logViewRequests}
	logTypes := []int{LogTypeUnknown, LogTypeTopup, LogTypeConsume, LogTypeManage, LogTypeSystem, LogTypeError, LogTypeRefund}
	timeWindows := [][2]int64{
		{0, 0},
		{1010, 0},
		{0, 1065},
		{1000, 1120},
		{1020, 1070},
	}

	for _, mode := range modes {
		for _, lt := range logTypes {
			for _, includeDeferred := range []bool{false, true} {
				for _, win := range timeWindows {
					startTS, endTS := win[0], win[1]
					fastTotal, err := countAllLogsByExclusion(LOG_DB, lt, startTS, endTS, includeDeferred, mode)
					require.NoError(t, err)

					// Run unfiltered getAllLogs (uses fast count) and fetch all rows to verify total == len(rows).
					rows, total, err := getAllLogs(lt, startTS, endTS, "", "", "", 0, 100, 0, "", "", includeDeferred, mode)
					require.NoError(t, err)
					require.Equal(t, int64(len(rows)), fastTotal,
						"mode=%d type=%d includeDeferred=%v win=%v", mode, lt, includeDeferred, win)
					require.Equal(t, fastTotal, total)

					// Also verify filtered path (market=enterprise) matches exact same row set for this fixture.
					fRows, fTotal, err := getAllLogs(lt, startTS, endTS, "", "", "", 0, 100, 0, "", "", includeDeferred, mode, WalletMarketEnterprise)
					require.NoError(t, err)
					require.Equal(t, fastTotal, fTotal,
						"filtered mismatch mode=%d type=%d includeDeferred=%v win=%v", mode, lt, includeDeferred, win)
					require.Len(t, fRows, len(rows))
				}
			}
		}
	}
}
