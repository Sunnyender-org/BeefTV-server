package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

var (
	ErrMediaTaskNotFound  = errors.New("media task not found")
	ErrMediaTaskAmbiguous = errors.New("media task type is ambiguous")
)

type MediaTaskCaller struct {
	UserID, TokenID int
	Market          string
	DesktopManaged  bool
	// Lang selects user_message copy; it never affects ownership.
	Lang          string
	ModelLimited  bool
	AllowedModels map[string]bool
}

func MediaTaskCallerFromContext(c *gin.Context) MediaTaskCaller {
	market := c.GetString("token_site_scope")
	if market == "" {
		market = ResolveSiteContext(c.Request.Host).Market
	}
	limited, allowed := TokenModelAllowlist(c)
	return MediaTaskCaller{
		UserID:         c.GetInt("id"),
		TokenID:        c.GetInt("token_id"),
		Market:         market,
		DesktopManaged: common.GetContextKeyBool(c, constant.ContextKeyTokenDesktopManaged) ||
			common.GetContextKeyBool(c, constant.ContextKeyTokenWebManaged),
		Lang:           i18n.GetLangFromContext(c),
		ModelLimited:   limited,
		AllowedModels:  allowed,
	}
}

func ImageSubmissionScope(caller MediaTaskCaller, ref string) string {
	return "image:" + VideoSubmissionScope(caller, ref)
}

func ImageSubmissionIdentity(caller MediaTaskCaller, ref string) string {
	sum := sha256.Sum256([]byte(ImageSubmissionScope(caller, ref)))
	return hex.EncodeToString(sum[:])
}

// ManagedTaskTokenAllowed checks whether caller may access a task originally
// submitted by taskTokenID. Manual Open API keys remain strictly isolated to
// their own token_id; BeefTV desktop tokens may access any BeefTV desktop
// submission belonging to the same user (including revoked desktop sessions),
// never manual Open API keys or other users' tasks. Transient DB errors are
// returned so callers fail safe (503) instead of treating them as not-found.
func ManagedTaskTokenAllowed(caller MediaTaskCaller, taskTokenID int) (bool, error) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || taskTokenID <= 0 {
		return false, nil
	}
	if taskTokenID == caller.TokenID {
		return true, nil
	}
	if !caller.DesktopManaged || model.DB == nil {
		return false, nil
	}
	return model.IsBeefTVManagedToken(taskTokenID, caller.UserID)
}

// GetOwnedTaskForCaller loads a task by taskID enforcing caller ownership:
// manual Open API keys stay strictly isolated to their own token_id, while
// BeefTV desktop sessions may access any desktop-minted task owned by the same user.
func GetOwnedTaskForCaller(caller MediaTaskCaller, taskID string) (*model.Task, bool, error) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || taskID == "" {
		return nil, false, nil
	}
	if !caller.DesktopManaged {
		return model.GetByTaskIdAndToken(caller.UserID, caller.TokenID, taskID)
	}
	found, exists, err := model.GetByTaskId(caller.UserID, taskID)
	if err != nil || !exists {
		return found, exists, err
	}
	allowed, err := ManagedTaskTokenAllowed(caller, found.PrivateData.TokenId)
	if err != nil {
		return nil, false, err
	}
	if !allowed {
		return nil, false, nil
	}
	return found, true, nil
}

func legacyDesktopTokenCandidates(caller MediaTaskCaller) ([]int, error) {
	if !caller.DesktopManaged || caller.UserID <= 0 {
		return nil, nil
	}
	seen := map[int]struct{}{}
	out := make([]int, 0, 8)
	if caller.TokenID > 0 {
		seen[caller.TokenID] = struct{}{}
		out = append(out, caller.TokenID)
	}
	historical, err := model.ListBeefTVManagedTokenIDs(caller.UserID, caller.Market, 0)
	if err != nil {
		return nil, err
	}
	for _, id := range historical {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func FindManagedImageSubmission(ctx context.Context, caller MediaTaskCaller, ref string) (*model.ImageSubmission, string, error) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || !ValidMediaTaskRef(ref) || model.DB == nil {
		return nil, "", gorm.ErrRecordNotFound
	}
	db := model.DB.WithContext(ctx)
	primaryScope := ImageSubmissionScope(caller, ref)
	primarySum := sha256.Sum256([]byte(primaryScope))
	var row model.ImageSubmission
	err := db.First(&row, "id = ?", hex.EncodeToString(primarySum[:])).Error
	if err == nil {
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
		legacyScope := ImageSubmissionScope(legacyCaller, ref)
		legacySum := sha256.Sum256([]byte(legacyScope))
		legacyID := hex.EncodeToString(legacySum[:])
		candidates = append(candidates, legacyID)
		scopeByID[legacyID] = legacyScope
	}
	if err := db.Where("id IN ?", candidates).Order("created_at desc").First(&row).Error; err != nil {
		return nil, "", err
	}
	return &row, scopeByID[row.ID], nil
}

func managedImageTaskVisible(caller MediaTaskCaller, task *model.Task) bool {
	return task != nil &&
		task.PrivateData.WalletMarket == caller.Market &&
		!task.ResultHidden() &&
		modelAllowedByToken(caller.ModelLimited, caller.AllowedModels, seedanceTaskModelName(task))
}

func loadOwnedImageTask(ctx context.Context, caller MediaTaskCaller, taskID string, requireSyncImagePlatform bool) (*model.Task, bool, error) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || taskID == "" || model.DB == nil {
		return nil, false, nil
	}
	q := model.DB.WithContext(ctx).Omit("data").Where("user_id = ? AND task_id = ?", caller.UserID, taskID)
	if requireSyncImagePlatform {
		q = q.Where("platform = ?", constant.TaskPlatformSyncImage)
	}
	var task model.Task
	err := q.First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	allowed, err := ManagedTaskTokenAllowed(caller, task.PrivateData.TokenId)
	if err != nil {
		return nil, false, err
	}
	if !allowed || !managedImageTaskVisible(caller, &task) {
		return nil, false, nil
	}
	return &task, true, nil
}

// findManagedImageSubmissionAndTaskByTaskID is a read-only fallback for GET /v1/media/tasks/{id}
// when callers pass the server-generated task_id (task_...) of a managed image task.
// It resolves ownership via the indexed tasks.task_id lookup with Omit("data") and
// platform='sync_image' first, then loads the matching ImageSubmission via its indexed
// request_id without scanning image_submissions. Never call this from POST idempotency guards.
func findManagedImageSubmissionAndTaskByTaskID(ctx context.Context, caller MediaTaskCaller, taskID string) (*model.ImageSubmission, *model.Task, error) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || !strings.HasPrefix(taskID, "task_") || !ValidMediaTaskRef(taskID) || model.DB == nil {
		return nil, nil, gorm.ErrRecordNotFound
	}
	task, exists, err := loadOwnedImageTask(ctx, caller, taskID, true)
	if err != nil {
		return nil, nil, err
	}
	if !exists || task == nil {
		return nil, nil, gorm.ErrRecordNotFound
	}
	isManaged := task.PrivateData.MediaProtocol == ManagedMediaProtocolV1 ||
		(task.PrivateData.ImageRecovery != nil && task.PrivateData.ImageRecovery.MediaProtocol == ManagedMediaProtocolV1)
	if !isManaged {
		return nil, nil, gorm.ErrRecordNotFound
	}
	reqID := ""
	if task.PrivateData.ImageRecovery != nil {
		reqID = strings.TrimSpace(task.PrivateData.ImageRecovery.RequestID)
	}
	if reqID == "" {
		reqID = strings.TrimSpace(task.PrivateData.FundingRequestID)
	}
	if reqID == "" {
		return nil, nil, gorm.ErrRecordNotFound
	}
	var row model.ImageSubmission
	if err := model.DB.WithContext(ctx).
		Where("request_id = ? AND task_id = ? AND media_protocol = ?", reqID, task.TaskID, ManagedMediaProtocolV1).
		Order("created_at desc").
		First(&row).Error; err != nil {
		return nil, nil, err
	}
	return &row, task, nil
}

// FindManagedImageSubmissionByTaskID is a read-only fallback for GET /v1/media/tasks/{id}
// and exhausted-token read recovery when callers pass the server-generated task_id (task_...).
// Never call this from POST idempotency guards.
func FindManagedImageSubmissionByTaskID(ctx context.Context, caller MediaTaskCaller, taskID string) (*model.ImageSubmission, error) {
	row, _, err := findManagedImageSubmissionAndTaskByTaskID(ctx, caller, taskID)
	return row, err
}

func ResolveManagedImageTask(ctx context.Context, caller MediaTaskCaller, ref string) (dto.MediaTaskProjection, error) {
	out := dto.MediaTaskProjection{TaskRef: ref, MediaType: "image", Status: "queued", Outputs: []dto.MediaTaskOutput{}}
	if caller.UserID <= 0 || caller.TokenID <= 0 || !ValidMediaTaskRef(ref) || model.DB == nil {
		return out, ErrMediaTaskNotFound
	}
	foundRow, _, err := FindManagedImageSubmission(ctx, caller, ref)
	var preloadedTask *model.Task
	if errors.Is(err, gorm.ErrRecordNotFound) {
		foundRow, preloadedTask, err = findManagedImageSubmissionAndTaskByTaskID(ctx, caller, ref)
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return out, ErrMediaTaskNotFound
		}
		return out, err
	}
	row := *foundRow
	expiry := row.CreatedAt + int64(ImageReceiptRetention/time.Second)
	var task *model.Task
	if row.TaskID != "" {
		found := preloadedTask
		if found == nil {
			var exists bool
			found, exists, err = loadOwnedImageTask(ctx, caller, row.TaskID, false)
			if err != nil {
				return out, err
			}
			if !exists {
				return out, ErrMediaTaskNotFound
			}
		}
		task = found
		out.TaskID = task.TaskID
		out.BillingState = task.PrivateData.BillingState
		if task.Platform == "video" || task.Platform == constant.TaskPlatformSyncImage {
			out.ReconcileDeadline = model.VideoTaskReconcileDeadline(task)
		}
		usage := model.TaskUsageDisplayOf(task)
		out.Quota = common.GetPointer(task.Quota)
		out.ReservedQuota = common.GetPointer(usage.ReservedQuota)
		out.ChargedQuota = common.GetPointer(usage.ChargedQuota)
		out.AdjustmentQuota = common.GetPointer(usage.AdjustmentQuota)
		out.UsageState = usage.State
		switch task.Status {
		case model.TaskStatusSubmitting:
			if task.PrivateData.MediaDispatchStarted {
				out.Status = "in_progress"
			}
		case model.TaskStatusInProgress:
			out.Status = "in_progress"
		case model.TaskStatusReconciling, model.TaskStatusUnknown:
			out.Status = "unknown"
			if task.Status == model.TaskStatusReconciling {
				out.ReconcilePending = true
			}
			out.Error = mediaTaskError("media_result_unknown", "unknown", "The original submission outcome is unconfirmed. Keep this task reference; do not resubmit.")
		case model.TaskStatusSuccess:
			out.Status = "in_progress"
		case model.TaskStatusFailure:
			out.Status = "failed"
			text, code, normCode := publicProjectedTaskFailCauseWithCodeForLang(task, callerUsesChinese(caller.Lang))
			msg := "The original media task failed."
			if text != "" {
				msg = text
			}
			category := "upstream"
			if normCode == string(types.ErrorCodeUpstreamCrowded) {
				category = "rate_limit"
			}
			userMsg := ""
			if allowProjectedUserMessage(text, code, normCode) {
				userMsg = text
			}
			out.Error = withMediaCause(mediaTaskError("media_generation_failed", category, msg), caller, code, userMsg, row.RequestID)
		}
	}
	if out.Status != "failed" && expiry <= time.Now().Unix() {
		out.Status = "unknown"
		out.Error = mediaTaskError("media_result_expired", "delivery", "The original result retention has expired. The attempt is retained; do not resubmit it.")
		return out, nil
	}
	// A durable VOD result already has a small immutable object-locator receipt.
	if task != nil && task.PrivateData.ImageRecovery != nil && task.PrivateData.ResultObjectKey != "" && task.Status == model.TaskStatusSuccess {
		owner, meta, err := mediaReceiptReadOwner(ctx, task.PrivateData.ResultObjectKey)
		if err == nil && meta.SizeBytes > 0 && meta.SizeBytes <= MaxDirectImageResponseBytes {
			body, err := readMediaControlObject(ctx, owner, task.PrivateData.ResultObjectKey)
			if err == nil {
				var saved durableImageResult
				if common.Unmarshal(body, &saved) == nil {
					var response map[string]json.RawMessage
					if common.Unmarshal(saved.Response, &response) == nil {
						data := gjson.GetBytes(saved.Response, "data").Array()
						if len(saved.Objects) > 0 && len(saved.Images) == 0 && len(data) == len(saved.Objects) {
							for i, object := range saved.Objects {
								u, e := managedGeneratedObjectURL(ctx, object, expiry)
								if e != nil {
									out.Outputs = []dto.MediaTaskOutput{}
									break
								}
								out.Outputs = append(out.Outputs, dto.MediaTaskOutput{Kind: "image", URL: u, Metadata: mediaOutputMetadata([]byte(data[i].Raw))})
							}
							if len(out.Outputs) == len(saved.Objects) {
								out.Status = "completed"
								out.Error = nil
								applyMediaResponseMetadata(&out, saved.Response)
								return out, nil
							}
						} else if saved.Direct && task.PrivateData.DirectImageDelivery && len(saved.Objects) == 0 && len(saved.Images) == 0 && len(data) > 0 {
							for _, item := range data {
								rawURL := strings.TrimSpace(item.Get("url").String())
								if !IsDirectUpstreamImageURL(rawURL) {
									out.Outputs = []dto.MediaTaskOutput{}
									break
								}
								out.Outputs = append(out.Outputs, dto.MediaTaskOutput{Kind: "image", URL: rawURL, Metadata: mediaOutputMetadata([]byte(item.Raw))})
							}
							if len(out.Outputs) == len(data) {
								out.Status = "completed"
								out.Error = nil
								applyMediaResponseMetadata(&out, saved.Response)
								if out.Metadata == nil {
									out.Metadata = map[string]json.RawMessage{}
								}
								out.Metadata["delivery"] = json.RawMessage(`"direct"`)
								return out, nil
							}
							out.Status = "failed"
							out.Error = mediaTaskError("media_delivery_failed", "delivery", "The direct media result URL is invalid and cannot be delivered.")
							return out, nil
						}
					}
				}
			}
		}
	}
	if row.ResponseCode == 0 {
		if task == nil {
			out.Status = "in_progress"
		}
		if out.Status != "failed" && time.Now().Unix()-row.CreatedAt > 600 {
			out.Status = "unknown"
			out.Error = mediaTaskError("media_result_unknown", "unknown", "The original submission outcome is unconfirmed. Keep this task reference; do not resubmit.")
		}
		return out, nil
	}
	if row.ResponseCode >= 400 && task != nil && task.PrivateData.ImageRecovery != nil && task.Status != model.TaskStatusFailure {
		if task.Status == model.TaskStatusSuccess {
			out.Status = "in_progress"
			out.Error = mediaTaskError("media_delivery_pending", "delivery", "The original media result is being saved. Query the same task reference.")
		} else if out.Status != "unknown" && out.Status != "queued" {
			out.Status = "in_progress"
		}
		return out, nil
	}
	if row.ResponseCode >= 400 {
		body := failedImageReceiptBody(ctx, row)
		if task != nil && task.Status == model.TaskStatusFailure {
			switch strings.TrimSpace(gjson.Get(body, "error.code").String()) {
			case "image_submission_pending", "image_generation_failed":
				return out, nil
			}
		}
		if out.Status != "unknown" {
			out.Status = "failed"
			category, reason, text, userMsg := projectedRejection(caller, MediaErrorCategory(row.ResponseCode), row.ResponseCode, body)
			internalRedacted := text == "" && reason == string(types.ErrorCodeUpstreamError) && category == "upstream"
			if !internalRedacted && category != MediaErrorCategoryQuotaUser {
				if taskText, taskCode, taskNormCode := publicProjectedTaskFailCauseWithCodeForLang(task, callerUsesChinese(caller.Lang)); taskText != "" {
					text = taskText
					if taskCode != "" {
						reason = taskCode
					}
					if taskNormCode == string(types.ErrorCodeUpstreamCrowded) {
						category = "rate_limit"
					}
					if allowProjectedUserMessage(taskText, reason, taskNormCode) {
						userMsg = taskText
					} else {
						userMsg = ""
					}
				}
			}
			if text == relaycommon.CrowdedTaskPublicMessage {
				text = relaycommon.NeutralCrowdedTaskPublicMessage
				if userMsg == relaycommon.CrowdedTaskPublicMessage {
					userMsg = relaycommon.NeutralCrowdedTaskPublicMessage
				}
			}
			msg := text
			if msg == "" {
				msg = "The original media request did not return a completed result."
			}
			out.Error = withMediaCause(mediaTaskError("media_generation_failed", category, msg), caller, reason, userMsg, row.RequestID)
		}
		return out, nil
	}
	kind, _, err := mime.ParseMediaType(row.ResponseType)
	if err != nil || kind != "application/json" {
		out.Status = "unknown"
		out.Error = mediaTaskError("media_result_format_unavailable", "delivery", "The original result is retained but its delivery format is unavailable.")
		return out, nil
	}
	owner, meta, err := mediaReceiptReadOwner(ctx, row.StorageKey)
	if err != nil || meta.SizeBytes <= 0 || meta.SizeBytes > MaxImageReceiptBytes {
		out.Status = "in_progress"
		out.Error = mediaTaskError("media_receipt_pending", "delivery", "The original result is retained while response storage is confirmed.")
		return out, nil
	}
	if meta.SizeBytes <= MaxDirectImageResponseBytes {
		body, readErr := readMediaControlObject(ctx, owner, row.StorageKey)
		if readErr == nil {
			applyMediaResponseMetadata(&out, body)
			items := gjson.GetBytes(body, "data").Array()
			allowDirect := task != nil && task.PrivateData.DirectImageDelivery
			hasTransfers := false
			if allowDirect {
				hasTransfers = HasAnyImageTransfers(ctx, row)
			}
			allDirect := allowDirect && len(items) > 0
			hasManagedProxyURL := false
			for _, item := range items {
				rawURL := strings.TrimSpace(item.Get("url").String())
				var u string
				if allowDirect && !hasTransfers && IsDirectUpstreamImageURL(rawURL) {
					u = rawURL
				} else {
					u = readyManagedImageURL(ctx, row, rawURL, expiry)
					if u != "" {
						allDirect = false
					} else if allowDirect && IsDirectUpstreamImageURL(rawURL) {
						u = rawURL
					} else if parsed, parseErr := url.Parse(rawURL); parseErr == nil && parsed.Path == "/v1/images/proxy" {
						hasManagedProxyURL = true
					}
				}
				if u == "" {
					out.Outputs = []dto.MediaTaskOutput{}
					break
				}
				out.Outputs = append(out.Outputs, dto.MediaTaskOutput{Kind: "image", URL: u, Metadata: mediaOutputMetadata([]byte(item.Raw))})
			}
			if len(items) > 0 && len(out.Outputs) == len(items) {
				if allDirect {
					if out.Metadata == nil {
						out.Metadata = map[string]json.RawMessage{}
					}
					out.Metadata["delivery"] = json.RawMessage(`"direct"`)
				}
				out.Error = nil
				out.Status = "completed"
				return out, nil
			}
			// An immutable direct-delivery receipt with invalid/unservable URLs
			// and no managed proxy or transfer rows can never recover on retry;
			// fail terminally so polling and webhooks terminate cleanly.
			if allowDirect && !hasManagedProxyURL && !hasTransfers {
				out.Status = "failed"
				out.Error = mediaTaskError("media_delivery_failed", "delivery", "The direct media result URL is invalid and cannot be delivered.")
				return out, nil
			}
		}
	}
	if row.MediaProtocol == ManagedMediaProtocolV1 {
		out.Status = "in_progress"
		out.Error = mediaTaskError("media_delivery_pending", "delivery", "The original media result is being saved. Query the same task reference.")
		return out, nil
	}
	// Historical only: deliver the original immutable OpenAI receipt directly
	// from its verified cloud owner. Never stream its potentially large body here.
	signed, err := legacyImageReceiptURL(ctx, owner, row.StorageKey, expiry)
	if err != nil {
		out.Status = "in_progress"
		out.Error = mediaTaskError("legacy_result_delivery_unavailable", "delivery", "The original result is retained; direct storage delivery is unavailable.")
		return out, nil
	}
	out.Status = "completed"
	out.Error = nil
	out.ResultReceipt = &dto.MediaResultReceipt{Format: "openai-image-response", URL: signed, ExpiresAt: min(expiry, time.Now().Add(5*time.Minute).Unix())}
	return out, nil
}

// failedImageReceiptBody reads the small saved error response, the same body a
// direct caller is replayed, so its reason and quota category survive. Any
// unavailable or large receipt keeps the generic failure.
func failedImageReceiptBody(ctx context.Context, row model.ImageSubmission) string {
	if kind, _, err := mime.ParseMediaType(row.ResponseType); err != nil || kind != "application/json" {
		return ""
	}
	owner, meta, err := mediaReceiptReadOwner(ctx, row.StorageKey)
	if err != nil || meta.SizeBytes <= 0 || meta.SizeBytes > MaxDirectImageResponseBytes {
		return ""
	}
	body, err := readMediaControlObject(ctx, owner, row.StorageKey)
	if err != nil {
		return ""
	}
	return string(body)
}

func mediaTaskError(code, category, message string) *dto.MediaTaskError {
	return &dto.MediaTaskError{Code: code, Category: category, Message: message}
}

// Metadata stays in raw JSON so zero values, layers and usage are not narrowed.
func applyMediaResponseMetadata(out *dto.MediaTaskProjection, body []byte) {
	var fields map[string]json.RawMessage
	if common.Unmarshal(body, &fields) != nil {
		return
	}
	out.Usage = fields["usage"]
	delete(fields, "usage")
	delete(fields, "data")
	delete(fields, "error")
	delete(fields, "delivery")
	out.Metadata = fields
}
func mediaOutputMetadata(raw []byte) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if common.Unmarshal(raw, &fields) != nil {
		return nil
	}
	delete(fields, "url")
	delete(fields, "b64_json")
	return fields
}

func readMediaControlObject(ctx context.Context, owner ObjectStore, key string) ([]byte, error) {
	reader, _, err := owner.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	body, err := io.ReadAll(io.LimitReader(reader, MaxDirectImageResponseBytes+1))
	if err != nil || int64(len(body)) > MaxDirectImageResponseBytes {
		return nil, errors.New("media control object is unavailable")
	}
	return body, nil
}

// HEAD-only ownership discovery: unlike Hybrid.Get this never falls through to
// an implementation's Get when HEAD is unavailable.
func mediaReceiptReadOwner(ctx context.Context, key string) (ObjectStore, ObjectMeta, error) {
	if key == "" {
		return nil, ObjectMeta{}, errors.New("receipt missing")
	}
	owner := GetArtifactObjectStore()
	var hybrid *HybridObjectStore
	if h, ok := owner.(*HybridObjectStore); ok {
		hybrid = h
		var err error
		owner, err = h.backendForKey(key)
		if err != nil {
			return nil, ObjectMeta{}, err
		}
	}
	meta, err := mediaObjectHead(ctx, owner, key)
	if err != nil && hybrid != nil && !isCOSObjectKey(key) && hybrid.receiptWrites != nil && (isVideoReferenceObjectMissing(err) || errors.Is(err, os.ErrNotExist)) {
		kind, _, parseErr := ParseObjectKey(key)
		if parseErr == nil && kind == ObjectKindImageReceipt {
			var next ObjectStore
			if owner == hybrid.local {
				next = hybrid.r2
			} else if owner == hybrid.r2 {
				next = hybrid.local
			}
			if next != nil {
				owner = next
				meta, err = mediaObjectHead(ctx, owner, key)
			}
		}
	}
	return owner, meta, err
}
func mediaObjectHead(ctx context.Context, owner ObjectStore, key string) (ObjectMeta, error) {
	if head, ok := owner.(objectHeaderStore); ok {
		return head.Head(ctx, key)
	}
	if local, ok := owner.(*LocalObjectStore); ok {
		if err := ctx.Err(); err != nil {
			return ObjectMeta{}, err
		}
		path, err := local.fullPath(key)
		if err != nil {
			return ObjectMeta{}, err
		}
		stat, err := os.Stat(path)
		if err != nil {
			return ObjectMeta{}, err
		}
		return ObjectMeta{SizeBytes: stat.Size()}, nil
	}
	return ObjectMeta{}, errors.New("receipt metadata is unavailable")
}
func legacyImageReceiptURL(ctx context.Context, owner ObjectStore, key string, expiry int64) (string, error) {
	kind, _, err := ParseObjectKey(key)
	if err != nil || kind != ObjectKindImageReceipt {
		return "", errors.New("receipt key is not owned")
	}
	ttl := time.Duration(min(expiry, time.Now().Add(5*time.Minute).Unix())-time.Now().Unix()) * time.Second
	if ttl <= 0 {
		return "", errors.New("receipt expired")
	}
	var signed string
	switch store := owner.(type) {
	case *COSObjectStore:
		signed, err = store.signedClientReadURLNoExtend(ctx, key, ttl)
		if err != nil {
			return "", errors.New("receipt signing unavailable")
		}
	case *R2ObjectStore:
		signed, err = store.SignedURL(ctx, key, ttl)
	default:
		return "", errors.New("receipt owner does not support direct delivery")
	}
	if err != nil || !IsDirectImageHTTPS(signed) {
		return "", errors.New("receipt signing unavailable")
	}
	return signed, nil
}

func managedGeneratedObjectURL(ctx context.Context, object GeneratedImageObject, expiry int64) (string, error) {
	if cosObjectStore == nil {
		return "", errors.New("generated media storage is unavailable")
	}
	meta, err := cosObjectStore.Head(ctx, object.Key)
	if err != nil || meta.SizeBytes != object.SizeBytes || normalizeDeliveryContentType(meta.ContentType) != object.ContentType {
		return "", errors.New("owned image is unavailable")
	}
	token, err := object.token(getImageDelivery(), deliveryNamespaceOpenAIImage)
	if err != nil {
		return "", err
	}
	return managedProxyURL(token, expiry)
}
func managedProxyURL(token string, expiry int64) (string, error) {
	claims, err := DecodeProxyV2Token(getImageDelivery().keyring, token)
	if err != nil || !claims.COS || claims.Namespace != deliveryNamespaceOpenAIImage || (claims.Kind != ObjectKindTransientImage && claims.Kind != ObjectKindTransientImageJob) || !time.Now().Before(claims.Expiry) {
		return "", errors.New("owned image token is unavailable")
	}
	if claims.Expiry.Unix() > expiry {
		claims.Expiry = time.Unix(expiry, 0)
		token, err = EncodeProxyV2Token(getImageDelivery().keyring, claims)
		if err != nil {
			return "", err
		}
	}
	base, err := url.Parse(strings.TrimRight(system_setting.ServerAddress, "/"))
	if err != nil || !ValidImagePublicBaseSchemeAndHost(base) {
		return "", errors.New("image delivery endpoint is unavailable")
	}
	return base.String() + "/v1/images/proxy?t=" + url.QueryEscape(token), nil
}
func readyManagedImageURL(ctx context.Context, row model.ImageSubmission, source string, expiry int64) string {
	if source == "" {
		return ""
	}
	if parsed, err := url.Parse(source); err == nil && parsed.Path == "/v1/images/proxy" {
		token := parsed.Query().Get("t")
		claims, e := DecodeProxyV2Token(getImageDelivery().keyring, token)
		if e == nil && claims.COS && cosObjectStore != nil {
			key, keyErr := BuildCOSObjectKey(claims.Kind, claims.ObjectID)
			if keyErr == nil {
				meta, headErr := cosObjectStore.Head(ctx, key)
				if headErr == nil && meta.SizeBytes > 0 && strings.HasPrefix(normalizeDeliveryContentType(meta.ContentType), "image/") {
					if stable, signErr := managedProxyURL(token, expiry); signErr == nil {
						return stable
					}
				}
			}
		}
	}
	var transfer model.ImageTransfer
	if model.DB.WithContext(ctx).Where("request_id = ? AND source_sha = ? AND state = ? AND created_at = ? AND expires_at = ?", row.RequestID, imageTransferSourceSHA(source), "ready", row.CreatedAt, expiry).First(&transfer).Error != nil || !validImageTransferIdentity(&transfer) || transfer.SourceURL != source {
		return ""
	}
	object := GeneratedImageObject{Key: transfer.ObjectKey, SizeBytes: transfer.Bytes, ContentType: transfer.ContentType, SHA256Hex: transfer.SHA256}
	stable, err := managedGeneratedObjectURL(ctx, object, expiry)
	if err != nil {
		return ""
	}
	return stable
}
