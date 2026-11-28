package controller

import (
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

func setupChannelBillingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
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

	prevQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prevQuotaPerUnit })

	return db
}

func TestUpdateChannelXPIKIBalanceUsesChannelKey(t *testing.T) {
	db := setupChannelBillingTestDB(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/public/key-status", r.URL.Path)
		assert.Equal(t, "Bearer sk-xpiki-channel", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"code":0,"data":{"credit_balance":5500000,"credit_frozen":500000}}`))
	}))
	defer srv.Close()

	ch := &model.Channel{
		Type:    14,
		Name:    "test-xpiki",
		Key:     " sk-xpiki-channel ",
		Status:  common.ChannelStatusEnabled,
		BaseURL: stringPtr(srv.URL + "/v1"),
	}
	settings := dto.ChannelOtherSettings{UpstreamType: "xpiki"}
	ch.SetOtherSettings(settings)
	require.NoError(t, db.Create(ch).Error)

	balance, err := updateChannelBalance(ch)
	require.NoError(t, err)
	assert.InDelta(t, 10.0, balance, 0.0001)

	var fresh model.Channel
	require.NoError(t, db.First(&fresh, ch.Id).Error)
	assert.InDelta(t, 10.0, fresh.Balance, 0.0001)
}

func TestUpdateChannelXPIKIBalanceCanUseOverrideToken(t *testing.T) {
	db := setupChannelBillingTestDB(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer sk-xpiki-query", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"code":0,"data":{"remaining":2500000}}`))
	}))
	defer srv.Close()

	ch := &model.Channel{
		Type:    14,
		Name:    "test-xpiki-override",
		Key:     "sk-xpiki-channel",
		Status:  common.ChannelStatusEnabled,
		BaseURL: stringPtr(srv.URL),
	}
	settings := dto.ChannelOtherSettings{
		UpstreamType:        "xpiki",
		UpstreamAccessToken: " sk-xpiki-query ",
	}
	ch.SetOtherSettings(settings)
	require.NoError(t, db.Create(ch).Error)

	balance, err := updateChannelBalance(ch)
	require.NoError(t, err)
	assert.InDelta(t, 5.0, balance, 0.0001)
}

func TestUpdateChannelXPIKIBalanceFailureDoesNotOverwriteBalance(t *testing.T) {
	db := setupChannelBillingTestDB(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":401,"message":"invalid key","data":{"credit_balance":0}}`))
	}))
	defer srv.Close()

	ch := &model.Channel{
		Type:    14,
		Name:    "test-xpiki-failed",
		Key:     "sk-xpiki-channel",
		Status:  common.ChannelStatusEnabled,
		Balance: 12.5,
		BaseURL: stringPtr(srv.URL),
	}
	settings := dto.ChannelOtherSettings{UpstreamType: "xpiki"}
	ch.SetOtherSettings(settings)
	require.NoError(t, db.Create(ch).Error)

	_, err := updateChannelBalance(ch)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "XPIKI"))

	var fresh model.Channel
	require.NoError(t, db.First(&fresh, ch.Id).Error)
	assert.InDelta(t, 12.5, fresh.Balance, 0.0001)
}

func TestExtractXPIKIAvailableQuota(t *testing.T) {
	cases := []struct {
		name        string
		data        map[string]interface{}
		want        float64
		wantErrLike string
	}{
		{
			name: "uses remaining first",
			data: map[string]interface{}{
				"remaining":      float64(2500000),
				"credit_balance": float64(9999999),
			},
			want: 2500000,
		},
		{
			name: "uses credit balance minus frozen",
			data: map[string]interface{}{
				"credit_balance": float64(5500000),
				"credit_frozen":  float64(500000),
			},
			want: 5000000,
		},
		{
			name: "uses quota limit minus quota used",
			data: map[string]interface{}{
				"quota_limit": float64(7500000),
				"quota_used":  float64(1000000),
			},
			want: 6500000,
		},
		{
			name: "parses numeric string",
			data: map[string]interface{}{
				"credit_balance": "5500000",
				"credit_frozen":  "500000",
			},
			want: 5000000,
		},
		{
			name: "malformed present field returns error",
			data: map[string]interface{}{
				"remaining": "not-a-number",
			},
			wantErrLike: "remaining",
		},
		{
			name:        "missing quota fields returns error",
			data:        map[string]interface{}{"name": "empty"},
			wantErrLike: "无法",
		},
	}

	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			got, err := extractXPIKIAvailableQuota(c.data)
			if c.wantErrLike == "" {
				require.NoError(t, err)
				assert.InDelta(t, c.want, got, 0.0001)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.wantErrLike)
		})
	}
}
