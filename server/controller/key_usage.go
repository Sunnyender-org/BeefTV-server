package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func keyUsageError(c *gin.Context, status int, message string) {
	kind := "invalid_request_error"
	if status >= 500 {
		kind = "server_error"
	}
	c.JSON(status, gin.H{"error": gin.H{"type": kind, "message": message}})
}

func keyUsageFilter(c *gin.Context) (model.KeyUsageFilter, bool) {
	f := model.KeyUsageFilter{UserID: c.GetInt("id"), TokenID: c.GetInt("token_id"), Market: middleware.GetSiteContext(c).Market, Model: c.Query("model"), RequestID: c.Query("request_id"), Limit: 50}
	if f.Market != model.WalletMarketGlobal && f.Market != model.WalletMarketEnterprise {
		keyUsageError(c, http.StatusNotFound, "Usage API is available at global.beefapi.com")
		return f, false
	}
	c.Header("Cache-Control", "no-store")
	for name, target := range map[string]*int64{"start_time": &f.Start, "end_time": &f.End} {
		if raw, ok := c.GetQuery(name); ok {
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || value <= 0 {
				keyUsageError(c, 400, name+" must be a positive Unix timestamp")
				return f, false
			}
			*target = value
		}
	}
	if f.End == 0 {
		f.End = time.Now().Unix() + 1
	}
	if f.Start == 0 {
		f.Start = f.End - 30*86400
	}
	if f.Start >= f.End || f.End-f.Start > 31*86400 {
		keyUsageError(c, 400, "Choose a time range of at most 31 days, with start_time before end_time")
		return f, false
	}
	for name, target := range map[string]*int{"before": &f.Before, "limit": &f.Limit} {
		if raw, ok := c.GetQuery(name); ok {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				keyUsageError(c, 400, name+" must be a positive integer")
				return f, false
			}
			*target = n
		}
	}
	if f.Limit > 100 || len(f.RequestID) > 64 || len(f.Model) > 191 {
		keyUsageError(c, 400, "Limit must be at most 100; check model and request_id lengths")
		return f, false
	}
	return f, true
}

func GetKeyUsage(c *gin.Context) {
	f, ok := keyUsageFilter(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	summary, err := model.GetKeyUsageSummary(ctx, f)
	if err != nil {
		common.SysError("key usage summary failed: " + err.Error())
		keyUsageError(c, 503, "Unable to load usage; retry or choose a shorter time range")
		return
	}
	if f.Market == model.WalletMarketEnterprise {
		summary.Currency = "CNY"
	}
	c.JSON(200, summary)
}

func GetKeyUsageRequests(c *gin.Context) {
	f, ok := keyUsageFilter(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	records, next, err := model.GetKeyUsagePage(ctx, f)
	if err != nil {
		common.SysError("key usage requests failed: " + err.Error())
		keyUsageError(c, 503, "Unable to load usage; please retry")
		return
	}
	currency := "USD"
	if f.Market == model.WalletMarketEnterprise {
		currency = "CNY"
	}
	c.JSON(200, gin.H{"currency": currency, "data": records, "next_cursor": next, "has_more": next != "", "start_time": f.Start, "end_time": f.End})
}

// Console access selects an owned key by ID, without revealing its secret.
func GetSelfKeyUsage(c *gin.Context) {
	// The account chart includes revoked keys and shares the same receipt projection.
	market := middleware.GetSiteContext(c).Market
	if c.Query("scope") == "account" && c.Query("token_id") == "" && (market == model.WalletMarketEnterprise || market == model.WalletMarketGlobal) {
		c.Set("token_id", 0)
		GetKeyUsage(c)
		return
	}
	id, err := strconv.Atoi(c.Query("token_id"))
	if err != nil || id <= 0 {
		keyUsageError(c, 400, "Choose an API key")
		return
	}
	var token model.Token
	err = model.DB.WithContext(c.Request.Context()).Select("id").Where("id = ? AND user_id = ? AND site_scope = ?", id, c.GetInt("id"), middleware.GetSiteContext(c).Market).First(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		keyUsageError(c, 404, "API key not found")
		return
	}
	if err != nil {
		keyUsageError(c, 503, "Unable to load API key; please retry")
		return
	}
	c.Set("token_id", id)
	GetKeyUsage(c)
}
