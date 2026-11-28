package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTokenAuthReadOnlyEnforcesConfiguredIPAllowlist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}))
	require.NoError(t, db.Create(&model.User{
		Id:       1,
		Username: "readonly-ip-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)

	allowCfg := "203.0.113.5, 192.0.2.0/24"
	emptyCfg := ""
	restrictedToken := &model.Token{
		UserId:         1,
		Name:           "restricted",
		Key:            "readonlyrestrictedkey",
		Status:         common.TokenStatusExhausted,
		ExpiredTime:    1,
		UnlimitedQuota: false,
		RemainQuota:    0,
		AllowIps:       &allowCfg,
		SiteScope:      model.WalletMarketDomestic,
	}
	openToken := &model.Token{
		UserId:         1,
		Name:           "open",
		Key:            "readonlyopenkey",
		Status:         common.TokenStatusExhausted,
		ExpiredTime:    1,
		UnlimitedQuota: false,
		RemainQuota:    0,
		AllowIps:       &emptyCfg,
		SiteScope:      model.WalletMarketDomestic,
	}
	require.NoError(t, db.Create(restrictedToken).Error)
	require.NoError(t, db.Create(openToken).Error)

	router := gin.New()
	router.Use(SiteContext())
	router.GET("/api/usage/token/", TokenAuthReadOnly(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	for _, tc := range []struct {
		key    string
		ip     string
		status int
	}{
		{"readonlyrestrictedkey", "203.0.113.5", http.StatusOK},
		{"readonlyrestrictedkey", "192.0.2.42", http.StatusOK},
		{"readonlyrestrictedkey", "198.51.100.77", http.StatusForbidden},
		{"readonlyopenkey", "198.51.100.77", http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/usage/token/", nil)
		req.Host = "beefapi.com"
		req.RemoteAddr = tc.ip + ":12345"
		req.Header.Set("Authorization", "Bearer sk-"+tc.key)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, tc.status, rec.Code, "key=%s ip=%s body=%s", tc.key, tc.ip, rec.Body.String())
	}
}
