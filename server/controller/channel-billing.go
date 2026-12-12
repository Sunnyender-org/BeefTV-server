package controller

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/shopspring/decimal"

	"github.com/gin-gonic/gin"
)

// https://github.com/songquanpeng/one-api/issues/79

const (
	channelUpstreamBalanceAlertDefaultIntervalMinutes = 60
	channelUpstreamBalanceAlertDefaultSuppressSeconds = 86400
	channelUpstreamBalanceAlertMaxSiteDetails         = 12
	channelUpstreamBalanceEventRefreshSuppressSeconds = 300
	channelUpstreamBalanceAlertLastNotifiedOptionKey  = "ChannelBalanceAlertLastNotifiedAt"
	upstreamBalanceAlertKindBalance                   = "balance"
	upstreamBalanceAlertKindCodexUsage                = "codex_usage"
)

var (
	channelUpstreamBalanceAlertTaskOnce    sync.Once
	channelUpstreamBalanceAlertTaskRunning atomic.Bool
	channelUpstreamBalanceAlertState       = struct {
		sync.Mutex
		lastNotifiedAt     map[string]int64
		lastEventRefreshAt map[string]int64
		lastNotifiedLoaded bool
	}{
		lastNotifiedAt:     make(map[string]int64),
		lastEventRefreshAt: make(map[string]int64),
	}
)

var errChannelUpstreamBalanceRefreshRunning = errors.New("上游余额刷新正在进行中，请稍后重试")

type OpenAISubscriptionResponse struct {
	Object             string  `json:"object"`
	HasPaymentMethod   bool    `json:"has_payment_method"`
	SoftLimitUSD       float64 `json:"soft_limit_usd"`
	HardLimitUSD       float64 `json:"hard_limit_usd"`
	SystemHardLimitUSD float64 `json:"system_hard_limit_usd"`
	AccessUntil        int64   `json:"access_until"`
}

type OpenAIUsageDailyCost struct {
	Timestamp float64 `json:"timestamp"`
	LineItems []struct {
		Name string  `json:"name"`
		Cost float64 `json:"cost"`
	}
}

type OpenAICreditGrants struct {
	Object         string  `json:"object"`
	TotalGranted   float64 `json:"total_granted"`
	TotalUsed      float64 `json:"total_used"`
	TotalAvailable float64 `json:"total_available"`
}

type OpenAIUsageResponse struct {
	Object string `json:"object"`
	//DailyCosts []OpenAIUsageDailyCost `json:"daily_costs"`
	TotalUsage float64 `json:"total_usage"` // unit: 0.01 dollar
}

type OpenAISBUsageResponse struct {
	Msg  string `json:"msg"`
	Data *struct {
		Credit string `json:"credit"`
	} `json:"data"`
}

type AIProxyUserOverviewResponse struct {
	Success   bool   `json:"success"`
	Message   string `json:"message"`
	ErrorCode int    `json:"error_code"`
	Data      struct {
		TotalPoints float64 `json:"totalPoints"`
	} `json:"data"`
}

type API2GPTUsageResponse struct {
	Object         string  `json:"object"`
	TotalGranted   float64 `json:"total_granted"`
	TotalUsed      float64 `json:"total_used"`
	TotalRemaining float64 `json:"total_remaining"`
}

type APGC2DGPTUsageResponse struct {
	//Grants         interface{} `json:"grants"`
	Object         string  `json:"object"`
	TotalAvailable float64 `json:"total_available"`
	TotalGranted   float64 `json:"total_granted"`
	TotalUsed      float64 `json:"total_used"`
}

type SiliconFlowUsageResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  bool   `json:"status"`
	Data    struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		Image         string `json:"image"`
		Email         string `json:"email"`
		IsAdmin       bool   `json:"isAdmin"`
		Balance       string `json:"balance"`
		Status        string `json:"status"`
		Introduction  string `json:"introduction"`
		Role          string `json:"role"`
		ChargeBalance string `json:"chargeBalance"`
		TotalBalance  string `json:"totalBalance"`
		Category      string `json:"category"`
	} `json:"data"`
}

type DeepSeekUsageResponse struct {
	IsAvailable  bool `json:"is_available"`
	BalanceInfos []struct {
		Currency        string `json:"currency"`
		TotalBalance    string `json:"total_balance"`
		GrantedBalance  string `json:"granted_balance"`
		ToppedUpBalance string `json:"topped_up_balance"`
	} `json:"balance_infos"`
}

type ViduCreditPackage struct {
	CreditRemain   any    `json:"credit_remain"`
	CreditRemain64 any    `json:"credit_remain_int64"`
	ValidTo        string `json:"valid_to"`
}

type ViduCreditsResponse struct {
	Packages []ViduCreditPackage `json:"packages"`
}

type OpenRouterCreditResponse struct {
	Data struct {
		TotalCredits float64 `json:"total_credits"`
		TotalUsage   float64 `json:"total_usage"`
	} `json:"data"`
}

// GetAuthHeader get auth header
func GetAuthHeader(token string) http.Header {
	h := http.Header{}
	h.Add("Authorization", fmt.Sprintf("Bearer %s", token))
	return h
}

// GetClaudeAuthHeader get claude auth header
func GetClaudeAuthHeader(token string) http.Header {
	h := http.Header{}
	h.Add("x-api-key", token)
	h.Add("anthropic-version", "2023-06-01")
	return h
}

func GetResponseBody(method, url string, channel *model.Channel, headers http.Header) ([]byte, error) {
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		return nil, err
	}
	for k := range headers {
		req.Header.Add(k, headers.Get(k))
	}
	client, err := service.NewProxyHttpClient(channel.GetSetting().Proxy)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		// portal 类上游的 401（会话过期）是常规结果，定时刷新会反复走这里；
		// 不关闭 Body 会持续占用共享 HTTP 客户端的连接。
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		_ = res.Body.Close()
		return nil, fmt.Errorf("status code: %d", res.StatusCode)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	err = res.Body.Close()
	if err != nil {
		return nil, err
	}
	return body, nil
}

func updateChannelCloseAIBalance(channel *model.Channel) (float64, error) {
	url := fmt.Sprintf("%s/dashboard/billing/credit_grants", channel.GetBaseURL())
	body, err := GetResponseBody("GET", url, channel, GetAuthHeader(channel.Key))

	if err != nil {
		return 0, err
	}
	response := OpenAICreditGrants{}
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, err
	}
	channel.UpdateBalance(response.TotalAvailable)
	return response.TotalAvailable, nil
}

func updateChannelOpenAISBBalance(channel *model.Channel) (float64, error) {
	url := fmt.Sprintf("https://api.openai-sb.com/sb-api/user/status?api_key=%s", channel.Key)
	body, err := GetResponseBody("GET", url, channel, GetAuthHeader(channel.Key))
	if err != nil {
		return 0, err
	}
	response := OpenAISBUsageResponse{}
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, err
	}
	if response.Data == nil {
		return 0, errors.New(response.Msg)
	}
	balance, err := strconv.ParseFloat(response.Data.Credit, 64)
	if err != nil {
		return 0, err
	}
	channel.UpdateBalance(balance)
	return balance, nil
}

// viduCreditToCNY is the SD token credit price from the supplier's price
// section (token 积分单价 国内 = ¥0.000001). It is not the consumer platform
// credit price: this account's balance endpoint returns SD token packages, and
// seven measured tasks consumed 12,265,362 credits whose documented token cost
// was ¥12.27.
const viduCreditToCNY = 0.000001

// updateChannelViduBalance reports the remaining Vidu SD credits as CNY.
func updateChannelViduBalance(channel *model.Channel) (float64, error) {
	response, err := fetchViduCredits(channel, channel.GetBaseURL(), channel.Key)
	if err != nil {
		return 0, err
	}
	balance, err := viduCreditsCNY(response, time.Now())
	if err != nil {
		return 0, err
	}
	channel.UpdateBalance(balance)
	return balance, nil
}

func fetchViduCredits(channel *model.Channel, baseURL, key string) (ViduCreditsResponse, error) {
	url := strings.TrimSuffix(baseURL, "/") + "/v2/credits?show_detail=true"
	headers := http.Header{}
	headers.Set("Authorization", "Token "+key)
	body, err := GetResponseBody(http.MethodGet, url, channel, headers)
	if err != nil {
		return ViduCreditsResponse{}, err
	}
	var envelope struct {
		Packages json.RawMessage `json:"packages"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return ViduCreditsResponse{}, err
	}
	if len(envelope.Packages) == 0 || string(envelope.Packages) == "null" {
		return ViduCreditsResponse{}, errors.New("vidu credits response has no packages field")
	}
	var response ViduCreditsResponse
	if err := json.Unmarshal(envelope.Packages, &response.Packages); err != nil {
		return ViduCreditsResponse{}, err
	}
	return response, nil
}

// viduCreditsCNY sums the live packages. An empty list is a real zero balance
// (every pack expired or used up), not a fetch failure: the caller must be able
// to show zero and alert instead of silently keeping the previous value.
func viduCreditsCNY(response ViduCreditsResponse, now time.Time) (float64, error) {
	if len(response.Packages) == 0 {
		return 0, nil
	}
	var credits int64
	usable := 0
	for _, pkg := range response.Packages {
		if expired, _ := viduPackageExpired(pkg.ValidTo, now); expired {
			continue
		}
		remain, ok := viduCreditInt64(pkg.CreditRemain64)
		if !ok {
			remain, ok = viduCreditInt64(pkg.CreditRemain)
		}
		if !ok {
			// Concurrency/test packages may not report credits at all.
			continue
		}
		if remain < 0 {
			return 0, errors.New("vidu package reports negative credits")
		}
		if credits > math.MaxInt64-remain {
			return 0, errors.New("vidu credit total overflows")
		}
		credits += remain
		usable++
	}
	if usable == 0 {
		return 0, errors.New("vidu packages report no credit_remain")
	}
	return float64(credits) * viduCreditToCNY, nil
}

func viduCreditInt64(raw any) (int64, bool) {
	switch v := raw.(type) {
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n, err == nil
	case float64:
		if v != math.Trunc(v) || v < math.MinInt64 || v > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	}
	return 0, false
}

func viduPackageExpired(validTo string, now time.Time) (bool, bool) {
	validTo = strings.TrimSpace(validTo)
	if validTo == "" {
		return false, false
	}
	expiry, err := time.Parse(time.RFC3339, validTo)
	if err != nil {
		expiry, err = time.Parse("2006-01-02 15:04:05", validTo)
	}
	if err != nil || expiry.IsZero() {
		return false, false
	}
	return expiry.Before(now), true
}

func updateChannelAIProxyBalance(channel *model.Channel) (float64, error) {
	url := "https://aiproxy.io/api/report/getUserOverview"
	headers := http.Header{}
	headers.Add("Api-Key", channel.Key)
	body, err := GetResponseBody("GET", url, channel, headers)
	if err != nil {
		return 0, err
	}
	response := AIProxyUserOverviewResponse{}
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, err
	}
	if !response.Success {
		return 0, fmt.Errorf("code: %d, message: %s", response.ErrorCode, response.Message)
	}
	channel.UpdateBalance(response.Data.TotalPoints)
	return response.Data.TotalPoints, nil
}

func updateChannelAPI2GPTBalance(channel *model.Channel) (float64, error) {
	url := "https://api.api2gpt.com/dashboard/billing/credit_grants"
	body, err := GetResponseBody("GET", url, channel, GetAuthHeader(channel.Key))

	if err != nil {
		return 0, err
	}
	response := API2GPTUsageResponse{}
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, err
	}
	channel.UpdateBalance(response.TotalRemaining)
	return response.TotalRemaining, nil
}

func updateChannelSiliconFlowBalance(channel *model.Channel) (float64, error) {
	url := "https://api.siliconflow.cn/v1/user/info"
	body, err := GetResponseBody("GET", url, channel, GetAuthHeader(channel.Key))
	if err != nil {
		return 0, err
	}
	response := SiliconFlowUsageResponse{}
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, err
	}
	if response.Code != 20000 {
		return 0, fmt.Errorf("code: %d, message: %s", response.Code, response.Message)
	}
	balance, err := strconv.ParseFloat(response.Data.TotalBalance, 64)
	if err != nil {
		return 0, err
	}
	channel.UpdateBalance(balance)
	return balance, nil
}

func updateChannelDeepSeekBalance(channel *model.Channel) (float64, error) {
	url := "https://api.deepseek.com/user/balance"
	body, err := GetResponseBody("GET", url, channel, GetAuthHeader(channel.Key))
	if err != nil {
		return 0, err
	}
	response := DeepSeekUsageResponse{}
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, err
	}
	index := -1
	for i, balanceInfo := range response.BalanceInfos {
		if balanceInfo.Currency == "CNY" {
			index = i
			break
		}
	}
	if index == -1 {
		return 0, errors.New("currency CNY not found")
	}
	balance, err := strconv.ParseFloat(response.BalanceInfos[index].TotalBalance, 64)
	if err != nil {
		return 0, err
	}
	channel.UpdateBalance(balance)
	return balance, nil
}

func updateChannelAIGC2DBalance(channel *model.Channel) (float64, error) {
	url := "https://api.aigc2d.com/dashboard/billing/credit_grants"
	body, err := GetResponseBody("GET", url, channel, GetAuthHeader(channel.Key))
	if err != nil {
		return 0, err
	}
	response := APGC2DGPTUsageResponse{}
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, err
	}
	channel.UpdateBalance(response.TotalAvailable)
	return response.TotalAvailable, nil
}

func updateChannelOpenRouterBalance(channel *model.Channel) (float64, error) {
	url := "https://openrouter.ai/api/v1/credits"
	body, err := GetResponseBody("GET", url, channel, GetAuthHeader(channel.Key))
	if err != nil {
		return 0, err
	}
	response := OpenRouterCreditResponse{}
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, err
	}
	balance := response.Data.TotalCredits - response.Data.TotalUsage
	channel.UpdateBalance(balance)
	return balance, nil
}

func updateChannelMoonshotBalance(channel *model.Channel) (float64, error) {
	url := "https://api.moonshot.cn/v1/users/me/balance"
	body, err := GetResponseBody("GET", url, channel, GetAuthHeader(channel.Key))
	if err != nil {
		return 0, err
	}

	type MoonshotBalanceData struct {
		AvailableBalance float64 `json:"available_balance"`
		VoucherBalance   float64 `json:"voucher_balance"`
		CashBalance      float64 `json:"cash_balance"`
	}

	type MoonshotBalanceResponse struct {
		Code   int                 `json:"code"`
		Data   MoonshotBalanceData `json:"data"`
		Scode  string              `json:"scode"`
		Status bool                `json:"status"`
	}

	response := MoonshotBalanceResponse{}
	err = json.Unmarshal(body, &response)
	if err != nil {
		return 0, err
	}
	if !response.Status || response.Code != 0 {
		return 0, fmt.Errorf("failed to update moonshot balance, status: %v, code: %d, scode: %s", response.Status, response.Code, response.Scode)
	}
	availableBalanceCny := response.Data.AvailableBalance
	availableBalanceUsd := decimal.NewFromFloat(availableBalanceCny).Div(decimal.NewFromFloat(operation_setting.Price)).InexactFloat64()
	channel.UpdateBalance(availableBalanceUsd)
	return availableBalanceUsd, nil
}

func normalizeXPIKIBaseURL(baseURL string) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return "https://api.xpiki.com"
	}
	if strings.HasSuffix(strings.ToLower(baseURL), "/v1") {
		baseURL = strings.TrimRight(baseURL[:len(baseURL)-len("/v1")], "/")
	}
	return baseURL
}

func getXPIKIKeyStatusToken(channel *model.Channel) string {
	settings := channel.GetOtherSettings()
	if token := strings.TrimSpace(settings.UpstreamAccessToken); token != "" {
		return token
	}
	return strings.TrimSpace(channel.Key)
}

// numericField returns ok=true when a candidate field is present. If the field is
// present but malformed, ok stays true and err explains the parse failure.
func numericField(data map[string]interface{}, keys ...string) (float64, bool, error) {
	for _, key := range keys {
		value, ok := data[key]
		if !ok || value == nil {
			continue
		}
		switch v := value.(type) {
		case float64:
			return v, true, nil
		case float32:
			return float64(v), true, nil
		case int:
			return float64(v), true, nil
		case int64:
			return float64(v), true, nil
		case json.Number:
			number, err := v.Float64()
			if err != nil {
				return 0, true, fmt.Errorf("%s 不是合法数字: %w", key, err)
			}
			return number, true, nil
		case string:
			raw := strings.TrimSpace(v)
			if raw == "" {
				continue
			}
			number, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return 0, true, fmt.Errorf("%s 不是合法数字: %w", key, err)
			}
			return number, true, nil
		default:
			return 0, true, fmt.Errorf("%s 类型不支持: %T", key, value)
		}
	}
	return 0, false, nil
}

func extractXPIKIAvailableQuota(data map[string]interface{}) (float64, error) {
	if len(data) == 0 {
		return 0, errors.New("XPIKI key-status 响应缺少 data")
	}
	if remaining, ok, err := numericField(data,
		"remaining",
		"quota_remaining",
		"remaining_quota",
		"available_quota",
		"credit_available",
	); ok || err != nil {
		if err != nil {
			return 0, err
		}
		return remaining, nil
	}

	creditBalance, hasCreditBalance, err := numericField(data, "credit_balance")
	if err != nil {
		return 0, err
	}
	if hasCreditBalance {
		creditFrozen, _, err := numericField(data, "credit_frozen")
		if err != nil {
			return 0, err
		}
		return max(creditBalance-creditFrozen, 0), nil
	}

	quotaLimit, hasQuotaLimit, err := numericField(data, "quota_limit")
	if err != nil {
		return 0, err
	}
	quotaUsed, hasQuotaUsed, err := numericField(data, "quota_used")
	if err != nil {
		return 0, err
	}
	if hasQuotaLimit && hasQuotaUsed {
		if quotaLimit <= 0 {
			return 0, nil
		}
		return max(quotaLimit-quotaUsed, 0), nil
	}

	return 0, errors.New("无法从 XPIKI key-status 响应解析可用额度")
}

func updateChannelXPIKIBalance(channel *model.Channel) (float64, error) {
	token := getXPIKIKeyStatusToken(channel)
	if token == "" {
		return 0, errors.New("未配置 XPIKI 查询 Key（渠道密钥或上游账户访问令牌）")
	}
	if common.QuotaPerUnit <= 0 {
		return 0, errors.New("QuotaPerUnit 配置无效")
	}

	baseURL := normalizeXPIKIBaseURL(channel.GetBaseURL())
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)
	body, err := GetResponseBody(http.MethodPost, baseURL+"/api/public/key-status", channel, headers)
	if err != nil {
		return 0, err
	}

	var resp struct {
		Code    *int                   `json:"code"`
		Success *bool                  `json:"success"`
		Message string                 `json:"message"`
		Data    map[string]interface{} `json:"data"`
	}
	if err := common.Unmarshal(body, &resp); err != nil {
		return 0, fmt.Errorf("XPIKI key-status 响应解析失败: %w", err)
	}
	failed := false
	if resp.Success != nil && !*resp.Success {
		failed = true
	}
	if resp.Code != nil && *resp.Code != 0 {
		failed = true
	}
	if failed {
		if resp.Message != "" {
			common.SysError(fmt.Sprintf("xpiki key-status failed: channel_id=%d msg=%s", channel.Id, resp.Message))
			return 0, errors.New("XPIKI 余额查询失败（详情见 SYSTEM 日志）")
		}
		return 0, errors.New("XPIKI key-status 返回失败状态")
	}

	availableQuota, err := extractXPIKIAvailableQuota(resp.Data)
	if err != nil {
		return 0, err
	}
	balance := availableQuota / common.QuotaPerUnit
	channel.UpdateBalance(balance)
	return balance, nil
}

// updateChannelSub2APIAccountBalance 走 Wei-Shaw/sub2api 的契约拉账户余额。
//
// sub2api 跟 new-api 系列**不一样**：
//   - 端点：GET /api/v1/user/profile（不是 /api/user/self）
//   - 鉴权：Authorization: Bearer <JWT>（不是裸 access_token + New-Api-User）
//   - 响应包：{code: 0|200, message: "...", data: {balance: float USD, ...}}
//     balance 已经是 USD 单位（float），不需要除 QuotaPerUnit
//
// JWT 由 admin 在上游账户登录后从 POST /api/v1/auth/login 拿到（access_token
// 字段），存到 channel.OtherSettings.UpstreamAccessToken 里。sub2api 不需要
// user_id（JWT 自己带 sub claim）。
//
// 成功判断的微妙点：response 里的 Code/Success 字段都用 *指针 接收，区分
// "缺失" 和 "显式零值"。如果 Code 显式不在 {0,200}、或 Success 显式 false，
// 视为失败；只有这俩字段缺失或显式表示成功才更新余额。否则一份
// {success:false,message:"unauthorized"} 的失败响应会因为 Code 缺省值 0
// 被当成 0=成功，把 channel.Balance 写成 0。
func updateChannelSub2APIAccountBalance(channel *model.Channel) (float64, error) {
	settings := channel.GetOtherSettings()
	jwt := strings.TrimSpace(settings.UpstreamAccessToken)
	if jwt == "" {
		return 0, errors.New("未配置上游账户访问令牌（sub2api: JWT）")
	}
	baseURL := strings.TrimRight(channel.GetBaseURL(), "/")
	if baseURL == "" {
		return 0, errors.New("渠道未配置 base_url")
	}

	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+jwt)
	body, err := GetResponseBody("GET", baseURL+"/api/v1/user/profile", channel, headers)
	if err != nil {
		if strings.Contains(err.Error(), "status code: 401") && strings.TrimSpace(settings.UpstreamRefreshToken) != "" {
			tokenPair, refreshErr := refreshSub2APIAccountToken(channel, settings.UpstreamRefreshToken)
			if refreshErr == nil {
				settings.UpstreamAccessToken = tokenPair.AccessToken
				settings.UpstreamRefreshToken = tokenPair.RefreshToken
				channel.SetOtherSettings(settings)
				_ = channel.Save()
				headers.Set("Authorization", "Bearer "+tokenPair.AccessToken)
				body, err = GetResponseBody("GET", baseURL+"/api/v1/user/profile", channel, headers)
			} else {
				common.SysError(fmt.Sprintf(
					"upstream sub2api refresh token failed: channel_id=%d err=%s",
					channel.Id, refreshErr.Error()))
			}
		}
	}
	if err != nil {
		return 0, err
	}

	var resp struct {
		Code    *int   `json:"code"`    // 指针：区分缺失 vs 显式 0
		Success *bool  `json:"success"` // 部分版本带 success
		Message string `json:"message"`
		Data    struct {
			Balance float64 `json:"balance"`
		} `json:"data"`
	}
	if err := common.Unmarshal(body, &resp); err != nil {
		return 0, fmt.Errorf("上游 /api/v1/user/profile 响应解析失败: %w", err)
	}

	// 显式失败优先：success=false 或 code 不在 {0,200} → 拒绝更新
	failed := false
	if resp.Success != nil && !*resp.Success {
		failed = true
	}
	if resp.Code != nil && *resp.Code != 0 && *resp.Code != 200 {
		failed = true
	}
	if failed {
		common.SysError(fmt.Sprintf(
			"upstream sub2api /api/v1/user/profile failed: channel_id=%d code=%v msg=%s body=%s",
			channel.Id, resp.Code, resp.Message, string(body)))
		if resp.Message != "" {
			return 0, fmt.Errorf("上游账户余额查询失败（详情见 SYSTEM 日志）")
		}
		return 0, errors.New("上游 /api/v1/user/profile 返回失败状态")
	}

	channel.UpdateBalance(resp.Data.Balance)
	return resp.Data.Balance, nil
}

// updateChannelPortalAccountBalance 走 PORTAL/blackheart 类二开面板的会话端点拿账户余额。
//
// 这类面板和 new-api/sub2api 都不一样：
//   - 端点：GET <UpstreamBalanceURL>（默认 <base_url>/api/auth/session）
//   - 鉴权：Cookie: <UpstreamAccessToken>（httpOnly 会话 Cookie，没有 Bearer/JWT，
//     也没有换 token 的接口；面板主机与推理 API 主机是两套鉴权，API 主机不认这个 Cookie）
//   - 响应：{"authenticated":true,"user":{"balance": float USD, "email": "..."}}
//
// 会话 Cookie 有固定有效期（不是滑动续期），到期后 authenticated 变 false；此时返回
// 明确错误而不是把余额写成 0，避免把"没查到"当成"余额为 0"。
func updateChannelPortalAccountBalance(channel *model.Channel) (float64, error) {
	settings := channel.GetOtherSettings()
	cookie := strings.TrimSpace(settings.UpstreamAccessToken)
	if cookie == "" {
		return 0, errors.New("未配置上游会话 Cookie")
	}
	url := strings.TrimSpace(settings.UpstreamBalanceURL)
	if url == "" {
		baseURL := strings.TrimRight(channel.GetBaseURL(), "/")
		if baseURL == "" {
			return 0, errors.New("渠道未配置 base_url，且未填写上游余额查询地址")
		}
		url = baseURL + "/api/auth/session"
	}

	headers := http.Header{}
	headers.Set("Cookie", cookie)
	body, err := GetResponseBody(http.MethodGet, url, channel, headers)
	if err != nil {
		return 0, err
	}

	var resp struct {
		Authenticated *bool  `json:"authenticated"`
		Message       string `json:"message"`
		User          struct {
			Balance *float64 `json:"balance"`
			Email   string   `json:"email"`
		} `json:"user"`
	}
	if err := common.Unmarshal(body, &resp); err != nil {
		return 0, fmt.Errorf("上游余额端点响应解析失败: %w", err)
	}
	if resp.Authenticated == nil {
		common.SysError(fmt.Sprintf(
			"upstream portal balance response missing authenticated: channel_id=%d url=%s", channel.Id, url))
		return 0, errors.New("上游余额端点返回了非预期响应（详情见 SYSTEM 日志）")
	}
	if !*resp.Authenticated {
		common.SysError(fmt.Sprintf(
			"upstream portal session expired: channel_id=%d url=%s", channel.Id, url))
		return 0, errors.New("上游会话 Cookie 已失效，请在渠道额外设置里重新粘贴")
	}
	if resp.User.Balance == nil {
		common.SysError(fmt.Sprintf(
			"upstream portal balance missing user.balance: channel_id=%d url=%s body=%s", channel.Id, url, string(body)))
		return 0, errors.New("上游余额端点没有返回 user.balance（详情见 SYSTEM 日志）")
	}

	// 会话响应里带着账号邮箱；补写回设置，告警才能按「邮箱」把同一个账户的
	// 多条渠道合并成一条，而不是退化成按 Cookie hash 分组。
	if email := strings.TrimSpace(resp.User.Email); email != "" &&
		!strings.EqualFold(email, strings.TrimSpace(settings.UpstreamLoginEmail)) {
		settings.UpstreamLoginEmail = email
		channel.SetOtherSettings(settings)
		_ = channel.Save()
	}

	channel.UpdateBalance(*resp.User.Balance)
	return *resp.User.Balance, nil
}

// updateChannelNewAPIAccountBalance 使用 admin 在 channel.OtherSettings 里配置
// 的"上游用户访问令牌"调上游 /api/user/self，拿到上游账户**真实**剩余 quota
// 并存到 channel.Balance。
//
// 适用场景：上游也是一个 new-api/openai-compat 中转站（最常见的多级套娃情形）。
// 此时单纯 sk-* token 走 /v1/dashboard/billing/subscription 只能拿到该 token 自身
// 的 quota（被设成 unlimited 时返回 1e8 哨兵），看不到管理员账户的真实余额。
// access_token 走 user-level 接口（middleware/auth.go authHelper 接受
// Authorization: <access_token> 头）能直接读 user.Quota，即真实账户剩余。
//
// 假设：上游 QuotaPerUnit = 500000（new-api 默认值；不同上游若改了这个常量
// 显示金额会按上游基数缩放偏差，admin 可以人肉修正——比纠结一定要先 fetch
// /api/status 取上游 quota_per_unit 简单且鲁棒）。
func updateChannelNewAPIAccountBalance(channel *model.Channel) (float64, error) {
	settings := channel.GetOtherSettings()
	accessToken := strings.TrimSpace(settings.UpstreamAccessToken)
	if accessToken == "" {
		return 0, errors.New("未配置上游账户访问令牌")
	}
	if settings.UpstreamUserID <= 0 {
		// 上游 UserAuth 强制要求 New-Api-User header（middleware/auth.go），
		// 没有 user_id 一定 401。提示 admin 同时填好。
		return 0, errors.New("未配置上游账户 user_id（New-Api-User 头必填）")
	}
	baseURL := strings.TrimRight(channel.GetBaseURL(), "/")
	if baseURL == "" {
		return 0, errors.New("渠道未配置 base_url")
	}

	headers := http.Header{}
	headers.Set("Authorization", accessToken)
	headers.Set("New-Api-User", strconv.Itoa(settings.UpstreamUserID))
	body, err := GetResponseBody("GET", baseURL+"/api/user/self", channel, headers)
	if err != nil {
		return 0, err
	}

	var resp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Quota int64 `json:"quota"`
		} `json:"data"`
	}
	// 项目规则：业务代码用 common.Unmarshal 而非 encoding/json 直调
	if err := common.Unmarshal(body, &resp); err != nil {
		return 0, fmt.Errorf("上游 /api/user/self 响应解析失败: %w", err)
	}
	if !resp.Success {
		if resp.Message != "" {
			// 不直接把上游 message 透给端用户/admin（避免类似上游错误泄漏问题），
			// admin 触发的「刷新余额」按钮会看到这段，原文进 SysError 留底足矣。
			common.SysError(fmt.Sprintf(
				"upstream /api/user/self failed: channel_id=%d msg=%s",
				channel.Id, resp.Message))
			return 0, fmt.Errorf("上游 /api/user/self 失败（详情见 SYSTEM 日志）")
		}
		return 0, errors.New("上游 /api/user/self 返回 success=false")
	}

	balanceUSD := float64(resp.Data.Quota) / common.QuotaPerUnit
	channel.UpdateBalance(balanceUSD)
	return balanceUSD, nil
}

func updateChannelBalance(channel *model.Channel) (float64, error) {
	// access_token 路径优先：admin 配过上游用户访问令牌时一律走它。无视渠道
	// 类型——多级套娃下，channel.Type 通常是 OpenAI/Custom，但只有 access_token
	// 路径能反映管理员真实账户余额。按 UpstreamType 分发到对应上游契约的
	// fetcher（"" 默认 new-api，向后兼容老配置）。
	settings := channel.GetOtherSettings()
	switch normalizeUpstreamType(settings.UpstreamType) {
	case "xpiki":
		return updateChannelXPIKIBalance(channel)
	case "portal":
		// portal 的凭据就是会话 Cookie；空 Cookie 也必须走这条路径，否则会掉进
		// OpenAI 订阅余额分支，把 token 级额度甚至 0 写进渠道余额。
		return updateChannelPortalAccountBalance(channel)
	}
	if at := strings.TrimSpace(settings.UpstreamAccessToken); at != "" {
		switch strings.ToLower(strings.TrimSpace(settings.UpstreamType)) {
		case "sub2api":
			return updateChannelSub2APIAccountBalance(channel)
		default: // "" or "new-api"
			return updateChannelNewAPIAccountBalance(channel)
		}
	}

	if channel.Type == constant.ChannelTypeDoubaoVideo && relaycommon.IsViduSeedanceBaseURL(channel.GetBaseURL()) {
		return updateChannelViduBalance(channel)
	}

	baseURL := constant.ChannelBaseURLs[channel.Type]
	if channel.GetBaseURL() == "" {
		channel.BaseURL = &baseURL
	}
	switch channel.Type {
	case constant.ChannelTypeOpenAI:
		if channel.GetBaseURL() != "" {
			baseURL = channel.GetBaseURL()
		}
	case constant.ChannelTypeAzure:
		return 0, errors.New("尚未实现")
	case constant.ChannelTypeCustom:
		baseURL = channel.GetBaseURL()
	//case common.ChannelTypeOpenAISB:
	//	return updateChannelOpenAISBBalance(channel)
	case constant.ChannelTypeAIProxy:
		return updateChannelAIProxyBalance(channel)
	case constant.ChannelTypeAPI2GPT:
		return updateChannelAPI2GPTBalance(channel)
	case constant.ChannelTypeAIGC2D:
		return updateChannelAIGC2DBalance(channel)
	case constant.ChannelTypeSiliconFlow:
		return updateChannelSiliconFlowBalance(channel)
	case constant.ChannelTypeDeepSeek:
		return updateChannelDeepSeekBalance(channel)
	case constant.ChannelTypeOpenRouter:
		return updateChannelOpenRouterBalance(channel)
	case constant.ChannelTypeMoonshot:
		return updateChannelMoonshotBalance(channel)
	case constant.ChannelTypeVolcEngine:
		return updateChannelVolcengineBalance(channel)
	default:
		// 对 OAuth-账号系列渠道（Codex/ChatGPTWeb/GptImage/Sora）单独给个
		// 可操作的提示：它们没有标准 sk-* 余额接口，但如果上游是 new-api
		// 中转站，admin 在渠道编辑里填了"上游账户访问令牌"+user_id，就会
		// 走前面的 access_token 路径，看到真实余额。这里 default 命中说明
		// 那条路径没走通——大概率是没填或者 token 错。
		if channel.Type == constant.ChannelTypeCodex ||
			channel.Type == constant.ChannelTypeChatGPTWeb ||
			channel.Type == constant.ChannelTypeGptImage ||
			channel.Type == constant.ChannelTypeClaudeWeb ||
			channel.Type == constant.ChannelTypeSora {
			return 0, errors.New("该渠道类型无标准余额接口；如上游是 new-api 中转站，请在渠道编辑→额外设置里填「上游账户访问令牌」和「上游账户 user_id」")
		}
		return 0, errors.New("当前渠道类型暂不支持余额查询")
	}
	url := fmt.Sprintf("%s/v1/dashboard/billing/subscription", baseURL)

	body, err := GetResponseBody("GET", url, channel, GetAuthHeader(channel.Key))
	if err != nil {
		return 0, err
	}
	subscription := OpenAISubscriptionResponse{}
	err = json.Unmarshal(body, &subscription)
	if err != nil {
		return 0, err
	}
	now := time.Now()
	startDate := fmt.Sprintf("%s-01", now.Format("2006-01"))
	endDate := now.Format("2006-01-02")
	if !subscription.HasPaymentMethod {
		startDate = now.AddDate(0, 0, -100).Format("2006-01-02")
	}
	url = fmt.Sprintf("%s/v1/dashboard/billing/usage?start_date=%s&end_date=%s", baseURL, startDate, endDate)
	body, err = GetResponseBody("GET", url, channel, GetAuthHeader(channel.Key))
	if err != nil {
		return 0, err
	}
	usage := OpenAIUsageResponse{}
	err = json.Unmarshal(body, &usage)
	if err != nil {
		return 0, err
	}
	balance := subscription.HardLimitUSD - usage.TotalUsage/100
	channel.UpdateBalance(balance)
	return balance, nil
}

type upstreamBalanceAlertSite struct {
	Key          string
	Label        string
	Site         string
	AccountLabel string
	UpstreamType string
	AlertKind    string
	Balance      float64
	LimitDetail  string
	LimitResetAt int64
	ChannelIDs   []int
	ChannelNames []string
}

func channelBalanceSecretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return fmt.Sprintf("%x", sum[:8])
}

func normalizeChannelBalanceBaseURL(channel *model.Channel) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(channel.GetBaseURL())), "/")
}

func buildUpstreamBalanceAlertSite(channel *model.Channel) upstreamBalanceAlertSite {
	settings := channel.GetOtherSettings()
	upstreamType := normalizeUpstreamType(settings.UpstreamType)
	if upstreamType == "" && strings.TrimSpace(settings.UpstreamAccessToken) != "" {
		upstreamType = "new-api"
	}
	baseURL := normalizeChannelBalanceBaseURL(channel)
	// portal 类上游的余额在面板主机上，按渠道 base_url 归组会把同一个账户拆成
	// 「API 主机」和「面板主机」两条，所以这里优先用配置的余额端点归组。
	if upstreamType == "portal" {
		if portalURL := strings.TrimSpace(settings.UpstreamBalanceURL); portalURL != "" {
			if parsed, err := url.Parse(portalURL); err == nil && parsed.Host != "" {
				baseURL = strings.ToLower(parsed.Scheme + "://" + parsed.Host)
			}
		}
	}
	if baseURL == "" {
		baseURL = fmt.Sprintf("type:%d", channel.Type)
	}

	accountKey := ""
	accountLabel := ""
	switch upstreamType {
	case "new-api":
		if settings.UpstreamUserID > 0 {
			accountKey = fmt.Sprintf("user:%d", settings.UpstreamUserID)
			accountLabel = fmt.Sprintf("new-api user_id=%d", settings.UpstreamUserID)
		}
	case "sub2api":
		if settings.UpstreamLoginEmail != "" {
			accountKey = "email:" + strings.ToLower(strings.TrimSpace(settings.UpstreamLoginEmail))
			accountLabel = "sub2api " + strings.TrimSpace(settings.UpstreamLoginEmail)
		}
	case "portal":
		if settings.UpstreamLoginEmail != "" {
			accountKey = "email:" + strings.ToLower(strings.TrimSpace(settings.UpstreamLoginEmail))
			accountLabel = "portal " + strings.TrimSpace(settings.UpstreamLoginEmail)
		}
	case "xpiki":
		token := getXPIKIKeyStatusToken(channel)
		if token != "" {
			tokenHash := channelBalanceSecretHash(token)
			accountKey = "key:" + tokenHash
			accountLabel = "xpiki key " + tokenHash
		}
	}
	if accountKey == "" && strings.TrimSpace(settings.UpstreamAccessToken) != "" {
		tokenHash := channelBalanceSecretHash(settings.UpstreamAccessToken)
		accountKey = "token:" + tokenHash
		accountLabel = "token " + tokenHash
	}
	if accountKey == "" {
		// Plain sk-* balance endpoints generally represent the key rather than a
		// website account. Keep these per channel to avoid merging unrelated keys
		// from the same provider host.
		accountKey = fmt.Sprintf("channel:%d", channel.Id)
		accountLabel = fmt.Sprintf("channel #%d", channel.Id)
	}

	kind := upstreamType
	if kind == "" {
		kind = constant.ChannelTypeNames[channel.Type]
	}
	label := baseURL
	if accountLabel != "" {
		label = fmt.Sprintf("%s (%s)", label, accountLabel)
	}
	return upstreamBalanceAlertSite{
		Key:          kind + "|" + baseURL + "|" + accountKey,
		Label:        label,
		Site:         baseURL,
		AccountLabel: accountLabel,
		UpstreamType: kind,
		AlertKind:    upstreamBalanceAlertKindBalance,
	}
}

func shouldSkipChannelBalanceAlert(channel *model.Channel) bool {
	if channel == nil {
		return true
	}
	return channel.Type == constant.ChannelTypeClaudeWeb ||
		channel.Type == constant.ChannelTypeCursorAgent ||
		channel.Type == constant.ChannelTypeCursorAgentV1 ||
		channel.Type == constant.ChannelTypeGrokBuild || channel.Type == constant.ChannelTypeNotion
}

func isCodexUsageAlertChannel(channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	return channel.Type == constant.ChannelTypeCodex ||
		channel.Type == constant.ChannelTypeChatGPTWeb ||
		channel.Type == constant.ChannelTypeGptImage
}

func formatChannelAlertTimestamp(timestamp int64) string {
	if timestamp <= 0 {
		return "-"
	}
	return time.Unix(timestamp, 0).Format(time.DateTime)
}

func parseUpstreamBalanceAlertThreshold() float64 {
	enabled, _, threshold, _, _ := common.GetChannelBalanceAlertConfigSnapshot()
	if !enabled {
		return 0
	}
	if threshold > 0 {
		return threshold
	}
	raw := strings.TrimSpace(os.Getenv("CHANNEL_UPSTREAM_BALANCE_ALERT_THRESHOLD"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("CHANNEL_UPSTREAM_BALANCE_ALERT_THRESHOLD_USD"))
	}
	if raw == "" {
		return 0
	}
	threshold, err := strconv.ParseFloat(raw, 64)
	if err != nil || threshold <= 0 {
		return 0
	}
	return threshold
}

func getUpstreamBalanceAlertSuppressSeconds() int64 {
	_, _, _, _, seconds := common.GetChannelBalanceAlertConfigSnapshot()
	if seconds == 0 {
		seconds = common.GetEnvOrDefault("CHANNEL_UPSTREAM_BALANCE_ALERT_SUPPRESS_SECONDS", channelUpstreamBalanceAlertDefaultSuppressSeconds)
	}
	if seconds < 0 {
		return channelUpstreamBalanceAlertDefaultSuppressSeconds
	}
	return int64(seconds)
}

func loadPersistentUpstreamBalanceAlertLastNotifiedLocked() {
	if channelUpstreamBalanceAlertState.lastNotifiedLoaded {
		return
	}
	channelUpstreamBalanceAlertState.lastNotifiedLoaded = true
	common.OptionMapRWMutex.RLock()
	raw := strings.TrimSpace(common.OptionMap[channelUpstreamBalanceAlertLastNotifiedOptionKey])
	common.OptionMapRWMutex.RUnlock()
	if raw == "" {
		return
	}
	persisted := make(map[string]int64)
	if err := common.UnmarshalJsonStr(raw, &persisted); err != nil {
		common.SysError(fmt.Sprintf("load channel balance alert notification state failed: %s", err.Error()))
		return
	}
	if channelUpstreamBalanceAlertState.lastNotifiedAt == nil {
		channelUpstreamBalanceAlertState.lastNotifiedAt = make(map[string]int64)
	}
	for siteKey, notifiedAt := range persisted {
		siteKey = strings.TrimSpace(siteKey)
		if siteKey == "" || notifiedAt <= 0 {
			continue
		}
		if channelUpstreamBalanceAlertState.lastNotifiedAt[siteKey] < notifiedAt {
			channelUpstreamBalanceAlertState.lastNotifiedAt[siteKey] = notifiedAt
		}
	}
}

func snapshotUpstreamBalanceAlertLastNotifiedLocked(now int64, suppressSeconds int64) map[string]int64 {
	snapshot := make(map[string]int64)
	retainSeconds := suppressSeconds
	if retainSeconds < channelUpstreamBalanceAlertDefaultSuppressSeconds {
		retainSeconds = channelUpstreamBalanceAlertDefaultSuppressSeconds
	}
	for siteKey, notifiedAt := range channelUpstreamBalanceAlertState.lastNotifiedAt {
		if siteKey == "" || notifiedAt <= 0 || now-notifiedAt > retainSeconds {
			delete(channelUpstreamBalanceAlertState.lastNotifiedAt, siteKey)
			continue
		}
		snapshot[siteKey] = notifiedAt
	}
	return snapshot
}

func persistUpstreamBalanceAlertLastNotified(snapshot map[string]int64) {
	if model.DB == nil {
		return
	}
	data, err := common.Marshal(snapshot)
	if err != nil {
		common.SysError(fmt.Sprintf("marshal channel balance alert notification state failed: %s", err.Error()))
		return
	}
	if err := model.UpdateOption(channelUpstreamBalanceAlertLastNotifiedOptionKey, string(data)); err != nil {
		common.SysError(fmt.Sprintf("persist channel balance alert notification state failed: %s", err.Error()))
	}
}

func shouldSendUpstreamBalanceAlert(siteKey string, now int64) bool {
	suppressSeconds := getUpstreamBalanceAlertSuppressSeconds()
	var snapshot map[string]int64
	channelUpstreamBalanceAlertState.Lock()
	if channelUpstreamBalanceAlertState.lastNotifiedAt == nil {
		channelUpstreamBalanceAlertState.lastNotifiedAt = make(map[string]int64)
	}
	loadPersistentUpstreamBalanceAlertLastNotifiedLocked()
	last := channelUpstreamBalanceAlertState.lastNotifiedAt[siteKey]
	if last > 0 && suppressSeconds > 0 && now-last < suppressSeconds {
		channelUpstreamBalanceAlertState.Unlock()
		return false
	}
	channelUpstreamBalanceAlertState.lastNotifiedAt[siteKey] = now
	snapshot = snapshotUpstreamBalanceAlertLastNotifiedLocked(now, suppressSeconds)
	channelUpstreamBalanceAlertState.Unlock()
	persistUpstreamBalanceAlertLastNotified(snapshot)
	return true
}

func shouldRefreshUpstreamBalanceForRelayError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	raw := strings.ToLower(strings.Join([]string{
		err.RawError(),
		err.Error(),
		string(err.GetErrorCode()),
	}, "\n"))
	if raw == "" {
		return false
	}
	patterns := []string{
		"预扣费额度失败",
		"用户剩余额度",
		"需要预扣费额度",
		"用户额度不足",
		"余额不足",
		"insufficient_quota",
		"quota_exceeded",
		"quota_exhausted",
		"api_key_quota_exhausted",
		"insufficient account balance",
		"insufficient balance",
		"not enough balance",
	}
	for _, pattern := range patterns {
		if strings.Contains(raw, strings.ToLower(pattern)) {
			return true
		}
	}
	return false
}

func shouldTriggerUpstreamBalanceEventRefresh(siteKey string, now int64) bool {
	channelUpstreamBalanceAlertState.Lock()
	defer channelUpstreamBalanceAlertState.Unlock()
	if channelUpstreamBalanceAlertState.lastEventRefreshAt == nil {
		channelUpstreamBalanceAlertState.lastEventRefreshAt = make(map[string]int64)
	}
	last := channelUpstreamBalanceAlertState.lastEventRefreshAt[siteKey]
	if last > 0 && now-last < channelUpstreamBalanceEventRefreshSuppressSeconds {
		return false
	}
	channelUpstreamBalanceAlertState.lastEventRefreshAt[siteKey] = now
	return true
}

func triggerUpstreamBalanceRefreshFromRelayError(channelError types.ChannelError, err *types.NewAPIError) {
	enabled, _, _, _, _ := common.GetChannelBalanceAlertConfigSnapshot()
	if !enabled || !shouldRefreshUpstreamBalanceForRelayError(err) || channelError.ChannelId <= 0 {
		return
	}
	go func() {
		channel, loadErr := model.CacheGetChannel(channelError.ChannelId)
		if loadErr != nil || channel == nil || channel.ChannelInfo.IsMultiKey {
			return
		}
		site := buildUpstreamBalanceAlertSite(channel)
		if !shouldTriggerUpstreamBalanceEventRefresh(site.Key, common.GetTimestamp()) {
			return
		}
		balance, refreshErr := updateChannelBalance(channel)
		if refreshErr != nil {
			common.SysLog(fmt.Sprintf("event-triggered upstream balance refresh failed: channel_id=%d err=%s", channel.Id, refreshErr.Error()))
			return
		}
		if balance <= 0 {
			service.DisableChannel(*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, "", channel.GetAutoBan()), "余额不足")
			return
		}
		threshold := parseUpstreamBalanceAlertThreshold()
		if threshold <= 0 || balance > threshold {
			return
		}
		site.Balance = balance
		site.ChannelIDs = []int{channel.Id}
		site.ChannelNames = []string{channel.Name}
		notifyLowUpstreamBalanceSites(map[string]*upstreamBalanceAlertSite{
			site.Key: &site,
		}, threshold)
	}()
}

func triggerCodexUsageLimitAlertFromRelayError(_ types.ChannelError, _ *types.NewAPIError) {}

func notifyLowUpstreamBalanceSites(sites map[string]*upstreamBalanceAlertSite, threshold float64) {
	if threshold <= 0 || len(sites) == 0 {
		return
	}
	now := common.GetTimestamp()
	lowSites := make([]*upstreamBalanceAlertSite, 0)
	for _, site := range sites {
		if site.Balance > 0 && site.Balance <= threshold && shouldSendUpstreamBalanceAlert(site.Key, now) {
			lowSites = append(lowSites, site)
		}
	}
	if len(lowSites) == 0 {
		return
	}
	sort.Slice(lowSites, func(i, j int) bool {
		return lowSites[i].Balance < lowSites[j].Balance
	})

	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("检测到 %d 个上游站点账户余额低于阈值 %.4f：", len(lowSites), threshold))
	displayCount := min(len(lowSites), channelUpstreamBalanceAlertMaxSiteDetails)
	for i := 0; i < displayCount; i++ {
		site := lowSites[i]
		builder.WriteString(fmt.Sprintf(
			"<br/>- %s：余额 %.4f，关联渠道 #%s",
			site.Label,
			site.Balance,
			joinIntIDs(site.ChannelIDs),
		))
		if len(site.ChannelNames) > 0 {
			builder.WriteString("（" + strings.Join(site.ChannelNames, ", ") + "）")
		}
	}
	if len(lowSites) > displayCount {
		builder.WriteString(fmt.Sprintf("<br/>另有 %d 个站点省略。", len(lowSites)-displayCount))
	}
	sendChannelBalanceAlertNotification("上游余额预警", builder.String())
}

func notifyCodexUsageLimitSites(sites map[string]*upstreamBalanceAlertSite) {
	if len(sites) == 0 {
		return
	}
	now := common.GetTimestamp()
	limitedSites := make([]*upstreamBalanceAlertSite, 0, len(sites))
	for _, site := range sites {
		if site.AlertKind == upstreamBalanceAlertKindCodexUsage && shouldSendUpstreamBalanceAlert(site.Key, now) {
			limitedSites = append(limitedSites, site)
		}
	}
	if len(limitedSites) == 0 {
		return
	}
	sort.Slice(limitedSites, func(i, j int) bool {
		return limitedSites[i].LimitResetAt < limitedSites[j].LimitResetAt
	})

	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("检测到 %d 个 ChatGPT OAuth 上游账号达到使用限额：", len(limitedSites)))
	displayCount := min(len(limitedSites), channelUpstreamBalanceAlertMaxSiteDetails)
	for i := 0; i < displayCount; i++ {
		site := limitedSites[i]
		builder.WriteString(fmt.Sprintf(
			"<br/>- %s：%s，关联渠道 #%s",
			site.Label,
			site.LimitDetail,
			joinIntIDs(site.ChannelIDs),
		))
		if len(site.ChannelNames) > 0 {
			builder.WriteString("（" + strings.Join(site.ChannelNames, ", ") + "）")
		}
	}
	if len(limitedSites) > displayCount {
		builder.WriteString(fmt.Sprintf("<br/>另有 %d 个账号省略。", len(limitedSites)-displayCount))
	}
	sendChannelBalanceAlertNotification("上游额度预警", builder.String())
}

func sendChannelBalanceAlertNotification(subject string, content string) {
	_, emails, _, _, _ := common.GetChannelBalanceAlertConfigSnapshot()
	emails = strings.TrimSpace(emails)
	if emails == "" {
		service.NotifyRootUser(dto.NotifyTypeChannelUpdate, subject, content)
		return
	}
	if err := common.SendEmail(subject, emails, content); err != nil {
		common.SysError(fmt.Sprintf("failed to send channel balance alert email: %s", err.Error()))
		return
	}
	common.SysLog(fmt.Sprintf("channel balance alert email sent: subject=%s", subject))
}

func joinIntIDs(ids []int) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, strconv.Itoa(id))
	}
	return strings.Join(parts, ",")
}

func UpdateChannelBalance(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	channel, err := model.CacheGetChannel(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if channel.ChannelInfo.IsMultiKey {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "多密钥渠道不支持余额查询",
		})
		return
	}
	balance, err := updateChannelBalance(channel)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"balance": balance,
	})
}

func updateAllChannelsBalance(notifyLowBalance bool) error {
	channels, err := model.GetAllChannels(0, 0, true, false)
	if err != nil {
		return err
	}
	threshold := parseUpstreamBalanceAlertThreshold()
	alertSites := make(map[string]*upstreamBalanceAlertSite)
	siteBalances := make(map[string]float64)
	for _, channel := range channels {
		if channel.Status != common.ChannelStatusEnabled {
			continue
		}
		if shouldSkipChannelBalanceAlert(channel) {
			continue
		}
		if channel.ChannelInfo.IsMultiKey {
			continue // skip multi-key channels
		}
		site := buildUpstreamBalanceAlertSite(channel)
		// TODO: support Azure
		//if channel.Type != common.ChannelTypeOpenAI && channel.Type != common.ChannelTypeCustom {
		//	continue
		//}
		balance, alreadyFetched := siteBalances[site.Key]
		if !alreadyFetched {
			balance, err = updateChannelBalance(channel)
			if err != nil {
				continue
			}
			siteBalances[site.Key] = balance
		} else {
			channel.UpdateBalance(balance)
		}
		// err is nil & balance <= 0 means quota is used up
		if balance <= 0 {
			service.DisableChannel(*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, "", channel.GetAutoBan()), "余额不足")
		}
		if threshold > 0 && balance > 0 {
			site.Balance = balance
			existing := alertSites[site.Key]
			if existing == nil {
				site.ChannelIDs = []int{}
				site.ChannelNames = []string{}
				siteCopy := site
				alertSites[site.Key] = &siteCopy
				existing = &siteCopy
			}
			existing.ChannelIDs = append(existing.ChannelIDs, channel.Id)
			existing.ChannelNames = append(existing.ChannelNames, channel.Name)
		}
		time.Sleep(common.RequestInterval)
	}
	if notifyLowBalance {
		notifyLowUpstreamBalanceSites(alertSites, threshold)
	}
	return nil
}

func runAllChannelsBalanceRefresh(notifyLowBalance bool) error {
	if !channelUpstreamBalanceAlertTaskRunning.CompareAndSwap(false, true) {
		return errChannelUpstreamBalanceRefreshRunning
	}
	defer channelUpstreamBalanceAlertTaskRunning.Store(false)
	return updateAllChannelsBalance(notifyLowBalance)
}

func UpdateAllChannelsBalance(c *gin.Context) {
	// TODO: make it async
	err := runAllChannelsBalanceRefresh(false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

type channelBalanceAlertConfigResponse struct {
	Enabled         bool    `json:"enabled"`
	Emails          string  `json:"emails"`
	Threshold       float64 `json:"threshold"`
	IntervalMinutes int     `json:"interval_minutes"`
	SuppressSeconds int     `json:"suppress_seconds"`
}

type channelBalanceAlertConfigRequest struct {
	Enabled         bool    `json:"enabled"`
	Emails          string  `json:"emails"`
	Threshold       float64 `json:"threshold"`
	IntervalMinutes int     `json:"interval_minutes"`
	SuppressSeconds int     `json:"suppress_seconds"`
}

type channelBalanceAlertSiteResponse struct {
	Key                string   `json:"key"`
	Label              string   `json:"label"`
	Site               string   `json:"site"`
	AccountLabel       string   `json:"account_label"`
	UpstreamType       string   `json:"upstream_type"`
	AlertKind          string   `json:"alert_kind"`
	Balance            float64  `json:"balance"`
	Threshold          float64  `json:"threshold"`
	LimitDetail        string   `json:"limit_detail"`
	LimitResetAt       int64    `json:"limit_reset_at"`
	Status             string   `json:"status"`
	ChannelIDs         []int    `json:"channel_ids"`
	ChannelNames       []string `json:"channel_names"`
	BalanceUpdatedTime int64    `json:"balance_updated_time"`
}

func normalizeChannelBalanceAlertEmails(raw string) (string, error) {
	replacer := strings.NewReplacer("\n", ",", "\r", ",", ";", ",", "，", ",")
	parts := strings.Split(replacer.Replace(raw), ",")
	emails := make([]string, 0, len(parts))
	for _, part := range parts {
		email := strings.TrimSpace(part)
		if email == "" {
			continue
		}
		if err := common.Validate.Var(email, "email"); err != nil {
			return "", fmt.Errorf("邮箱格式不正确: %s", email)
		}
		emails = append(emails, email)
	}
	return strings.Join(emails, ";"), nil
}

func currentChannelBalanceAlertConfig() channelBalanceAlertConfigResponse {
	enabled, emails, threshold, interval, suppress := common.GetChannelBalanceAlertConfigSnapshot()
	if !common.IsChannelBalanceAlertIntervalAllowed(interval) {
		interval = channelUpstreamBalanceAlertDefaultIntervalMinutes
	}
	if suppress < 0 {
		suppress = channelUpstreamBalanceAlertDefaultSuppressSeconds
	}
	return channelBalanceAlertConfigResponse{
		Enabled:         enabled,
		Emails:          emails,
		Threshold:       threshold,
		IntervalMinutes: interval,
		SuppressSeconds: suppress,
	}
}

func normalizeChannelBalanceAlertIntervalMinutes(interval int) (int, error) {
	if interval == 0 {
		return channelUpstreamBalanceAlertDefaultIntervalMinutes, nil
	}
	if !common.IsChannelBalanceAlertIntervalAllowed(interval) {
		return 0, fmt.Errorf("检测频率仅支持 %v 分钟", common.ChannelBalanceAlertAllowedIntervalMinutes)
	}
	return interval, nil
}

func GetChannelBalanceAlertConfig(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    currentChannelBalanceAlertConfig(),
	})
}

func UpdateChannelBalanceAlertConfig(c *gin.Context) {
	var req channelBalanceAlertConfigRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	emails, err := normalizeChannelBalanceAlertEmails(req.Emails)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if req.Enabled && req.Threshold <= 0 {
		common.ApiError(c, errors.New("启用余额/额度预警前请配置大于 0 的余额预警阈值"))
		return
	}
	if req.Enabled && emails == "" {
		common.ApiError(c, errors.New("启用余额/额度预警前请填写预警邮箱"))
		return
	}
	req.IntervalMinutes, err = normalizeChannelBalanceAlertIntervalMinutes(req.IntervalMinutes)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if req.SuppressSeconds < 0 {
		req.SuppressSeconds = channelUpstreamBalanceAlertDefaultSuppressSeconds
	}
	updates := []struct {
		key   string
		value string
	}{
		{"ChannelBalanceAlertEmails", emails},
		{"ChannelBalanceAlertThreshold", strconv.FormatFloat(req.Threshold, 'f', -1, 64)},
		{"ChannelBalanceAlertIntervalMinutes", strconv.Itoa(req.IntervalMinutes)},
		{"ChannelBalanceAlertSuppressSeconds", strconv.Itoa(req.SuppressSeconds)},
		{"ChannelBalanceAlertEnabled", strconv.FormatBool(req.Enabled)},
	}
	for _, update := range updates {
		if err := model.UpdateOption(update.key, update.value); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    currentChannelBalanceAlertConfig(),
	})
}

func collectChannelBalanceAlertSitePreview() ([]channelBalanceAlertSiteResponse, error) {
	channels, err := model.GetAllChannels(0, 0, true, false)
	if err != nil {
		return nil, err
	}
	_, _, threshold, _, _ := common.GetChannelBalanceAlertConfigSnapshot()
	sites := make(map[string]*channelBalanceAlertSiteResponse)
	for _, channel := range channels {
		if channel.Status != common.ChannelStatusEnabled || channel.ChannelInfo.IsMultiKey {
			continue
		}
		if shouldSkipChannelBalanceAlert(channel) {
			continue
		}
		site := buildUpstreamBalanceAlertSite(channel)
		item := sites[site.Key]
		if item == nil {
			item = &channelBalanceAlertSiteResponse{
				Key:                site.Key,
				Label:              site.Label,
				Site:               site.Site,
				AccountLabel:       site.AccountLabel,
				UpstreamType:       site.UpstreamType,
				AlertKind:          site.AlertKind,
				Balance:            channel.Balance,
				Threshold:          threshold,
				Status:             resolveChannelBalanceAlertStatus(channel.Balance, threshold),
				ChannelIDs:         []int{},
				ChannelNames:       []string{},
				BalanceUpdatedTime: channel.BalanceUpdatedTime,
			}
			sites[site.Key] = item
		}
		if channel.BalanceUpdatedTime > item.BalanceUpdatedTime {
			item.BalanceUpdatedTime = channel.BalanceUpdatedTime
			item.Balance = channel.Balance
			item.Status = resolveChannelBalanceAlertStatus(channel.Balance, threshold)
		}
		item.ChannelIDs = append(item.ChannelIDs, channel.Id)
		item.ChannelNames = append(item.ChannelNames, channel.Name)
	}
	result := make([]channelBalanceAlertSiteResponse, 0, len(sites))
	for _, site := range sites {
		result = append(result, *site)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Status != result[j].Status {
			return result[i].Status < result[j].Status
		}
		return result[i].Balance < result[j].Balance
	})
	return result, nil
}

func resolveChannelBalanceAlertStatus(balance float64, threshold float64) string {
	if balance <= 0 {
		return "empty"
	}
	if threshold > 0 && balance <= threshold {
		return "low"
	}
	return "ok"
}

func resolveCodexUsageAlertStatus(limited bool) string {
	if limited {
		return "limited"
	}
	return "ok"
}

func PreviewChannelBalanceAlertSites(c *gin.Context) {
	sites, err := collectChannelBalanceAlertSitePreview()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"config": currentChannelBalanceAlertConfig(),
			"sites":  sites,
		},
	})
}

func CheckChannelBalanceAlertSites(c *gin.Context) {
	if err := runAllChannelsBalanceRefresh(false); err != nil {
		common.ApiError(c, err)
		return
	}
	PreviewChannelBalanceAlertSites(c)
}

func TestChannelBalanceAlertEmail(c *gin.Context) {
	var req struct {
		Emails string `json:"emails"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	emails, err := normalizeChannelBalanceAlertEmails(req.Emails)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if emails == "" {
		_, configuredEmails, _, _, _ := common.GetChannelBalanceAlertConfigSnapshot()
		emails = configuredEmails
	}
	if strings.TrimSpace(emails) == "" {
		common.ApiError(c, errors.New("请先填写预警邮箱"))
		return
	}
	content := "这是一封上游余额预警测试邮件。收到这封邮件说明 SMTP 与预警邮箱配置可用。"
	if err := common.SendEmail("上游余额预警测试", emails, content); err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func AutomaticallyUpdateChannels(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Minute)
		common.SysLog("updating all channels")
		_ = runAllChannelsBalanceRefresh(false)
		common.SysLog("channels update done")
	}
}

func StartChannelUpstreamBalanceAlertTask() {
	channelUpstreamBalanceAlertTaskOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		go func() {
			common.SysLog("upstream balance alert task started")
			for {
				enabled, _, _, intervalMinutes, _ := common.GetChannelBalanceAlertConfigSnapshot()
				if !common.IsChannelBalanceAlertIntervalAllowed(intervalMinutes) {
					intervalMinutes = channelUpstreamBalanceAlertDefaultIntervalMinutes
				}
				interval := time.Duration(intervalMinutes) * time.Minute
				if enabled {
					_ = runAllChannelsBalanceRefresh(true)
				}
				time.Sleep(interval)
			}
		}()
	})
}
