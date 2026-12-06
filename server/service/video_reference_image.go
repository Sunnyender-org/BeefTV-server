package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

var (
	overseasReferenceBridgeAttemptTimeout = 30 * time.Second
	overseasReferenceBridgeRetryBackoff   = 300 * time.Millisecond
)

func shouldRetryR2ReferenceBridge(err error) bool {
	var ctrlErr *videoTransferError
	if !errors.As(err, &ctrlErr) {
		return false
	}
	switch ctrlErr.Code {
	case "worker_transport", "transfer_failed", "object_size_mismatch", "source_fetch_failed", "transfer_busy", "transfer_in_progress",
		"worker_http_408", "worker_http_502", "worker_http_503", "worker_http_504", "worker_http_522", "worker_http_524":
		return true
	default:
		return false
	}
}

type objectHeaderStore interface {
	Head(ctx context.Context, key string) (ObjectMeta, error)
}

// A generation can be reused for at most 72 hours. Even a ticket completed
// 30 minutes later plus a 73-hour URL rounded up to the next hour remains
// within the transient object's seven-day retention.
const videoReferenceGenerationDuration = 72 * time.Hour

func videoReferenceGeneration(at time.Time) []byte {
	return []byte(at.UTC().Truncate(videoReferenceGenerationDuration).Format(time.RFC3339))
}

func videoReferenceContentObjectID(kind ObjectKind, contentType string, data []byte, at time.Time) []byte {
	hasher := sha256.New()
	_, _ = hasher.Write([]byte("beefapi-video-ref-v2|"))
	_, _ = hasher.Write(videoReferenceGeneration(at))
	_, _ = hasher.Write([]byte{byte(kind), '|'})
	_, _ = hasher.Write([]byte(contentType))
	_, _ = hasher.Write([]byte{'|'})
	_, _ = hasher.Write(data)
	return hasher.Sum(nil)[:16]
}

func ValidateInlineReferenceImage(value string) ([]byte, string, error) {
	const maxBytes = 30 << 20
	header, encoded, ok := strings.Cut(value, ",")
	if !ok || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") {
		return nil, "", fmt.Errorf("reference image must be a base64 image data URL")
	}
	if len(encoded) > base64.StdEncoding.EncodedLen(maxBytes) {
		return nil, "", fmt.Errorf("reference image exceeds 30 MiB")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 || len(data) > maxBytes {
		return nil, "", fmt.Errorf("reference image base64 is invalid or too large")
	}
	contentType, err := seedanceReferenceImageType(data)
	if err != nil {
		return nil, "", err
	}
	return data, contentType, nil
}

// VideoReferenceStorageReady reports whether the transient reference object
// store is configured and able to host inline base64 reference media as HTTPS URLs.
func VideoReferenceStorageReady() bool {
	key, err := newMediaObjectKey(ObjectKindTransientImage, make([]byte, 16))
	if err != nil {
		return false
	}
	return mediaObjectStoreForKey(key) != nil
}

// HostVideoReferenceImage turns an inline image into a signed HTTPS input for
// URL-only video providers. It uses the existing private transient image store
// and its seven-day lifecycle; no source bytes or signed URLs enter logs.
func HostVideoReferenceImage(ctx context.Context, value string) (string, error) {
	data, contentType, err := ValidateInlineReferenceImage(value)
	if err != nil {
		return "", err
	}
	return hostVideoReferenceBytes(ctx, data, contentType, ObjectKindTransientImage)
}

// HostVideoReferenceMedia uses the existing transient video lifecycle for
// video-task inputs, including audio. It never fetches caller-provided URLs.
func HostVideoReferenceMedia(ctx context.Context, value, kind string) (string, error) {
	maxBytes := 200 << 20
	if kind == "audio" {
		maxBytes = 15 << 20
	} else if kind != "video" {
		return "", fmt.Errorf("unsupported reference media kind")
	}
	header, encoded, ok := strings.Cut(value, ",")
	if !ok || !strings.HasPrefix(header, "data:"+kind+"/") || !strings.HasSuffix(header, ";base64") || len(encoded) > base64.StdEncoding.EncodedLen(maxBytes) {
		return "", fmt.Errorf("reference %s must be a bounded base64 data URL", kind)
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 || len(data) > maxBytes {
		return "", fmt.Errorf("reference %s base64 is invalid or too large", kind)
	}
	mime := http.DetectContentType(data)
	if kind == "video" && mime != "video/mp4" {
		if _, err := measureSeedanceVideoMetadata(bytes.NewReader(data), int64(len(data))); err != nil {
			return "", fmt.Errorf("reference video must contain valid MP4 or MOV data")
		}
		mime = "video/quicktime"
	}
	if kind == "audio" {
		ext := ".mp3"
		if mime == "audio/wave" || mime == "audio/x-wav" || mime == "audio/wav" {
			ext = ".wav"
		}
		probeCtx, cancel := context.WithTimeout(ctx, ReferenceAudioProbeTimeout)
		_, err := referenceAudioDuration(probeCtx, data, ext)
		cancel()
		if err != nil {
			return "", fmt.Errorf("reference audio must contain valid MP3 or WAV data")
		}
		mime = "audio/mpeg"
		if ext == ".wav" {
			mime = "audio/wav"
		}
	}
	return hostVideoReferenceBytes(ctx, data, mime, ObjectKindTransientVideo)
}

func hostVideoReferenceBytes(ctx context.Context, data []byte, contentType string, kind ObjectKind) (string, error) {
	id := videoReferenceContentObjectID(kind, contentType, data, videoReferenceNow())
	key, err := newMediaObjectKey(kind, id)
	if err != nil {
		return "", err
	}
	store := mediaObjectStoreForKey(key)
	if store == nil {
		return "", fmt.Errorf("reference image storage is unavailable")
	}
	uploadTimeout := 30 * time.Second
	if kind == ObjectKindTransientVideo {
		uploadTimeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	reused := false
	stage, started := "head", time.Now()
	if headStore, ok := store.(objectHeaderStore); ok {
		meta, headErr := headStore.Head(ctx, key)
		if errors.Is(headErr, context.Canceled) || errors.Is(headErr, context.DeadlineExceeded) {
			return "", referenceStorageFailure(ctx, stage, started, store, headErr)
		}
		if headErr == nil &&
			meta.SizeBytes == int64(len(data)) &&
			strings.EqualFold(strings.TrimSpace(meta.ContentType), contentType) {
			reused = true
		}
	}
	if !reused {
		stage, started = "put", time.Now()
		if cos, ok := store.(*COSObjectStore); ok && kind == ObjectKindTransientImage {
			err = cos.putReferenceImage(ctx, key, data, contentType)
		} else {
			_, err = store.Put(ctx, key, bytes.NewReader(data), contentType)
		}
	}
	var readURL string
	if err == nil {
		stage, started = "sign", time.Now()
		readURL, err = signedReferenceMediaURL(ctx, key, contentType, videoReferenceReadTTL)
	}
	if err == nil {
		parsed, parseErr := url.Parse(readURL)
		if parseErr != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
			err = fmt.Errorf("reference image storage did not return an HTTPS URL")
		}
	}
	if err != nil {
		// Another request can already have reused this content-addressed object.
		// A failed signer owns only its request, not the shared object's lifetime.
		// Leave unreferenced uploads to the existing transient lifecycle.
		return "", referenceStorageFailure(ctx, stage, started, store, err)
	}
	return readURL, nil
}

var (
	r2ReferenceWarmSlots  = make(chan struct{}, 4)
	r2ReferenceWarmClient = &http.Client{Timeout: 5 * time.Second}
	r2ReferenceWarmHook   func(readURL string)
)

func warmSignedReferenceMediaURL(store *R2ObjectStore, readURL string) {
	if hook := r2ReferenceWarmHook; hook != nil {
		hook(readURL)
		return
	}
	if !store.hasLiveS3Client() {
		return
	}
	parsed, err := url.Parse(readURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return
	}
	select {
	case r2ReferenceWarmSlots <- struct{}{}:
	default:
		return
	}
	go func(target string) {
		defer func() { <-r2ReferenceWarmSlots }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
		if err != nil {
			return
		}
		resp, err := r2ReferenceWarmClient.Do(req) // #nosec G704 -- target is a locally signed HTTPS R2 delivery URL from store.SignedURL
		if err != nil {
			return
		}
		_ = resp.Body.Close()
	}(parsed.String())
}

func filenameForReferenceContentType(contentType string) string {
	return map[string]string{
		"image/png": "file.png", "image/jpeg": "file.jpg", "image/webp": "file.webp",
		"image/gif": "file.gif", "image/bmp": "file.bmp", "image/tiff": "file.tiff",
		"video/mp4": "video.mp4", "video/quicktime": "video.mov",
		"audio/mpeg": "audio.mp3", "audio/wav": "audio.wav",
		"text/plain": "subtitle.srt",
	}[contentType]
}

// R2's delivery Worker supports a MIME-checked filename after the signed token.
// Keep other ObjectStore implementations on their own URL contract.
func signedReferenceMediaURL(ctx context.Context, key, contentType string, ttl time.Duration) (string, error) {
	backend := mediaObjectStoreForKey(key)
	if backend == nil {
		return "", fmt.Errorf("reference media storage is unavailable")
	}
	value, err := backend.SignedURL(ctx, key, ttl)
	if err != nil {
		return "", err
	}
	store, ok := backend.(*R2ObjectStore)
	if !ok {
		return value, nil
	}
	filename := filenameForReferenceContentType(contentType)
	if filename == "" {
		return "", fmt.Errorf("unsupported reference media content type")
	}
	readURL := value + "/" + filename
	warmSignedReferenceMediaURL(store, readURL)
	return readURL, nil
}

const (
	overseasReferenceBridgeImageMaxBytes int64 = 30 << 20
	overseasReferenceBridgeVideoMaxBytes int64 = 200 << 20
)

func signedOverseasBridgedURL(ctx context.Context, target overseasBridgeTarget, key, contentType string, ttl time.Duration) (string, error) {
	if target.keyring == nil || strings.TrimSpace(target.deliveryBaseURL) == "" {
		return "", fmt.Errorf("R2 reference delivery is unavailable")
	}
	filename := filenameForReferenceContentType(contentType)
	if filename == "" {
		return "", fmt.Errorf("unsupported reference media content type")
	}
	if ttl <= 0 {
		ttl = videoReferenceReadTTL
	}
	base, err := signWorkerDeliveryURL(ctx, target.keyring, target.deliveryBaseURL, key, ttl, videoReferenceNow())
	if err != nil {
		return "", err
	}
	readURL := base + "/" + filename
	if target.r2Store != nil {
		warmSignedReferenceMediaURL(target.r2Store, readURL)
	}
	return readURL, nil
}

// BridgeOverseasReferenceMediaURL mirrors a signed COS transient reference object
// to the R2 edge store and returns a signed R2 delivery URL when configured.
// Production hosts prefer the Worker control endpoint (/internal/r2-reference-bridge)
// so media bytes stay off the API host and write directly into the Worker's own
// DELIVERY_BUCKET; legacy S3 mirroring remains as a fallback when an older or
// unconfigured Worker returns HTTP 404/405 and in fake-S3 unit tests.
func BridgeOverseasReferenceMediaURL(ctx context.Context, sourceURL string) (string, error) {
	if cosObjectStore == nil {
		return "", fmt.Errorf("COS object store is unavailable")
	}
	target, ok := activeOverseasBridgeTarget()
	if !ok {
		return "", fmt.Errorf("R2 reference object store is unavailable")
	}
	cosKey, r2Key, err := parseSignedCOSTransientReference(sourceURL)
	if err != nil {
		return "", err
	}
	if cachedURL, hit := LookupCachedOverseasReferenceMediaURL(ctx, sourceURL); hit {
		return cachedURL, nil
	}

	kind, _, err := ParseObjectKey(r2Key)
	if err != nil {
		return "", err
	}
	maxBytes := overseasReferenceBridgeVideoMaxBytes
	if kind == ObjectKindTransientImage {
		maxBytes = overseasReferenceBridgeImageMaxBytes
	}

	flightKey := overseasBridgeCache.key(target, cosKey)
	ch := overseasBridgeFlight.DoChan(flightKey, func() (any, error) {
		if ct, hit := overseasBridgeCache.get(target, cosKey, videoReferenceNow()); hit {
			return ct, nil
		}
		bridgeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()

		cosMeta, headErr := cosObjectStore.Head(bridgeCtx, cosKey)
		if headErr != nil || cosMeta.SizeBytes <= 0 {
			return "", fmt.Errorf("COS reference object is unavailable")
		}
		if cosMeta.SizeBytes > maxBytes {
			return "", fmt.Errorf("COS reference object exceeds overseas bridge size limit")
		}
		contentType := strings.ToLower(strings.TrimSpace(strings.Split(cosMeta.ContentType, ";")[0]))
		if contentType == "" {
			return "", fmt.Errorf("COS reference object content type is missing")
		}
		if filenameForReferenceContentType(contentType) == "" {
			return "", fmt.Errorf("unsupported reference media content type")
		}

		// Prefer Worker-side edge mirroring whenever no fake S3 test store is active.
		useWorkerControl := target.r2Store == nil || target.r2Store.hasLiveS3Client()
		workerMirrored := false
		if useWorkerControl {
			var (
				mirroredSize int64
				bridgeErr    error
			)
			for attempt := 0; attempt < 2; attempt++ {
				if attempt > 0 && overseasReferenceBridgeRetryBackoff > 0 {
					timer := time.NewTimer(overseasReferenceBridgeRetryBackoff)
					<-timer.C
				}
				attemptCtx, cancelAttempt := context.WithTimeout(context.WithoutCancel(ctx), overseasReferenceBridgeAttemptTimeout)
				bridgeSourceURL := sourceURL
				usedAccelerate := false
				if attempt > 0 {
					if accelURL, accelErr := cosObjectStore.presignOverseasBridgeAccelerateGet(attemptCtx, cosKey); accelErr == nil && accelURL != "" {
						bridgeSourceURL = accelURL
						usedAccelerate = true
					} else if accelErr != nil {
						common.SysLog(fmt.Sprintf("r2 reference bridge accelerate presign failed, retrying regional err=%v", accelErr))
					}
					common.SysLog(fmt.Sprintf("r2 reference bridge transient failure, retrying once accelerate=%t err=%v", usedAccelerate, bridgeErr))
				}
				mirroredSize, bridgeErr = transferVideoControl(
					attemptCtx,
					target.deliveryBaseURL,
					target.keyring,
					"/internal/r2-reference-bridge",
					"r2-reference-bridge-v1",
					map[string]any{
						"object_key": r2Key,
						"source_url": bridgeSourceURL,
						"expires_at": videoReferenceNow().Unix() + 90,
						"max_bytes":  maxBytes,
					},
				)
				cancelAttempt()
				if bridgeErr == nil || !shouldRetryR2ReferenceBridge(bridgeErr) {
					break
				}
			}
			if bridgeErr == nil {
				if mirroredSize != cosMeta.SizeBytes {
					return "", fmt.Errorf("R2 reference edge bridge size mismatch")
				}
				workerMirrored = true
			} else {
				var ctrlErr *videoTransferError
				canFallbackToS3 := target.r2Store != nil && target.r2Store.hasLiveS3Client() &&
					errors.As(bridgeErr, &ctrlErr) &&
					(ctrlErr.WorkerStatus == http.StatusNotFound || ctrlErr.WorkerStatus == http.StatusMethodNotAllowed)
				if !canFallbackToS3 {
					return "", fmt.Errorf("R2 reference edge bridge failed: %w", bridgeErr)
				}
			}
		}

		if !workerMirrored {
			if target.r2Store == nil {
				return "", fmt.Errorf("R2 reference object store is unavailable")
			}
			reused := false
			if r2Meta, r2HeadErr := target.r2Store.Head(bridgeCtx, r2Key); r2HeadErr == nil &&
				r2Meta.SizeBytes == cosMeta.SizeBytes &&
				strings.EqualFold(strings.TrimSpace(strings.Split(r2Meta.ContentType, ";")[0]), contentType) {
				reused = true
			}
			if !reused {
				reader, _, getErr := cosObjectStore.Get(bridgeCtx, cosKey)
				if getErr != nil {
					return "", fmt.Errorf("COS reference object read failed")
				}
				_, putErr := target.r2Store.Put(bridgeCtx, r2Key, reader, contentType)
				_ = reader.Close()
				if putErr != nil {
					return "", fmt.Errorf("R2 reference object write failed")
				}
			}
		}
		overseasBridgeCache.put(target, cosKey, contentType, videoReferenceNow())
		return contentType, nil
	})
	var val any
	select {
	case res := <-ch:
		if res.Err != nil {
			return "", res.Err
		}
		val = res.Val
	case <-ctx.Done():
		return "", ctx.Err()
	}
	contentType, _ := val.(string)
	signCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return signedOverseasBridgedURL(signCtx, target, r2Key, contentType, videoReferenceReadTTL)
}
