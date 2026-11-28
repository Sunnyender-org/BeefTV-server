package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
)

const enterpriseAuthHost = "enterprise.beefapi.com"

type beefTVTokenResponse struct {
	APIKey  string `json:"api_key"`
	BaseURL string `json:"base_url"`
	Market  string `json:"market"`
	Account struct {
		Id          int    `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
	} `json:"account"`
	KeyName string `json:"key_name"`
	TokenID int    `json:"token_id"`
	Group   string `json:"group"`
}

type beefTVSessionResponse struct {
	Status        string `json:"status"`
	Hostname      string `json:"hostname"`
	ClientVersion string `json:"client_version"`
	ClientId      string `json:"client_id"`
	Market        string `json:"market"`
	ExpiresAt     int64  `json:"expires_at"`
	Account       struct {
		Id          int    `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
	} `json:"account"`
}

func TestBeefTVAuthStartUsesCanonicalEnterpriseOrigin(t *testing.T) {
	setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/code", map[string]any{
		"client_id":      desktopAuthBeefTVClientID,
		"client_version": "1.0.0",
		"hostname":       "MacBook",
		"scope":          desktopAuthScope,
	}, 1)
	ctx.Request.Host = "attacker.example"
	StartDesktopAuth(ctx)
	assertDesktopAuthError(t, recorder, http.StatusBadRequest, "invalid_request")

	start := startBeefTVAuthForTest(t, "MacBook")
	if start.VerificationURI != "https://enterprise.beefapi.com/desktop-auth" {
		t.Fatalf("expected enterprise verification URI, got %q", start.VerificationURI)
	}
	if start.VerificationURIComplete != "https://enterprise.beefapi.com/desktop-auth?code="+start.UserCode {
		t.Fatalf("unexpected complete verification URI: %q", start.VerificationURIComplete)
	}
	device, err := model.GetDesktopAuthDeviceByUserCode(start.UserCode)
	if err != nil {
		t.Fatalf("failed to load BeefTV device: %v", err)
	}
	if device.ClientId != desktopAuthBeefTVClientID || device.Market != service.SiteMarketEnterprise || device.PreferredGroup != service.EnterpriseUserGroup {
		t.Fatalf("unexpected BeefTV device profile: %+v", device)
	}
	if device.DeviceCodeHash == start.DeviceCode {
		t.Fatalf("stored raw device code instead of hash")
	}
}

func TestBeefTVAuthStartRejectsNonEnterpriseGroup(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/code", map[string]any{
		"client_id":       desktopAuthBeefTVClientID,
		"scope":           desktopAuthScope,
		"preferred_group": "gpt-pro",
	}, 1)
	ctx.Request.Host = enterpriseAuthHost
	StartDesktopAuth(ctx)
	assertDesktopAuthError(t, recorder, http.StatusBadRequest, "invalid_request")
	assertDesktopAuthDeviceCount(t, db, 0)
}

func TestBeefTVAuthPendingPollAndSlowDown(t *testing.T) {
	setupDesktopAuthTestDB(t)
	start := startBeefTVAuthForTest(t, "MacBook")

	first := pollBeefTVAuth(t, start.DeviceCode)
	assertDesktopAuthError(t, first, http.StatusBadRequest, "authorization_pending")

	second := pollBeefTVAuth(t, start.DeviceCode)
	assertDesktopAuthError(t, second, http.StatusBadRequest, "slow_down")
}

func TestBeefTVAuthApprovePollRepeatAndComplete(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)
	start := startBeefTVAuthForTest(t, "MacBook")
	approveBeefTVAuth(t, start.UserCode, 1)

	first := pollBeefTVAuth(t, start.DeviceCode)
	if first.Code != http.StatusOK {
		t.Fatalf("expected first token 200, got %d: %s", first.Code, first.Body.String())
	}
	firstToken := decodeBeefTVToken(t, first)
	assertBeefTVTokenPayload(t, firstToken)

	second := pollBeefTVAuth(t, start.DeviceCode)
	if second.Code != http.StatusOK {
		t.Fatalf("expected repeat token 200 after response loss, got %d: %s", second.Code, second.Body.String())
	}
	secondToken := decodeBeefTVToken(t, second)
	if secondToken.APIKey != firstToken.APIKey || secondToken.TokenID != firstToken.TokenID {
		t.Fatalf("repeat poll minted a different key")
	}
	assertDesktopAuthTokenCount(t, db, 1)

	complete := completeBeefTVAuth(t, start.DeviceCode)
	if complete.Code != http.StatusOK {
		t.Fatalf("expected complete 200, got %d: %s", complete.Code, complete.Body.String())
	}
	repeatComplete := completeBeefTVAuth(t, start.DeviceCode)
	if repeatComplete.Code != http.StatusOK {
		t.Fatalf("expected idempotent complete 200, got %d: %s", repeatComplete.Code, repeatComplete.Body.String())
	}

	replay := pollBeefTVAuth(t, start.DeviceCode)
	assertDesktopAuthError(t, replay, http.StatusBadRequest, "invalid_request")
	assertDesktopAuthTokenCount(t, db, 1)
}

func TestBeefTVAuthHashSecretCannotBypassDeviceCode(t *testing.T) {
	setupDesktopAuthTestDB(t)
	start := startBeefTVAuthForTest(t, "MacBook")
	device, err := model.GetDesktopAuthDeviceByUserCode(start.UserCode)
	if err != nil {
		t.Fatalf("failed to load device: %v", err)
	}
	recorder := pollBeefTVAuth(t, device.DeviceCodeHash)
	assertDesktopAuthError(t, recorder, http.StatusBadRequest, "invalid_request")
}

func TestBeefTVAuthDenyThenPollAccessDenied(t *testing.T) {
	setupDesktopAuthTestDB(t)
	start := startBeefTVAuthForTest(t, "MacBook")

	denyCtx, denyRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/session/deny", map[string]any{
		"user_code": start.UserCode,
	}, 1)
	denyCtx.Request.Host = enterpriseAuthHost
	DenyDesktopAuth(denyCtx)
	if denyRecorder.Code != http.StatusOK {
		t.Fatalf("expected deny 200, got %d: %s", denyRecorder.Code, denyRecorder.Body.String())
	}

	poll := pollBeefTVAuth(t, start.DeviceCode)
	assertDesktopAuthError(t, poll, http.StatusBadRequest, "access_denied")
}

func TestBeefTVAuthExpiredPoll(t *testing.T) {
	setupDesktopAuthTestDB(t)
	start := startBeefTVAuthForTest(t, "MacBook")
	if err := model.DB.Model(&model.DesktopAuthDevice{}).Where("user_code = ?", start.UserCode).Update("expires_time", common.GetTimestamp()-1).Error; err != nil {
		t.Fatalf("failed to expire BeefTV session: %v", err)
	}
	poll := pollBeefTVAuth(t, start.DeviceCode)
	assertDesktopAuthError(t, poll, http.StatusBadRequest, "expired_token")
}

func TestBeefTVAuthCancelDeletesMintedKeyAndIsIdempotent(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)
	start := startBeefTVAuthForTest(t, "MacBook")
	approveBeefTVAuth(t, start.UserCode, 1)
	assertDesktopAuthTokenCount(t, db, 1)

	first := cancelBeefTVAuth(t, start.DeviceCode)
	if first.Code != http.StatusOK {
		t.Fatalf("expected cancel 200, got %d: %s", first.Code, first.Body.String())
	}
	assertDesktopAuthTokenCount(t, db, 0)

	second := cancelBeefTVAuth(t, start.DeviceCode)
	if second.Code != http.StatusOK {
		t.Fatalf("expected repeated cancel 200, got %d: %s", second.Code, second.Body.String())
	}

	poll := pollBeefTVAuth(t, start.DeviceCode)
	assertDesktopAuthError(t, poll, http.StatusBadRequest, "access_denied")
}

func TestBeefTVAuthCancelAfterCompleteIsRejected(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)
	start := startBeefTVAuthForTest(t, "MacBook")
	approveBeefTVAuth(t, start.UserCode, 1)
	if rec := completeBeefTVAuth(t, start.DeviceCode); rec.Code != http.StatusOK {
		t.Fatalf("expected complete 200, got %d: %s", rec.Code, rec.Body.String())
	}
	cancel := cancelBeefTVAuth(t, start.DeviceCode)
	assertDesktopAuthError(t, cancel, http.StatusBadRequest, "invalid_request")
	assertDesktopAuthTokenCount(t, db, 1)
}

func TestBeefTVAuthCrossClientPollRejected(t *testing.T) {
	setupDesktopAuthTestDB(t)
	start := startBeefTVAuthForTest(t, "MacBook")
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/token", map[string]any{
		"client_id":   "unsupported-desktop-client",
		"device_code": start.DeviceCode,
	}, 1)
	ctx.Request.Host = "beefapi.test"
	PollDesktopAuthToken(ctx)
	assertDesktopAuthError(t, recorder, http.StatusBadRequest, "invalid_client")
}

func TestBeefTVAuthCrossAccountApproveRejected(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	if err := db.Create(&model.User{
		Id:       2,
		Username: "other-user",
		Email:    "other@example.com",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
		AffCode:  "other1",
	}).Error; err != nil {
		t.Fatalf("failed to create second user: %v", err)
	}
	start := startBeefTVAuthForTest(t, "MacBook")
	approveBeefTVAuth(t, start.UserCode, 1)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/session", map[string]any{
		"user_code": start.UserCode,
	}, 2)
	ctx.Request.Host = enterpriseAuthHost
	ctx.Set("role", common.RoleCommonUser)
	ApproveDesktopAuth(ctx)
	assertDesktopAuthError(t, recorder, http.StatusBadRequest, "invalid_request")
}

func TestBeefTVAuthZeroBalanceStillConnects(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)
	if err := db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: 0}).Error; err != nil {
		t.Fatalf("failed to seed zero enterprise wallet: %v", err)
	}
	start := startBeefTVAuthForTest(t, "MacBook")
	approveBeefTVAuth(t, start.UserCode, 1)
	poll := pollBeefTVAuth(t, start.DeviceCode)
	if poll.Code != http.StatusOK {
		t.Fatalf("zero balance should still connect, got %d: %s", poll.Code, poll.Body.String())
	}
	token := decodeBeefTVToken(t, poll)
	assertBeefTVTokenPayload(t, token)
}

func TestBeefTVAuthSessionIncludesAccountAndMarket(t *testing.T) {
	setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)
	start := startBeefTVAuthForTest(t, "Studio")

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/oauth/device/session?user_code="+start.UserCode, nil, 1)
	ctx.Request.Host = enterpriseAuthHost
	GetDesktopAuthSession(ctx)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected session 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	response := beefTVSessionResponse{}
	if err := common.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode BeefTV session: %v", err)
	}
	if response.ClientId != desktopAuthBeefTVClientID || response.Market != service.SiteMarketEnterprise || response.Hostname != "Studio" {
		t.Fatalf("unexpected BeefTV session: %+v", response)
	}
	if response.Account.Id != 1 || response.Account.Email != "desktop@example.com" || response.Account.DisplayName != "企业用户" {
		t.Fatalf("unexpected session account: %+v", response.Account)
	}
	if strings.Contains(recorder.Body.String(), start.DeviceCode) {
		t.Fatalf("session leaked device code")
	}
}

func TestBeefTVConnectionGetAndRevoke(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)
	start := startBeefTVAuthForTest(t, "MacBook")
	approveBeefTVAuth(t, start.UserCode, 1)
	token := decodeBeefTVToken(t, pollBeefTVAuth(t, start.DeviceCode))
	if rec := completeBeefTVAuth(t, start.DeviceCode); rec.Code != http.StatusOK {
		t.Fatalf("expected complete 200, got %d: %s", rec.Code, rec.Body.String())
	}

	getCtx, getRecorder := newAuthenticatedContext(t, http.MethodGet, "/v1/beeftv/connection", nil, 1)
	getCtx.Request.Host = enterpriseAuthHost
	getCtx.Set("token_id", token.TokenID)
	GetBeefTVConnection(getCtx)
	if getRecorder.Code != http.StatusOK {
		t.Fatalf("expected connection 200, got %d: %s", getRecorder.Code, getRecorder.Body.String())
	}
	if strings.Contains(getRecorder.Body.String(), token.APIKey) || strings.Contains(getRecorder.Body.String(), strings.TrimPrefix(token.APIKey, "sk-")) {
		t.Fatalf("connection response leaked raw key")
	}

	revokeCtx, revokeRecorder := newAuthenticatedContext(t, http.MethodDelete, "/v1/beeftv/connection", nil, 1)
	revokeCtx.Request.Host = enterpriseAuthHost
	revokeCtx.Set("token_id", token.TokenID)
	RevokeBeefTVConnection(revokeCtx)
	if revokeRecorder.Code != http.StatusNoContent {
		t.Fatalf("expected revoke 204, got %d: %s", revokeRecorder.Code, revokeRecorder.Body.String())
	}
	assertDesktopAuthTokenCount(t, db, 0)

	var device model.DesktopAuthDevice
	if err := db.Unscoped().First(&device, "user_code = ?", start.UserCode).Error; err != nil {
		t.Fatalf("revocation dropped device provenance: %v", err)
	}
}

func TestBeefTVConnectionRejectsGenericEnterpriseToken(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)
	if err := db.Create(&model.Token{
		Id:             9,
		UserId:         1,
		Key:            "manualenterprisetoken",
		Name:           "manual",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}).Error; err != nil {
		t.Fatalf("failed to create generic enterprise token: %v", err)
	}

	ctx, recorder := newAuthenticatedContext(t, http.MethodDelete, "/v1/beeftv/connection", nil, 1)
	ctx.Request.Host = enterpriseAuthHost
	ctx.Set("token_id", 9)
	RevokeBeefTVConnection(ctx)
	assertDesktopAuthError(t, recorder, http.StatusForbidden, "desktop_token_required")
	if err := db.First(&model.Token{}, 9).Error; err != nil {
		t.Fatalf("generic token was deleted: %v", err)
	}
}

func TestBeefTVUnackedKeyExpiresWithoutNewStart(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)
	start := startBeefTVAuthForTest(t, "MacBook")
	approveBeefTVAuth(t, start.UserCode, 1)
	token := decodeBeefTVToken(t, pollBeefTVAuth(t, start.DeviceCode))
	rawKey := strings.TrimPrefix(token.APIKey, "sk-")
	if _, err := model.ValidateUserToken(rawKey); err != nil {
		t.Fatalf("unacked key should work before session expiry: %v", err)
	}
	if err := db.Model(&model.DesktopAuthDevice{}).Where("user_code = ?", start.UserCode).Update("expires_time", common.GetTimestamp()-1).Error; err != nil {
		t.Fatalf("failed to expire BeefTV session: %v", err)
	}
	if _, err := model.ValidateUserToken(rawKey); !errors.Is(err, model.ErrTokenInvalid) {
		t.Fatalf("unacked key must die with the session without a new Start, got %v", err)
	}
	poll := pollBeefTVAuth(t, start.DeviceCode)
	assertDesktopAuthError(t, poll, http.StatusBadRequest, "expired_token")
	if _, err := model.ValidateUserToken(rawKey); !errors.Is(err, model.ErrTokenInvalid) {
		t.Fatalf("poll after expiry must not revive the key, got %v", err)
	}
}

func TestBeefTVAckedKeyRemainsUsableAfterSessionDeadline(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)
	start := startBeefTVAuthForTest(t, "MacBook")
	approveBeefTVAuth(t, start.UserCode, 1)
	token := decodeBeefTVToken(t, pollBeefTVAuth(t, start.DeviceCode))
	if rec := completeBeefTVAuth(t, start.DeviceCode); rec.Code != http.StatusOK {
		t.Fatalf("expected complete 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if err := db.Model(&model.DesktopAuthDevice{}).Where("user_code = ?", start.UserCode).Update("expires_time", common.GetTimestamp()-1).Error; err != nil {
		t.Fatalf("failed to expire original session: %v", err)
	}
	rawKey := strings.TrimPrefix(token.APIKey, "sk-")
	if _, err := model.ValidateUserToken(rawKey); err != nil {
		t.Fatalf("ACK'd key must remain usable after the original session deadline: %v", err)
	}
}

func TestBeefTVExpiredUnackedSessionDeletesMintedKey(t *testing.T) {
	db := setupDesktopAuthTestDB(t)
	seedBeefTVUserProfile(t)
	start := startBeefTVAuthForTest(t, "MacBook")
	approveBeefTVAuth(t, start.UserCode, 1)
	assertDesktopAuthTokenCount(t, db, 1)
	if err := db.Model(&model.DesktopAuthDevice{}).Where("user_code = ?", start.UserCode).Update("expires_time", common.GetTimestamp()-1).Error; err != nil {
		t.Fatalf("failed to expire approved BeefTV session: %v", err)
	}
	if err := model.DeleteExpiredDesktopAuthDevices(common.GetTimestamp()); err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}
	assertDesktopAuthTokenCount(t, db, 0)
}

func TestBeefTVCompleteRejectedForUnsupportedClient(t *testing.T) {
	setupDesktopAuthTestDB(t)
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/complete", map[string]any{
		"client_id":   "unsupported-desktop-client",
		"device_code": "any-device-code",
	}, 1)
	CompleteDesktopAuth(ctx)
	assertDesktopAuthError(t, recorder, http.StatusBadRequest, "invalid_client")
}

func seedBeefTVUserProfile(t *testing.T) {
	t.Helper()
	if err := model.DB.Model(&model.User{}).Where("id = ?", 1).Updates(map[string]any{
		"display_name": "企业用户",
	}).Error; err != nil {
		t.Fatalf("failed to seed BeefTV user profile: %v", err)
	}
}

func startBeefTVAuthForTest(t *testing.T, hostname string) desktopStartResponse {
	t.Helper()
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/code", map[string]any{
		"client_id":      desktopAuthBeefTVClientID,
		"client_version": "1.0.0",
		"hostname":       hostname,
		"scope":          desktopAuthScope,
	}, 1)
	ctx.Request.Host = enterpriseAuthHost
	StartDesktopAuth(ctx)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected BeefTV start 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	response := desktopStartResponse{}
	if err := common.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode BeefTV start: %v", err)
	}
	return response
}

func approveBeefTVAuth(t *testing.T, userCode string, userID int) {
	t.Helper()
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/session", map[string]any{
		"user_code": userCode,
	}, userID)
	ctx.Request.Host = enterpriseAuthHost
	ctx.Set("role", common.RoleCommonUser)
	ApproveDesktopAuth(ctx)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected BeefTV approve 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
}

func pollBeefTVAuth(t *testing.T, deviceCode string) *httptest.ResponseRecorder {
	t.Helper()
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/token", map[string]any{
		"client_id":   desktopAuthBeefTVClientID,
		"device_code": deviceCode,
	}, 1)
	ctx.Request.Host = enterpriseAuthHost
	PollDesktopAuthToken(ctx)
	return recorder
}

func completeBeefTVAuth(t *testing.T, deviceCode string) *httptest.ResponseRecorder {
	t.Helper()
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/complete", map[string]any{
		"client_id":   desktopAuthBeefTVClientID,
		"device_code": deviceCode,
	}, 1)
	ctx.Request.Host = enterpriseAuthHost
	CompleteDesktopAuth(ctx)
	return recorder
}

func cancelBeefTVAuth(t *testing.T, deviceCode string) *httptest.ResponseRecorder {
	t.Helper()
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/device/cancel", map[string]any{
		"client_id":   desktopAuthBeefTVClientID,
		"device_code": deviceCode,
	}, 1)
	ctx.Request.Host = enterpriseAuthHost
	CancelDesktopAuth(ctx)
	return recorder
}

func decodeBeefTVToken(t *testing.T, recorder *httptest.ResponseRecorder) beefTVTokenResponse {
	t.Helper()
	response := beefTVTokenResponse{}
	if err := common.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode BeefTV token: %v", err)
	}
	return response
}

func assertBeefTVTokenPayload(t *testing.T, response beefTVTokenResponse) {
	t.Helper()
	if !strings.HasPrefix(response.APIKey, "sk-") {
		t.Fatalf("expected sk-prefixed key")
	}
	if response.BaseURL != "https://enterprise.beefapi.com/v1" {
		t.Fatalf("unexpected BeefTV base URL: %q", response.BaseURL)
	}
	if response.Market != service.SiteMarketEnterprise || response.Group != service.EnterpriseUserGroup {
		t.Fatalf("unexpected BeefTV market/group: %+v", response)
	}
	if response.TokenID == 0 || response.Account.Id != 1 || response.Account.Email != "desktop@example.com" {
		t.Fatalf("unexpected BeefTV account payload: %+v", response)
	}
	if response.KeyName != "BeefTV - MacBook" && !strings.HasPrefix(response.KeyName, "BeefTV - ") {
		t.Fatalf("unexpected BeefTV key name: %q", response.KeyName)
	}
}

func assertDesktopAuthError(t *testing.T, recorder *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	response := desktopErrorResponse{}
	if err := common.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode desktop auth error: %v", err)
	}
	if recorder.Code != status || response.Error != code {
		t.Fatalf("expected %s %d, got %d %+v", code, status, recorder.Code, response)
	}
}
