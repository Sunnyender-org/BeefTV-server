package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestListAdminPaymentOrdersUnifiesTopUpsAndBeefTVMemberships(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&User{}, &TopUp{}, &BeefTVMembershipOrder{}))

	alice := &User{Username: "alice_orders", DisplayName: "Alice", Email: "alice@beeftv.cn", Password: "x", AffCode: "AO1"}
	bob := &User{Username: "bob_orders", DisplayName: "Bob", Email: "bob@beeftv.cn", Password: "x", AffCode: "BO1"}
	require.NoError(t, db.Create(alice).Error)
	require.NoError(t, db.Create(bob).Error)

	// Top-up orders across enterprise & domestic markets
	require.NoError(t, db.Create(&TopUp{
		UserId: alice.Id, Amount: 100, Money: 100, TradeNo: "WXT_ENT_100",
		PaymentMethod: "wechat_native", ProductType: TopUpProductTypeEnterpriseCredit,
		CreateTime: 1000, CompleteTime: 1005, Status: common.TopUpStatusSuccess,
	}).Error)
	require.NoError(t, db.Create(&TopUp{
		UserId: bob.Id, Amount: 50, Money: 50, TradeNo: "DOM_50",
		PaymentMethod: "alipay", ProductType: "",
		CreateTime: 1020, CompleteTime: 1025, Status: common.TopUpStatusSuccess,
	}).Error)

	// Standalone BeefTV membership orders (newest & middle timestamps)
	require.NoError(t, db.Create(&BeefTVMembershipOrder{
		TradeNo: "WXM_PRO_29", UserID: alice.Id, Action: BeefTVMembershipOrderActionSubscribe,
		PlanCode: BeefTVPlanPro, PlanName: "Pro 个人版", BillingCycle: BeefTVBillingCycleMonthly,
		AmountFen: 2900, Money: 29, PaymentMethod: "wechat_native",
		Status: common.TopUpStatusSuccess, CreateTime: 1030, CompleteTime: 1035,
	}).Error)
	require.NoError(t, db.Create(&BeefTVMembershipOrder{
		TradeNo: "ALM_SEATS_98", UserID: bob.Id, Action: BeefTVMembershipOrderActionAddSeats,
		PlanCode: BeefTVPlanStudio, PlanName: "Studio 团队版", BillingCycle: BeefTVBillingCycleMonthly,
		TeamPublicID: "team_s1", TeamName: "星图制作组", AddSeats: 2,
		AmountFen: 9800, Money: 98, PaymentMethod: "alipay_direct",
		Status: common.TopUpStatusSuccess, CreateTime: 1010, CompleteTime: 1015,
	}).Error)

	// 1. All orders sorted by create_time DESC across both tables + pagination + collision-free OrderKey
	page1, total, err := ListAdminPaymentOrders("", "", AdminPaymentOrderTypeAll, &common.PageInfo{Page: 1, PageSize: 2})
	require.NoError(t, err)
	require.EqualValues(t, 4, total)
	require.Len(t, page1, 2)
	require.Equal(t, "WXM_PRO_29", page1[0].TradeNo)
	require.Equal(t, TopUpProductTypeBeefTVMembership, page1[0].ProductType)
	require.Equal(t, "membership", page1[0].OrderSource)
	require.Equal(t, "membership:1", page1[0].OrderKey)
	require.InDelta(t, 29.0, page1[0].Money, 0.0001)
	require.Equal(t, "Pro 个人版 · 按月", page1[0].ProductName)
	require.Equal(t, "DOM_50", page1[1].TradeNo)
	require.Equal(t, "topup", page1[1].OrderSource)
	require.Equal(t, "topup:2", page1[1].OrderKey)

	page2, total2, err := ListAdminPaymentOrders("", "", AdminPaymentOrderTypeAll, &common.PageInfo{Page: 2, PageSize: 2})
	require.NoError(t, err)
	require.EqualValues(t, 4, total2)
	require.Len(t, page2, 2)
	require.Equal(t, "ALM_SEATS_98", page2[0].TradeNo)
	require.Equal(t, "Studio 团队版 · 增购 2 席位 · 星图制作组", page2[0].ProductName)
	require.Equal(t, "WXT_ENT_100", page2[1].TradeNo)
	require.Equal(t, "topup:1", page2[1].OrderKey)

	// 2. Order type filters + consistent create_time DESC ordering + keyword on membership branch
	memOnly, memTotal, err := ListAdminPaymentOrders("", "", AdminPaymentOrderTypeMembership, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 2, memTotal)
	require.Len(t, memOnly, 2)

	memKeyword, memKeywordTotal, err := ListAdminPaymentOrders("星图制作组", "", AdminPaymentOrderTypeMembership, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, memKeywordTotal)
	require.Len(t, memKeyword, 1)
	require.Equal(t, "ALM_SEATS_98", memKeyword[0].TradeNo)

	topOnly, topTotal, err := ListAdminPaymentOrders("", "", AdminPaymentOrderTypeTopup, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 2, topTotal)
	require.Len(t, topOnly, 2)
	require.Equal(t, "DOM_50", topOnly[0].TradeNo)
	require.Equal(t, "topup:2", topOnly[0].OrderKey)
	require.Equal(t, "WXT_ENT_100", topOnly[1].TradeNo)
	require.Equal(t, "topup:1", topOnly[1].OrderKey)

	// 3. Market filters: enterprise includes enterprise topups + memberships; domestic excludes memberships
	entRows, entTotal, err := ListAdminPaymentOrders("", WalletMarketEnterprise, AdminPaymentOrderTypeAll, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 3, entTotal)
	require.Len(t, entRows, 3)

	domRows, domTotal, err := ListAdminPaymentOrders("", WalletMarketDomestic, AdminPaymentOrderTypeAll, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, domTotal)
	require.Equal(t, "DOM_50", domRows[0].TradeNo)

	domMem, domMemTotal, err := ListAdminPaymentOrders("", WalletMarketDomestic, AdminPaymentOrderTypeMembership, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Zero(t, domMemTotal)
	require.Empty(t, domMem)

	// 4. Keyword search by trade_no, username, and team_name
	byTrade, byTradeTotal, err := ListAdminPaymentOrders("wxm_pro", "", AdminPaymentOrderTypeAll, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, byTradeTotal)
	require.Equal(t, "WXM_PRO_29", byTrade[0].TradeNo)

	byUser, byUserTotal, err := ListAdminPaymentOrders("alice_orders", "", AdminPaymentOrderTypeAll, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 2, byUserTotal)
	require.Len(t, byUser, 2)

	byTeam, byTeamTotal, err := ListAdminPaymentOrders("星图制作组", "", AdminPaymentOrderTypeAll, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, byTeamTotal)
	require.Equal(t, "ALM_SEATS_98", byTeam[0].TradeNo)

	// 5. Safety guardrail: ManualCompleteTopUp must never match or settle a membership order trade_no
	err = ManualCompleteTopUp("WXM_PRO_29")
	require.Error(t, err)
}

func TestListAdminPaymentOrdersPostgresDialectSQL(t *testing.T) {
	sqliteDB := setupConsumeLogTestDB(t)
	sqlDB, err := sqliteDB.DB()
	require.NoError(t, err)

	pgDB, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{
		DryRun:               true,
		DisableAutomaticPing: true,
	})
	require.NoError(t, err)

	type unifiedKey struct {
		Source     int   `gorm:"column:source"`
		RowID      int   `gorm:"column:row_id"`
		CreateTime int64 `gorm:"column:create_time"`
	}
	var keys []unifiedKey
	stmt := buildAdminPaymentOrdersUnionKeysQuery(pgDB, WalletMarketEnterprise, "sunny", &common.PageInfo{Page: 2, PageSize: 20}).
		Scan(&keys).Statement

	sqlStr := stmt.SQL.String()
	t.Logf("generated postgres SQL: %s (vars=%d)", sqlStr, len(stmt.Vars))
	require.NotEmpty(t, sqlStr)
	require.False(t, strings.Contains(sqlStr, "?"), "PostgreSQL SQL must not contain raw '?' placeholders: %s", sqlStr)
	require.NotEmpty(t, stmt.Vars)
	limitPlaceholder := fmt.Sprintf("LIMIT $%d OFFSET $%d", len(stmt.Vars)-1, len(stmt.Vars))
	require.Contains(t, sqlStr, limitPlaceholder, "PostgreSQL LIMIT/OFFSET must use sequential $N bind vars: %s", sqlStr)
	require.Equal(t, 20, stmt.Vars[len(stmt.Vars)-2])
	require.Equal(t, 20, stmt.Vars[len(stmt.Vars)-1])
}
