package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

// DefaultChannelCooldownDuration is the fallback cooldown applied when an
// upstream signals a usage limit (e.g. "reached your limit", 429) but does not
// provide a Retry-After header. Checking back every ~30 minutes is responsive
// without assuming the full upstream rolling-window length remains.
const DefaultChannelCooldownDuration = 30 * time.Minute

// TransportErrorCooldownDuration is the (shorter) cooldown applied when an
// upstream's TCP/TLS layer is unreachable — connection refused, i/o timeout,
// no such host, context canceled mid-call. These are transient network issues
// that often recover within a minute, so we bench the channel briefly rather
// than for the full 30-minute rate-limit window. The goal: stop the same
// dead channel from being re-picked on subsequent user requests and burning
// 25s per attempt until Cloudflare 524s the whole chain.
const TransportErrorCooldownDuration = 2 * time.Minute

const (
	codexCooldownProbeFailureGraceDuration   = 10 * time.Minute
	codexCooldownProbeMaxConsecutiveFailures = 3
)

// channelCooldownKeywords are case-insensitive substrings of upstream error
// messages that should trigger a temporary cooldown rather than a permanent
// disable. Permanent-disable triggers (invalid_api_key, account_deactivated,
// insufficient_quota) are handled by ShouldDisableChannel and take precedence.
var channelCooldownKeywords = []string{
	"reached your limit",
	"reached your usage limit",
	"rate_limit_exceeded",
	"rate limit reached",
	"5-hour limit",
	"5 hour limit",
	"hourly limit",
	"daily limit",
	"usage limit",
	"too many requests",
}

// transportErrorKeywords are substrings emitted by Go's net/http transport
// layer when the upstream is unreachable. Match these on errors carrying
// ErrorCodeDoRequestFailed — i.e. the request never got a response at all —
// to distinguish recoverable network issues from genuine upstream 5xx bodies.
var transportErrorKeywords = []string{
	"context canceled",
	"context deadline exceeded",
	"connection refused",
	"connection reset",
	"no such host",
	"i/o timeout",
	"tls handshake timeout",
	"network is unreachable",
	"server closed idle connection",
}

type channelCooldownKind int

const (
	channelCooldownNone channelCooldownKind = iota
	channelCooldownRateLimit
	channelCooldownTransport
)

type codexCooldownMetadata struct {
	RetryAfterSeconds      int64 `json:"codex_retry_after_seconds"`
	UsageResetAfterSeconds int64 `json:"codex_usage_reset_after_seconds"`
}

// IsTransportLayerError reports whether the error represents a network-level
// upstream failure (no HTTP response was ever received) — connection refused,
// i/o timeout, context canceled mid-dial, etc. The caller uses this to decide
// whether a cooldown should bypass the channel's AutoBan setting: transport
// failures are objective availability signals, not policy signals, so they're
// safe to cool even on channels admin opted out of auto-management.
func IsTransportLayerError(err *types.NewAPIError) bool {
	if err == nil || err.GetErrorCode() != types.ErrorCodeDoRequestFailed {
		return false
	}
	msg := strings.ToLower(types.UnwrappedErrorText(err))
	for _, kw := range transportErrorKeywords {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}

// ShouldCooldownChannel decides whether a channel error warrants a temporary
// cooldown. Returns the cooldown duration to apply on true.
//
// The check is intentionally narrower than ShouldDisableChannel: it only fires
// for clearly recoverable rate-limit signals. ShouldDisableChannel still owns
// permanent-disable cases (invalid key, deactivated account, etc.) and the
// caller must check it first to ensure permanent disable wins.
func ShouldCooldownChannel(err *types.NewAPIError) (bool, time.Duration) {
	return ShouldCooldownChannelForChannel(0, err)
}

func ShouldCooldownChannelForChannel(channelType int, err *types.NewAPIError) (bool, time.Duration) {
	kind, duration := classifyChannelCooldown(err)
	if kind == channelCooldownNone {
		return false, 0
	}
	if channelType == constant.ChannelTypeCodex && kind == channelCooldownRateLimit {
		if duration, ok := codexRetryAfterDuration(err); ok {
			return true, duration
		}
		return true, DefaultChannelCooldownDuration
	}
	return true, duration
}

func ResolveChannelCooldownForError(channelError types.ChannelError, err *types.NewAPIError, now time.Time) (bool, time.Duration, map[string]interface{}) {
	if now.IsZero() {
		now = time.Now()
	}
	kind, duration := classifyChannelCooldown(err)
	if kind == channelCooldownNone {
		return false, 0, nil
	}
	if channelError.ChannelType != constant.ChannelTypeCodex || kind != channelCooldownRateLimit {
		return true, duration, nil
	}

	if duration < DefaultChannelCooldownDuration {
		duration = DefaultChannelCooldownDuration
	}
	diagnostics := map[string]interface{}{
		"codex_cooldown_source":         "fallback_rate_limit",
		"codex_cooldown_probe_failures": 0,
	}
	if metadata, ok := codexCooldownMetadataFromError(err); ok {
		if metadata.RetryAfterSeconds > 0 {
			duration = maxDuration(duration, time.Duration(metadata.RetryAfterSeconds)*time.Second)
			diagnostics["codex_retry_after_seconds"] = metadata.RetryAfterSeconds
		}
		if metadata.UsageResetAfterSeconds > 0 {
			duration = maxDuration(duration, time.Duration(metadata.UsageResetAfterSeconds)*time.Second)
			diagnostics["codex_cooldown_source"] = "error_metadata"
			diagnostics["codex_usage_reset_after_seconds"] = metadata.UsageResetAfterSeconds
			return true, duration, diagnostics
		}
	}

	if channelError.ChannelId <= 0 || channelError.IsMultiKey {
		return true, duration, diagnostics
	}

	return true, duration, diagnostics
}

// ShouldPreferCooldownOverDisable reports whether a temporary cooldown should
// win even if the admin configured broad auto-disable status codes such as 429.
func ShouldPreferCooldownOverDisable(channelType int, err *types.NewAPIError) bool {
	return false
}

func ShouldCheckCodexUsageLimitAlertForError(channelType int, err *types.NewAPIError) bool {
	return false
}

func classifyChannelCooldown(err *types.NewAPIError) (channelCooldownKind, time.Duration) {
	if err == nil {
		return channelCooldownNone, 0
	}
	if types.IsSkipRetryError(err) {
		return channelCooldownNone, 0
	}
	var onlineTransport *OnlineExperienceChannelTransportError
	if errors.As(err, &onlineTransport) {
		return channelCooldownTransport, TransportErrorCooldownDuration
	}
	msg := strings.ToLower(err.RawError())
	for _, kw := range channelCooldownKeywords {
		if strings.Contains(msg, kw) {
			return channelCooldownRateLimit, DefaultChannelCooldownDuration
		}
	}
	if err.StatusCode == 429 {
		return channelCooldownRateLimit, DefaultChannelCooldownDuration
	}
	// Transport-level failures (TCP timeout / refused / context canceled mid-
	// call) only count when the relay layer tagged them as do_request_failed —
	// we don't want a generic 500 body that happens to contain "i/o timeout"
	// in its text to trigger the wrong cooldown bucket.
	if err.GetErrorCode() == types.ErrorCodeDoRequestFailed {
		transportText := strings.ToLower(err.RawError() + " " + types.UnwrappedErrorText(err))
		for _, kw := range transportErrorKeywords {
			if strings.Contains(transportText, kw) {
				return channelCooldownTransport, TransportErrorCooldownDuration
			}
		}
	}
	return channelCooldownNone, 0
}

func codexRetryAfterDuration(err *types.NewAPIError) (time.Duration, bool) {
	metadata, ok := codexCooldownMetadataFromError(err)
	if !ok {
		return 0, false
	}
	seconds := metadata.RetryAfterSeconds
	if metadata.UsageResetAfterSeconds > seconds {
		seconds = metadata.UsageResetAfterSeconds
	}
	if seconds <= 0 {
		return 0, false
	}
	return time.Duration(seconds) * time.Second, true
}

func codexCooldownMetadataFromError(err *types.NewAPIError) (codexCooldownMetadata, bool) {
	if err == nil || len(err.Metadata) == 0 {
		return codexCooldownMetadata{}, false
	}
	var metadata codexCooldownMetadata
	if unmarshalErr := common.Unmarshal(err.Metadata, &metadata); unmarshalErr != nil {
		return codexCooldownMetadata{}, false
	}
	return metadata, true
}

func maxDuration(a time.Duration, b time.Duration) time.Duration {
	if b > a {
		return b
	}
	return a
}

func durationSeconds(duration time.Duration) int64 {
	if duration <= 0 {
		return 0
	}
	return int64((duration + time.Second - 1) / time.Second)
}

// CooldownChannel marks the channel as auto-disabled with a cooldown_until
// timestamp. A background reaper (RunChannelCooldownReaper) flips the channel
// back to enabled when cooldown_until elapses.
//
// Persistent cooldown respects the admin's AutoBan setting — channels with
// AutoBan=false are protected only within the failing request via the
// per-request exclusion set (see service.ExcludeChannelForRequest).
//
// Race safety:
//   - Refuses to overlay a permanent auto-disable (status=AutoDisabled with
//     cooldown_until=0) so the reaper never accidentally re-enables a channel
//     that admin/system permanently banned.
//   - Refuses to disturb a manually-disabled channel.
//   - Sets status + cooldown_until in a single conditional UPDATE so the reaper
//     can never observe an in-between state.
func CooldownChannel(channelError types.ChannelError, reason string, until time.Time) {
	CooldownChannelWithDiagnostics(channelError, reason, until, nil)
}

func CooldownChannelWithDiagnostics(channelError types.ChannelError, reason string, until time.Time, diagnostics map[string]interface{}) {
	if !common.AutomaticDisableChannelEnabled {
		common.SysLog(fmt.Sprintf("通道「%s」（#%d）触发限速但全局自动禁用/冷却恢复关闭，跳过冷却", channelError.ChannelName, channelError.ChannelId))
		return
	}
	if !channelError.AutoBan {
		common.SysLog(fmt.Sprintf("通道「%s」（#%d）触发限速但 AutoBan 关闭，跳过冷却", channelError.ChannelName, channelError.ChannelId))
		return
	}

	var existing model.Channel
	if err := model.DB.Select("id", "status", "cooldown_until", "other_info").
		Where("id = ?", channelError.ChannelId).First(&existing).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return
		}
		common.SysError(fmt.Sprintf("CooldownChannel lookup error: channel_id=%d, err=%v", channelError.ChannelId, err))
		return
	}
	switch {
	case existing.Status == common.ChannelStatusManuallyDisabled:
		common.SysLog(fmt.Sprintf("通道「%s」（#%d）已手动禁用，跳过冷却覆写", channelError.ChannelName, channelError.ChannelId))
		return
	case existing.Status == common.ChannelStatusAutoDisabled && existing.CooldownUntil == 0:
		// Already permanently auto-disabled (e.g. invalid_api_key) — don't overlay
		// a cooldown that the reaper would later "recover".
		common.SysLog(fmt.Sprintf("通道「%s」（#%d）已永久自动禁用，跳过冷却覆写", channelError.ChannelName, channelError.ChannelId))
		return
	}
	if existing.Status == common.ChannelStatusAutoDisabled && existing.CooldownUntil > until.Unix() {
		until = time.Unix(existing.CooldownUntil, 0)
	}

	displayReason := fmt.Sprintf("[cooldown until %s] %s", until.Format(time.DateTime), reason)
	otherInfo := existing.GetOtherInfo()
	for key, value := range diagnostics {
		if key != "" && value != nil {
			otherInfo[key] = value
		}
	}
	otherInfo["status_reason"] = displayReason
	otherInfo["status_time"] = common.GetTimestamp()
	otherInfoBytes, marshalErr := common.Marshal(otherInfo)
	if marshalErr != nil {
		common.SysError(fmt.Sprintf("CooldownChannel marshal other_info error: channel_id=%d, err=%v", channelError.ChannelId, marshalErr))
		return
	}

	// Atomic transition: only flip from Enabled, or extend an existing cooldown
	// (status=AutoDisabled with non-zero cooldown_until). This guards against
	// racing with the reaper or with an admin manual-disable.
	result := model.DB.Model(&model.Channel{}).
		Where("id = ? AND (status = ? OR (status = ? AND cooldown_until > 0))",
			channelError.ChannelId,
			common.ChannelStatusEnabled,
			common.ChannelStatusAutoDisabled).
		Updates(map[string]interface{}{
			"status":         common.ChannelStatusAutoDisabled,
			"cooldown_until": until.Unix(),
			"other_info":     string(otherInfoBytes),
		})
	if result.Error != nil {
		common.SysError(fmt.Sprintf("CooldownChannel update error: channel_id=%d, err=%v", channelError.ChannelId, result.Error))
		return
	}
	if result.RowsAffected == 0 {
		// Status flipped to Manually/Permanently disabled between the read and
		// write. Treat as benign skip.
		common.SysLog(fmt.Sprintf("通道「%s」（#%d）状态已变更，跳过冷却写入", channelError.ChannelName, channelError.ChannelId))
		return
	}

	model.CacheUpdateChannelStatus(channelError.ChannelId, common.ChannelStatusAutoDisabled)
	if err := model.UpdateAbilityStatus(channelError.ChannelId, false); err != nil {
		common.SysError(fmt.Sprintf("CooldownChannel update ability status error: channel_id=%d, err=%v", channelError.ChannelId, err))
	}

	common.SysLog(fmt.Sprintf("通道「%s」（#%d）触发上游限速，冷却至 %s，原因：%s",
		channelError.ChannelName, channelError.ChannelId,
		until.Format(time.DateTime), reason))

	subject := fmt.Sprintf("通道「%s」（#%d）已限速冷却", channelError.ChannelName, channelError.ChannelId)
	body := fmt.Sprintf("通道「%s」（#%d）触发上游限速，预计 %s 自动恢复，原因：%s",
		channelError.ChannelName, channelError.ChannelId,
		until.Format(time.DateTime), reason)
	NotifyRootUser(formatNotifyType(channelError.ChannelId, common.ChannelStatusAutoDisabled), subject, body)
}

// reapBatchSize bounds how many cooldowns we recover per pass to keep the
// reaper from overloading the cache/abilities path on a startup spike.
const reapBatchSize = 200

// RunChannelCooldownReaper polls the channels table every 60s and re-enables
// any auto-disabled channel whose cooldown_until has elapsed. Designed to be
// launched once at startup as a long-running goroutine.
func RunChannelCooldownReaper() {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	// Run an immediate pass at boot so a freshly-restarted server doesn't keep
	// channels benched for an extra minute.
	reapExpiredChannelCooldowns()
	for range ticker.C {
		reapExpiredChannelCooldowns()
	}
}

func reapExpiredChannelCooldowns() {
	now := time.Now()
	nowUnix := now.Unix()
	var channels []model.Channel
	err := model.DB.
		Select("id", "name", "type", "key", "base_url", "setting", "channel_info", "other_info").
		Where("cooldown_until > 0 AND cooldown_until <= ? AND status = ?",
			nowUnix, common.ChannelStatusAutoDisabled).
		Limit(reapBatchSize).
		Find(&channels).Error
	if err != nil {
		common.SysError(fmt.Sprintf("reap channel cooldowns query error: %v", err))
		return
	}
	for _, ch := range channels {
		// Conditional UPDATE — re-enable only if still auto-disabled with an
		// expired cooldown. If admin manually disabled or another writer cleared
		// cooldown_until in the interim, RowsAffected will be 0 and we skip.
		reaped := false
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			result := tx.Model(&model.Channel{}).
				Where("id = ? AND status = ? AND cooldown_until > 0 AND cooldown_until <= ?",
					ch.Id, common.ChannelStatusAutoDisabled, nowUnix).
				Updates(map[string]interface{}{
					"status":         common.ChannelStatusEnabled,
					"cooldown_until": 0,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return nil
			}
			if err := tx.Model(&model.Ability{}).Where("channel_id = ?", ch.Id).Update("enabled", true).Error; err != nil {
				return err
			}
			reaped = true
			return nil
		})
		if err != nil {
			common.SysError(fmt.Sprintf("reap cooldown transaction error for #%d: %v", ch.Id, err))
			continue
		}
		if !reaped {
			continue
		}
		model.CacheUpdateChannelStatus(ch.Id, common.ChannelStatusEnabled)
		common.SysLog(fmt.Sprintf("通道「%s」（#%d）冷却结束，已自动恢复", ch.Name, ch.Id))
		subject := fmt.Sprintf("通道「%s」（#%d）冷却结束已恢复", ch.Name, ch.Id)
		body := fmt.Sprintf("通道「%s」（#%d）冷却到期，已自动恢复为启用状态。", ch.Name, ch.Id)
		NotifyRootUser(formatNotifyType(ch.Id, common.ChannelStatusEnabled), subject, body)
	}
}
