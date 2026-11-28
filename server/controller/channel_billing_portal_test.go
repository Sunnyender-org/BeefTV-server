package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 集成测试：updateChannelPortalAccountBalance 走 PORTAL 类二开面板的会话端点
// （示例门户面板是这一类：GET /api/auth/session + httpOnly Cookie）。
//
// 重点：会话过期（authenticated=false）或响应缺字段时不能用 0 覆盖已有余额，
// 否则一次 Cookie 过期就会把"查不到"记成"余额为 0"。
func TestUpdateChannelPortalAccountBalance(t *testing.T) {
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prevDB })
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	prevSqlite := common.UsingSQLite
	common.UsingSQLite = true
	t.Cleanup(func() { common.UsingSQLite = prevSqlite })

	type tc struct {
		name        string
		respJSON    string
		respStatus  int
		wantBalance float64
		wantErrLike string
	}

	cases := []tc{
		{
			name:        "success: authenticated with user.balance",
			respJSON:    `{"authenticated":true,"user":{"email":"operator@example.com","balance":78.22512078}}`,
			respStatus:  http.StatusOK,
			wantBalance: 78.22512078,
		},
		{
			name:        "REGRESSION expired session must not zero the balance",
			respJSON:    `{"authenticated":false}`,
			respStatus:  http.StatusUnauthorized,
			wantErrLike: "401",
		},
		{
			name:        "REGRESSION http200 authenticated=false must not be treated as success",
			respJSON:    `{"authenticated":false}`,
			respStatus:  http.StatusOK,
			wantErrLike: "失效",
		},
		{
			name:        "missing authenticated field is unexpected",
			respJSON:    `{"user":{"balance":1}}`,
			respStatus:  http.StatusOK,
			wantErrLike: "非预期",
		},
		{
			name:        "missing user.balance is unexpected",
			respJSON:    `{"authenticated":true,"user":{"email":"a@b.c"}}`,
			respStatus:  http.StatusOK,
			wantErrLike: "balance",
		},
	}

	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			var gotCookie, gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotCookie = r.Header.Get("Cookie")
				gotPath = r.URL.Path
				w.WriteHeader(c.respStatus)
				_, _ = w.Write([]byte(c.respJSON))
			}))
			defer srv.Close()

			ch := &model.Channel{
				Type:    1,
				Name:    "test-portal",
				Status:  common.ChannelStatusEnabled,
				Balance: 42.5,
				BaseURL: stringPtr(srv.URL),
			}
			settings := dto.ChannelOtherSettings{
				UpstreamType:        "portal",
				UpstreamAccessToken: "__Host-blackheart_portal_session=fake-session-value",
				UpstreamLoginEmail:  "operator@example.com",
				UpstreamBalanceURL:  srv.URL + "/api/auth/session",
			}
			settingsJSON, _ := json.Marshal(settings)
			ch.OtherSettings = string(settingsJSON)
			require.NoError(t, db.Create(ch).Error)

			balance, err := updateChannelPortalAccountBalance(ch)
			assert.Equal(t, "/api/auth/session", gotPath)
			assert.Contains(t, gotCookie, "__Host-blackheart_portal_session=",
				"portal fetcher must send the stored session cookie")

			if c.wantErrLike == "" {
				require.NoError(t, err)
				assert.InDelta(t, c.wantBalance, balance, 0.0001)
				var fresh model.Channel
				require.NoError(t, db.First(&fresh, ch.Id).Error)
				assert.InDelta(t, c.wantBalance, fresh.Balance, 0.0001)
				return
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), c.wantErrLike)
			var fresh model.Channel
			require.NoError(t, db.First(&fresh, ch.Id).Error)
			assert.InDelta(t, 42.5, fresh.Balance, 0.0001,
				"failed response must NOT overwrite channel.Balance")
		})
	}
}

// portal 渠道的告警站点按「余额端点主机 + 账号邮箱」归组：同一个门户账户在
// api.* 和 auth.* 两个主机上只应该产生一条提醒。
func TestPortalBalanceAlertSiteGroupsByBalanceEndpoint(t *testing.T) {
	ch := &model.Channel{Type: 1, Name: "portal-site", Status: common.ChannelStatusEnabled}
	base := "https://api.portal.example"
	ch.BaseURL = &base
	settings := dto.ChannelOtherSettings{
		UpstreamType:        "portal",
		UpstreamAccessToken: "__Host-blackheart_portal_session=fake",
		UpstreamLoginEmail:  "operator@example.com",
		UpstreamBalanceURL:  "https://auth.portal.example/api/auth/session",
	}
	settingsJSON, _ := json.Marshal(settings)
	ch.OtherSettings = string(settingsJSON)

	site := buildUpstreamBalanceAlertSite(ch)
	assert.Equal(t, "portal|https://auth.portal.example|email:operator@example.com", site.Key)
	assert.Equal(t, "https://auth.portal.example", site.Site)
	assert.Contains(t, site.Label, "operator@example.com")

	// 同账户的另一条渠道（例如生图渠道）必须落到同一个 site key 上。
	other := &model.Channel{Type: 1, Name: "portal-site-2", Status: common.ChannelStatusEnabled}
	imgBase := "https://api.portal.example"
	other.BaseURL = &imgBase
	other.OtherSettings = string(settingsJSON)
	assert.Equal(t, site.Key, buildUpstreamBalanceAlertSite(other).Key)
}

// portal 类型但没填余额端点时，回退到 <base_url>/api/auth/session。
func TestUpdateChannelPortalAccountBalanceFallsBackToBaseURL(t *testing.T) {
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prevDB })
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	prevSqlite := common.UsingSQLite
	common.UsingSQLite = true
	t.Cleanup(func() { common.UsingSQLite = prevSqlite })

	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{"authenticated":true,"user":{"balance":3.5}}`))
	}))
	defer srv.Close()

	ch := &model.Channel{Type: 1, Name: "portal-fallback", Status: common.ChannelStatusEnabled, BaseURL: stringPtr(srv.URL)}
	settings, _ := json.Marshal(dto.ChannelOtherSettings{
		UpstreamType:        "portal",
		UpstreamAccessToken: "__Host-blackheart_portal_session=fake",
	})
	ch.OtherSettings = string(settings)
	require.NoError(t, db.Create(ch).Error)

	balance, err := updateChannelPortalAccountBalance(ch)
	require.NoError(t, err)
	assert.InDelta(t, 3.5, balance, 0.0001)
	assert.Equal(t, "/api/auth/session", gotPath)
}

// portal 必须按类型无条件分发：即使 Cookie 为空也要走 portal fetcher 报明确错误，
// 不能掉进 OpenAI 订阅余额分支（那条路径会把 token 级额度/0 写进渠道余额，甚至
// 在余额 <= 0 时禁用渠道）。
func TestUpdateChannelBalanceDispatchesPortal(t *testing.T) {
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prevDB })
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	prevSqlite := common.UsingSQLite
	common.UsingSQLite = true
	t.Cleanup(func() { common.UsingSQLite = prevSqlite })

	hitPath := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPath = r.URL.Path
		_, _ = w.Write([]byte(`{"authenticated":true,"user":{"email":"operator@example.com","balance":78.25}}`))
	}))
	defer srv.Close()

	// 1) 空 Cookie：必须报"未配置上游会话 Cookie"，而不是去打 /v1/dashboard/billing/*
	empty := &model.Channel{Type: 1, Name: "portal-no-cookie", Status: common.ChannelStatusEnabled, Balance: 42.5, BaseURL: stringPtr(srv.URL)}
	emptySettings, _ := json.Marshal(dto.ChannelOtherSettings{
		UpstreamType:       "portal",
		UpstreamBalanceURL: srv.URL + "/api/auth/session",
	})
	empty.OtherSettings = string(emptySettings)
	require.NoError(t, db.Create(empty).Error)

	hitPath = ""
	_, err = updateChannelBalance(empty)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Cookie")
	assert.Empty(t, hitPath, "empty cookie must not fall through to the OpenAI billing path")
	var freshEmpty model.Channel
	require.NoError(t, db.First(&freshEmpty, empty.Id).Error)
	assert.InDelta(t, 42.5, freshEmpty.Balance, 0.0001)

	// 2) 带 Cookie：走 portal fetcher，写入真实余额，并回填账号邮箱用于告警归组
	full := &model.Channel{Type: 1, Name: "portal-with-cookie", Status: common.ChannelStatusEnabled, BaseURL: stringPtr(srv.URL)}
	fullSettings, _ := json.Marshal(dto.ChannelOtherSettings{
		UpstreamType:        "portal",
		UpstreamAccessToken: "__Host-blackheart_portal_session=fake",
		UpstreamBalanceURL:  srv.URL + "/api/auth/session",
	})
	full.OtherSettings = string(fullSettings)
	require.NoError(t, db.Create(full).Error)

	balance, err := updateChannelBalance(full)
	require.NoError(t, err)
	assert.InDelta(t, 78.25, balance, 0.0001)
	assert.Equal(t, "/api/auth/session", hitPath)
	assert.Equal(t, "operator@example.com", full.GetOtherSettings().UpstreamLoginEmail,
		"the session email must be persisted so alert grouping works")
}
