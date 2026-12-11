package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

const (
	// syncImageAuditTimeout bounds the audit copy work that runs after the
	// caller's own response has already been written.
	syncImageAuditTimeout = 30 * time.Second
	// syncImageFailReasonMaxRunes keeps one provider message readable in the
	// task log instead of pasting a whole error envelope.
	syncImageFailReasonMaxRunes = 240
	// syncImageBase64Slack is the base64 expansion plus JSON framing allowed on
	// top of the artifact byte cap before we refuse to decode.
	syncImageBase64Slack int64 = 1 << 20
)

// SyncImageAttempt retains identifiers and outcomes across bounded failover.
type SyncImageAttempt struct {
	ChannelID         int    `json:"channel_id"`
	Status            int    `json:"status"`
	ErrorCode         string `json:"error_code,omitempty"`
	ResultUnknown     bool   `json:"result_unknown,omitempty"`
	TimeoutFailover   bool   `json:"timeout_failover,omitempty"`
	UpstreamTaskID    string `json:"upstream_task_id,omitempty"`
	UpstreamRequestID string `json:"upstream_request_id,omitempty"`
}

// SyncImageTaskResult retains the last wire response and all attempt identities.
type SyncImageTaskResult struct {
	Attempts          []SyncImageAttempt
	UpstreamTaskID    string
	UpstreamRequestID string
	Action            string
	UpstreamBody      []byte
	Err               *types.NewAPIError
	Quota             int
	// Only set after complete image validation and verified managed storage.
	ValidatedImageToken string
}

const SyncImageAuditResultContextKey = "sync_image_audit_result"

// syncImageAuditContextKey holds the audit material of the last dispatched
// attempt, so a client request that retried across channels still publishes
// exactly one task-log row.
const syncImageAuditContextKey = "sync_image_audit"

// StashSyncImageAudit keeps only the last response body, retaining bounded
// attempt metadata so request-level flush publishes one auditable task.
func StashSyncImageAudit(c *gin.Context, result SyncImageTaskResult) {
	if c == nil {
		return
	}
	if previous, ok := c.Get(syncImageAuditContextKey); ok {
		if previous, ok := previous.(*SyncImageTaskResult); ok {
			result.Attempts = append(result.Attempts, previous.Attempts...)
		}
	}
	attempt := SyncImageAttempt{ChannelID: c.GetInt("channel_id"), Status: 200,
		UpstreamTaskID: result.UpstreamTaskID, UpstreamRequestID: result.UpstreamRequestID}
	if result.Err != nil {
		attempt.Status = result.Err.StatusCode
		attempt.ErrorCode = string(result.Err.GetErrorCode())
		attempt.ResultUnknown = c.GetBool(ImageResultUnknownKey)
		attempt.TimeoutFailover = c.GetBool(ImagePollingTimeoutKey)
	}
	if len(result.Attempts) < MaxImageAttempts {
		result.Attempts = append(result.Attempts, attempt)
	}
	c.Set(syncImageAuditContextKey, &result)
}

// RecordSyncImageAudit publishes the request's terminal task-log row, once, after
// every retry has settled and the caller's response is complete.
func RecordSyncImageAudit(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || c.GetBool("durable_sync_image") {
		return
	}
	value, ok := c.Get(syncImageAuditContextKey)
	if !ok {
		return
	}
	c.Set(syncImageAuditContextKey, nil)
	result, ok := value.(*SyncImageTaskResult)
	if !ok || result == nil {
		return
	}
	if !RecordManagedImageAudit(c, info, *result) {
		RecordSyncImageTask(info, *result)
	}
}

// RecordSyncImageTask publishes one terminal task-log row for a synchronous
// /v1/images/* request that reached the provider, and keeps an audit copy of
// the returned image when the response still carries one.
//
// It never settles billing: the row mirrors the quota the consume log recorded,
// so 任务记录 and 使用记录 agree. Nothing polls these rows, and every failure of
// the audit copy is logged and ignored — the caller already has their answer.
func RecordSyncImageTask(info *relaycommon.RelayInfo, result SyncImageTaskResult) {
	if info == nil {
		return
	}
	task := buildSyncImageTask(info, result)
	if err := task.Insert(); err != nil {
		logger.LogError(context.Background(), "sync image task insert failed: "+err.Error())
		return
	}
	if result.Err != nil || len(result.UpstreamBody) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), syncImageAuditTimeout)
	defer cancel()
	payload := managedSyncImageToken(ctx, result.ValidatedImageToken)
	if payload == nil && info.ImageMediaProtocol != constant.ManagedMediaProtocolV1 && !info.DirectImageDelivery {
		payload = decodeSyncImagePayload(ctx, result.UpstreamBody)
	}
	if payload == nil {
		return
	}
	if err := storeSyncImageArtifact(ctx, task, payload); err != nil {
		logger.LogWarn(ctx, "sync image audit copy skipped task="+task.TaskID+": "+err.Error())
	}
}

func buildSyncImageTask(info *relaycommon.RelayInfo, result SyncImageTaskResult) *model.Task {
	task := model.InitTask(constant.TaskPlatformSyncImage, info)
	task.Action = result.Action
	task.Progress = "100%"
	task.Status = model.TaskStatusSuccess
	task.Quota = result.Quota
	task.FinishTime = common.GetTimestamp()
	task.PrivateData.TokenId = info.TokenId
	if result.Err != nil {
		task.Status = model.TaskStatusFailure
		task.Quota = 0
		reason, failCode := syncImageFailReasonWithInfo(info, result.Err)
		task.FailReason = reason
		if failCode != "" {
			task.PrivateData.FailureErrorCode = failCode
		}
	}
	// The row is created terminal: no worker will ever re-read the channel
	// credential, so never persist the key.
	task.PrivateData.Key = ""
	task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
	if result.UpstreamTaskID != "" || result.UpstreamRequestID != "" || len(result.Attempts) > 0 {
		task.Data, _ = common.Marshal(map[string]any{"upstream_task_id": result.UpstreamTaskID, "upstream_request_id": result.UpstreamRequestID, "attempts": result.Attempts})
	}
	return task
}

func syncImageFailReason(err *types.NewAPIError) string {
	reason, _ := syncImageFailReasonWithInfo(nil, err)
	return reason
}

func syncImageFailReasonWithInfo(info *relaycommon.RelayInfo, err *types.NewAPIError) (string, string) {
	if err == nil {
		return "", ""
	}
	var slots []relaycommon.ReferenceMediaSlot
	zh := true
	if info != nil {
		slots = info.ImageReferenceSlots
		if len(slots) == 0 {
			if req, ok := info.Request.(*dto.ImageRequest); ok {
				slots = relaycommon.ImageReferenceSlots(req)
			}
		}
		zh = relaycommon.ReferenceAssetUsesChinese(nil, info)
	}
	code := strings.TrimSpace(string(err.GetErrorCode()))
	raw := strings.TrimSpace(err.RawError())
	message := strings.TrimSpace(err.Error())
	failureCode := ""
	if !err.IsUserFacingMessage() {
		if formatted, canonicalCode, ok := relaycommon.FormatUpstreamImageReferenceError(code, raw, slots, zh); ok {
			if message == raw || strings.Contains(strings.ToLower(message), "http://") || strings.Contains(strings.ToLower(message), "https://") || strings.Contains(strings.ToLower(message), "timeout while downloading") {
				message = formatted
			}
			failureCode = canonicalCode
		} else if policyMsg, policyCode, ok := relaycommon.TranslateUpstreamMediaPolicyErrorWithCode(code, raw, zh); ok {
			if message == raw {
				message = policyMsg
			}
			failureCode = policyCode
		}
		message = relaycommon.StripUpstreamRequestID(message)
		if strings.Contains(strings.ToLower(message), "http://") || strings.Contains(strings.ToLower(message), "https://") {
			message = relaycommon.SanitizePollFailureReason(message)
		}
	}
	if failureCode == "" && err.StatusCode == http.StatusTooManyRequests {
		failureCode = "rate_limit_exceeded"
	}
	if failureCode == "" && code != "" && !isInternalFailureCode(err.GetErrorCode()) {
		failureCode = code
	}
	failureCode = sanitizePublicTaskErrorCode(failureCode)
	message = strings.TrimSpace(message)
	if message == "" {
		return "图片请求失败", failureCode
	}
	runes := []rune(message)
	if len(runes) > syncImageFailReasonMaxRunes {
		return string(runes[:syncImageFailReasonMaxRunes]) + "…", failureCode
	}
	return message, failureCode
}

type syncImagePayload struct {
	body        []byte
	contentType string
	managedKey  string
}

// decodeSyncImagePayload recovers image bytes from either response shape an
// OpenAI-compatible provider returns: an inline base64 image, or a link to one.
func decodeSyncImagePayload(ctx context.Context, upstream []byte) *syncImagePayload {
	var response struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
			URL     string `json:"url"`
		} `json:"data"`
	}
	if err := common.Unmarshal(upstream, &response); err != nil {
		return nil
	}
	for _, item := range response.Data {
		if payload := decodeSyncImageBase64(item.B64JSON); payload != nil {
			if COSImageTransferEnabled() {
				object, err := storeGeneratedAnyImageBytes(ctx, payload.body, payload.contentType, "", ObjectKindTransientImage)
				if err != nil {
					continue
				}
				return &syncImagePayload{managedKey: object.Key, contentType: object.ContentType}
			}
			return payload
		}
	}
	for _, item := range response.Data {
		if COSImageTransferEnabled() && item.URL != "" {
			// Our signed token proves the bytes were already fully validated.
			if u, err := url.Parse(item.URL); err == nil && u.Path == "/v1/images/proxy" {
				if payload := managedSyncImageToken(ctx, u.Query().Get("t")); payload != nil {
					return payload
				}
			}
			object, err := storeGeneratedImageURL(ctx, item.URL, "")
			if err != nil {
				continue
			}
			return &syncImagePayload{managedKey: object.Key, contentType: object.ContentType}
		}
		if payload := downloadSyncImageURL(ctx, item.URL); payload != nil {
			return payload
		}
	}
	return nil
}

// decodeSyncImageBytesPayload recovers validated image bytes in memory for
// callers like Online Experience recovery that write directly to their own
// artifact store rather than copying a managed COS object.
func decodeSyncImageBytesPayload(ctx context.Context, upstream []byte) *syncImagePayload {
	var response struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
			URL     string `json:"url"`
		} `json:"data"`
	}
	if err := common.Unmarshal(upstream, &response); err != nil {
		return nil
	}
	for _, item := range response.Data {
		if payload := decodeSyncImageBase64(item.B64JSON); payload != nil {
			return payload
		}
	}
	for _, item := range response.Data {
		if payload := downloadSyncImageURL(ctx, item.URL); payload != nil {
			return payload
		}
	}
	return nil
}

// CaptureValidatedImageForAudit carries an already stored image into the audit
// path. Validation is local: no second media download/upload is necessary.
func CaptureValidatedImageForAudit(c *gin.Context, token string, body []byte, contentType string) {
	if c == nil || token == "" || c.GetString(SyncImageAuditResultContextKey) != "" {
		return
	}
	if actual, err := imagefetch.ValidateGenerated(body); err == nil && actual == normalizeDeliveryContentType(contentType) {
		c.Set(SyncImageAuditResultContextKey, token)
	}
}

func managedSyncImageToken(ctx context.Context, token string) *syncImagePayload {
	d := getImageDelivery()
	if d.keyring == nil || token == "" {
		return nil
	}
	claims, err := DecodeProxyV2Token(d.keyring, token)
	if err != nil || !d.now().Before(claims.Expiry) || (claims.Kind != ObjectKindTransientImage && claims.Kind != ObjectKindTransientImageJob) {
		return nil
	}
	if objectStorageBackend == ObjectStorageBackendLocal && !(claims.COS && COSImageTransferEnabled()) {
		return nil
	}
	key, err := BuildOpaqueObjectKey(claims.Kind, claims.ObjectID)
	if claims.COS {
		key, err = BuildCOSObjectKey(claims.Kind, claims.ObjectID)
	}
	if err != nil {
		return nil
	}
	var source ObjectStore = d.store
	if hybrid, ok := source.(*HybridObjectStore); ok {
		source, err = hybrid.backendForKey(key)
		if err != nil {
			return nil
		}
	}
	store, ok := source.(mediaArtifactStore)
	if !ok {
		return nil
	}
	meta, err := store.Head(ctx, key)
	if err != nil || meta.SizeBytes <= 0 || meta.SizeBytes > MaxArtifactUploadFileSize || !strings.HasPrefix(meta.ContentType, "image/") {
		return nil
	}
	// The copy optimization requires the exact same bucket/client owner.
	testTarget, _ := BuildOpaqueObjectKey(ObjectKindArtifactImage, claims.ObjectID)
	if objectStorageBackend == ObjectStorageBackendCOS || (claims.COS && COSImageTransferEnabled()) {
		testTarget, _ = BuildCOSObjectKey(ObjectKindArtifactImage, claims.ObjectID)
	}
	if artifactMediaStore(testTarget) != store {
		return nil
	}
	return &syncImagePayload{contentType: meta.ContentType, managedKey: key}
}

func decodeSyncImageBase64(encoded string) *syncImagePayload {
	value := strings.TrimSpace(encoded)
	if value == "" {
		return nil
	}
	if strings.HasPrefix(value, "data:") {
		separator := strings.Index(value, ",")
		if separator < 0 || !strings.Contains(value[:separator], "base64") {
			return nil
		}
		value = value[separator+1:]
	}
	// Refuse oversized payloads before allocating the decoded copy.
	if int64(len(value)) > MaxArtifactUploadFileSize*4/3+syncImageBase64Slack {
		return nil
	}
	body, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		body, err = base64.RawStdEncoding.DecodeString(value)
	}
	if err != nil {
		return nil
	}
	return validatedSyncImagePayload(body)
}

// A provider link is usually short-lived, so the audit copy is fetched now
// instead of stored as a URL that will rot.
func downloadSyncImageURL(ctx context.Context, rawURL string) *syncImagePayload {
	payload, _ := downloadSyncImageURLWithError(ctx, rawURL)
	return payload
}

func downloadSyncImageURLWithError(ctx context.Context, rawURL string) (*syncImagePayload, error) {
	source := strings.TrimSpace(rawURL)
	if source == "" {
		return nil, nil
	}
	downloader := imagefetch.Download
	if d := getImageDelivery(); d != nil && d.downloadURL != nil {
		downloader = d.downloadURL
	}
	body, _, err := downloader(ctx, source, MaxArtifactUploadFileSize)
	if err != nil {
		logger.LogWarn(ctx, "sync image audit copy could not fetch the provider image: "+err.Error())
		return nil, err
	}
	payload := validatedSyncImagePayload(body)
	if payload == nil {
		return nil, imagefetch.ErrNotImage
	}
	return payload, nil
}

func validatedSyncImagePayload(body []byte) *syncImagePayload {
	if len(body) == 0 || int64(len(body)) > MaxArtifactUploadFileSize {
		return nil
	}
	contentType, err := imagefetch.ValidateGenerated(body)
	if err != nil {
		return nil
	}
	return &syncImagePayload{body: body, contentType: contentType}
}

func storeSyncImageArtifact(ctx context.Context, task *model.Task, payload *syncImagePayload) error {
	artifactID := model.GenerateArtifactID()
	filename := artifactID + syncImageExtension(payload.contentType)
	storageKey, err := BuildArtifactStorageKey(task.UserId, artifactID, filename)
	if err != nil {
		return err
	}
	if COSImageTransferEnabled() && isCOSObjectKey(payload.managedKey) {
		id, idErr := newObjectID()
		if idErr != nil {
			return idErr
		}
		storageKey, err = BuildCOSObjectKey(ObjectKindArtifactImage, id)
		if err != nil {
			return err
		}
	}
	var stored StoredObject
	if payload.managedKey != "" {
		stored, _, err = copyR2MediaArtifact(ctx, artifactMediaStore(storageKey), payload.managedKey, storageKey, MaxArtifactUploadFileSize)
	} else {
		stored, err = GetArtifactObjectStore().Put(ctx, storageKey, bytes.NewReader(payload.body), payload.contentType)
	}
	if err != nil {
		return err
	}
	// This lane is deliberately exempt from the workspace cap, so it is created
	// without the cap-reserving helper; retention (see
	// SyncImageArtifactRetention) removes it without user action.
	if _, err := model.CreateArtifact(&model.Artifact{
		PublicID:    artifactID,
		UserId:      task.UserId,
		TaskID:      task.TaskID,
		Type:        model.ArtifactTypeImage,
		MimeType:    payload.contentType,
		Filename:    filename,
		StorageKey:  stored.Key,
		SizeBytes:   stored.SizeBytes,
		Status:      model.ArtifactStatusReady,
		StorageLane: model.ArtifactStorageLaneTransientImage,
	}); err != nil {
		DeleteArtifactObjectBestEffort(ctx, stored.Key, "sync image audit artifact metadata create failure")
		return err
	}
	return nil
}

func syncImageExtension(contentType string) string {
	switch contentType {
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/svg+xml":
		return ".svg"
	default:
		return ".png"
	}
}
