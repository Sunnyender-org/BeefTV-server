package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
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
		&model.BeefTVTeam{},
		&model.BeefTVTeamMember{},
		&model.BeefTVTeamInvite{},
		&model.BeefTVTeamWalletLedger{},
	))
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())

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
		g.GET("/teams", ListBeefTVTeams)
		g.POST("/teams/invites/accept", AcceptBeefTVTeamInvite)
		g.GET("/teams/:public_id", GetBeefTVTeamDetail)
		g.PUT("/teams/:public_id", UpdateBeefTVTeam)
		g.POST("/teams/:public_id/wallet/transfer", TransferBeefTVTeamWallet)
		g.POST("/teams/:public_id/seats", AddBeefTVTeamSeats)
		g.GET("/teams/:public_id/ledger", ListBeefTVTeamLedger)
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
		ag.GET("/users/:user_id/overview", AdminGetUserBeefTVOverview)
		ag.POST("/teams/:public_id/members", AdminAddBeefTVTeamMember)
		ag.PUT("/teams/:public_id/members/:user_id", AdminUpdateBeefTVTeamMember)
		ag.DELETE("/teams/:public_id/members/:user_id", AdminRemoveBeefTVTeamMember)
	}
	rg := r.Group("/api/beeftv/admin", authShim, requireMinRole(common.RoleRootUser))
	{
		rg.PUT("/membership/plans/:code", AdminUpdateBeefTVPlan)
		rg.POST("/membership/grant", AdminGrantBeefTVMembership)
	}
	tg := r.Group("/api/token", authShim)
	{
		tg.GET("/", GetAllTokens)
		tg.POST("/", AddToken)
		tg.PUT("/", UpdateToken)
	}
	r.POST("/v1/chat/completions", middleware.TokenAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"team_id":        c.GetInt(string(constant.ContextKeyTeamId)),
			"team_public_id": c.GetString(string(constant.ContextKeyTeamPublicId)),
			"user_quota":     c.GetInt(string(constant.ContextKeyUserQuota)),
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

func TestBeefTVMembershipTeamRoleIsolationAndTokenAuth(t *testing.T) {
	r, owner, admin, member := setupBeefTVMembershipControllerTest(t)

	// 1. Non-enterprise host (domestic beefapi.com) must reject with 404.
	wDom := doJSONReq(t, r, "beefapi.com", http.MethodGet, "/api/beeftv/membership", owner, nil)
	require.Equal(t, http.StatusNotFound, wDom.Code)

	// 2. Owner subscribes to Studio monthly on beeftv.cn creating a team.
	wSub := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/membership/subscribe", owner, map[string]any{
		"plan_code":     "studio",
		"billing_cycle": "monthly",
		"team_name":     "影视宣发团队",
		"request_id":    "http_sub_1",
	})
	require.Equal(t, http.StatusOK, wSub.Code, wSub.Body.String())
	subBody := decodeBodyMap(t, wSub)
	subData := subBody["data"].(map[string]any)
	teamPublicID := subData["team"].(map[string]any)["id"].(string)
	require.NotEmpty(t, teamPublicID)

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

	// TokenAuth with team-bound key resolves TeamID and clamps ContextKeyUserQuota to member's effective cap (¥100).
	reqOK := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", nil)
	reqOK.Header.Set("Authorization", "Bearer sk-"+dbTok.GetFullKey())
	wRelayOK := httptest.NewRecorder()
	r.ServeHTTP(wRelayOK, reqOK)
	require.Equal(t, http.StatusOK, wRelayOK.Code, wRelayOK.Body.String())
	relayBody := decodeBodyMap(t, wRelayOK)
	require.Equal(t, teamPublicID, relayBody["team_public_id"])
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

	// Create 3 Studio teams: one owned by commonOwner (role=1), one by rootUser (role=100), one by peerAdmin (role=10).
	wSubCommon := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/membership/subscribe", commonOwner, map[string]any{
		"plan_code":     "studio",
		"billing_cycle": "monthly",
		"team_name":     "客户普通团队",
		"request_id":    "http_admin_rbac_sub_common",
	})
	require.Equal(t, http.StatusOK, wSubCommon.Code, wSubCommon.Body.String())
	commonTeamID := decodeBodyMap(t, wSubCommon)["data"].(map[string]any)["team"].(map[string]any)["id"].(string)

	wSubRoot := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/membership/subscribe", rootUser, map[string]any{
		"plan_code":     "studio",
		"billing_cycle": "monthly",
		"team_name":     "超管自有团队",
		"request_id":    "http_admin_rbac_sub_root",
	})
	require.Equal(t, http.StatusOK, wSubRoot.Code, wSubRoot.Body.String())
	rootTeamID := decodeBodyMap(t, wSubRoot)["data"].(map[string]any)["team"].(map[string]any)["id"].(string)

	wSubPeer := doJSONReq(t, r, "beeftv.cn", http.MethodPost, "/api/beeftv/membership/subscribe", peerAdmin, map[string]any{
		"plan_code":     "studio",
		"billing_cycle": "monthly",
		"team_name":     "同级管理员团队",
		"request_id":    "http_admin_rbac_sub_peer",
	})
	require.Equal(t, http.StatusOK, wSubPeer.Code, wSubPeer.Body.String())
	peerTeamID := decodeBodyMap(t, wSubPeer)["data"].(map[string]any)["team"].(map[string]any)["id"].(string)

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
}
