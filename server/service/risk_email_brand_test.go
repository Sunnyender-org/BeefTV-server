package service

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

type capturedRiskMail struct{ subject, content, sender string }

func captureRiskMail(t *testing.T) <-chan capturedRiskMail {
	t.Helper()
	messages := make(chan capturedRiskMail, 20)
	oldDefault, oldBeefTV := sendTransactionalEmail, sendBeefTVTransactionalEmail
	t.Cleanup(func() { sendTransactionalEmail, sendBeefTVTransactionalEmail = oldDefault, oldBeefTV })
	sendTransactionalEmail = func(subject, to, content string) error {
		messages <- capturedRiskMail{subject, content, "BeefAPI"}
		return nil
	}
	sendBeefTVTransactionalEmail = func(subject, to, content string) error {
		messages <- capturedRiskMail{subject, content, "BeefTV"}
		return nil
	}
	return messages
}

func nextRiskMail(t *testing.T, messages <-chan capturedRiskMail) capturedRiskMail {
	t.Helper()
	select {
	case message := <-messages:
		return message
	case <-time.After(3 * time.Second):
		t.Fatal("risk notice not dispatched")
		return capturedRiskMail{}
	}
}

func TestRiskEmailEventAudienceOverridesSharedSignup(t *testing.T) {
	setupRiskControlTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.AnalyticsUserAttribution{}))
	const userID = 98001
	require.NoError(t, model.DB.Create(&model.AnalyticsUserAttribution{UserID: userID, SignupMarket: SiteMarketDomestic, SignupEntryHost: "beefapi.com"}).Error)
	t.Cleanup(func() { model.DB.Where("user_id = ?", userID).Delete(&model.AnalyticsUserAttribution{}) })
	messages := captureRiskMail(t)
	require.Equal(t, SiteMarketDomestic, riskEmailAudience(userID))
	now := time.Now()
	sends := []func(string){
		func(a string) {
			SendRiskCyberWarningNoticeEmailForUser(userID, "reader@example.com", now, "req-risk-brand", "model", a)
		},
		func(a string) {
			SendRiskReviewNoticeEmailForUser(userID, "reader@example.com", model.RiskSignalPolicyViolation, now, "", "", a)
		},
		func(a string) {
			SendRiskAccountDisabledNoticeEmailForUser(userID, "reader@example.com", model.RiskSignalPolicyViolation, "", a)
		},
		func(a string) {
			SendRiskAccountTemporaryDisabledNoticeEmailForUser(userID, "reader@example.com", model.RiskSignalPolicyViolation, "", now, a)
		},
		func(a string) { SendRiskAccountRestoredNoticeEmailForUser(userID, "reader@example.com", a) },
	}
	for _, send := range sends {
		send("beeftv")
		mail := nextRiskMail(t, messages)
		require.Equal(t, "BeefTV", mail.sender)
		require.Contains(t, mail.subject, "BeefTV")
		require.Contains(t, mail.content, "https://beeftv.cn/console")
		require.Contains(t, mail.content, "https://beeftv.cn/help")
		require.NotContains(t, mail.content, "BeefAPI")
		require.NotContains(t, mail.content, "beefapi.com")
	}
	// Signup origin is only a fallback. Explicit non-BeefTV events never inherit
	// BeefTV branding even when this same account later has a BeefTV signup row.
	require.NoError(t, model.DB.Model(&model.AnalyticsUserAttribution{}).Where("user_id = ?", userID).Updates(map[string]any{"signup_market": SiteMarketEnterprise, "signup_entry_host": "beeftv.app"}).Error)
	for _, audience := range []string{SiteMarketDomestic, SiteMarketGlobal} {
		sends[4](audience)
		mail := nextRiskMail(t, messages)
		require.Equal(t, "BeefAPI", mail.sender)
		require.NotContains(t, mail.content, "beeftv.app")
		require.NotContains(t, mail.content, "beeftv.cn")
	}
	sends[4](SiteMarketEnterprise)
	legacyMail := nextRiskMail(t, messages)
	require.Equal(t, "BeefTV", legacyMail.sender)
	require.NotContains(t, legacyMail.content, "beefapi.com")
	require.Equal(t, "beeftv", riskEmailAudience(userID))
	require.Equal(t, "beeftv", riskEmailAudience(userID, "invalid"))
	require.Equal(t, SiteMarketDomestic, riskEmailAudience(userID, SiteMarketDomestic))
}

func TestRiskRequestBrandUsesResolvedContextNotForwardingHeaders(t *testing.T) {
	ctx := newRiskTestContext()
	ctx.Request = httptest.NewRequest("POST", "https://beefapi.com/v1/responses", nil)
	ctx.Request.Header.Set("X-Forwarded-Host", "beeftv.app")
	metadata := map[string]any{}
	addRiskRequestAudience(ctx, metadata)
	require.Equal(t, SiteMarketDomestic, metadata[riskEmailAudienceKey])
	ctx.Set("site_context", ResolveSiteContext("beeftv.app"))
	addRiskRequestAudience(ctx, metadata)
	require.Equal(t, "beeftv", metadata[riskEmailAudienceKey])
}

func TestRiskDisableAndDelayedRestoreKeepTriggerBrand(t *testing.T) {
	setupRiskControlTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	const userID = 98002
	require.NoError(t, model.DB.Create(&model.User{Id: userID, Username: "risk-brand-restore", Email: "restore@example.com", AffCode: "risk-brand-98002", Status: common.UserStatusDisabled, Role: common.RoleCommonUser}).Error)
	t.Cleanup(func() { model.DB.Unscoped().Where("id = ?", userID).Delete(&model.User{}) })
	messages := captureRiskMail(t)
	past := time.Now().Add(-time.Minute)
	trigger := &model.RiskEvent{UserId: userID, Provider: model.RiskProviderOpenAI, Signal: model.RiskSignalPolicyViolation, MetadataJson: `{"notification_audience":"beeftv"}`}
	require.NoError(t, model.RecordRiskEvent(trigger))
	require.NoError(t, recordRiskAutoUserDisableEventWithDB(model.DB, trigger, model.RiskSignalAutoTempDisableUser, "test", &past))
	// A later unrelated domestic event must not change the restore sender.
	require.NoError(t, model.RecordRiskEvent(&model.RiskEvent{UserId: userID, Signal: model.RiskSignalPolicyViolation, MetadataJson: `{"notification_audience":"domestic"}`}))
	state := model.RiskUserState{UserId: userID, State: model.RiskStateFrozen, FrozenUntil: &past, ReasonCode: model.RiskSignalAutoTempDisableUser}
	require.NoError(t, model.UpsertRiskUserState(&state))
	require.True(t, restoreRiskTemporaryDisabledUser(context.Background(), state, time.Now()))
	mail := nextRiskMail(t, messages)
	require.Equal(t, "BeefTV", mail.sender)
	require.Contains(t, mail.subject, "BeefTV")
	require.Contains(t, mail.content, "beeftv.cn/console")
	var restored model.RiskEvent
	require.NoError(t, model.DB.Where("user_id = ? AND signal = ?", userID, model.RiskSignalManualTempRestoreUser).First(&restored).Error)
	require.Equal(t, "beeftv", riskEventEmailAudience(&restored))
	// Review source is its linked event, never the administrator's browser.
	item := &model.RiskReviewItem{UserId: userID, LastEventId: trigger.Id, MetadataJson: `{"notification_audience":"domestic"}`}
	require.Equal(t, "beeftv", riskReviewEmailAudience(model.DB, item))
}

func TestRiskManualReviewKeepsEventBrandThroughTemporaryRestore(t *testing.T) {
	setupRiskControlTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.RiskUserState{}, &model.RiskEvent{}, &model.RiskReviewItem{}))
	const userID = 98003
	require.NoError(t, model.DB.Create(&model.User{Id: userID, Username: "risk-brand-manual", Email: "manual@example.com", AffCode: "risk-brand-98003", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}).Error)
	t.Cleanup(func() { model.DB.Unscoped().Where("id = ?", userID).Delete(&model.User{}) })
	trigger := &model.RiskEvent{UserId: userID, Provider: model.RiskProviderOpenAI, Signal: model.RiskSignalPolicyViolation, MetadataJson: `{"notification_audience":"beeftv"}`}
	require.NoError(t, model.RecordRiskEvent(trigger))
	item := &model.RiskReviewItem{UserId: userID, OpenKey: "risk-brand-manual", Provider: model.RiskProviderOpenAI, Signal: trigger.Signal, Status: model.RiskReviewStatusOpen, LastEventId: trigger.Id}
	require.NoError(t, model.DB.Create(item).Error)
	messages := captureRiskMail(t)
	ctx := newRiskTestContext()
	ctx.Set("site_context", ResolveSiteContext("beefapi.com"))
	require.NoError(t, ApplyRiskReviewAction(ctx, RiskReviewActionParams{ReviewItemID: item.Id, Action: RiskReviewAdminActionDisableUserSixHoursNotify, Actor: "admin:test"}))
	require.Equal(t, "BeefTV", nextRiskMail(t, messages).sender)
	state, err := model.GetRiskUserState(userID)
	require.NoError(t, err)
	require.NotNil(t, state)
	audience, err := riskRestoreEmailAudience(model.DB, *state)
	require.NoError(t, err)
	require.Equal(t, "beeftv", audience)
	require.True(t, restoreRiskTemporaryDisabledUser(context.Background(), *state, state.FrozenUntil.Add(time.Second)))
	require.Equal(t, "BeefTV", nextRiskMail(t, messages).sender)
}
