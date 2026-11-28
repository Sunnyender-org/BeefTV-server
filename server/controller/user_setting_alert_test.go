package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestUpdateUserSettingSupportsToggleThresholdAndPreservesOtherFields(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}))

	initialSetting, err := common.Marshal(dto.UserSetting{
		Language:                 "zh",
		BillingPreference:        "wallet_first",
		SubscriptionConsumeOrder: "expires_first",
		SidebarModules:           `{"console":{"enabled":true}}`,
		FeedbackSurveyShownAt:    4567,
	})
	require.NoError(t, err)

	user := &model.User{
		Username:                    "setting-alert-user-" + common.GetUUID()[:8],
		Role:                        common.RoleCommonUser,
		Status:                      common.UserStatusEnabled,
		Setting:                     string(initialSetting),
		QuotaAlertNotifiedAt:        1700000000,
		QuotaAlertNotifiedThreshold: 10_000_000,
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.UserWallet{
		UserID:                      user.Id,
		Market:                      model.WalletMarketEnterprise,
		Quota:                       1_000_000,
		QuotaAlertNotifiedAt:        1700000000,
		QuotaAlertNotifiedThreshold: 10_000_000,
	}).Error)

	// 1) Update threshold to ¥50 (25,000,000) and clear notification_email so registered email is used.
	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/setting", map[string]any{
		"notify_type":             dto.NotifyTypeEmail,
		"quota_warning_disabled":  false,
		"quota_warning_threshold": 25_000_000,
		"notification_email":      "",
	}, user.Id)
	UpdateUserSetting(ctx)
	resp := decodeAPIResponse(t, recorder)
	require.True(t, resp.Success, "response message: %s", resp.Message)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	settings := refreshed.GetSetting()
	require.False(t, settings.QuotaWarningDisabled)
	require.Equal(t, float64(25_000_000), settings.QuotaWarningThreshold)
	require.Equal(t, "", settings.NotificationEmail)
	require.Equal(t, "zh", settings.Language)
	require.Equal(t, "wallet_first", settings.BillingPreference)
	require.Equal(t, "expires_first", settings.SubscriptionConsumeOrder)
	require.Equal(t, `{"console":{"enabled":true}}`, settings.SidebarModules)
	require.Equal(t, int64(4567), settings.FeedbackSurveyShownAt)
	// Threshold changed -> alert latches cleared across wallets.
	require.Equal(t, int64(0), refreshed.QuotaAlertNotifiedAt)
	require.Equal(t, 0, refreshed.QuotaAlertNotifiedThreshold)
	var wallet model.UserWallet
	require.NoError(t, db.Where("user_id = ? AND market = ?", user.Id, model.WalletMarketEnterprise).First(&wallet).Error)
	require.Equal(t, int64(0), wallet.QuotaAlertNotifiedAt)
	require.Equal(t, 0, wallet.QuotaAlertNotifiedThreshold)

	// 2) Disable alert while sending threshold=0 -> must succeed and retain existing threshold.
	ctx, recorder = newAuthenticatedContext(t, http.MethodPut, "/api/user/setting", map[string]any{
		"quota_warning_disabled":  true,
		"quota_warning_threshold": 0,
	}, user.Id)
	UpdateUserSetting(ctx)
	resp = decodeAPIResponse(t, recorder)
	require.True(t, resp.Success, "response message: %s", resp.Message)

	require.NoError(t, db.First(&refreshed, user.Id).Error)
	settings = refreshed.GetSetting()
	require.True(t, settings.QuotaWarningDisabled)
	require.Equal(t, float64(25_000_000), settings.QuotaWarningThreshold)

	// 3) Re-enable with threshold <= 0 must be rejected.
	ctx, recorder = newAuthenticatedContext(t, http.MethodPut, "/api/user/setting", map[string]any{
		"notify_type":             dto.NotifyTypeEmail,
		"quota_warning_disabled":  false,
		"quota_warning_threshold": 0,
	}, user.Id)
	UpdateUserSetting(ctx)
	resp = decodeAPIResponse(t, recorder)
	require.False(t, resp.Success)
}

func TestUpdateUserSettingPartialCardSavePreservesWebhookSecretAndOtherChannels(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}))

	initialSetting, err := common.Marshal(dto.UserSetting{
		NotifyType:               dto.NotifyTypeWebhook,
		QuotaWarningThreshold:    10_000_000,
		WebhookUrl:               "https://example.com/hooks/balance",
		WebhookSecret:            "whsec_keep_me",
		AcceptUnsetRatioModel:    true,
		RecordIpLog:              true,
		Language:                 "en",
		BillingPreference:        "subscription_first",
		SubscriptionConsumeOrder: "high_first",
	})
	require.NoError(t, err)

	user := &model.User{
		Username: "partial-card-user-" + common.GetUUID()[:8],
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Setting:  string(initialSetting),
	}
	require.NoError(t, db.Create(user).Error)

	// BalanceAlertCard sends ONLY quota_warning_disabled and quota_warning_threshold.
	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/setting", map[string]any{
		"quota_warning_disabled":  false,
		"quota_warning_threshold": 15_000_000,
	}, user.Id)
	UpdateUserSetting(ctx)
	resp := decodeAPIResponse(t, recorder)
	require.True(t, resp.Success, "response message: %s", resp.Message)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	settings := refreshed.GetSetting()
	require.Equal(t, dto.NotifyTypeWebhook, settings.NotifyType)
	require.Equal(t, "https://example.com/hooks/balance", settings.WebhookUrl)
	require.Equal(t, "whsec_keep_me", settings.WebhookSecret)
	require.True(t, settings.AcceptUnsetRatioModel)
	require.True(t, settings.RecordIpLog)
	require.Equal(t, "en", settings.Language)
	require.Equal(t, "subscription_first", settings.BillingPreference)
	require.Equal(t, "high_first", settings.SubscriptionConsumeOrder)
	require.Equal(t, float64(15_000_000), settings.QuotaWarningThreshold)
	require.False(t, settings.QuotaWarningDisabled)
}
