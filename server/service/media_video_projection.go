package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

// VideoSubmissionScope builds the durable idempotency scope for a submission.
// BeefTV desktop sessions scope by account (market + user_id) so reconnecting
// or rotating desktop tokens on the same account never strands in-flight tasks.
// Manual Open API keys stay strictly isolated by token_id.
func VideoSubmissionScope(caller MediaTaskCaller, ref string) string {
	if caller.DesktopManaged {
		return fmt.Sprintf("desktop:%s:%d:%s", caller.Market, caller.UserID, ref)
	}
	return fmt.Sprintf("%s:%d:%d:%s", caller.Market, caller.UserID, caller.TokenID, ref)
}

// Identical to the existing video claim, including for legacy attempts. Changing
// the endpoint or protocol changes its fingerprint, never its paid identity.
func VideoSubmissionIdentity(caller MediaTaskCaller, ref string) string {
	sum := sha256.Sum256([]byte(VideoSubmissionScope(caller, ref)))
	return hex.EncodeToString(sum[:])
}

func FindManagedVideoSubmission(ctx context.Context, caller MediaTaskCaller, ref string) (*model.VideoSubmission, string, error) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || !ValidMediaTaskRef(ref) || model.DB == nil {
		return nil, "", gorm.ErrRecordNotFound
	}
	db := model.DB.WithContext(ctx)
	primaryScope := VideoSubmissionScope(caller, ref)
	primarySum := sha256.Sum256([]byte(primaryScope))
	var row model.VideoSubmission
	q := db.Where("id = ? AND user_id = ? AND market = ?", hex.EncodeToString(primarySum[:]), caller.UserID, caller.Market)
	if !caller.DesktopManaged {
		q = q.Where("token_id = ?", caller.TokenID)
	}
	err := q.First(&row).Error
	if err == nil {
		allowed, checkErr := ManagedTaskTokenAllowed(caller, row.TokenID)
		if checkErr != nil {
			return nil, "", checkErr
		}
		if !allowed {
			return nil, "", gorm.ErrRecordNotFound
		}
		return &row, primaryScope, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) || !caller.DesktopManaged {
		return nil, "", err
	}
	tokenIDs, err := legacyDesktopTokenCandidates(caller)
	if err != nil {
		return nil, "", err
	}
	if len(tokenIDs) == 0 {
		return nil, "", gorm.ErrRecordNotFound
	}
	candidates := make([]string, 0, len(tokenIDs))
	scopeByID := make(map[string]string, len(tokenIDs))
	for _, tid := range tokenIDs {
		legacyCaller := MediaTaskCaller{UserID: caller.UserID, TokenID: tid, Market: caller.Market}
		legacyScope := VideoSubmissionScope(legacyCaller, ref)
		legacySum := sha256.Sum256([]byte(legacyScope))
		legacyID := hex.EncodeToString(legacySum[:])
		candidates = append(candidates, legacyID)
		scopeByID[legacyID] = legacyScope
	}
	if err := db.Where("id IN ? AND user_id = ? AND market = ?", candidates, caller.UserID, caller.Market).Order("created_at desc").First(&row).Error; err != nil {
		return nil, "", err
	}
	allowed, checkErr := ManagedTaskTokenAllowed(caller, row.TokenID)
	if checkErr != nil {
		return nil, "", checkErr
	}
	if !allowed {
		return nil, "", gorm.ErrRecordNotFound
	}
	return &row, scopeByID[row.ID], nil
}

// Read durable local metadata only. This never polls a supplier, queues a copy,
// opens video content, or modifies a task, reservation or storage lease.
func ResolveManagedVideoTask(ctx context.Context, caller MediaTaskCaller, ref string) (dto.MediaTaskProjection, error) {
	return resolveManagedVideoTask(ctx, caller, ref, "video")
}

func ResolveManagedTask(ctx context.Context, caller MediaTaskCaller, ref, kind string) (dto.MediaTaskProjection, error) {
	switch kind {
	case "image":
		return ResolveManagedImageTask(ctx, caller, ref)
	case "video", "upscale", "audio":
		return resolveManagedVideoTask(ctx, caller, ref, kind)
	case "":
		return resolveManagedTaskAuto(ctx, caller, ref)
	default:
		return dto.MediaTaskProjection{}, ErrMediaTaskNotFound
	}
}

func resolveManagedTaskAuto(ctx context.Context, caller MediaTaskCaller, ref string) (dto.MediaTaskProjection, error) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || !ValidMediaTaskRef(ref) || model.DB == nil {
		return dto.MediaTaskProjection{}, ErrMediaTaskNotFound
	}
	imgOut, imgErr := ResolveManagedImageTask(ctx, caller, ref)
	if imgErr != nil && !errors.Is(imgErr, ErrMediaTaskNotFound) {
		return dto.MediaTaskProjection{}, imgErr
	}
	vidOut, vidErr := resolveManagedVideoTask(ctx, caller, ref, "")
	if vidErr != nil && !errors.Is(vidErr, ErrMediaTaskNotFound) {
		return dto.MediaTaskProjection{}, vidErr
	}
	switch {
	case imgErr == nil && vidErr == nil:
		return dto.MediaTaskProjection{}, ErrMediaTaskAmbiguous
	case imgErr == nil:
		return imgOut, nil
	case vidErr == nil:
		return vidOut, nil
	default:
		return dto.MediaTaskProjection{}, ErrMediaTaskNotFound
	}
}

// FindManagedVideoSubmissionByTaskID is a read-only fallback for GET /v1/media/tasks/{id}
// and exhausted-token read recovery when callers pass the server-generated task_id (task_...)
// instead of task_ref. Never call this from POST idempotency guards.
func FindManagedVideoSubmissionByTaskID(ctx context.Context, caller MediaTaskCaller, taskID string) (*model.VideoSubmission, error) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || !strings.HasPrefix(taskID, "task_") || !ValidMediaTaskRef(taskID) || model.DB == nil {
		return nil, gorm.ErrRecordNotFound
	}
	db := model.DB.WithContext(ctx)
	var row model.VideoSubmission
	q := db.Where("public_task_id = ? AND user_id = ? AND market = ?", taskID, caller.UserID, caller.Market)
	if !caller.DesktopManaged {
		q = q.Where("token_id = ?", caller.TokenID)
	}
	if err := q.Order("created_at desc").First(&row).Error; err != nil {
		return nil, err
	}
	allowed, checkErr := ManagedTaskTokenAllowed(caller, row.TokenID)
	if checkErr != nil {
		return nil, checkErr
	}
	if !allowed {
		return nil, gorm.ErrRecordNotFound
	}
	return &row, nil
}

func resolveManagedVideoTask(ctx context.Context, caller MediaTaskCaller, ref, kind string) (dto.MediaTaskProjection, error) {
	out := dto.MediaTaskProjection{TaskRef: ref, MediaType: kind, Status: "queued", Outputs: []dto.MediaTaskOutput{}}
	if caller.UserID <= 0 || caller.TokenID <= 0 || !ValidMediaTaskRef(ref) || model.DB == nil {
		return out, ErrMediaTaskNotFound
	}
	db := model.DB.WithContext(ctx)
	foundRow, _, err := FindManagedVideoSubmission(ctx, caller, ref)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		foundRow, err = FindManagedVideoSubmissionByTaskID(ctx, caller, ref)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, ErrMediaTaskNotFound
	}
	if err != nil {
		return out, err
	}
	row := *foundRow
	// Batch claims point to their first task too. Never silently return one video
	// and report the entire batch as completed.
	var batches int64
	if err := db.Model(&model.VideoBatch{}).Where("submission_id = ?", row.ID).Count(&batches).Error; err != nil {
		return out, err
	}
	if row.RequestedCount > 1 || batches > 0 {
		if out.MediaType == "" {
			out.MediaType = "video"
		}
		out.Status = "unknown"
		out.Error = mediaTaskError("media_batch_query_required", "input", "This original attempt is a batch. Use its original batch query; do not resubmit.")
		return out, nil
	}
	var task model.Task
	// Data may contain historical inline Base64 video. Do not load it into API
	// memory merely to project state; only the owned object locator is needed.
	err = db.Omit("data").Where("task_id = ? AND user_id = ?", row.PublicTaskID, caller.UserID).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if out.MediaType == "" {
			out.MediaType = "video"
		}
		if row.State == "rejected" {
			out.Status = "failed"
			category, reason, text, userMsg := projectedRejection(caller, MediaErrorCategory(row.ResponseCode), row.ResponseCode, row.ResponseBody)
			msg := text
			if msg == "" {
				msg = "The original media request was rejected before a task was created."
			}
			out.Error = withMediaCause(mediaTaskError("media_submission_rejected", category, msg), caller, reason, userMsg, row.RequestID)
		} else {
			out.Status = "unknown"
			out.ReconcileDeadline = model.VideoReconcileDeadline(row.CreatedAt)
			out.ReconcilePending = true
			out.Error = mediaTaskError("media_result_unknown", "unknown", "The original submission is unconfirmed. Query the same task reference; do not resubmit.")
		}
		return out, nil
	}
	if err != nil {
		return out, err
	}
	isAudioTask := task.Platform == constant.TaskPlatformManagedAudio || (task.Platform == constant.TaskPlatformArkSeedAudio && task.Action != "video_translation")
	resolvedKind := kind
	if resolvedKind == "" {
		switch {
		case constant.IsMediaUpscalePlatform(task.Platform):
			resolvedKind = "upscale"
		case isAudioTask:
			resolvedKind = "audio"
		default:
			resolvedKind = "video"
		}
		out.MediaType = resolvedKind
	}
	allowed, checkErr := ManagedTaskTokenAllowed(caller, task.PrivateData.TokenId)
	if checkErr != nil {
		return out, checkErr
	}
	if !allowed || task.PrivateData.WalletMarket != caller.Market || task.ResultHidden() ||
		task.Platform == constant.TaskPlatformTokenHub3D ||
		!model.IsVideoTaskPlatform(task.Platform) || constant.IsMediaUpscalePlatform(task.Platform) != (resolvedKind == "upscale") || isAudioTask != (resolvedKind == "audio") || task.PrivateData.ImageRecovery != nil ||
		(row.TaskID > 0 && task.ID != row.TaskID) || (task.PrivateData.VideoSubmissionID != "" && task.PrivateData.VideoSubmissionID != row.ID) ||
		!modelAllowedByToken(caller.ModelLimited, caller.AllowedModels, seedanceTaskModelName(&task)) {
		return out, ErrMediaTaskNotFound
	}
	out.TaskID = task.TaskID
	out.BillingState = task.PrivateData.BillingState
	out.ReconcileDeadline = model.VideoTaskReconcileDeadline(&task)
	if task.PrivateData.OriginalReservedQuota <= 0 && row.ReservedQuota > 0 {
		task.PrivateData.OriginalReservedQuota = int64(row.ReservedQuota)
	}
	usage := model.TaskUsageDisplayOf(&task)
	out.Quota = common.GetPointer(task.Quota)
	out.ReservedQuota = common.GetPointer(usage.ReservedQuota)
	out.ChargedQuota = common.GetPointer(usage.ChargedQuota)
	out.AdjustmentQuota = common.GetPointer(usage.AdjustmentQuota)
	out.UsageState = usage.State
	switch task.Status {
	case model.TaskStatusNotStart, model.TaskStatusQueued, model.TaskStatusSubmitted, model.TaskStatusSubmitting:
		out.Status = "queued"
		if task.PrivateData.QueuePosition != nil && *task.PrivateData.QueuePosition > 0 {
			if out.Metadata == nil {
				out.Metadata = map[string]json.RawMessage{}
			}
			out.Metadata["queue_position"] = json.RawMessage(strconv.Itoa(*task.PrivateData.QueuePosition))
		}
	case model.TaskStatusInProgress:
		out.Status = "in_progress"
	case model.TaskStatusFailure:
		out.Status = "failed"
		text, code, normCode, allowUserMsg := projectedVideoTaskFailure(caller, &task, row.ResponseBody)
		msg := text
		if msg == "" {
			msg = "The original media task failed. Check its billing state before starting another attempt."
		}
		category := "upstream"
		if normCode == string(types.ErrorCodeUpstreamCrowded) {
			category = "rate_limit"
		}
		userMsg := ""
		if allowUserMsg {
			userMsg = text
		}
		out.Error = withMediaCause(mediaTaskError("media_generation_failed", category, msg), caller, code, userMsg, row.RequestID)
	case model.TaskStatusSuccess:
		out.Status = "in_progress"
		out.Error = mediaTaskError("media_delivery_pending", "delivery", "The original result is being saved. Query the same task reference.")
		if task.PrivateData.BillingState != "" && task.PrivateData.BillingState != model.TaskBillingSettled || task.PrivateData.ExternalVideoOutput {
			applyManagedTaskProgress(&out, &task, resolvedKind)
			return out, nil
		}
		if task.Platform == constant.TaskPlatformArkSeedAudio {
			outputs, extraMeta, deliveryErr := projectSeedAudioOutputs(ctx, &task)
			if deliveryErr == nil && len(outputs) > 0 {
				out.Status, out.Error = "completed", nil
				out.Outputs = outputs
				if len(extraMeta) > 0 {
					if out.Metadata == nil {
						out.Metadata = map[string]json.RawMessage{}
					}
					for k, v := range extraMeta {
						out.Metadata[k] = v
					}
				}
				if usageJSON := projectManagedMediaTaskUsage(ctx, &task); len(usageJSON) > 0 {
					out.Usage = usageJSON
				}
			}
			break
		}
		if resolvedKind == "video" || resolvedKind == "audio" {
			if directURL, directState := ResolveDirectVideoDelivery(&task); directState != DirectVideoStateNone {
				if directState == DirectVideoStateReady {
					out.Status, out.Error = "completed", nil
					out.Outputs = []dto.MediaTaskOutput{{Kind: resolvedKind, URL: directURL}}
					if out.Metadata == nil {
						out.Metadata = map[string]json.RawMessage{}
					}
					out.Metadata["delivery"] = json.RawMessage(`"direct"`)
					attachManagedTaskLastFrameURL(&out, &task)
					attachManagedPrevisMeta(ctx, &out, &task)
					if len(out.Usage) == 0 {
						if usageJSON := projectManagedMediaTaskUsage(ctx, &task); len(usageJSON) > 0 {
							out.Usage = usageJSON
						}
					}
					break
				}
				if directState == DirectVideoStateInvalid {
					out.Status = "failed"
					out.Error = mediaTaskError("media_delivery_failed", "delivery", "The direct media result URL is invalid and cannot be delivered.")
					break
				}
			}
		}
		outputKind := "video"
		var resultURL string
		var deliveryErr error
		if resolvedKind == "upscale" && IsFalUpscaleImage(&task) {
			outputKind = "image"
			resultURL, deliveryErr = FalUpscaleResultURL(ctx, &task)
		} else if resolvedKind == "audio" {
			outputKind = "audio"
			resultURL, deliveryErr = managedAudioTaskURL(ctx, task.PrivateData.ResultObjectKey)
		} else if constant.IsMPSTaskPlatform(task.Platform) {
			resultURL, deliveryErr = MPSVideoResultURL(ctx, &task)
		} else {
			resultURL, deliveryErr = managedVideoTaskURL(ctx, task.PrivateData.ResultObjectKey)
		}
		if deliveryErr == nil {
			out.Status, out.Error = "completed", nil
			out.Outputs = []dto.MediaTaskOutput{{Kind: outputKind, URL: resultURL}}
			attachManagedTaskLastFrameURL(&out, &task)
			attachManagedPrevisMeta(ctx, &out, &task)
			if len(out.Usage) == 0 {
				if usageJSON := projectManagedMediaTaskUsage(ctx, &task); len(usageJSON) > 0 {
					out.Usage = usageJSON
				}
			}
			if task.Platform == constant.TaskPlatformMPSSubtitleErase {
				if subs, ok := GetMPSTaskSubtitles(ctx, &task); ok && subs != nil && (subs.OriginText != "" || subs.TranslatedText != "") {
					subPayload := map[string]string{"format": subs.Format}
					if subs.OriginText != "" {
						subPayload["origin_text"] = subs.OriginText
					}
					if subs.TranslatedText != "" {
						subPayload["translated_text"] = subs.TranslatedText
					}
					if subs.TargetLang != "" {
						subPayload["target_lang"] = subs.TargetLang
					}
					if encoded, mErr := common.Marshal(subPayload); mErr == nil {
						if out.Metadata == nil {
							out.Metadata = map[string]json.RawMessage{}
						}
						out.Metadata["subtitles"] = encoded
					}
				}
			}
		}
	default:
		out.Status = "unknown"
		if task.Status == model.TaskStatusReconciling {
			out.ReconcilePending = true
		}
		out.Error = mediaTaskError("media_result_unknown", "unknown", "The original submission is unconfirmed. Query the same task reference; do not resubmit.")
	}
	applyManagedTaskProgress(&out, &task, resolvedKind)
	return out, nil
}

func applyManagedTaskProgress(out *dto.MediaTaskProjection, task *model.Task, resolvedKind string) {
	if out == nil || task == nil {
		return
	}
	if out.Status == "completed" && strings.TrimSpace(task.Progress) == "" && resolvedKind != "upscale" {
		return
	}
	if pct, ok := receiptProgressIntForStatus(task.Progress, out.Status); ok {
		if out.Metadata == nil {
			out.Metadata = map[string]json.RawMessage{}
		}
		out.Metadata["progress"] = json.RawMessage(strconv.Itoa(pct))
	}
}

func attachManagedTaskLastFrameURL(out *dto.MediaTaskProjection, task *model.Task) {
	if out == nil || task == nil || task.ResultHidden() {
		return
	}
	raw := strings.TrimSpace(task.PrivateData.LastFrameURL)
	if raw == "" {
		return
	}
	if task.PrivateData.Key != "" {
		decoded, _ := url.QueryUnescape(raw)
		if strings.Contains(raw, task.PrivateData.Key) || strings.Contains(decoded, task.PrivateData.Key) {
			return
		}
	}
	if !IsDirectImageHTTPS(raw) {
		return
	}
	encoded, err := common.Marshal(raw)
	if err != nil {
		return
	}
	if out.Metadata == nil {
		out.Metadata = map[string]json.RawMessage{}
	}
	out.Metadata["last_frame_url"] = encoded
}

func attachManagedPrevisMeta(ctx context.Context, out *dto.MediaTaskProjection, task *model.Task) {
	if out == nil || task == nil || !isTokenHubPrevisTask(task) {
		return
	}
	meta, ok := GetTokenHubPrevisProjectionMeta(ctx, task)
	if !ok || meta == nil {
		return
	}
	if out.Metadata == nil {
		out.Metadata = map[string]json.RawMessage{}
	}
	if meta.BlenderURL != "" {
		if encoded, err := common.Marshal(meta.BlenderURL); err == nil {
			out.Metadata["blender_url"] = encoded
		}
	}
	if meta.BriefURL != "" {
		if encoded, err := common.Marshal(meta.BriefURL); err == nil {
			out.Metadata["brief_url"] = encoded
		}
	}
	if meta.RenderDuration > 0 {
		if encoded, err := common.Marshal(meta.RenderDuration); err == nil {
			out.Metadata["render_duration"] = encoded
		}
	}
	if len(meta.Usage) > 0 {
		if encoded, err := common.Marshal(meta.Usage); err == nil {
			out.Usage = encoded
		}
	}
}

func MediaErrorCategory(status int) string {
	switch status {
	case 400, 413, 422:
		return "input"
	case 401, 403:
		return "authorization"
	case 429:
		return "rate_limit"
	default:
		return "upstream"
	}
}

// MediaErrorCategoryQuotaUser marks the caller's own wallet, token or
// subscription quota, so clients ask for a top-up instead of an API key check.
const MediaErrorCategoryQuotaUser = "quota_user"

// pre_consume_token_quota_failed is excluded: a real token shortfall is already
// insufficient_user_quota, so that code means a failed token read or write.
var callerQuotaRejectionReasons = map[string]bool{
	string(types.ErrorCodeInsufficientUserQuota): true,
	// VideoReservationDetails.Reason, sent only with 402.
	"wallet_quota_insufficient":       true,
	"token_quota_insufficient":        true,
	"subscription_inactive":           true,
	"subscription_quota_insufficient": true,
}

// genericReasonCodes are the stable codes the gateway writes in place of a raw
// upstream or internal failure; their text is a template, not a specific cause.
var genericReasonCodes = map[string]bool{
	string(types.ErrorCodeUpstreamCrowded):     true,
	string(types.ErrorCodeUpstreamUnavailable): true,
	string(types.ErrorCodeUpstreamRejected):    true,
	string(types.ErrorCodeUpstreamError):       true,
}

// projectedRejection returns a stored non-2xx response's public category, its
// original code, the sanitized text for message, and the authoritative localized
// user_message (empty when redacted or raw internal passthrough). Our own
// 402/403 quota rejection becomes quota_user; upstream-shaped 402/403 bodies
// are redacted before they are stored, so their codes never reach this check.
func projectedRejection(caller MediaTaskCaller, statusCategory string, status int, body string) (category, reason, text, userMsg string) {
	codes := extractJSONErrorCodes(body, "error.code", "data.reason", "code")
	for _, code := range codes {
		if isInternalFailureCode(types.ErrorCode(code)) {
			return "upstream", string(types.ErrorCodeUpstreamError), "", ""
		}
	}
	if status == http.StatusPaymentRequired || status == http.StatusForbidden {
		for _, code := range codes {
			if !callerQuotaRejectionReasons[code] {
				continue
			}
			// The video reservation message is a fixed English prefix kept for
			// old desktop clients; its amounts give the same wallet copy instead.
			data := gjson.Get(body, "data")
			if code == "wallet_quota_insufficient" && data.Get("available_quota").Exists() && data.Get("required_quota").Exists() {
				copy := i18n.Translate(caller.Lang, i18n.MsgBillingWalletInsufficientEstimate, map[string]any{
					"Balance":  formatWalletQuota(caller.Market, int(data.Get("available_quota").Int())),
					"Required": formatWalletQuota(caller.Market, int(data.Get("required_quota").Int())),
				})
				return MediaErrorCategoryQuotaUser, code, copy, copy
			}
			for _, path := range []string{"error.message", "message"} {
				if text := sanitizeCallerQuotaMessage(gjson.Get(body, path).String()); text != "" {
					return MediaErrorCategoryQuotaUser, code, text, text
				}
			}
			return MediaErrorCategoryQuotaUser, code, "", ""
		}
	}
	if len(codes) > 0 {
		reason = codes[0]
	}
	text, normCode := projectedResponseReasonWithCodeForLang(body, reason, callerUsesChinese(caller.Lang))
	if normCode == string(types.ErrorCodeUpstreamCrowded) {
		statusCategory = "rate_limit"
	}
	if strings.EqualFold(reason, "invalid_request") && isSpecificNormalizedPolicyCode(normCode) {
		reason = normCode
	}
	if allowProjectedUserMessage(text, reason, normCode) {
		userMsg = text
	}
	return statusCategory, reason, text, userMsg
}

// allowProjectedUserMessage ensures raw un-normalized passthrough text under
// generic gateway codes (upstream_error/unavailable/rejected) never bypasses
// client fallbacks as an authoritative user_message, while recognized localized
// gateway copy (and specific non-generic causes) always surfaces cleanly.
func allowProjectedUserMessage(text, reason, normCode string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	if !genericReasonCodes[reason] {
		return true
	}
	if genericReasonCodes[normCode] && normCode != reason {
		return true
	}
	if isSpecificNormalizedPolicyCode(normCode) {
		return true
	}
	return isRecognizedGatewayUserCopy(text)
}

func isRecognizedGatewayUserCopy(text string) bool {
	trimmed := strings.TrimSpace(text)
	switch trimmed {
	case relaycommon.CrowdedTaskPublicMessage,
		relaycommon.CrowdedTaskPublicMessageEN,
		relaycommon.NeutralCrowdedTaskPublicMessage,
		relaycommon.InternalTaskPublicMessage,
		relaycommon.InternalTaskPublicMessageEN,
		relaycommon.NeutralInternalTaskPublicMessage,
		relaycommon.NeutralInternalTaskPublicMessageEN,
		relaycommon.ManagedAudioInternalTaskPublicMessage,
		relaycommon.ManagedAudioInternalTaskPublicMessageEN,
		CrowdedChannelUserMessage,
		"上游服务暂时异常，请稍后重试",
		"模型服务暂时繁忙，本次请求未能完成，请稍后重试。":
		return true
	}
	return strings.HasPrefix(trimmed, "上游服务暂时异常") ||
		strings.HasPrefix(trimmed, "模型服务暂时繁忙") ||
		strings.HasPrefix(trimmed, "当前模型不支持这次的设置或内容") ||
		strings.HasPrefix(trimmed, "当前模型暂时无法处理这个请求") ||
		strings.HasPrefix(trimmed, "The generation channel is currently busy") ||
		strings.HasPrefix(trimmed, "Upstream generation service encountered an internal error") ||
		strings.HasPrefix(trimmed, "Upstream service encountered an internal error") ||
		strings.HasPrefix(trimmed, "This model rejected the current settings or content") ||
		strings.HasPrefix(trimmed, "This model could not process the request right now")
}

var projectedSecretPattern = regexp.MustCompile(`(?i)(?:\b(?:api[_-]?key|secret[_-]?key|access[_-]?token|refresh[_-]?token|password|token|secret|key)\b["']?\s*[=:：]\s*(?:"[^"]*"|'[^']*'|[^\s,;]+)|\bbearer\s+[^\s,;]+|\bsk-[A-Za-z0-9_.*-]+)`)

func sanitizeProjectedMediaErrorMessage(raw string) string {
	text, _ := projectedMediaReason(raw)
	return text
}

// projectedMediaReason sanitizes a stored reason and reports whether the
// gateway's own normalization replaced it with a template.
func projectedMediaReason(raw string) (string, bool) {
	text, code := projectedMediaReasonWithCodeForLang(raw, "", true)
	return text, genericReasonCodes[code]
}

func projectedMediaReasonWithCodeForLang(raw, fallbackCode string, zh bool) (string, string) {
	text := strings.TrimSpace(raw)
	if text == "" && strings.TrimSpace(fallbackCode) == "" {
		return "", ""
	}
	if text == "" && !relaycommon.ShouldNormalizeTaskPublicError(fallbackCode, "") {
		return "", ""
	}
	text, code := relaycommon.NormalizeTaskPublicErrorForLang(text, fallbackCode, nil, zh)
	return cleanProjectedMediaErrorMessage(text), code
}

func isSpecificNormalizedPolicyCode(code string) bool {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return false
	}
	return strings.EqualFold(trimmed, "content_moderation_rejected") || relaycommon.IsUpstreamMediaPolicyError(trimmed, "")
}

func callerUsesChinese(lang string) bool {
	lower := strings.ToLower(strings.TrimSpace(lang))
	return lower == "" || strings.HasPrefix(lower, "zh")
}

// Our quota copy says 请充值, which NormalizeTaskPublicError reads as a busy
// supplier account. Keep the caller's own balance reason; drop only the id.
func sanitizeCallerQuotaMessage(raw string) string {
	return cleanProjectedMediaErrorMessage(relaycommon.StripGatewayRequestID(strings.TrimSpace(raw)))
}

func hasRawHTTPClientErrorPrefix(lower string) bool {
	for _, prefix := range []string{"post ", "get ", "put ", "head ", "delete ", "patch ", "options "} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func cleanProjectedMediaErrorMessage(text string) string {
	text = strings.TrimSpace(text)
	lower := strings.ToLower(text)
	if strings.Contains(lower, "dial tcp") || strings.Contains(lower, "connection refused") || strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "database is locked") || strings.Contains(lower, "sqlstate") || strings.HasPrefix(lower, "pq: ") ||
		hasRawHTTPClientErrorPrefix(lower) {
		return ""
	}
	text = common.MaskSensitiveInfo(text)
	text = strings.TrimSpace(projectedSecretPattern.ReplaceAllString(text, ""))
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > syncImageFailReasonMaxRunes {
		return string(runes[:syncImageFailReasonMaxRunes]) + "…"
	}
	return text
}

func PublicProjectedTaskFailReason(task *model.Task) string {
	if text := publicProjectedTaskFailReason(task); text != "" {
		return text
	}
	return "image generation failed"
}

func publicProjectedTaskFailReason(task *model.Task) string {
	text, _, _ := publicProjectedTaskFailCause(task)
	return text
}

var (
	publicTaskErrorCodePattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	bareRequestOrHexIDPattern  = regexp.MustCompile(`(?i)^(?:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{24,}|20\d{12}[A-Za-z0-9]{10,})$`)
)

func sanitizePublicTaskErrorCode(raw string) string {
	code := strings.TrimSpace(raw)
	if code == "" || !publicTaskErrorCodePattern.MatchString(code) {
		return ""
	}
	if n, err := strconv.Atoi(code); err == nil && (n == 0 || (n >= 100 && n <= 599)) {
		return ""
	}
	if net.ParseIP(code) != nil || bareRequestOrHexIDPattern.MatchString(code) {
		return ""
	}
	if host, _, err := net.SplitHostPort(code); err == nil && net.ParseIP(host) != nil {
		return ""
	}
	lower := strings.ToLower(code)
	if lower == "failed" || lower == "video_generation_failed" || lower == "image_generation_failed" {
		return ""
	}
	for _, badPrefix := range []string{"http:", "https:", "ws:", "wss:", "sk-", "rk-", "ak-", "req_", "req-", "request_id:", "requestid:", "cgt-", "task_"} {
		if strings.HasPrefix(lower, badPrefix) {
			return ""
		}
	}
	if projectedSecretPattern.MatchString(code) || relaycommon.ContainsTaskPublicRequestID(code) {
		return ""
	}
	return code
}

func extractJSONErrorCodes(raw string, paths ...string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '{' {
		return nil
	}
	var out []string
	for _, path := range paths {
		res := gjson.Get(trimmed, path)
		var candidate string
		switch res.Type {
		case gjson.String:
			candidate = res.Str
		case gjson.Number:
			n := res.Int()
			if float64(n) == res.Num {
				candidate = res.Raw
			}
		}
		if code := sanitizePublicTaskErrorCode(candidate); code != "" {
			out = append(out, code)
		}
	}
	return out
}

// extractTaskJSONErrorCode returns a sanitized string or provider numeric error
// code from a JSON payload while ignoring 0 and HTTP status numbers (100-599).
// Uses gjson prefix extraction first so truncated (>8KB) diagnostics still
// yield their code, falling back to UnwrapUpstreamEnvelope for non-standard shapes.
func extractTaskJSONErrorCode(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '{' {
		return ""
	}
	if codes := extractJSONErrorCodes(trimmed, "error.code", "error.upstream_code", "code", "err_code", "Response.Error.Code", "base_resp.status_code", "detail.code", "detail.type"); len(codes) > 0 {
		return codes[0]
	}
	env := relaycommon.UnwrapUpstreamEnvelope(trimmed)
	for _, candidate := range []string{env.Code, env.SubCode} {
		if code := sanitizePublicTaskErrorCode(candidate); code != "" {
			return code
		}
	}
	return ""
}

// ResolvedTaskFailureCode is the single source of truth for a failed task's
// error code. PrivateData.FailureErrorCode is authoritative with JSON FailReason
// as fallback; public views (operator=false) redact enterprise supplier tokens.
func ResolvedTaskFailureCode(task *model.Task, operator bool) string {
	if task == nil || task.Status != model.TaskStatusFailure {
		return ""
	}
	key := strings.TrimSpace(task.PrivateData.Key)
	if key != "" && strings.Contains(task.FailReason, key) {
		return ""
	}
	code := sanitizePublicTaskErrorCode(task.PrivateData.FailureErrorCode)
	if code == "" {
		code = extractTaskJSONErrorCode(task.FailReason)
	}
	if code == "" || (key != "" && strings.Contains(code, key)) {
		return ""
	}
	if !operator && task.PrivateData.WalletMarket == model.WalletMarketEnterprise {
		lowerCode := strings.ToLower(code)
		for _, secret := range []string{task.Properties.UpstreamModelName, task.Properties.VideoProvider} {
			if s := strings.ToLower(strings.TrimSpace(secret)); s != "" && strings.Contains(lowerCode, s) {
				return ""
			}
		}
	}
	return code
}

// PublicTaskFailureErrorCode returns the sanitized failure code safe to expose
// on public task receipts (including enterprise tasks where raw Data is stripped).
func PublicTaskFailureErrorCode(task *model.Task) string {
	return ResolvedTaskFailureCode(task, false)
}

// publicProjectedTaskFailCause returns the task's sanitized failure text, its
// original code and whether the text is a gateway template. PublicFailReason
// may already have normalized a JSON reason, so ResolvedTaskFailureCode reads
// PrivateData.FailureErrorCode first and FailReason JSON as fallback.
func publicProjectedTaskFailCause(task *model.Task) (text, code string, generic bool) {
	return publicProjectedTaskFailCauseForLang(task, true)
}

func publicProjectedTaskFailCauseForLang(task *model.Task, zh bool) (text, code string, generic bool) {
	text, code, normCode := publicProjectedTaskFailCauseWithCodeForLang(task, zh)
	return text, code, genericReasonCodes[normCode] || genericReasonCodes[code]
}

func publicProjectedTaskFailCauseWithCodeForLang(task *model.Task, zh bool) (text, code, normalized string) {
	if task == nil {
		return "", "", ""
	}
	reason := strings.TrimSpace(task.PublicFailReasonForLang(zh))
	if reason == "" {
		return "", "", ""
	}
	key := strings.TrimSpace(task.PrivateData.Key)
	if key != "" && strings.Contains(reason, key) {
		return "", "", ""
	}
	saved := strings.TrimSpace(task.FailReason)
	code = ResolvedTaskFailureCode(task, false)
	_, normalized = relaycommon.NormalizeTaskPublicErrorForLang(saved, code, task.PrivateData.ReferenceMediaKinds, zh)
	text, textNormCode := projectedMediaReasonWithCodeForLang(reason, code, zh)
	if normalized == "" || normalized == "failed" {
		normalized = textNormCode
	}
	if strings.EqualFold(code, "invalid_request") && isSpecificNormalizedPolicyCode(normalized) {
		code = normalized
	}
	return text, code, normalized
}

func projectedResponseReasonWithCodeForLang(responseBody, fallbackCode string, zh bool) (string, string) {
	for _, path := range []string{"error.message", "message"} {
		if raw := strings.TrimSpace(gjson.Get(responseBody, path).String()); raw != "" {
			if text, code := projectedMediaReasonWithCodeForLang(raw, fallbackCode, zh); text != "" {
				return text, code
			}
		}
	}
	if strings.TrimSpace(fallbackCode) != "" {
		return projectedMediaReasonWithCodeForLang("", fallbackCode, zh)
	}
	return "", ""
}

func projectedVideoTaskFailure(caller MediaTaskCaller, task *model.Task, responseBody string) (text, code, normCode string, allowUserMsg bool) {
	zh := callerUsesChinese(caller.Lang)
	text, code, normCode = publicProjectedTaskFailCauseWithCodeForLang(task, zh)
	if text == "" {
		codes := extractJSONErrorCodes(responseBody, "error.code", "data.reason", "code")
		fallbackCode := ""
		if len(codes) > 0 {
			fallbackCode = codes[0]
		}
		text, normCode = projectedResponseReasonWithCodeForLang(responseBody, fallbackCode, zh)
		if code == "" {
			code = fallbackCode
		}
	}
	return text, code, normCode, allowProjectedUserMessage(text, code, normCode)
}

// withMediaCause keeps user_message only in the caller's resolved language:
// a zh caller needs Chinese and any non-zh caller (en, ja, etc.) needs non-Chinese.
// Otherwise user_message is cleared so desktop clients fall back to local copy.
func withMediaCause(e *dto.MediaTaskError, caller MediaTaskCaller, reason, userMessage, requestID string) *dto.MediaTaskError {
	lang := strings.ToLower(strings.TrimSpace(caller.Lang))
	if lang != "" && userMessage != "" {
		chinese := strings.ContainsFunc(userMessage, func(r rune) bool { return unicode.Is(unicode.Han, r) })
		wantZH := callerUsesChinese(lang)
		if (wantZH && !chinese) || (!wantZH && chinese) {
			userMessage = ""
		}
	}
	return e.WithCause(reason, userMessage, requestID)
}

func projectManagedMediaTaskUsage(ctx context.Context, task *model.Task) json.RawMessage {
	if task == nil || task.Status != model.TaskStatusSuccess || task.PrivateData.BillingState != model.TaskBillingSettled || task.PrivateData.BillingShortfallQuota > 0 {
		return nil
	}
	if task.Platform == constant.TaskPlatformManagedAudio {
		return projectManagedAudioTaskUsage(ctx, task)
	}
	sb := model.PublicTaskVideoSecondBilling(task)
	if len(sb) == 0 && task.PrivateData.BillingContext != nil && len(task.PrivateData.BillingContext.VideoSecondBilling) > 0 {
		sb = extractSafeMeasurementBilling(task.PrivateData.BillingContext.VideoSecondBilling)
	}
	if len(sb) == 0 {
		return nil
	}
	mode, _ := sb["billing_mode"].(string)
	if mode != "video_tokens" && mode != "video_seconds" && mode != "kling_v4_seconds" {
		return nil
	}
	usage := map[string]any{
		"billing_mode": mode,
	}
	if res, _ := sb["resolution"].(string); strings.TrimSpace(res) != "" {
		usage["resolution"] = strings.TrimSpace(res)
	}
	if dr, _ := sb["dynamic_range"].(string); strings.TrimSpace(dr) != "" {
		usage["dynamic_range"] = strings.TrimSpace(dr)
	}
	if servedModel, _ := sb["served_model"].(string); strings.TrimSpace(servedModel) != "" {
		usage["served_model"] = strings.TrimSpace(servedModel)
	}
	for _, key := range []string{"total_seconds", "output_seconds", "input_video_seconds", "billable_input_seconds"} {
		if f, ok := positiveUsageFloat(sb[key]); ok {
			usage[key] = f
		}
	}
	if mode == "video_tokens" {
		tokens := positiveUsageInt(sb["total_tokens"])
		if tokens <= 0 {
			return nil
		}
		usage["total_tokens"] = tokens
		// Only mirror total_tokens to completion_tokens when no reference input
		// video seconds were included in the token pool.
		if _, hasInputVideo := usage["input_video_seconds"]; !hasInputVideo {
			usage["completion_tokens"] = tokens
		}
	}
	if mode == "video_seconds" || mode == "kling_v4_seconds" {
		if _, hasTotal := usage["total_seconds"]; !hasTotal {
			if outSec, ok := usage["output_seconds"].(float64); ok && outSec > 0 {
				total := outSec
				if mode == "kling_v4_seconds" {
					if inSec, okIn := usage["input_video_seconds"].(float64); okIn && inSec > 0 {
						total = math.Max(outSec*2, inSec+outSec)
					}
				} else if billedIn, okIn := usage["billable_input_seconds"].(float64); okIn && billedIn > 0 {
					total += billedIn
				} else if inSec, okIn := usage["input_video_seconds"].(float64); okIn && inSec > 0 {
					total += inSec
				}
				usage["total_seconds"] = math.Round(total*1e6) / 1e6
			}
		}
		if _, hasTotal := usage["total_seconds"]; !hasTotal {
			return nil
		}
	}
	encoded, err := common.Marshal(usage)
	if err != nil {
		return nil
	}
	return encoded
}

func projectManagedAudioTaskUsage(ctx context.Context, task *model.Task) json.RawMessage {
	raw := task.Data
	if len(raw) == 0 && model.DB != nil && task.ID > 0 {
		var row struct {
			Data []byte
		}
		if err := model.DB.WithContext(ctx).Model(&model.Task{}).Select("data").Where("id = ?", task.ID).First(&row).Error; err == nil {
			raw = row.Data
		}
	}
	if len(raw) == 0 {
		return nil
	}
	var info relaycommon.TaskInfo
	if common.Unmarshal(raw, &info) != nil || info.TotalTokens <= 0 {
		return nil
	}
	encoded, err := common.Marshal(map[string]any{
		"billing_mode": "audio_tokens",
		"total_tokens": info.TotalTokens,
	})
	if err != nil {
		return nil
	}
	return encoded
}

// extractSafeMeasurementBilling projects price-independent measurement fields
// from settled VideoSecondBilling maps without ever exposing internal supplier
// modes (fal_invoice, mps_video_seconds) or unit price/markup/FX keys.
func extractSafeMeasurementBilling(raw map[string]any) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	rawMode, _ := raw["billing_mode"].(string)
	var publicMode string
	switch rawMode {
	case "video_tokens":
		publicMode = "video_tokens"
	case "video_seconds", "mps_video_seconds", "ark_audio_seconds":
		publicMode = "video_seconds"
	case "kling_v4_seconds":
		publicMode = "kling_v4_seconds"
	case "":
		if positiveUsageInt(raw["total_tokens"]) > 0 {
			publicMode = "video_tokens"
		} else if _, ok := positiveUsageFloat(raw["total_seconds"]); ok {
			publicMode = "video_seconds"
		} else if _, ok := positiveUsageFloat(raw["output_seconds"]); ok {
			publicMode = "video_seconds"
		} else {
			return nil
		}
	default:
		// Internal supplier modes such as fal_invoice fail closed.
		return nil
	}
	out := map[string]any{"billing_mode": publicMode}
	for _, key := range []string{"resolution", "dynamic_range", "served_model", "total_tokens", "total_seconds", "output_seconds", "input_video_seconds", "billable_input_seconds"} {
		if val, ok := raw[key]; ok {
			out[key] = val
		}
	}
	return out
}

func positiveUsageFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0) && n > 0
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0
	case int:
		return float64(n), n > 0
	case int64:
		return float64(n), n > 0
	case json.Number:
		f, err := n.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0
	default:
		return 0, false
	}
}

func positiveUsageInt(v any) int {
	f, ok := positiveUsageFloat(v)
	if !ok {
		return 0
	}
	rounded := math.Round(f)
	if rounded < 1 || rounded > float64(math.MaxInt32) {
		return 0
	}
	return int(rounded)
}

func managedVideoTaskURL(ctx context.Context, key string) (string, error) {
	if _, err := ValidateManagedVideoObject(ctx, key); err != nil {
		return "", err
	}
	store, err := managedVideoStore(key)
	if err != nil {
		return "", err
	}
	var signed string
	if cos, ok := store.(*COSObjectStore); ok {
		// COSObjectStore.SignedURL extends a lease. Queries instead honor the
		// current lease and sign directly, without extending retention.
		var lease model.COSObjectLease
		if err := model.DB.WithContext(ctx).Where("object_key = ? AND state = ? AND expires_at > ?", key, "active", time.Now().Unix()).First(&lease).Error; err != nil {
			return "", err
		}
		ttl := min(managedVideoReadTTL, time.Until(time.Unix(lease.ExpiresAt, 0)))
		if ttl <= 0 {
			return "", errors.New("video signing unavailable")
		}
		signed, err = cos.signedClientReadURLNoExtend(ctx, key, ttl)
	} else if cosVideo, ok := store.(*COSVideoStore); ok {
		signed, err = cosVideo.SignedClientURL(ctx, key, managedVideoReadTTL)
	} else {
		signed, err = store.SignedURL(ctx, key, managedVideoReadTTL)
	}
	if err != nil || !IsDirectImageHTTPS(signed) {
		return "", errors.New("video direct delivery unavailable")
	}
	return signed, nil
}
