package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const (
	defaultRealtimeVoiceModel      = "qwen3.8-omni-flash-realtime"
	defaultRealtimeVoiceTTLSeconds = 180
	minRealtimeVoiceTTLSeconds     = 60
	maxRealtimeVoiceTTLSeconds     = 300
)

type realtimeVoiceConfig struct {
	apiKey        string
	workspaceHost string
	scheme        string
	model         string
	allowlist     map[int]struct{}
	ttlSeconds    int
}

func (cfg realtimeVoiceConfig) configured() bool {
	return cfg.apiKey != "" && cfg.workspaceHost != "" && cfg.model != ""
}

func (cfg realtimeVoiceConfig) isAllowed(userID int) bool {
	if userID <= 0 || len(cfg.allowlist) == 0 {
		return false
	}
	_, ok := cfg.allowlist[userID]
	return ok
}

func parseRealtimeWorkspaceHost(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.ContainsAny(s, "?#@ \t\r\n") {
		return "", errors.New("REALTIME_VOICE_WORKSPACE_HOST contains invalid characters")
	}
	toParse := s
	if !strings.Contains(toParse, "://") {
		toParse = "https://" + toParse
	}
	parsed, err := url.Parse(toParse)
	if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("invalid REALTIME_VOICE_WORKSPACE_HOST URL")
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", errors.New("REALTIME_VOICE_WORKSPACE_HOST must use https")
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Host, "."))
	if host == "" || !model.IsOfficialAliyunModelStudioBaseURL("https://"+host) {
		return "", errors.New("REALTIME_VOICE_WORKSPACE_HOST must be an official Aliyun Model Studio host")
	}
	return host, nil
}

func loadRealtimeVoiceConfig() (realtimeVoiceConfig, error) {
	host, err := parseRealtimeWorkspaceHost(os.Getenv("REALTIME_VOICE_WORKSPACE_HOST"))
	if err != nil {
		return realtimeVoiceConfig{}, err
	}
	cfg := realtimeVoiceConfig{
		workspaceHost: host,
		scheme:        "https",
		model:         strings.TrimSpace(os.Getenv("REALTIME_VOICE_MODEL")),
		allowlist:     parseRealtimeAllowlistUserIDs(os.Getenv("REALTIME_VOICE_ALLOWLIST_USER_IDS")),
		ttlSeconds:    defaultRealtimeVoiceTTLSeconds,
	}
	if cfg.model == "" {
		cfg.model = defaultRealtimeVoiceModel
	}
	if rawTTL := strings.TrimSpace(os.Getenv("REALTIME_VOICE_TOKEN_TTL_SECONDS")); rawTTL != "" {
		if parsed, parseErr := strconv.Atoi(rawTTL); parseErr == nil {
			if parsed < minRealtimeVoiceTTLSeconds {
				parsed = minRealtimeVoiceTTLSeconds
			} else if parsed > maxRealtimeVoiceTTLSeconds {
				parsed = maxRealtimeVoiceTTLSeconds
			}
			cfg.ttlSeconds = parsed
		}
	}
	if key := strings.TrimSpace(os.Getenv("REALTIME_VOICE_API_KEY")); key != "" {
		cfg.apiKey = key
	} else if filePath := strings.TrimSpace(os.Getenv("REALTIME_VOICE_API_KEY_FILE")); filePath != "" {
		raw, readErr := os.ReadFile(filePath)
		if readErr != nil {
			return realtimeVoiceConfig{}, fmt.Errorf("read REALTIME_VOICE_API_KEY_FILE: %w", readErr)
		}
		cfg.apiKey = strings.TrimSpace(string(raw))
	}
	return cfg, nil
}

func parseRealtimeAllowlistUserIDs(raw string) map[int]struct{} {
	out := make(map[int]struct{})
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.Atoi(part)
		if err == nil && id > 0 {
			out[id] = struct{}{}
		}
	}
	return out
}

func newRealtimeVoiceHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type bailianTokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expires_at"`
}

func mintBailianRealtimeToken(ctx context.Context, client *http.Client, cfg realtimeVoiceConfig) (bailianTokenResponse, error) {
	if client == nil {
		client = newRealtimeVoiceHTTPClient()
	}
	scheme := cfg.scheme
	if scheme == "" {
		scheme = "https"
	}
	endpoint := fmt.Sprintf("%s://%s/api/v1/tokens?expire_in_seconds=%d", scheme, cfg.workspaceHost, cfg.ttlSeconds)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return bailianTokenResponse{}, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return bailianTokenResponse{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if err != nil {
		return bailianTokenResponse{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return bailianTokenResponse{}, fmt.Errorf("upstream token mint HTTP %d", resp.StatusCode)
	}
	var parsed bailianTokenResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return bailianTokenResponse{}, fmt.Errorf("parse upstream token response: %w", err)
	}
	parsed.Token = strings.TrimSpace(parsed.Token)
	if !strings.HasPrefix(parsed.Token, "st-") {
		return bailianTokenResponse{}, errors.New("upstream did not return an ephemeral st- token")
	}
	return parsed, nil
}

func writeRealtimeVoiceStatus(c *gin.Context, userID int) {
	cfg, err := loadRealtimeVoiceConfig()
	if err != nil {
		common.SysError("realtime voice config error: " + err.Error())
		common.ApiSuccess(c, gin.H{"enabled": false, "allowed": false})
		return
	}
	if !cfg.configured() || len(cfg.allowlist) == 0 {
		common.ApiSuccess(c, gin.H{"enabled": false, "allowed": false})
		return
	}
	allowed := cfg.isAllowed(userID)
	out := gin.H{
		"enabled": true,
		"allowed": allowed,
	}
	if allowed {
		out["model"] = cfg.model
		out["ttl_seconds"] = cfg.ttlSeconds
	}
	common.ApiSuccess(c, out)
}

func writeRealtimeVoiceToken(c *gin.Context, client *http.Client, cfg realtimeVoiceConfig, userID int) {
	if !cfg.configured() || len(cfg.allowlist) == 0 {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"success": false,
			"message": "实时语音导演暂未配置",
		})
		return
	}
	if !cfg.isAllowed(userID) {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"message": "当前账号暂未开通实时语音导演内测",
		})
		return
	}
	minted, err := mintBailianRealtimeToken(c.Request.Context(), client, cfg)
	if err != nil {
		common.SysError(fmt.Sprintf("realtime voice token mint failed user=%d err=%s", userID, err.Error()))
		c.JSON(http.StatusBadGateway, gin.H{
			"success": false,
			"message": "实时语音凭证签发失败，请稍后重试",
		})
		return
	}
	wsScheme := "wss"
	if cfg.scheme == "http" {
		wsScheme = "ws"
	}
	wsURL := fmt.Sprintf("%s://%s/api-ws/v1/realtime?model=%s", wsScheme, cfg.workspaceHost, url.QueryEscape(cfg.model))
	common.SysLog(fmt.Sprintf("realtime voice token minted user=%d model=%s ttl=%d", userID, cfg.model, cfg.ttlSeconds))
	common.ApiSuccess(c, gin.H{
		"token":              minted.Token,
		"expires_at":         minted.ExpiresAt,
		"expires_in_seconds": cfg.ttlSeconds,
		"model":              cfg.model,
		"ws_url":             wsURL,
	})
}

// GetRealtimeVoiceStatus reports whether live voice director is enabled and
// allowed for the current signed-in web user (session/UserAuth).
func GetRealtimeVoiceStatus(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	writeRealtimeVoiceStatus(c, c.GetInt("id"))
}

// CreateRealtimeVoiceToken mints a short-lived Bailian ephemeral token for an
// allowlisted web user (session/UserAuth). The configured permanent key MUST be
// restricted strictly to qwen3.8-omni-flash-realtime in the Bailian console
// because Aliyun temporary tokens inherit its permissions.
func CreateRealtimeVoiceToken(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	cfg, err := loadRealtimeVoiceConfig()
	if err != nil {
		common.SysError("realtime voice config error: " + err.Error())
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "实时语音导演暂未配置"})
		return
	}
	writeRealtimeVoiceToken(c, newRealtimeVoiceHTTPClient(), cfg, c.GetInt("id"))
}

// GetDesktopRealtimeVoiceStatus serves /v1/beeftv/realtime/voice/status for
// Desktop and Web OAuth session tokens (rejecting raw manually created API keys).
func GetDesktopRealtimeVoiceStatus(c *gin.Context) {
	_, _, user, ok := loadBeefTVConnection(c)
	if !ok {
		return
	}
	writeRealtimeVoiceStatus(c, user.Id)
}

// CreateDesktopRealtimeVoiceToken serves /v1/beeftv/realtime/voice/token for
// Desktop and Web OAuth session tokens (rejecting raw manually created API keys).
func CreateDesktopRealtimeVoiceToken(c *gin.Context) {
	_, _, user, ok := loadBeefTVConnection(c)
	if !ok {
		return
	}
	cfg, err := loadRealtimeVoiceConfig()
	if err != nil {
		common.SysError("realtime voice config error: " + err.Error())
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "实时语音导演暂未配置"})
		return
	}
	writeRealtimeVoiceToken(c, newRealtimeVoiceHTTPClient(), cfg, user.Id)
}
