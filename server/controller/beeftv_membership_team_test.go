package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBeefTVMembershipControllerTest(t *testing.T) (*gin.Engine, *model.User, *model.User, *model.User) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")

	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevRedis := common.RedisEnabled
	prevQPU := common.QuotaPerUnit
	prevSQLite, prevMySQL, prevPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled = false
	common.QuotaPerUnit = 500000
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = true, false, false

	t.Cleanup(func() {
		model.DB, model.LOG_DB = prevDB, prevLogDB
		common.RedisEnabled = prevRedis
		common.QuotaPerUnit = prevQPU
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = prevSQLite, prevMySQL, prevPostgres
	})

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserWallet{},
		&model.Token{},
		&model.DesktopAuthDevice{},
		&model.Log{},
		&model.AnalyticsEvent{},
		&model.BeefTVMembershipPlan{},
		&model.BeefTVMembership{},
		&model.BeefTVMembershipOrder{},
		&model.BeefTVTeam{},
		&model.BeefTVTeamMember{},
		&model.BeefTVTeamInvite{},
		&model.BeefTVTeamWalletLedger{},
		&model.Option{},
		&model.CloudSyncBlob{},
		&model.CloudSyncCanvas{},
		&model.CloudSyncCanvasRevision{},
		&model.CloudSyncDownloadUsage{},
		&model.CloudSyncUserOverride{},
	))
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())
	require.NoError(t, model.EnsureCloudSyncSpaceIndexesWithDB(db))

	owner := &model.User{Username: "owner_u", DisplayName: "Owner", Email: "owner@beeftv.local", AffCode: "aff_owner", Password: "x", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	admin := &model.User{Username: "admin_u", DisplayName: "Admin", Email: "admin@beeftv.local", AffCode: "aff_admin", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	member := &model.User{Username: "member_u", DisplayName: "Member", Email: "member@beeftv.local", AffCode: "aff_member", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []*model.User{owner, admin, member} {
		require.NoError(t, db.Create(u).Error)
	}
	require.NoError(t, model.IncreaseUserQuotaForMarket(owner.Id, model.WalletMarketEnterprise, 2000*500000))

	r := gin.New()
	r.Use(middleware.SiteContext())
	// Test auth shim: passes user id and role via test headers.
	authShim := func(c *gin.Context) {
		var uid int
		fmt.Sscanf(c.GetHeader("X-Test-User-ID"), "%d", &uid)
		var role int
		fmt.Sscanf(c.GetHeader("X-Test-User-Role"), "%d", &role)
		if uid <= 0 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false})
			return
		}
		c.Set("id", uid)
		c.Set("role", role)
		c.Next()
	}

	g := r.Group("/api/beeftv", authShim)
	{
		g.GET("/membership", GetBeefTVMembership)
		g.POST("/membership/subscribe", SubscribeBeefTVMembership)
		g.GET("/membership/orders", ListBeefTVMembershipOrders)
		g.POST("/membership/orders/checkout", CreateBeefTVMembershipCheckout)
		g.POST("/membership/orders/reconcile", ReconcileBeefTVMembershipOrder)
		g.GET("/teams", ListBeefTVTeams)
		g.POST("/teams", CreateBeefTVTeam)
		g.POST("/teams/invites/accept", AcceptBeefTVTeamInvite)
		g.GET("/teams/:public_id", GetBeefTVTeamDetail)
		g.PUT("/teams/:public_id", UpdateBeefTVTeam)
		g.POST("/teams/:public_id/wallet/transfer", TransferBeefTVTeamWallet)
		g.POST("/teams/:public_id/seats", AddBeefTVTeamSeats)
		g.GET("/teams/:public_id/ledger", ListBeefTVTeamLedger)
		g.GET("/teams/:public_id/usage-logs", GetBeefTVTeamUsageLogs)
		g.GET("/teams/:public_id/invites", ListBeefTVTeamInvites)
		g.POST("/teams/:public_id/invites", CreateBeefTVTeamInvite)
		g.DELETE("/teams/:public_id/invites/:invite_id", RevokeBeefTVTeamInvite)
		g.PUT("/teams/:public_id/members/:user_id", UpdateBeefTVTeamMember)
		g.DELETE("/teams/:public_id/members/:user_id", RemoveBeefTVTeamMember)
	}
	requireMinRole := func(minRole int) gin.HandlerFunc {
		return func(c *gin.Context) {
			if c.GetInt("role") < minRole {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": "无权进行此操作，权限不足"})
				return
			}
			c.Next()
		}
	}
	ag := r.Group("/api/beeftv/admin", authShim, requireMinRole(common.RoleAdminUser))
	{
		ag.GET("/membership/plans", AdminListBeefTVPlans)
		ag.GET("/teams", AdminListBeefTVTeams)
		ag.GET("/teams/:public_id", AdminGetBeefTVTeamDetail)
		ag.GET("/users/:user_id/overview", AdminGetUserBeefTVOverview)
		ag.POST("/teams/:public_id/members", AdminAddBeefTVTeamMember)
		ag.PUT("/teams/:public_id/members/:user_id", AdminUpdateBeefTVTeamMember)
		ag.DELETE("/teams/:public_id/members/:user_id", AdminRemoveBeefTVTeamMember)
		ag.GET("/cloud-sync/overview", AdminGetCloudSyncOverview)
	}
	rg := r.Group("/api/beeftv/admin", authShim, requireMinRole(common.RoleRootUser))
	{
		rg.PUT("/membership/plans/:code", AdminUpdateBeefTVPlan)
		rg.POST("/membership/grant", AdminGrantBeefTVMembership)
		rg.PUT("/teams/:public_id", AdminUpdateBeefTVTeam)
		rg.PUT("/users/:user_id/cloud-sync-override", AdminSetUserCloudSyncOverride)
		rg.PUT("/cloud-sync/config", AdminUpdateCloudSyncConfig)
		rg.POST("/cloud-sync/gc", AdminRunCloudSyncGC)
	}
	tg := r.Group("/api/token", authShim)
	{
		tg.GET("/", GetAllTokens)
		tg.POST("/", AddToken)
		tg.PUT("/", UpdateToken)
	}
	r.POST("/v1/chat/completions", middleware.TokenAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"team_id":         c.GetInt(string(constant.ContextKeyTeamId)),
			"excluded_models": common.GetContextKeyStringSlice(c, constant.ContextKeyTeamExcludedModels),
			"team_public_id":  c.GetString(string(constant.ContextKeyTeamPublicId)),
			"user_quota":      c.GetInt(string(constant.ContextKeyUserQuota)),
		})
	})

	return r, owner, admin, member
}

func doJSONReq(t *testing.T, r *gin.Engine, host, method, path string, u *model.User, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
	}
	req := httptest.NewRequest(method, "https://"+host+path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if u != nil {
		req.Header.Set("X-Test-User-ID", fmt.Sprintf("%d", u.Id))
		req.Header.Set("X-Test-User-Role", fmt.Sprintf("%d", u.Role))
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeBodyMap(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
	return out
}

func createPaidStudioTeamForTest(t *testing.T, ownerID int, teamName, tradeNo string) string {
	t.Helper()
	now := time.Now()
	quote, err := model.PrepareBeefTVMembershipOrderQuote(model.BeefTVMembershipOrderQuoteParams{
		UserID:       ownerID,
		Action:       model.BeefTVMembershipOrderActionSubscribe,
		PlanCode:     "studio",
		BillingCycle: "monthly",
		TeamName:     teamName,
	}, now)
	require.NoError(t, err)
	order := &model.BeefTVMembershipOrder{
		TradeNo:       tradeNo,
		UserID:        ownerID,
		Action:        quote.Action,
		PlanCode:      quote.PlanCode,
		PlanName:      quote.PlanName,
		BillingCycle:  quote.BillingCycle,
		TeamName:      quote.TeamName,
		ExtraSeats:    quote.ExtraSeats,
		AmountFen:     quote.AmountFen,
		Money:         float64(quote.AmountFen) / 100.0,
		PaymentMethod: PaymentMethodWeChatNative,
		Status:        common.TopUpStatusPending,
		EntryHost:     "beeftv.cn",
		ExpiresAt:     now.Add(3 * time.Minute).Unix(),
		CreateTime:    now.Unix(),
		UpdatedAt:     now.Unix(),
	}
	require.NoError(t, model.CreateBeefTVMembershipOrder(order))
	_, res, transitioned, err := model.CompleteBeefTVMembershipOrder(tradeNo, "wx_tx_"+tradeNo, quote.AmountFen, now)
	require.NoError(t, err)
	require.True(t, transitioned)
	require.NotNil(t, res)
	require.NotNil(t, res.Team)
	return res.Team.PublicID
}

func TestBeefTVMembershipTeamRoleIsolationAndTokenAuth(t *testing.T) {
	r, owner, admin, member := setupBeefTVMembershipControllerTest(t)

	// 1. Non-enterprise host (domestic beefapi.com) must reject with 404.
	wDom := doJSONReq(t, r, "beefapi.com", http.MethodGet, "/api/beeftv/membership", owner, nil)
	require.Equal(t, http.StatusNotFound, wDom.Code)

	// 2. Legacy wallet-deduct endpoint is retired (410 Gone) so membership never mixes with compute balance.
	wWalletSub := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/membership/subscribe", owner, map[string]any{
		"plan_code":     "studio",
		"billing_cycle": "monthly",
		"team_name":     "影视宣发团队",
	})
	require.Equal(t, http.StatusGone, wWalletSub.Code)

	// Provision Studio team via standalone direct payment order (compute wallet untouched).
	walletBefore, err := model.GetUserWalletForMarket(owner.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	teamPublicID := createPaidStudioTeamForTest(t, owner.Id, "影视宣发团队", "WXMteststudio00001")
	require.NotEmpty(t, teamPublicID)
	walletAfter, err := model.GetUserWalletForMarket(owner.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, walletBefore.Quota, walletAfter.Quota, "membership purchase must never touch compute wallet")
	require.Equal(t, http.StatusGone, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/"+teamPublicID+"/seats", owner, map[string]any{"add_seats": 1}).Code)

	// 3. Owner transfers ¥500 into team pool.
	wTx := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/"+teamPublicID+"/wallet/transfer", owner, map[string]any{
		"direction":  "to_team",
		"amount_cny": "500",
		"note":       "首批预算",
		"request_id": "http_tx_1",
	})
	require.Equal(t, http.StatusOK, wTx.Code, wTx.Body.String())

	// 4. Owner invites Admin and Member.
	wInvA := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/"+teamPublicID+"/invites", owner, map[string]any{
		"role": "admin", "max_uses": 1, "expires_hours": 168,
	})
	require.Equal(t, http.StatusOK, wInvA.Code, wInvA.Body.String())
	adminCode := decodeBodyMap(t, wInvA)["data"].(map[string]any)["invite_code"].(string)
	require.Equal(t, http.StatusOK, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/invites/accept", admin, map[string]any{"invite_code": adminCode}).Code)

	wInvM := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/"+teamPublicID+"/invites", admin, map[string]any{
		"role": "member", "limit_mode": "monthly", "spend_limit_cny": "100", "max_uses": 2, "expires_hours": 168,
	})
	require.Equal(t, http.StatusOK, wInvM.Code, wInvM.Body.String())
	memberCode := decodeBodyMap(t, wInvM)["data"].(map[string]any)["invite_code"].(string)
	require.Equal(t, http.StatusOK, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/invites/accept", member, map[string]any{"invite_code": memberCode}).Code)

	// 5. Role-based privacy isolation: regular member NEVER sees team cash quota, other members, invites, or ledger!
	wMemberDetail := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamPublicID, member, nil)
	require.Equal(t, http.StatusOK, wMemberDetail.Code, wMemberDetail.Body.String())
	memberDetail := decodeBodyMap(t, wMemberDetail)["data"].(map[string]any)
	memberTeamObj := memberDetail["team"].(map[string]any)
	require.Equal(t, true, memberTeamObj["pool_has_balance"])
	_, hasQuota := memberTeamObj["quota"]
	require.False(t, hasQuota, "regular member must not receive exact team cash quota")
	_, hasMembers := memberDetail["members"]
	require.False(t, hasMembers, "regular member must not receive team member roster")
	_, hasInvites := memberDetail["invites"]
	require.False(t, hasInvites, "regular member must not receive team invites")

	// Regular member gets 403 on ledger, invites, and wallet transfer.
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamPublicID+"/ledger", member, nil).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamPublicID+"/invites", member, nil).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/"+teamPublicID+"/wallet/transfer", member, map[string]any{"direction": "to_personal", "amount_cny": "10"}).Code)

	// Owner sees full team details including cash quota, members, invites, and ledger.
	wOwnerDetail := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamPublicID, owner, nil)
	require.Equal(t, http.StatusOK, wOwnerDetail.Code)
	ownerDetail := decodeBodyMap(t, wOwnerDetail)["data"].(map[string]any)
	require.EqualValues(t, 500*500000, ownerDetail["team"].(map[string]any)["quota"])
	require.Len(t, ownerDetail["members"].([]any), 3)

	// 6. Token creation with team_public_id, immutability on UpdateToken, and TokenAuth spoofing protection.
	wAddTok := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/token/", member, map[string]any{
		"name":            "团队渲染密钥",
		"unlimited_quota": true,
		"expired_time":    -1,
		"team_public_id":  teamPublicID,
	})
	require.Equal(t, http.StatusOK, wAddTok.Code, wAddTok.Body.String())
	tokID := int(decodeBodyMap(t, wAddTok)["data"].(map[string]any)["id"].(float64))

	// List tokens returns team_public_id & team_name populated.
	wListTok := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/token/", member, nil)
	require.Equal(t, http.StatusOK, wListTok.Code)
	items := decodeBodyMap(t, wListTok)["data"].(map[string]any)["items"].([]any)
	require.Len(t, items, 1)
	tokObj := items[0].(map[string]any)
	require.Equal(t, teamPublicID, tokObj["team_public_id"])
	require.Equal(t, "影视宣发团队", tokObj["team_name"])

	// UpdateToken cannot clear or mutate TeamID.
	wUpdTok := doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/token/", member, map[string]any{
		"id":              tokID,
		"name":            "改名后密钥",
		"unlimited_quota": true,
		"expired_time":    -1,
		"team_id":         0,
		"team_public_id":  "",
	})
	require.Equal(t, http.StatusOK, wUpdTok.Code, wUpdTok.Body.String())
	dbTok, err := model.GetTokenById(tokID)
	require.NoError(t, err)
	require.Greater(t, dbTok.TeamID, 0, "UpdateToken must preserve immutable team_id")

	memberPath := fmt.Sprintf("/api/beeftv/teams/%s/members/%d", teamPublicID, member.Id)
	change := map[string]any{"excluded_models": []string{" gpt-image-1 ", "gpt-image-1"}}
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPut, memberPath, member, change).Code)
	require.Equal(t, http.StatusBadRequest, doJSONReq(t, r, "beeftv.cn", http.MethodPut, memberPath, admin, map[string]any{"excluded_models": []string{" "}}).Code)
	require.Equal(t, http.StatusOK, doJSONReq(t, r, "beeftv.cn", http.MethodPut, memberPath, admin, change).Code)
	require.Equal(t, http.StatusOK, doJSONReq(t, r, "beeftv.cn", http.MethodPut, memberPath, owner, map[string]any{"status": "active"}).Code)
	detail := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamPublicID, owner, nil)
	require.Contains(t, detail.Body.String(), `"excluded_models":["gpt-image-1"]`)

	// TokenAuth with team-bound key resolves TeamID and clamps ContextKeyUserQuota to member's effective cap (¥100).
	reqOK := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", nil)
	reqOK.Header.Set("Authorization", "Bearer sk-"+dbTok.GetFullKey())
	wRelayOK := httptest.NewRecorder()
	r.ServeHTTP(wRelayOK, reqOK)
	require.Equal(t, http.StatusOK, wRelayOK.Code, wRelayOK.Body.String())
	relayBody := decodeBodyMap(t, wRelayOK)
	require.Equal(t, teamPublicID, relayBody["team_public_id"])
	require.Equal(t, []any{"gpt-image-1"}, relayBody["excluded_models"])
	require.EqualValues(t, 100*500000, relayBody["user_quota"])

	// Spoofing a conflicting X-BeefTV-Team-ID header on a team-bound key MUST be rejected with 403!
	reqSpoof := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", nil)
	reqSpoof.Header.Set("Authorization", "Bearer sk-"+dbTok.GetFullKey())
	reqSpoof.Header.Set(constant.HeaderBeefTVTeamID, "team_other_spoofed")
	wSpoof := httptest.NewRecorder()
	r.ServeHTTP(wSpoof, reqSpoof)
	require.Equal(t, http.StatusForbidden, wSpoof.Code, wSpoof.Body.String())

	// Personal enterprise key + valid X-BeefTV-Team-ID works for active member, and fails with 403 once member is frozen.
	wAddPersonal := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/token/", member, map[string]any{
		"name": "个人企业密钥", "unlimited_quota": true, "expired_time": -1,
	})
	require.Equal(t, http.StatusOK, wAddPersonal.Code)
	personalTokID := int(decodeBodyMap(t, wAddPersonal)["data"].(map[string]any)["id"].(float64))
	personalTok, err := model.GetTokenById(personalTokID)
	require.NoError(t, err)

	reqHdr := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", nil)
	reqHdr.Header.Set("Authorization", "Bearer sk-"+personalTok.GetFullKey())
	reqHdr.Header.Set(constant.HeaderBeefTVTeamID, teamPublicID)
	wHdr := httptest.NewRecorder()
	r.ServeHTTP(wHdr, reqHdr)
	require.Equal(t, http.StatusOK, wHdr.Code, wHdr.Body.String())
	require.Equal(t, []any{"gpt-image-1"}, decodeBodyMap(t, wHdr)["excluded_models"])
	personalReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", nil)
	personalReq.Header.Set("Authorization", "Bearer sk-"+personalTok.GetFullKey())
	personalResp := httptest.NewRecorder()
	r.ServeHTTP(personalResp, personalReq)
	require.Equal(t, http.StatusOK, personalResp.Code)
	require.Empty(t, decodeBodyMap(t, personalResp)["excluded_models"])

	// Freeze member via admin endpoint -> TokenAuth immediately rejects team requests with 403!
	wFreeze := doJSONReq(t, r, "beeftv.cn", http.MethodPut, fmt.Sprintf("/api/beeftv/teams/%s/members/%d", teamPublicID, member.Id), admin, map[string]any{
		"status": "frozen",
	})
	require.Equal(t, http.StatusOK, wFreeze.Code, wFreeze.Body.String())

	reqFrozen := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", nil)
	reqFrozen.Header.Set("Authorization", "Bearer sk-"+dbTok.GetFullKey())
	wFrozen := httptest.NewRecorder()
	r.ServeHTTP(wFrozen, reqFrozen)
	require.Equal(t, http.StatusForbidden, wFrozen.Code, wFrozen.Body.String())

	// Suspension is reversible. Revocation must be explicit and cannot be undone.
	active := map[string]any{"status": "active"}
	require.Equal(t, http.StatusOK, doJSONReq(t, r, "beeftv.cn", http.MethodPut, memberPath, admin, active).Code)
	wResumed := httptest.NewRecorder()
	r.ServeHTTP(wResumed, reqFrozen.Clone(reqFrozen.Context()))
	require.Equal(t, http.StatusOK, wResumed.Code, wResumed.Body.String())

	revoke := map[string]any{"status": "revoked"}
	require.Equal(t, http.StatusBadRequest, doJSONReq(t, r, "beeftv.cn", http.MethodPut, memberPath, owner, revoke).Code)
	revoke["confirm_revocation"] = true
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPut, memberPath, member, revoke).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPut, memberPath, admin, revoke).Code)
	ownerPath := fmt.Sprintf("/api/beeftv/teams/%s/members/%d", teamPublicID, owner.Id)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPut, ownerPath, owner, revoke).Code)
	result := doJSONReq(t, r, "beeftv.cn", http.MethodPut, memberPath, owner, revoke)
	require.Equal(t, http.StatusOK, result.Code, result.Body.String())
	revoked := decodeBodyMap(t, result)["data"].(map[string]any)["member"].(map[string]any)
	require.Equal(t, "revoked", revoked["status"])
	require.Equal(t, false, revoked["cloud_sync_enabled"])
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPut, memberPath, owner, active).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamPublicID, member, nil).Code)
	wRevoked := httptest.NewRecorder()
	r.ServeHTTP(wRevoked, reqFrozen.Clone(reqFrozen.Context()))
	require.Equal(t, http.StatusForbidden, wRevoked.Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/invites/accept", member, map[string]any{"invite_code": memberCode}).Code)
	require.ErrorIs(t, model.AdminRemoveBeefTVTeamMember(common.RoleRootUser, teamPublicID, member.Id), model.ErrBeefTVTeamMemberNotFound)
	_, restoredMember, err := model.AdminAddBeefTVTeamMember(model.AdminAddBeefTVTeamMemberParams{
		ActorRole: common.RoleRootUser, TeamPublicID: teamPublicID, TargetUserID: member.Id, Role: model.BeefTVTeamRoleMember,
	}, time.Now())
	require.NoError(t, err)
	require.Equal(t, model.BeefTVTeamMemberStatusActive, restoredMember.Status)
	require.Empty(t, restoredMember.ExcludedModels)

	// Freeze admin via owner -> frozen admin IMMEDIATELY loses manager visibility (quota/members/invites stripped)!
	wFreezeAdmin := doJSONReq(t, r, "beeftv.cn", http.MethodPut, fmt.Sprintf("/api/beeftv/teams/%s/members/%d", teamPublicID, admin.Id), owner, map[string]any{
		"status": "frozen",
	})
	require.Equal(t, http.StatusOK, wFreezeAdmin.Code, wFreezeAdmin.Body.String())

	wFrozenAdminDetail := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamPublicID, admin, nil)
	require.Equal(t, http.StatusOK, wFrozenAdminDetail.Code)
	frozenAdminDetail := decodeBodyMap(t, wFrozenAdminDetail)["data"].(map[string]any)
	_, frozenAdminHasQuota := frozenAdminDetail["team"].(map[string]any)["quota"]
	require.False(t, frozenAdminHasQuota, "frozen admin must not receive exact team cash quota")
	_, frozenAdminHasMembers := frozenAdminDetail["members"]
	require.False(t, frozenAdminHasMembers, "frozen admin must not receive team member roster")
	_, frozenAdminHasInvites := frozenAdminDetail["invites"]
	require.False(t, frozenAdminHasInvites, "frozen admin must not receive team invites")

	// 7. Root admin live plan update and manual grant work cleanly.
	wPlanUpd := doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/beeftv/admin/membership/plans/pro", owner, map[string]any{
		"monthly_price_fen": 3500,
	})
	require.Equal(t, http.StatusOK, wPlanUpd.Code, wPlanUpd.Body.String())
	require.EqualValues(t, 3500, decodeBodyMap(t, wPlanUpd)["data"].(map[string]any)["plan"].(map[string]any)["monthly_price_fen"])

	wGrant := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/membership/grant", owner, map[string]any{
		"user_id":       member.Id,
		"plan_code":     "pro",
		"duration_days": 30,
	})
	require.Equal(t, http.StatusOK, wGrant.Code, wGrant.Body.String())
}

func TestAdminUserBeefTVTeamEndpointsAndRBAC(t *testing.T) {
	r, rootUser, commonOwner, commonUser := setupBeefTVMembershipControllerTest(t)
	require.NoError(t, model.IncreaseUserQuotaForMarket(commonOwner.Id, model.WalletMarketEnterprise, 2000*500000))

	// Create a site admin (role=10) and a peer site admin (role=10) to test RBAC hierarchy.
	siteAdmin := &model.User{Username: "site_admin_1", DisplayName: "SiteAdmin1", Email: "sa1@beeftv.local", AffCode: "aff_sa1", Password: "x", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	peerAdmin := &model.User{Username: "site_admin_2", DisplayName: "SiteAdmin2", Email: "sa2@beeftv.local", AffCode: "aff_sa2", Password: "x", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(siteAdmin).Error)
	require.NoError(t, model.DB.Create(peerAdmin).Error)
	require.NoError(t, model.IncreaseUserQuotaForMarket(peerAdmin.Id, model.WalletMarketEnterprise, 2000*500000))

	// Create 3 Studio teams via standalone paid orders: one owned by commonOwner (role=1), one by rootUser (role=100), one by peerAdmin (role=10).
	commonTeamID := createPaidStudioTeamForTest(t, commonOwner.Id, "客户普通团队", "WXMtestrbac000001")
	rootTeamID := createPaidStudioTeamForTest(t, rootUser.Id, "超管自有团队", "WXMtestrbac000002")
	peerTeamID := createPaidStudioTeamForTest(t, peerAdmin.Id, "同级管理员团队", "WXMtestrbac000003")

	// 1. Common user (role=1) is rejected on all /api/beeftv/admin/* endpoints with 403.
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/admin/teams", commonUser, nil).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodGet, fmt.Sprintf("/api/beeftv/admin/users/%d/overview", commonUser.Id), commonUser, nil).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/teams/"+commonTeamID+"/members", commonUser, map[string]any{"user_id": commonUser.Id}).Code)

	// 2. Site admin (role=10) CANNOT mutate plans or grant memberships (Root-only).
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/beeftv/admin/membership/plans/pro", siteAdmin, map[string]any{"monthly_price_fen": 100}).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/membership/grant", siteAdmin, map[string]any{"user_id": commonUser.Id, "plan_code": "pro", "duration_days": 30}).Code)

	// 3. Site admin (role=10) CANNOT inspect or modify Root or equal-level peer Admin accounts OR their teams!
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodGet, fmt.Sprintf("/api/beeftv/admin/users/%d/overview", rootUser.Id), siteAdmin, nil).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodGet, fmt.Sprintf("/api/beeftv/admin/users/%d/overview", peerAdmin.Id), siteAdmin, nil).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/teams/"+commonTeamID+"/members", siteAdmin, map[string]any{"user_id": peerAdmin.Id, "role": "member"}).Code)
	// Critical escalation check: Site admin CANNOT add a common user into a Root-owned or peer-Admin-owned team!
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/teams/"+rootTeamID+"/members", siteAdmin, map[string]any{"user_id": commonUser.Id, "role": "admin"}).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/teams/"+peerTeamID+"/members", siteAdmin, map[string]any{"user_id": commonUser.Id, "role": "member"}).Code)

	// Root adds commonUser into rootTeamID; SiteAdmin viewing commonUser overview must NOT see rootTeam cash quota and gets can_manage=false!
	require.Equal(t, http.StatusOK, doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/teams/"+rootTeamID+"/members", rootUser, map[string]any{"user_id": commonUser.Id, "role": "member"}).Code)
	wOvRedacted := doJSONReq(t, r, "beeftv.cn", http.MethodGet, fmt.Sprintf("/api/beeftv/admin/users/%d/overview", commonUser.Id), siteAdmin, nil)
	require.Equal(t, http.StatusOK, wOvRedacted.Code, wOvRedacted.Body.String())
	redactedTeams := decodeBodyMap(t, wOvRedacted)["data"].(map[string]any)["teams"].([]any)
	require.Len(t, redactedTeams, 1)
	redactedEntry := redactedTeams[0].(map[string]any)
	require.Equal(t, false, redactedEntry["can_manage"])
	_, leakedQuota := redactedEntry["team"].(map[string]any)["quota"]
	require.False(t, leakedQuota, "site admin must not see cash quota of a root-owned team")
	// Site admin cannot update or remove commonUser inside rootTeamID!
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPut, fmt.Sprintf("/api/beeftv/admin/teams/%s/members/%d", rootTeamID, commonUser.Id), siteAdmin, map[string]any{"role": "admin"}).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodDelete, fmt.Sprintf("/api/beeftv/admin/teams/%s/members/%d", rootTeamID, commonUser.Id), siteAdmin, nil).Code)

	// 4. Nonexistent target user returns 404; removing a non-member returns 404.
	require.Equal(t, http.StatusNotFound, doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/admin/users/999999/overview", rootUser, nil).Code)
	require.Equal(t, http.StatusNotFound, doJSONReq(t, r, "beeftv.cn", http.MethodDelete, fmt.Sprintf("/api/beeftv/admin/teams/%s/members/%d", commonTeamID, commonUser.Id), siteAdmin, nil).Code)

	// 5. Site admin (role=10) team listing ONLY includes lower-role-owned teams (never root/peer teams)!
	wTeams := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/admin/teams", siteAdmin, nil)
	require.Equal(t, http.StatusOK, wTeams.Code, wTeams.Body.String())
	teamItems := decodeBodyMap(t, wTeams)["data"].(map[string]any)["items"].([]any)
	require.Len(t, teamItems, 1)
	require.Equal(t, commonTeamID, teamItems[0].(map[string]any)["id"])

	// Site admin CAN fully manage commonUser inside commonTeamID!
	wAdd := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/teams/"+commonTeamID+"/members", siteAdmin, map[string]any{
		"user_id":         commonUser.Id,
		"role":            "member",
		"limit_mode":      "monthly",
		"spend_limit_cny": "200",
	})
	require.Equal(t, http.StatusOK, wAdd.Code, wAdd.Body.String())

	// Overview shows commonTeamID with can_manage=true & quota visible alongside redacted rootTeamID.
	wOv := doJSONReq(t, r, "beeftv.cn", http.MethodGet, fmt.Sprintf("/api/beeftv/admin/users/%d/overview", commonUser.Id), siteAdmin, nil)
	require.Equal(t, http.StatusOK, wOv.Code, wOv.Body.String())
	ovTeams := decodeBodyMap(t, wOv)["data"].(map[string]any)["teams"].([]any)
	require.Len(t, ovTeams, 2)

	// Update commonUser to team admin + frozen + ¥500 total cap inside commonTeamID.
	wUpd := doJSONReq(t, r, "beeftv.cn", http.MethodPut, fmt.Sprintf("/api/beeftv/admin/teams/%s/members/%d", commonTeamID, commonUser.Id), siteAdmin, map[string]any{
		"role":            "admin",
		"status":          "frozen",
		"limit_mode":      "total",
		"spend_limit_cny": "500",
	})
	require.Equal(t, http.StatusOK, wUpd.Code, wUpd.Body.String())
	updMember := decodeBodyMap(t, wUpd)["data"].(map[string]any)["member"].(map[string]any)
	require.Equal(t, "admin", updMember["role"])
	require.Equal(t, "frozen", updMember["status"])
	require.Equal(t, "total", updMember["limit_mode"])
	require.EqualValues(t, 500*500000, updMember["spend_limit_quota"])

	// Remove commonUser from commonTeamID.
	wDel := doJSONReq(t, r, "beeftv.cn", http.MethodDelete, fmt.Sprintf("/api/beeftv/admin/teams/%s/members/%d", commonTeamID, commonUser.Id), siteAdmin, nil)
	require.Equal(t, http.StatusOK, wDel.Code, wDel.Body.String())

	// 6. Root sees ALL 3 teams and CAN manage peerAdmin's membership across any team.
	wRootTeams := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/admin/teams", rootUser, nil)
	require.Equal(t, http.StatusOK, wRootTeams.Code)
	require.Len(t, decodeBodyMap(t, wRootTeams)["data"].(map[string]any)["items"].([]any), 3)

	wRootAddAdmin := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/teams/"+rootTeamID+"/members", rootUser, map[string]any{
		"user_id":    peerAdmin.Id,
		"role":       "admin",
		"limit_mode": "unlimited",
	})
	require.Equal(t, http.StatusOK, wRootAddAdmin.Code, wRootAddAdmin.Body.String())
	require.Equal(t, http.StatusOK, doJSONReq(t, r, "beeftv.cn", http.MethodGet, fmt.Sprintf("/api/beeftv/admin/users/%d/overview", peerAdmin.Id), rootUser, nil).Code)

	// 7. Root-only admin hub endpoints: team detail, team storage override, user storage override, cloud-sync overview/config/gc.
	wTeamDetail := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/admin/teams/"+rootTeamID, rootUser, nil)
	require.Equal(t, http.StatusOK, wTeamDetail.Code, wTeamDetail.Body.String())
	teamDetailData := decodeBodyMap(t, wTeamDetail)["data"].(map[string]any)
	require.NotNil(t, teamDetailData["cloud_sync"])
	require.NotNil(t, teamDetailData["members"])

	// Non-Root admin cannot view Root-owned team detail or call Root-only config/override writes.
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/admin/teams/"+rootTeamID, siteAdmin, nil).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/beeftv/admin/teams/"+rootTeamID, siteAdmin, map[string]any{"status": "disabled"}).Code)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/beeftv/admin/cloud-sync/config", siteAdmin, map[string]any{"access_mode": "open"}).Code)

	// Root updates team custom storage override (500 GiB) and user personal storage override (100 GiB).
	customTeamBytes := int64(500) << 30
	wUpdTeam := doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/beeftv/admin/teams/"+rootTeamID, rootUser, map[string]any{
		"custom_storage_limit_bytes": customTeamBytes,
	})
	require.Equal(t, http.StatusOK, wUpdTeam.Code, wUpdTeam.Body.String())
	require.EqualValues(t, customTeamBytes, decodeBodyMap(t, wUpdTeam)["data"].(map[string]any)["team"].(map[string]any)["custom_storage_limit_bytes"])

	customUserBytes := int64(100) << 30
	wUserOv := doJSONReq(t, r, "beeftv.cn", http.MethodPut, fmt.Sprintf("/api/beeftv/admin/users/%d/cloud-sync-override", commonUser.Id), rootUser, map[string]any{
		"custom_storage_limit_bytes": customUserBytes,
		"note":                       "VIP 定制",
	})
	require.Equal(t, http.StatusOK, wUserOv.Code, wUserOv.Body.String())
	require.EqualValues(t, customUserBytes, decodeBodyMap(t, wUserOv)["data"].(map[string]any)["cloud_sync"].(map[string]any)["storage_limit_bytes"])

	// Root updates cloud sync runtime config & runs GC.
	common.OptionMapRWMutex.Lock()
	prevOpt := common.OptionMap
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOpt
		common.OptionMapRWMutex.Unlock()
	})
	wCfg := doJSONReq(t, r, "beeftv.cn", http.MethodPut, "/api/beeftv/admin/cloud-sync/config", rootUser, map[string]any{
		"access_mode":           "allowlist",
		"allowlist_user_ids":    []int{rootUser.Id, commonUser.Id},
		"trash_retention_days":  2,
		"max_blob_mb":           600,
		"max_canvases_per_user": 300,
	})
	require.Equal(t, http.StatusOK, wCfg.Code, wCfg.Body.String())
	cfgView := decodeBodyMap(t, wCfg)["data"].(map[string]any)["config"].(map[string]any)
	require.Equal(t, "allowlist", cfgView["access_mode"])
	require.EqualValues(t, 2, cfgView["trash_retention_days"])
	require.EqualValues(t, 600, cfgView["max_blob_mb"])

	wGC := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/cloud-sync/gc", rootUser, nil)
	require.Equal(t, http.StatusOK, wGC.Code, wGC.Body.String())
}

func TestBeefTVFreeTeamCreateSeatToggleAndUsageLogsHTTP(t *testing.T) {
	r, owner, admin, member := setupBeefTVMembershipControllerTest(t)

	// 1. Free team creation via POST /api/beeftv/teams works for any signed-in user without Studio.
	wCreate := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams", owner, map[string]any{
		"name": "免费算力协作组",
	})
	require.Equal(t, http.StatusOK, wCreate.Code, wCreate.Body.String())
	createData := decodeBodyMap(t, wCreate)["data"].(map[string]any)
	teamID := createData["team"].(map[string]any)["id"].(string)
	require.Equal(t, model.BeefTVMembershipStatusNone, createData["membership"].(map[string]any)["status"])

	// 2. Invite & accept member + admin on the free team (no Studio required).
	wInv := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/"+teamID+"/invites", owner, map[string]any{
		"role":          "member",
		"limit_mode":    "unlimited",
		"max_uses":      5,
		"expires_hours": 24,
	})
	require.Equal(t, http.StatusOK, wInv.Code, wInv.Body.String())
	code := decodeBodyMap(t, wInv)["data"].(map[string]any)["invite_code"].(string)

	wJoinM := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/teams/invites/accept", member, map[string]any{
		"invite_code": code,
	})
	require.Equal(t, http.StatusOK, wJoinM.Code, wJoinM.Body.String())
	require.Equal(t, false, decodeBodyMap(t, wJoinM)["data"].(map[string]any)["my_member"].(map[string]any)["cloud_sync_enabled"])

	// Attempting to enable a cloud-sync seat on a free team returns 402 Payment Required.
	wSeatDenied := doJSONReq(t, r, "beeftv.cn", http.MethodPut, fmt.Sprintf("/api/beeftv/teams/%s/members/%d", teamID, member.Id), owner, map[string]any{
		"cloud_sync_enabled": true,
	})
	require.Equal(t, http.StatusPaymentRequired, wSeatDenied.Code, wSeatDenied.Body.String())

	// 3. Seed team-billed consume & refund logs (both via other["team_id"] and explicit TeamId) + a personal log.
	teamRow, err := model.GetBeefTVTeamByPublicID(teamID)
	require.NoError(t, err)
	nowUnix := time.Now().Unix()
	require.NoError(t, model.DB.Create(&model.Log{
		UserId:    owner.Id,
		TeamId:    teamRow.ID,
		Username:  owner.Username,
		CreatedAt: nowUnix - 100,
		Type:      model.LogTypeConsume,
		ModelName: "seedream-4-5",
		Quota:     200000, // ¥0.40
		Content:   "Owner 团队生图",
		Market:    model.WalletMarketEnterprise,
	}).Error)
	require.NoError(t, model.DB.Create(&model.Log{
		UserId:    member.Id,
		TeamId:    teamRow.ID,
		Username:  member.Username,
		CreatedAt: nowUnix - 60,
		Type:      model.LogTypeConsume,
		ModelName: "seedance-2-0",
		Quota:     500000, // ¥1.00
		Content:   "Member 团队生视频",
		Market:    model.WalletMarketEnterprise,
	}).Error)
	require.NoError(t, model.DB.Create(&model.Log{
		UserId:    member.Id,
		TeamId:    teamRow.ID,
		Username:  member.Username,
		CreatedAt: nowUnix - 30,
		Type:      model.LogTypeRefund,
		ModelName: "seedance-2-0",
		Quota:     100000, // -¥0.20 refund
		Content:   "Member 失败退费",
		Market:    model.WalletMarketEnterprise,
	}).Error)
	// Personal log (team_id=0) must never appear in team usage logs.
	require.NoError(t, model.DB.Create(&model.Log{
		UserId:    member.Id,
		TeamId:    0,
		Username:  member.Username,
		CreatedAt: nowUnix - 10,
		Type:      model.LogTypeConsume,
		ModelName: "personal-only-model",
		Quota:     999000,
		Market:    model.WalletMarketEnterprise,
	}).Error)

	// 4. Owner views all team usage logs -> 3 records, net_quota = 200000 + 500000 - 100000 = 600000 (¥1.20).
	wOwnerLogs := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamID+"/usage-logs", owner, nil)
	require.Equal(t, http.StatusOK, wOwnerLogs.Code, wOwnerLogs.Body.String())
	ownerLogsData := decodeBodyMap(t, wOwnerLogs)["data"].(map[string]any)
	require.Equal(t, true, ownerLogsData["can_view_all_members"])
	require.EqualValues(t, 3, ownerLogsData["total"])
	require.EqualValues(t, 600000, ownerLogsData["net_quota"])
	require.Equal(t, "1.20", ownerLogsData["net_cny"])
	require.NotContains(t, wOwnerLogs.Body.String(), "personal-only-model")

	summaryPath := "/api/beeftv/teams/" + teamID + "/usage-logs?summary_days="
	summary := doJSONReq(t, r, "beeftv.cn", http.MethodGet, summaryPath+"7", owner, nil)
	require.Equal(t, http.StatusOK, summary.Code, summary.Body.String())
	data := decodeBodyMap(t, summary)["data"].(map[string]any)
	var charged, refunded float64
	for _, item := range data["buckets"].([]any) {
		bucket := item.(map[string]any)
		charged += bucket["charged"].(float64)
		refunded += bucket["refunded"].(float64)
		require.Zero(t, (int64(bucket["day_start"].(float64))+8*3600)%86400)
	}
	require.EqualValues(t, 700000, charged)
	require.EqualValues(t, 100000, refunded)
	require.Equal(t, http.StatusForbidden, doJSONReq(t, r, "beeftv.cn", http.MethodGet, summaryPath+"30", member, nil).Code)
	require.Equal(t, http.StatusBadRequest, doJSONReq(t, r, "beeftv.cn", http.MethodGet, summaryPath+"90", owner, nil).Code)

	// Owner filters by member_user_id + model_name.
	wFiltered := doJSONReq(t, r, "beeftv.cn", http.MethodGet, fmt.Sprintf("/api/beeftv/teams/%s/usage-logs?member_user_id=%d&model_name=seedance", teamID, member.Id), owner, nil)
	require.Equal(t, http.StatusOK, wFiltered.Code, wFiltered.Body.String())
	filteredData := decodeBodyMap(t, wFiltered)["data"].(map[string]any)
	require.EqualValues(t, 2, filteredData["total"])
	require.EqualValues(t, 400000, filteredData["net_quota"])

	// 5. Regular member attempts to peek at owner via ?member_user_id=owner.Id -> STRICTLY scoped to member's own logs!
	wMemberLogs := doJSONReq(t, r, "beeftv.cn", http.MethodGet, fmt.Sprintf("/api/beeftv/teams/%s/usage-logs?member_user_id=%d", teamID, owner.Id), member, nil)
	require.Equal(t, http.StatusOK, wMemberLogs.Code, wMemberLogs.Body.String())
	memberLogsData := decodeBodyMap(t, wMemberLogs)["data"].(map[string]any)
	require.Equal(t, false, memberLogsData["can_view_all_members"])
	require.EqualValues(t, 2, memberLogsData["total"])
	require.EqualValues(t, 400000, memberLogsData["net_quota"])
	require.NotContains(t, wMemberLogs.Body.String(), "seedream-4-5")

	// 6. Outsider (admin, not in team) gets 403.
	wOutsiderLogs := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamID+"/usage-logs", admin, nil)
	require.Equal(t, http.StatusForbidden, wOutsiderLogs.Code)

	// 7. Grant Studio to this free team -> Owner can now toggle member's cloud_sync_enabled ON & OFF!
	wGrant := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/admin/membership/grant", owner, map[string]any{
		"owner_type":     "team",
		"team_public_id": teamID,
		"plan_code":      "studio",
		"duration_days":  30,
	})
	require.Equal(t, http.StatusOK, wGrant.Code, wGrant.Body.String())

	wSeatOn := doJSONReq(t, r, "beeftv.cn", http.MethodPut, fmt.Sprintf("/api/beeftv/teams/%s/members/%d", teamID, member.Id), owner, map[string]any{
		"cloud_sync_enabled": true,
	})
	require.Equal(t, http.StatusOK, wSeatOn.Code, wSeatOn.Body.String())
	require.Equal(t, true, decodeBodyMap(t, wSeatOn)["data"].(map[string]any)["member"].(map[string]any)["cloud_sync_enabled"])

	// Team detail reports member_count=2 and seat_used=2 (owner + member).
	wDet := doJSONReq(t, r, "beeftv.cn", http.MethodGet, "/api/beeftv/teams/"+teamID, owner, nil)
	require.Equal(t, http.StatusOK, wDet.Code, wDet.Body.String())
	detTeam := decodeBodyMap(t, wDet)["data"].(map[string]any)["team"].(map[string]any)
	require.EqualValues(t, 2, detTeam["member_count"])
	require.EqualValues(t, 2, detTeam["seat_used"])
	require.EqualValues(t, 2, detTeam["cloud_sync_seat_used"])
}

func TestBeefTVTeamExcludedModelsFilteredInCatalog(t *testing.T) {
	previousBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousSources := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousVideos := ratio_setting.VideoCatalogJSON()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupBeefTVControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}))
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	t.Cleanup(func() {
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error)
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Channel{}).Error)
		model.RefreshPricing()
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(previousSources))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateVideoCatalog(previousVideos))
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})

	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))
	s20 := ratio_setting.VideoTemplate("seedance")
	s20.ID, s20.Label = "seedance-2.0", "Seedance 2.0"
	s20.Resolutions = []string{"720p"}
	s20.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 40, Input: 24}}}
	rawVid, err := json.Marshal(map[string]ratio_setting.VideoModelSpec{"seedance-2.0": s20})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(rawVid)))
	s20Pricing := s20.Pricing
	zero := 0.0
	klingPrice := 0.5
	bookRaw, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		"deepseek-v4.1-flash": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 1, OutputCNY: 2, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
		"seedance-2.0":        {VideoPricing: &s20Pricing},
		"kling-v4-video":      {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &klingPrice}},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))
	channels := []struct {
		id     int
		chType int
		models string
	}{
		{951, constant.ChannelTypeVolcEngine, "deepseek-v4.1-flash,kling-v4-video"},
		{952, constant.ChannelTypeDoubaoVideo, "seedance-2.0"},
	}
	for _, chCfg := range channels {
		ch := &model.Channel{
			Id: chCfg.id, Type: chCfg.chType, Status: common.ChannelStatusEnabled,
			Group: ratio_setting.EnterpriseBillingGroup, Models: chCfg.models,
		}
		require.NoError(t, db.Create(ch).Error)
		for _, m := range strings.Split(chCfg.models, ",") {
			require.NoError(t, db.Create(&model.Ability{
				ChannelId: ch.Id, Group: ratio_setting.EnterpriseBillingGroup, Model: m, Enabled: true,
			}).Error)
		}
	}
	model.RefreshPricing()

	makeCtx := func(excluded []string) *gin.Context {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/models", nil)
		middleware.SiteContext()(c)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, ratio_setting.EnterpriseBillingGroup)
		if len(excluded) > 0 {
			common.SetContextKey(c, constant.ContextKeyTeamExcludedModels, excluded)
		}
		return c
	}

	cAll := makeCtx(nil)
	snapAll := getEnterpriseCatalogSnapshot(cAll)
	idsAll := make([]string, 0, len(snapAll.Models))
	for _, m := range snapAll.Models {
		idsAll = append(idsAll, m.Id)
	}
	require.Contains(t, idsAll, "deepseek-v4.1-flash")
	require.Contains(t, idsAll, "seedance-2.0")

	cExcluded := makeCtx([]string{"deepseek-v4.1-flash", "seedance-2.0", "kling-v4-video"})
	snapExcl := getEnterpriseCatalogSnapshot(cExcluded)
	idsExcl := make([]string, 0, len(snapExcl.Models))
	for _, m := range snapExcl.Models {
		idsExcl = append(idsExcl, m.Id)
	}
	require.NotContains(t, idsExcl, "deepseek-v4.1-flash")
	require.NotContains(t, idsExcl, "seedance-2.0")
	require.NotEqual(t, snapAll.ETag, snapExcl.ETag)

	// RetrieveModel should return 404 for excluded model in enterprise context.
	wRet := httptest.NewRecorder()
	cRet, _ := gin.CreateTestContext(wRet)
	cRet.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/models/deepseek-v4.1-flash", nil)
	middleware.SiteContext()(cRet)
	common.SetContextKey(cRet, constant.ContextKeyTokenGroup, ratio_setting.EnterpriseBillingGroup)
	common.SetContextKey(cRet, constant.ContextKeyTeamExcludedModels, []string{"deepseek-v4.1-flash"})
	cRet.Params = gin.Params{{Key: "model", Value: "deepseek-v4.1-flash"}}
	RetrieveModel(cRet, constant.ChannelTypeOpenAI)
	require.Equal(t, http.StatusNotFound, wRet.Code)

	// Video catalog endpoint (/v1/video-models) includes seedance-2.0 by default and omits it when excluded.
	recVidAll := httptest.NewRecorder()
	cVidAll, _ := gin.CreateTestContext(recVidAll)
	cVidAll.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/video-models", nil)
	middleware.SiteContext()(cVidAll)
	common.SetContextKey(cVidAll, constant.ContextKeyTokenGroup, ratio_setting.EnterpriseBillingGroup)
	ListVideoModels(cVidAll)
	require.Equal(t, http.StatusOK, recVidAll.Code)
	require.Contains(t, recVidAll.Body.String(), `"seedance-2.0"`)

	recVid := httptest.NewRecorder()
	cVid, _ := gin.CreateTestContext(recVid)
	cVid.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/video-models", nil)
	middleware.SiteContext()(cVid)
	common.SetContextKey(cVid, constant.ContextKeyTokenGroup, ratio_setting.EnterpriseBillingGroup)
	common.SetContextKey(cVid, constant.ContextKeyTeamExcludedModels, []string{"seedance-2.0"})
	ListVideoModels(cVid)
	require.Equal(t, http.StatusOK, recVid.Code)
	require.NotContains(t, recVid.Body.String(), `"seedance-2.0"`)

	// Kling preset eligibility rejects when all Kling models are excluded.
	cKling := makeCtx([]string{constant.KlingV4VideoModel, constant.KlingV4FlashVideoModel, constant.KlingImage40Model})
	_, _, kErr := resolveAuthorizedKlingPresetChannel(cKling, "elements")
	require.ErrorIs(t, kErr, model.ErrBeefTVTeamModelExcluded)
}
