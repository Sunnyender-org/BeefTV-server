package service

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newTestGinContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	return c
}

func TestExcludeChannelForRequest_RoundTrip(t *testing.T) {
	c := newTestGinContext()

	// Empty by default.
	require.Empty(t, GetExcludedChannelsForRequest(c))

	ExcludeChannelForRequest(c, 9)
	ExcludeChannelForRequest(c, 19)
	require.ElementsMatch(t, []int{9, 19}, GetExcludedChannelsForRequest(c))
}

func TestExcludeChannelForRequest_Dedupes(t *testing.T) {
	c := newTestGinContext()

	ExcludeChannelForRequest(c, 9)
	ExcludeChannelForRequest(c, 9) // duplicate insert should be a no-op
	ExcludeChannelForRequest(c, 9)
	require.Equal(t, []int{9}, GetExcludedChannelsForRequest(c))
}

func TestExcludeChannelForRequest_NilContextSafe(t *testing.T) {
	// Should not panic even when context is nil — defensive against
	// unusual callers (e.g. middleware short-circuits before gin runs).
	require.NotPanics(t, func() { ExcludeChannelForRequest(nil, 1) })
	require.Nil(t, GetExcludedChannelsForRequest(nil))
}

func TestRequiredChannelCapabilityFromRawToolsAndChoiceOnlyWhenXSearchSelectable(t *testing.T) {
	mixed := []byte(`[{"type":"function","name":"lookup"},{"type":"x_search"}]`)
	xSearchOnly := []byte(`[{"type":"x_search"}]`)
	cases := []struct {
		name       string
		tools      []byte
		toolChoice []byte
		want       string
	}{
		{name: "omitted", tools: mixed, want: ChannelCapabilityOptionalXSearch},
		{name: "auto", tools: mixed, toolChoice: []byte(`"auto"`), want: ChannelCapabilityOptionalXSearch},
		{name: "none", tools: mixed, toolChoice: []byte(`"none"`)},
		{name: "named_function", tools: mixed, toolChoice: []byte(`{"type":"function","name":"lookup"}`)},
		{name: "named_custom", tools: mixed, toolChoice: []byte(`{"type":"custom","name":"lookup"}`)},
		{name: "named_tool", tools: mixed, toolChoice: []byte(`{"type":"tool","name":"lookup"}`)},
		{name: "allowed_required_without_x_search", tools: mixed, toolChoice: []byte(`{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"lookup"}]}`)},
		{name: "allowed_auto_without_x_search", tools: mixed, toolChoice: []byte(`{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"lookup"}]}`)},
		{name: "required", tools: mixed, toolChoice: []byte(`"required"`), want: ChannelCapabilityXSearch},
		{name: "any", tools: mixed, toolChoice: []byte(`"any"`), want: ChannelCapabilityXSearch},
		{name: "named_x_search", tools: xSearchOnly, toolChoice: []byte(`{"type":"x_search"}`), want: ChannelCapabilityXSearch},
		{name: "allowed_required_with_x_search", tools: mixed, toolChoice: []byte(`{"type":"allowed_tools","mode":"required","tools":[{"type":"x_search"}]}`), want: ChannelCapabilityXSearch},
		{name: "allowed_auto_with_x_search", tools: mixed, toolChoice: []byte(`{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"lookup"},{"type":"x_search"}]}`), want: ChannelCapabilityOptionalXSearch},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.want, RequiredChannelCapabilityFromRawToolsAndChoice(testCase.tools, testCase.toolChoice))
		})
	}
	require.Equal(t, ChannelCapabilityOptionalXSearch, RequiredChannelCapabilityFromRawTools(mixed))
	require.Equal(t, ChannelCapabilityXSearch, PublicChannelCapabilityName(ChannelCapabilityOptionalXSearch))
}

func TestSetRequiredChannelCapabilityClearsPreviousWebSocketFrame(t *testing.T) {
	c := newTestGinContext()
	SetRequiredChannelCapability(c, ChannelCapabilityXSearch)
	require.Equal(t, ChannelCapabilityXSearch, GetRequiredChannelCapability(c))

	SetRequiredChannelCapability(c, "")
	require.Empty(t, GetRequiredChannelCapability(c))
}

func TestCacheGetRandomSatisfiedChannelWithoutCapabilityKeepsNormalPriority(t *testing.T) {
	setupCompactChannelSelectTest(t, false)
	seedCapabilityChannelSelectTestChannel(t, 6203, constant.ChannelTypeCursorAgent, 100)
	seedCapabilityChannelSelectTestChannel(t, 6303, constant.ChannelTypeGrokBuild, 1)

	channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        newTestGinContext(),
		TokenGroup: "grok_test",
		ModelName:  "grok-4.6",
		Retry:      common.GetPointer(0),
	})
	require.NoError(t, err)
	require.Equal(t, "grok_test", group)
	require.NotNil(t, channel)
	require.Equal(t, 6203, channel.Id)
}

func TestWorkBuddySelectionUsesNormalPriorityWithinTheWorkBuddyGroup(t *testing.T) {
	for _, memoryCacheEnabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "database", true: "cache"}[memoryCacheEnabled], func(t *testing.T) {
			setupCompactChannelSelectTest(t, memoryCacheEnabled)
			highPriority := int64(200)
			lowPriority := int64(100)
			weight := uint(1)
			for _, channel := range []*model.Channel{
				{Id: 6401, Type: constant.ChannelTypeAnthropic, Key: "high", Status: common.ChannelStatusEnabled, Name: "opus-max", Models: "claude-opus-5", Group: "workbuddy,claude max", Priority: &highPriority, Weight: &weight},
				{Id: 6402, Type: constant.ChannelTypeAnthropic, Key: "low", Status: common.ChannelStatusEnabled, Name: "opus-vip", Models: "claude-opus-5", Group: "workbuddy,claude-vip", Priority: &lowPriority, Weight: &weight},
			} {
				require.NoError(t, model.DB.Create(channel).Error)
				require.NoError(t, model.DB.Create(&model.Ability{Group: "workbuddy", Model: "claude-opus-5", ChannelId: channel.Id, Enabled: true, Priority: channel.Priority, Weight: weight}).Error)
				sourceGroup := channel.GetGroups()[1]
				require.NoError(t, model.DB.Create(&model.Ability{Group: sourceGroup, Model: "claude-opus-5", ChannelId: channel.Id, Enabled: true, Priority: channel.Priority, Weight: weight}).Error)
			}
			if memoryCacheEnabled {
				model.InitChannelCache()
			}

			channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
				Ctx: newTestGinContext(), TokenGroup: "workbuddy", ModelName: "claude-opus-5", Retry: common.GetPointer(0),
			})
			require.NoError(t, err)
			require.Equal(t, "workbuddy", group)
			require.NotNil(t, channel)
			require.Equal(t, 6401, channel.Id)
		})
	}
}

func TestWorkBuddySelectionFailsClosedForUnconfirmedModels(t *testing.T) {
	setupCompactChannelSelectTest(t, false)
	priority := int64(100)
	seedCompactChannelSelectTestChannel(t, 6403, "workbuddy", "unknown-workbuddy-model", priority, true)
	channel, _, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx: newTestGinContext(), TokenGroup: "workbuddy", ModelName: "unknown-workbuddy-model", Retry: common.GetPointer(0),
	})
	require.NoError(t, err)
	require.Nil(t, channel)
}

func seedCapabilityChannelSelectTestChannel(t *testing.T, id, channelType int, priority int64) {
	t.Helper()
	weight := uint(1)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:       id,
		Type:     channelType,
		Key:      "test-credential",
		Status:   common.ChannelStatusEnabled,
		Name:     "capability-channel",
		Models:   "grok-4.6",
		Group:    "grok_test",
		Priority: &priority,
		Weight:   &weight,
	}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group:     "grok_test",
		Model:     "grok-4.6",
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestChannelAffinityRetryReturnsToNormalPriorityPoolOnce(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}))
	require.NoError(t, model.DB.Exec("DELETE FROM abilities").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM channels").Error)
	t.Cleanup(func() {
		_ = model.DB.Exec("DELETE FROM abilities").Error
		_ = model.DB.Exec("DELETE FROM channels").Error
	})

	previousMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = previousMemoryCache })

	seedChannelSelectTestChannel(t, 180, 6, true)
	seedChannelSelectTestChannel(t, 179, 5, true)
	seedChannelSelectTestChannel(t, 181, 4, true)
	seedChannelSelectTestChannel(t, 156, 5, false)

	c := newTestGinContext()
	setChannelAffinityContext(c, channelAffinityMeta{
		RuleName:   "claude cli trace",
		UsingGroup: "claude-vip",
		ModelName:  "claude-opus-4-7",
	})
	MarkChannelAffinityUsed(c, "claude-vip", 179)
	ExcludeChannelForRequest(c, 179)

	firstRetry := 1
	channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        c,
		TokenGroup: "claude-vip",
		ModelName:  "claude-opus-4-7",
		Retry:      &firstRetry,
	})
	require.NoError(t, err)
	require.Equal(t, "claude-vip", group)
	require.NotNil(t, channel)
	require.Equal(t, 180, channel.Id)

	ExcludeChannelForRequest(c, 180)
	secondRetry := 2
	channel, group, err = CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        c,
		TokenGroup: "claude-vip",
		ModelName:  "claude-opus-4-7",
		Retry:      &secondRetry,
	})
	require.NoError(t, err)
	require.Equal(t, "claude-vip", group)
	require.NotNil(t, channel)
	require.Equal(t, 181, channel.Id)
}

func TestChannelAffinityRetryReturnsToNormalPriorityPoolForAutoGroup(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}))
	require.NoError(t, model.DB.Exec("DELETE FROM abilities").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM channels").Error)
	t.Cleanup(func() {
		_ = model.DB.Exec("DELETE FROM abilities").Error
		_ = model.DB.Exec("DELETE FROM channels").Error
	})

	previousMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = previousMemoryCache })

	previousAutoGroups := setting.AutoGroups2JsonString()
	previousUserUsableGroups := setting.UserUsableGroups2JSONString()
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["default","claude-vip"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"default","claude-vip":"claude vip"}`))
	t.Cleanup(func() {
		_ = setting.UpdateAutoGroupsByJsonString(previousAutoGroups)
		_ = setting.UpdateUserUsableGroupsByJSONString(previousUserUsableGroups)
	})

	seedChannelSelectTestChannel(t, 180, 6, true)
	seedChannelSelectTestChannel(t, 179, 5, true)
	seedChannelSelectTestChannel(t, 181, 4, true)

	c := newTestGinContext()
	setChannelAffinityContext(c, channelAffinityMeta{
		RuleName:   "claude cli trace",
		UsingGroup: "auto",
		ModelName:  "claude-opus-4-7",
	})
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	MarkChannelAffinityUsed(c, "claude-vip", 179)
	ExcludeChannelForRequest(c, 179)

	firstRetry := 1
	channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        c,
		TokenGroup: "auto",
		ModelName:  "claude-opus-4-7",
		Retry:      &firstRetry,
	})
	require.NoError(t, err)
	require.Equal(t, "claude-vip", group)
	require.NotNil(t, channel)
	require.Equal(t, 180, channel.Id)

	ExcludeChannelForRequest(c, 180)
	secondRetry := 2
	channel, group, err = CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        c,
		TokenGroup: "auto",
		ModelName:  "claude-opus-4-7",
		Retry:      &secondRetry,
	})
	require.NoError(t, err)
	require.Equal(t, "claude-vip", group)
	require.NotNil(t, channel)
	require.Equal(t, 181, channel.Id)
}

func seedChannelSelectTestChannel(t *testing.T, id int, priority int64, enabled bool) {
	seedChannelSelectTestChannelInGroup(t, id, "claude-vip", priority, enabled)
}

func seedChannelSelectTestChannelInGroup(t *testing.T, id int, group string, priority int64, enabled bool) {
	t.Helper()
	status := common.ChannelStatusEnabled
	if !enabled {
		status = common.ChannelStatusManuallyDisabled
	}
	weight := uint(1)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeAnthropic,
		Key:      "sk-test",
		Status:   status,
		Name:     "test-channel",
		Models:   "claude-opus-4-7",
		Group:    group,
		Priority: &priority,
		Weight:   &weight,
	}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group:     group,
		Model:     "claude-opus-4-7",
		ChannelId: id,
		Enabled:   enabled,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestCompactChannelSelectionFallsBackOnlyWhenExactAbilityIsUnconfigured(t *testing.T) {
	for index, modelName := range []string{"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna"} {
		t.Run(modelName, func(t *testing.T) {
			setupCompactChannelSelectTest(t, false)
			channelID := 201 + index
			seedCompactChannelSelectTestChannel(t, channelID, "gpt-pro", modelName, 100, true)

			channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
				Ctx:        newTestGinContext(),
				TokenGroup: "gpt-pro",
				ModelName:  ratio_setting.WithCompactModelSuffix(modelName),
			})
			require.NoError(t, err)
			require.Equal(t, "gpt-pro", group)
			require.NotNil(t, channel)
			require.Equal(t, channelID, channel.Id)
		})
	}
}

func TestCompactChannelSelectionKeepsExactAbilityPriorityAndExclusions(t *testing.T) {
	setupCompactChannelSelectTest(t, false)

	compactModel := ratio_setting.WithCompactModelSuffix("gpt-5.6-sol")
	seedCompactChannelSelectTestChannel(t, 211, "gpt-pro", "gpt-5.6-sol", 100, true)
	seedCompactChannelSelectTestChannel(t, 212, "gpt-pro", compactModel, 20, true)
	seedCompactChannelSelectTestChannel(t, 213, "gpt-pro", compactModel, 10, true)

	ctx := newTestGinContext()
	retry := 1
	channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        ctx,
		TokenGroup: "gpt-pro",
		ModelName:  compactModel,
		Retry:      &retry,
	})
	require.NoError(t, err)
	require.Equal(t, "gpt-pro", group)
	require.NotNil(t, channel)
	require.Equal(t, 213, channel.Id, "compact retry must stay inside the exact compact priority ladder")

	ExcludeChannelForRequest(ctx, 213)
	channel, group, err = CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        ctx,
		TokenGroup: "gpt-pro",
		ModelName:  compactModel,
		Retry:      &retry,
	})
	require.NoError(t, err)
	require.Equal(t, "gpt-pro", group)
	require.NotNil(t, channel)
	require.Equal(t, 212, channel.Id, "an excluded exact compact channel must fall back inside the exact pool, not the base-model pool")
}

func TestCompactChannelSelectionDoesNotBypassConfiguredDisabledExactAbility(t *testing.T) {
	setupCompactChannelSelectTest(t, false)

	compactModel := ratio_setting.WithCompactModelSuffix("gpt-5.6-terra")
	seedCompactChannelSelectTestChannel(t, 221, "gpt-pro", "gpt-5.6-terra", 100, true)
	seedCompactChannelSelectTestChannel(t, 222, "gpt-pro", compactModel, 10, false)

	channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        newTestGinContext(),
		TokenGroup: "gpt-pro",
		ModelName:  compactModel,
	})
	require.NoError(t, err)
	require.Equal(t, "gpt-pro", group)
	require.Nil(t, channel, "a disabled exact compact route is still configured and must not be bypassed")
}

func TestCompactChannelSelectionLeavesNonCompactModelsUnchanged(t *testing.T) {
	setupCompactChannelSelectTest(t, false)

	seedCompactChannelSelectTestChannel(t, 231, "gpt-pro", "gpt-5.6-luna", 10, true)

	channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        newTestGinContext(),
		TokenGroup: "gpt-pro",
		ModelName:  "gpt-5.6-luna",
	})
	require.NoError(t, err)
	require.Equal(t, "gpt-pro", group)
	require.NotNil(t, channel)
	require.Equal(t, 231, channel.Id)
}

func TestCompactChannelSelectionPreservesAutoGroupOrderAndExclusions(t *testing.T) {
	setupCompactChannelSelectTest(t, false)

	previousAutoGroups := setting.AutoGroups2JsonString()
	previousUserUsableGroups := setting.UserUsableGroups2JSONString()
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["compact-a","compact-b"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"default","compact-a":"a","compact-b":"b"}`))
	t.Cleanup(func() {
		_ = setting.UpdateAutoGroupsByJsonString(previousAutoGroups)
		_ = setting.UpdateUserUsableGroupsByJSONString(previousUserUsableGroups)
	})

	baseModel := "gpt-5.6-sol"
	compactModel := ratio_setting.WithCompactModelSuffix(baseModel)
	seedCompactChannelSelectTestChannel(t, 241, "compact-a", baseModel, 10, true)
	seedCompactChannelSelectTestChannel(t, 242, "compact-b", baseModel, 10, true)

	ctx := newTestGinContext()
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	ExcludeChannelForRequest(ctx, 241)
	channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        ctx,
		TokenGroup: "auto",
		ModelName:  compactModel,
	})
	require.NoError(t, err)
	require.Equal(t, "compact-b", group)
	require.NotNil(t, channel)
	require.Equal(t, 242, channel.Id, "fallback must keep auto-group order and pass the request exclusion set")
}

func TestCompactChannelSelectionFallbackUsesChannelCache(t *testing.T) {
	setupCompactChannelSelectTest(t, true)

	seedCompactChannelSelectTestChannel(t, 251, "gpt-pro", "gpt-5.6-sol", 10, true)
	model.InitChannelCache()

	channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        newTestGinContext(),
		TokenGroup: "gpt-pro",
		ModelName:  ratio_setting.WithCompactModelSuffix("gpt-5.6-sol"),
	})
	require.NoError(t, err)
	require.Equal(t, "gpt-pro", group)
	require.NotNil(t, channel)
	require.Equal(t, 251, channel.Id)
}

func TestCompactChannelSelectionCacheDoesNotBypassConfiguredExactAbility(t *testing.T) {
	setupCompactChannelSelectTest(t, true)

	baseModel := "gpt-5.6-sol"
	compactModel := ratio_setting.WithCompactModelSuffix(baseModel)
	seedCompactChannelSelectTestChannel(t, 261, "gpt-pro", baseModel, 100, true)
	seedCompactChannelSelectTestChannel(t, 262, "gpt-pro", compactModel, 10, true)
	model.InitChannelCache()

	ctx := newTestGinContext()
	ExcludeChannelForRequest(ctx, 262)
	channel, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        ctx,
		TokenGroup: "gpt-pro",
		ModelName:  compactModel,
	})
	require.NoError(t, err)
	require.Equal(t, "gpt-pro", group)
	require.Nil(t, channel, "the cache path must not bypass an excluded exact compact route through the base pool")
}

func TestChannelSelectionExhaustsSamePriorityBeforeFallingBack(t *testing.T) {
	for _, memoryCacheEnabled := range []bool{false, true} {
		name := "database"
		if memoryCacheEnabled {
			name = "memory-cache"
		}
		t.Run(name, func(t *testing.T) {
			setupCompactChannelSelectTest(t, memoryCacheEnabled)

			const (
				group     = "codex-priority-test"
				modelName = "gpt-5.6-sol"
			)
			seedCompactChannelSelectTestChannel(t, 271, group, modelName, 100, true)
			seedCompactChannelSelectTestChannel(t, 272, group, modelName, 100, true)
			seedCompactChannelSelectTestChannel(t, 273, group, modelName, 10, true)
			if memoryCacheEnabled {
				model.InitChannelCache()
			}

			ctx := newTestGinContext()
			ExcludeChannelForRequest(ctx, 271)
			retry := 1
			channel, selectedGroup, err := CacheGetRandomSatisfiedChannel(&RetryParam{
				Ctx:        ctx,
				TokenGroup: group,
				ModelName:  modelName,
				Retry:      &retry,
			})

			require.NoError(t, err)
			require.Equal(t, group, selectedGroup)
			require.NotNil(t, channel)
			require.Equal(t, 272, channel.Id, "remaining same-priority channels must be exhausted before a lower tier")
		})
	}
}

func setupCompactChannelSelectTest(t *testing.T, memoryCacheEnabled bool) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}))
	require.NoError(t, model.DB.Exec("DELETE FROM abilities").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM channels").Error)

	previousMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = memoryCacheEnabled
	t.Cleanup(func() {
		common.MemoryCacheEnabled = false
		_ = model.DB.Exec("DELETE FROM abilities").Error
		_ = model.DB.Exec("DELETE FROM channels").Error
		common.MemoryCacheEnabled = previousMemoryCache
		if previousMemoryCache {
			model.InitChannelCache()
		}
	})
}

func seedCompactChannelSelectTestChannel(t *testing.T, id int, group, modelName string, priority int64, enabled bool) {
	t.Helper()
	status := common.ChannelStatusEnabled
	if !enabled {
		status = common.ChannelStatusManuallyDisabled
	}
	weight := uint(1)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeCodex,
		Key:      "sk-test",
		Status:   status,
		Name:     "compact-test-channel",
		Models:   modelName,
		Group:    group,
		Priority: &priority,
		Weight:   &weight,
	}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   enabled,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestLegacyMiniSelectionMatchesDiscoveryProtocol(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	for _, cached := range []bool{false, true} {
		t.Run(map[bool]string{false: "database", true: "cache"}[cached], func(t *testing.T) {
			setupCompactChannelSelectTest(t, cached)
			seedCompactChannelSelectTestChannel(t, 1, "seedance", ratio_setting.WhatsTokenSeedanceMiniModel, 100, true)
			seedCompactChannelSelectTestChannel(t, 54, "seedance", ratio_setting.WhatsTokenSeedanceMiniModel, 1, true)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1).Update("type", constant.ChannelTypeOpenAI).Error)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 54).Update("type", constant.ChannelTypeDoubaoVideo).Error)
			if cached {
				model.InitChannelCache()
			}
			selected, group, err := CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: newTestGinContext(), TokenGroup: "seedance", ModelName: ratio_setting.WhatsTokenSeedanceMiniModel})
			require.NoError(t, err)
			require.Equal(t, "seedance", group)
			require.NotNil(t, selected)
			require.Equal(t, 54, selected.Id, "higher-priority incompatible channel must be skipped")
			require.True(t, ratio_setting.VideoCatalogAllowsChannel("seedance", "unrelated-uncatalogued-model", constant.ChannelTypeOpenAI))
		})
	}
}
