package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
)

const (
	MaxStableOpenAIImageBytes          int64 = 15 * 1024 * 1024
	maxStableOpenAIImageWait                 = 15 * time.Second
	defaultCOSImageSyncTransferTimeout       = 28 * time.Second

	defaultShadowWorkers           = 2
	defaultShadowQueue             = 8
	maxConcurrentImageURLTransfers = 8
)

var cosImageSyncTransferTimeout = defaultCOSImageSyncTransferTimeout

func effectiveCOSImageSyncTransferTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("COS_IMAGE_SYNC_TRANSFER_TIMEOUT_SECONDS")); raw != "" {
		if seconds, err := strconv.Atoi(raw); err == nil && seconds > 0 {
			return time.Duration(seconds) * time.Second
		}
	}
	if cosImageSyncTransferTimeout > 0 {
		return cosImageSyncTransferTimeout
	}
	return defaultCOSImageSyncTransferTimeout
}

type ImageDelivery struct {
	mode                    string
	store                   ObjectStore
	keyring                 *DeliveryKeyring
	deliveryBaseURL         string
	domesticTransferURL     string
	proxyTTL                time.Duration
	workerTTL               time.Duration
	artifactRedirectEnabled bool
	shadowSync              bool
	shadowQueue             chan shadowJob
	shadowStop              chan struct{}
	shadowWG                sync.WaitGroup
	downloadURL             ImageDeliveryURLDownloader
	now                     func() time.Time
	metrics                 *imageDeliveryMetrics
}

type shadowJob struct {
	namespace    string
	kind         ObjectKind
	body         []byte
	contentType  string
	digest       [sha256.Size]byte
	sourceURL    string
	sourceBase64 string
}

type imageDeliveryMetrics struct {
	tokensIssued   atomic.Int64
	tokensRejected atomic.Int64
	redirects      atomic.Int64
	fallbacks      atomic.Int64
	putSuccess     atomic.Int64
	putFailure     atomic.Int64
	legacyIssued   atomic.Int64
	v2Issued       atomic.Int64
	shadowSkipped  atomic.Int64
	shadowAttempts atomic.Int64
	shadowVerified atomic.Int64
	shadowMismatch atomic.Int64
	shadowErrors   atomic.Int64
	shadowBytes    atomic.Int64
	shadowMillis   atomic.Int64
}

type ImageDeliveryMetricsSnapshot struct {
	TokensIssued   int64
	TokensRejected int64
	Redirects      int64
	Fallbacks      int64
	PutSuccess     int64
	PutFailure     int64
	LegacyIssued   int64
	V2Issued       int64
	ShadowSkipped  int64
	ShadowAttempts int64
	ShadowVerified int64
	ShadowMismatch int64
	ShadowErrors   int64
	ShadowBytes    int64
	ShadowMillis   int64
}

type LegacyImagePut func(body []byte, contentType string) (string, error)
type ImageDeliveryURLDownloader func(context.Context, string, int64) ([]byte, string, error)

var (
	objectStorageBackend = ObjectStorageBackendLocal
	imageDelivery        = newLegacyImageDelivery()
	transientObjectStore ObjectStore
)

func newLegacyImageDelivery() *ImageDelivery {
	return &ImageDelivery{
		mode:        ImageDeliveryModeLegacy,
		proxyTTL:    defaultProxyTokenTTL,
		workerTTL:   time.Duration(defaultWorkerTokenTTLSeconds) * time.Second,
		downloadURL: imagefetch.Download,
		now:         time.Now,
		metrics:     &imageDeliveryMetrics{},
	}
}

func getImageDelivery() *ImageDelivery {
	if imageDelivery == nil {
		return newLegacyImageDelivery()
	}
	return imageDelivery
}

func ImageDeliveryMode() string {
	return getImageDelivery().mode
}

func IsImageRedirectMode(mode string) bool {
	return mode == ImageDeliveryModeR2Redirect || mode == ImageDeliveryModeCOSRedirect
}

func ObjectStorageBackendName() string {
	return objectStorageBackend
}

func ArtifactRedirectEnabled() bool {
	return getImageDelivery().artifactRedirectEnabled
}

func InitObjectStorage() error {
	if err := initCOSObjectStore(context.Background()); err != nil {
		return err
	}
	settings, err := LoadObjectStorageSettings()
	if err != nil {
		return err
	}
	if err := applyObjectStorageSettings(context.Background(), settings); err != nil {
		return err
	}
	return initCOSVideoStore(context.Background())
}

func applyObjectStorageSettings(ctx context.Context, settings ObjectStorageSettings) error {
	if (settings.Backend == ObjectStorageBackendCOS || settings.ImageDeliveryMode == ImageDeliveryModeCOSRedirect) && cosObjectStore == nil {
		return fmt.Errorf("COS object storage is not configured")
	}
	delivery := newLegacyImageDelivery()
	delivery.mode = settings.ImageDeliveryMode
	delivery.keyring = settings.Keyring
	delivery.deliveryBaseURL = settings.DeliveryBaseURL
	delivery.domesticTransferURL = settings.COSDomesticTransferURL
	delivery.proxyTTL = settings.ProxyTokenTTL
	delivery.workerTTL = settings.WorkerTokenTTL
	delivery.artifactRedirectEnabled = settings.ArtifactRedirectEnabled

	localStore := NewLocalObjectStore("")
	var store ObjectStore = localStore
	if settings.ClientNeeded {
		r2Store, err := NewR2ObjectStore(ctx, settings)
		if err != nil {
			return err
		}
		delivery.store = r2Store
		transientObjectStore = r2Store
		if settings.Backend == ObjectStorageBackendR2 {
			store = NewHybridObjectStore(localStore, r2Store)
		}
	}
	if !settings.ClientNeeded {
		transientObjectStore = nil
	}
	if cosObjectStore != nil {
		// Keep historical local and R2 locators readable after a new-write switch.
		router := &HybridObjectStore{local: localStore, r2: transientObjectStore, cos: cosObjectStore}
		if settings.Backend != ObjectStorageBackendR2 {
			router.receiptWrites = localStore
		}
		store = router
		delivery.store = &HybridObjectStore{r2: transientObjectStore, cos: cosObjectStore}
	}
	if settings.ImageDeliveryMode == ImageDeliveryModeR2Shadow {
		delivery.startShadowWorkers(defaultShadowWorkers, defaultShadowQueue)
	}

	objectStorageBackend = settings.Backend
	artifactObjectStore = store
	imageDelivery = delivery
	common.SysLog(fmt.Sprintf(
		"object storage backend=%s image_delivery_mode=%s artifact_redirect=%t",
		settings.Backend, settings.ImageDeliveryMode, settings.ArtifactRedirectEnabled,
	))
	return nil
}

type ImageDeliveryTestConfig struct {
	Mode                string
	Store               ObjectStore
	Keyring             *DeliveryKeyring
	DeliveryBaseURL     string
	DomesticTransferURL string
	ArtifactRedirect    bool
	ShadowSync          bool
	ShadowWorkers       int
	ShadowQueue         int
	Now                 func() time.Time
	ProxyTTL            time.Duration
	WorkerTTL           time.Duration
	DownloadURL         ImageDeliveryURLDownloader
}

func (d *ImageDelivery) hasCOSTransferEndpoint() bool {
	return d != nil && (strings.TrimSpace(d.deliveryBaseURL) != "" || strings.TrimSpace(d.domesticTransferURL) != "")
}

func NewImageDeliveryForTest(cfg ImageDeliveryTestConfig) *ImageDelivery {
	delivery := newLegacyImageDelivery()
	if cfg.Mode != "" {
		delivery.mode = cfg.Mode
	}
	delivery.store = cfg.Store
	delivery.keyring = cfg.Keyring
	delivery.deliveryBaseURL = strings.TrimRight(cfg.DeliveryBaseURL, "/")
	delivery.domesticTransferURL = strings.TrimRight(cfg.DomesticTransferURL, "/")
	delivery.artifactRedirectEnabled = cfg.ArtifactRedirect
	delivery.shadowSync = cfg.ShadowSync
	if cfg.Now != nil {
		delivery.now = cfg.Now
	}
	if cfg.ProxyTTL > 0 {
		delivery.proxyTTL = cfg.ProxyTTL
	}
	if cfg.WorkerTTL > 0 {
		delivery.workerTTL = cfg.WorkerTTL
	}
	if cfg.DownloadURL != nil {
		delivery.downloadURL = cfg.DownloadURL
	}
	if delivery.mode == ImageDeliveryModeR2Shadow && !delivery.shadowSync {
		workers := cfg.ShadowWorkers
		queue := cfg.ShadowQueue
		if workers <= 0 {
			workers = defaultShadowWorkers
		}
		if cfg.ShadowQueue < 0 {
			queue = defaultShadowQueue
		}
		delivery.startShadowWorkers(workers, queue)
	}
	return delivery
}

func SetImageDeliveryForTest(delivery *ImageDelivery) func() {
	prevDelivery := imageDelivery
	prevBackend := objectStorageBackend
	if delivery == nil {
		delivery = newLegacyImageDelivery()
	}
	if delivery.now == nil {
		delivery.now = time.Now
	}
	if delivery.metrics == nil {
		delivery.metrics = &imageDeliveryMetrics{}
	}
	imageDelivery = delivery
	return func() {
		delivery.stopShadowWorkers()
		imageDelivery = prevDelivery
		objectStorageBackend = prevBackend
	}
}

func ResetObjectStorageForTest() {
	if imageDelivery != nil {
		imageDelivery.stopShadowWorkers()
	}
	objectStorageBackend = ObjectStorageBackendLocal
	artifactObjectStore = NewLocalObjectStore("")
	imageDelivery = newLegacyImageDelivery()
	transientObjectStore = nil
}

func CacheTransientImage(namespace string, kind ObjectKind, body []byte, contentType string, legacyPut LegacyImagePut) (string, bool, error) {
	return getImageDelivery().CacheTransient(namespace, kind, body, contentType, legacyPut)
}

func ShadowOpenAIImageURL(rawURL string) (bool, error) {
	return getImageDelivery().ShadowURL(deliveryNamespaceOpenAIImage, ObjectKindTransientImage, rawURL)
}

// StableOpenAIImageContext bounds synchronous image transfer wait so a stalled
// CF-to-COS transfer cannot hold an HTTP response past edge proxy cutoffs.
// Background RecoverImageTransfers runs without this cap.
func StableOpenAIImageContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if COSImageTransferEnabled() {
		return context.WithTimeout(ctx, effectiveCOSImageSyncTransferTimeout())
	}
	return context.WithTimeout(ctx, maxStableOpenAIImageWait)
}

// StabilizeOpenAIImageURL synchronously owns an upstream image before the
// response reaches the caller. It is active only in redirect mode; callers
// preserve the original URL when handled is false or err is non-nil.
func StabilizeOpenAIImageURL(ctx context.Context, rawURL string) (token string, handled bool, err error) {
	d := getImageDelivery()
	if d == nil || !IsImageRedirectMode(d.mode) {
		return "", false, nil
	}
	downloadCtx, cancel := StableOpenAIImageContext(ctx)
	defer cancel()
	if COSImageTransferEnabled() {
		var object GeneratedImageObject
		var transferErr error
		if requestID, _ := downloadCtx.Value(imageTransferRequestKey{}).(string); requestID != "" {
			object, transferErr = stabilizeScopedImageURL(downloadCtx, strings.TrimSpace(rawURL), requestID)
		} else {
			object, transferErr = storeGeneratedImageURL(downloadCtx, rawURL, "")
		}
		if transferErr != nil {
			return "", true, transferErr
		}
		recordGeneratedImageTransfer(object)
		token, err = object.token(d, deliveryNamespaceOpenAIImage)
		return token, true, err
	}
	body, contentType, sum, result, fetchErr := d.fetchStableOpenAIImage(downloadCtx, rawURL)
	if fetchErr != nil {
		d.metrics.fallbacks.Add(1)
		logDelivery("stabilize_url", deliveryNamespaceOpenAIImage, int64(len(body)), "pending", result)
		return "", true, fetchErr
	}
	token, err = d.putRedirectWithContext(downloadCtx, deliveryNamespaceOpenAIImage, ObjectKindTransientImage, body, contentType, sum)
	if err != nil {
		d.metrics.putFailure.Add(1)
		d.metrics.fallbacks.Add(1)
		logDelivery("stabilize_url", deliveryNamespaceOpenAIImage, int64(len(body)), digestPrefixHex(digestPrefix(sum)), "store_error")
		return "", true, err
	}
	logDelivery("stabilize_url", deliveryNamespaceOpenAIImage, int64(len(body)), digestPrefixHex(digestPrefix(sum)), "ready")
	return token, true, nil
}

type StabilizedImageURLResult struct {
	Token   string
	Handled bool
	Err     error
}

// StabilizeOpenAIImageURLs stabilizes a batch of HTTPS image URLs with bounded
// concurrency and per-batch URL deduplication, returning results aligned to the
// input slice. Callers keep JSON rewriting and gin.Context mutations on the
// request goroutine.
func StabilizeOpenAIImageURLs(ctx context.Context, rawURLs []string, stabilize func(context.Context, string) (string, bool, error)) []StabilizedImageURLResult {
	if len(rawURLs) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if stabilize == nil {
		stabilize = StabilizeOpenAIImageURL
	}
	results := make([]StabilizedImageURLResult, len(rawURLs))
	indexToUnique := make([]int, len(rawURLs))
	uniqueByURL := make(map[string]int, len(rawURLs))
	uniqueURLs := make([]string, 0, len(rawURLs))
	for i, raw := range rawURLs {
		trimmed := strings.TrimSpace(raw)
		if !strings.HasPrefix(strings.ToLower(trimmed), "https://") {
			indexToUnique[i] = -1
			continue
		}
		if uIdx, ok := uniqueByURL[trimmed]; ok {
			indexToUnique[i] = uIdx
			continue
		}
		uIdx := len(uniqueURLs)
		uniqueByURL[trimmed] = uIdx
		uniqueURLs = append(uniqueURLs, trimmed)
		indexToUnique[i] = uIdx
	}
	if len(uniqueURLs) == 0 {
		return results
	}
	uniqueResults := make([]StabilizedImageURLResult, len(uniqueURLs))
	if len(uniqueURLs) == 1 {
		if err := ctx.Err(); err != nil {
			uniqueResults[0] = StabilizedImageURLResult{Handled: true, Err: err}
		} else {
			token, handled, err := stabilize(ctx, uniqueURLs[0])
			uniqueResults[0] = StabilizedImageURLResult{Token: token, Handled: handled, Err: err}
		}
	} else {
		limit := maxConcurrentImageURLTransfers
		if len(uniqueURLs) < limit {
			limit = len(uniqueURLs)
		}
		jobs := make(chan int, len(uniqueURLs))
		for uIdx := range uniqueURLs {
			jobs <- uIdx
		}
		close(jobs)
		var wg sync.WaitGroup
		for w := 0; w < limit; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for uIdx := range jobs {
					if err := ctx.Err(); err != nil {
						uniqueResults[uIdx] = StabilizedImageURLResult{Handled: true, Err: err}
						continue
					}
					token, handled, err := stabilize(ctx, uniqueURLs[uIdx])
					uniqueResults[uIdx] = StabilizedImageURLResult{Token: token, Handled: handled, Err: err}
				}
			}()
		}
		wg.Wait()
	}
	for i, uIdx := range indexToUnique {
		if uIdx >= 0 {
			results[i] = uniqueResults[uIdx]
		}
	}
	return results
}

// FetchStableOpenAIImageURL downloads and validates a complete image without
// creating a second persistent object. WorkBuddy uses this path before writing
// the bytes to its own Canvas R2; ordinary API clients continue to use
// StabilizeOpenAIImageURL and receive a BeefAPI capability URL.
func FetchStableOpenAIImageURL(ctx context.Context, rawURL string) (body []byte, contentType string, handled bool, err error) {
	d := getImageDelivery()
	if d == nil || !IsImageRedirectMode(d.mode) {
		return nil, "", false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	downloadCtx, cancel := context.WithTimeout(ctx, maxStableOpenAIImageWait)
	defer cancel()
	body, contentType, sum, result, fetchErr := d.fetchStableOpenAIImage(downloadCtx, rawURL)
	if fetchErr != nil {
		d.metrics.fallbacks.Add(1)
		logDelivery("stable_bytes", deliveryNamespaceOpenAIImage, int64(len(body)), "pending", result)
		return nil, "", true, fetchErr
	}
	logDelivery("stable_bytes", deliveryNamespaceOpenAIImage, int64(len(body)), digestPrefixHex(digestPrefix(sum)), "ready")
	return body, contentType, true, nil
}

func (d *ImageDelivery) fetchStableOpenAIImage(ctx context.Context, rawURL string) ([]byte, string, [sha256.Size]byte, string, error) {
	if d.downloadURL == nil {
		return nil, "", [sha256.Size]byte{}, "fetch_unavailable", fmt.Errorf("image result downloader is unavailable")
	}
	body, _, err := d.downloadURL(ctx, strings.TrimSpace(rawURL), MaxStableOpenAIImageBytes)
	if err != nil {
		return nil, "", [sha256.Size]byte{}, "fetch_error", fmt.Errorf("image result download failed")
	}
	contentType, err := imagefetch.Validate(body)
	if err != nil {
		return body, "", [sha256.Size]byte{}, "decode_error", fmt.Errorf("image result is not a complete decodable image")
	}
	return body, contentType, sha256.Sum256(body), "ready", nil
}

func ShadowOpenAIImageBase64(encoded string) (bool, error) {
	return getImageDelivery().ShadowBase64(deliveryNamespaceOpenAIImage, ObjectKindTransientImage, encoded)
}

func LookupTransientImageBytes(token string) ([]byte, string, bool, error) {
	return getImageDelivery().LookupBytes(token)
}

func RedirectImageProxyToken(token string) (string, error) {
	return getImageDelivery().RedirectProxyToken(token)
}

func CurrentImageDeliveryMetrics() ImageDeliveryMetricsSnapshot {
	return getImageDelivery().SnapshotMetrics()
}

func ResetImageDeliveryMetrics() {
	getImageDelivery().ResetMetrics()
}

func (d *ImageDelivery) SnapshotMetrics() ImageDeliveryMetricsSnapshot {
	if d == nil || d.metrics == nil {
		return ImageDeliveryMetricsSnapshot{}
	}
	return ImageDeliveryMetricsSnapshot{
		TokensIssued:   d.metrics.tokensIssued.Load(),
		TokensRejected: d.metrics.tokensRejected.Load(),
		Redirects:      d.metrics.redirects.Load(),
		Fallbacks:      d.metrics.fallbacks.Load(),
		PutSuccess:     d.metrics.putSuccess.Load(),
		PutFailure:     d.metrics.putFailure.Load(),
		LegacyIssued:   d.metrics.legacyIssued.Load(),
		V2Issued:       d.metrics.v2Issued.Load(),
		ShadowSkipped:  d.metrics.shadowSkipped.Load(),
		ShadowAttempts: d.metrics.shadowAttempts.Load(),
		ShadowVerified: d.metrics.shadowVerified.Load(),
		ShadowMismatch: d.metrics.shadowMismatch.Load(),
		ShadowErrors:   d.metrics.shadowErrors.Load(),
		ShadowBytes:    d.metrics.shadowBytes.Load(),
		ShadowMillis:   d.metrics.shadowMillis.Load(),
	}
}

func (d *ImageDelivery) ResetMetrics() {
	if d == nil || d.metrics == nil {
		return
	}
	d.metrics.tokensIssued.Store(0)
	d.metrics.tokensRejected.Store(0)
	d.metrics.redirects.Store(0)
	d.metrics.fallbacks.Store(0)
	d.metrics.putSuccess.Store(0)
	d.metrics.putFailure.Store(0)
	d.metrics.legacyIssued.Store(0)
	d.metrics.v2Issued.Store(0)
	d.metrics.shadowSkipped.Store(0)
	d.metrics.shadowAttempts.Store(0)
	d.metrics.shadowVerified.Store(0)
	d.metrics.shadowMismatch.Store(0)
	d.metrics.shadowErrors.Store(0)
	d.metrics.shadowBytes.Store(0)
	d.metrics.shadowMillis.Store(0)
}

func (d *ImageDelivery) CacheTransient(namespace string, kind ObjectKind, body []byte, contentType string, legacyPut LegacyImagePut) (string, bool, error) {
	if d == nil || d.mode == "" || d.mode == ImageDeliveryModeLegacy {
		return "", false, nil
	}
	if _, err := namespaceID(namespace); err != nil {
		return "", true, err
	}
	if _, err := objectKindPrefix(kind); err != nil {
		return "", true, err
	}
	if len(body) == 0 {
		return "", true, fmt.Errorf("image body is empty")
	}
	if contentType == "" {
		contentType = "image/png"
	}
	sum := sha256.Sum256(body)

	switch d.mode {
	case ImageDeliveryModeR2Shadow:
		token, err := d.putLegacy(legacyPut, body, contentType)
		if err != nil {
			return "", true, err
		}
		d.shadowPut(namespace, kind, body, contentType, sum)
		return token, true, nil
	case ImageDeliveryModeR2Redirect, ImageDeliveryModeCOSRedirect:
		token, err := d.putRedirect(namespace, kind, body, contentType, sum)
		if err == nil {
			return token, true, nil
		}
		d.metrics.putFailure.Add(1)
		if d.mode == ImageDeliveryModeCOSRedirect {
			return "", true, err
		}
		d.metrics.fallbacks.Add(1)
		logDelivery("r2_put", namespace, int64(len(body)), digestPrefixHex(digestPrefix(sum)), "fallback")
		token, legacyErr := d.putLegacy(legacyPut, body, contentType)
		if legacyErr != nil {
			return "", true, legacyErr
		}
		return token, true, nil
	default:
		return "", false, nil
	}
}

func (d *ImageDelivery) ShadowURL(namespace string, kind ObjectKind, rawURL string) (bool, error) {
	if d == nil || d.mode != ImageDeliveryModeR2Shadow {
		return false, nil
	}
	if _, err := namespaceID(namespace); err != nil {
		return true, err
	}
	if _, err := objectKindPrefix(kind); err != nil {
		return true, err
	}
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return true, fmt.Errorf("image URL is empty")
	}
	d.enqueueShadow(shadowJob{
		namespace: namespace,
		kind:      kind,
		sourceURL: rawURL,
	})
	return true, nil
}

func (d *ImageDelivery) ShadowBase64(namespace string, kind ObjectKind, encoded string) (bool, error) {
	if d == nil || d.mode != ImageDeliveryModeR2Shadow {
		return false, nil
	}
	if _, err := namespaceID(namespace); err != nil {
		return true, err
	}
	if _, err := objectKindPrefix(kind); err != nil {
		return true, err
	}
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return true, fmt.Errorf("image base64 is empty")
	}
	if len(encoded) > base64.StdEncoding.EncodedLen(int(MaxArtifactUploadFileSize)) {
		d.metrics.shadowSkipped.Add(1)
		d.metrics.fallbacks.Add(1)
		logDelivery("shadow_put", namespace, 0, "pending", "oversized")
		return true, nil
	}
	d.enqueueShadow(shadowJob{
		namespace:    namespace,
		kind:         kind,
		sourceBase64: encoded,
	})
	return true, nil
}

func (d *ImageDelivery) putRedirect(namespace string, kind ObjectKind, body []byte, contentType string, sum [32]byte) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return d.putRedirectWithContext(ctx, namespace, kind, body, contentType, sum)
}

func (d *ImageDelivery) putRedirectWithContext(ctx context.Context, namespace string, kind ObjectKind, body []byte, contentType string, sum [32]byte) (string, error) {
	if d.store == nil || d.keyring == nil {
		return "", fmt.Errorf("r2 image delivery is not configured")
	}
	if COSImageTransferEnabled() && d.mode == ImageDeliveryModeCOSRedirect && (kind == ObjectKindTransientImage || kind == ObjectKindTransientImageJob) {
		var (
			object GeneratedImageObject
			err    error
		)
		if contentType == "image/gif" || contentType == "image/svg+xml" {
			object, err = storeGeneratedGIFOrSVGBytes(ctx, body, contentType, "", kind)
		} else {
			object, err = storeGeneratedImageBytes(ctx, body, contentType, "", kind)
		}
		if err != nil {
			return "", err
		}
		return object.token(d, namespace)
	}
	objectID, err := newObjectID()
	if err != nil {
		return "", err
	}
	key, err := BuildOpaqueObjectKey(kind, objectID)
	if d.mode == ImageDeliveryModeCOSRedirect {
		key, err = BuildCOSObjectKey(kind, objectID)
	}
	if err != nil {
		return "", err
	}
	stored, err := d.store.Put(ctx, key, bytes.NewReader(body), contentType)
	if err != nil {
		return "", err
	}
	expectedSize := int64(len(body))
	expectedDigest := fmt.Sprintf("%x", sum)
	if stored.SizeBytes != expectedSize || !strings.EqualFold(strings.TrimSpace(stored.SHA256Hex), expectedDigest) {
		return "", fmt.Errorf("stored image metadata does not match uploaded bytes")
	}
	reader, meta, err := d.store.Get(ctx, key)
	if err != nil {
		return "", fmt.Errorf("stored image readback failed: %w", err)
	}
	readback, readErr := io.ReadAll(&contextReader{ctx: ctx, r: io.LimitReader(reader, expectedSize+1)})
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil {
		return "", fmt.Errorf("stored image readback failed")
	}
	if int64(len(readback)) != expectedSize || meta.SizeBytes != expectedSize {
		return "", fmt.Errorf("stored image readback size mismatch")
	}
	if normalizeDeliveryContentType(meta.ContentType) != normalizeDeliveryContentType(contentType) {
		return "", fmt.Errorf("stored image readback content type mismatch")
	}
	readbackDigest := sha256.Sum256(readback)
	if !bytes.Equal(readbackDigest[:], sum[:]) {
		return "", fmt.Errorf("stored image readback digest mismatch")
	}
	d.metrics.putSuccess.Add(1)
	now := d.now()
	token, err := EncodeProxyV2Token(d.keyring, ProxyV2Claims{
		Namespace:    namespace,
		Kind:         kind,
		ObjectID:     objectID,
		Expiry:       now.Add(d.proxyTTL),
		DigestPrefix: digestPrefix(sum),
		COS:          d.mode == ImageDeliveryModeCOSRedirect,
	})
	if err != nil {
		return "", err
	}
	d.metrics.tokensIssued.Add(1)
	d.metrics.v2Issued.Add(1)
	logDelivery("proxy_token", namespace, stored.SizeBytes, digestPrefixHex(digestPrefix(sum)), "v2")
	return token, nil
}

func (d *ImageDelivery) putLegacy(legacyPut LegacyImagePut, body []byte, contentType string) (string, error) {
	if legacyPut == nil {
		return "", fmt.Errorf("legacy image cache is not configured")
	}
	token, err := legacyPut(body, contentType)
	if err != nil {
		return "", err
	}
	d.metrics.tokensIssued.Add(1)
	d.metrics.legacyIssued.Add(1)
	return token, nil
}

func (d *ImageDelivery) startShadowWorkers(workers, queue int) {
	if d == nil || d.shadowQueue != nil {
		return
	}
	if workers <= 0 {
		workers = defaultShadowWorkers
	}
	if queue < 0 {
		queue = defaultShadowQueue
	}
	d.shadowStop = make(chan struct{})
	d.shadowQueue = make(chan shadowJob, queue)
	for i := 0; i < workers; i++ {
		d.shadowWG.Add(1)
		go d.shadowWorker()
	}
}

func (d *ImageDelivery) stopShadowWorkers() {
	if d == nil || d.shadowStop == nil {
		return
	}
	close(d.shadowStop)
	d.shadowWG.Wait()
	d.shadowStop = nil
	d.shadowQueue = nil
}

func (d *ImageDelivery) shadowWorker() {
	defer d.shadowWG.Done()
	for {
		select {
		case <-d.shadowStop:
			return
		case job, ok := <-d.shadowQueue:
			if !ok {
				return
			}
			d.runShadowJob(job)
		}
	}
}

func (d *ImageDelivery) runShadowJob(job shadowJob) {
	if d.store == nil {
		return
	}
	started := time.Now()
	d.metrics.shadowAttempts.Add(1)
	if job.sourceURL != "" {
		if d.downloadURL == nil {
			d.recordShadowVerification(job, "fetch_unavailable", started, false)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		body, contentType, err := d.downloadURL(ctx, job.sourceURL, MaxArtifactUploadFileSize)
		cancel()
		if err != nil {
			d.recordShadowVerification(job, "fetch_error", started, false)
			return
		}
		job.body = body
		job.contentType = contentType
		job.digest = sha256.Sum256(body)
	}
	if job.sourceBase64 != "" {
		body, err := base64.StdEncoding.DecodeString(job.sourceBase64)
		if err != nil || len(body) == 0 || int64(len(body)) > MaxArtifactUploadFileSize {
			d.recordShadowVerification(job, "decode_error", started, false)
			return
		}
		contentType := strings.TrimSpace(strings.SplitN(http.DetectContentType(body), ";", 2)[0])
		if !strings.HasPrefix(strings.ToLower(contentType), "image/") {
			d.recordShadowVerification(job, "decode_not_image", started, false)
			return
		}
		job.body = body
		job.contentType = contentType
		job.digest = sha256.Sum256(body)
		job.sourceBase64 = ""
	}
	objectID, err := newObjectID()
	if err != nil {
		d.recordShadowVerification(job, "object_id_error", started, false)
		return
	}
	key, err := BuildOpaqueObjectKey(job.kind, objectID)
	if err != nil {
		d.recordShadowVerification(job, "object_key_error", started, false)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stored, err := d.store.Put(ctx, key, bytes.NewReader(job.body), job.contentType)
	if err != nil {
		d.metrics.putFailure.Add(1)
		d.recordShadowVerification(job, "put_error", started, false)
		return
	}
	d.metrics.putSuccess.Add(1)
	expectedSize := int64(len(job.body))
	expectedDigest := fmt.Sprintf("%x", job.digest)
	if stored.SizeBytes != expectedSize {
		d.recordShadowVerification(job, "put_size_mismatch", started, true)
		return
	}
	if !strings.EqualFold(strings.TrimSpace(stored.SHA256Hex), expectedDigest) {
		d.recordShadowVerification(job, "put_digest_mismatch", started, true)
		return
	}

	reader, meta, err := d.store.Get(ctx, key)
	if err != nil {
		d.recordShadowVerification(job, "read_error", started, false)
		return
	}
	readback, readErr := io.ReadAll(&contextReader{ctx: ctx, r: io.LimitReader(reader, expectedSize+1)})
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil {
		d.recordShadowVerification(job, "read_error", started, false)
		return
	}
	if int64(len(readback)) != expectedSize || meta.SizeBytes != expectedSize {
		d.recordShadowVerification(job, "read_size_mismatch", started, true)
		return
	}
	if normalizeDeliveryContentType(meta.ContentType) != normalizeDeliveryContentType(job.contentType) {
		d.recordShadowVerification(job, "content_type_mismatch", started, true)
		return
	}
	readbackDigest := sha256.Sum256(readback)
	if !bytes.Equal(readbackDigest[:], job.digest[:]) {
		d.recordShadowVerification(job, "read_digest_mismatch", started, true)
		return
	}
	d.metrics.shadowVerified.Add(1)
	d.metrics.shadowBytes.Add(expectedSize)
	d.recordShadowVerification(job, "ok", started, false)
}

func (d *ImageDelivery) recordShadowVerification(job shadowJob, result string, started time.Time, mismatch bool) {
	duration := time.Since(started)
	d.metrics.shadowMillis.Add(duration.Milliseconds())
	if result != "ok" {
		if mismatch {
			d.metrics.shadowMismatch.Add(1)
		} else {
			d.metrics.shadowErrors.Add(1)
		}
	}
	common.SysLog(fmt.Sprintf(
		"image_delivery event=shadow_verify namespace=%s size_bucket=%s digest_prefix=%s result=%s duration_ms=%d",
		job.namespace,
		sizeBucket(int64(len(job.body))),
		digestPrefixHex(digestPrefix(job.digest)),
		result,
		duration.Milliseconds(),
	))
}

func normalizeDeliveryContentType(contentType string) string {
	contentType = strings.TrimSpace(contentType)
	if separator := strings.IndexByte(contentType, ';'); separator >= 0 {
		contentType = contentType[:separator]
	}
	return strings.ToLower(strings.TrimSpace(contentType))
}

func (d *ImageDelivery) shadowPut(namespace string, kind ObjectKind, body []byte, contentType string, sum [32]byte) {
	if d.store == nil {
		return
	}
	copied := append([]byte(nil), body...)
	job := shadowJob{
		namespace:   namespace,
		kind:        kind,
		body:        copied,
		contentType: contentType,
		digest:      sum,
	}
	d.enqueueShadow(job)
}

func (d *ImageDelivery) enqueueShadow(job shadowJob) {
	if d.shadowSync || d.shadowQueue == nil {
		d.runShadowJob(job)
		return
	}
	select {
	case d.shadowQueue <- job:
	default:
		d.metrics.shadowSkipped.Add(1)
		d.metrics.fallbacks.Add(1)
		logDelivery("shadow_put", job.namespace, int64(len(job.body)), digestPrefixHex(digestPrefix(job.digest)), "skipped")
	}
}

func (d *ImageDelivery) RedirectProxyToken(token string) (string, error) {
	if !LooksLikeV2ImageProxyToken(token) {
		return "", fmt.Errorf("invalid token")
	}
	if d == nil || d.keyring == nil {
		d.reject("unconfigured")
		return "", fmt.Errorf("invalid token")
	}
	claims, err := DecodeProxyV2Token(d.keyring, token)
	if err != nil {
		d.reject("signature")
		return "", fmt.Errorf("invalid token")
	}
	if !d.now().Before(claims.Expiry) {
		d.reject("expired")
		return "", fmt.Errorf("invalid token")
	}
	if claims.COS {
		key, keyErr := BuildCOSObjectKey(claims.Kind, claims.ObjectID)
		if keyErr != nil || cosObjectStore == nil {
			return "", fmt.Errorf("COS image delivery is unavailable")
		}
		d.metrics.redirects.Add(1)
		return cosObjectStore.SignedClientURL(context.Background(), key, d.workerTTL)
	}
	workerToken, err := EncodeWorkerToken(d.keyring, WorkerClaims{
		Kind:        claims.Kind,
		ObjectID:    claims.ObjectID,
		Expiry:      d.now().Add(d.workerTTL),
		Disposition: WorkerDispositionInline,
	})
	if err != nil {
		d.reject("worker_token")
		return "", fmt.Errorf("invalid token")
	}
	if d.deliveryBaseURL == "" {
		d.reject("delivery_url")
		return "", fmt.Errorf("invalid token")
	}
	d.metrics.redirects.Add(1)
	logDelivery("redirect", claims.Namespace, 0, digestPrefixHex(claims.DigestPrefix), "ok")
	return d.deliveryBaseURL + "/o/" + workerToken, nil
}

func (d *ImageDelivery) LookupBytes(token string) ([]byte, string, bool, error) {
	if !LooksLikeV2ImageProxyToken(token) {
		return nil, "", false, nil
	}
	if d == nil || d.keyring == nil || d.store == nil {
		d.reject("unconfigured")
		return nil, "", true, fmt.Errorf("invalid token")
	}
	claims, err := DecodeProxyV2Token(d.keyring, token)
	if err != nil {
		d.reject("signature")
		return nil, "", true, fmt.Errorf("invalid token")
	}
	if !d.now().Before(claims.Expiry) {
		d.reject("expired")
		return nil, "", true, fmt.Errorf("invalid token")
	}
	key, err := BuildOpaqueObjectKey(claims.Kind, claims.ObjectID)
	if claims.COS {
		key, err = BuildCOSObjectKey(claims.Kind, claims.ObjectID)
	}
	if err != nil {
		return nil, "", true, fmt.Errorf("invalid token")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	reader, meta, err := d.store.Get(ctx, key)
	if err != nil {
		return nil, "", true, fmt.Errorf("object not found")
	}
	defer reader.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(&contextReader{ctx: ctx, r: reader}); err != nil {
		return nil, "", true, fmt.Errorf("object not found")
	}
	sum := sha256.Sum256(buf.Bytes())
	if !bytes.Equal(digestPrefix(sum), claims.DigestPrefix) {
		d.reject("digest")
		return nil, "", true, fmt.Errorf("invalid token")
	}
	contentType := meta.ContentType
	if contentType == "" {
		contentType = "image/png"
	}
	return buf.Bytes(), contentType, true, nil
}

func MaybeRedirectArtifactDownload(artifact *model.Artifact, disposition WorkerDisposition) (string, bool, error) {
	return getImageDelivery().ArtifactRedirectURL(artifact, disposition)
}

func (d *ImageDelivery) ArtifactRedirectURL(artifact *model.Artifact, disposition WorkerDisposition) (string, bool, error) {
	if artifact != nil && isCOSObjectKey(artifact.StorageKey) {
		if cosObjectStore == nil {
			return "", true, fmt.Errorf("COS artifact delivery is unavailable")
		}
		mode := "inline"
		if disposition == WorkerDispositionAttachment {
			mode = "attachment"
		}
		url, err := cosObjectStore.SignedClientDownloadURL(context.Background(), artifact.StorageKey, d.workerTTL, mode)
		return url, true, err
	}
	if d == nil || !d.artifactRedirectEnabled || artifact == nil {
		return "", false, nil
	}
	kind, objectID, err := ParseObjectKey(artifact.StorageKey)
	if err != nil {
		return "", false, nil
	}
	if d.keyring == nil || d.deliveryBaseURL == "" {
		return "", true, fmt.Errorf("artifact delivery is not configured")
	}
	token, err := EncodeWorkerToken(d.keyring, WorkerClaims{
		Kind:        kind,
		ObjectID:    objectID,
		Expiry:      d.now().Add(d.workerTTL),
		Disposition: disposition,
	})
	if err != nil {
		return "", true, err
	}
	logDelivery("artifact_redirect", "", artifact.SizeBytes, "", "ok")
	return d.deliveryBaseURL + "/o/" + token, true, nil
}

func (d *ImageDelivery) reject(reason string) {
	if d != nil && d.metrics != nil {
		d.metrics.tokensRejected.Add(1)
	}
	logDelivery("token_reject", "", 0, "", reason)
}

func newObjectID() ([]byte, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	return id, nil
}

func logDelivery(event, namespace string, size int64, digestPrefix, result string) {
	common.SysLog(fmt.Sprintf(
		"image_delivery event=%s namespace=%s size_bucket=%s digest_prefix=%s result=%s",
		event, namespace, sizeBucket(size), digestPrefix, result,
	))
}
