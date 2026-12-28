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

func setBizPartnerResponseHeaders(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	if c.Writer.Header().Get("X-Request-Id") == "" {
		reqID := strings.TrimSpace(c.GetString(common.RequestIdKey))
		if reqID == "" {
			reqID = strings.TrimSpace(c.Writer.Header().Get("X-Oneapi-Request-Id"))
		}
		if reqID != "" {
			c.Header("X-Request-Id", reqID)
		}
	}
}

func bizPartnerError(c *gin.Context, status int, code, description string) {
	c.JSON(status, gin.H{
		"error":             code,
		"error_description": description,
	})
}

func requireBizEditionEnabled(c *gin.Context) bool {
	if !common.IsBizEdition() {
		bizPartnerError(c, http.StatusNotFound, "biz_edition_disabled", "当前服务未开启企业版合作登录")
		return false
	}
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		bizPartnerError(c, http.StatusForbidden, "invalid_site", "当前站点不支持企业版合作接口")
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
		bizPartnerError(c, http.StatusUnauthorized, "invalid_partner_auth", "缺少或无效的合作方鉴权请求头")
		return nil, false
	}
	now := time.Now().Unix()
	if math.Abs(float64(now-ts)) > float64(common.BizPartnerTicketMaxSkewSec) {
		bizPartnerError(c, http.StatusUnauthorized, "timestamp_expired", "请求时间戳超出允许偏差范围（±60秒）")
		return nil, false
	}
	partner, err := model.GetBizPartnerByCode(partnerCode)
	if err != nil {
		bizPartnerError(c, http.StatusUnauthorized, "invalid_partner", "合作方标识未开通或已停用")
		return nil, false
	}
	expected := ComputeBizPartnerAPISignature(partner.SigningSecret, c.Request.Method, c.Request.URL.Path, c.Request.URL.RawQuery, ts, nonce)
	if !verifyHMACHex(expected, sig) {
		bizPartnerError(c, http.StatusUnauthorized, "invalid_signature", "请求签名校验失败")
		return nil, false
	}
	if err := model.ConsumeBizPartnerNonce(partner.Code, "api", nonce, 3*time.Minute); err != nil {
		if errors.Is(err, model.ErrBizPartnerNonceReplayed) {
			bizPartnerError(c, http.StatusUnauthorized, "nonce_replayed", "nonce 已被使用，请重新签名")
			return nil, false
		}
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
		return nil, false
	}
	if !middleware.EnforceBizPartnerPostAuthRateLimit(c, partner.Code) {
		return nil, false
	}
	return partner, true
}

// ExchangeBizPartnerTicket exchanges a partner-signed 60s one-time ticket for a
// BeefTV Enterprise managed API key, automatically creating the mapped account
// and crediting any pre-imported legacy migration points on first login.
func ExchangeBizPartnerTicket(c *gin.Context) {
	setBizPartnerResponseHeaders(c)
	if !requireBizEditionEnabled(c) {
		return
	}
	var req bizPartnerTicketExchangeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		bizPartnerError(c, http.StatusBadRequest, "invalid_request", "请求体不是有效 JSON")
		return
	}
	partnerCode := strings.ToLower(strings.TrimSpace(req.Partner))
	uid := strings.TrimSpace(req.UID)
	nonce := strings.TrimSpace(req.Nonce)
	sig := strings.TrimSpace(req.Signature)
	if partnerCode == "" || uid == "" || len(uid) > 128 || len(nonce) < 16 || len(nonce) > 128 || sig == "" ||
		common.HasControlChars(partnerCode) || common.HasControlChars(uid) || common.HasControlChars(nonce) {
		bizPartnerError(c, http.StatusBadRequest, "invalid_request", "必填字段缺失、含控制字符或 nonce 长度不在 16–128 之间")
		return
	}
	now := time.Now().Unix()
	if math.Abs(float64(now-req.Timestamp)) > float64(common.BizPartnerTicketMaxSkewSec) {
		bizPartnerError(c, http.StatusUnauthorized, "ticket_expired", "登录票据已过期（允许偏差 ±60 秒）")
		return
	}
	partner, err := model.GetBizPartnerByCode(partnerCode)
	if err != nil {
		if errors.Is(err, model.ErrBizPartnerNotFound) || errors.Is(err, model.ErrBizPartnerDisabled) {
			bizPartnerError(c, http.StatusUnauthorized, "invalid_partner", "合作方标识未开通或已停用")
			return
		}
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
		return
	}
	expected := ComputeBizPartnerTicketSignature(partner.SigningSecret, partner.Code, uid, req.Timestamp, nonce)
	if !verifyHMACHex(expected, sig) {
		bizPartnerError(c, http.StatusUnauthorized, "invalid_signature", "票据签名校验失败")
		return
	}
	if err := model.ConsumeBizPartnerNonce(partner.Code, "ticket", nonce, 3*time.Minute); err != nil {
		if errors.Is(err, model.ErrBizPartnerNonceReplayed) {
			bizPartnerError(c, http.StatusUnauthorized, "ticket_replayed", "登录票据已被使用，请重新签发")
			return
		}
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
		return
	}

	user, claimedQuota, err := model.FindOrCreateBizPartnerUser(partner.Code, uid)
	if err != nil {
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
		return
	}
	if user.Status != common.UserStatusEnabled {
		bizPartnerError(c, http.StatusForbidden, "account_disabled", "该映射用户已被停用")
		return
	}

	key, err := common.GenerateKey()
	if err != nil {
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
		return
	}
	deviceCode, err := common.GenerateRandomCharsKey(48)
	if err != nil {
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
		return
	}
	userCode, err := generateUniqueDesktopUserCode()
	if err != nil {
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
		return
	}

	site := middleware.GetSiteContext(c)
	origin := strings.TrimRight(strings.TrimSpace(site.AppOrigin), "/")
	if origin == "" {
		bizPartnerError(c, http.StatusServiceUnavailable, "server_configuration_error", "服务端站点源地址未配置")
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
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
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
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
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
	setBizPartnerResponseHeaders(c)
	partner, ok := authenticateBizPartnerServerRequest(c)
	if !ok {
		return
	}
	startUnix, endUnix, err := parseTimeRangeQuery(c)
	if err != nil {
		bizPartnerError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	summary, err := model.GetBizPartnerReconciliation(partner.Code, startUnix, endUnix, c.Query("uid"))
	if err != nil {
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
		return
	}
	common.ApiSuccess(c, summary)
}

// ListBizPartnerOrders returns HMAC-authenticated paginated top-up orders for
// the calling partner.
func ListBizPartnerOrders(c *gin.Context) {
	setBizPartnerResponseHeaders(c)
	partner, ok := authenticateBizPartnerServerRequest(c)
	if !ok {
		return
	}
	startUnix, endUnix, err := parseTimeRangeQuery(c)
	if err != nil {
		bizPartnerError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize := parsePageSizeQuery(c, 20, 100)
	if page < 1 {
		page = 1
	}
	items, total, err := model.ListBizPartnerOrders(partner.Code, c.Query("uid"), startUnix, endUnix, page, pageSize)
	if err != nil {
		bizPartnerError(c, http.StatusInternalServerError, "internal", "服务内部错误，请稍后重试")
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
