package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const weChatTestToken = "wechat-aff-test-token"

func setupWeChatAuthTest(t *testing.T) (*gorm.DB, *gin.Engine) {
	t.Helper()
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}))
	setupAttributionFlags(t)

	ids := map[string]string{
		"valid":      "wx-stable-valid",
		"again":      "wx-stable-valid",
		"missing":    "wx-stable-missing",
		"unknown":    "wx-stable-unknown",
		"global":     "wx-stable-global",
		"enterprise": "wx-stable-enterprise",
		"lookup":     "wx-stable-lookup",
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/wechat/user" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != weChatTestToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		code := r.URL.Query().Get("code")
		wechatID, ok := ids[code]
		var body []byte
		var err error
		if !ok {
			body, err = common.Marshal(wechatLoginResponse{Success: false, Message: "验证码错误或已过期"})
		} else {
			body, err = common.Marshal(wechatLoginResponse{Success: true, Data: wechatID})
		}
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(upstream.Close)

	prevEnabled := common.WeChatAuthEnabled
	prevAddr := common.WeChatServerAddress
	prevToken := common.WeChatServerToken
	common.WeChatAuthEnabled = true
	common.WeChatServerAddress = upstream.URL
	common.WeChatServerToken = weChatTestToken
	t.Cleanup(func() {
		common.WeChatAuthEnabled = prevEnabled
		common.WeChatServerAddress = prevAddr
		common.WeChatServerToken = prevToken
	})

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	store := cookie.NewStore([]byte("wechat-aff-test-secret"))
	engine.Use(sessions.Sessions("session", store))
	engine.GET("/api/oauth/wechat", WeChatAuth)
	return db, engine
}

func requestWeChatAuth(t *testing.T, engine http.Handler, host, code, aff string) *httptest.ResponseRecorder {
	t.Helper()
	query := url.Values{}
	if code != "" {
		query.Set("code", code)
	}
	if aff != "" {
		query.Set("aff", aff)
	}
	path := "/api/oauth/wechat"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	req := httptest.NewRequest(http.MethodGet, "https://"+host+path, nil)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func TestWeChatAuthInvitationBinding(t *testing.T) {
	db, engine := setupWeChatAuthTest(t)
	inviter := model.User{Username: "wechat-inviter", AffCode: "WX1", Status: common.UserStatusEnabled}
	other := model.User{Username: "wechat-other", AffCode: "WX2", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&inviter).Error)
	require.NoError(t, db.Create(&other).Error)

	t.Run("valid code persists inviter and domestic rewards", func(t *testing.T) {
		recorder := requestWeChatAuth(t, engine, "beefapi.com", "valid", "  WX1  ")
		require.Equal(t, http.StatusOK, recorder.Code)
		resp := decodeEnvelope(t, recorder)
		require.True(t, resp.Success, resp.Message)

		var stored model.User
		require.NoError(t, db.Where("wechat_id = ?", "wx-stable-valid").First(&stored).Error)
		require.Equal(t, inviter.Id, stored.InviterId)
		require.Equal(t, 50, stored.Quota)

		var freshInviter model.User
		require.NoError(t, db.First(&freshInviter, inviter.Id).Error)
		require.Equal(t, 100, freshInviter.AffQuota)
	})

	t.Run("returning account keeps original inviter and rewards", func(t *testing.T) {
		recorder := requestWeChatAuth(t, engine, "beefapi.com", "again", other.AffCode)
		require.Equal(t, http.StatusOK, recorder.Code)
		require.True(t, decodeEnvelope(t, recorder).Success)

		var stored model.User
		require.NoError(t, db.Where("wechat_id = ?", "wx-stable-valid").First(&stored).Error)
		require.Equal(t, inviter.Id, stored.InviterId)
		require.Equal(t, 50, stored.Quota)

		var freshInviter model.User
		require.NoError(t, db.First(&freshInviter, inviter.Id).Error)
		require.Equal(t, 100, freshInviter.AffQuota)
		var freshOther model.User
		require.NoError(t, db.First(&freshOther, other.Id).Error)
		require.Zero(t, freshOther.AffQuota)
	})

	t.Run("missing code stays unbound", func(t *testing.T) {
		recorder := requestWeChatAuth(t, engine, "beefapi.com", "missing", "")
		require.True(t, decodeEnvelope(t, recorder).Success)
		var stored model.User
		require.NoError(t, db.Where("wechat_id = ?", "wx-stable-missing").First(&stored).Error)
		require.Zero(t, stored.InviterId)
	})

	t.Run("unknown code stays unbound", func(t *testing.T) {
		recorder := requestWeChatAuth(t, engine, "beefapi.com", "unknown", "NOTFOUND")
		require.True(t, decodeEnvelope(t, recorder).Success)
		var stored model.User
		require.NoError(t, db.Where("wechat_id = ?", "wx-stable-unknown").First(&stored).Error)
		require.Zero(t, stored.InviterId)
	})

	t.Run("empty code creates no user", func(t *testing.T) {
		var before int64
		require.NoError(t, db.Model(&model.User{}).Count(&before).Error)
		recorder := requestWeChatAuth(t, engine, "beefapi.com", "", "WX1")
		require.False(t, decodeEnvelope(t, recorder).Success)
		var after int64
		require.NoError(t, db.Model(&model.User{}).Count(&after).Error)
		require.Equal(t, before, after)
	})

	t.Run("upstream failure creates no user", func(t *testing.T) {
		var before int64
		require.NoError(t, db.Model(&model.User{}).Count(&before).Error)
		recorder := requestWeChatAuth(t, engine, "beefapi.com", "bad", "WX1")
		require.False(t, decodeEnvelope(t, recorder).Success)
		var after int64
		require.NoError(t, db.Model(&model.User{}).Count(&after).Error)
		require.Equal(t, before, after)
	})

	t.Run("global registration persists inviter without domestic bonus", func(t *testing.T) {
		recorder := requestWeChatAuth(t, engine, "global.beefapi.com", "global", inviter.AffCode)
		require.True(t, decodeEnvelope(t, recorder).Success)
		var stored model.User
		require.NoError(t, db.Where("wechat_id = ?", "wx-stable-global").First(&stored).Error)
		require.Equal(t, inviter.Id, stored.InviterId)
		require.Zero(t, stored.Quota)
		require.Equal(t, service.GlobalUserGroup, stored.Group)

		var freshInviter model.User
		require.NoError(t, db.First(&freshInviter, inviter.Id).Error)
		require.Equal(t, 100, freshInviter.AffQuota, "global signup must not add another domestic inviter bonus")
	})

	t.Run("enterprise host is defense-in-depth only and does not expose WeChat", func(t *testing.T) {
		// Direct handler call with an enterprise Host. Enterprise route
		// middleware does not mount WeChat; this only checks market bonuses
		// if the handler is invoked with that host.
		recorder := requestWeChatAuth(t, engine, "enterprise.beefapi.com", "enterprise", inviter.AffCode)
		require.True(t, decodeEnvelope(t, recorder).Success)
		var stored model.User
		require.NoError(t, db.Where("wechat_id = ?", "wx-stable-enterprise").First(&stored).Error)
		require.Equal(t, inviter.Id, stored.InviterId)
		require.Zero(t, stored.Quota)
		var attribution model.AnalyticsUserAttribution
		require.NoError(t, db.Where("user_id = ?", stored.Id).First(&attribution).Error)
		require.Equal(t, service.SiteMarketEnterprise, attribution.SignupMarket)
		// Signing into the same account on another host must not reclassify it.
		recorder = requestWeChatAuth(t, engine, "beefapi.com", "enterprise", "")
		require.True(t, decodeEnvelope(t, recorder).Success)
		require.NoError(t, db.Where("user_id = ?", stored.Id).First(&attribution).Error)
		require.Equal(t, service.SiteMarketEnterprise, attribution.SignupMarket)
	})
}

func TestWeChatAuthInvitationLookupFailureCreatesNoUser(t *testing.T) {
	db, engine := setupWeChatAuthTest(t)
	inviter := model.User{Username: "wechat-lookup-inviter", AffCode: "WXLK", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&inviter).Error)

	previous := lookupUserIdByAffCode
	lookupUserIdByAffCode = func(string) (int, error) {
		return 0, errors.New("database unavailable")
	}
	t.Cleanup(func() { lookupUserIdByAffCode = previous })

	var before int64
	require.NoError(t, db.Model(&model.User{}).Count(&before).Error)
	recorder := requestWeChatAuth(t, engine, "beefapi.com", "lookup", inviter.AffCode)
	require.False(t, decodeEnvelope(t, recorder).Success)
	var after int64
	require.NoError(t, db.Model(&model.User{}).Count(&after).Error)
	require.Equal(t, before, after)
	require.Error(t, db.Where("wechat_id = ?", "wx-stable-lookup").First(&model.User{}).Error)
}
