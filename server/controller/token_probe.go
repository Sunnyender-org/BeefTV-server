package controller

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	tokenTestDefaultChatModel  = "gpt-5.5"
	tokenTestDefaultImageModel = "gpt-image-2.5"
	tokenTestTimeout           = 90 * time.Second
	tokenTestPreviewMaxBytes   = 300
	tokenTestErrorMaxBytes     = 1000
	// Chat responses are small; image responses can ship multi-MB base64
	// payloads inline (1024x1024 PNG ≈ 1.5MB b64). Use mode-specific caps
	// so we don't truncate a successful image into a JSON-parse failure.
	tokenTestChatBodyLimit  = 64 * 1024
	tokenTestImageBodyLimit = 16 * 1024 * 1024
)

type tokenTestRequest struct {
	Mode  string `json:"mode"`
	Model string `json:"model"`
}

type tokenTestResponse struct {
	Success         bool   `json:"success"`
	Mode            string `json:"mode"`
	Model           string `json:"model"`
	Group           string `json:"group"`
	HTTPStatus      int    `json:"http_status,omitempty"`
	LatencyMs       int64  `json:"latency_ms"`
	ChannelId       int    `json:"channel_id,omitempty"`
	ChannelName     string `json:"channel_name,omitempty"`
	ResponsePreview string `json:"response_preview,omitempty"`
	Error           string `json:"error,omitempty"`
}

// TestToken sends a real request through the relay using the token's own key
// so the owner can verify end-to-end whether this key currently works for
// chat or image-generation. The call deliberately goes through the full
// production path (TokenAuth + Distributor + relay + upstream) — that is the
// point: a synthetic shortcut here could go green while real traffic fails.
//
// Channel attribution comes from the most recent log entry for this token
// after the call returns. RecordConsumeLog / RecordErrorLog are synchronous
// inserts so the row is normally visible by the time we look it up.
func TestToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	userId := c.GetInt("id")
	isAdmin := c.GetInt("role") >= common.RoleAdminUser
	if !operation_setting.IsTokenTestButtonVisibleToAllUsers() && !isAdmin {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"message": "令牌测试功能仅对管理员开放",
		})
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	var req tokenTestRequest
	_ = c.ShouldBindJSON(&req)

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "image" {
		mode = "chat"
	}

	testModel := strings.TrimSpace(req.Model)
	if testModel == "" {
		if mode == "image" {
			testModel = tokenTestDefaultImageModel
		} else {
			testModel = tokenTestDefaultChatModel
		}
	}

	resp := tokenTestResponse{
		Mode:  mode,
		Model: testModel,
		Group: token.Group,
	}

	if token.Status != common.TokenStatusEnabled {
		resp.Error = "令牌当前未启用（已禁用 / 过期 / 额度耗尽）"
		c.JSON(http.StatusOK, resp)
		return
	}

	if token.ModelLimitsEnabled {
		limits := token.GetModelLimitsMap()
		if _, ok := limits[testModel]; !ok {
			resp.Error = fmt.Sprintf("模型 %s 不在该令牌的可用模型清单内", testModel)
			c.JSON(http.StatusOK, resp)
			return
		}
	}

	baseURL, urlErr := resolveLoopbackBaseURL(c)
	if urlErr != nil {
		resp.Error = urlErr.Error()
		c.JSON(http.StatusOK, resp)
		return
	}

	path, bodyBytes, buildErr := buildTokenTestPayload(mode, testModel)
	if buildErr != nil {
		resp.Error = buildErr.Error()
		c.JSON(http.StatusOK, resp)
		return
	}

	httpReq, err := http.NewRequest(http.MethodPost, baseURL+path, bytes.NewReader(bodyBytes))
	if err != nil {
		resp.Error = err.Error()
		c.JSON(http.StatusOK, resp)
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer sk-"+token.GetFullKey())

	// Snapshot the max log id BEFORE the call so we can attribute the
	// channel afterwards without picking up a concurrent unrelated request's
	// log row.
	preCallMaxLogId := latestLogIdForToken(token.Id)

	client := &http.Client{
		Timeout: tokenTestTimeout,
		// We're sending the user's own sk-key in the Authorization header.
		// Refuse to follow redirects so a malicious / misconfigured
		// ServerAddress can't bounce the request (and the bearer token)
		// off to an attacker-controlled host.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	start := time.Now()
	httpResp, err := client.Do(httpReq)
	resp.LatencyMs = time.Since(start).Milliseconds()

	if err != nil {
		resp.Error = err.Error()
		enrichTokenTestWithChannel(&resp, token.Id, preCallMaxLogId, isAdmin)
		c.JSON(http.StatusOK, resp)
		return
	}
	defer httpResp.Body.Close()

	resp.HTTPStatus = httpResp.StatusCode

	bodyLimit := int64(tokenTestChatBodyLimit)
	if mode == "image" {
		bodyLimit = tokenTestImageBodyLimit
	}
	respBytes, readErr := io.ReadAll(io.LimitReader(httpResp.Body, bodyLimit+1))
	truncated := int64(len(respBytes)) > bodyLimit
	if truncated {
		respBytes = respBytes[:bodyLimit]
	}

	if httpResp.StatusCode != http.StatusOK {
		resp.Error = extractTokenTestError(respBytes)
		if resp.Error == "" {
			resp.Error = fmt.Sprintf("HTTP %d", httpResp.StatusCode)
		}
		enrichTokenTestWithChannel(&resp, token.Id, preCallMaxLogId, isAdmin)
		c.JSON(http.StatusOK, resp)
		return
	}

	if truncated {
		resp.Error = fmt.Sprintf("响应体超过 %d 字节上限，可能截断 — 调高 tokenTestImageBodyLimit 或检查上游", bodyLimit)
		enrichTokenTestWithChannel(&resp, token.Id, preCallMaxLogId, isAdmin)
		c.JSON(http.StatusOK, resp)
		return
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		resp.Error = readErr.Error()
		enrichTokenTestWithChannel(&resp, token.Id, preCallMaxLogId, isAdmin)
		c.JSON(http.StatusOK, resp)
		return
	}

	success, preview, validationErr := validateTokenTestResponse(mode, respBytes)
	resp.Success = success
	resp.ResponsePreview = preview
	if !success {
		resp.Error = validationErr
	}
	enrichTokenTestWithChannel(&resp, token.Id, preCallMaxLogId, isAdmin)
	c.JSON(http.StatusOK, resp)
}

// resolveLoopbackBaseURL returns a validated http(s) base URL to loopback
// against. Because we send the user's `sk-` bearer token in the Authorization
// header, a misconfigured / malicious ServerAddress could be used as an
// exfil channel — so we parse it, enforce scheme, and refuse anything that
// looks fishy. Falls back to the inbound request's host when ServerAddress
// is empty (dev setups).
func resolveLoopbackBaseURL(c *gin.Context) (string, error) {
	candidate := strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/")
	if candidate == "" {
		if c.Request == nil || c.Request.Host == "" {
			return "", errors.New("无法解析服务器地址：请在系统设置中配置 ServerAddress")
		}
		scheme := "http"
		if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		candidate = scheme + "://" + c.Request.Host
	}
	parsed, err := url.Parse(candidate)
	if err != nil {
		return "", fmt.Errorf("ServerAddress 解析失败: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("ServerAddress 协议必须是 http/https，当前: %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", errors.New("ServerAddress 缺少 host")
	}
	// Strip path/query/fragment so we always join cleanly with /v1/...
	clean := url.URL{Scheme: parsed.Scheme, Host: parsed.Host}
	return clean.String(), nil
}

// latestLogIdForToken returns the raw DB primary key of the most recent
// log row for this token. We must NOT use model.GetLogByTokenId here
// because formatUserLogs overwrites Log.Id with a display index — the
// returned value would be useless as a race fence.
func latestLogIdForToken(tokenId int) int {
	var row struct {
		Id int
	}
	if err := model.LOG_DB.Table("logs").
		Where("token_id = ?", tokenId).
		Order("id desc").
		Limit(1).
		Select("id").
		Scan(&row).Error; err != nil {
		return 0
	}
	return row.Id
}

func buildTokenTestPayload(mode, testModel string) (path string, body []byte, err error) {
	if mode == "image" {
		path = "/v1/images/generations"
		payload := map[string]any{
			"model":  testModel,
			"prompt": "a cute cat",
			"n":      1,
			"size":   "1024x1024",
		}
		body, err = common.Marshal(payload)
		return
	}
	path = "/v1/chat/completions"
	payload := map[string]any{
		"model": testModel,
		"messages": []map[string]string{
			{"role": "user", "content": "hi"},
		},
		"max_tokens": 16,
	}
	body, err = common.Marshal(payload)
	return
}

func validateTokenTestResponse(mode string, body []byte) (success bool, preview string, errMsg string) {
	if mode == "image" {
		data := gjson.GetBytes(body, "data")
		if !data.IsArray() || len(data.Array()) == 0 {
			return false, "", "上游返回的 data 数组为空"
		}
		first := data.Array()[0]
		url := first.Get("url").String()
		b64 := first.Get("b64_json").String()
		if url == "" && b64 == "" {
			return false, "", "上游返回的图片 url / b64_json 均为空"
		}
		if url != "" {
			return true, url, ""
		}
		return true, fmt.Sprintf("(base64 image, %d chars)", len(b64)), ""
	}
	content := gjson.GetBytes(body, "choices.0.message.content").String()
	if content == "" {
		content = gjson.GetBytes(body, "choices.0.delta.content").String()
	}
	if content == "" {
		return false, "", "返回内容为空"
	}
	return true, truncateForTokenTest(content, tokenTestPreviewMaxBytes), ""
}

func extractTokenTestError(body []byte) string {
	msg := gjson.GetBytes(body, "error.message").String()
	if msg == "" {
		msg = gjson.GetBytes(body, "error.error.message").String()
	}
	if msg == "" {
		msg = gjson.GetBytes(body, "message").String()
	}
	if msg != "" {
		return truncateForTokenTest(msg, tokenTestErrorMaxBytes)
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	return truncateForTokenTest(trimmed, tokenTestErrorMaxBytes)
}

func truncateForTokenTest(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// enrichTokenTestWithChannel reads the log row that was inserted by THIS
// test call (id > preCallMaxLogId) to attribute the channel. The relay
// writes both consume logs (success) and error logs (upstream failure)
// synchronously before returning, so the row is normally visible by the
// time we look it up. The pre-call max id fence prevents picking up an
// unrelated concurrent request's log row.
//
// Visibility:
//   - admin: full info (channel id + channel name)
//   - regular user: nothing populated — channel attribution is an
//     ops/diagnostic detail and channel names in this deployment contain
//     upstream account identifiers that must not leak to end users.
func enrichTokenTestWithChannel(resp *tokenTestResponse, tokenId int, preCallMaxLogId int, isAdmin bool) {
	if !isAdmin {
		return
	}
	var row struct {
		ChannelId int
	}
	if err := model.LOG_DB.Table("logs").
		Where("token_id = ? AND id > ?", tokenId, preCallMaxLogId).
		Order("id desc").
		Limit(1).
		Select("channel_id").
		Scan(&row).Error; err != nil || row.ChannelId == 0 {
		return
	}
	resp.ChannelId = row.ChannelId
	if ch, err := model.CacheGetChannel(row.ChannelId); err == nil && ch != nil {
		resp.ChannelName = ch.Name
	}
}
