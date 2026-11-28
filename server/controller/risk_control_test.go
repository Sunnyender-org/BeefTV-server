package controller

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupRiskControlControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	prevOptionMap := common.OptionMap
	prevRedisEnabled := common.RedisEnabled
	model.DB = db
	common.OptionMap = map[string]string{}
	common.RedisEnabled = false
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.RiskEvent{}, &model.RiskUserState{}, &model.RiskProviderState{}, &model.RiskReviewItem{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	t.Cleanup(func() {
		model.DB = prevDB
		common.OptionMap = prevOptionMap
		common.RedisEnabled = prevRedisEnabled
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestAdminRiskReviewItemListAndDetail(t *testing.T) {
	setupRiskControlControllerTestDB(t)
	restoreAt := time.Now().Add(time.Hour).UTC()
	require.NoError(t, model.DB.Create(&model.User{
		Id:       123,
		Username: "risk-controller-current-user",
		Status:   common.UserStatusDisabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-controller-current-123",
	}).Error)
	require.NoError(t, model.UpsertRiskUserState(&model.RiskUserState{
		UserId:        123,
		State:         model.RiskStateFrozen,
		FrozenUntil:   &restoreAt,
		ReasonCode:    model.RiskSignalAutoTempDisableUser,
		ReasonSummary: "temporary auto disable",
		UpdatedBy:     "risk-control:auto",
	}))
	openItem := createRiskReviewItemForControllerTest(t, 123, model.RiskSignalIdentifierBlocked)
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId: "req-controller-risk",
		UserId:    123,
		Provider:  model.RiskProviderOpenAI,
		Source:    model.RiskSourceAuto,
		Signal:    model.RiskSignalAutoTempDisableUser,
		Severity:  model.RiskSeverityHigh,
		Action:    model.RiskActionDisableUser,
		MetadataJson: common.MapToJsonStr(map[string]any{
			"trigger_event_id":        openItem.LastEventId,
			"temporary_disable_until": restoreAt.Format(time.RFC3339),
		}),
		CreatedAt: time.Now().Add(time.Minute),
	}))
	_ = createRiskReviewItemForControllerTest(t, 124, model.RiskSignalPolicyViolation)

	listCtx, listRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/risk/admin/review_items?status=open&user_id=123", nil, 1)
	AdminListRiskReviewItems(listCtx)
	require.Equal(t, http.StatusOK, listRecorder.Code)
	listed := decodeChatAPIResponse(t, listRecorder.Body.Bytes())
	require.True(t, listed.Success)
	require.EqualValues(t, 1, listed.Data["total"])
	items, ok := listed.Data["items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 1)
	listedItem, ok := items[0].(map[string]any)
	require.True(t, ok)
	require.EqualValues(t, common.UserStatusDisabled, listedItem["current_user_status"])
	currentState, ok := listedItem["current_user_state"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, model.RiskSignalAutoTempDisableUser, currentState["reason_code"])

	detailCtx, detailRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/risk/admin/review_items/"+strconvReviewID(openItem.Id), nil, 1)
	detailCtx.Params = gin.Params{{Key: "id", Value: strconvReviewID(openItem.Id)}}
	AdminGetRiskReviewItem(detailCtx)
	detail := decodeChatAPIResponse(t, detailRecorder.Body.Bytes())
	require.True(t, detail.Success)
	item, ok := detail.Data["id"]
	require.True(t, ok)
	require.EqualValues(t, openItem.Id, item)
	require.EqualValues(t, common.UserStatusDisabled, detail.Data["current_user_status"])
	detailState, ok := detail.Data["current_user_state"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, model.RiskSignalAutoTempDisableUser, detailState["reason_code"])
	events, ok := detail.Data["events"].([]any)
	require.True(t, ok)
	require.Len(t, events, 1)
	event, ok := events[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "req-controller-risk", event["request_id"])
	require.Equal(t, "controller token", event["token_name"])
	require.Equal(t, "controller channel", event["channel_name"])
	timeline, ok := detail.Data["timeline"].([]any)
	require.True(t, ok)
	require.Len(t, timeline, 2)
	timelineEvent, ok := timeline[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, model.RiskSignalAutoTempDisableUser, timelineEvent["signal"])
	require.NotContains(t, detailRecorder.Body.String(), "secret")
}

func TestAdminListRiskEventsReturnsCyberAuditSummary(t *testing.T) {
	setupRiskControlControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{
		Id:       1290,
		Username: "risk-event-audit",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-event-audit-1290",
	}).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		Id:     2290,
		UserId: 1290,
		Key:    "risk-event-audit-token",
		Name:   "risk audit token",
		Group:  "gpt-pro",
	}).Error)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:     167,
		Type:   57,
		Key:    "risk-event-audit-channel",
		Name:   "provider-account@example.com",
		Models: "gpt-5.5",
		Group:  "gpt-pro",
	}).Error)
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{
		RequestId: "req-controller-cyber-audit",
		UserId:    1290,
		TokenId:   2290,
		ChannelId: 167,
		ModelName: "gpt-5.5",
		Provider:  model.RiskProviderOpenAI,
		Source:    model.RiskSourceUpstreamPolicyError,
		Signal:    model.RiskSignalPolicyViolation,
		Severity:  model.RiskSeverityHigh,
		Action:    model.RiskActionReview,
		MetadataJson: common.MapToJsonStr(map[string]any{
			"policy_family":       "cyber_policy",
			"upstream_error_code": "cyber_policy",
		}),
		CreatedAt: time.Now(),
	}))

	ctx, recorder := newAuthenticatedContext(
		t,
		http.MethodGet,
		"/api/risk/admin/events?policy_family=cyber_policy&channel_id=167&since_days=30",
		nil,
		common.RoleAdminUser,
	)
	AdminListRiskEvents(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.True(t, response.Success)
	require.EqualValues(t, 1, response.Data["total"])
	items, ok := response.Data["items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 1)
	item, ok := items[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "req-controller-cyber-audit", item["request_id"])
	require.Equal(t, "provider-account@example.com", item["channel_name"])
	require.Equal(t, true, item["provider_account_alert"])
	summary, ok := response.Data["summary"].(map[string]any)
	require.True(t, ok)
	require.EqualValues(t, 1, summary["cyber_policy_events"])
	require.EqualValues(t, 1, summary["distinct_users"])
	require.EqualValues(t, 1, summary["distinct_channels"])

	invalidCtx, invalidRecorder := newAuthenticatedContext(
		t,
		http.MethodGet,
		"/api/risk/admin/events?risk_whitelisted=maybe",
		nil,
		common.RoleAdminUser,
	)
	AdminListRiskEvents(invalidCtx)
	invalidResponse := decodeChatAPIResponse(t, invalidRecorder.Body.Bytes())
	require.False(t, invalidResponse.Success)
}

func TestAdminApplyRiskReviewActionEndpoint(t *testing.T) {
	setupRiskControlControllerTestDB(t)
	item := createRiskReviewItemForControllerTest(t, 123, model.RiskSignalIdentifierBlocked)
	expiresAt := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/risk/admin/review_items/"+strconvReviewID(item.Id)+"/action", map[string]any{
		"action":         service.RiskReviewAdminActionRestrictProvider,
		"reason_summary": "manual restrict from admin endpoint",
		"expires_at":     expiresAt,
	}, 9)
	ctx.Params = gin.Params{{Key: "id", Value: strconvReviewID(item.Id)}}
	AdminApplyRiskReviewAction(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	resp := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.True(t, resp.Success)
	require.EqualValues(t, model.RiskReviewStatusRestricted, resp.Data["status"])

	state, err := model.GetRiskProviderState(123, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.True(t, model.IsRiskProviderStateActive(state))
	require.Equal(t, "admin:9", state.UpdatedBy)

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("source = ? AND signal = ?", model.RiskSourceManual, model.RiskSignalManualRestrict).First(&event).Error)
	require.Contains(t, event.MetadataJson, "admin:9")
	require.NotContains(t, event.MetadataJson, "prompt")
	require.NotContains(t, event.MetadataJson, "output")
}

func TestAdminApplyRiskReviewActionDisablesUserAndNotifies(t *testing.T) {
	setupRiskControlControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 321, Username: "risk-action-disable-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}).Error)
	item := createRiskReviewItemForControllerTest(t, 321, model.RiskSignalPolicyViolation)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/risk/admin/review_items/"+strconvReviewID(item.Id)+"/action", map[string]any{
		"action":         service.RiskReviewAdminActionDisableUserNotify,
		"reason_summary": "manual disable and notify",
	}, 9)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = gin.Params{{Key: "id", Value: strconvReviewID(item.Id)}}
	AdminApplyRiskReviewAction(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	resp := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.True(t, resp.Success)
	require.EqualValues(t, model.RiskReviewStatusDisabled, resp.Data["status"])

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 321).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("source = ? AND signal = ?", model.RiskSourceManual, model.RiskSignalManualDisableUser).First(&event).Error)
	require.Equal(t, model.RiskActionDisableUser, event.Action)
	require.Contains(t, event.MetadataJson, "admin:9")
}

func TestAdminApplyRiskReviewActionTemporarilyDisablesUserAndNotifies(t *testing.T) {
	setupRiskControlControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 323, Username: "risk-action-temp-disable-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}).Error)
	item := createRiskReviewItemForControllerTest(t, 323, model.RiskSignalModerationFlagged)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/risk/admin/review_items/"+strconvReviewID(item.Id)+"/action", map[string]any{
		"action":         service.RiskReviewAdminActionDisableUserSixHoursNotify,
		"reason_summary": "manual six hour disable and notify",
	}, 9)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = gin.Params{{Key: "id", Value: strconvReviewID(item.Id)}}
	AdminApplyRiskReviewAction(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	resp := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.True(t, resp.Success)
	require.EqualValues(t, model.RiskReviewStatusTempDisabled, resp.Data["status"])

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 323).First(&user).Error)
	require.Equal(t, common.UserStatusDisabled, user.Status)

	state, err := model.GetRiskUserState(323)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, model.RiskStateFrozen, state.State)
	require.Equal(t, model.RiskSignalManualTempDisableUser, state.ReasonCode)
	require.NotNil(t, state.FrozenUntil)

	var event model.RiskEvent
	require.NoError(t, model.DB.Where("source = ? AND signal = ?", model.RiskSourceManual, model.RiskSignalManualTempDisableUser).First(&event).Error)
	require.Equal(t, model.RiskActionDisableUser, event.Action)
	require.Contains(t, event.MetadataJson, "expires_at")
}

func TestAdminApplyRiskReviewActionDisableUserRequiresRoot(t *testing.T) {
	setupRiskControlControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 322, Username: "risk-action-admin-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}).Error)
	item := createRiskReviewItemForControllerTest(t, 322, model.RiskSignalPolicyViolation)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/risk/admin/review_items/"+strconvReviewID(item.Id)+"/action", map[string]any{
		"action":         service.RiskReviewAdminActionDisableUserNotify,
		"reason_summary": "admin should not disable and notify",
	}, 9)
	ctx.Set("role", common.RoleAdminUser)
	ctx.Params = gin.Params{{Key: "id", Value: strconvReviewID(item.Id)}}
	AdminApplyRiskReviewAction(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	resp := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.False(t, resp.Success)
	require.Contains(t, resp.Message, "仅 root")

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 322).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)

	var count int64
	require.NoError(t, model.DB.Model(&model.RiskEvent{}).Where("source = ? AND signal = ?", model.RiskSourceManual, model.RiskSignalManualDisableUser).Count(&count).Error)
	require.Equal(t, int64(0), count)
}

func TestAdminApplyRiskReviewActionTemporaryDisableUserRequiresRoot(t *testing.T) {
	setupRiskControlControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 324, Username: "risk-action-temp-admin-user", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}).Error)
	item := createRiskReviewItemForControllerTest(t, 324, model.RiskSignalPolicyViolation)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/risk/admin/review_items/"+strconvReviewID(item.Id)+"/action", map[string]any{
		"action":         service.RiskReviewAdminActionDisableUserSixHoursNotify,
		"reason_summary": "admin should not temporary disable and notify",
	}, 9)
	ctx.Set("role", common.RoleAdminUser)
	ctx.Params = gin.Params{{Key: "id", Value: strconvReviewID(item.Id)}}
	AdminApplyRiskReviewAction(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	resp := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.False(t, resp.Success)
	require.Contains(t, resp.Message, "仅 root")

	var user model.User
	require.NoError(t, model.DB.Where("id = ?", 324).First(&user).Error)
	require.Equal(t, common.UserStatusEnabled, user.Status)

	state, err := model.GetRiskUserState(324)
	require.NoError(t, err)
	require.Nil(t, state)
}

func TestAdminApplyRiskReviewActionRejectsBadExpiresAt(t *testing.T) {
	setupRiskControlControllerTestDB(t)
	item := createRiskReviewItemForControllerTest(t, 123, model.RiskSignalIdentifierBlocked)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/risk/admin/review_items/"+strconvReviewID(item.Id)+"/action", map[string]any{
		"action":     service.RiskReviewAdminActionRestrictProvider,
		"expires_at": "tomorrow",
	}, 9)
	ctx.Params = gin.Params{{Key: "id", Value: strconvReviewID(item.Id)}}
	AdminApplyRiskReviewAction(ctx)
	resp := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.False(t, resp.Success)
	require.Contains(t, resp.Message, "invalid expires_at")
}

func TestAdminRiskModerationProviderKeyWriteOnly(t *testing.T) {
	setupRiskControlControllerTestDB(t)
	oldKey := setting.RiskControlOpenAIModerationAPIKey
	oldBaseURL := setting.RiskControlOpenAIModerationBaseURL
	oldModel := setting.RiskControlOpenAIModerationModel
	oldTimeout := setting.RiskControlOpenAIModerationTimeoutMs
	t.Cleanup(func() {
		setting.RiskControlOpenAIModerationAPIKey = oldKey
		setting.RiskControlOpenAIModerationBaseURL = oldBaseURL
		setting.RiskControlOpenAIModerationModel = oldModel
		setting.RiskControlOpenAIModerationTimeoutMs = oldTimeout
	})
	setting.RiskControlOpenAIModerationAPIKey = ""
	setting.RiskControlOpenAIModerationBaseURL = "https://api.openai.com"
	setting.RiskControlOpenAIModerationModel = "omni-moderation-latest"
	setting.RiskControlOpenAIModerationTimeoutMs = 2000

	updateCtx, updateRecorder := newAuthenticatedContext(t, http.MethodPut, "/api/risk/root/moderation_provider/key", map[string]any{
		"api_key": "sk-test-secret",
	}, 1)
	AdminUpdateRiskModerationAPIKey(updateCtx)
	require.Equal(t, http.StatusOK, updateRecorder.Code)
	updateResp := decodeChatAPIResponse(t, updateRecorder.Body.Bytes())
	require.True(t, updateResp.Success)
	require.Equal(t, true, updateResp.Data["configured"])
	require.NotContains(t, updateRecorder.Body.String(), "sk-test-secret")
	require.Equal(t, "sk-test-secret", setting.RiskControlOpenAIModerationAPIKey)

	getCtx, getRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/risk/root/moderation_provider", nil, 1)
	AdminGetRiskModerationProvider(getCtx)
	require.Equal(t, http.StatusOK, getRecorder.Code)
	require.NotContains(t, getRecorder.Body.String(), "sk-test-secret")

	clearCtx, clearRecorder := newAuthenticatedContext(t, http.MethodPut, "/api/risk/root/moderation_provider/key", map[string]any{
		"clear": true,
	}, 1)
	AdminUpdateRiskModerationAPIKey(clearCtx)
	require.Equal(t, http.StatusOK, clearRecorder.Code)
	clearResp := decodeChatAPIResponse(t, clearRecorder.Body.Bytes())
	require.True(t, clearResp.Success)
	require.Equal(t, false, clearResp.Data["configured"])
	require.Equal(t, "", setting.RiskControlOpenAIModerationAPIKey)
}

func createRiskReviewItemForControllerTest(t *testing.T, userID int, signal string) model.RiskReviewItem {
	t.Helper()
	tokenID := userID + 1000
	channelID := userID + 2000
	require.NoError(t, model.DB.Create(&model.Token{
		Id:     tokenID,
		UserId: userID,
		Key:    "secret-token-" + strconv.Itoa(userID),
		Name:   "controller token",
		Group:  "gpt-pro",
	}).Error)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:     channelID,
		Type:   1,
		Key:    "secret-channel-" + strconv.Itoa(userID),
		Name:   "controller channel",
		Models: "gpt-image-2",
		Group:  "gpt-pro",
	}).Error)
	event := &model.RiskEvent{
		RequestId:    "req-controller-risk",
		UserId:       userID,
		TokenId:      tokenID,
		ChannelId:    channelID,
		ModelName:    "gpt-image-2",
		Provider:     model.RiskProviderOpenAI,
		Source:       model.RiskSourceOpenAISafetyIdentifier,
		Signal:       signal,
		Severity:     model.RiskSeverityCritical,
		Action:       model.RiskActionReview,
		MetadataJson: `{"status_code":400,"error_code":"content_policy_violation"}`,
		CreatedAt:    time.Now(),
	}
	require.NoError(t, model.RecordRiskEvent(event))
	require.NoError(t, model.UpsertRiskReviewItemFromEvent(event, "controller test"))
	var item model.RiskReviewItem
	require.NoError(t, model.DB.Where("open_key = ?", model.RiskReviewOpenKey(userID, model.RiskProviderOpenAI, signal)).First(&item).Error)
	return item
}

func strconvReviewID(id int64) string {
	return strconv.FormatInt(id, 10)
}
