package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestClaimFeedbackSurveyDisabledAndPreservesSettings(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	settingBytes, err := common.Marshal(dto.UserSetting{
		Language:              "en",
		BillingPreference:     "wallet_first",
		FeedbackSurveyShownAt: 0,
	})
	require.NoError(t, err)
	user := &model.User{
		Username: "feedback-survey-user",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Setting:  string(settingBytes),
	}
	require.NoError(t, db.Create(user).Error)

	claim := func() bool {
		ctx, recorder := newAuthenticatedContext(
			t,
			http.MethodPost,
			"/api/user/feedback_survey/claim",
			nil,
			user.Id,
		)
		ClaimFeedbackSurvey(ctx)
		response := decodeAPIResponse(t, recorder)
		require.True(t, response.Success, "response message: %s", response.Message)
		var data struct {
			Show bool `json:"show"`
		}
		require.NoError(t, common.Unmarshal(response.Data, &data))
		return data.Show
	}

	require.False(t, claim(), "the retired survey must stay hidden for new accounts")
	require.False(t, claim(), "repeated requests from cached clients must stay hidden")

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	settings := refreshed.GetSetting()
	require.Zero(t, settings.FeedbackSurveyShownAt)
	require.Equal(t, string(settingBytes), refreshed.Setting, "retired survey requests must not write user settings")
	require.Equal(t, "en", settings.Language)
	require.Equal(t, "wallet_first", settings.BillingPreference)
}

func TestUpdateUserSettingPreservesFeedbackSurveyClaim(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	settingBytes, err := common.Marshal(dto.UserSetting{FeedbackSurveyShownAt: 1234})
	require.NoError(t, err)
	user := &model.User{
		Username: "feedback-survey-settings-user",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Setting:  string(settingBytes),
	}
	require.NoError(t, db.Create(user).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/setting", map[string]any{
		"notify_type":             dto.NotifyTypeEmail,
		"quota_warning_threshold": 100,
		"notification_email":      "user@example.com",
	}, user.Id)
	UpdateUserSetting(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, int64(1234), refreshed.GetSetting().FeedbackSurveyShownAt)
}
