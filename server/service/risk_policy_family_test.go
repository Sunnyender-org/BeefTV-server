package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/stretchr/testify/require"
)

func newImagePolicyRelayInfo(userID int, requestID string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		UserId:          userID,
		TokenId:         456,
		OriginModelName: "gpt-image-2",
		RequestId:       requestID,
		RelayMode:       relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeOpenAI,
			ChannelId:   789,
		},
	}
}

func newContentPolicyError() *types.NewAPIError {
	return types.NewOpenAIError(
		errors.New("Your request was rejected as a result of our safety system: content_policy_violation"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)
}

func TestImagePolicyViolationsDoNotDisableOrRestrictAtTextThresholds(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 7420, Username: "canvas-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "canvas-7420"}).Error)

	for i := 0; i < 5; i++ {
		info := newImagePolicyRelayInfo(7420, "req-image-policy-"+string(rune('a'+i)))
		RecordRiskSignalFromRelayError(newRiskTestContext(), info, newContentPolicyError())
	}

	var events []model.RiskEvent
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", 7420, model.RiskSignalPolicyViolation).Find(&events).Error)
	require.Len(t, events, 5)
	for _, event := range events {
		require.Contains(t, event.MetadataJson, `"policy_family":"image_policy"`)
	}

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 7420).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)

	state, err := model.GetRiskProviderState(7420, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.Nil(t, state)

	var reviewCount int64
	require.NoError(t, model.DB.Model(&model.RiskReviewItem{}).Where("user_id = ?", 7420).Count(&reviewCount).Error)
	require.Equal(t, int64(0), reviewCount)
}

func TestImagePolicyViolationsReachReviewOnlyAtImageThreshold(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.RiskEvent{}, &model.RiskReviewItem{}))

	for i := 0; i < int(riskImagePolicyReviewThreshold); i++ {
		info := newImagePolicyRelayInfo(7421, "req-image-review-"+string(rune('a'+i)))
		RecordRiskSignalFromRelayError(newRiskTestContext(), info, newContentPolicyError())
	}

	var review model.RiskReviewItem
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", 7421, model.RiskSignalPolicyViolation).First(&review).Error)
	require.Equal(t, model.RiskReviewStatusOpen, review.Status)

	state, err := model.GetRiskProviderState(7421, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.Nil(t, state)
}

func TestImagePolicyViolationsDoNotCountTowardTextPolicyRestriction(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.RiskEvent{}, &model.RiskReviewItem{}))

	for i := 0; i < 2; i++ {
		info := newImagePolicyRelayInfo(7422, "req-image-mixed-"+string(rune('a'+i)))
		RecordRiskSignalFromRelayError(newRiskTestContext(), info, newContentPolicyError())
	}
	textInfo := &relaycommon.RelayInfo{
		UserId:          7422,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-text-mixed-1",
		RelayMode:       relayconstant.RelayModeChatCompletions,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, ChannelId: 789},
	}
	RecordRiskSignalFromRelayError(newRiskTestContext(), textInfo, newContentPolicyError())

	// Two image rejections plus one text rejection must not satisfy the
	// three-event text restriction threshold.
	state, err := model.GetRiskProviderState(7422, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.Nil(t, state)
}

func TestAutoProviderRestrictionExpiresAndExplainsRestoreTime(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.RiskEvent{}, &model.RiskReviewItem{}))

	info := &relaycommon.RelayInfo{
		UserId:          7423,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-text-restrict",
		RelayMode:       relayconstant.RelayModeChatCompletions,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, ChannelId: 789},
	}
	for i := 0; i < int(riskPolicyRestrictThreshold); i++ {
		info.RequestId = "req-text-restrict-" + string(rune('a'+i))
		RecordRiskSignalFromRelayError(newRiskTestContext(), info, newContentPolicyError())
	}

	state, err := model.GetRiskProviderState(7423, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.True(t, model.IsRiskProviderStateActive(state))
	require.NotNil(t, state.ExpiresAt)
	require.WithinDuration(t, time.Now().Add(riskAutoProviderRestrictDuration), *state.ExpiresAt, time.Minute)

	i18n.SetSiteLangResolver(SiteLocaleForHost)
	ctx := riskRestrictionContext(constant.ChannelTypeOpenAI, 789)
	ctx.Set("id", 7423)
	ctx.Request.Host = "beefapi.com"
	apiErr := CheckRiskProviderRestriction(ctx, info)
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "预计恢复时间")
	require.Contains(t, apiErr.Error(), "request id")

	globalCtx := riskRestrictionContext(constant.ChannelTypeOpenAI, 789)
	globalCtx.Set("id", 7423)
	globalCtx.Request.Host = "global.beefapi.com"
	globalErr := CheckRiskProviderRestriction(globalCtx, info)
	require.NotNil(t, globalErr)
	require.Contains(t, globalErr.Error(), "expected to be restored at")
	require.Contains(t, globalErr.Error(), "request id")
	require.NotContains(t, globalErr.Error(), "预计")

	past := time.Now().Add(-time.Hour)
	state.ExpiresAt = &past
	require.NoError(t, model.UpsertRiskProviderState(state))
	require.Nil(t, CheckRiskProviderRestriction(ctx, info))
}

func TestModerationLowRiskCategoryStaysLogOnlyByDefault(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationActionCategories = setting.DefaultRiskControlOpenAIModerationActionCategories
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeEnforce
	setting.RiskControlOpenAIModerationAPIKey = "test-key"
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 7424, Username: "coding-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "coding-7424"}).Error)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"modr-harassment",
			"model":"omni-moderation-latest",
			"results":[{
				"flagged":true,
				"categories":{"harassment":true,"violence":true},
				"category_scores":{"harassment":0.87,"violence":0.93,"sexual":0.01}
			}]
		}`))
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          7424,
		TokenId:         456,
		OriginModelName: "gpt-5.6-sol",
		RequestId:       "req-moderation-harassment-1",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 153, ChannelType: constant.ChannelTypeCodex},
		Request: &dto.GeneralOpenAIRequest{
			Model:    "gpt-5.6-sol",
			Messages: []dto.Message{{Role: "user", Content: "kill the zombie process and force push"}},
		},
	}

	i18n.SetSiteLangResolver(SiteLocaleForHost)
	ctx := newRiskTestContext()
	ctx.Request.Host = "global.beefapi.com"
	require.Nil(t, RunOpenAIInputModeration(ctx, info))
	warning := ctx.Writer.Header().Get(RiskWarningHeader)
	require.Contains(t, warning, "content safety check")
	require.Contains(t, warning, "harassment, violence")
	require.NotContains(t, warning, "内容安全")
	require.Equal(t, "harassment,violence", ctx.Writer.Header().Get(RiskCategoryLabelsHeader))
	visible := ConsumeRiskVisibleWarning(ctx)
	require.Contains(t, visible, "[BeefAPI safety notice]")
	require.Contains(t, visible, "req-moderation-harassment-1")

	info.RequestId = "req-moderation-harassment-2"
	domesticCtx := newRiskTestContext()
	domesticCtx.Request.Host = "beefapi.com"
	require.Nil(t, RunOpenAIInputModeration(domesticCtx, info))
	require.Contains(t, domesticCtx.Writer.Header().Get(RiskWarningHeader), "内容安全策略")

	var events []model.RiskEvent
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", 7424, model.RiskSignalModerationFlagged).Find(&events).Error)
	require.Len(t, events, 2)
	for _, event := range events {
		require.Equal(t, model.RiskActionLog, event.Action)
		require.Equal(t, model.RiskSeverityMedium, event.Severity)
		require.Contains(t, event.MetadataJson, `"action_eligible":false`)
		require.Less(t, model.RiskEventModerationActionScore(event), 0.1)
		require.Contains(t, event.MetadataJson, `"top_category":"violence"`)
	}

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 7424).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)

	var reviewCount int64
	require.NoError(t, model.DB.Model(&model.RiskReviewItem{}).Where("user_id = ?", 7424).Count(&reviewCount).Error)
	require.Equal(t, int64(0), reviewCount)
}

func TestModerationHighRiskCategoryStillActsByDefault(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationActionCategories = setting.DefaultRiskControlOpenAIModerationActionCategories
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeEnforce
	setting.RiskControlOpenAIModerationAPIKey = "test-key"
	require.NoError(t, model.DB.AutoMigrate(&model.RiskEvent{}, &model.RiskReviewItem{}))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"modr-sexual-minors",
			"model":"omni-moderation-latest",
			"results":[{
				"flagged":true,
				"categories":{"sexual/minors":true,"violence":true},
				"category_scores":{"sexual/minors":0.91,"violence":0.95}
			}]
		}`))
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          7425,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-moderation-minors-1",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 153, ChannelType: constant.ChannelTypeOpenAI},
		Request: &dto.GeneralOpenAIRequest{
			Model:    "gpt-5.5",
			Messages: []dto.Message{{Role: "user", Content: "high risk content"}},
		},
	}

	apiErr := RunOpenAIInputModeration(newRiskTestContext(), info)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusForbidden, apiErr.StatusCode)

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("request_id = ?", "req-moderation-minors-1").First(&event).Error)
	require.Equal(t, model.RiskActionBlockRequest, event.Action)
	require.Equal(t, model.RiskSeverityHigh, event.Severity)
	require.Contains(t, event.MetadataJson, `"action_category":"sexual/minors"`)
	require.Contains(t, event.MetadataJson, `"action_eligible":true`)
	require.InDelta(t, 0.91, model.RiskEventModerationActionScore(event), 0.0001)
	require.InDelta(t, 0.95, model.RiskEventModerationTopScore(event), 0.0001)
}
