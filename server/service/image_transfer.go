package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"gorm.io/gorm"
)

type imageTransferRequestKey struct{}

var imageTransferHostname = regexp.MustCompile(`(?i)^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// WithImageTransferRequest binds storage recovery to the original provider call.
// A URL alone is never an identity: providers may serve different bytes later.
func WithImageTransferRequest(ctx context.Context, requestID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, imageTransferRequestKey{}, requestID)
}

func imageTransferSourceSHA(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:])
}

func imageTransferIdentity(requestID, sourceSHA string) (string, string, error) {
	sum := sha256.Sum256([]byte("image-transfer-v1:" + requestID + "\x00" + sourceSHA))
	id := hex.EncodeToString(sum[:])
	key, err := generatedImageKey(id)
	return id, key, err
}

func isOwnMediaHost(host string) bool {
	normalized := canonicalHost(host)
	if normalized == "" {
		return false
	}
	if isBeefTVHost(normalized) || isBeefTVGlobalHost(normalized) {
		return true
	}
	switch normalized {
	case "beefapi.com", "www.beefapi.com", "api.beefapi.com", "direct.beefapi.com", "enterprise.beefapi.com", "global.beefapi.com", "beefapi.cn":
		return true
	}
	delivery := getImageDelivery()
	for _, own := range []string{system_setting.ServerAddress, delivery.deliveryBaseURL, delivery.domesticTransferURL} {
		parsed, parseErr := url.Parse(own)
		if parseErr == nil && parsed.Hostname() != "" && strings.EqualFold(strings.TrimSuffix(parsed.Hostname(), "."), normalized) {
			return true
		}
	}
	return false
}

// Capabilities stay private in the database. The Worker independently validates
// every DNS result and redirect destination before fetching the source.
func safeImageTransferSource(source string) bool {
	if len(source) > 16384 || source != strings.TrimSpace(source) {
		return false
	}
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Opaque != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip := net.ParseIP(host); ip != nil {
		// Numeric hosts have too many alternate encodings; only supplier DNS
		// names are accepted into a persistent queue.
		return false
	}
	if !imageTransferHostname.MatchString(host) {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".lan", ".home", ".test"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	if isOwnMediaHost(host) || isOwnCOSCDNHost(host) {
		return false
	}
	return !strings.HasPrefix(u.Path, "/v1/images/proxy")
}

func validImageTransferIdentity(row *model.ImageTransfer) bool {
	if row == nil || row.RequestID == "" || len(row.RequestID) > 191 || row.SourceSHA != imageTransferSourceSHA(row.SourceURL) || !safeImageTransferSource(row.SourceURL) || row.ExpiresAt != row.CreatedAt+int64(ImageReceiptRetention/time.Second) {
		return false
	}
	id, key, err := imageTransferIdentity(row.RequestID, row.SourceSHA)
	return err == nil && row.ID == id && row.ObjectKey == key
}

func ensureImageTransfer(ctx context.Context, requestID, source string) (*model.ImageTransfer, error) {
	if model.DB == nil || requestID == "" || len(requestID) > 191 || !safeImageTransferSource(source) {
		return nil, model.ErrImageTransferUnavailable
	}
	sha := imageTransferSourceSHA(source)
	id, key, err := imageTransferIdentity(requestID, sha)
	if err != nil {
		return nil, err
	}
	db := model.DB.WithContext(ctx)
	var existing model.ImageTransfer
	if err := db.First(&existing, "id = ?", id).Error; err == nil {
		if !validImageTransferIdentity(&existing) || existing.RequestID != requestID || existing.SourceURL != source || existing.ExpiresAt <= time.Now().Unix() {
			return nil, model.ErrImageTransferUnavailable
		}
		return &existing, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	created := time.Now().Unix()
	// Idempotent sync requests share exactly the response receipt lifetime.
	var receipt model.ImageSubmission
	if err := db.Where("request_id = ?", requestID).First(&receipt).Error; err == nil {
		created = receipt.CreatedAt
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	row := &model.ImageTransfer{ID: id, RequestID: requestID, SourceSHA: sha, SourceURL: source, ObjectKey: key, CreatedAt: created, ExpiresAt: created + int64(ImageReceiptRetention/time.Second), State: "pending", NextAttempt: created}
	if !validImageTransferIdentity(row) || row.ExpiresAt <= time.Now().Unix() {
		return nil, model.ErrImageTransferUnavailable
	}
	if err := model.EnsureImageTransfer(db, row); err != nil {
		return nil, err
	}
	return row, nil
}

func stabilizeScopedImageURL(ctx context.Context, source, requestID string) (GeneratedImageObject, error) {
	row, err := ensureImageTransfer(ctx, requestID, source)
	if err != nil {
		return GeneratedImageObject{}, err
	}
	if row.State == "ready" {
		return readyImageTransfer(ctx, row)
	}
	owned, err := model.ClaimImageTransfer(model.DB.WithContext(ctx), time.Now().Unix(), row.ID)
	if err != nil {
		return GeneratedImageObject{}, err
	}
	if owned == nil {
		return GeneratedImageObject{}, model.ErrImageTransferUnavailable
	}
	return executeImageTransfer(ctx, owned)
}

func readyImageTransfer(ctx context.Context, row *model.ImageTransfer) (GeneratedImageObject, error) {
	if !validImageTransferIdentity(row) || row.State != "ready" || row.ExpiresAt <= time.Now().Unix() || cosObjectStore == nil {
		return GeneratedImageObject{}, model.ErrImageTransferUnavailable
	}
	object := GeneratedImageObject{Key: row.ObjectKey, SizeBytes: row.Bytes, ContentType: row.ContentType, SHA256Hex: row.SHA256}
	if _, err := object.token(getImageDelivery(), deliveryNamespaceOpenAIImage); err != nil {
		return GeneratedImageObject{}, err
	}
	meta, err := cosObjectStore.Head(ctx, row.ObjectKey)
	if err != nil || meta.SizeBytes != row.Bytes || normalizeDeliveryContentType(meta.ContentType) != row.ContentType {
		return GeneratedImageObject{}, errors.New("image transfer object metadata mismatch")
	}
	if err := cosObjectStore.retain(ctx, row.ObjectKey, getImageDelivery().proxyTTL+time.Hour); err != nil {
		return GeneratedImageObject{}, err
	}
	return object, nil
}

// A separate heartbeat fences slow network operations. Losing the lease cancels
// the control request; an ambiguous PUT is recovered with HEAD of the same key.
func executeImageTransfer(parent context.Context, row *model.ImageTransfer) (GeneratedImageObject, error) {
	started := time.Now()
	ctx, cancel := context.WithDeadline(parent, time.Unix(row.ExpiresAt, 0))
	defer cancel()
	done := make(chan struct{})
	var heartbeat sync.WaitGroup
	heartbeat.Add(1)
	go func() {
		defer heartbeat.Done()
		ticker := time.NewTicker(model.ImageTransferLease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				dbCtx, dbCancel := context.WithTimeout(ctx, 5*time.Second)
				err := model.RenewImageTransfer(model.DB.WithContext(dbCtx), row, time.Now().Unix())
				dbCancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { close(done); heartbeat.Wait() }()
	var object GeneratedImageObject
	err := generatedTransferFailure("identity", model.ErrImageTransferUnavailable)
	if validImageTransferIdentity(row) {
		var task *model.Task
		if row.TaskID > 0 {
			task, err = falUpscaleImageTransferTask(ctx, row)
		} else {
			err = nil
		}
		if err == nil {
			object, err = storeGeneratedImageURLAtKey(ctx, row.SourceURL, row.ObjectKey)
			if err != nil && task != nil && ctx.Err() == nil {
				// Query only the original paid task; a refreshed URL does not
				// change the stored identity, object key or delivery deadline.
				if source, refreshErr := RefreshFalUpscaleResult(ctx, task); refreshErr == nil && safeFalUpscaleTransferSource(task, source) {
					object, err = storeGeneratedImageURLAtKey(ctx, source, row.ObjectKey)
				}
			}
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	// The request may be disconnected. Publication still requires the original
	// lease and expiry in a fresh, short database context.
	dbCtx, dbCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dbCancel()
	if err == nil {
		err = model.CompleteImageTransfer(model.DB.WithContext(dbCtx), row, time.Now().Unix(), object.SizeBytes, object.ContentType, object.SHA256Hex)
	}
	status := 0
	stage := "publish"
	var storage *ReferenceStorageError
	if errors.As(err, &storage) {
		stage, status = storage.Stage, storage.Status
	}
	state, code := "ready", "ok"
	if err != nil {
		state, code = "pending", storageDiagnosticCode(err)
		now := time.Now().Unix()
		if storage != nil && safeStorageDiagnosticToken(storage.Code, 64) != "" {
			code = storage.Code
		}
		if now >= row.ExpiresAt {
			state = "expired"
			if (code == "deadline_exceeded" || code == "unavailable") && row.LastError != "" {
				code = row.LastError
			}
		}
		_ = model.RetryImageTransfer(model.DB.WithContext(dbCtx), row, now, code)
	}
	var transfer *videoTransferError
	if errors.As(err, &transfer) {
		status = transfer.WorkerStatus
	}
	common.SysLog(fmt.Sprintf("image_transfer stage=%s state=%s code=%s status=%d bytes=%d elapsed_ms=%d api_media_get=0 api_media_put=0", stage, state, code, status, object.SizeBytes, time.Since(started).Milliseconds()))
	return object, err
}

// RecoverImageTransfers re-fetches only saved supplier result URLs. This code
// has no provider-create or ledger dependency, including after restart.
func RecoverImageTransfers(ctx context.Context) error {
	return recoverImageTransfers(ctx, true)
}

func recoverImageTransfers(ctx context.Context, runExpire bool) error {
	if model.DB == nil {
		return nil
	}
	if runExpire {
		if err := model.ExpireImageTransfers(model.DB.WithContext(ctx), time.Now().Unix()); err != nil {
			return err
		}
	}
	if !COSImageTransferEnabled() {
		return nil
	}
	job, err := model.ClaimImageTransfer(model.DB.WithContext(ctx), time.Now().Unix(), "")
	if err != nil || job == nil {
		return err
	}
	_, err = executeImageTransfer(ctx, job)
	return err
}

func StartImageTransferRecoveryTask() {
	// Expiry must not wait behind two long-running transfers or a CF outage.
	go func() {
		runExpire := func() {
			if model.DB == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := model.ExpireImageTransfers(model.DB.WithContext(ctx), time.Now().Unix())
			cancel()
			if err != nil {
				common.SysLog("image_transfer stage=expire state=pending code=cleanup_unavailable")
			}
		}
		runExpire()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			runExpire()
		}
	}()
	// Admission bounds local control-plane work; it does not restrict image
	// dimensions or transfer duration. CAS coordinates all API nodes.
	for i := 0; i < 2; i++ {
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				if err := recoverImageTransfers(context.Background(), false); err != nil {
					common.SysLog("image_transfer stage=recovery state=pending code=recovery_unavailable")
				}
				<-ticker.C
			}
		}()
	}
}

// HasReadyImageTransfers keeps ordinary byte-for-byte replays streaming, without
// allocating a full response buffer when there is no recovered URL to project.
func HasReadyImageTransfers(ctx context.Context, receipt model.ImageSubmission) bool {
	if receipt.RequestID == "" || receipt.CreatedAt <= 0 || time.Now().Unix() >= receipt.CreatedAt+int64(ImageReceiptRetention/time.Second) || model.DB == nil {
		return false
	}
	var count int64
	err := model.DB.WithContext(ctx).Model(&model.ImageTransfer{}).Where("request_id = ? AND state = ? AND created_at = ? AND expires_at = ?", receipt.RequestID, "ready", receipt.CreatedAt, receipt.CreatedAt+int64(ImageReceiptRetention/time.Second)).Limit(1).Count(&count).Error
	return err == nil && count > 0
}

// HasAnyImageTransfers reports whether this receipt ever entered managed COS
// transfer (pending, ready, or expired), distinguishing non-Seedream fallback
// receipts from direct upstream delivery on idempotency replay.
func HasAnyImageTransfers(ctx context.Context, receipt model.ImageSubmission) bool {
	if receipt.RequestID == "" || receipt.CreatedAt <= 0 || time.Now().Unix() >= receipt.CreatedAt+int64(ImageReceiptRetention/time.Second) || model.DB == nil {
		return false
	}
	var count int64
	err := model.DB.WithContext(ctx).Model(&model.ImageTransfer{}).Where("request_id = ? AND created_at = ? AND expires_at = ?", receipt.RequestID, receipt.CreatedAt, receipt.CreatedAt+int64(ImageReceiptRetention/time.Second)).Limit(1).Count(&count).Error
	return err == nil && count > 0
}

// RewriteRecoveredImageURLs is only a projection of ready storage onto a saved
// JSON receipt. The original receipt object is immutable. Exact source hashes,
// the original request ID and original expiry prevent cross-request substitution.
func RewriteRecoveredImageURLs(ctx context.Context, receipt model.ImageSubmission, body []byte) []byte {
	if receipt.RequestID == "" || receipt.CreatedAt <= 0 || time.Now().Unix() >= receipt.CreatedAt+int64(ImageReceiptRetention/time.Second) || model.DB == nil || !gjson.ValidBytes(body) {
		return body
	}
	var rows []model.ImageTransfer
	if err := model.DB.WithContext(ctx).Where("request_id = ? AND state = ? AND created_at = ? AND expires_at = ?", receipt.RequestID, "ready", receipt.CreatedAt, receipt.CreatedAt+int64(ImageReceiptRetention/time.Second)).Find(&rows).Error; err != nil || len(rows) == 0 {
		return body
	}
	ready := make(map[string]model.ImageTransfer, len(rows))
	for _, row := range rows {
		if validImageTransferIdentity(&row) {
			ready[row.SourceSHA] = row
		}
	}
	for index, item := range gjson.GetBytes(body, "data").Array() {
		// Explicit Base64 output is never rewritten, even if another URL job
		// happens to be associated with this original provider response.
		if item.Get("b64_json").Exists() || item.Get("url").Type != gjson.String {
			continue
		}
		source := item.Get("url").String()
		row, ok := ready[imageTransferSourceSHA(source)]
		if !ok || row.SourceURL != source {
			continue
		}
		object, err := readyImageTransfer(ctx, &row)
		if err != nil {
			continue
		}
		publicURL, err := object.publicURL()
		if err != nil {
			continue
		}
		if changed, err := sjson.SetBytes(body, fmt.Sprintf("data.%d.url", index), publicURL); err == nil {
			body = changed
		}
	}
	return body
}
