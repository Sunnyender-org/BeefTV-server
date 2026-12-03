package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestBuildBusinessSummaryNetsRefundsFromConsumedQuotaAndBreakdowns(t *testing.T) {
	truncateTables(t)
	prevQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 100
	t.Cleanup(func() {
		common.QuotaPerUnit = prevQuotaPerUnit
	})

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 11, 10, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)

	user := &User{Id: 20001, Username: "refund-net-user", Password: "x", AffCode: "refund-net-user"}
	require.NoError(t, DB.Create(user).Error)
	ch := &Channel{Id: 405, Name: "Tencent-VOD", Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(ch).Error)

	// Two consume logs (total 1000) and one refund log (400) -> net consumed 600, request count stays 2.
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeConsume, CreatedAt: start.Add(time.Hour).Unix(),
		ModelName: "seedance-2.5", ChannelId: ch.Id, Quota: 600,
		Other: common.MapToJsonStr(map[string]interface{}{"billing_source": "wallet"}),
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeConsume, CreatedAt: start.Add(2 * time.Hour).Unix(),
		ModelName: "seedance-2.5", ChannelId: ch.Id, Quota: 400,
		Other: common.MapToJsonStr(map[string]interface{}{"billing_source": "wallet"}),
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeRefund, CreatedAt: start.Add(3 * time.Hour).Unix(),
		ModelName: "seedance-2.5", ChannelId: ch.Id, Quota: 400,
		Other: common.MapToJsonStr(map[string]interface{}{"billing_source": "wallet"}),
	}).Error)
	// Error log (type=5) must not be treated as consume or refund.
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeError, CreatedAt: start.Add(4 * time.Hour).Unix(),
		ModelName: "seedance-2.5", ChannelId: ch.Id, Quota: 999,
	}).Error)

	resp, err := BuildBusinessSummary(BusinessDateRange{
		StartDate:      "2026-11-10",
		EndDate:        "2026-11-10",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	}, loc)
	require.NoError(t, err)
	require.EqualValues(t, 600, resp.Totals.ConsumedQuota)
	require.EqualValues(t, 2, resp.Totals.RequestCount)
	require.Len(t, resp.Series, 1)
	require.EqualValues(t, 600, resp.Series[0].ConsumedQuota)
	require.EqualValues(t, 2, resp.Series[0].RequestCount)

	require.Len(t, resp.Breakdowns.Models, 1)
	require.Equal(t, "seedance-2.5", resp.Breakdowns.Models[0].Key)
	require.EqualValues(t, 600, resp.Breakdowns.Models[0].Quota)
	require.EqualValues(t, 2, resp.Breakdowns.Models[0].Count)

	require.Len(t, resp.Breakdowns.Channels, 1)
	require.Equal(t, "405", resp.Breakdowns.Channels[0].Key)
	require.EqualValues(t, 600, resp.Breakdowns.Channels[0].Quota)
	require.EqualValues(t, 2, resp.Breakdowns.Channels[0].Count)
}

func TestLoadTencentWindowConsumptionSeparatesSelfHostedAndNetsRefunds(t *testing.T) {
	truncateTables(t)

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)

	customer := &User{Id: 20010, Username: "cust-tc", Password: "x", Role: common.RoleCommonUser, AffCode: "cust-tc"}
	admin := &User{Id: 20011, Username: "admin-tc", Password: "x", Role: common.RoleAdminUser, AffCode: "admin-tc"}
	require.NoError(t, DB.Create(customer).Error)
	require.NoError(t, DB.Create(admin).Error)

	vodCh := &Channel{Id: 486, Name: "Tencent-VOD", Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled}
	selfHostedCh := &Channel{Id: 533, Name: "Tencent-PRO5000-H3", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled}
	otherCh := &Channel{Id: 600, Name: "Other-Provider", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(vodCh).Error)
	require.NoError(t, DB.Create(selfHostedCh).Error)
	require.NoError(t, DB.Create(otherCh).Error)

	// VOD consume + refund across customer and admin.
	require.NoError(t, LOG_DB.Create(&Log{UserId: customer.Id, Type: LogTypeConsume, CreatedAt: start.Add(time.Hour).Unix(), ModelName: "wan3.0-video", ChannelId: vodCh.Id, Quota: 1000}).Error)
	require.NoError(t, LOG_DB.Create(&Log{UserId: customer.Id, Type: LogTypeRefund, CreatedAt: start.Add(2 * time.Hour).Unix(), ModelName: "wan3.0-video", ChannelId: vodCh.Id, Quota: 300}).Error)
	require.NoError(t, LOG_DB.Create(&Log{UserId: admin.Id, Type: LogTypeConsume, CreatedAt: start.Add(3 * time.Hour).Unix(), ModelName: "wan3.0-video", ChannelId: vodCh.Id, Quota: 200}).Error)

	// Self-hosted GPU channel.
	require.NoError(t, LOG_DB.Create(&Log{UserId: customer.Id, Type: LogTypeConsume, CreatedAt: start.Add(4 * time.Hour).Unix(), ModelName: "minimax-h3-beeftv", ChannelId: selfHostedCh.Id, Quota: 500}).Error)

	// Unrelated provider channel must be excluded.
	require.NoError(t, LOG_DB.Create(&Log{UserId: customer.Id, Type: LogTypeConsume, CreatedAt: start.Add(5 * time.Hour).Unix(), ModelName: "gpt-5.6-sol", ChannelId: otherCh.Id, Quota: 9000}).Error)

	// Out-of-window log must be excluded.
	require.NoError(t, LOG_DB.Create(&Log{UserId: customer.Id, Type: LogTypeConsume, CreatedAt: end.Unix(), ModelName: "wan3.0-video", ChannelId: vodCh.Id, Quota: 5000}).Error)

	rows, err := LoadTencentWindowConsumption(start.Unix(), end.Unix())
	require.NoError(t, err)
	require.Len(t, rows, 2)

	byModel := map[string]UpstreamChannelModelUsage{}
	for _, row := range rows {
		byModel[row.ModelName] = row
	}

	wan, ok := byModel["wan3.0-video"]
	require.True(t, ok)
	require.False(t, wan.IsSelfHostedVM)
	require.EqualValues(t, 2, wan.Calls)
	require.EqualValues(t, 1200, wan.GrossQuota)
	require.EqualValues(t, 300, wan.RefundQuota)
	require.EqualValues(t, 900, wan.NetQuota)
	require.EqualValues(t, 700, wan.CustomerNet)
	require.EqualValues(t, 200, wan.InternalNet)

	h3, ok := byModel["minimax-h3-beeftv"]
	require.True(t, ok)
	require.True(t, h3.IsSelfHostedVM)
	require.EqualValues(t, 500, h3.NetQuota)
}

func TestLoadTencentWindowConsumptionSeparatesCurrenciesAndSettingFlag(t *testing.T) {
	truncateTables(t)

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)

	user := &User{Id: 20020, Username: "multi-ccy-user", Password: "x", Role: common.RoleCommonUser, AffCode: "multi-ccy-user"}
	require.NoError(t, DB.Create(user).Error)

	vodCh := &Channel{Id: 586, Name: "Tencent-VOD", Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled}
	// Self-hosted channel explicitly tagged via channel setting even if its Type is ChannelTypeTencent.
	selfHostedSetting := `{"billing_mode":"self_hosted_vm"}`
	taggedVMCh := &Channel{Id: 587, Name: "Tencent-Custom-Node", Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled, Setting: &selfHostedSetting}
	require.NoError(t, DB.Create(vodCh).Error)
	require.NoError(t, DB.Create(taggedVMCh).Error)

	// 1. enterprise + empty billing_currency -> CNY
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeConsume, CreatedAt: start.Add(time.Hour).Unix(),
		ModelName: "seedance-2.5", ChannelId: vodCh.Id, Quota: 1000,
		Market: WalletMarketEnterprise, BillingCurrency: "", Group: "member",
	}).Error)
	// 2. global + explicit CNY -> CNY (explicit billing_currency overrides market)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeConsume, CreatedAt: start.Add(90 * time.Minute).Unix(),
		ModelName: "seedance-2.5", ChannelId: vodCh.Id, Quota: 250,
		Market: WalletMarketGlobal, BillingCurrency: "CNY", Group: "global",
	}).Error)
	// 3. domestic + empty billing_currency + CNY pricebook group ("workbuddy") -> CNY
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeConsume, CreatedAt: start.Add(100 * time.Minute).Unix(),
		ModelName: "seedance-2.5", ChannelId: vodCh.Id, Quota: 150,
		Market: WalletMarketDomestic, BillingCurrency: "", Group: "workbuddy",
	}).Error)
	// 4. global + explicit USD -> USD
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeConsume, CreatedAt: start.Add(2 * time.Hour).Unix(),
		ModelName: "seedance-2.5", ChannelId: vodCh.Id, Quota: 200,
		Market: WalletMarketGlobal, BillingCurrency: "USD", Group: "global",
	}).Error)
	// 5. domestic + empty billing_currency + non-CNY group ("member") -> USD (legacy domestic USD pricebook)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeConsume, CreatedAt: start.Add(150 * time.Minute).Unix(),
		ModelName: "seedance-2.5", ChannelId: vodCh.Id, Quota: 50,
		Market: WalletMarketDomestic, BillingCurrency: "", Group: "member",
	}).Error)
	// 6. Explicitly tagged self-hosted VM channel even when Type == ChannelTypeTencent
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeConsume, CreatedAt: start.Add(3 * time.Hour).Unix(),
		ModelName: "local-vm-model", ChannelId: taggedVMCh.Id, Quota: 300,
		Market: WalletMarketEnterprise,
	}).Error)

	rows, err := LoadTencentWindowConsumption(start.Unix(), end.Unix())
	require.NoError(t, err)
	require.Len(t, rows, 3)

	var cnyNet, usdNet, vmNet int64
	for _, r := range rows {
		if r.ModelName == "seedance-2.5" && r.Currency == "CNY" {
			cnyNet += r.NetQuota
			require.False(t, r.IsSelfHostedVM)
		} else if r.ModelName == "seedance-2.5" && r.Currency == "USD" {
			usdNet += r.NetQuota
			require.False(t, r.IsSelfHostedVM)
		} else if r.ModelName == "local-vm-model" {
			vmNet += r.NetQuota
			require.True(t, r.IsSelfHostedVM)
		}
	}
	require.EqualValues(t, 1400, cnyNet) // 1000 + 250 + 150
	require.EqualValues(t, 250, usdNet)  // 200 + 50
	require.EqualValues(t, 300, vmNet)
}

func TestParseContractDiscountFormats(t *testing.T) {
	cases := []struct {
		in   any
		want *float64
	}{
		{0.8, ptrFloat(0.8)},
		{"0.95", ptrFloat(0.95)},
		{"80%", ptrFloat(0.8)},
		{"8折", ptrFloat(0.8)},
		{"8.5 折", ptrFloat(0.85)},
		{"原价", ptrFloat(1.0)},
		{"待确认", nil},
		{nil, nil},
	}
	for _, tc := range cases {
		got := ParseContractDiscount(tc.in)
		if tc.want == nil {
			require.Nil(t, got, "input %v", tc.in)
		} else {
			require.NotNil(t, got, "input %v", tc.in)
			require.InDelta(t, *tc.want, *got, 0.0001, "input %v", tc.in)
		}
	}
}

func TestLoadBytePlusWindowConsumptionExcludesVolcengineDomestic(t *testing.T) {
	truncateTables(t)

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)

	customer := &User{Id: 20030, Username: "cust-bp", Password: "x", Role: common.RoleCommonUser, AffCode: "cust-bp"}
	admin := &User{Id: 20031, Username: "admin-bp", Password: "x", Role: common.RoleAdminUser, AffCode: "admin-bp"}
	require.NoError(t, DB.Create(customer).Error)
	require.NoError(t, DB.Create(admin).Error)

	bpURL := "https://ark.ap-southeast.bytepluses.com"
	bpAPIURL := "https://ark.ap-southeast-1.byteplusapi.com"
	cnVolcURL := "https://ark.cn-beijing.volces.com"
	cnVolcAPIURL := "https://visual.volcengineapi.com"
	proxyURL := "https://relay.example.invalid/byteplus.com/v1"
	tcURL := "https://vod.tencentcloudapi.com"

	// Valid BytePlus channels: bytepluses.com, byteplusapi.com, and custom type with empty URL & BytePlus name.
	bpCh := &Channel{Id: 701, Name: "Ark Video", Type: constant.ChannelTypeVolcEngine, BaseURL: &bpURL, Status: common.ChannelStatusEnabled}
	bpAPICh := &Channel{Id: 702, Name: "Overseas Seedream", Type: constant.ChannelTypeDoubaoVideo, BaseURL: &bpAPIURL, Status: common.ChannelStatusEnabled}
	bpCustomEmptyCh := &Channel{Id: 703, Name: "BytePlus Seed Audio", Type: constant.ChannelTypeCustom, Status: common.ChannelStatusEnabled}

	// Must ALL be excluded (no double-counting with Tencent, no domestic Volcengine, no third-party proxy).
	cnVolcCh := &Channel{Id: 704, Name: "BytePlus-Named-Domestic-Volc", Type: constant.ChannelTypeVolcEngine, BaseURL: &cnVolcURL, Status: common.ChannelStatusEnabled}
	cnVolcAPICh := &Channel{Id: 705, Name: "BytePlus-Named-VolcAPI", Type: constant.ChannelTypeJimeng, BaseURL: &cnVolcAPIURL, Status: common.ChannelStatusEnabled}
	cnVolcEmptyCh := &Channel{Id: 706, Name: "BytePlus-EmptyURL-VolcDefault", Type: constant.ChannelTypeVolcEngine, Status: common.ChannelStatusEnabled}
	proxyCh := &Channel{Id: 707, Name: "BytePlus Reseller Proxy", Type: constant.ChannelTypeOpenAI, BaseURL: &proxyURL, Status: common.ChannelStatusEnabled}
	tcNamedBPCh := &Channel{Id: 708, Name: "Tencent BytePlus Bridge", Type: constant.ChannelTypeTencent, BaseURL: &tcURL, Status: common.ChannelStatusEnabled}
	for _, ch := range []*Channel{bpCh, bpAPICh, bpCustomEmptyCh, cnVolcCh, cnVolcAPICh, cnVolcEmptyCh, proxyCh, tcNamedBPCh} {
		require.NoError(t, DB.Create(ch).Error)
	}

	// Valid BytePlus logs.
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: customer.Id, Type: LogTypeConsume, CreatedAt: start.Add(time.Hour).Unix(),
		ModelName: "seedance-2.0-fast", ChannelId: bpCh.Id, Quota: 1000, Market: WalletMarketEnterprise,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: customer.Id, Type: LogTypeRefund, CreatedAt: start.Add(2 * time.Hour).Unix(),
		ModelName: "seedance-2.0-fast", ChannelId: bpCh.Id, Quota: 250, Market: WalletMarketEnterprise,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: admin.Id, Type: LogTypeConsume, CreatedAt: start.Add(3 * time.Hour).Unix(),
		ModelName: "seedance-2.0-fast", ChannelId: bpCh.Id, Quota: 150, Market: WalletMarketEnterprise,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: customer.Id, Type: LogTypeConsume, CreatedAt: start.Add(4 * time.Hour).Unix(),
		ModelName: "dola-seedream-5-5-261028", ChannelId: bpAPICh.Id, Quota: 600, Market: WalletMarketEnterprise,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: customer.Id, Type: LogTypeConsume, CreatedAt: start.Add(5 * time.Hour).Unix(),
		ModelName: "seed-audio-1.5", ChannelId: bpCustomEmptyCh.Id, Quota: 400, Market: WalletMarketEnterprise,
	}).Error)

	// Excluded channels must NOT leak into BytePlus consumption.
	for idx, chID := range []int{cnVolcCh.Id, cnVolcAPICh.Id, cnVolcEmptyCh.Id, proxyCh.Id, tcNamedBPCh.Id} {
		require.NoError(t, LOG_DB.Create(&Log{
			UserId: customer.Id, Type: LogTypeConsume, CreatedAt: start.Add(time.Duration(6+idx) * time.Hour).Unix(),
			ModelName: "seedance-2.0-fast", ChannelId: chID, Quota: 8000, Market: WalletMarketEnterprise,
		}).Error)
	}
	// Out-of-window log must be excluded.
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: customer.Id, Type: LogTypeConsume, CreatedAt: end.Unix(),
		ModelName: "seedance-2.0-fast", ChannelId: bpCh.Id, Quota: 9999, Market: WalletMarketEnterprise,
	}).Error)

	rows, err := LoadBytePlusWindowConsumption(start.Unix(), end.Unix())
	require.NoError(t, err)
	require.Len(t, rows, 3)

	byModel := map[string]UpstreamChannelModelUsage{}
	for _, r := range rows {
		byModel[r.ModelName] = r
	}

	fast, ok := byModel["seedance-2.0-fast"]
	require.True(t, ok)
	require.False(t, fast.IsSelfHostedVM)
	require.EqualValues(t, 2, fast.Calls)
	require.EqualValues(t, 1150, fast.GrossQuota)
	require.EqualValues(t, 250, fast.RefundQuota)
	require.EqualValues(t, 900, fast.NetQuota)
	require.EqualValues(t, 750, fast.CustomerNet)
	require.EqualValues(t, 150, fast.InternalNet)

	seedream, ok := byModel["dola-seedream-5-5-261028"]
	require.True(t, ok)
	require.EqualValues(t, 600, seedream.NetQuota)

	audio, ok := byModel["seed-audio-1.5"]
	require.True(t, ok)
	require.EqualValues(t, 400, audio.NetQuota)
}

func ptrFloat(v float64) *float64 { return &v }
