package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
)

// Managed upscales validate the finalized upload in the existing isolated
// validator. The API exchanges signed metadata only; legacy URL validation stays
// compatible on its original endpoint. No private object read capability is
// minted from a caller-provided object key.
func ValidateManagedUpscaleSource(ctx context.Context, imageURL, videoURL string) error {
	_, err := InspectManagedUpscaleSource(ctx, imageURL, videoURL)
	return err
}

// CanInspectManagedUpscaleSource reports whether the isolated reference
// validator is configured and can inspect the given upscale source URL over the
// managed transient COS path. External public URLs, generated delivery URLs,
// and non-matching buckets return false so callers fall back to bounded direct
// source inspection.
func isManagedUpscaleCOSKey(key string, expected ObjectKind) bool {
	kind, _, err := ParseObjectKey(key)
	if err != nil || kind != expected {
		return false
	}
	return isCOSObjectKey(key) || (expected == ObjectKindTransientVideo && common.IsCOSPrimaryVideoKey(key))
}

func isSignedCOSUpscaleURL(u *url.URL, key string, expected ObjectKind) bool {
	return u != nil && isManagedUpscaleCOSKey(key, expected) && u.Scheme == "https" && u.User == nil && u.Fragment == "" && u.EscapedPath() == "/"+key && u.Query().Get("X-Amz-Algorithm") == "AWS4-HMAC-SHA256" && u.Query().Get("X-Amz-Signature") != ""
}

// resolveVerifiedUpscaleCDNURL verifies an operator-signed CDN Type D delivery URL
// (e.g. cdn.beeftv.cn) and mints a short-lived COS SigV4 GET URL for that exact
// key so the isolated reference-validator inspects it over Guangzhou COS without
// pulling media bytes into the API process.
func resolveVerifiedUpscaleCDNURL(ctx context.Context, imageURL, videoURL string) (string, string, bool) {
	if !referenceValidatorConfigured() || (imageURL == "") == (videoURL == "") {
		return imageURL, videoURL, false
	}
	raw := imageURL
	expected := ObjectKindTransientImage
	if videoURL != "" {
		raw = videoURL
		expected = ObjectKindTransientVideo
	}
	if cosObjectStore != nil && cosObjectStore.cdn != nil {
		if key, ok := cosObjectStore.cdn.Verify(raw); ok && isCOSObjectKey(key) && isManagedUpscaleCOSKey(key, expected) {
			signed, err := cosObjectStore.SignedURL(ctx, key, referenceValidatorTimeout)
			if err == nil && signed != "" {
				if videoURL != "" {
					return "", signed, true
				}
				return signed, "", true
			}
		}
	}
	if expected == ObjectKindTransientVideo && cosVideoStore != nil && cosVideoStore.cdn != nil {
		if key, ok := cosVideoStore.cdn.Verify(raw); ok && common.IsCOSPrimaryVideoKey(key) && isManagedUpscaleCOSKey(key, expected) {
			signed, err := cosVideoStore.SignedURL(ctx, key, referenceValidatorTimeout)
			if err == nil && signed != "" {
				return "", signed, true
			}
		}
	}
	return imageURL, videoURL, false
}

func CanInspectManagedUpscaleSource(imageURL, videoURL string) bool {
	if !referenceValidatorConfigured() || (imageURL == "") == (videoURL == "") {
		return false
	}
	source, expected := imageURL, ObjectKindTransientImage
	if videoURL != "" {
		source, expected = videoURL, ObjectKindTransientVideo
	}
	u, err := url.Parse(source)
	if err != nil {
		return false
	}
	return isManagedUpscaleValidatorHostForKind(u.Host, expected) && isSignedCOSUpscaleURL(u, strings.TrimPrefix(u.Path, "/"), expected)
}

func isManagedUpscaleValidatorHost(host string) bool {
	return isManagedUpscaleValidatorHostForKind(host, ObjectKindTransientImage)
}

func isManagedUpscaleValidatorHostForKind(host string, expected ObjectKind) bool {
	if !validReferenceValidatorHost(host) {
		return false
	}
	var allowedHost string
	if configuredHost := strings.TrimSpace(os.Getenv("REFERENCE_VALIDATOR_COS_HOST")); configuredHost != "" {
		allowedHost = configuredHost
	} else if region := strings.TrimSpace(os.Getenv("COS_OBJECT_REGION")); region != "" && region != "ap-guangzhou" {
		return false
	} else if cosObjectStore != nil && cosObjectStore.R2ObjectStore != nil && strings.TrimSpace(cosObjectStore.bucket) != "" {
		allowedHost = strings.TrimSpace(cosObjectStore.bucket) + ".cos.ap-guangzhou.myqcloud.com"
	} else if bucket := strings.TrimSpace(os.Getenv("COS_OBJECT_BUCKET")); bucket != "" {
		allowedHost = bucket + ".cos.ap-guangzhou.myqcloud.com"
	} else {
		return false
	}
	return validValidatorTransferTargetHost(host, allowedHost, expected == ObjectKindTransientVideo)
}

// InspectUpscaleSource inspects an upscale image or video source, routing only
// signed managed Guangzhou COS transient uploads (including COS primary video
// objects and verified first-party CDN delivery URLs) to the isolated reference
// validator and all other public HTTPS URLs to bounded direct inspection.
func InspectUpscaleSource(ctx context.Context, imageURL, videoURL string) (UpscaleSourceMeta, error) {
	return InspectUpscaleSourceWithMaxVideoSeconds(ctx, imageURL, videoURL, FalUpscaleMaxVideoSeconds)
}

// InspectUpscaleSourceWithMaxVideoSeconds enforces a per-model video duration
// ceiling (defaulting to FalUpscaleMaxVideoSeconds when <= 0) for both managed
// COS validation and direct public URL probing.
func InspectUpscaleSourceWithMaxVideoSeconds(ctx context.Context, imageURL, videoURL string, maxVideoSeconds float64) (UpscaleSourceMeta, error) {
	if maxVideoSeconds <= 0 {
		maxVideoSeconds = FalUpscaleMaxVideoSeconds
	}
	if !CanInspectManagedUpscaleSource(imageURL, videoURL) {
		imageURL, videoURL, _ = resolveVerifiedUpscaleCDNURL(ctx, imageURL, videoURL)
	}
	if CanInspectManagedUpscaleSource(imageURL, videoURL) {
		meta, err := InspectManagedUpscaleSource(ctx, imageURL, videoURL)
		if err != nil {
			return UpscaleSourceMeta{}, err
		}
		if videoURL != "" && meta.DurationSeconds > maxVideoSeconds {
			return UpscaleSourceMeta{}, fmt.Errorf("视频时长为 %s 秒，超过当前模型上限（最长 %s），请裁剪视频或切换支持更长时长的模型", FormatExceededDurationSecZh(meta.DurationSeconds, maxVideoSeconds), FormatMediaDurationLimitZh(maxVideoSeconds))
		}
		return meta, nil
	}
	return InspectFalUpscaleSourceWithMaxVideoSeconds(ctx, imageURL, videoURL, maxVideoSeconds)
}

func isManagedUpscaleClientSourceFailure(failure *referenceValidationFailure) bool {
	if failure == nil || failure.Stage != "source_http" {
		return false
	}
	if failure.Code == "etag_invalid" {
		return true
	}
	if failure.Code == "response_invalid" && failure.Status == http.StatusOK {
		// referenceCapabilitySource.get rejects Content-Length > job.Bytes with HTTP 200.
		return true
	}
	return failure.Status >= http.StatusBadRequest && failure.Status < http.StatusInternalServerError && !isTransientValidatorHTTPStatus(failure.Status)
}

func InspectManagedUpscaleSource(ctx context.Context, imageURL, videoURL string) (UpscaleSourceMeta, error) {
	source, kind, limit := imageURL, "upscale_image", int64(falUpscaleMaxImageBytes)
	if videoURL != "" {
		source, kind, limit = videoURL, "upscale_video", MediaToolVideoMaxBytes
	}
	receipt, err := queryManagedSource(ctx, source, kind, limit)
	if err != nil {
		var failure *referenceValidationFailure
		if errors.As(err, &failure) && isManagedUpscaleClientSourceFailure(failure) {
			return UpscaleSourceMeta{}, errors.New("source does not meet format, size, pixel or duration limits")
		}
		return UpscaleSourceMeta{}, err
	}
	if kind == "upscale_image" && receipt.Mime != "image/png" && receipt.Mime != "image/jpeg" && receipt.Mime != "image/webp" || kind == "upscale_video" && receipt.Mime != "video/mp4" && receipt.Mime != "video/quicktime" {
		return UpscaleSourceMeta{}, ErrUpscaleSourceUnavailable
	}
	if kind == "upscale_video" {
		if receipt.Video == nil {
			return UpscaleSourceMeta{}, ErrUpscaleSourceUnavailable
		}
		return UpscaleSourceMeta{Width: receipt.Video.Width, Height: receipt.Video.Height, DurationSeconds: receipt.Video.DurationSeconds, FrameRate: receipt.Video.FrameRate, Mime: receipt.Mime}, nil
	}
	return UpscaleSourceMeta{Width: receipt.ImageWidth, Height: receipt.ImageHeight, Mime: receipt.Mime}, nil
}

func queryManagedSource(ctx context.Context, source, kind string, limit int64) (referenceValidationReceipt, error) {
	fail := func(err error) (referenceValidationReceipt, error) { return referenceValidationReceipt{}, err }
	input, sourceErr := url.Parse(source)
	if sourceErr != nil || input.Scheme != "https" || input.Hostname() == "" || input.User != nil || input.Fragment != "" {
		return fail(errors.New("source must be a public HTTPS URL without credentials"))
	}
	endpoint := strings.TrimSpace(os.Getenv("REFERENCE_VALIDATOR_URL"))
	target, err := url.Parse(endpoint)
	delivery := getImageDelivery()
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" || delivery.keyring == nil {
		return fail(ErrUpscaleSourceUnavailable)
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return fail(ErrUpscaleSourceUnavailable)
	}
	job := referenceValidationRequest{Key: strings.TrimPrefix(input.Path, "/"), URL: source, Kind: kind, Bytes: limit, Nonce: hex.EncodeToString(nonce[:]), ExpiresAt: time.Now().Add(referenceValidatorTimeout).Unix()}
	body, err := common.Marshal(job)
	if err != nil {
		return fail(ErrUpscaleSourceUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, referenceValidatorTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body)) // #nosec G704 -- endpoint is operator-owned REFERENCE_VALIDATOR_URL validated above (HTTPS, host, no userinfo/query/fragment), never a client-provided URL.
	if err != nil {
		return fail(ErrUpscaleSourceUnavailable)
	}
	id := delivery.keyring.currentID
	key := referenceValidationMAC(delivery.keyring.keys[id], referenceValidatorKeyDomain, nil)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Validator-Key-Id", id)
	req.Header.Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, referenceValidatorRequestDomain, body)))
	receipt, err := callReferenceValidatorReceipt(req, key, body)
	if errors.Is(err, errVideoReferenceUploadFormat) || errors.Is(err, errVideoReferenceUploadMismatch) {
		return fail(errors.New("source does not meet format, size, pixel or duration limits"))
	}
	if err != nil {
		var failure *referenceValidationFailure
		if errors.As(err, &failure) {
			logger.LogError(ctx, fmt.Sprintf("reference validation stage=%s code=%s http_status=%d storage_request_id=%s", failure.Stage, failure.Code, failure.Status, failure.RequestID))
		}
		return fail(&sourceProbeUnavailableError{msg: "source validation unavailable", cause: err})
	}
	if receipt.Error != "" {
		return fail(errors.New("source does not meet format, size, pixel or duration limits"))
	}
	return receipt, nil
}

func isSignedCOSReferenceURL(u *url.URL, key string, expected ObjectKind) bool {
	kind, _, err := ParseObjectKey(key)
	return u != nil && err == nil && kind == expected && isCOSObjectKey(key) && u.Scheme == "https" && u.User == nil && u.Fragment == "" && u.EscapedPath() == "/"+key && u.Query().Get("X-Amz-Algorithm") == "AWS4-HMAC-SHA256" && u.Query().Get("X-Amz-Signature") != ""
}

func validUpscaleValidationRequest(job referenceValidationRequest, allowedHost string) bool {
	source, err := url.Parse(job.URL)
	if err != nil {
		return false
	}
	expected := ObjectKindTransientImage
	validBytes := job.Bytes == int64(falUpscaleMaxImageBytes)
	switch job.Kind {
	case "upscale_video", "tool_video_probe":
		expected = ObjectKindTransientVideo
		// Allow both legacy 200 MiB and new 1 GiB API callers during rolling deploys.
		validBytes = job.Bytes > 0 && job.Bytes <= MediaToolVideoMaxBytes
	case "media_video":
		expected = ObjectKindTransientVideo
		validBytes = job.Bytes == SeedanceReferenceVideoMaxBytes
	case "billing_video":
		expected = ObjectKindTransientVideo
		validBytes = job.Bytes == 50<<20
	case "media_audio":
		expected = ObjectKindTransientVideo
		validBytes = job.Bytes == VideoReferenceAudioMaxBytes
	case "tool_audio_probe":
		expected = ObjectKindTransientVideo
		validBytes = job.Bytes > 0 && job.Bytes <= MediaToolAudioMaxBytes
	}
	nonce, nonceErr := hex.DecodeString(job.Nonce)
	now := time.Now().Unix()
	return isSignedCOSUpscaleURL(source, job.Key, expected) && validValidatorTransferTargetHost(source.Host, allowedHost, expected == ObjectKindTransientVideo) && validBytes && nonceErr == nil && len(nonce) == 16 && job.ExpiresAt > now && job.ExpiresAt <= now+120
}

func inspectUpscaleValidationSource(ctx context.Context, source *referenceCapabilitySource, job referenceValidationRequest) (referenceValidationReceipt, error) {
	empty := referenceValidationReceipt{}
	// Verify the caller's actual read URL at COS, then retain its strong ETag for
	// all subsequent reads. The URL grants no additional bucket authority.
	source.pinImageETag = true
	response, err := source.get(ctx, "")
	if err != nil {
		return empty, err
	}
	size := response.ContentLength
	mime := normalizeDeliveryContentType(response.Header.Get("Content-Type"))
	_ = response.Body.Close()
	if size <= 0 || size > job.Bytes {
		return empty, errVideoReferenceUploadFormat
	}
	source.size = size
	if job.Kind == "upscale_video" || job.Kind == "tool_video_probe" || job.Kind == "media_video" {
		if mime != "video/mp4" && mime != "video/quicktime" {
			return empty, errVideoReferenceUploadFormat
		}
		reader := newByteRangeReader(ctx, func(ctx context.Context, offset, length, _ int64) ([]byte, error) {
			raw, _, err := source.GetRange(ctx, job.Key, offset, length)
			return raw, err
		}, size, MediaDurationBudgetBytes)
		metadata, err := measureSeedanceVideoMetadata(reader, size)
		if err != nil || metadata.DurationSeconds <= 0 || job.Kind == "upscale_video" && metadata.DurationSeconds > 300 {
			return empty, errVideoReferenceUploadFormat
		}
		return referenceValidationReceipt{Mime: mime, Video: &metadata}, nil
	}
	if job.Kind == "billing_video" {
		body, _, err := source.Get(ctx, job.Key)
		if err != nil {
			return empty, err
		}
		data, err := io.ReadAll(io.LimitReader(body, job.Bytes+1))
		_ = body.Close()
		if err != nil || int64(len(data)) != size {
			return empty, errVideoReferenceUploadFormat
		}
		video, err := MeasureReferenceVideo(ctx, data)
		if err != nil {
			return empty, errVideoReferenceUploadFormat
		}
		video.Data = nil
		video.SizeBytes = size
		return referenceValidationReceipt{Mime: mime, BillingVideo: &video}, nil
	}
	if job.Kind == "media_audio" || job.Kind == "tool_audio_probe" {
		body, _, err := source.Get(ctx, job.Key)
		if err != nil {
			return empty, err
		}
		data, err := io.ReadAll(io.LimitReader(body, job.Bytes+1))
		_ = body.Close()
		if err != nil || int64(len(data)) != size {
			return empty, errVideoReferenceUploadFormat
		}
		audio, err := measureReferenceAudioBytes(ctx, data, job.URL, mime)
		if err != nil {
			return empty, errVideoReferenceUploadFormat
		}
		return referenceValidationReceipt{Mime: mime, Audio: &audio}, nil
	}
	// Validate the complete encoded image and bounded decoded dimensions using
	// the same image parser as legacy admission, without retaining its bytes.
	result, err := imagefetch.ValidateStreamWithFormats(func() (io.ReadCloser, error) { body, _, err := source.Get(ctx, job.Key); return body, err }, 32_000_000, func(format string) string {
		switch format {
		case "png", "jpeg", "webp":
			return "image/" + format
		}
		return ""
	})
	if err != nil || result.SizeBytes != size {
		return empty, errVideoReferenceUploadFormat
	}
	return referenceValidationReceipt{Mime: result.ContentType, ImageWidth: result.Width, ImageHeight: result.Height}, nil
}

// referenceValidatorConfigured reports whether the isolated reference validator
// (REFERENCE_VALIDATOR_URL) is deployed.
func referenceValidatorConfigured() bool {
	return strings.TrimSpace(os.Getenv("REFERENCE_VALIDATOR_URL")) != ""
}

func canValidateManagedReferenceRemotely(source string) bool {
	if !referenceValidatorConfigured() {
		return false
	}
	u, err := url.Parse(source)
	return err == nil && isSignedCOSReferenceURL(u, strings.TrimPrefix(u.Path, "/"), ObjectKindTransientVideo)
}

func isTransientValidatorHTTPStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
}

func shouldFallbackManagedReferenceProbe(err error) bool {
	var failure *referenceValidationFailure
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.Stage {
	case "validator_transport", "source_transport", "source_range", "source_body":
		return true
	case "source_http":
		// Preserve 412/etag_invalid changed-object TOCTOU guards and 401/403/404 as hard failures.
		return failure.Code != "etag_invalid" && isTransientValidatorHTTPStatus(failure.Status)
	case "validator_http":
		// HTTP 400 occurs when the deployed validator predates media_video/media_audio/billing_video
		// (or rejects the validator request claims/host after API URL syntax checks);
		// 408/429/5xx occur on validator slot timeout or transient upstream failure.
		// HTTP 403 (bad key/HMAC) and receipt-integrity/config errors remain hard failures.
		return failure.Status == http.StatusBadRequest || isTransientValidatorHTTPStatus(failure.Status)
	default:
		return false
	}
}

var ErrManagedReferenceValidationFailed = errors.New("reference validation failed")

type managedReferenceValidationFailureError struct {
	failure *referenceValidationFailure
}

func (e *managedReferenceValidationFailureError) Error() string {
	return ErrManagedReferenceValidationFailed.Error()
}

func (e *managedReferenceValidationFailureError) Unwrap() []error {
	if e.failure == nil {
		return []error{ErrManagedReferenceValidationFailed}
	}
	return []error{ErrManagedReferenceValidationFailed, e.failure}
}

func loadManagedReference[T any](ctx context.Context, source, kind string, limit int64, extract func(referenceValidationReceipt) (*T, bool), fallback func(context.Context, string) (T, error)) (T, error) {
	if !canValidateManagedReferenceRemotely(source) {
		return fallback(ctx, source)
	}
	receipt, err := queryManagedSource(ctx, source, kind, limit)
	if err != nil {
		if shouldFallbackManagedReferenceProbe(err) {
			return fallback(ctx, source)
		}
		var zero T
		if IsUpscaleSourceUnavailable(err) {
			var failure *referenceValidationFailure
			_ = errors.As(err, &failure)
			return zero, &managedReferenceValidationFailureError{failure: failure}
		}
		return zero, err
	}
	value, ok := extract(receipt)
	if !ok || value == nil {
		var zero T
		failure := validatorFailure("validator_receipt", "result_invalid", http.StatusOK, nil)
		logger.LogError(ctx, fmt.Sprintf("reference validation stage=%s code=%s http_status=%d storage_request_id=%s", failure.Stage, failure.Code, failure.Status, failure.RequestID))
		return zero, &managedReferenceValidationFailureError{failure: failure}
	}
	return *value, nil
}

func LoadManagedReferenceVideo(ctx context.Context, source string) (ReferenceVideoMetadata, error) {
	return loadManagedReference(ctx, source, "media_video", SeedanceReferenceVideoMaxBytes, func(r referenceValidationReceipt) (*ReferenceVideoMetadata, bool) {
		if r.Video == nil {
			return nil, false
		}
		video := *r.Video
		if video.Mime == "" {
			video.Mime = r.Mime
		}
		return &video, true
	}, LoadSeedanceVideoMetadata)
}

// CanInspectManagedReferenceVideo reports whether the isolated intranet
// reference validator is configured and can inspect source as a signed managed
// Guangzhou COS transient video upload.
func CanInspectManagedReferenceVideo(source string) bool {
	return CanInspectManagedUpscaleSource("", strings.TrimSpace(source))
}

// IsImmutableManagedReferenceVideoURL reports whether source is a server-owned
// immutable reference video (signed managed COS transient upload or inline data
// URI) whose bytes cannot be swapped between reserve measurement and provider fetch.
func IsImmutableManagedReferenceVideoURL(source string) bool {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "data:") {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	return isManagedUpscaleValidatorHost(u.Host) && isSignedCOSReferenceURL(u, strings.TrimPrefix(u.Path, "/"), ObjectKindTransientVideo)
}

// LoadManagedReferenceVideoForReserve probes reference video duration solely
// through the Guangzhou intranet reference-validator for signed managed COS
// transient uploads. External URLs and validator outages fail closed with no
// public HTTP fallback so reserve probing never touches the 5 Mbps public NIC
// or trusts mutable client-controlled URLs.
func LoadManagedReferenceVideoForReserve(ctx context.Context, source string) (ReferenceVideoMetadata, error) {
	if !CanInspectManagedReferenceVideo(source) {
		return ReferenceVideoMetadata{}, ErrManagedReferenceValidationFailed
	}
	receipt, err := queryManagedSource(ctx, source, "media_video", SeedanceReferenceVideoMaxBytes)
	if err != nil {
		return ReferenceVideoMetadata{}, err
	}
	if receipt.Video == nil {
		return ReferenceVideoMetadata{}, ErrManagedReferenceValidationFailed
	}
	video := *receipt.Video
	if video.Mime == "" {
		video.Mime = receipt.Mime
	}
	return video, nil
}

// SumMeasuredReferenceVideoSeconds sums server-measured durations across urls
// from a request-context metadata cache, returning nil if any URL is empty,
// unmeasured, invalid, or not an immutable server-managed asset. Returning nil
// causes callers to fall back to conservative model ceilings.
func SumMeasuredReferenceVideoSeconds(cache any, urls []string) *float64 {
	if len(urls) == 0 {
		return nil
	}
	measured, ok := cache.(map[string]ReferenceVideoMetadata)
	if !ok || len(measured) == 0 {
		return nil
	}
	total := 0.0
	for _, rawURL := range urls {
		u := strings.TrimSpace(rawURL)
		if u == "" || !IsImmutableManagedReferenceVideoURL(u) {
			return nil
		}
		meta, found := measured[u]
		if !found || math.IsNaN(meta.DurationSeconds) || math.IsInf(meta.DurationSeconds, 0) || meta.DurationSeconds <= 0 {
			return nil
		}
		total += meta.DurationSeconds
	}
	if total <= 0 {
		return nil
	}
	return &total
}

func loadInProcessToolVideo(ctx context.Context, source string) (ReferenceVideoMetadata, error) {
	return LoadVideoMetadataWithMaxBytes(ctx, source, MediaToolVideoMaxBytes)
}

func LoadManagedToolVideo(ctx context.Context, source string) (ReferenceVideoMetadata, error) {
	return loadManagedReference(ctx, source, "tool_video_probe", MediaToolVideoMaxBytes, func(r referenceValidationReceipt) (*ReferenceVideoMetadata, bool) {
		if r.Video == nil {
			return nil, false
		}
		video := *r.Video
		if video.Mime == "" {
			video.Mime = r.Mime
		}
		return &video, true
	}, loadInProcessToolVideo)
}

func LoadManagedToolVideoWithMaxBytes(ctx context.Context, source string, maxBytes int64) (ReferenceVideoMetadata, error) {
	if maxBytes <= 0 || maxBytes > MediaToolVideoMaxBytes {
		maxBytes = MediaToolVideoMaxBytes
	}
	return loadManagedReference(ctx, source, "tool_video_probe", maxBytes, func(r referenceValidationReceipt) (*ReferenceVideoMetadata, bool) {
		if r.Video == nil {
			return nil, false
		}
		video := *r.Video
		if video.Mime == "" {
			video.Mime = r.Mime
		}
		return &video, true
	}, func(fallbackCtx context.Context, fallbackSource string) (ReferenceVideoMetadata, error) {
		return LoadVideoMetadataWithMaxBytes(fallbackCtx, fallbackSource, maxBytes)
	})
}

func LoadManagedReferenceAudio(ctx context.Context, source string) (ReferenceAudio, error) {
	return loadManagedReference(ctx, source, "media_audio", VideoReferenceAudioMaxBytes, func(r referenceValidationReceipt) (*ReferenceAudio, bool) {
		return r.Audio, r.Audio != nil
	}, LoadReferenceAudio)
}

func loadInProcessToolAudio(ctx context.Context, source string) (ReferenceAudio, error) {
	return LoadReferenceAudioWithMaxBytes(ctx, source, MediaToolAudioMaxBytes)
}

func LoadManagedToolAudio(ctx context.Context, source string) (ReferenceAudio, error) {
	return loadManagedReference(ctx, source, "tool_audio_probe", MediaToolAudioMaxBytes, func(r referenceValidationReceipt) (*ReferenceAudio, bool) {
		return r.Audio, r.Audio != nil
	}, loadInProcessToolAudio)
}

func loadInProcessBillingReferenceVideo(ctx context.Context, source string) (ReferenceVideo, error) {
	loaded, err := LoadReferenceVideo(ctx, source)
	if err != nil {
		return ReferenceVideo{}, err
	}
	loaded.SizeBytes = int64(len(loaded.Data))
	return loaded, nil
}

// Metadata-only counterpart to the legacy full-byte billing/source snapshot
// when the isolated reference validator is configured; otherwise preserves the
// in-process measured snapshot so downstream billing/upload consumers retain Data.
func LoadManagedBillingReferenceVideo(ctx context.Context, source string) (ReferenceVideo, error) {
	return loadManagedReference(ctx, source, "billing_video", 50<<20, func(r referenceValidationReceipt) (*ReferenceVideo, bool) {
		if r.BillingVideo == nil {
			return nil, false
		}
		video := *r.BillingVideo
		video.Data = nil
		video.SourceURL = source
		return &video, true
	}, loadInProcessBillingReferenceVideo)
}
func ReferenceVideoSize(video ReferenceVideo) int64 {
	if video.SizeBytes > 0 {
		return video.SizeBytes
	}
	return int64(len(video.Data))
}
