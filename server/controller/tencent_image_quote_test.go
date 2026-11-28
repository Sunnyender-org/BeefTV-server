package controller

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTencentImageUnknownErrorPreservesOnlySafeIdentity(t *testing.T) {
	message := service.OnlineImageUnknownMessage(service.SyncImageUpstreamIdentity{TaskID: "original-task", RequestID: "original-request"})
	require.Equal(t, message, safeOnlineTaskErrorMessage(service.OnlineImageResultUnknownCode, message))
	require.NotContains(t, safeOnlineTaskErrorMessage(service.OnlineImageResultUnknownCode, "https://private.example/credential"), "private.example")
	require.Contains(t, safeOnlineTaskErrorMessage(service.OnlineImageResultUnknownCode, "unsafe"), "请勿重复提交")
}

func TestTencentImageChangedQuoteDoesNotCreateTaskOrReserveMoney(t *testing.T) {
	db := setupOnlineTaskControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.OnlineTaskPayload{}, &model.OnlineTaskBillingLedger{}))
	previous := operation_setting.GetOnlineExperienceSettingSnapshot()
	setRollout := func(value operation_setting.OnlineExperienceSetting) {
		values, err := config.ConfigToMap(&value)
		require.NoError(t, err)
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("online_experience_setting"), values))
		operation_setting.RefreshOnlineExperienceSettingSnapshot()
	}
	setRollout(operation_setting.OnlineExperienceSetting{Mode: operation_setting.OnlineExperienceModeOn, RolloutVersion: "tencent-test"})
	t.Cleanup(func() { setRollout(previous) })
	t.Setenv("ONLINE_EXPERIENCE_HARD_OFF", "")
	oldGroups, oldPrices, oldRatios, oldCache := setting.UserUsableGroups2JSONString(), ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString(), common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldGroups))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		common.MemoryCacheEnabled = oldCache
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"member":"member"}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"tencent-og-image2.5-flare/medium/1K":0.2}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"member":1}`))
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Updates(map[string]any{"group": "member", "status": common.UserStatusEnabled, "role": common.RoleCommonUser}).Error)
	mapping := `{"tencent-og-image2.5-flare":"vod/OG/image2.5_flare"}`
	require.NoError(t, db.Create(&model.Channel{Id: 123, Type: constant.ChannelTypeTencent, Models: "tencent-og-image2.5-flare", Group: "member", Status: common.ChannelStatusEnabled, ModelMapping: &mapping}).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: 123, Model: "tencent-og-image2.5-flare", Group: "member", Enabled: true}).Error)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("id", 1)
	ctx.Set("role", common.RoleCommonUser)
	ctx.Request = httptest.NewRequest("POST", "http://localhost/api/online/tasks", strings.NewReader(`{"model":"tencent-og-image2.5-flare","group":"member","operation":"generate","prompt":"test","n":1,"expected_price_version":"old-version","expected_quota":100000}`))
	ctx.Request.Header.Set("Idempotency-Key", "tencent-stale-quote-request")
	SubmitOnlineExperienceTask(ctx)
	require.Equal(t, 409, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "IMAGE_QUOTE_CHANGED")
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 100000, user.Quota)
	var tasks, ledgers int64
	require.NoError(t, db.Model(&model.Task{}).Count(&tasks).Error)
	require.NoError(t, db.Model(&model.OnlineTaskBillingLedger{}).Count(&ledgers).Error)
	require.Zero(t, tasks)
	require.Zero(t, ledgers)
}

func TestTencentImageSubmitRequiresTheDisplayedPriceBeforeReservation(t *testing.T) {
	price := types.PriceData{QuotaToPreConsume: 850000, ImagePricing: &types.ImagePricing{PricingVersion: "quote-version"}}
	r := dto.OnlineExperienceTaskSubmitRequest{ExpectedPriceVersion: common.GetPointer("quote-version"), ExpectedQuota: common.GetPointer(int64(850000))}
	require.True(t, matchesTencentImageQuote(r, price))
	r.ExpectedPriceVersion = common.GetPointer("older-version")
	require.False(t, matchesTencentImageQuote(r, price))
	r.ExpectedPriceVersion = common.GetPointer("quote-version")
	r.ExpectedQuota = common.GetPointer(int64(800000))
	require.False(t, matchesTencentImageQuote(r, price))
	require.False(t, matchesTencentImageQuote(dto.OnlineExperienceTaskSubmitRequest{}, price))
	require.True(t, matchesTencentImageQuote(dto.OnlineExperienceTaskSubmitRequest{}, types.PriceData{}), "existing image requests retain their contract")
}

func TestTencentImageQuoteIncludesValidatedArtifactInputCount(t *testing.T) {
	previous := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"tencent-og-image2.5-flare/medium/1K":{"fixed_cny":0.2},"tencent-og-image2.5-flare/reference":{"fixed_cny":0.2}}`))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "http://localhost/api/online/image/quote", nil)
	request := dto.OnlineExperienceTaskSubmitRequest{Model: "tencent-og-image2.5-flare", Operation: "edit", Prompt: "test", SourceArtifactID: common.GetPointer("first"), SourceArtifactIDs: []string{"first", "second"}, N: common.GetPointer(uint(1))}
	p, err := quoteOnlineExperienceImageTask(ctx, &model.User{Id: 1, Group: "default"}, request, "workbuddy")
	require.NoError(t, err)
	require.Equal(t, 2, p.ImagePricing.ReferenceCount, "quote must use the same deduplicated references as submit")
	require.Equal(t, "medium", p.ImagePricing.Quality)
	require.Equal(t, "1K", p.ImagePricing.Resolution)
	require.Equal(t, common.QuotaFromFloat(.6*common.QuotaPerUnit), p.QuotaToPreConsume)
	require.Equal(t, "CNY", ctx.GetString("billing_currency"))
}

func TestTencentImagePublicPriceUsesDefaultTierAndListsOtherTiers(t *testing.T) {
	previous := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"tencent-og-image2.5-flare/medium/1K":{"mode":"per_request","per_request_usd":0.2},"tencent-og-image2.5-flare/max/4K":{"mode":"per_request","per_request_usd":5.5},"tencent-og-image2.5-flare/reference":{"mode":"per_request","per_request_usd":0.2}}`))
	price, ok := ratio_setting.GetGlobalUSDModelPrice("tencent-og-image2.5-flare")
	require.True(t, ok)
	row := buildGlobalUSDPublicPriceRow("tencent-og-image2.5-flare", price)
	require.Equal(t, .2, row.PerRequestUSD)
	require.Equal(t, 5.5, row.ImagePriceTable.Output["max"]["4K"])
	require.Equal(t, .2, *row.ImagePriceTable.Reference)
	require.Contains(t, row.PricingNote, "medium / 1K")
}
