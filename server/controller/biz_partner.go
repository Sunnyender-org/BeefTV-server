package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type bizPartnerTicketExchangeRequest struct {
	Partner       string `json:"partner"`
	UID           string `json:"uid"`
	Timestamp     int64  `json:"ts"`
	Nonce         string `json:"nonce"`
	Signature     string `json:"sig"`
	Hostname      string `json:"hostname"`
	ClientVersion string `json:"client_version"`
}

type adminUpsertBizPartnerRequest struct {
	Code          string `json:"code"`
	Name          string `json:"name"`
	SigningSecret string `json:"signing_secret"`
	WebhookURL    string `json:"webhook_url"`
	Enabled       *bool  `json:"enabled"`
}

type adminImportMigrationsRequest struct {
	Items []model.BizPartnerMigrationInput `json:"items"`
}

// ComputeBizPartnerTicketSignature computes hex(HMAC-SHA256(secret, partner\nuid\nts\nnonce)).
func ComputeBizPartnerTicketSignature(secret, partner, uid string, ts int64, nonce string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.ToLower(strings.TrimSpace(partner))))
	mac.Write([]byte("\n"))
	mac.Write([]byte(strings.TrimSpace(uid)))
	mac.Write([]byte("\n"))
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte("\n"))
	mac.Write([]byte(strings.TrimSpace(nonce)))
	return hex.EncodeToString(mac.Sum(nil))
}

// ComputeBizPartnerAPISignature computes hex(HMAC-SHA256(secret, METHOD\nPATH\nRAW_QUERY\nTS\nNONCE)).
func ComputeBizPartnerAPISignature(secret, method, path, rawQuery string, ts int64, nonce string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	mac.Write([]byte("\n"))
	mac.Write([]byte(path))
	mac.Write([]byte("\n"))
	mac.Write([]byte(rawQuery))
	mac.Write([]byte("\n"))
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte("\n"))
	mac.Write([]byte(strings.TrimSpace(nonce)))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyHMACHex(expectedHex, providedHex string) bool {
	providedHex = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(providedHex, "sha256=")))
	if len(providedHex) != len(expectedHex) {
		return false
	}
	return hmac.Equal([]byte(expectedHex), []byte(providedHex))
}

func requireBizEditionEnabled(c *gin.Context) bool {
	if !common.IsBizEdition() {
		c.JSON(http.StatusNotFound, gin.H{"error": "biz_edition_disabled"})
		return false
	}
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		c.JSON(http.StatusForbidden, gin.H{"error": "invalid_site"})
		return false
	}
	return true
}

func authenticateBizPartnerServerRequest(c *gin.Context) (*model.BizPartner, bool) {
	if !requireBizEditionEnabled(c) {
		return nil, false
	}
	partnerCode := strings.ToLower(strings.TrimSpace(c.GetHeader("X-BeefTV-Partner")))
	tsRaw := strings.TrimSpace(c.GetHeader("X-BeefTV-Timestamp"))
	nonce := strings.TrimSpace(c.GetHeader("X-BeefTV-Nonce"))
	sig := strings.TrimSpace(c.GetHeader("X-BeefTV-Signature"))
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if partnerCode == "" || err != nil || len(nonce) < 16 || len(nonce) > 128 || sig == "" ||
		common.HasControlChars(partnerCode) || common.HasControlChars(nonce) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid_partner_auth"})
		return nil, false
	}
	now := time.Now().Unix()
	if math.Abs(float64(now-ts)) > float64(common.BizPartnerTicketMaxSkewSec) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "timestamp_expired"})
		return nil, false
	}
	partner, err := model.GetBizPartnerByCode(partnerCode)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid_partner"})
		return nil, false
	}
	expected := ComputeBizPartnerAPISignature(partner.SigningSecret, c.Request.Method, c.Request.URL.Path, c.Request.URL.RawQuery, ts, nonce)
	if !verifyHMACHex(expected, sig) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid_signature"})
		return nil, false
	}
	if err := model.ConsumeBizPartnerNonce(partner.Code, "api", nonce, 3*time.Minute); err != nil {
		if errors.Is(err, model.ErrBizPartnerNonceReplayed) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "nonce_replayed"})
			return nil, false
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal"})
		return nil, false
	}
	return partner, true
}

// ExchangeBizPartnerTicket exchanges a partner-signed 60s one-time ticket for a
// BeefTV Enterprise managed API key, automatically creating the mapped account
// and crediting any pre-imported legacy migration points on first login.
func ExchangeBizPartnerTicket(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	if !requireBizEditionEnabled(c) {
		return
	}
	var req bizPartnerTicketExchangeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	partnerCode := strings.ToLower(strings.TrimSpace(req.Partner))
	uid := strings.TrimSpace(req.UID)
	nonce := strings.TrimSpace(req.Nonce)
	sig := strings.TrimSpace(req.Signature)
	if partnerCode == "" || uid == "" || len(uid) > 128 || len(nonce) < 16 || len(nonce) > 128 || sig == "" ||
		common.HasControlChars(partnerCode) || common.HasControlChars(uid) || common.HasControlChars(nonce) {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	now := time.Now().Unix()
	if math.Abs(float64(now-req.Timestamp)) > float64(common.BizPartnerTicketMaxSkewSec) {
		desktopAuthError(c, http.StatusUnauthorized, "ticket_expired")
		return
	}
	partner, err := model.GetBizPartnerByCode(partnerCode)
	if err != nil {
		if errors.Is(err, model.ErrBizPartnerNotFound) || errors.Is(err, model.ErrBizPartnerDisabled) {
			desktopAuthError(c, http.StatusUnauthorized, "invalid_partner")
			return
		}
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}
	expected := ComputeBizPartnerTicketSignature(partner.SigningSecret, partner.Code, uid, req.Timestamp, nonce)
	if !verifyHMACHex(expected, sig) {
		desktopAuthError(c, http.StatusUnauthorized, "invalid_signature")
		return
	}
	if err := model.ConsumeBizPartnerNonce(partner.Code, "ticket", nonce, 3*time.Minute); err != nil {
		if errors.Is(err, model.ErrBizPartnerNonceReplayed) {
			desktopAuthError(c, http.StatusUnauthorized, "ticket_replayed")
			return
		}
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}

	user, claimedQuota, err := model.FindOrCreateBizPartnerUser(partner.Code, uid)
	if err != nil {
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}
	if user.Status != common.UserStatusEnabled {
		desktopAuthError(c, http.StatusForbidden, "account_disabled")
		return
	}

	key, err := common.GenerateKey()
	if err != nil {
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}
	deviceCode, err := common.GenerateRandomCharsKey(48)
	if err != nil {
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}
	userCode, err := generateUniqueDesktopUserCode()
	if err != nil {
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}

	site := middleware.GetSiteContext(c)
	origin := strings.TrimRight(strings.TrimSpace(site.AppOrigin), "/")
	if origin == "" {
		desktopAuthError(c, http.StatusServiceUnavailable, "server_configuration_error")
		return
	}
	tokenName := desktopAuthTokenName(req.Hostname, fmt.Sprintf("BeefTV-%s", partner.Code))
	token := &model.Token{
		UserId:          user.Id,
		Name:            tokenName,
		Key:             key,
		Status:          common.TokenStatusEnabled,
		CreatedTime:     now,
		AccessedTime:    now,
		ExpiredTime:     -1,
		RemainQuota:     0,
		UnlimitedQuota:  true,
		Group:           service.EnterpriseUserGroup,
		CrossGroupRetry: false,
		SiteScope:       model.WalletMarketEnterprise,
	}
	if err := token.Insert(); err != nil {
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}
	device := &model.DesktopAuthDevice{
		DeviceCodeHash: model.HashDesktopDeviceCode(deviceCode),
		UserCode:       userCode,
		ClientId:       desktopAuthBeefTVClientID,
		ClientVersion:  trimDesktopAuthField(req.ClientVersion, 32),
		Hostname:       trimDesktopAuthField(req.Hostname, 128),
		Scope:          desktopAuthScope,
		PreferredGroup: service.EnterpriseUserGroup,
		Market:         service.SiteMarketEnterprise,
		EntryHost:      site.EntryHost,
		Status:         model.DesktopAuthStatusConsumed,
		UserId:         user.Id,
		TokenId:        token.Id,
		CreatedTime:    now,
		ExpiresTime:    now + desktopAuthExpiresIn,
		ApprovedTime:   now,
		ConsumedTime:   now,
	}
	if err := model.CreateDesktopAuthDevice(device); err != nil {
		_ = model.DeleteTokenById(token.Id, user.Id, model.WalletMarketEnterprise)
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}
	pruneExcessBizPartnerTokens(user.Id, token.Id, 5)

	payload := gin.H{
		"api_key":          "sk-" + token.GetFullKey(),
		"base_url":         origin + "/v1",
		"user_email":       desktopAuthUserEmail(user),
		"key_name":         token.Name,
		"group":            service.EnterpriseUserGroup,
		"market":           service.SiteMarketEnterprise,
		"account":          desktopAuthAccountView(user),
		"token_id":         token.Id,
		"partner_code":     partner.Code,
		"external_uid":     uid,
		"migrated_credits": common.QuotaToBizCredits(claimedQuota),
	}
	appendBeefTVWalletFields(payload, user.Id)
	if teams, err := listProjectedUserBeefTVTeams(user.Id, time.Now()); err == nil {
		payload["teams"] = teams
	}
	c.JSON(http.StatusOK, payload)
}

func parseTimeRangeQuery(c *gin.Context) (int64, int64, error) {
	if month := strings.TrimSpace(c.Query("month")); month != "" {
		loc, err := time.LoadLocation("Asia/Shanghai")
		if err != nil || loc == nil {
			loc = time.FixedZone("CST", 8*3600)
		}
		parsed, err := time.ParseInLocation("2006-01", month, loc)
		if err != nil {
			return 0, 0, fmt.Errorf("invalid month format, expected YYYY-MM")
		}
		start := parsed.Unix()
		end := time.Date(parsed.Year(), parsed.Month()+1, 0, 23, 59, 59, 0, loc).Unix()
		return start, end, nil
	}
	var startUnix, endUnix int64
	if raw := strings.TrimSpace(c.Query("start")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			return 0, 0, fmt.Errorf("invalid start timestamp")
		}
		startUnix = v
	}
	if raw := strings.TrimSpace(c.Query("end")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			return 0, 0, fmt.Errorf("invalid end timestamp")
		}
		endUnix = v
	}
	return startUnix, endUnix, nil
}

// GetBizPartnerReconciliation returns server-to-server HMAC-authenticated
// settlement totals for the calling partner.
func GetBizPartnerReconciliation(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	partner, ok := authenticateBizPartnerServerRequest(c)
	if !ok {
		return
	}
	startUnix, endUnix, err := parseTimeRangeQuery(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	summary, err := model.GetBizPartnerReconciliation(partner.Code, startUnix, endUnix, c.Query("uid"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal"})
		return
	}
	common.ApiSuccess(c, summary)
}

// ListBizPartnerOrders returns HMAC-authenticated paginated top-up orders for
// the calling partner.
func ListBizPartnerOrders(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	partner, ok := authenticateBizPartnerServerRequest(c)
	if !ok {
		return
	}
	startUnix, endUnix, err := parseTimeRangeQuery(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	items, total, err := model.ListBizPartnerOrders(partner.Code, c.Query("uid"), startUnix, endUnix, page, pageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal"})
		return
	}
	common.ApiSuccess(c, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func pruneExcessBizPartnerTokens(userID int, keepTokenID int, maxKeep int) {
	if userID <= 0 || maxKeep <= 0 || model.DB == nil {
		return
	}
	var tokens []model.Token
	if err := model.DB.Where("user_id = ? AND site_scope = ? AND status = ?", userID, model.WalletMarketEnterprise, common.TokenStatusEnabled).
		Order("id DESC").
		Find(&tokens).Error; err != nil || len(tokens) <= maxKeep {
		return
	}
	kept := 0
	for _, t := range tokens {
		if t.Id == keepTokenID || kept < maxKeep {
			kept++
			continue
		}
		_ = model.DeleteTokenById(t.Id, userID, model.WalletMarketEnterprise)
	}
}

func AdminUpsertBizPartner(c *gin.Context) {
	if !requireBizEditionEnabled(c) {
		return
	}
	var req adminUpsertBizPartnerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "请求参数无效")
		return
	}
	if len(strings.TrimSpace(req.SigningSecret)) < 16 {
		common.ApiErrorMsg(c, "signing_secret 长度至少需要 16 位")
		return
	}
	if strings.TrimSpace(req.WebhookURL) != "" {
		if _, err := service.ValidateBizPartnerWebhookURL(req.WebhookURL); err != nil {
			common.ApiErrorMsg(c, "webhook_url 不合法: "+err.Error())
			return
		}
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	partner, err := model.UpsertBizPartner(req.Code, req.Name, req.SigningSecret, req.WebhookURL, enabled)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, partner)
}

func AdminImportBizPartnerMigrations(c *gin.Context) {
	if !requireBizEditionEnabled(c) {
		return
	}
	partnerCode := strings.TrimSpace(c.Param("code"))
	if _, err := model.GetBizPartnerByCode(partnerCode); err != nil {
		common.ApiError(c, err)
		return
	}
	var req adminImportMigrationsRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Items) == 0 {
		common.ApiErrorMsg(c, "迁移明细不能为空")
		return
	}
	inserted, skipped, err := model.ImportBizPartnerMigrations(partnerCode, req.Items)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"partner_code": strings.ToLower(partnerCode),
		"inserted":     inserted,
		"skipped":      skipped,
	})
}
