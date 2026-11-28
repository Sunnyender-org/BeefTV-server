package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type affiliateOAuthSession struct {
	fakeOAuthSession
	code string
}

func (s affiliateOAuthSession) Get(key interface{}) interface{} {
	if key == "aff" && s.code != "" {
		return s.code
	}
	return nil
}

func TestOAuthRegistrationInvitationBinding(t *testing.T) {
	for _, providerName := range []string{"google", "custom"} {
		for _, invitation := range []string{"valid", "missing", "unknown"} {
			t.Run(providerName+"/"+invitation, func(t *testing.T) {
				db := setupUserManageControllerTestDB(t)
				require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}, &model.UserOAuthBinding{}))
				previousRegister, previousIPLimit := common.RegisterEnabled, common.RegisterIPLimitEnabled
				previousNew, previousInviter, previousInvitee := common.QuotaForNewUser, common.QuotaForInviter, common.QuotaForInvitee
				previousNotify := model.ActivityRewardNotifyHook
				common.RegisterEnabled, common.RegisterIPLimitEnabled = true, false
				// Invitation binding must work even when registration rewards are off.
				common.QuotaForNewUser, common.QuotaForInviter, common.QuotaForInvitee = 0, 0, 0
				model.ActivityRewardNotifyHook = nil
				t.Cleanup(func() {
					common.RegisterEnabled, common.RegisterIPLimitEnabled = previousRegister, previousIPLimit
					common.QuotaForNewUser, common.QuotaForInviter, common.QuotaForInvitee = previousNew, previousInviter, previousInvitee
					model.ActivityRewardNotifyHook = previousNotify
				})

				rate := 0.2
				inviter := model.User{Username: "inviter", AffCode: "INV1", AffRateOverride: &rate, Status: common.UserStatusEnabled}
				otherInviter := model.User{Username: "other_inviter", AffCode: "INV2", Status: common.UserStatusEnabled}
				require.NoError(t, db.Create(&inviter).Error)
				require.NoError(t, db.Create(&otherInviter).Error)
				code, expectedInviter := "", 0
				switch invitation {
				case "valid":
					code, expectedInviter = inviter.AffCode, inviter.Id
				case "unknown":
					code = "NOT_FOUND"
				}

				var provider oauth.Provider = &oauth.GoogleProvider{}
				if providerName == "custom" {
					provider = oauth.NewGenericOAuthProvider(&model.CustomOAuthProvider{Id: 1, Name: "Custom", Slug: "custom", Enabled: true})
				}
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest("GET", "https://beefapi.com/oauth/"+providerName, nil)
				// No email avoids triggering external welcome-email delivery.
				oauthUser := &oauth.OAuthUser{ProviderUserID: "invited-subject"}
				user, err := findOrCreateOAuthUser(ctx, provider, oauthUser, affiliateOAuthSession{code: code})
				require.NoError(t, err)
				var stored model.User
				require.NoError(t, db.First(&stored, user.Id).Error)
				require.Equal(t, expectedInviter, stored.InviterId, "registration must persist the resolved inviter")
				require.Equal(t, expectedInviter, user.InviterId)
				require.NotEmpty(t, stored.AffCode)
				require.NotEqual(t, inviter.AffCode, stored.AffCode, "new user gets their own invitation code")
				require.True(t, provider.IsUserIDTaken(oauthUser.ProviderUserID), "OAuth identity must remain bound")

				// A later login with another invitation must not rebind an existing account.
				returningUser, err := findOrCreateOAuthUser(ctx, provider, oauthUser, affiliateOAuthSession{code: otherInviter.AffCode})
				require.NoError(t, err)
				require.Equal(t, user.Id, returningUser.Id)
				require.NoError(t, db.First(&stored, user.Id).Error)
				require.Equal(t, expectedInviter, stored.InviterId)
				var users int64
				require.NoError(t, db.Model(&model.User{}).Count(&users).Error)
				require.EqualValues(t, 3, users)

				// Exercise the downstream commission lookup against the persisted relationship.
				model.RewardInviterForTopup(user.Id, 1000)
				require.NoError(t, db.First(&inviter, inviter.Id).Error)
				expectedReward := 0
				if invitation == "valid" {
					expectedReward = 200
				}
				require.Equal(t, expectedReward, inviter.AffQuota)
				require.Equal(t, expectedReward, inviter.AffHistoryQuota)
				count, err := model.CountInviteesByInviterId(inviter.Id)
				require.NoError(t, err)
				if invitation == "valid" {
					require.EqualValues(t, 1, count)
				} else {
					require.Zero(t, count)
				}
			})
		}
	}
}
