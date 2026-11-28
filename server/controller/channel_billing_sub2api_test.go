package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 集成测试：updateChannelSub2APIAccountBalance 在各种上游响应下的成功/失败判定。
// 重点验证 Codex review 通路 B 抓到的漏洞：缺失 code 字段时 (resp.Code=nil)
// 不应当被默认 0 当成成功。
//
// 使用 httptest.Server 模拟 sub2api 上游，避免对真实环境依赖。
func TestUpdateChannelSub2APIAccountBalance(t *testing.T) {
	// 独立 sqlite 在内存里开一个 model.DB，避免和别处的全局 DB 抢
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
		wantErrLike string // 子串，"" 表示期望成功
	}

	cases := []tc{
		{
			name:        "success: code=0, balance=12.34",
			respJSON:    `{"code":0,"message":"success","data":{"balance":12.34}}`,
			respStatus:  http.StatusOK,
			wantBalance: 12.34,
		},
		{
			name:        "success: code=200",
			respJSON:    `{"code":200,"data":{"balance":7.5}}`,
			respStatus:  http.StatusOK,
			wantBalance: 7.5,
		},
		{
			name:        "success: success=true (no code)",
			respJSON:    `{"success":true,"data":{"balance":1.0}}`,
			respStatus:  http.StatusOK,
			wantBalance: 1.0,
		},
		// 关键：没有 code 字段且没有 success 字段 → 旧实现会因为 Code(int) 默认 0 当成功，
		// 现在改 *int + *bool 后，这种 envelope-less 响应只要 data.balance 给了就也按成功，
		// 因为没有显式失败信号；这是合理 fallback。
		{
			name:        "envelope-less but data present",
			respJSON:    `{"data":{"balance":5.5}}`,
			respStatus:  http.StatusOK,
			wantBalance: 5.5,
		},
		// 关键回归用例：Codex 抓到的漏洞——HTTP 200 但 envelope 显式说失败时
		// 不能被当成成功。HTTP 4xx/5xx 走不到这里，被 GetResponseBody 截下了。
		{
			name:        "REGRESSION http200: success=false must NOT be treated as success",
			respJSON:    `{"success":false,"message":"invalid jwt"}`,
			respStatus:  http.StatusOK,
			wantErrLike: "上游",
		},
		{
			name:        "REGRESSION http200: code=401 must NOT be treated as success",
			respJSON:    `{"code":401,"message":"invalid token","data":{"balance":0}}`,
			respStatus:  http.StatusOK,
			wantErrLike: "上游",
		},
		{
			name:        "REGRESSION http200: code=500 must NOT be treated as success",
			respJSON:    `{"code":500,"message":"internal error"}`,
			respStatus:  http.StatusOK,
			wantErrLike: "上游",
		},
	}

	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			// 起一个一次性 mock 上游
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/api/v1/user/profile", r.URL.Path)
				assert.True(t, strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "),
					"Authorization header must start with 'Bearer '")
				w.WriteHeader(c.respStatus)
				_, _ = w.Write([]byte(c.respJSON))
			}))
			defer srv.Close()

			ch := &model.Channel{
				Type:    1,
				Name:    "test-sub2api",
				Status:  common.ChannelStatusEnabled,
				BaseURL: stringPtr(srv.URL),
			}
			settings := dto.ChannelOtherSettings{
				UpstreamType:        "sub2api",
				UpstreamAccessToken: "fake.jwt.signature",
			}
			settingsJSON, _ := json.Marshal(settings)
			ch.OtherSettings = string(settingsJSON)
			require.NoError(t, db.Create(ch).Error)

			balance, err := updateChannelSub2APIAccountBalance(ch)
			if c.wantErrLike == "" {
				require.NoError(t, err)
				assert.InDelta(t, c.wantBalance, balance, 0.0001)
				// DB 里也要更新成功
				var fresh model.Channel
				require.NoError(t, db.First(&fresh, ch.Id).Error)
				assert.InDelta(t, c.wantBalance, fresh.Balance, 0.0001)
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), c.wantErrLike)
				// 失败时 channel.Balance 不应被写
				var fresh model.Channel
				require.NoError(t, db.First(&fresh, ch.Id).Error)
				assert.Equal(t, float64(0), fresh.Balance,
					"failed response must NOT overwrite channel.Balance")
			}
		})
	}
}

func TestPrepareChannelUpstreamCredentialsForSaveSub2APILogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/auth/login", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		var req map[string]string
		require.NoError(t, common.DecodeJson(r.Body, &req))
		assert.Equal(t, "admin@example.com", req["email"])
		assert.Equal(t, "secret-pass", req["password"])
		_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"access_token":"jwt-new","refresh_token":"rt-new"}}`))
	}))
	defer srv.Close()

	ch := &model.Channel{
		Type:    1,
		Name:    "test-sub2api-login",
		Status:  common.ChannelStatusEnabled,
		BaseURL: stringPtr(srv.URL),
	}
	settings := dto.ChannelOtherSettings{
		UpstreamType:          "sub2api",
		UpstreamLoginEmail:    " admin@example.com ",
		UpstreamLoginPassword: "secret-pass",
	}
	settingsJSON, _ := json.Marshal(settings)
	ch.OtherSettings = string(settingsJSON)

	require.NoError(t, prepareChannelUpstreamCredentialsForSave(ch, nil))
	savedSettings := ch.GetOtherSettings()
	assert.Equal(t, "sub2api", savedSettings.UpstreamType)
	assert.Equal(t, "admin@example.com", savedSettings.UpstreamLoginEmail)
	assert.Empty(t, savedSettings.UpstreamLoginPassword, "password must never be stored")
	assert.Equal(t, "jwt-new", savedSettings.UpstreamAccessToken)
	assert.Equal(t, "rt-new", savedSettings.UpstreamRefreshToken)
}

func TestPrepareChannelUpstreamCredentialsForSavePreservesNewAPISettingsOnSparseUpdate(t *testing.T) {
	origin := &model.Channel{
		Type:    1,
		Name:    "origin-new-api",
		Status:  common.ChannelStatusEnabled,
		BaseURL: stringPtr("https://upstream.example.com"),
	}
	originSettings := dto.ChannelOtherSettings{
		UpstreamType:        "new-api",
		UpstreamAccessToken: "user-access-token",
		UpstreamUserID:      123,
	}
	settingsJSON, _ := json.Marshal(originSettings)
	origin.OtherSettings = string(settingsJSON)

	patch := &model.Channel{
		Id:     9,
		Status: common.ChannelStatusManuallyDisabled,
	}

	require.NoError(t, prepareChannelUpstreamCredentialsForSave(patch, origin))
	savedSettings := patch.GetOtherSettings()
	assert.Equal(t, "new-api", savedSettings.UpstreamType)
	assert.Equal(t, "user-access-token", savedSettings.UpstreamAccessToken)
	assert.Equal(t, 123, savedSettings.UpstreamUserID)
}

func TestPrepareChannelUpstreamCredentialsForSavePreservesUserIDFromSanitizedSettings(t *testing.T) {
	origin := &model.Channel{
		Type:    1,
		Name:    "origin-new-api",
		Status:  common.ChannelStatusEnabled,
		BaseURL: stringPtr("https://upstream.example.com"),
	}
	originSettings := dto.ChannelOtherSettings{
		UpstreamType:        "new-api",
		UpstreamAccessToken: "user-access-token",
		UpstreamUserID:      456,
	}
	settingsJSON, _ := json.Marshal(originSettings)
	origin.OtherSettings = string(settingsJSON)

	sanitizedSettings := dto.ChannelOtherSettings{
		UpstreamType:        "new-api",
		UpstreamAccessToken: "",
		UpstreamUserID:      0,
	}
	sanitizedJSON, _ := json.Marshal(sanitizedSettings)
	patch := &model.Channel{
		Id:            10,
		Status:        common.ChannelStatusEnabled,
		OtherSettings: string(sanitizedJSON),
	}

	require.NoError(t, prepareChannelUpstreamCredentialsForSave(patch, origin))
	savedSettings := patch.GetOtherSettings()
	assert.Equal(t, "new-api", savedSettings.UpstreamType)
	assert.Equal(t, "user-access-token", savedSettings.UpstreamAccessToken)
	assert.Equal(t, 456, savedSettings.UpstreamUserID)
}

func TestUpdateChannelSub2APIBalanceRefreshesExpiredJWT(t *testing.T) {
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

	profileHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/user/profile":
			profileHits++
			switch profileHits {
			case 1:
				assert.Equal(t, "Bearer jwt-old", r.Header.Get("Authorization"))
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":401,"message":"expired"}`))
			default:
				assert.Equal(t, "Bearer jwt-refreshed", r.Header.Get("Authorization"))
				_, _ = w.Write([]byte(`{"code":0,"data":{"balance":9.25}}`))
			}
		case "/api/v1/auth/refresh":
			assert.Equal(t, http.MethodPost, r.Method)
			var req map[string]string
			require.NoError(t, common.DecodeJson(r.Body, &req))
			assert.Equal(t, "rt-old", req["refresh_token"])
			_, _ = w.Write([]byte(`{"code":0,"data":{"access_token":"jwt-refreshed","refresh_token":"rt-refreshed"}}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	ch := &model.Channel{
		Type:    1,
		Name:    "test-sub2api-refresh",
		Status:  common.ChannelStatusEnabled,
		BaseURL: stringPtr(srv.URL),
	}
	settings := dto.ChannelOtherSettings{
		UpstreamType:         "sub2api",
		UpstreamAccessToken:  "jwt-old",
		UpstreamRefreshToken: "rt-old",
	}
	settingsJSON, _ := json.Marshal(settings)
	ch.OtherSettings = string(settingsJSON)
	require.NoError(t, db.Create(ch).Error)

	balance, err := updateChannelSub2APIAccountBalance(ch)
	require.NoError(t, err)
	assert.InDelta(t, 9.25, balance, 0.0001)
	assert.Equal(t, 2, profileHits)

	var fresh model.Channel
	require.NoError(t, db.First(&fresh, ch.Id).Error)
	freshSettings := fresh.GetOtherSettings()
	assert.Equal(t, "jwt-refreshed", freshSettings.UpstreamAccessToken)
	assert.Equal(t, "rt-refreshed", freshSettings.UpstreamRefreshToken)
	assert.InDelta(t, 9.25, fresh.Balance, 0.0001)
}

func stringPtr(s string) *string { return &s }
