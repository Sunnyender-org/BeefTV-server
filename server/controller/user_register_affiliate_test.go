package controller

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func postEmailRegister(t *testing.T, host, email, password, aff string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := common.Marshal(map[string]any{
		"email":    email,
		"password": password,
		"aff_code": aff,
	})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "https://"+host+"/api/user/register", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	Register(ctx)
	return recorder
}

func decodeEnvelope(t *testing.T, recorder *httptest.ResponseRecorder) apiEnvelope {
	t.Helper()
	var resp apiEnvelope
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &resp))
	return resp
}

func TestRegisterInvitationAttributionPersistsValidCode(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}))
	setupAttributionFlags(t)
	inviter := model.User{Username: "email-inviter", AffCode: "EML1", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&inviter).Error)

	hosts := []struct {
		name  string
		host  string
		email string
	}{
		{name: "domestic", host: "beefapi.com", email: "domestic-invitee@example.com"},
		{name: "global", host: "global.beefapi.com", email: "global-invitee@example.com"},
		{name: "enterprise", host: "enterprise.beefapi.com", email: "enterprise-invitee@example.com"},
	}

	for _, tc := range hosts {
		t.Run(tc.name, func(t *testing.T) {
			failed := postEmailRegister(t, tc.host, tc.email, "short", "  EML1  ")
			require.Equal(t, http.StatusOK, failed.Code)
			require.False(t, decodeEnvelope(t, failed).Success, "validation failure must not create a user")

			retry := postEmailRegister(t, tc.host, tc.email, "password1", "  EML1  ")
			resp := decodeEnvelope(t, retry)
			require.True(t, resp.Success, resp.Message)

			var stored model.User
			require.NoError(t, db.Where("email = ?", tc.email).First(&stored).Error)
			require.Equal(t, inviter.Id, stored.InviterId)
			if tc.name != "domestic" {
				require.Zero(t, stored.Quota)
			}
		})
	}
}

func TestRegisterInvitationUnknownAndMissingCodes(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}))
	setupAttributionFlags(t)

	unknown := postEmailRegister(t, "beefapi.com", "unknown-aff@example.com", "password1", "NOTFOUND")
	require.True(t, decodeEnvelope(t, unknown).Success)
	var unbound model.User
	require.NoError(t, db.Where("email = ?", "unknown-aff@example.com").First(&unbound).Error)
	require.Zero(t, unbound.InviterId)

	none := postEmailRegister(t, "beefapi.com", "no-aff@example.com", "password1", "")
	require.True(t, decodeEnvelope(t, none).Success)
	var noneUser model.User
	require.NoError(t, db.Where("email = ?", "no-aff@example.com").First(&noneUser).Error)
	require.Zero(t, noneUser.InviterId)
}

func TestRegisterInvitationLookupFailureDoesNotCreateUnboundUser(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}))
	setupAttributionFlags(t)
	inviter := model.User{Username: "email-lookup-inviter", AffCode: "ELK1", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&inviter).Error)

	previous := lookupUserIdByAffCode
	lookupUserIdByAffCode = func(string) (int, error) {
		return 0, errors.New("database unavailable")
	}
	t.Cleanup(func() { lookupUserIdByAffCode = previous })

	var usersBefore int64
	require.NoError(t, db.Model(&model.User{}).Count(&usersBefore).Error)
	recorder := postEmailRegister(t, "beefapi.com", "lookup-fail@example.com", "password1", inviter.AffCode)
	resp := decodeEnvelope(t, recorder)
	require.False(t, resp.Success)
	var usersAfter int64
	require.NoError(t, db.Model(&model.User{}).Count(&usersAfter).Error)
	require.Equal(t, usersBefore, usersAfter)
}
