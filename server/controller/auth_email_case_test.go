package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupEmailAuthTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	prevDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	model.DB = db
	t.Cleanup(func() { model.DB = prevDB })
	return db
}

func TestValidateAndFillMatchesEmailCaseInsensitivelyAndFailsClosedOnAmbiguity(t *testing.T) {
	db := setupEmailAuthTestDB(t)
	hashed, err := common.Password2Hash("Secret123!")
	require.NoError(t, err)

	// Legacy mixed-case email stored in DB (without claim row -> bounded fallback).
	require.NoError(t, db.Create(&model.User{
		Username: "legacy_user",
		Password: hashed,
		Email:    "Legacy.User@Example.com",
		Status:   common.UserStatusEnabled,
		AffCode:  "aff1",
	}).Error)

	for _, attempt := range []string{
		"legacy.user@example.com",
		"LEGACY.USER@EXAMPLE.COM",
		"  Legacy.User@Example.com  ",
		"legacy_user",
	} {
		u := model.User{Username: attempt, Password: "Secret123!"}
		require.NoError(t, u.ValidateAndFill(), "login should succeed for %q", attempt)
		require.Equal(t, "legacy_user", u.Username)
	}

	// Before identity backfill completes, a claimed row plus an unclaimed legacy duplicate
	// must still fail closed as ambiguous rather than trusting the claim table prematurely.
	claimedDupA := model.User{
		Username: "claimed_dup_a",
		Password: hashed,
		Email:    "Claimed.Dup@Example.com",
		Status:   common.UserStatusEnabled,
		AffCode:  "aff_cdup_a",
	}
	require.NoError(t, db.Create(&claimedDupA).Error)
	require.NoError(t, model.ClaimEmailIdentityTx(db, claimedDupA.Id, claimedDupA.Email))
	require.NoError(t, db.Create(&model.User{
		Username: "claimed_dup_b",
		Password: hashed,
		Email:    "claimed.dup@example.com",
		Status:   common.UserStatusEnabled,
		AffCode:  "aff_cdup_b",
	}).Error)
	_, preBackfillDupErr := model.GetUniqueUserByEmail("CLAIMED.DUP@EXAMPLE.COM")
	require.ErrorIs(t, preBackfillDupErr, model.ErrEmailIdentityAmbiguous)

	// Indexed user_identity_claims fast path once backfill completes (claimed -> O(1) lookup; conflicted -> fails closed).
	claimedUser := model.User{
		Username: "claimed_user",
		Password: hashed,
		Email:    "Claimed.User@Example.com",
		Status:   common.UserStatusEnabled,
		AffCode:  "aff_claim",
	}
	require.NoError(t, db.Create(&claimedUser).Error)
	require.NoError(t, model.ClaimEmailIdentityTx(db, claimedUser.Id, claimedUser.Email))
	require.NoError(t, model.RunUserIdentityClaimBackfill())
	require.True(t, model.IdentityClaimEnforcementActive())

	claimedLogin := model.User{Username: "CLAIMED.USER@EXAMPLE.COM", Password: "Secret123!"}
	require.NoError(t, claimedLogin.ValidateAndFill())
	require.Equal(t, "claimed_user", claimedLogin.Username)

	require.NoError(t, db.Create(&model.UserIdentityClaim{
		Kind:            model.IdentityKindEmail,
		NormalizedValue: "conflicted@example.com",
		ClaimKey:        model.ClaimKeyFor(model.IdentityKindEmail, "conflicted@example.com"),
		UserId:          0,
		Status:          "conflicted",
	}).Error)
	_, conflictErr := model.GetUniqueUserByEmail("CONFLICTED@example.com")
	require.ErrorIs(t, conflictErr, model.ErrEmailIdentityAmbiguous)

	// Banned account still surfaces ErrUserBanned after password verification.
	require.NoError(t, db.Create(&model.User{
		Username: "banned_user",
		Password: hashed,
		Email:    "Banned@Example.com",
		Status:   common.UserStatusDisabled,
		AffCode:  "aff2",
	}).Error)
	bannedAttempt := model.User{Username: "banned@example.com", Password: "Secret123!"}
	require.ErrorIs(t, bannedAttempt.ValidateAndFill(), model.ErrUserBanned)
	wrongPassBanned := model.User{Username: "banned@example.com", Password: "WrongPassword"}
	require.ErrorIs(t, wrongPassBanned.ValidateAndFill(), model.ErrInvalidCredentials)

	// Ambiguous duplicate live accounts sharing a normalized email must fail closed.
	require.NoError(t, db.Create(&model.User{
		Username: "dup_a",
		Password: hashed,
		Email:    "Dup@Example.com",
		Status:   common.UserStatusEnabled,
		AffCode:  "aff3",
	}).Error)
	require.NoError(t, db.Create(&model.User{
		Username: "dup_b",
		Password: hashed,
		Email:    "dup@example.com",
		Status:   common.UserStatusEnabled,
		AffCode:  "aff4",
	}).Error)
	dupAttempt := model.User{Username: "DUP@example.com", Password: "Secret123!"}
	require.ErrorIs(t, dupAttempt.ValidateAndFill(), model.ErrInvalidCredentials)
}

func TestPasswordResetNormalizesEmailConsumesCodeAndCleansUpOnSendFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupEmailAuthTestDB(t)
	hashed, err := common.Password2Hash("OldPass123!")
	require.NoError(t, err)

	require.NoError(t, db.Create(&model.User{
		Username: "reset_user",
		Password: hashed,
		Email:    "Alice+Tag@Example.com",
		Status:   common.UserStatusEnabled,
		AffCode:  "aff_reset",
	}).Error)

	normalized := model.NormalizeEmail("Alice+Tag@Example.com")
	tokenRe := regexp.MustCompile(`token=([a-zA-Z0-9]+)`)
	prevSend := sendSiteEmailFn
	t.Cleanup(func() {
		sendSiteEmailFn = prevSend
		common.DeleteKey(normalized, common.PasswordResetPurpose)
	})

	callSendReset := func(rawEmail string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		engine := gin.New()
		engine.Use(middleware.SiteContext())
		engine.GET("/api/reset_password", SendPasswordResetEmail)
		req := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/reset_password?email="+url.QueryEscape(rawEmail), nil)
		req.Host = "beeftv.cn"
		engine.ServeHTTP(rec, req)
		return rec
	}

	// 1. When SendSiteEmail fails, SendPasswordResetEmail must clean up the minted
	// verification code so no orphaned active token remains.
	var failedSendToken, failedSendReceiver string
	sendSiteEmailFn = func(_ service.SiteContext, _, receiver, content string) error {
		failedSendReceiver = receiver
		if m := tokenRe.FindStringSubmatch(content); len(m) == 2 {
			failedSendToken = m[1]
		}
		return errors.New("smtp connection refused")
	}
	failRec := callSendReset("ALICE+TAG@EXAMPLE.COM")
	require.Equal(t, http.StatusOK, failRec.Code)
	require.Equal(t, "Alice+Tag@Example.com", failedSendReceiver, "delivery keeps stored mailbox spelling")
	require.NotEmpty(t, failedSendToken, "reset email should have attempted delivery with a minted token")
	require.False(t, common.VerifyCodeWithKey(normalized, failedSendToken, common.PasswordResetPurpose),
		"failed delivery must remove the minted reset token")

	// 2. Successful delivery mints a URL-escaped reset link whose token works with mixed-case
	// ResetPassword requests and is consumed atomically (replays fail).
	var deliveredToken, deliveredBody string
	sendSiteEmailFn = func(_ service.SiteContext, _, receiver, content string) error {
		deliveredBody = content
		if m := tokenRe.FindStringSubmatch(content); len(m) == 2 {
			deliveredToken = m[1]
		}
		return nil
	}
	okRec := callSendReset("  ALICE+TAG@EXAMPLE.COM  ")
	require.Equal(t, http.StatusOK, okRec.Code)
	require.NotEmpty(t, deliveredToken)
	require.Contains(t, deliveredBody, "email=alice%2Btag%40example.com")
	require.True(t, common.VerifyCodeWithKey(normalized, deliveredToken, common.PasswordResetPurpose))

	callReset := func(email, token string) map[string]any {
		body, _ := json.Marshal(PasswordResetRequest{Email: email, Token: token})
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/user/reset", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		ResetPassword(c)
		require.Equal(t, http.StatusOK, rec.Code)
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}

	res := callReset("ALICE+TAG@EXAMPLE.COM", deliveredToken)
	require.Equal(t, true, res["success"])
	newPassword, _ := res["data"].(string)
	require.NotEmpty(t, newPassword)

	// Replaying the same reset token must fail (atomic consume).
	replay := callReset("alice+tag@example.com", deliveredToken)
	require.Equal(t, false, replay["success"])

	// Logging in with the newly issued password succeeds with any email casing.
	u := model.User{Username: "alice+tag@example.com", Password: newPassword}
	require.NoError(t, u.ValidateAndFill())
}
