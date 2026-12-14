package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func mintDesktopOAuthTokenForTest(t *testing.T, user *model.User, suffix string) (*model.Token, string) {
	t.Helper()
	tok := &model.Token{
		UserId:               user.Id,
		Key:                  "desktopkey" + suffix,
		Status:               common.TokenStatusEnabled,
		Name:                 "BeefTV - Mac",
		CreatedTime:          common.GetTimestamp(),
		AccessedTime:         common.GetTimestamp(),
		ExpiredTime:          -1,
		RemainQuota:          0,
		UnlimitedQuota:       true,
		Group:                service.EnterpriseUserGroup,
		SiteScope:            model.WalletMarketEnterprise,
		BeefTVDesktopManaged: true,
	}
	require.NoError(t, model.DB.Create(tok).Error)
	rawDeviceCode := "devcode_" + suffix
	dev := &model.DesktopAuthDevice{
		DeviceCodeHash: model.HashDesktopDeviceCode(rawDeviceCode),
		UserCode:       "CODE-" + suffix,
		ClientId:       desktopAuthBeefTVClientID,
		Market:         service.SiteMarketEnterprise,
		Status:         model.DesktopAuthStatusApproved,
		UserId:         user.Id,
		TokenId:        tok.Id,
		ExpiresTime:    common.GetTimestamp() + 3600,
		CreatedTime:    common.GetTimestamp(),
	}
	require.NoError(t, model.DB.Create(dev).Error)
	return tok, rawDeviceCode
}

func pollDesktopTokenForTest(t *testing.T, r *gin.Engine, rawDeviceCode string) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"client_id":   desktopAuthBeefTVClientID,
		"device_code": rawDeviceCode,
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/oauth/device/token", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return decodeBodyMap(t, w)
}

func TestDesktopConnectionAndTeamHeaderBillingIsolation(t *testing.T) {
	r, owner, admin, member := setupBeefTVMembershipControllerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.VideoSubmission{}, &model.VideoBatch{}, &model.ImageSubmission{}))

	// Register real desktop OAuth token, connection, upload eligibility, billing probe, and real GetMediaTask routes.
	r.POST("/api/oauth/device/token", PollDesktopAuthToken)
	r.GET("/v1/beeftv/connection", middleware.TokenAuth(), GetBeefTVConnection)
	r.POST("/v1/media/uploads", middleware.TokenAuth(), middleware.MediaReferenceUploadEligibility(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"ok":             true,
			"team_id":        common.GetContextKeyInt(c, constant.ContextKeyTeamId),
			"team_public_id": common.GetContextKeyString(c, constant.ContextKeyTeamPublicId),
			"user_quota":     common.GetContextKeyInt(c, constant.ContextKeyUserQuota),
		})
	})
	r.POST("/v1/test-billing-charge", middleware.TokenAuth(), func(c *gin.Context) {
		info := &relaycommon.RelayInfo{
			UserId:         c.GetInt("id"),
			TokenId:        c.GetInt("token_id"),
			TokenKey:       c.GetString("token_key"),
			TokenUnlimited: c.GetBool("token_unlimited_quota"),
			WalletMarket:   model.WalletMarketEnterprise,
			TeamID:         common.GetContextKeyInt(c, constant.ContextKeyTeamId),
			UsingGroup:     service.EnterpriseUserGroup,
		}
		sess, apiErr := service.NewBillingSession(c, info, 10*500000) // ¥10
		if apiErr != nil {
			c.JSON(apiErr.StatusCode, gin.H{"error": gin.H{"message": apiErr.Error(), "code": apiErr.GetErrorCode()}})
			return
		}
		require.NoError(t, sess.Settle(10*500000))
		c.JSON(http.StatusOK, gin.H{"billing_source": info.BillingSource, "team_id": info.TeamID})
	})
	r.GET("/v1/media/tasks/*task_ref", middleware.TokenAuth(), GetMediaTask)

	// Create Studio team owned by owner, fund ¥500 into team pool.
	teamPublicID := createPaidStudioTeamForTest(t, owner.Id, "视觉制作组", "WXMdesktopteam001")
	wXfer := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/"+teamPublicID+"/wallet/transfer", owner, map[string]any{
		"direction":  "to_team",
		"amount_cny": "500",
		"request_id": "desktop_test_tx_1",
	})
	require.Equal(t, http.StatusOK, wXfer.Code, wXfer.Body.String())

	// Invite admin (unlimited) and regular member (¥25 monthly limit; ¥0 personal balance initially).
	wInvAdmin := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/"+teamPublicID+"/invites", owner, map[string]any{
		"role":       "admin",
		"limit_mode": "unlimited",
	})
	require.Equal(t, http.StatusOK, wInvAdmin.Code, wInvAdmin.Body.String())
	adminInvCode := decodeBodyMap(t, wInvAdmin)["data"].(map[string]any)["invite_code"].(string)
	wJoinAdmin := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/invites/accept", admin, map[string]any{"invite_code": adminInvCode})
	require.Equal(t, http.StatusOK, wJoinAdmin.Code, wJoinAdmin.Body.String())

	wInv := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/"+teamPublicID+"/invites", owner, map[string]any{
		"role":            "member",
		"limit_mode":      "monthly",
		"spend_limit_cny": "25",
	})
	require.Equal(t, http.StatusOK, wInv.Code, wInv.Body.String())
	invCode := decodeBodyMap(t, wInv)["data"].(map[string]any)["invite_code"].(string)
	wJoin := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/invites/accept", member, map[string]any{"invite_code": invCode})
	require.Equal(t, http.StatusOK, wJoin.Code, wJoin.Body.String())

	ownerTok, ownerDevCode := mintDesktopOAuthTokenForTest(t, owner, "owner01")
	adminTok, adminDevCode := mintDesktopOAuthTokenForTest(t, admin, "admin01")
	memberTok, memberDevCode := mintDesktopOAuthTokenForTest(t, member, "member01")

	// 1. OAuth token delivery + GET /v1/beeftv/connection + GET /api/beeftv/teams/:id role-based visibility parity.
	ownerTokenResp := pollDesktopTokenForTest(t, r, ownerDevCode)
	ownerTokenTeams := ownerTokenResp["teams"].([]any)
	require.Len(t, ownerTokenTeams, 1)
	require.Equal(t, "500.00", ownerTokenTeams[0].(map[string]any)["team"].(map[string]any)["balance_cny"])
	ownerSelf := ownerTokenTeams[0].(map[string]any)["my_member"].(map[string]any)
	_, ownerHasSpendLimitCNY := ownerSelf["spend_limit_cny"]
	_, ownerHasRemainingCNY := ownerSelf["remaining_limit_cny"]
	require.False(t, ownerHasSpendLimitCNY, "unlimited member must not emit misleading spend_limit_cny=0.00")
	require.False(t, ownerHasRemainingCNY, "unlimited member must not emit remaining_limit_cny")

	wOwnerDetail := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamPublicID, owner, nil)
	require.Equal(t, http.StatusOK, wOwnerDetail.Code, wOwnerDetail.Body.String())
	require.Equal(t, "500.00", decodeBodyMap(t, wOwnerDetail)["data"].(map[string]any)["team"].(map[string]any)["balance_cny"])

	memberTokenResp := pollDesktopTokenForTest(t, r, memberDevCode)
	memberTokenTeamObj := memberTokenResp["teams"].([]any)[0].(map[string]any)["team"].(map[string]any)
	_, tokMemberHasQuota := memberTokenTeamObj["quota"]
	_, tokMemberHasBalanceCNY := memberTokenTeamObj["balance_cny"]
	require.False(t, tokMemberHasQuota, "OAuth token response must hide team quota from regular member")
	require.False(t, tokMemberHasBalanceCNY, "OAuth token response must hide team balance_cny from regular member")

	reqMemberConn := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/beeftv/connection", nil)
	reqMemberConn.Header.Set("Authorization", "Bearer sk-"+memberTok.GetFullKey())
	wMemberConn := httptest.NewRecorder()
	r.ServeHTTP(wMemberConn, reqMemberConn)
	require.Equal(t, http.StatusOK, wMemberConn.Code, wMemberConn.Body.String())
	memberTeamEntry := decodeBodyMap(t, wMemberConn)["teams"].([]any)[0].(map[string]any)
	memberTeamObj := memberTeamEntry["team"].(map[string]any)
	_, memberHasQuota := memberTeamObj["quota"]
	_, memberHasBalanceCNY := memberTeamObj["balance_cny"]
	require.False(t, memberHasQuota, "regular member must not receive team quota")
	require.False(t, memberHasBalanceCNY, "regular member must not receive team balance_cny")
	require.Equal(t, true, memberTeamObj["pool_has_balance"])
	memberSelf := memberTeamEntry["my_member"].(map[string]any)
	require.Equal(t, "25.00", memberSelf["spend_limit_cny"])
	require.Equal(t, "25.00", memberSelf["remaining_limit_cny"])
	require.Equal(t, "0.00", memberSelf["month_used_cny"])

	// Freeze admin -> frozen admin must NOT see team quota or balance_cny on OAuth token, /v1/beeftv/connection, OR /api/beeftv/teams/:id!
	wFreezeAdmin := doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/beeftv/teams/"+teamPublicID+"/members/"+strconv.Itoa(admin.Id), owner, map[string]any{"status": "frozen"})
	require.Equal(t, http.StatusOK, wFreezeAdmin.Code, wFreezeAdmin.Body.String())
	frozenAdminTokResp := pollDesktopTokenForTest(t, r, adminDevCode)
	frozenAdminTokTeam := frozenAdminTokResp["teams"].([]any)[0].(map[string]any)["team"].(map[string]any)
	_, faTokQuota := frozenAdminTokTeam["quota"]
	_, faTokBal := frozenAdminTokTeam["balance_cny"]
	require.False(t, faTokQuota, "frozen admin must not receive quota in OAuth token response")
	require.False(t, faTokBal, "frozen admin must not receive balance_cny in OAuth token response")

	reqFAConn := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/beeftv/connection", nil)
	reqFAConn.Header.Set("Authorization", "Bearer sk-"+adminTok.GetFullKey())
	wFAConn := httptest.NewRecorder()
	r.ServeHTTP(wFAConn, reqFAConn)
	require.Equal(t, http.StatusOK, wFAConn.Code, wFAConn.Body.String())
	faConnTeam := decodeBodyMap(t, wFAConn)["teams"].([]any)[0].(map[string]any)["team"].(map[string]any)
	_, faConnQuota := faConnTeam["quota"]
	_, faConnBal := faConnTeam["balance_cny"]
	require.False(t, faConnQuota, "frozen admin must not receive quota on /v1/beeftv/connection")
	require.False(t, faConnBal, "frozen admin must not receive balance_cny on /v1/beeftv/connection")

	wFADetail := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamPublicID, admin, nil)
	require.Equal(t, http.StatusOK, wFADetail.Code, wFADetail.Body.String())
	faDetailTeam := decodeBodyMap(t, wFADetail)["data"].(map[string]any)["team"].(map[string]any)
	_, faDetailQuota := faDetailTeam["quota"]
	_, faDetailBal := faDetailTeam["balance_cny"]
	require.False(t, faDetailQuota, "frozen admin must not receive quota on /api/beeftv/teams/:id")
	require.False(t, faDetailBal, "frozen admin must not receive balance_cny on /api/beeftv/teams/:id")

	// 2. Member has ¥0 personal balance: upload WITHOUT team header fails 402; WITH X-BeefTV-Team-ID succeeds!
	reqUpPersonal := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/uploads", nil)
	reqUpPersonal.Header.Set("Authorization", "Bearer sk-"+memberTok.GetFullKey())
	wUpPersonal := httptest.NewRecorder()
	r.ServeHTTP(wUpPersonal, reqUpPersonal)
	require.Equal(t, http.StatusPaymentRequired, wUpPersonal.Code, wUpPersonal.Body.String())

	reqUpTeam := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/uploads", nil)
	reqUpTeam.Header.Set("Authorization", "Bearer sk-"+memberTok.GetFullKey())
	reqUpTeam.Header.Set(constant.HeaderBeefTVTeamID, teamPublicID)
	wUpTeam := httptest.NewRecorder()
	r.ServeHTTP(wUpTeam, reqUpTeam)
	require.Equal(t, http.StatusOK, wUpTeam.Code, wUpTeam.Body.String())
	require.Equal(t, teamPublicID, decodeBodyMap(t, wUpTeam)["team_public_id"])

	// 3. Give member ¥100 personal balance, then charge ¥10 x 2 WITH X-BeefTV-Team-ID -> deducts team pool, leaves personal ¥100 untouched.
	require.NoError(t, model.IncreaseUserQuotaForMarket(member.Id, model.WalletMarketEnterprise, 100*500000))
	for range 2 {
		reqCharge := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/test-billing-charge", nil)
		reqCharge.Header.Set("Authorization", "Bearer sk-"+memberTok.GetFullKey())
		reqCharge.Header.Set(constant.HeaderBeefTVTeamID, teamPublicID)
		wCharge := httptest.NewRecorder()
		r.ServeHTTP(wCharge, reqCharge)
		require.Equal(t, http.StatusOK, wCharge.Code, wCharge.Body.String())
		require.Equal(t, service.BillingSourceTeam, decodeBodyMap(t, wCharge)["billing_source"])
	}
	personalAfterTeam, err := model.GetUserQuotaForMarket(member.Id, model.WalletMarketEnterprise, false)
	require.NoError(t, err)
	require.Equal(t, 100*500000, personalAfterTeam, "team-billed charges must never touch personal wallet")
	teamRow, err := model.GetBeefTVTeamByPublicID(teamPublicID)
	require.NoError(t, err)
	require.Equal(t, int64(480*500000), teamRow.Quota)

	// 4. Third ¥10 team charge exceeds member's ¥25 monthly limit (only ¥5 left) -> MUST reject with ZERO silent fallback to personal ¥100!
	reqOverLimit := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/test-billing-charge", nil)
	reqOverLimit.Header.Set("Authorization", "Bearer sk-"+memberTok.GetFullKey())
	reqOverLimit.Header.Set(constant.HeaderBeefTVTeamID, teamPublicID)
	wOverLimit := httptest.NewRecorder()
	r.ServeHTTP(wOverLimit, reqOverLimit)
	require.NotEqual(t, http.StatusOK, wOverLimit.Code, "exceeding member limit must fail instead of falling back to personal wallet")
	require.Contains(t, wOverLimit.Body.String(), "消费限额")
	personalAfterBlock, err := model.GetUserQuotaForMarket(member.Id, model.WalletMarketEnterprise, false)
	require.NoError(t, err)
	require.Equal(t, 100*500000, personalAfterBlock, "blocked team charge must not silently deduct personal wallet")

	// 5. Charge ¥10 WITHOUT X-BeefTV-Team-ID -> deducts personal wallet (¥90 left), leaves team pool ¥480 untouched.
	reqPersonalCharge := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/test-billing-charge", nil)
	reqPersonalCharge.Header.Set("Authorization", "Bearer sk-"+memberTok.GetFullKey())
	wPersonalCharge := httptest.NewRecorder()
	r.ServeHTTP(wPersonalCharge, reqPersonalCharge)
	require.Equal(t, http.StatusOK, wPersonalCharge.Code, wPersonalCharge.Body.String())
	require.Equal(t, service.BillingSourceWallet, decodeBodyMap(t, wPersonalCharge)["billing_source"])
	personalAfterPersonal, err := model.GetUserQuotaForMarket(member.Id, model.WalletMarketEnterprise, false)
	require.NoError(t, err)
	require.Equal(t, 90*500000, personalAfterPersonal)
	teamRowAfterPersonal, err := model.GetBeefTVTeamByPublicID(teamPublicID)
	require.NoError(t, err)
	require.Equal(t, int64(480*500000), teamRowAfterPersonal.Quota)

	// 6. Lower member monthly limit to ¥20 (already spent ¥20 -> ¥0 remaining) -> upload WITH X-BeefTV-Team-ID fails 402 with team-specific copy (even though personal has ¥90).
	wCap := doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/beeftv/teams/"+teamPublicID+"/members/"+strconv.Itoa(member.Id), owner, map[string]any{
		"limit_mode":      "monthly",
		"spend_limit_cny": "20",
	})
	require.Equal(t, http.StatusOK, wCap.Code, wCap.Body.String())
	reqUpExhausted := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/uploads", nil)
	reqUpExhausted.Header.Set("Authorization", "Bearer sk-"+memberTok.GetFullKey())
	reqUpExhausted.Header.Set(constant.HeaderBeefTVTeamID, teamPublicID)
	wUpExhausted := httptest.NewRecorder()
	r.ServeHTTP(wUpExhausted, reqUpExhausted)
	require.Equal(t, http.StatusPaymentRequired, wUpExhausted.Code, wUpExhausted.Body.String())
	require.Contains(t, wUpExhausted.Body.String(), "当前团队共享余额不足或已达到个人团队消费限额")

	// 7. Negative team pool balance (post-settlement debt) is preserved as signed CNY (e.g. "-12.50"), never silently clamped to "0.00",
	//    and causes exhausted-pool upload 402 even for an unlimited member who has ¥90 personal balance.
	wUnlim := doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/beeftv/teams/"+teamPublicID+"/members/"+strconv.Itoa(member.Id), owner, map[string]any{
		"limit_mode": "unlimited",
	})
	require.Equal(t, http.StatusOK, wUnlim.Code, wUnlim.Body.String())
	require.NoError(t, model.DB.Model(&model.BeefTVTeam{}).Where("id = ?", teamRow.ID).Update("quota", -6250000).Error) // -¥12.50
	reqOwnerNeg := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/beeftv/connection", nil)
	reqOwnerNeg.Header.Set("Authorization", "Bearer sk-"+ownerTok.GetFullKey())
	wOwnerNeg := httptest.NewRecorder()
	r.ServeHTTP(wOwnerNeg, reqOwnerNeg)
	require.Equal(t, http.StatusOK, wOwnerNeg.Code, wOwnerNeg.Body.String())
	ownerNegTeam := decodeBodyMap(t, wOwnerNeg)["teams"].([]any)[0].(map[string]any)["team"].(map[string]any)
	require.Equal(t, "-12.50", ownerNegTeam["balance_cny"])
	require.Equal(t, false, ownerNegTeam["pool_has_balance"])

	reqMemberUpNeg := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/uploads", nil)
	reqMemberUpNeg.Header.Set("Authorization", "Bearer sk-"+memberTok.GetFullKey())
	reqMemberUpNeg.Header.Set(constant.HeaderBeefTVTeamID, teamPublicID)
	wMemberUpNeg := httptest.NewRecorder()
	r.ServeHTTP(wMemberUpNeg, reqMemberUpNeg)
	require.Equal(t, http.StatusPaymentRequired, wMemberUpNeg.Code, wMemberUpNeg.Body.String())
	require.Contains(t, wMemberUpNeg.Body.String(), "当前团队共享余额不足")

	// 8. Real GetMediaTask route with persisted VideoSubmission + Task: freeze member, then verify polling WITHOUT X-BeefTV-Team-ID succeeds
	//    while polling WITH X-BeefTV-Team-ID is rejected (403).
	caller := service.MediaTaskCaller{UserID: member.Id, TokenID: memberTok.Id, Market: model.WalletMarketEnterprise, DesktopManaged: true}
	sub := &model.VideoSubmission{
		ID:             service.VideoSubmissionIdentity(caller, "video/team-inflight"),
		UserID:         member.Id,
		TokenID:        memberTok.Id,
		Market:         model.WalletMarketEnterprise,
		PublicTaskID:   "task_team_inflight_1",
		State:          "accepted",
		RequestedCount: 1,
		ReservedQuota:  5 * 500000,
		CreatedAt:      time.Now().Unix(),
	}
	asyncTask := &model.Task{
		TaskID:    sub.PublicTaskID,
		UserId:    member.Id,
		Platform:  model.DoubaoVideoTaskPlatform(),
		Quota:     5 * 500000,
		Status:    model.TaskStatusInProgress,
		CreatedAt: time.Now().Unix(),
		PrivateData: model.TaskPrivateData{
			TokenId:           memberTok.Id,
			WalletMarket:      model.WalletMarketEnterprise,
			VideoSubmissionID: sub.ID,
			TeamID:            teamRow.ID,
			BillingSource:     service.BillingSourceTeam,
		},
	}
	require.NoError(t, model.DB.Create(asyncTask).Error)
	sub.TaskID = asyncTask.ID
	require.NoError(t, model.DB.Create(sub).Error)

	wFreeze := doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/beeftv/teams/"+teamPublicID+"/members/"+strconv.Itoa(member.Id), owner, map[string]any{"status": "frozen"})
	require.Equal(t, http.StatusOK, wFreeze.Code, wFreeze.Body.String())

	reqPollWithTeam := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/media/tasks/video/team-inflight?media_type=video", nil)
	reqPollWithTeam.Header.Set("Authorization", "Bearer sk-"+memberTok.GetFullKey())
	reqPollWithTeam.Header.Set(constant.HeaderBeefTVTeamID, teamPublicID)
	wPollWithTeam := httptest.NewRecorder()
	r.ServeHTTP(wPollWithTeam, reqPollWithTeam)
	require.Equal(t, http.StatusForbidden, wPollWithTeam.Code)

	reqPollNoTeam := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/media/tasks/video/team-inflight?media_type=video", nil)
	reqPollNoTeam.Header.Set("Authorization", "Bearer sk-"+memberTok.GetFullKey())
	wPollNoTeam := httptest.NewRecorder()
	r.ServeHTTP(wPollNoTeam, reqPollNoTeam)
	require.Equal(t, http.StatusOK, wPollNoTeam.Code, wPollNoTeam.Body.String())
	pollBody := decodeBodyMap(t, wPollNoTeam)
	require.Equal(t, "video/team-inflight", pollBody["task_ref"])
	require.Equal(t, "in_progress", pollBody["status"])

	// 9. Disabled team rejects billable team charge with 403 and zero fallback to owner's personal balance.
	require.NoError(t, model.DB.Model(&model.BeefTVTeam{}).Where("id = ?", teamRow.ID).Updates(map[string]any{
		"status": model.BeefTVTeamStatusDisabled,
		"quota":  100 * 500000,
	}).Error)
	reqDisabled := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/test-billing-charge", nil)
	reqDisabled.Header.Set("Authorization", "Bearer sk-"+ownerTok.GetFullKey())
	reqDisabled.Header.Set(constant.HeaderBeefTVTeamID, teamPublicID)
	wDisabled := httptest.NewRecorder()
	r.ServeHTTP(wDisabled, reqDisabled)
	require.Equal(t, http.StatusForbidden, wDisabled.Code, wDisabled.Body.String())
}
