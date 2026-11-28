package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func resetOpenAIModerationCooldownMemoryForTest() {
	riskModerationCooldownMemory = sync.Map{}
}

func setupRiskControlTest(t *testing.T) {
	t.Helper()
	oldEnabled := setting.RiskControlEnabled
	oldMode := setting.RiskControlMode
	oldSafetyMode := setting.RiskControlOpenAISafetyIdentifierMode
	oldModerationMode := setting.RiskControlOpenAIModerationMode
	oldModerationBaseURL := setting.RiskControlOpenAIModerationBaseURL
	oldModerationAPIKey := setting.RiskControlOpenAIModerationAPIKey
	oldModerationModel := setting.RiskControlOpenAIModerationModel
	oldModerationTimeoutMs := setting.RiskControlOpenAIModerationTimeoutMs
	oldModerationCooldownSeconds := setting.RiskControlOpenAIModerationUserCooldownSeconds
	oldModerationActionMinScore := setting.RiskControlOpenAIModerationActionMinScore
	oldModerationActionCategories := setting.RiskControlOpenAIModerationActionCategories
	oldAutoUserDisableMode := setting.RiskControlAutoUserDisableMode
	oldUserWhitelist := setting.RiskControlUserWhitelist
	oldSecretVersion := setting.RiskControlSecretVersion
	oldSecret := setting.RiskControlSecret
	oldFailOpen := setting.RiskControlFailOpen
	oldContactQQ := setting.RiskControlContactQQ
	oldCryptoSecret := common.CryptoSecret
	oldRedisEnabled := common.RedisEnabled
	oldDispatchRiskCyberWarningNoticeForUser := dispatchRiskCyberWarningNoticeForUser
	t.Cleanup(func() {
		setting.RiskControlEnabled = oldEnabled
		setting.RiskControlMode = oldMode
		setting.RiskControlOpenAISafetyIdentifierMode = oldSafetyMode
		setting.RiskControlOpenAIModerationMode = oldModerationMode
		setting.RiskControlOpenAIModerationBaseURL = oldModerationBaseURL
		setting.RiskControlOpenAIModerationAPIKey = oldModerationAPIKey
		setting.RiskControlOpenAIModerationModel = oldModerationModel
		setting.RiskControlOpenAIModerationTimeoutMs = oldModerationTimeoutMs
		setting.RiskControlOpenAIModerationUserCooldownSeconds = oldModerationCooldownSeconds
		setting.RiskControlOpenAIModerationActionMinScore = oldModerationActionMinScore
		setting.RiskControlOpenAIModerationActionCategories = oldModerationActionCategories
		setting.RiskControlAutoUserDisableMode = oldAutoUserDisableMode
		setting.RiskControlUserWhitelist = oldUserWhitelist
		setting.RiskControlSecretVersion = oldSecretVersion
		setting.RiskControlSecret = oldSecret
		setting.RiskControlFailOpen = oldFailOpen
		setting.RiskControlContactQQ = oldContactQQ
		common.CryptoSecret = oldCryptoSecret
		common.RedisEnabled = oldRedisEnabled
		dispatchRiskCyberWarningNoticeForUser = oldDispatchRiskCyberWarningNoticeForUser
		model.DB.Exec("DELETE FROM risk_identity_mappings")
		model.DB.Exec("DELETE FROM risk_events")
		model.DB.Exec("DELETE FROM risk_user_states")
		model.DB.Exec("DELETE FROM risk_provider_states")
		model.DB.Exec("DELETE FROM risk_notification_claims")
		model.DB.Exec("DELETE FROM risk_review_items")
		resetOpenAIModerationCooldownMemoryForTest()
	})
	resetOpenAIModerationCooldownMemoryForTest()
	require.NoError(t, model.DB.AutoMigrate(&model.RiskProviderState{}, &model.RiskNotificationClaim{}, &model.RiskReviewItem{}))
	setting.RiskControlEnabled = true
	setting.RiskControlMode = setting.RiskControlModeShadow
	setting.RiskControlOpenAISafetyIdentifierMode = setting.RiskControlModeShadow
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeOff
	setting.RiskControlOpenAIModerationBaseURL = "https://api.openai.com"
	setting.RiskControlOpenAIModerationAPIKey = ""
	setting.RiskControlOpenAIModerationModel = "omni-moderation-latest"
	setting.RiskControlOpenAIModerationTimeoutMs = 2000
	setting.RiskControlOpenAIModerationUserCooldownSeconds = 0
	setting.RiskControlOpenAIModerationActionMinScore = 0.8
	// Legacy fixtures use "violence" as the flagged category; keep every
	// category action-eligible here and cover the default gating separately.
	setting.RiskControlOpenAIModerationActionCategories = "*"
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeOff
	setting.RiskControlUserWhitelist = ""
	setting.RiskControlSecretVersion = "test-v1"
	setting.RiskControlSecret = "risk-test-secret"
	setting.RiskControlFailOpen = true
	setting.RiskControlContactQQ = "1366283741"
	common.CryptoSecret = "fallback-crypto-secret"
	common.RedisEnabled = false
	dispatchRiskCyberWarningNoticeForUser = func(int, time.Time, string, string, ...string) {}
}

func riskRestrictionContext(channelType int, channelID int) *gin.Context {
	ctx := newRiskTestContext()
	ctx.Set("id", 123)
	common.SetContextKey(ctx, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(ctx, constant.ContextKeyChannelId, channelID)
	return ctx
}

func newRiskTestContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set(common.RequestIdKey, "req-risk-test")
	return ctx
}

func TestGenerateOpenAISafetyIdentifierStableAndNonPII(t *testing.T) {
	setupRiskControlTest(t)

	id1a, version1, err := GenerateOpenAISafetyIdentifier(123)
	require.NoError(t, err)
	id1b, version2, err := GenerateOpenAISafetyIdentifier(123)
	require.NoError(t, err)
	id2, _, err := GenerateOpenAISafetyIdentifier(124)
	require.NoError(t, err)

	require.Equal(t, "test-v1", version1)
	require.Equal(t, version1, version2)
	require.Equal(t, id1a, id1b)
	require.NotEqual(t, id1a, id2)
	require.True(t, strings.HasPrefix(id1a, "bf_"))
	require.NotContains(t, id1a, "123")
}

func TestApplyOpenAISafetyIdentifierStripsClientValueAndPersistsMapping(t *testing.T) {
	setupRiskControlTest(t)

	info := &relaycommon.RelayInfo{
		UserId:      123,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI},
	}
	body := []byte(`{"model":"gpt-5","messages":[],"safety_identifier":"client-pii"}`)

	got, err := ApplyOpenAISafetyIdentifier(newRiskTestContext(), info, body)
	require.NoError(t, err)

	payload := map[string]any{}
	require.NoError(t, common.Unmarshal(got, &payload))
	identifier, ok := payload["safety_identifier"].(string)
	require.True(t, ok)
	require.NotEmpty(t, identifier)
	require.NotEqual(t, "client-pii", identifier)
	require.NotContains(t, string(got), "client-pii")
	require.NotContains(t, string(got), "123")

	var mapping model.RiskIdentityMapping
	require.NoError(t, model.DB.Where("user_id = ? AND provider = ?", 123, model.RiskProviderOpenAI).First(&mapping).Error)
	require.Equal(t, identifier, mapping.IdentifierValue)
	require.Equal(t, "test-v1", mapping.SecretVersion)
}

func TestApplyOpenAISafetyIdentifierSkipsWhenRiskControlDisabled(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlEnabled = false

	info := &relaycommon.RelayInfo{
		UserId:      123,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI},
	}
	body := []byte(`{"model":"gpt-5","messages":[]}`)

	got, err := ApplyOpenAISafetyIdentifier(newRiskTestContext(), info, body)
	require.NoError(t, err)

	payload := map[string]any{}
	require.NoError(t, common.Unmarshal(got, &payload))
	require.NotContains(t, payload, "safety_identifier")

	var count int64
	require.NoError(t, model.DB.Model(&model.RiskIdentityMapping{}).Count(&count).Error)
	require.Equal(t, int64(0), count)
}

func TestApplyOpenAISafetyIdentifierSkipsWhenSafetyIdentifierModeOff(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeShadow
	setting.RiskControlOpenAISafetyIdentifierMode = setting.RiskControlModeOff

	info := &relaycommon.RelayInfo{
		UserId:      123,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI},
	}
	body := []byte(`{"model":"gpt-5","messages":[]}`)

	got, err := ApplyOpenAISafetyIdentifier(newRiskTestContext(), info, body)
	require.NoError(t, err)

	payload := map[string]any{}
	require.NoError(t, common.Unmarshal(got, &payload))
	require.NotContains(t, payload, "safety_identifier")

	var count int64
	require.NoError(t, model.DB.Model(&model.RiskIdentityMapping{}).Count(&count).Error)
	require.Equal(t, int64(0), count)
}

func TestApplyOpenAISafetyIdentifierStripsCodexOAuthChannel(t *testing.T) {
	setupRiskControlTest(t)

	info := &relaycommon.RelayInfo{
		UserId:      123,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeCodex},
	}
	body := []byte(`{"model":"gpt-5-codex","input":[],"safety_identifier":"client-pii"}`)

	got, err := ApplyOpenAISafetyIdentifier(newRiskTestContext(), info, body)
	require.NoError(t, err)

	payload := map[string]any{}
	require.NoError(t, common.Unmarshal(got, &payload))
	require.NotContains(t, payload, "safety_identifier")
	require.NotContains(t, string(got), "client-pii")

	var count int64
	require.NoError(t, model.DB.Model(&model.RiskIdentityMapping{}).Count(&count).Error)
	require.Equal(t, int64(0), count)
}

func TestApplyOpenAISafetyIdentifierStripsUnsupportedChannelWhenRiskModeEnabled(t *testing.T) {
	setupRiskControlTest(t)

	info := &relaycommon.RelayInfo{
		UserId:      123,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeAnthropic},
	}
	body := []byte(`{"model":"claude","messages":[],"safety_identifier":"client-pii"}`)

	got, err := ApplyOpenAISafetyIdentifier(newRiskTestContext(), info, body)
	require.NoError(t, err)
	require.NotContains(t, string(got), "safety_identifier")
	require.NotContains(t, string(got), "client-pii")

	var count int64
	require.NoError(t, model.DB.Model(&model.RiskIdentityMapping{}).Count(&count).Error)
	require.Equal(t, int64(0), count)
}

func TestIdentifierBlockedRecordsCriticalRiskEventWithoutViolationFee(t *testing.T) {
	setupRiskControlTest(t)

	ctx := newRiskTestContext()
	apiErr := types.NewOpenAIError(
		errors.New("safety identifier blocked for this request"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusForbidden,
		types.ErrOptionWithSkipRetry(),
	)
	info := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5",
		RequestId:       "req-risk-test",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeOpenAI,
			ChannelId:   789,
		},
	}

	require.False(t, shouldChargeViolationFee(apiErr))
	require.False(t, ShouldChargeRiskSignalViolationFee(apiErr))

	RecordRiskSignalFromRelayError(ctx, info, apiErr)

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("request_id = ?", "req-risk-test").First(&event).Error)
	require.Equal(t, 123, event.UserId)
	require.Equal(t, 456, event.TokenId)
	require.Equal(t, 789, event.ChannelId)
	require.Equal(t, "gpt-5", event.ModelName)
	require.Equal(t, model.RiskSourceOpenAISafetyIdentifier, event.Source)
	require.Equal(t, model.RiskSignalIdentifierBlocked, event.Signal)
	require.Equal(t, model.RiskSeverityCritical, event.Severity)
	require.Equal(t, model.RiskActionReview, event.Action)
	require.NotContains(t, event.MetadataJson, "prompt")
	require.NotContains(t, event.MetadataJson, "output")

	var review model.RiskReviewItem
	require.NoError(t, model.DB.Where("open_key = ?", model.RiskReviewOpenKey(123, model.RiskProviderOpenAI, model.RiskSignalIdentifierBlocked)).First(&review).Error)
	require.Equal(t, model.RiskReviewStatusOpen, review.Status)
	require.Equal(t, model.RiskSignalIdentifierBlocked, review.Signal)
	require.Equal(t, model.RiskSeverityCritical, review.Severity)
	require.Equal(t, 1, review.EventCount)
	require.Equal(t, event.Id, review.FirstEventId)
	require.Equal(t, event.Id, review.LastEventId)
	require.NotContains(t, review.MetadataJson, "prompt")
	require.NotContains(t, review.MetadataJson, "output")
}

func TestIdentifierBlockedInEnforceRestrictsOnlyOpenAIProvider(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce

	ctx := newRiskTestContext()
	apiErr := types.NewOpenAIError(
		errors.New("safety identifier blocked for this request"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusForbidden,
		types.ErrOptionWithSkipRetry(),
	)
	info := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5",
		RequestId:       "req-risk-enforce-identifier",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeOpenAI,
			ChannelId:   789,
		},
	}

	RecordRiskSignalFromRelayError(ctx, info, apiErr)

	state, err := model.GetRiskProviderState(123, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.True(t, model.IsRiskProviderStateActive(state))
	require.Equal(t, model.RiskSignalIdentifierBlocked, state.ReasonCode)

	require.NotNil(t, CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeOpenAI, 789), info))
	require.NotNil(t, CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeCodex, 790), info))
	require.Nil(t, CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeAnthropic, 791), info))
	require.Nil(t, CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeGemini, 792), info))
}

func TestIdentifierBlockedWithFeeMarkerDoesNotNormalizeToViolationFee(t *testing.T) {
	setupRiskControlTest(t)

	apiErr := types.NewOpenAIError(
		errors.New("safety identifier blocked for this request: Failed check: SAFETY_CHECK_TYPE"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusForbidden,
		types.ErrOptionWithSkipRetry(),
	)

	normalized := NormalizeViolationFeeError(apiErr)

	require.False(t, IsViolationFeeCode(normalized.GetErrorCode()))
	require.False(t, shouldChargeViolationFee(normalized))
	require.False(t, ShouldChargeRiskSignalViolationFee(normalized))
	classification, ok := ClassifyRiskSignal(normalized)
	require.True(t, ok)
	require.Equal(t, model.RiskSignalIdentifierBlocked, classification.Signal)
}

func TestPolicyViolationCanMapToViolationFeeSignal(t *testing.T) {
	setupRiskControlTest(t)

	apiErr := types.NewOpenAIError(
		fmt.Errorf("content violates usage guidelines"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)

	classification, ok := ClassifyRiskSignal(apiErr)
	require.True(t, ok)
	require.Equal(t, model.RiskSignalPolicyViolation, classification.Signal)
	require.True(t, ShouldChargeRiskSignalViolationFee(apiErr))
}

func TestGenericPolicyViolationIsAuditOnlyAndNotFeeEligible(t *testing.T) {
	setupRiskControlTest(t)

	apiErr := types.NewOpenAIError(
		fmt.Errorf("policy violation: request rejected by upstream"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)

	classification, ok := ClassifyRiskSignal(apiErr)
	require.True(t, ok)
	require.Equal(t, model.RiskSignalPolicyViolation, classification.Signal)
	require.Equal(t, false, classification.Metadata["fee_enabled"])
	require.False(t, ShouldChargeRiskSignalViolationFee(apiErr))
	require.False(t, shouldChargeViolationFee(apiErr))
}

func TestCursorAgentV1PolicyTrailerClassifiesAsCyberPolicy(t *testing.T) {
	apiErr := types.NewOpenAIError(
		fmt.Errorf("cursor Agent v1 Connect error invalid_argument: Request blocked by Anthropic: We are unable to complete this request because it was blocked under Anthropic's Usage Policy. (action: cyber_policy_review) [CONTENT_POLICY]"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadRequest,
	)
	classification, ok := ClassifyRiskSignal(apiErr)
	require.True(t, ok)
	require.Equal(t, model.RiskSignalPolicyViolation, classification.Signal)
	require.Equal(t, "cyber_policy", classification.Metadata["policy_family"])
	require.Equal(t, false, classification.Metadata["fee_enabled"])
}

func TestCyberPolicyViolationIsRecordedWithAttribution(t *testing.T) {
	setupRiskControlTest(t)

	ctx := newRiskTestContext()
	apiErr := types.NewOpenAIError(
		fmt.Errorf("cyber_policy: This content was flagged for possible cybersecurity risk"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusForbidden,
		types.ErrOptionWithSkipRetry(),
	)
	info := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-cyber-policy",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeOpenAI,
			ChannelId:   789,
		},
	}

	classification, ok := ClassifyRiskSignal(apiErr)
	require.True(t, ok)
	require.Equal(t, model.RiskSourceUpstreamPolicyError, classification.Source)
	require.Equal(t, model.RiskSignalPolicyViolation, classification.Signal)
	require.Equal(t, "cyber_policy", classification.Metadata["policy_family"])
	require.Equal(t, false, classification.Metadata["fee_enabled"])
	require.False(t, ShouldChargeRiskSignalViolationFee(apiErr))

	RecordRiskSignalFromRelayError(ctx, info, apiErr)

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("request_id = ?", "req-cyber-policy").First(&event).Error)
	require.Equal(t, 123, event.UserId)
	require.Equal(t, 456, event.TokenId)
	require.Equal(t, 789, event.ChannelId)
	require.Equal(t, "gpt-5.5", event.ModelName)
	require.Equal(t, model.RiskSourceUpstreamPolicyError, event.Source)
	require.Equal(t, model.RiskSignalPolicyViolation, event.Signal)
	require.Contains(t, event.MetadataJson, "cyber_policy")
	require.NotContains(t, event.MetadataJson, "prompt")
	require.NotContains(t, event.MetadataJson, "output")
}

func TestCyberPolicyFirstEventSendsOneWarningPer24Hours(t *testing.T) {
	setupRiskControlTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{
		Id:       610,
		Username: "risk-cyber-warning-user",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-cyber-warning-610",
	}).Error)

	type warningCall struct {
		userID    int
		requestID string
		modelName string
	}
	var warningCalls []warningCall
	dispatchRiskCyberWarningNoticeForUser = func(userID int, _ time.Time, requestID string, modelName string, _ ...string) {
		warningCalls = append(warningCalls, warningCall{
			userID:    userID,
			requestID: requestID,
			modelName: modelName,
		})
	}

	recordCyberPolicyRiskEventForTest(t, 610, "req-cyber-warning-first")
	recordCyberPolicyRiskEventForTest(t, 610, "req-cyber-warning-second")
	require.NoError(t, model.DB.Model(&model.RiskEvent{}).
		Where("user_id = ? AND signal IN ?", 610, []string{
			model.RiskSignalPolicyViolation,
			model.RiskSignalAutoCyberWarning,
		}).
		Update("created_at", time.Now().Add(-25*time.Hour)).Error)
	require.NoError(t, model.DB.Model(&model.RiskNotificationClaim{}).
		Where(
			"user_id = ? AND provider = ? AND kind = ?",
			610,
			model.RiskProviderOpenAI,
			model.RiskNotificationKindCyberFirstWarning,
		).
		Update("claimed_at", time.Now().Add(-25*time.Hour)).Error)
	recordCyberPolicyRiskEventForTest(t, 610, "req-cyber-warning-next-window")

	require.Equal(t, []warningCall{
		{
			userID:    610,
			requestID: "req-cyber-warning-first",
			modelName: "gpt-5.5",
		},
		{
			userID:    610,
			requestID: "req-cyber-warning-next-window",
			modelName: "gpt-5.5",
		},
	}, warningCalls)

	var warningEvents []model.RiskEvent
	require.NoError(t, model.DB.Where(
		"user_id = ? AND source = ? AND signal = ?",
		610,
		model.RiskSourceAuto,
		model.RiskSignalAutoCyberWarning,
	).Order("id asc").Find(&warningEvents).Error)
	require.Len(t, warningEvents, 2)
	require.Equal(t, "req-cyber-warning-first", warningEvents[0].RequestId)
	require.Equal(t, "req-cyber-warning-next-window", warningEvents[1].RequestId)
	require.Contains(t, warningEvents[0].MetadataJson, `"policy_family":"cyber_policy"`)

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 610).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)
}

func TestCyberPolicyWhitelistedUserGetsWarningWithoutEnforcement(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	setting.RiskControlUserWhitelist = "#611"
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskEvent{}, &model.RiskReviewItem{}, &model.RiskProviderState{}))
	require.NoError(t, model.DB.Create(&model.User{
		Id:       611,
		Username: "risk-cyber-whitelist-user",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-cyber-whitelist-611",
	}).Error)

	warningCount := 0
	dispatchRiskCyberWarningNoticeForUser = func(userID int, _ time.Time, requestID string, modelName string, _ ...string) {
		require.Equal(t, 611, userID)
		require.Equal(t, "req-cyber-whitelist-first", requestID)
		require.Equal(t, "gpt-5.5", modelName)
		warningCount++
	}

	recordCyberPolicyRiskEventForTest(t, 611, "req-cyber-whitelist-first")
	recordCyberPolicyRiskEventForTest(t, 611, "req-cyber-whitelist-second")

	require.Equal(t, 1, warningCount)
	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 611).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)
	var reviewCount int64
	require.NoError(t, model.DB.Model(&model.RiskReviewItem{}).Where("user_id = ?", 611).Count(&reviewCount).Error)
	require.Zero(t, reviewCount)
	state, err := model.GetRiskProviderState(611, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.Nil(t, state)
}

func TestNormalizeCyberPolicyUserFacingErrorSkipsRetryAndKeepsRawError(t *testing.T) {
	setupRiskControlTest(t)

	apiErr := types.NewOpenAIError(
		fmt.Errorf("cyber_policy: This content was flagged for possible cybersecurity risk"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadRequest,
	)

	normalized := NormalizeRiskSignalUserError(apiErr)
	require.NotNil(t, normalized)
	require.Equal(t, http.StatusBadRequest, normalized.StatusCode)
	require.Equal(t, types.ErrorCodeAccessDenied, normalized.GetErrorCode())
	require.True(t, types.IsSkipRetryError(normalized))
	require.Contains(t, normalized.Error(), "类别：网络安全策略")
	require.Contains(t, strings.ToLower(normalized.RawError()), "cyber_policy")
	require.NotContains(t, normalized.ToOpenAIError().Message, "This content was flagged")
}

func TestGenericPolicyViolationNormalizesToUpstreamPolicyUserMessage(t *testing.T) {
	setupRiskControlTest(t)

	apiErr := types.NewOpenAIError(
		fmt.Errorf("policy violation: request rejected by upstream"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusForbidden,
	)

	normalized := NormalizeRiskSignalUserError(apiErr)
	require.NotNil(t, normalized)
	require.NotSame(t, apiErr, normalized)
	require.Equal(t, http.StatusForbidden, normalized.StatusCode)
	require.Equal(t, types.ErrorCodeAccessDenied, normalized.GetErrorCode())
	require.True(t, types.IsSkipRetryError(normalized))
	require.Contains(t, normalized.Error(), "上游内容安全策略")
	require.Contains(t, normalized.Error(), "类别：内容安全")
	require.NotContains(t, normalized.Error(), "网络安全策略")
	require.NotContains(t, normalized.ToOpenAIError().Message, "request rejected by upstream")
	require.Contains(t, strings.ToLower(normalized.RawError()), "policy violation")
}

func TestContentPolicyViolationCodeNormalizesToUpstreamPolicyUserMessage(t *testing.T) {
	setupRiskControlTest(t)

	apiErr := types.WithOpenAIError(types.OpenAIError{
		Message: "HTTP 400: content_policy_violation",
		Type:    "invalid_request_error",
		Code:    "content_policy_violation",
	}, http.StatusBadRequest)

	normalized := NormalizeRiskSignalUserError(apiErr)
	require.NotNil(t, normalized)
	require.Equal(t, http.StatusBadRequest, normalized.StatusCode)
	require.Equal(t, types.ErrorCodeAccessDenied, normalized.GetErrorCode())
	require.True(t, types.IsSkipRetryError(normalized))
	require.Contains(t, normalized.Error(), "本次请求已被上游拒绝")
	require.Contains(t, normalized.Error(), "类别：内容安全")
	require.NotContains(t, normalized.ToOpenAIError().Message, "content_policy_violation")
	require.Contains(t, strings.ToLower(normalized.RawError()), "content_policy_violation")
}

func TestViolationFeePolicyUserMessagePreservesFeeCodeAndRawError(t *testing.T) {
	setupRiskControlTest(t)

	apiErr := types.NewOpenAIError(
		fmt.Errorf("Content violates usage guidelines"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadRequest,
	)

	feeErr := NormalizeViolationFeeError(apiErr)
	require.True(t, IsViolationFeeCode(feeErr.GetErrorCode()))

	normalized := NormalizeRiskSignalUserError(feeErr)
	require.NotNil(t, normalized)
	require.True(t, IsViolationFeeCode(normalized.GetErrorCode()))
	require.True(t, types.IsSkipRetryError(normalized))
	require.True(t, ShouldChargeRiskSignalViolationFee(normalized))
	require.Contains(t, normalized.Error(), "上游内容安全策略")
	require.Contains(t, strings.ToLower(normalized.RawError()), "content violates usage guidelines")
	require.NotContains(t, normalized.ToOpenAIError().Message, "Content violates usage guidelines")
}

func TestRiskAccountDisabledNoticeEmailUsesConfiguredContact(t *testing.T) {
	setupRiskControlTest(t)

	setting.RiskControlContactQQ = "424242"
	_, htmlContent := buildRiskAccountDisabledNoticeEmail("risk@example.com", model.RiskSignalModerationFlagged, "骚扰/辱骂/攻击类内容（最高分 0.526）")
	require.Contains(t, htmlContent, "424242")
	require.Contains(t, htmlContent, "骚扰/辱骂/攻击类内容（最高分 0.526）")
	require.NotContains(t, htmlContent, "cyber policy")
	require.NotContains(t, htmlContent, "1366283741")

	setting.RiskControlContactQQ = ""
	_, htmlContent = buildRiskAccountDisabledNoticeEmail("risk@example.com", model.RiskSignalPolicyViolation, "")
	require.Contains(t, htmlContent, "请联系管理员反馈")
	require.NotContains(t, htmlContent, "1366283741")
}

func TestRiskTemporaryDisableAndRestoreEmailsIncludeExpectedState(t *testing.T) {
	setupRiskControlTest(t)

	restoreAt := time.Date(2026, 6, 30, 23, 17, 0, 0, time.Local)
	_, htmlContent := buildRiskAccountTemporaryDisabledNoticeEmail("risk@example.com", model.RiskSignalModerationFlagged, "暴力内容", restoreAt)
	require.Contains(t, htmlContent, "账号已临时停用 6 小时")
	require.Contains(t, htmlContent, "预计恢复时间")
	require.Contains(t, htmlContent, "2026-06-30 23:17:00")
	require.Contains(t, htmlContent, "暴力内容")

	_, htmlContent = buildRiskAccountRestoredNoticeEmail("risk@example.com")
	require.Contains(t, htmlContent, "账号临时风控停用已到期")
	require.Contains(t, htmlContent, "系统已自动恢复账号使用权限")
}

func TestRiskCyberWarningEmailIncludesTraceWithoutRequestContent(t *testing.T) {
	setupRiskControlTest(t)

	detectedAt := time.Date(2026, 7, 24, 8, 35, 23, 0, time.Local)
	subject, htmlContent := buildRiskCyberWarningNoticeEmail(
		"risk@example.com",
		detectedAt,
		"req-cyber-warning-email",
		"gpt-5.6-sol",
	)

	require.Contains(t, subject, "Cyber")
	require.Contains(t, htmlContent, "首次安全预警")
	require.Contains(t, htmlContent, "本次预警不会停用你的账号")
	require.Contains(t, htmlContent, "2026-07-24 08:35:23")
	require.Contains(t, htmlContent, "req-cyber-warning-email")
	require.Contains(t, htmlContent, "gpt-5.6-sol")
	require.NotContains(t, htmlContent, "prompt")
	require.NotContains(t, htmlContent, "请求正文")
}

func TestCheckRiskProviderRestrictionBlocksOnlyOpenAIProviderInEnforceMode(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	cyberWarningCount := 0
	dispatchRiskCyberWarningNoticeForUser = func(int, time.Time, string, string, ...string) {
		cyberWarningCount++
	}

	require.NoError(t, model.UpsertRiskProviderState(&model.RiskProviderState{
		UserId:        123,
		Provider:      model.RiskProviderOpenAI,
		State:         model.RiskStateRestricted,
		ReasonCode:    model.RiskSignalIdentifierBlocked,
		ReasonSummary: "OpenAI blocked this safety identifier",
		UpdatedBy:     "admin:1",
	}))

	baseInfo := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5",
		RequestId:       "req-provider-restrict-openai",
	}

	err := CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeOpenAI, 789), baseInfo)
	require.NotNil(t, err)
	require.Equal(t, http.StatusForbidden, err.StatusCode)
	require.Equal(t, types.ErrorCodeAccessDenied, err.GetErrorCode())
	require.False(t, ShouldChargeRiskSignalViolationFee(err))
	require.False(t, shouldChargeViolationFee(err))

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("request_id = ?", "req-provider-restrict-openai").First(&event).Error)
	require.Equal(t, 123, event.UserId)
	require.Equal(t, 456, event.TokenId)
	require.Equal(t, 789, event.ChannelId)
	require.Equal(t, model.RiskProviderOpenAI, event.Provider)
	require.Equal(t, model.RiskSourceManual, event.Source)
	require.Equal(t, model.RiskSignalKnownBadBlocked, event.Signal)
	require.Equal(t, model.RiskActionBlockRequest, event.Action)
	require.NotContains(t, event.MetadataJson, "prompt")
	require.NotContains(t, event.MetadataJson, "output")

	codexInfo := *baseInfo
	codexInfo.RequestId = "req-provider-restrict-codex"
	err = CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeCodex, 790), &codexInfo)
	require.NotNil(t, err)
	require.Equal(t, http.StatusForbidden, err.StatusCode)

	claudeInfo := *baseInfo
	claudeInfo.RequestId = "req-provider-restrict-claude"
	require.Nil(t, CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeAnthropic, 791), &claudeInfo))

	geminiInfo := *baseInfo
	geminiInfo.RequestId = "req-provider-restrict-gemini"
	require.Nil(t, CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeGemini, 792), &geminiInfo))

	otherUserInfo := *baseInfo
	otherUserInfo.UserId = 124
	otherUserInfo.RequestId = "req-provider-restrict-other-user"
	require.Nil(t, CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeOpenAI, 793), &otherUserInfo))
	require.Zero(t, cyberWarningCount, "known_bad_blocked provider prechecks must not dispatch Cyber warnings")
}

func TestCheckRiskProviderRestrictionRequiresEnforceAndActiveState(t *testing.T) {
	setupRiskControlTest(t)

	require.NoError(t, model.UpsertRiskProviderState(&model.RiskProviderState{
		UserId:        123,
		Provider:      model.RiskProviderOpenAI,
		State:         model.RiskStateRestricted,
		ReasonCode:    model.RiskSignalIdentifierBlocked,
		ReasonSummary: "shadow only",
		UpdatedBy:     "admin:1",
	}))
	info := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5",
		RequestId:       "req-provider-restrict-shadow",
	}

	setting.RiskControlMode = setting.RiskControlModeShadow
	require.Nil(t, CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeOpenAI, 789), info))

	expiredAt := time.Now().Add(-time.Minute)
	require.NoError(t, model.UpsertRiskProviderState(&model.RiskProviderState{
		UserId:    123,
		Provider:  model.RiskProviderOpenAI,
		State:     model.RiskStateRestricted,
		ExpiresAt: &expiredAt,
		UpdatedBy: "admin:1",
	}))
	setting.RiskControlMode = setting.RiskControlModeEnforce
	require.Nil(t, CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeOpenAI, 789), info))
}

func TestCheckRiskProviderRestrictionFallsBackToSessionUserContextForAudit(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce

	require.NoError(t, model.UpsertRiskProviderState(&model.RiskProviderState{
		UserId:        123,
		Provider:      model.RiskProviderOpenAI,
		State:         model.RiskStateRestricted,
		ReasonCode:    model.RiskSignalIdentifierBlocked,
		ReasonSummary: "restricted by admin",
		UpdatedBy:     "admin:1",
	}))
	info := &relaycommon.RelayInfo{
		UserId:          0,
		TokenId:         0,
		OriginModelName: "gpt-5",
		RequestId:       "req-provider-restrict-session",
	}

	err := CheckRiskProviderRestriction(riskRestrictionContext(constant.ChannelTypeOpenAI, 789), info)
	require.NotNil(t, err)
	require.Equal(t, http.StatusForbidden, err.StatusCode)

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("request_id = ?", "req-provider-restrict-session").First(&event).Error)
	require.Equal(t, 123, event.UserId)
	require.Equal(t, 0, event.TokenId)
	require.Equal(t, 789, event.ChannelId)
}

func TestPolicyViolationThresholdsReviewThenRestrictInEnforceMode(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()
	classification := RiskSignalClassification{
		Source:   model.RiskSourceUpstreamPolicyError,
		Signal:   model.RiskSignalPolicyViolation,
		Severity: model.RiskSeverityHigh,
		Action:   model.RiskActionReview,
	}

	for i := 0; i < 2; i++ {
		event := &model.RiskEvent{
			RequestId: fmt.Sprintf("req-policy-review-%d", i),
			UserId:    123,
			TokenId:   456,
			ChannelId: 789,
			ModelName: "gpt-5",
			Provider:  model.RiskProviderOpenAI,
			Source:    classification.Source,
			Signal:    classification.Signal,
			Severity:  classification.Severity,
			Mode:      setting.RiskControlModeShadow,
			Action:    classification.Action,
			CreatedAt: time.Now(),
		}
		require.NoError(t, model.RecordRiskEvent(event))
		applyRiskEventDecision(ctx, event, classification, setting.RiskControlModeShadow)
	}

	var review model.RiskReviewItem
	require.NoError(t, model.DB.Where("open_key = ?", model.RiskReviewOpenKey(123, model.RiskProviderOpenAI, model.RiskSignalPolicyViolation)).First(&review).Error)
	require.Equal(t, model.RiskReviewStatusOpen, review.Status)
	require.Equal(t, 1, review.EventCount)

	state, err := model.GetRiskProviderState(123, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.Nil(t, state)

	enforceEvent := &model.RiskEvent{
		RequestId: "req-policy-restrict",
		UserId:    123,
		TokenId:   456,
		ChannelId: 789,
		ModelName: "gpt-5",
		Provider:  model.RiskProviderOpenAI,
		Source:    classification.Source,
		Signal:    classification.Signal,
		Severity:  classification.Severity,
		Mode:      setting.RiskControlModeEnforce,
		Action:    classification.Action,
		CreatedAt: time.Now(),
	}
	require.NoError(t, model.RecordRiskEvent(enforceEvent))
	applyRiskEventDecision(ctx, enforceEvent, classification, setting.RiskControlModeEnforce)

	state, err = model.GetRiskProviderState(123, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.True(t, model.IsRiskProviderStateActive(state))
	require.Equal(t, model.RiskSignalPolicyViolation, state.ReasonCode)
}

func TestModerationThresholdCreatesReviewOnlyWithoutProviderRestrict(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()
	classification := RiskSignalClassification{
		Source:   model.RiskSourceOpenAIModeration,
		Signal:   model.RiskSignalModerationFlagged,
		Severity: model.RiskSeverityMedium,
		Action:   model.RiskActionReview,
	}

	for i := 0; i < 2; i++ {
		event := &model.RiskEvent{
			RequestId:    fmt.Sprintf("req-moderation-%d", i),
			UserId:       123,
			TokenId:      456,
			ChannelId:    789,
			ModelName:    "gpt-5",
			Provider:     model.RiskProviderOpenAI,
			Source:       classification.Source,
			Signal:       classification.Signal,
			Severity:     classification.Severity,
			Mode:         setting.RiskControlModeEnforce,
			Action:       classification.Action,
			MetadataJson: `{"top_score":0.99}`,
			CreatedAt:    time.Now(),
		}
		require.NoError(t, model.RecordRiskEvent(event))
		applyRiskEventDecision(ctx, event, classification, setting.RiskControlModeEnforce)
	}

	var review model.RiskReviewItem
	require.NoError(t, model.DB.Where("open_key = ?", model.RiskReviewOpenKey(123, model.RiskProviderOpenAI, model.RiskSignalModerationFlagged)).First(&review).Error)
	require.Equal(t, model.RiskReviewStatusOpen, review.Status)
	require.Equal(t, model.RiskSignalModerationFlagged, review.Signal)

	state, err := model.GetRiskProviderState(123, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.Nil(t, state)
}

func TestRiskAutoUserDisableModeOffKeepsReviewOnly(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 601, Username: "risk-auto-off-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "risk-auto-off-601"}).Error)

	classification := RiskSignalClassification{
		Source:   model.RiskSourceUpstreamPolicyError,
		Signal:   model.RiskSignalPolicyViolation,
		Severity: model.RiskSeverityHigh,
		Action:   model.RiskActionReview,
	}
	for i := 0; i < 2; i++ {
		event := riskAutoUserDisableThresholdEvent(601, fmt.Sprintf("req-auto-off-%d", i), classification)
		require.NoError(t, model.RecordRiskEvent(event))
		applyRiskEventDecision(ctx, event, classification, setting.RiskControlModeShadow)
	}

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 601).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)
	var review model.RiskReviewItem
	require.NoError(t, model.DB.Where("open_key = ?", model.RiskReviewOpenKey(601, model.RiskProviderOpenAI, model.RiskSignalPolicyViolation)).First(&review).Error)
	require.Equal(t, model.RiskReviewStatusOpen, review.Status)
}

func TestRiskAutoUserDisableTemporarilyDisablesOnFirstThreshold(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 602, Username: "risk-auto-temp-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "risk-auto-temp-602"}).Error)

	classification := RiskSignalClassification{
		Source:   model.RiskSourceUpstreamPolicyError,
		Signal:   model.RiskSignalPolicyViolation,
		Severity: model.RiskSeverityHigh,
		Action:   model.RiskActionReview,
	}
	beforeRestoreAt := time.Now().Add(riskTemporaryUserDisableDuration - 5*time.Second)
	for i := 0; i < 2; i++ {
		event := riskAutoUserDisableThresholdEvent(602, fmt.Sprintf("req-auto-temp-%d", i), classification)
		require.NoError(t, model.RecordRiskEvent(event))
		applyRiskEventDecision(ctx, event, classification, setting.RiskControlModeShadow)
	}
	afterRestoreAt := time.Now().Add(riskTemporaryUserDisableDuration + 5*time.Second)

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 602).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)
	state, err := model.GetRiskUserState(602)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, model.RiskStateFrozen, state.State)
	require.Equal(t, model.RiskSignalAutoTempDisableUser, state.ReasonCode)
	require.NotNil(t, state.FrozenUntil)
	require.True(t, state.FrozenUntil.After(beforeRestoreAt), "restore time %s should be after %s", state.FrozenUntil, beforeRestoreAt)
	require.True(t, state.FrozenUntil.Before(afterRestoreAt), "restore time %s should be before %s", state.FrozenUntil, afterRestoreAt)

	var review model.RiskReviewItem
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", 602, model.RiskSignalPolicyViolation).First(&review).Error)
	require.Equal(t, model.RiskReviewStatusTempDisabled, review.Status)
	require.Contains(t, review.OpenKey, "closed:")

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("user_id = ? AND source = ? AND signal = ?", 602, model.RiskSourceAuto, model.RiskSignalAutoTempDisableUser).First(&event).Error)
	require.Equal(t, model.RiskActionDisableUser, event.Action)
	require.NotContains(t, event.MetadataJson, "prompt")
	require.NotContains(t, event.MetadataJson, "output")
}

func TestRiskAutoUserDisablePermanentlyDisablesAfterRestoredTemporaryDisable(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 603, Username: "risk-auto-ban-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "risk-auto-ban-603"}).Error)
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    "req-prior-auto-temp",
		UserId:       603,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceAuto,
		Signal:       model.RiskSignalAutoTempDisableUser,
		Severity:     model.RiskSeverityHigh,
		Mode:         setting.RiskControlModeEnforce,
		Action:       model.RiskActionDisableUser,
		MetadataJson: "{}",
		CreatedAt:    time.Now().Add(-8 * time.Hour),
	}))
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    "req-prior-auto-restore",
		UserId:       603,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceManual,
		Signal:       model.RiskSignalManualTempRestoreUser,
		Severity:     model.RiskSeverityInfo,
		Mode:         "auto",
		Action:       model.RiskActionNone,
		MetadataJson: "{}",
		CreatedAt:    time.Now().Add(-2 * time.Hour),
	}))
	require.NoError(t, model.UpsertRiskUserState(&model.RiskUserState{
		UserId:        603,
		State:         model.RiskStateClear,
		ReasonCode:    model.RiskSignalManualTempRestoreUser,
		ReasonSummary: "temporary disable restored before repeated violation",
		UpdatedBy:     "risk-control:auto",
	}))

	classification := RiskSignalClassification{
		Source:   model.RiskSourceUpstreamPolicyError,
		Signal:   model.RiskSignalPolicyViolation,
		Severity: model.RiskSeverityHigh,
		Action:   model.RiskActionReview,
	}
	for i := 0; i < 2; i++ {
		event := riskAutoUserDisableThresholdEvent(603, fmt.Sprintf("req-auto-ban-%d", i), classification)
		require.NoError(t, model.RecordRiskEvent(event))
		applyRiskEventDecision(ctx, event, classification, setting.RiskControlModeShadow)
		if i == 0 {
			var user model.User
			require.NoError(t, model.DB.Where("id = ?", 603).First(&user).Error)
			require.Equal(t, common.UserStatusEnabled, user.Status, "generic policy events still require the normal threshold")
		}
	}

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 603).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)
	var review model.RiskReviewItem
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", 603, model.RiskSignalPolicyViolation).First(&review).Error)
	require.Equal(t, model.RiskReviewStatusDisabled, review.Status)

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("user_id = ? AND source = ? AND signal = ?", 603, model.RiskSourceAuto, model.RiskSignalAutoDisableUser).First(&event).Error)
	require.Equal(t, model.RiskActionDisableUser, event.Action)
}

func TestCyberPolicySingleEventAfterRestoredAutoTemporaryDisablePermanentlyDisables(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{
		Id:       612,
		Username: "risk-cyber-repeat-ban-user",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-cyber-repeat-ban-612",
	}).Error)
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    "req-cyber-prior-auto-temp",
		UserId:       612,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceAuto,
		Signal:       model.RiskSignalAutoTempDisableUser,
		Severity:     model.RiskSeverityHigh,
		Mode:         setting.RiskControlModeEnforce,
		Action:       model.RiskActionDisableUser,
		MetadataJson: "{}",
		CreatedAt:    time.Now().Add(-8 * time.Hour),
	}))
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    "req-cyber-prior-auto-restore",
		UserId:       612,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceManual,
		Signal:       model.RiskSignalManualTempRestoreUser,
		Severity:     model.RiskSeverityInfo,
		Mode:         "auto",
		Action:       model.RiskActionNone,
		MetadataJson: "{}",
		CreatedAt:    time.Now().Add(-2 * time.Hour),
	}))
	require.NoError(t, model.UpsertRiskUserState(&model.RiskUserState{
		UserId:        612,
		State:         model.RiskStateClear,
		ReasonCode:    model.RiskSignalManualTempRestoreUser,
		ReasonSummary: "temporary disable restored before cyber repeat",
		UpdatedBy:     "risk-control:auto",
	}))

	warningCount := 0
	dispatchRiskCyberWarningNoticeForUser = func(int, time.Time, string, string, ...string) {
		warningCount++
	}

	recordCyberPolicyRiskEventForTest(t, 612, "req-cyber-repeat-ban")
	recordCyberPolicyRiskEventForTest(t, 612, "req-cyber-repeat-after-permanent")

	require.Zero(t, warningCount, "the permanent-disable notice replaces the first-warning email")
	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 612).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)

	state, err := model.GetRiskUserState(612)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, model.RiskStateFrozen, state.State)
	require.Equal(t, model.RiskSignalAutoDisableUser, state.ReasonCode)
	require.Nil(t, state.FrozenUntil)

	var review model.RiskReviewItem
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", 612, model.RiskSignalPolicyViolation).First(&review).Error)
	require.Equal(t, model.RiskReviewStatusDisabled, review.Status)
	var reviewCount int64
	require.NoError(t, model.DB.Model(&model.RiskReviewItem{}).Where(
		"user_id = ? AND signal = ?",
		612,
		model.RiskSignalPolicyViolation,
	).Count(&reviewCount).Error)
	require.Equal(t, int64(1), reviewCount, "post-permanent Cyber must not reopen a review item")

	var permanentEvent model.RiskEvent
	require.NoError(t, model.DB.Where(
		"user_id = ? AND source = ? AND signal = ?",
		612,
		model.RiskSourceAuto,
		model.RiskSignalAutoDisableUser,
	).First(&permanentEvent).Error)
	require.Equal(t, "req-cyber-repeat-ban", permanentEvent.RequestId)
	var permanentEventCount int64
	require.NoError(t, model.DB.Model(&model.RiskEvent{}).Where(
		"user_id = ? AND source = ? AND signal = ?",
		612,
		model.RiskSourceAuto,
		model.RiskSignalAutoDisableUser,
	).Count(&permanentEventCount).Error)
	require.Equal(t, int64(1), permanentEventCount)

	var warningEventCount int64
	require.NoError(t, model.DB.Model(&model.RiskEvent{}).Where(
		"user_id = ? AND source = ? AND signal = ?",
		612,
		model.RiskSourceAuto,
		model.RiskSignalAutoCyberWarning,
	).Count(&warningEventCount).Error)
	require.Zero(t, warningEventCount)
}

func TestCyberPolicyConcurrentRepeatPermanentlyDisablesOnceWithoutOpenReview(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce

	dsn := "file:" + filepath.Join(t.TempDir(), "risk-cyber-repeat.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	sqlDB.SetMaxIdleConns(8)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.RiskEvent{},
		&model.RiskUserState{},
		&model.RiskReviewItem{},
		&model.RiskNotificationClaim{},
	))

	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = oldDB
		_ = sqlDB.Close()
	})

	require.NoError(t, model.DB.Create(&model.User{
		Id:       615,
		Username: "risk-cyber-concurrent-repeat-user",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-cyber-concurrent-repeat-615",
	}).Error)
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    "req-cyber-concurrent-prior-auto-temp",
		UserId:       615,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceAuto,
		Signal:       model.RiskSignalAutoTempDisableUser,
		Severity:     model.RiskSeverityHigh,
		Mode:         setting.RiskControlModeEnforce,
		Action:       model.RiskActionDisableUser,
		MetadataJson: "{}",
		CreatedAt:    time.Now().Add(-8 * time.Hour),
	}))

	events := []*model.RiskEvent{
		{
			RequestId:    "req-cyber-concurrent-repeat-1",
			UserId:       615,
			Provider:     model.RiskProviderOpenAI,
			Source:       model.RiskSourceUpstreamPolicyError,
			Signal:       model.RiskSignalPolicyViolation,
			Severity:     model.RiskSeverityHigh,
			Mode:         setting.RiskControlModeEnforce,
			Action:       model.RiskActionReview,
			MetadataJson: `{"policy_family":"cyber_policy"}`,
			CreatedAt:    time.Now(),
		},
		{
			RequestId:    "req-cyber-concurrent-repeat-2",
			UserId:       615,
			Provider:     model.RiskProviderOpenAI,
			Source:       model.RiskSourceUpstreamPolicyError,
			Signal:       model.RiskSignalPolicyViolation,
			Severity:     model.RiskSeverityHigh,
			Mode:         setting.RiskControlModeEnforce,
			Action:       model.RiskActionReview,
			MetadataJson: `{"policy_family":"cyber_policy"}`,
			CreatedAt:    time.Now(),
		},
	}
	for _, event := range events {
		require.NoError(t, model.RecordRiskEvent(event))
	}

	start := make(chan struct{})
	results := make(chan bool, len(events))
	contexts := make([]*gin.Context, len(events))
	for i := range contexts {
		contexts[i] = newRiskTestContext()
	}
	var wg sync.WaitGroup
	for i, event := range events {
		wg.Add(1)
		go func(ctx *gin.Context, event *model.RiskEvent) {
			defer wg.Done()
			<-start
			results <- applyRiskCyberRepeatPermanentDisable(ctx, event)
		}(contexts[i], event)
	}
	close(start)
	wg.Wait()
	close(results)

	appliedCount := 0
	for applied := range results {
		if applied {
			appliedCount++
		}
	}
	require.Equal(t, 1, appliedCount)

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 615).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)

	var permanentCount int64
	require.NoError(t, model.DB.Model(&model.RiskEvent{}).Where(
		"user_id = ? AND source = ? AND signal = ?",
		615,
		model.RiskSourceAuto,
		model.RiskSignalAutoDisableUser,
	).Count(&permanentCount).Error)
	require.Equal(t, int64(1), permanentCount)

	var reviews []model.RiskReviewItem
	require.NoError(t, model.DB.Where(
		"user_id = ? AND signal = ?",
		615,
		model.RiskSignalPolicyViolation,
	).Find(&reviews).Error)
	require.Len(t, reviews, 1)
	require.Equal(t, model.RiskReviewStatusDisabled, reviews[0].Status)
	require.Contains(t, reviews[0].OpenKey, "closed:")
}

func TestCyberPolicyRepeatPermanentDisableRetriesTransientDatabaseLock(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(
		&model.User{},
		&model.RiskEvent{},
		&model.RiskUserState{},
		&model.RiskReviewItem{},
	))
	require.NoError(t, model.DB.Create(&model.User{
		Id:       616,
		Username: "risk-cyber-retry-repeat-user",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-cyber-retry-repeat-616",
	}).Error)
	t.Cleanup(func() {
		_ = model.DB.Unscoped().Where("id = ?", 616).Delete(&model.User{}).Error
	})
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    "req-cyber-retry-prior-auto-temp",
		UserId:       616,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceAuto,
		Signal:       model.RiskSignalAutoTempDisableUser,
		Severity:     model.RiskSeverityHigh,
		Mode:         setting.RiskControlModeEnforce,
		Action:       model.RiskActionDisableUser,
		MetadataJson: "{}",
		CreatedAt:    time.Now().Add(-8 * time.Hour),
	}))
	trigger := &model.RiskEvent{
		RequestId:    "req-cyber-retry-repeat",
		UserId:       616,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceUpstreamPolicyError,
		Signal:       model.RiskSignalPolicyViolation,
		Severity:     model.RiskSeverityHigh,
		Mode:         setting.RiskControlModeEnforce,
		Action:       model.RiskActionReview,
		MetadataJson: `{"policy_family":"cyber_policy"}`,
		CreatedAt:    time.Now(),
	}
	require.NoError(t, model.RecordRiskEvent(trigger))

	const callbackName = "test:risk_cyber_permanent_busy_once"
	var injectOnce sync.Once
	injected := false
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		table := tx.Statement.Table
		if table == "" && tx.Statement.Schema != nil {
			table = tx.Statement.Schema.Table
		}
		if table != "users" {
			return
		}
		injectOnce.Do(func() {
			injected = true
			_ = tx.AddError(errors.New("database is locked (5) (SQLITE_BUSY)"))
		})
	}))
	t.Cleanup(func() {
		_ = model.DB.Callback().Update().Remove(callbackName)
	})

	require.True(t, applyRiskCyberRepeatPermanentDisable(newRiskTestContext(), trigger))
	require.True(t, injected)

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 616).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)
	var permanentCount int64
	require.NoError(t, model.DB.Model(&model.RiskEvent{}).Where(
		"user_id = ? AND source = ? AND signal = ?",
		616,
		model.RiskSourceAuto,
		model.RiskSignalAutoDisableUser,
	).Count(&permanentCount).Error)
	require.Equal(t, int64(1), permanentCount)
}

func TestCyberPolicyDuringActiveAutomaticTemporaryDisableSkipsWarningAndReview(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{
		Id:       613,
		Username: "risk-cyber-active-temp-user",
		Status:   common.UserStatusDisabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-cyber-active-temp-613",
	}).Error)
	restoreAt := time.Now().Add(5 * time.Hour)
	require.NoError(t, model.UpsertRiskUserState(&model.RiskUserState{
		UserId:        613,
		State:         model.RiskStateFrozen,
		FrozenUntil:   &restoreAt,
		ReasonCode:    model.RiskSignalAutoTempDisableUser,
		ReasonSummary: "automatic temporary disable still active",
		UpdatedBy:     "risk-control:auto",
	}))
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    "req-cyber-active-prior-auto-temp",
		UserId:       613,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceAuto,
		Signal:       model.RiskSignalAutoTempDisableUser,
		Severity:     model.RiskSeverityHigh,
		Mode:         setting.RiskControlModeEnforce,
		Action:       model.RiskActionDisableUser,
		MetadataJson: "{}",
		CreatedAt:    time.Now().Add(-time.Hour),
	}))

	warningCount := 0
	dispatchRiskCyberWarningNoticeForUser = func(int, time.Time, string, string, ...string) {
		warningCount++
	}

	recordCyberPolicyRiskEventForTest(t, 613, "req-cyber-during-active-temp")

	require.Zero(t, warningCount)
	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 613).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)
	var reviewCount int64
	require.NoError(t, model.DB.Model(&model.RiskReviewItem{}).Where("user_id = ?", 613).Count(&reviewCount).Error)
	require.Zero(t, reviewCount)
	var permanentCount int64
	require.NoError(t, model.DB.Model(&model.RiskEvent{}).Where(
		"user_id = ? AND signal = ?",
		613,
		model.RiskSignalAutoDisableUser,
	).Count(&permanentCount).Error)
	require.Zero(t, permanentCount)
}

func TestCyberPolicyAfterManualTemporaryDisableDoesNotPermanentlyDisable(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlMode = setting.RiskControlModeEnforce
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{
		Id:       614,
		Username: "risk-cyber-manual-temp-user",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-cyber-manual-temp-614",
	}).Error)
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    "req-cyber-prior-manual-temp",
		UserId:       614,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceManual,
		Signal:       model.RiskSignalManualTempDisableUser,
		Severity:     model.RiskSeverityHigh,
		Mode:         setting.RiskControlModeEnforce,
		Action:       model.RiskActionDisableUser,
		MetadataJson: "{}",
		CreatedAt:    time.Now().Add(-8 * time.Hour),
	}))

	warningCount := 0
	dispatchRiskCyberWarningNoticeForUser = func(int, time.Time, string, string, ...string) {
		warningCount++
	}

	recordCyberPolicyRiskEventForTest(t, 614, "req-cyber-after-manual-temp")

	require.Equal(t, 1, warningCount)
	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 614).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)
	var permanentCount int64
	require.NoError(t, model.DB.Model(&model.RiskEvent{}).Where(
		"user_id = ? AND signal = ?",
		614,
		model.RiskSignalAutoDisableUser,
	).Count(&permanentCount).Error)
	require.Zero(t, permanentCount)
}

func TestRiskAutoPermanentDisablePreventsTemporaryRestoreReenable(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 606, Username: "risk-auto-permanent-state-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "risk-auto-permanent-state-606"}).Error)
	pastRestoreAt := time.Now().Add(-time.Minute)
	require.NoError(t, model.UpsertRiskUserState(&model.RiskUserState{
		UserId:        606,
		State:         model.RiskStateFrozen,
		FrozenUntil:   &pastRestoreAt,
		ReasonCode:    model.RiskSignalAutoTempDisableUser,
		ReasonSummary: "stale temporary disable state",
		UpdatedBy:     "risk-control:auto",
	}))
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    "req-prior-auto-temp-stale-state",
		UserId:       606,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceAuto,
		Signal:       model.RiskSignalAutoTempDisableUser,
		Severity:     model.RiskSeverityHigh,
		Mode:         setting.RiskControlModeEnforce,
		Action:       model.RiskActionDisableUser,
		MetadataJson: "{}",
		CreatedAt:    time.Now().Add(-8 * time.Hour),
	}))

	classification := RiskSignalClassification{
		Source:   model.RiskSourceUpstreamPolicyError,
		Signal:   model.RiskSignalPolicyViolation,
		Severity: model.RiskSeverityHigh,
		Action:   model.RiskActionReview,
	}
	for i := 0; i < 2; i++ {
		event := riskAutoUserDisableThresholdEvent(606, fmt.Sprintf("req-auto-permanent-state-%d", i), classification)
		require.NoError(t, model.RecordRiskEvent(event))
		applyRiskEventDecision(ctx, event, classification, setting.RiskControlModeShadow)
	}

	state, err := model.GetRiskUserState(606)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, model.RiskStateFrozen, state.State)
	require.Equal(t, model.RiskSignalAutoDisableUser, state.ReasonCode)
	require.Nil(t, state.FrozenUntil)

	runRiskTemporaryDisableRestoreOnce()
	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 606).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)
}

func TestRiskAutoUserDisableManualTemporaryDisableHistoryDoesNotEscalate(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 604, Username: "risk-auto-manual-temp-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "risk-auto-manual-temp-604"}).Error)
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    "req-prior-manual-temp",
		UserId:       604,
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceManual,
		Signal:       model.RiskSignalManualTempDisableUser,
		Severity:     model.RiskSeverityHigh,
		Mode:         setting.RiskControlModeEnforce,
		Action:       model.RiskActionDisableUser,
		MetadataJson: "{}",
		CreatedAt:    time.Now().Add(-8 * time.Hour),
	}))

	classification := RiskSignalClassification{
		Source:   model.RiskSourceUpstreamPolicyError,
		Signal:   model.RiskSignalPolicyViolation,
		Severity: model.RiskSeverityHigh,
		Action:   model.RiskActionReview,
	}
	for i := 0; i < 2; i++ {
		event := riskAutoUserDisableThresholdEvent(604, fmt.Sprintf("req-auto-manual-temp-%d", i), classification)
		require.NoError(t, model.RecordRiskEvent(event))
		applyRiskEventDecision(ctx, event, classification, setting.RiskControlModeShadow)
	}

	var review model.RiskReviewItem
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", 604, model.RiskSignalPolicyViolation).First(&review).Error)
	require.Equal(t, model.RiskReviewStatusTempDisabled, review.Status)

	var permanentCount int64
	require.NoError(t, model.DB.Model(&model.RiskEvent{}).Where("user_id = ? AND source = ? AND signal = ?", 604, model.RiskSourceAuto, model.RiskSignalAutoDisableUser).Count(&permanentCount).Error)
	require.Equal(t, int64(0), permanentCount)
}

func TestRiskAutoUserDisableSkipsAlreadyDisabledUser(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 605, Username: "risk-auto-disabled-user", Status: common.UserStatusDisabled, Role: common.RoleCommonUser, AffCode: "risk-auto-disabled-605"}).Error)

	classification := RiskSignalClassification{
		Source:   model.RiskSourceUpstreamPolicyError,
		Signal:   model.RiskSignalPolicyViolation,
		Severity: model.RiskSeverityHigh,
		Action:   model.RiskActionReview,
	}
	for i := 0; i < 2; i++ {
		event := riskAutoUserDisableThresholdEvent(605, fmt.Sprintf("req-auto-disabled-%d", i), classification)
		require.NoError(t, model.RecordRiskEvent(event))
		applyRiskEventDecision(ctx, event, classification, setting.RiskControlModeShadow)
	}

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 605).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)
	state, err := model.GetRiskUserState(605)
	require.NoError(t, err)
	require.Nil(t, state)
}

func TestRunOpenAIInputModerationBelowActionScoreDoesNotAutoDisable(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeShadow
	setting.RiskControlOpenAIModerationAPIKey = "test-key"
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	setting.RiskControlOpenAIModerationActionMinScore = 0.8
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 607, Username: "risk-low-score-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "risk-low-score-607"}).Error)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"modr-low-score",
			"model":"omni-moderation-latest",
			"results":[{
				"flagged":true,
				"categories":{"harassment":true},
				"category_scores":{"harassment":0.79}
			}]
		}`))
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          607,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-moderation-low-score-1",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 153, ChannelType: constant.ChannelTypeCodex},
		Request: &dto.GeneralOpenAIRequest{
			Model: "gpt-5.5",
			Messages: []dto.Message{{
				Role:    "user",
				Content: "borderline content",
			}},
		},
	}

	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))
	info.RequestId = "req-moderation-low-score-2"
	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 607).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)

	var reviewCount int64
	require.NoError(t, model.DB.Model(&model.RiskReviewItem{}).Where("user_id = ?", 607).Count(&reviewCount).Error)
	require.Equal(t, int64(0), reviewCount)

	var events []model.RiskEvent
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", 607, model.RiskSignalModerationFlagged).Order("id asc").Find(&events).Error)
	require.Len(t, events, 2)
	require.Equal(t, model.RiskActionLog, events[0].Action)
	require.Equal(t, model.RiskSeverityMedium, events[0].Severity)
	require.Contains(t, events[0].MetadataJson, `"action_eligible":false`)
}

func TestRunOpenAIInputModerationAboveActionScoreAutoDisablesOnThreshold(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeShadow
	setting.RiskControlOpenAIModerationAPIKey = "test-key"
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	setting.RiskControlOpenAIModerationActionMinScore = 0.8
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 608, Username: "risk-high-score-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "risk-high-score-608"}).Error)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"modr-high-score",
			"model":"omni-moderation-latest",
			"results":[{
				"flagged":true,
				"categories":{"violence":true},
				"category_scores":{"violence":0.99}
			}]
		}`))
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          608,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-moderation-high-score-1",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 153, ChannelType: constant.ChannelTypeCodex},
		Request: &dto.GeneralOpenAIRequest{
			Model: "gpt-5.5",
			Messages: []dto.Message{{
				Role:    "user",
				Content: "high risk content",
			}},
		},
	}

	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))
	info.RequestId = "req-moderation-high-score-2"
	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 608).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)

	state, err := model.GetRiskUserState(608)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, model.RiskSignalAutoTempDisableUser, state.ReasonCode)

	var review model.RiskReviewItem
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", 608, model.RiskSignalModerationFlagged).First(&review).Error)
	require.Equal(t, model.RiskReviewStatusTempDisabled, review.Status)
	require.Equal(t, 1, review.EventCount)
}

func TestRunOpenAIInputModerationWhitelistedUserLogsWithoutAutoDisable(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeShadow
	setting.RiskControlOpenAIModerationAPIKey = "test-key"
	setting.RiskControlAutoUserDisableMode = setting.RiskControlModeEnforce
	setting.RiskControlOpenAIModerationActionMinScore = 0.8
	setting.RiskControlUserWhitelist = "#609"
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 609, Username: "risk-whitelisted-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "risk-whitelist-609"}).Error)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"modr-whitelisted",
			"model":"omni-moderation-latest",
			"results":[{
				"flagged":true,
				"categories":{"violence":true},
				"category_scores":{"violence":0.99}
			}]
		}`))
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          609,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-moderation-whitelist-1",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 153, ChannelType: constant.ChannelTypeCodex},
		Request: &dto.GeneralOpenAIRequest{
			Model: "gpt-5.5",
			Messages: []dto.Message{{
				Role:    "user",
				Content: "trusted user high risk content",
			}},
		},
	}

	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))
	info.RequestId = "req-moderation-whitelist-2"
	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 609).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)

	var reviewCount int64
	require.NoError(t, model.DB.Model(&model.RiskReviewItem{}).Where("user_id = ?", 609).Count(&reviewCount).Error)
	require.Equal(t, int64(0), reviewCount)

	var events []model.RiskEvent
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", 609, model.RiskSignalModerationFlagged).Order("id asc").Find(&events).Error)
	require.Len(t, events, 2)
	require.Equal(t, model.RiskActionLog, events[0].Action)
	require.Equal(t, model.RiskSeverityMedium, events[0].Severity)
	require.Contains(t, events[0].MetadataJson, `"risk_whitelisted":true`)
	require.Contains(t, events[0].MetadataJson, `"score_action_eligible":true`)
	require.Contains(t, events[0].MetadataJson, `"action_eligible":false`)

	setting.RiskControlUserWhitelist = ""
	info.RequestId = "req-moderation-after-whitelist-removed"
	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))

	require.NoError(t, model.DB.Where("id = ?", 609).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)
	require.NoError(t, model.DB.Model(&model.RiskReviewItem{}).Where("user_id = ?", 609).Count(&reviewCount).Error)
	require.Equal(t, int64(0), reviewCount)
}

func TestRunOpenAIInputModerationShadowRecordsFlaggedEvent(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeShadow
	setting.RiskControlOpenAIModerationAPIKey = "test-key"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/moderations", r.URL.Path)
		require.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"modr-test",
			"model":"omni-moderation-latest",
			"results":[{
				"flagged":true,
				"categories":{"violence":true,"harassment":false},
				"category_scores":{"violence":0.98,"harassment":0.2}
			}]
		}`))
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-moderation-shadow",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 153, ChannelType: constant.ChannelTypeCodex},
		Request: &dto.GeneralOpenAIRequest{
			Model: "gpt-5.5",
			Messages: []dto.Message{{
				Role:    "user",
				Content: "bad content",
			}},
		},
	}

	i18n.SetSiteLangResolver(SiteLocaleForHost)
	ctx := newRiskTestContext()
	ctx.Request.Host = "beefapi.com"
	err := RunOpenAIInputModeration(ctx, info)
	require.Nil(t, err)
	require.Equal(t, model.RiskSignalModerationFlagged, ctx.Writer.Header().Get(RiskSignalHeader))
	require.Equal(t, "violence", ctx.Writer.Header().Get(RiskCategoriesHeader))
	require.Equal(t, "暴力内容", ctx.Writer.Header().Get(RiskCategoryLabelsHeader))
	require.Equal(t, "req-moderation-shadow", ctx.Writer.Header().Get(RiskRequestIdHeader))
	require.Contains(t, ctx.Writer.Header().Get(RiskWarningHeader), "暴力内容")
	require.NotContains(t, ctx.Writer.Header().Get(RiskWarningHeader), "bad content")
	visibleWarning := ConsumeRiskVisibleWarning(ctx)
	require.Contains(t, visibleWarning, "BeefAPI 风控提醒")
	require.Contains(t, visibleWarning, "暴力内容")
	require.Contains(t, visibleWarning, "req-moderation-shadow")
	require.NotContains(t, visibleWarning, "bad content")

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("request_id = ?", "req-moderation-shadow").First(&event).Error)
	require.Equal(t, model.RiskSourceOpenAIModeration, event.Source)
	require.Equal(t, model.RiskSignalModerationFlagged, event.Signal)
	require.Equal(t, model.RiskActionReview, event.Action)
	require.Contains(t, event.CategoriesJson, "violence")
	require.Contains(t, event.ScoresJson, "0.98")
	require.NotContains(t, event.MetadataJson, "bad content")
}

func TestRiskReviewNoticeCategoryLineUsesModerationCategorySummary(t *testing.T) {
	setupRiskControlTest(t)

	event := &model.RiskEvent{
		Signal:         model.RiskSignalModerationFlagged,
		CategoriesJson: `{"harassment":true}`,
		MetadataJson:   `{"top_category":"harassment","top_score":0.5255589885}`,
	}

	require.Equal(t, "骚扰/辱骂/攻击类内容（最高分 0.526）", riskReviewNoticeCategoryLine(event))
}

func TestRunOpenAIInputModerationShadowRecordsFlaggedEventWithoutChannelMeta(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeShadow
	setting.RiskControlOpenAIModerationAPIKey = "test-key"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"modr-no-channel-meta",
			"model":"omni-moderation-latest",
			"results":[{
				"flagged":true,
				"categories":{"violence":true},
				"category_scores":{"violence":0.98}
			}]
		}`))
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-moderation-no-channel-meta",
		Request: &dto.GeneralOpenAIRequest{
			Model: "gpt-5.5",
			Messages: []dto.Message{{
				Role:    "user",
				Content: "bad content",
			}},
		},
	}

	err := RunOpenAIInputModeration(newRiskTestContext(), info)
	require.Nil(t, err)

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("request_id = ?", "req-moderation-no-channel-meta").First(&event).Error)
	require.Equal(t, 0, event.ChannelId)
	require.Equal(t, model.RiskSignalModerationFlagged, event.Signal)
	require.Equal(t, model.RiskActionReview, event.Action)
}

func TestRunOpenAIInputModerationCooldownSkipsCleanUser(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeShadow
	setting.RiskControlOpenAIModerationAPIKey = "test-key"
	setting.RiskControlOpenAIModerationUserCooldownSeconds = 3600

	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"modr-clean",
			"model":"omni-moderation-latest",
			"results":[{
				"flagged":false,
				"categories":{"violence":false},
				"category_scores":{"violence":0.01}
			}]
		}`))
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-moderation-clean-1",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 153, ChannelType: constant.ChannelTypeCodex},
		Request: &dto.GeneralOpenAIRequest{
			Model: "gpt-5.5",
			Messages: []dto.Message{{
				Role:    "user",
				Content: "hello",
			}},
		},
	}

	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))
	require.Equal(t, 1, callCount)

	info.RequestId = "req-moderation-clean-2"
	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))
	require.Equal(t, 1, callCount)
}

func TestRunOpenAIInputModerationCooldownDoesNotSkipAfterFlagged(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeShadow
	setting.RiskControlOpenAIModerationAPIKey = "test-key"
	setting.RiskControlOpenAIModerationUserCooldownSeconds = 3600

	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"modr-flagged",
			"model":"omni-moderation-latest",
			"results":[{
				"flagged":true,
				"categories":{"violence":true},
				"category_scores":{"violence":0.99}
			}]
		}`))
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-moderation-flagged-1",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 153, ChannelType: constant.ChannelTypeCodex},
		Request: &dto.GeneralOpenAIRequest{
			Model: "gpt-5.5",
			Messages: []dto.Message{{
				Role:    "user",
				Content: "bad content",
			}},
		},
	}

	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))
	require.Equal(t, 1, callCount)

	info.RequestId = "req-moderation-flagged-2"
	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))
	require.Equal(t, 2, callCount)
}

func TestRunOpenAIInputModerationEnforceBlocksFlaggedRequest(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeEnforce
	setting.RiskControlOpenAIModerationAPIKey = "test-key"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"modr-test",
			"model":"omni-moderation-latest",
			"results":[{
				"flagged":true,
				"categories":{"violence":true,"self-harm/intent":true},
				"category_scores":{"violence":0.99,"self-harm/intent":0.95}
			}]
		}`))
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-moderation-enforce",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 153, ChannelType: constant.ChannelTypeCodex},
		Request: &dto.OpenAIResponsesRequest{
			Model: "gpt-5.5",
			Input: []byte(`[
				{"role":"user","content":[{"type":"input_text","text":"bad content"}]}
			]`),
		},
	}

	i18n.SetSiteLangResolver(SiteLocaleForHost)
	ctx := newRiskTestContext()
	ctx.Request.Host = "beefapi.com"
	err := RunOpenAIInputModeration(ctx, info)
	require.NotNil(t, err)
	require.Equal(t, http.StatusForbidden, err.StatusCode)
	require.Contains(t, err.Error(), "你的请求触发了平台内容安全策略")
	require.Contains(t, err.Error(), "暴力内容")
	require.Contains(t, err.Error(), "自伤意图")
	require.Contains(t, err.Error(), "request id")
	require.NotContains(t, err.Error(), "bad content")

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("request_id = ?", "req-moderation-enforce").First(&event).Error)
	require.Equal(t, model.RiskActionBlockRequest, event.Action)
}

func TestRunOpenAIInputModerationProviderFailureHonorsFailOpen(t *testing.T) {
	setupRiskControlTest(t)
	setting.RiskControlOpenAIModerationMode = setting.RiskControlModeEnforce
	setting.RiskControlOpenAIModerationAPIKey = "test-key"
	setting.RiskControlOpenAIModerationTimeoutMs = 500

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"Too Many Requests"}}`, http.StatusTooManyRequests)
	}))
	defer server.Close()
	setting.RiskControlOpenAIModerationBaseURL = server.URL

	info := &relaycommon.RelayInfo{
		UserId:          123,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       "req-moderation-fail-open",
		Request: &dto.GeneralOpenAIRequest{
			Model: "gpt-5.5",
			Messages: []dto.Message{{
				Role:    "user",
				Content: "hello",
			}},
		},
	}

	setting.RiskControlFailOpen = true
	require.Nil(t, RunOpenAIInputModeration(newRiskTestContext(), info))

	setting.RiskControlFailOpen = false
	err := RunOpenAIInputModeration(newRiskTestContext(), info)
	require.NotNil(t, err)
	require.Equal(t, http.StatusServiceUnavailable, err.StatusCode)
}

func TestApplyRiskReviewActionUpdatesStateAndWritesManualAuditEvents(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()
	setting.RiskControlMode = setting.RiskControlModeEnforce

	dismissItem := createRiskReviewItemForActionTest(t, 201, model.RiskSignalIdentifierBlocked)
	require.NoError(t, ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  dismissItem.Id,
		Action:        RiskReviewAdminActionDismiss,
		Actor:         "admin:1",
		ReasonSummary: "false positive",
	}))
	assertRiskReviewActionEvent(t, model.RiskSignalManualDismiss, model.RiskActionNone)
	assertRiskReviewStatusClosed(t, dismissItem.Id, model.RiskReviewStatusDismissed)

	warnItem := createRiskReviewItemForActionTest(t, 202, model.RiskSignalPolicyViolation)
	require.NoError(t, ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  warnItem.Id,
		Action:        RiskReviewAdminActionWarn,
		Actor:         "admin:1",
		ReasonSummary: "warn user",
	}))
	assertRiskReviewActionEvent(t, model.RiskSignalManualWarn, model.RiskActionLog)
	assertRiskReviewStatusClosed(t, warnItem.Id, model.RiskReviewStatusWarned)

	restrictItem := createRiskReviewItemForActionTest(t, 203, model.RiskSignalIdentifierBlocked)
	restrictUntil := time.Now().Add(time.Hour)
	require.NoError(t, ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  restrictItem.Id,
		Action:        RiskReviewAdminActionRestrictProvider,
		Actor:         "admin:1",
		ReasonSummary: "restrict provider",
		ExpiresAt:     &restrictUntil,
	}))
	assertRiskReviewActionEvent(t, model.RiskSignalManualRestrict, model.RiskActionRestrictProvider)
	assertRiskReviewStatusClosed(t, restrictItem.Id, model.RiskReviewStatusRestricted)
	providerState, err := model.GetRiskProviderState(203, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.True(t, model.IsRiskProviderStateActive(providerState))
	require.Equal(t, "admin:1", providerState.UpdatedBy)

	unrestrictItem := createRiskReviewItemForActionTest(t, 203, model.RiskSignalPolicyViolation)
	require.NoError(t, ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  unrestrictItem.Id,
		Action:        RiskReviewAdminActionUnrestrict,
		Actor:         "admin:1",
		ReasonSummary: "appeal accepted",
	}))
	assertRiskReviewActionEvent(t, model.RiskSignalManualUnrestrict, model.RiskActionNone)
	assertRiskReviewStatusClosed(t, unrestrictItem.Id, model.RiskReviewStatusResolved)
	providerState, err = model.GetRiskProviderState(203, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.NotNil(t, providerState)
	require.False(t, model.IsRiskProviderStateActive(providerState))

	freezeItem := createRiskReviewItemForActionTest(t, 204, model.RiskSignalPolicyViolation)
	freezeUntil := time.Now().Add(2 * time.Hour)
	require.NoError(t, ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  freezeItem.Id,
		Action:        RiskReviewAdminActionFreezeUser,
		Actor:         "admin:1",
		ReasonSummary: "freeze user",
		ExpiresAt:     &freezeUntil,
	}))
	assertRiskReviewActionEvent(t, model.RiskSignalManualFreeze, model.RiskActionFreeze)
	assertRiskReviewStatusClosed(t, freezeItem.Id, model.RiskReviewStatusFrozen)
	userState, err := model.GetRiskUserState(204)
	require.NoError(t, err)
	require.NotNil(t, userState)
	require.Equal(t, model.RiskStateFrozen, userState.State)

	disableItem := createRiskReviewItemForActionTest(t, 205, model.RiskSignalPolicyViolation)
	require.NoError(t, model.DB.AutoMigrate(&model.User{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 205, Username: "risk-disabled-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "risk-disable-205"}).Error)
	require.NoError(t, ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  disableItem.Id,
		Action:        RiskReviewAdminActionDisableUserNotify,
		Actor:         "admin:1",
		ReasonSummary: "disable user and notify",
	}))
	assertRiskReviewActionEvent(t, model.RiskSignalManualDisableUser, model.RiskActionDisableUser)
	assertRiskReviewStatusClosed(t, disableItem.Id, model.RiskReviewStatusDisabled)
	var disabledUser model.User
	require.NoError(t, model.DB.Where("id = ?", 205).First(&disabledUser).Error)
	require.Equal(t, common.UserStatusDisabled, disabledUser.Status)
	disabledState, err := model.GetRiskUserState(205)
	require.NoError(t, err)
	require.NotNil(t, disabledState)
	require.Equal(t, model.RiskStateFrozen, disabledState.State)
	require.Equal(t, model.RiskSignalManualDisableUser, disabledState.ReasonCode)
	err = ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  disableItem.Id,
		Action:        RiskReviewAdminActionDisableUserNotify,
		Actor:         "admin:1",
		ReasonSummary: "duplicate disable should fail",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "user already disabled")
	var disableEventCount int64
	require.NoError(t, model.DB.Model(&model.RiskEvent{}).Where("source = ? AND signal = ?", model.RiskSourceManual, model.RiskSignalManualDisableUser).Count(&disableEventCount).Error)
	require.Equal(t, int64(1), disableEventCount)

	tempDisableItem := createRiskReviewItemForActionTest(t, 207, model.RiskSignalModerationFlagged)
	require.NoError(t, model.DB.Create(&model.User{Id: 207, Username: "risk-temp-disabled-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "risk-temp-207"}).Error)
	beforeRestoreAt := time.Now().Add(riskTemporaryUserDisableDuration - 5*time.Second)
	require.NoError(t, ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  tempDisableItem.Id,
		Action:        RiskReviewAdminActionDisableUserSixHoursNotify,
		Actor:         "admin:1",
		ReasonSummary: "disable user six hours and notify",
	}))
	afterRestoreAt := time.Now().Add(riskTemporaryUserDisableDuration + 5*time.Second)
	assertRiskReviewActionEvent(t, model.RiskSignalManualTempDisableUser, model.RiskActionDisableUser)
	assertRiskReviewStatusClosed(t, tempDisableItem.Id, model.RiskReviewStatusTempDisabled)
	var tempDisabledUser model.User
	require.NoError(t, model.DB.Where("id = ?", 207).First(&tempDisabledUser).Error)
	require.Equal(t, common.UserStatusDisabled, tempDisabledUser.Status)
	tempState, err := model.GetRiskUserState(207)
	require.NoError(t, err)
	require.NotNil(t, tempState)
	require.Equal(t, model.RiskStateFrozen, tempState.State)
	require.Equal(t, model.RiskSignalManualTempDisableUser, tempState.ReasonCode)
	require.NotNil(t, tempState.FrozenUntil)
	require.True(t, tempState.FrozenUntil.After(beforeRestoreAt), "restore time %s should be after %s", tempState.FrozenUntil, beforeRestoreAt)
	require.True(t, tempState.FrozenUntil.Before(afterRestoreAt), "restore time %s should be before %s", tempState.FrozenUntil, afterRestoreAt)

	rootDisableItem := createRiskReviewItemForActionTest(t, 206, model.RiskSignalPolicyViolation)
	require.NoError(t, model.DB.Create(&model.User{Id: 206, Username: "risk-root-user", Status: common.UserStatusEnabled, Role: common.RoleRootUser, AffCode: "risk-root-206"}).Error)
	err = ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  rootDisableItem.Id,
		Action:        RiskReviewAdminActionDisableUserNotify,
		Actor:         "admin:1",
		ReasonSummary: "root disable should fail",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot disable root user")
	var rootUser model.User
	require.NoError(t, model.DB.Where("id = ?", 206).First(&rootUser).Error)
	require.Equal(t, common.UserStatusEnabled, rootUser.Status)

	unfreezeItem := createRiskReviewItemForActionTest(t, 204, model.RiskSignalIdentifierBlocked)
	require.NoError(t, ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  unfreezeItem.Id,
		Action:        RiskReviewAdminActionUnfreeze,
		Actor:         "admin:1",
		ReasonSummary: "unfreeze user",
	}))
	assertRiskReviewActionEvent(t, model.RiskSignalManualUnfreeze, model.RiskActionNone)
	assertRiskReviewStatusClosed(t, unfreezeItem.Id, model.RiskReviewStatusResolved)
	userState, err = model.GetRiskUserState(204)
	require.NoError(t, err)
	require.NotNil(t, userState)
	require.Equal(t, model.RiskStateClear, userState.State)
}

func TestClosedRiskReviewItemReleasesOpenKeyForFutureReview(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()

	item := createRiskReviewItemForActionTest(t, 301, model.RiskSignalIdentifierBlocked)
	require.NoError(t, ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  item.Id,
		Action:        RiskReviewAdminActionDismiss,
		Actor:         "admin:1",
		ReasonSummary: "closed",
	}))

	event := &model.RiskEvent{
		RequestId: "req-review-reopen",
		UserId:    301,
		Provider:  model.RiskProviderOpenAI,
		Source:    model.RiskSourceOpenAISafetyIdentifier,
		Signal:    model.RiskSignalIdentifierBlocked,
		Severity:  model.RiskSeverityCritical,
		Action:    model.RiskActionReview,
		CreatedAt: time.Now(),
	}
	require.NoError(t, model.RecordRiskEvent(event))
	require.NoError(t, model.UpsertRiskReviewItemFromEvent(event, "reopened"))

	var count int64
	require.NoError(t, model.DB.Model(&model.RiskReviewItem{}).Where("user_id = ? AND provider = ? AND signal = ?", 301, model.RiskProviderOpenAI, model.RiskSignalIdentifierBlocked).Count(&count).Error)
	require.Equal(t, int64(2), count)

	var reopened model.RiskReviewItem
	require.NoError(t, model.DB.Where("open_key = ?", model.RiskReviewOpenKey(301, model.RiskProviderOpenAI, model.RiskSignalIdentifierBlocked)).First(&reopened).Error)
	require.Equal(t, model.RiskReviewStatusOpen, reopened.Status)
}

func TestRiskTemporaryDisableRestoreTaskRestoresDueUsers(t *testing.T) {
	setupRiskControlTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskReviewItem{}, &model.RiskEvent{}))

	past := time.Now().Add(-time.Minute)
	require.NoError(t, model.DB.Create(&model.User{
		Id:       501,
		Username: "risk-temp-restore-user",
		Status:   common.UserStatusDisabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-temp-restore-501",
	}).Error)
	require.NoError(t, model.UpsertRiskUserState(&model.RiskUserState{
		UserId:        501,
		State:         model.RiskStateFrozen,
		FrozenUntil:   &past,
		ReasonCode:    model.RiskSignalManualTempDisableUser,
		ReasonSummary: "temporary disable",
		UpdatedBy:     "admin:1",
	}))
	require.NoError(t, model.DB.Create(&model.RiskReviewItem{
		OpenKey:      "closed:501:open:501:openai:moderation_flagged",
		UserId:       501,
		Provider:     model.RiskProviderOpenAI,
		Signal:       model.RiskSignalModerationFlagged,
		Status:       model.RiskReviewStatusTempDisabled,
		EventCount:   1,
		FirstEventAt: past,
		LastEventAt:  past,
	}).Error)

	runRiskTemporaryDisableRestoreOnce()

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 501).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)

	state, err := model.GetRiskUserState(501)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, model.RiskStateClear, state.State)
	require.Equal(t, model.RiskSignalManualTempRestoreUser, state.ReasonCode)
	require.Nil(t, state.FrozenUntil)

	var item model.RiskReviewItem
	require.NoError(t, model.DB.Where("user_id = ?", 501).First(&item).Error)
	require.Equal(t, model.RiskReviewStatusResolved, item.Status)

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("source = ? AND signal = ?", model.RiskSourceManual, model.RiskSignalManualTempRestoreUser).First(&event).Error)
	require.Equal(t, model.RiskActionNone, event.Action)
}

func TestApplyRiskReviewActionRollsBackStateWhenAuditEventFails(t *testing.T) {
	setupRiskControlTest(t)
	ctx := newRiskTestContext()

	item := createRiskReviewItemForActionTest(t, 401, model.RiskSignalIdentifierBlocked)
	require.NoError(t, model.DB.Migrator().DropTable(&model.RiskEvent{}))

	err := ApplyRiskReviewAction(ctx, RiskReviewActionParams{
		ReviewItemID:  item.Id,
		Action:        RiskReviewAdminActionRestrictProvider,
		Actor:         "admin:1",
		ReasonSummary: "audit failure should roll back",
	})
	require.Error(t, err)

	state, stateErr := model.GetRiskProviderState(401, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, stateErr)
	require.Nil(t, state)

	var reloaded model.RiskReviewItem
	require.NoError(t, model.DB.Where("id = ?", item.Id).First(&reloaded).Error)
	require.Equal(t, model.RiskReviewStatusOpen, reloaded.Status)
	require.Equal(t, model.RiskReviewOpenKey(401, model.RiskProviderOpenAI, model.RiskSignalIdentifierBlocked), reloaded.OpenKey)
}

func createRiskReviewItemForActionTest(t *testing.T, userID int, signal string) model.RiskReviewItem {
	t.Helper()
	event := &model.RiskEvent{
		RequestId: fmt.Sprintf("req-review-action-%d-%s", userID, signal),
		UserId:    userID,
		Provider:  model.RiskProviderOpenAI,
		Source:    model.RiskSourceManual,
		Signal:    signal,
		Severity:  model.RiskSeverityHigh,
		Action:    model.RiskActionReview,
		CreatedAt: time.Now(),
	}
	require.NoError(t, model.RecordRiskEvent(event))
	require.NoError(t, model.UpsertRiskReviewItemFromEvent(event, "review action test"))
	var item model.RiskReviewItem
	require.NoError(t, model.DB.Where("open_key = ?", model.RiskReviewOpenKey(userID, model.RiskProviderOpenAI, signal)).First(&item).Error)
	return item
}

func riskAutoUserDisableThresholdEvent(userID int, requestID string, classification RiskSignalClassification) *model.RiskEvent {
	return &model.RiskEvent{
		RequestId: requestID,
		UserId:    userID,
		TokenId:   456,
		ChannelId: 789,
		ModelName: "gpt-5",
		Provider:  model.RiskProviderOpenAI,
		Source:    classification.Source,
		Signal:    classification.Signal,
		Severity:  classification.Severity,
		Mode:      setting.RiskControlModeShadow,
		Action:    classification.Action,
		CreatedAt: time.Now(),
	}
}

func recordCyberPolicyRiskEventForTest(t *testing.T, userID int, requestID string) {
	t.Helper()
	apiErr := types.NewOpenAIError(
		fmt.Errorf("cyber_policy: This content was flagged for possible cybersecurity risk"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusForbidden,
		types.ErrOptionWithSkipRetry(),
	)
	info := &relaycommon.RelayInfo{
		UserId:          userID,
		TokenId:         456,
		OriginModelName: "gpt-5.5",
		RequestId:       requestID,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeOpenAI,
			ChannelId:   789,
		},
	}
	RecordRiskSignalFromRelayError(newRiskTestContext(), info, apiErr)
}

func assertRiskReviewActionEvent(t *testing.T, signal string, action string) {
	t.Helper()
	var event model.RiskEvent
	require.NoError(t, model.DB.Where("source = ? AND signal = ? AND action = ?", model.RiskSourceManual, signal, action).Order("id DESC").First(&event).Error)
	require.NotContains(t, event.MetadataJson, "prompt")
	require.NotContains(t, event.MetadataJson, "output")
}

func assertRiskReviewStatusClosed(t *testing.T, reviewItemID int64, status string) {
	t.Helper()
	var item model.RiskReviewItem
	require.NoError(t, model.DB.Where("id = ?", reviewItemID).First(&item).Error)
	require.Equal(t, status, item.Status)
	require.Contains(t, item.OpenKey, "closed:")
}
