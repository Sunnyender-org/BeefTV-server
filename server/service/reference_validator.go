package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
)

const referenceValidatorKeyDomain = "reference-validator-key-v1"
const referenceValidatorRequestDomain = "reference-validator-request-v1"
const referenceValidatorReceiptDomain = "reference-validator-receipt-v1"
const referenceValidatorTimeout = 110 * time.Second
const referenceValidatorToolVideoTimeout = 5 * time.Minute
const referenceValidatorToolVideoCapabilityTTL = 6 * time.Minute

// This path intentionally dials its configured HTTPS peers directly. It must
// neither inherit the relay proxy nor transparently decode object compression.
var defaultReferenceValidatorTransport http.RoundTripper = &http.Transport{
	Proxy: nil, DisableCompression: true, ForceAttemptHTTP2: true,
	DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 60 * time.Second, MaxIdleConns: 8,
}

var referenceValidatorTransport = defaultReferenceValidatorTransport

// validatorSourceTransferTransport pins the SSRF-validated IP at dial time when
// fetching external source media URLs in handleValidatorCOSTransfer, closing
// DNS-rebinding TOCTOU while preserving Guangzhou internal COS (169.254.0.47).
var validatorSourceTransferTransport http.RoundTripper = &http.Transport{
	Proxy: nil, DisableCompression: true, ForceAttemptHTTP2: true,
	DialContext: common.NewSSRFSafeDialContext(common.SSRFDialOptions{
		Dialer:      &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second},
		AllowHostIP: common.IsAllowedGuangzhouInternalCOS,
	}),
	TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second, IdleConnTimeout: 60 * time.Second, MaxIdleConns: 8,
}

var globalValidatorSourceTransferTransport http.RoundTripper = &http.Transport{
	Proxy: nil, DisableCompression: true, ForceAttemptHTTP2: true,
	DialContext: common.NewSSRFSafeDialContext(common.SSRFDialOptions{
		Dialer:      &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second},
		AllowHostIP: isAllowedGlobalCOSIP,
	}),
	TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second, IdleConnTimeout: 60 * time.Second, MaxIdleConns: 8,
}

var (
	validatorImageTransferTimeout = 45 * time.Second
	validatorImageStallTimeout    = 20 * time.Second
	validatorVideoStallTimeout    = 30 * time.Second
)

type stallTimeoutReader struct {
	r        io.Reader
	timeout  time.Duration
	mu       sync.Mutex
	timer    *time.Timer
	stopped  bool
	timedOut bool
}

func newStallTimeoutReader(r io.Reader, timeout time.Duration, cancel context.CancelFunc) *stallTimeoutReader {
	sr := &stallTimeoutReader{r: r, timeout: timeout}
	if timeout > 0 && cancel != nil {
		sr.timer = time.AfterFunc(timeout, func() {
			sr.mu.Lock()
			if sr.stopped {
				sr.mu.Unlock()
				return
			}
			sr.stopped = true
			sr.timedOut = true
			sr.mu.Unlock()
			cancel()
		})
	}
	return sr
}

func (s *stallTimeoutReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil {
		s.Stop()
		return n, err
	}
	if n > 0 {
		s.mu.Lock()
		if !s.stopped && s.timer != nil {
			s.timer.Reset(s.timeout)
		}
		s.mu.Unlock()
	}
	return n, nil
}

func (s *stallTimeoutReader) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.stopped {
		s.stopped = true
		if s.timer != nil {
			s.timer.Stop()
		}
	}
	s.mu.Unlock()
}

func (s *stallTimeoutReader) TimedOut() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.timedOut
}

// referenceValidatorSourceTransport overrides source-fetch transport in tests.
// When nil (production default), resolveValidatorSourceTransferTransport selects
// globalValidatorSourceTransferTransport or validatorSourceTransferTransport.
var referenceValidatorSourceTransport http.RoundTripper

func resolveValidatorSourceTransferTransport(allowedHost string) http.RoundTripper {
	if referenceValidatorSourceTransport != nil {
		return referenceValidatorSourceTransport
	}
	if isGlobalCOSValidatorHost(allowedHost) {
		return globalValidatorSourceTransferTransport
	}
	return validatorSourceTransferTransport
}

func isAllowedValidatorProxySourceURL(rawURL string) bool {
	rawList := strings.TrimSpace(os.Getenv("REFERENCE_VALIDATOR_PROXY_ALLOWED_HOSTS"))
	if rawList == "" {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parsed.Hostname())), ".")
	if host == "" {
		return false
	}
	for _, entry := range strings.Split(rawList, ",") {
		candidate := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(entry)), ".")
		if candidate == "" {
			continue
		}
		if strings.HasPrefix(candidate, ".") {
			if strings.HasSuffix(host, candidate) && len(host) > len(candidate) {
				return true
			}
			continue
		}
		if host == candidate {
			return true
		}
	}
	return false
}

func referenceValidatorClient() *http.Client { return referenceValidatorClientForRequest("", "") }

func isStreamingImageValidationKind(kind string) bool {
	return kind == generatedImageValidationKind || kind == "image"
}

func isToolVideoValidationRequest(kind, purpose string) bool {
	return (kind == "video" || kind == "audio") && purpose == videoReferencePurposeMediaTool
}

func referenceValidatorClientForKind(kind string) *http.Client {
	return referenceValidatorClientForRequest(kind, "")
}

func referenceValidatorClientForRequest(kind, purpose string) *http.Client {
	timeout := referenceValidatorTimeout
	if isStreamingImageValidationKind(kind) {
		timeout = 0 // The caller owns cancellation; capability expiry only gates starting work.
	} else if isToolVideoValidationRequest(kind, purpose) {
		timeout = referenceValidatorToolVideoTimeout
	}
	return &http.Client{Transport: referenceValidatorTransport, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type referenceValidationFailure struct {
	Stage     string `json:"stage"`
	Code      string `json:"code"`
	Status    int    `json:"http_status,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	cause     error
}

func (f *referenceValidationFailure) Error() string {
	return errVideoReferenceUploadUnavailable.Error()
}
func (f *referenceValidationFailure) Unwrap() []error {
	if f.cause == nil {
		return []error{errVideoReferenceUploadUnavailable}
	}
	return []error{errVideoReferenceUploadUnavailable, f.cause}
}
func validatorFailure(stage, code string, status int, cause error) *referenceValidationFailure {
	return &referenceValidationFailure{Stage: stage, Code: code, Status: status, cause: cause}
}

type referenceValidationRequest struct {
	UserID    int    `json:"user_id"`
	TokenID   int    `json:"token_id"`
	Key       string `json:"object_key"`
	URL       string `json:"source_url"`
	Kind      string `json:"kind"`
	Purpose   string `json:"purpose,omitempty"`
	Bytes     int64  `json:"bytes"`
	SHA256    string `json:"sha256"`
	Mime      string `json:"mime"`
	Nonce     string `json:"nonce"`
	ExpiresAt int64  `json:"expires_at"`
}

type referenceValidationReceipt struct {
	BillingVideo  *ReferenceVideo             `json:"billing_video,omitempty"`
	Video         *ReferenceVideoMetadata     `json:"video,omitempty"`
	Audio         *ReferenceAudio             `json:"audio,omitempty"`
	ImageWidth    int                         `json:"image_width,omitempty"`
	ImageHeight   int                         `json:"image_height,omitempty"`
	RequestSHA256 string                      `json:"request_sha256"`
	Mime          string                      `json:"mime,omitempty"`
	Bytes         int64                       `json:"bytes,omitempty"`
	SHA256        string                      `json:"sha256,omitempty"`
	Error         string                      `json:"error,omitempty"`
	ExpiresAt     int64                       `json:"expires_at"`
	Failure       *referenceValidationFailure `json:"failure,omitempty"`
}

func referenceValidationMAC(key []byte, domain string, body []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + "\n"))
	_, _ = mac.Write(body)
	return mac.Sum(nil)
}

// DeriveReferenceValidatorKeys grants no ability to sign delivery/upload tokens.
// The caller must write this secret only to an owner-readable deployment file.
func DeriveReferenceValidatorKeys(parent string) (string, error) {
	keys, err := parseDeliveryKeyring(parent)
	if err != nil {
		return "", err
	}
	ids := []string{keys.currentID}
	for id := range keys.keys {
		if id != keys.currentID {
			ids = append(ids, id)
		}
	}
	var lines []string
	for _, id := range ids {
		key := referenceValidationMAC(keys.keys[id], referenceValidatorKeyDomain, nil)
		lines = append(lines, id+"="+base64.RawURLEncoding.EncodeToString(key))
	}
	return strings.Join(lines, "\n"), nil
}

func validateRemoteVideoReference(ctx context.Context, store referenceObjectStore, key string, ticket videoReferenceTicket, endpoint string) (result string, resultErr error) {
	started := time.Now()
	defer func() {
		code := "ok"
		if resultErr != nil {
			code = "unavailable"
			if errors.Is(resultErr, errVideoReferenceUploadMismatch) {
				code = "mismatch"
			}
			if errors.Is(resultErr, errVideoReferenceUploadFormat) {
				code = "format"
			}
			var failure *referenceValidationFailure
			if errors.As(resultErr, &failure) {
				logger.LogError(ctx, fmt.Sprintf("reference validation stage=%s code=%s http_status=%d storage_request_id=%s", failure.Stage, failure.Code, failure.Status, failure.RequestID))
			}
		}
		common.SysLog(fmt.Sprintf("reference validation backend=remote kind=%s bytes=%d code=%s elapsed_ms=%d", ticket.Kind, ticket.Bytes, code, time.Since(started).Milliseconds()))
	}()
	cos, ok := store.(*COSObjectStore)
	keys := getImageDelivery().keyring
	u, err := url.Parse(endpoint)
	if !ok || keys == nil || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return "", validatorFailure("validator_config", "invalid_config", 0, nil)
	}
	capabilityTTL := 2 * time.Minute
	validationTTL := referenceValidatorTimeout
	if ticket.Kind == "image" {
		capabilityTTL, validationTTL = generatedImageCapabilityTTL, generatedImageCapabilityTTL
	} else {
		if isToolVideoValidationRequest(ticket.Kind, ticket.Purpose) {
			capabilityTTL = referenceValidatorToolVideoCapabilityTTL
			validationTTL = referenceValidatorToolVideoTimeout
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, validationTTL)
		defer cancel()
	}
	source, err := cos.signedObjectURL(ctx, key, capabilityTTL, "")
	if err != nil {
		return "", validatorFailure("source_sign", storageDiagnosticCode(err), 0, err)
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return "", errVideoReferenceUploadUnavailable
	}
	expiry := time.Now().Add(validationTTL)
	if ticket.Kind != "image" && ticket.Expiry.Before(expiry) {
		expiry = ticket.Expiry
	}
	job := referenceValidationRequest{UserID: ticket.UserID, TokenID: ticket.TokenID, Key: key, URL: source,
		Kind: ticket.Kind, Purpose: ticket.Purpose, Bytes: ticket.Bytes, SHA256: hex.EncodeToString(ticket.SHA256[:]), Mime: ticket.Mime,
		Nonce: hex.EncodeToString(nonce[:]), ExpiresAt: expiry.Unix()}
	body, err := common.Marshal(job)
	if err != nil {
		return "", errVideoReferenceUploadUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body)) // #nosec G704 -- endpoint is operator-owned REFERENCE_VALIDATOR_URL validated above, never a client-provided URL.
	if err != nil {
		return "", errVideoReferenceUploadUnavailable
	}
	id := keys.currentID
	keyMaterial := referenceValidationMAC(keys.keys[id], referenceValidatorKeyDomain, nil)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Validator-Key-Id", id)
	req.Header.Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(keyMaterial, referenceValidatorRequestDomain, body)))
	return callReferenceValidator(req, keyMaterial, body)
}

func callReferenceValidator(req *http.Request, key, requestBody []byte) (string, error) {
	receipt, err := callReferenceValidatorReceipt(req, key, requestBody)
	if err != nil {
		return "", err
	}
	var job referenceValidationRequest
	if common.Unmarshal(requestBody, &job) == nil {
		if mime, ok := canonicalVideoReferenceMime(job.Kind, receipt.Mime); ok && mime == receipt.Mime {
			return mime, nil
		}
	}
	return "", validatorFailure("validator_receipt", "result_invalid", http.StatusOK, nil)
}

func callReferenceValidatorReceipt(req *http.Request, key, requestBody []byte) (referenceValidationReceipt, error) {
	var receipt referenceValidationReceipt
	startedAt := time.Now().Unix()
	var requestJob referenceValidationRequest
	_ = common.Unmarshal(requestBody, &requestJob)
	resp, err := referenceValidatorClientForRequest(requestJob.Kind, requestJob.Purpose).Do(req) // #nosec G704 -- req targets the validated operator-configured validator; request-body data cannot select its URL, and redirects are disabled.
	if err != nil {
		return receipt, validatorFailure("validator_transport", storageDiagnosticCode(err), 0, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if resp.StatusCode != http.StatusOK {
		return receipt, validatorFailure("validator_http", "http_status", resp.StatusCode, nil)
	}
	if err != nil || len(raw) > 4096 {
		return receipt, validatorFailure("validator_receipt", "read_invalid", resp.StatusCode, err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(resp.Header.Get("X-Validator-Signature"))
	if err != nil || !hmac.Equal(sig, referenceValidationMAC(key, referenceValidatorReceiptDomain, raw)) {
		return receipt, validatorFailure("validator_receipt", "signature_invalid", resp.StatusCode, nil)
	}
	var job referenceValidationRequest
	digest := sha256.Sum256(requestBody)
	if common.Unmarshal(raw, &receipt) != nil || common.Unmarshal(requestBody, &job) != nil {
		return receipt, validatorFailure("validator_receipt", "claims_invalid", resp.StatusCode, nil)
	}
	expired := time.Now().Unix() >= receipt.ExpiresAt
	// An image request must start under a valid one-object capability. A long
	// validation may finish after its start capability expires; the signed receipt
	// is still bound to this request's unpredictable nonce and complete body hash.
	if isStreamingImageValidationKind(job.Kind) {
		expired = startedAt >= receipt.ExpiresAt
	}
	if receipt.RequestSHA256 != hex.EncodeToString(digest[:]) || receipt.ExpiresAt != job.ExpiresAt || expired {
		return receipt, validatorFailure("validator_receipt", "claims_invalid", resp.StatusCode, nil)
	}
	switch receipt.Error {
	case "mismatch":
		return receipt, errVideoReferenceUploadMismatch
	case "format":
		return receipt, errVideoReferenceUploadFormat
	case "":
		return receipt, nil
	case "unavailable":
		if f := receipt.Failure; f != nil && safeStorageDiagnosticToken(f.Stage, 32) != "" && safeStorageDiagnosticToken(f.Code, 64) != "" {
			f.RequestID = safeMediaStorageRequestID(f.RequestID)
			if f.Status < 100 || f.Status > 599 {
				f.Status = 0
			}
			return receipt, f
		}
	}
	return receipt, validatorFailure("validator_receipt", "result_invalid", resp.StatusCode, nil)
}

// NewReferenceValidatorHandler reuses completion's validators without any DB,
// storage credential or publishing permission. keys must be purpose-derived.
func NewReferenceValidatorHandler(keys, allowedHost string) (http.Handler, error) {
	keyring, err := parseDeliveryKeyring(keys)
	if err != nil {
		return nil, err
	}
	if !validReferenceValidatorHost(allowedHost) {
		return nil, fmt.Errorf("invalid validator COS host")
	}
	slots := make(chan struct{}, 2)
	importSlots := make(chan struct{}, 4)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/internal/cloud-sync-inspect" {
			handleValidatorCloudSyncInspect(w, r, keyring, allowedHost, importSlots)
			return
		}
		if r.URL.Path == "/internal/cloud-sync-import" {
			handleValidatorCloudSyncImport(w, r, keyring, allowedHost, importSlots)
			return
		}
		if r.URL.Path == "/internal/cos-image-transfer" || r.URL.Path == "/internal/cos-video-transfer" || r.URL.Path == "/internal/mps-stage-transfer" {
			handleValidatorCOSTransfer(w, r, keyring, allowedHost)
			return
		}
		if r.URL.Path == "/internal/cos-image-upload" || r.URL.Path == "/internal/cos-receipt-upload" {
			handleValidatorCOSInlineUpload(w, r, keyring, allowedHost)
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, videoReferenceMaxBodyBytes+1))
		if err != nil || len(raw) > videoReferenceMaxBodyBytes {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		key, ok := keyring.lookup(r.Header.Get("X-Validator-Key-Id"))
		sig, sigErr := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Validator-Signature"))
		if !ok || sigErr != nil || !hmac.Equal(sig, referenceValidationMAC(key, referenceValidatorRequestDomain, raw)) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var job referenceValidationRequest
		if common.Unmarshal(raw, &job) != nil || !validReferenceValidationRequest(job, allowedHost) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		queueCtx, cancel := context.WithDeadline(r.Context(), time.Unix(job.ExpiresAt, 0))
		defer cancel()
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-queueCtx.Done():
			w.WriteHeader(http.StatusRequestTimeout)
			return
		}
		// A queued request can expire while a slot becomes available.
		if queueCtx.Err() != nil {
			w.WriteHeader(http.StatusRequestTimeout)
			return
		}
		ctx := queueCtx
		if isStreamingImageValidationKind(job.Kind) {
			ctx = r.Context()
		}
		source := &referenceCapabilitySource{url: job.URL, size: job.Bytes, client: referenceValidatorClientForRequest(job.Kind, job.Purpose)}
		requestDigest := sha256.Sum256(raw)
		receipt := referenceValidationReceipt{RequestSHA256: hex.EncodeToString(requestDigest[:]), ExpiresAt: job.ExpiresAt}
		var validationErr error
		if job.Kind == "upscale_image" || job.Kind == "upscale_video" || job.Kind == "tool_video_probe" || job.Kind == "tool_audio_probe" || job.Kind == "media_video" || job.Kind == "media_audio" || job.Kind == "billing_video" {
			var inspected referenceValidationReceipt
			inspected, validationErr = inspectUpscaleValidationSource(ctx, source, job)
			receipt.Mime, receipt.Video, receipt.Audio, receipt.BillingVideo = inspected.Mime, inspected.Video, inspected.Audio, inspected.BillingVideo
			receipt.ImageWidth, receipt.ImageHeight = inspected.ImageWidth, inspected.ImageHeight
		} else if job.Kind == generatedImageValidationKind {
			var image GeneratedImageValidation
			image, validationErr = inspectGeneratedImageSource(ctx, source, job)
			receipt.Mime, receipt.Bytes, receipt.SHA256 = image.ContentType, image.SizeBytes, image.SHA256Hex
		} else {
			digest, _ := hex.DecodeString(job.SHA256)
			ticket := videoReferenceTicket{Kind: job.Kind, Purpose: job.Purpose, Bytes: job.Bytes, Mime: job.Mime}
			copy(ticket.SHA256[:], digest)
			receipt.Mime, validationErr = validateCandidateVideoReference(ctx, source, job.Key, ticket)
		}
		if validationErr != nil {
			receipt.Error = "unavailable"
			receipt.Failure = source.failure
			if errors.Is(validationErr, errVideoReferenceUploadMismatch) {
				receipt.Error = "mismatch"
			}
			if errors.Is(validationErr, errVideoReferenceUploadFormat) {
				receipt.Error = "format"
			}
		}
		body, marshalErr := common.Marshal(receipt)
		if marshalErr != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, referenceValidatorReceiptDomain, body)))
		_, _ = w.Write(body)
	}), nil
}

func extractCOSHostBucketRegion(host string) (bucket, region string, ok bool) {
	normalized := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	var withoutSuffix string
	for _, suffix := range []string{".myqcloud.com", ".tencentcos.cn"} {
		if strings.HasSuffix(normalized, suffix) {
			withoutSuffix = strings.TrimSuffix(normalized, suffix)
			break
		}
	}
	if withoutSuffix == "" {
		return "", "", false
	}
	idx := strings.Index(withoutSuffix, ".cos.")
	if idx <= 0 {
		return "", "", false
	}
	bucket = withoutSuffix[:idx]
	region = withoutSuffix[idx+len(".cos."):]
	if !cosVideoBucket.MatchString(bucket) || !isSupportedCOSRegion(region) {
		return "", "", false
	}
	return bucket, region, true
}

func isGlobalCOSValidatorHost(host string) bool {
	_, region, ok := extractCOSHostBucketRegion(host)
	return ok && cosGlobalRegion.MatchString(region)
}

func validReferenceValidatorHost(host string) bool {
	_, _, ok := extractCOSHostBucketRegion(host)
	return ok
}

func validReferenceValidationRequest(job referenceValidationRequest, allowedHost string) bool {
	if job.Kind == "upscale_image" || job.Kind == "upscale_video" || job.Kind == "tool_video_probe" || job.Kind == "tool_audio_probe" || job.Kind == "media_video" || job.Kind == "media_audio" || job.Kind == "billing_video" {
		return validUpscaleValidationRequest(job, allowedHost)
	}
	if job.Kind == generatedImageValidationKind {
		return validGeneratedImageValidationRequest(job, allowedHost)
	}
	u, err := url.Parse(job.URL)
	if err != nil {
		return false
	}
	expectedKind, _, keyErr := ParseObjectKey(job.Key)
	kind, purpose, mime, _, _, normalizeErr := normalizeVideoReferenceUpload(VideoReferenceUploadRequest{Kind: job.Kind, Purpose: job.Purpose, Bytes: job.Bytes, Mime: job.Mime, SHA256: job.SHA256})
	nonce, nonceErr := hex.DecodeString(job.Nonce)
	now := time.Now().Unix()
	validExpiry := job.ExpiresAt > now && job.ExpiresAt <= now+120 && u.Query().Get("X-Amz-Expires") == "120"
	if job.Kind == "image" {
		validExpiry = job.ExpiresAt > now && job.ExpiresAt <= now+int64(generatedImageCapabilityTTL/time.Second) && validGeneratedImageSourceTTL(u.Query().Get("X-Amz-Expires"), job.ExpiresAt-now)
	} else if isToolVideoValidationRequest(job.Kind, job.Purpose) {
		maxTTL := int64(referenceValidatorToolVideoCapabilityTTL / time.Second)
		expSec, expErr := strconv.ParseInt(u.Query().Get("X-Amz-Expires"), 10, 64)
		validExpiry = job.ExpiresAt > now && job.ExpiresAt <= now+maxTTL && expErr == nil && expSec >= 1 && expSec <= maxTTL
	}
	return err == nil && u.Scheme == "https" && u.Host == allowedHost && u.User == nil && u.Fragment == "" &&
		u.EscapedPath() == "/"+job.Key && keyErr == nil && isCOSObjectKey(job.Key) && expectedKind == videoReferenceObjectKind(job.Kind) &&
		normalizeErr == nil && kind == job.Kind && purpose == job.Purpose && mime == job.Mime && job.UserID > 0 && job.TokenID > 0 && nonceErr == nil && len(nonce) == 16 &&
		validExpiry && u.Query().Get("X-Amz-Signature") != ""
}

type referenceCapabilitySource struct {
	url     string
	size    int64
	client  *http.Client
	failure *referenceValidationFailure
	// Images use two complete opens; pin the second to the first
	// immutable COS representation before handing any bytes to the full decoder.
	pinImageETag bool
	imageETag    string
}

func (s *referenceCapabilitySource) Head(ctx context.Context, _ string) (ObjectMeta, error) {
	// The signed expected size is independently proved by the complete GET.
	return ObjectMeta{SizeBytes: s.size}, ctx.Err()
}

func (s *referenceCapabilitySource) Get(ctx context.Context, _ string) (io.ReadCloser, ObjectMeta, error) {
	resp, err := s.get(ctx, "")
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	return &referenceValidationBody{ReadCloser: resp.Body, source: s}, ObjectMeta{SizeBytes: resp.ContentLength}, nil
}

type referenceValidationBody struct {
	io.ReadCloser
	source *referenceCapabilitySource
}

func (b *referenceValidationBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		b.source.failure = validatorFailure("source_body", storageDiagnosticCode(err), 0, err)
	}
	return n, err
}

func (s *referenceCapabilitySource) get(ctx context.Context, rangeHeader string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil) // #nosec G704 -- only constructed after HMAC verification and exact configured COS host, HTTPS, and object-path validation in NewReferenceValidatorHandler.
	if err != nil {
		return nil, errVideoReferenceUploadUnavailable
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	req.Header.Set("Accept-Encoding", "identity")
	if s.pinImageETag && s.imageETag != "" {
		req.Header.Set("If-Match", s.imageETag)
	}
	resp, err := s.client.Do(req) // #nosec G704 -- source URL passed the signed one-object allowlist above; referenceValidatorClientForKind disables redirects and environment proxies.
	if err != nil {
		s.failure = validatorFailure("source_transport", storageDiagnosticCode(err), 0, err)
		return nil, s.failure
	}
	expectedStatus := http.StatusOK
	if rangeHeader != "" {
		expectedStatus = http.StatusPartialContent
	}
	if resp.StatusCode != expectedStatus || (rangeHeader == "" && resp.ContentLength > s.size) {
		_ = resp.Body.Close()
		s.failure = validatorFailure("source_http", "response_invalid", resp.StatusCode, nil)
		s.failure.RequestID = safeMediaStorageRequestID(resp.Header.Get("X-Cos-Request-Id"))
		return nil, s.failure
	}
	if s.pinImageETag {
		etag := resp.Header.Get("ETag")
		if len(etag) < 3 || len(etag) > 256 || etag[0] != '"' || etag[len(etag)-1] != '"' || strings.HasPrefix(etag, "W/") || (s.imageETag != "" && etag != s.imageETag) {
			_ = resp.Body.Close()
			s.failure = validatorFailure("source_http", "etag_invalid", resp.StatusCode, nil)
			return nil, s.failure
		}
		s.imageETag = etag
	}
	return resp, nil
}

func (s *referenceCapabilitySource) GetRange(ctx context.Context, _ string, offset, length int64) ([]byte, ObjectMeta, error) {
	if offset < 0 || length <= 0 || offset > s.size-length {
		return nil, ObjectMeta{}, errVideoReferenceUploadUnavailable
	}
	resp, err := s.get(ctx, byteRangeHeader(offset, length))
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", offset, offset+length-1, s.size) {
		s.failure = validatorFailure("source_range", "range_invalid", resp.StatusCode, nil)
		return nil, ObjectMeta{}, s.failure
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, length+1))
	if err != nil || int64(len(data)) != length {
		s.failure = validatorFailure("source_range", "read_invalid", resp.StatusCode, err)
		return nil, ObjectMeta{}, s.failure
	}
	return data, ObjectMeta{SizeBytes: s.size}, nil
}

type validatorCOSTransferJob struct {
	ObjectKey string `json:"object_key"`
	SourceURL string `json:"source_url"`
	TargetURL string `json:"target_url"`
	ExpiresAt int64  `json:"expires_at"`
	MaxBytes  int64  `json:"max_bytes"`
	MediaType string `json:"media_type"`
}

func writeValidatorTransferJSON(w http.ResponseWriter, status int, payload map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body, err := common.Marshal(payload); err == nil {
		_, _ = w.Write(body)
	}
}

func validValidatorTransferMAC(r *http.Request, key []byte, domain string, raw []byte) bool {
	want := referenceValidationMAC(key, domain, raw)
	for _, header := range []string{"X-Validator-Signature", "X-Transfer-Signature"} {
		if sig, err := base64.RawURLEncoding.DecodeString(r.Header.Get(header)); err == nil && hmac.Equal(sig, want) {
			return true
		}
	}
	return false
}

func validValidatorTransferTargetHost(targetHost, allowedHost string, isVideo bool) bool {
	if targetHost == allowedHost {
		return true
	}
	if !isVideo {
		return false
	}
	targetBucket, targetRegion, targetOK := extractCOSHostBucketRegion(targetHost)
	allowedBucket, allowedRegion, allowedOK := extractCOSHostBucketRegion(allowedHost)
	if !targetOK || !allowedOK || targetRegion != allowedRegion {
		return false
	}
	idxAllowed := strings.LastIndex(allowedBucket, "-")
	idxTarget := strings.LastIndex(targetBucket, "-")
	return idxAllowed > 0 && idxTarget > 0 && allowedBucket[idxAllowed:] == targetBucket[idxTarget:]
}

func validValidatorCOSTransferJob(job validatorCOSTransferJob, allowedHost string, isVideo bool) (int64, []string, bool) {
	now := time.Now().Unix()
	if job.ExpiresAt <= now || job.ExpiresAt > now+120 || !safeImageTransferSource(job.SourceURL) {
		return 0, nil, false
	}
	kind, _, keyErr := ParseObjectKey(job.ObjectKey)
	if keyErr != nil {
		return 0, nil, false
	}
	var maxBytes int64
	var allowedMimes []string
	if isVideo {
		audio := job.MediaType == "audio"
		if kind != ObjectKindTransientVideo || (job.MediaType != "" && !audio) {
			return 0, nil, false
		}
		maxBytes = int64(MaxManagedVideoBytes)
		allowedMimes = []string{"video/mp4", "video/quicktime", "application/octet-stream"}
		if audio {
			maxBytes = MaxManagedAudioBytes
			allowedMimes = allowedManagedAudioMimes
			if job.MaxBytes != maxBytes {
				return 0, nil, false
			}
		} else {
			// Accept bounded positive caps <= MaxManagedVideoBytes so rolling deploys
			// can serve both legacy 256 MiB and new 2 GiB API callers safely.
			if job.MaxBytes <= 0 || job.MaxBytes > maxBytes {
				return 0, nil, false
			}
			maxBytes = job.MaxBytes
		}
	} else {
		if kind != ObjectKindTransientImage || !isCOSObjectKey(job.ObjectKey) || job.MediaType != "" {
			return 0, nil, false
		}
		maxBytes = 5 << 30
		if job.MaxBytes != 0 {
			if job.MaxBytes < 0 || job.MaxBytes > maxBytes {
				return 0, nil, false
			}
			maxBytes = job.MaxBytes
		}
		allowedMimes = []string{"image/png", "image/jpeg", "image/webp", "image/gif", "image/svg+xml"}
	}
	u, err := url.Parse(job.TargetURL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.EscapedPath() != "/"+job.ObjectKey ||
		!validValidatorTransferTargetHost(u.Host, allowedHost, isVideo) {
		return 0, nil, false
	}
	maxExpires := 600
	if isVideo && job.MediaType != "audio" {
		maxExpires = 1200
	}
	expires, expErr := strconv.Atoi(u.Query().Get("X-Amz-Expires"))
	if expErr != nil || expires < 300 || expires > maxExpires || u.Query().Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" ||
		u.Query().Get("X-Amz-Signature") == "" || !strings.Contains(";"+u.Query().Get("X-Amz-SignedHeaders")+";", ";x-cos-forbid-overwrite;") {
		return 0, nil, false
	}
	return maxBytes, allowedMimes, true
}

func validMPSStagingInputKey(key string) bool {
	const prefix = "mps-transient/v1/"
	if !strings.HasPrefix(key, prefix) {
		return false
	}
	rest := strings.TrimPrefix(key, prefix)
	switch {
	case strings.HasSuffix(rest, "-in.mp4"):
		rest = strings.TrimSuffix(rest, "-in.mp4")
	case strings.HasSuffix(rest, "-in.mov"):
		rest = strings.TrimSuffix(rest, "-in.mov")
	default:
		return false
	}
	if len(rest) != 32 {
		return false
	}
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func validMPSStageTargetHost(host string) bool {
	const suffix = ".myqcloud.com"
	if !strings.HasSuffix(host, suffix) {
		return false
	}
	withoutSuffix := strings.TrimSuffix(host, suffix)
	idx := strings.Index(withoutSuffix, ".cos.")
	if idx <= 0 {
		return false
	}
	bucket := withoutSuffix[:idx]
	region := withoutSuffix[idx+len(".cos."):]
	return cosVideoBucket.MatchString(bucket) && cosMainlandRegion.MatchString(region)
}

func validValidatorMPSStageTransferJob(job validatorCOSTransferJob) (int64, []string, bool) {
	now := time.Now().Unix()
	if job.ExpiresAt <= now || job.ExpiresAt > now+120 || job.MediaType != "" || job.MaxBytes <= 0 || job.MaxBytes > MediaToolVideoMaxBytes ||
		!validMPSStagingInputKey(job.ObjectKey) || !safeImageTransferSource(job.SourceURL) {
		return 0, nil, false
	}
	u, err := url.Parse(job.TargetURL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.EscapedPath() != "/"+job.ObjectKey ||
		!validMPSStageTargetHost(u.Host) {
		return 0, nil, false
	}
	expires, expErr := strconv.Atoi(u.Query().Get("X-Amz-Expires"))
	if expErr != nil || expires < 300 || expires > 1200 || u.Query().Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" ||
		u.Query().Get("X-Amz-Signature") == "" || !strings.Contains(";"+u.Query().Get("X-Amz-SignedHeaders")+";", ";x-cos-forbid-overwrite;") {
		return 0, nil, false
	}
	return job.MaxBytes, []string{"video/mp4", "video/quicktime", "application/octet-stream"}, true
}

type exactTransferBody struct {
	r          io.Reader
	expected   int64
	read       int64
	onComplete func()
}

func (b *exactTransferBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.read += int64(n)
	if b.read > b.expected {
		if b.onComplete != nil {
			b.onComplete()
		}
		return n, errors.New("transfer body overflow")
	}
	if b.read == b.expected && b.onComplete != nil {
		b.onComplete()
	}
	if err == io.EOF && b.read != b.expected {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

var validatorTransferLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

func validValidatorTransferSourceDNS(ctx context.Context, rawURL string) bool {
	return validValidatorTransferSourceDNSForAllowedHost(ctx, rawURL, "")
}

func validValidatorTransferSourceDNSForAllowedHost(ctx context.Context, rawURL, allowedHost string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if allowedRegion := ""; func() bool {
		_, reg, ok := extractCOSHostBucketRegion(allowedHost)
		if ok && cosGlobalRegion.MatchString(reg) {
			allowedRegion = reg
			return true
		}
		return false
	}() {
		if isRegionalCOSHostURL(rawURL, allowedRegion) {
			return validCloudSyncGlobalCOSDNS(ctx, rawURL, allowedRegion)
		}
	} else if strings.HasSuffix(host, ".cos.ap-guangzhou.myqcloud.com") || strings.HasSuffix(host, ".cos.ap-guangzhou.tencentcos.cn") {
		return true
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addresses, err := validatorTransferLookupIP(lookupCtx, host)
	if err != nil || len(addresses) == 0 || lookupCtx.Err() != nil {
		return false
	}
	publicOnly := common.SSRFProtection{}
	for _, address := range addresses {
		v4 := address.IP.To4()
		if !address.IP.IsGlobalUnicast() || !publicOnly.IsIPAccessAllowed(address.IP) ||
			(v4 != nil && (v4[0] == 0 || (v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127))) {
			return false
		}
	}
	return true
}

func handleValidatorCOSTransfer(w http.ResponseWriter, r *http.Request, keyring *DeliveryKeyring, allowedHost string) {
	if r.Method != http.MethodPost {
		writeValidatorTransferJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16385))
	if err != nil || len(raw) == 0 {
		writeValidatorTransferJSON(w, http.StatusBadRequest, map[string]any{"error": "body_required"})
		return
	}
	if len(raw) > 16384 {
		writeValidatorTransferJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "body_too_large"})
		return
	}
	isMPSStage := r.URL.Path == "/internal/mps-stage-transfer"
	isVideo := r.URL.Path == "/internal/cos-video-transfer" || isMPSStage
	domain := "cos-image-transfer-v1"
	if isMPSStage {
		domain = "mps-stage-transfer-v1"
	} else if isVideo {
		domain = "cos-video-transfer-v1"
	}
	keyID := r.Header.Get("X-Transfer-Key-Id")
	if keyID == "" {
		keyID = r.Header.Get("X-Validator-Key-Id")
	}
	key, ok := keyring.lookup(keyID)
	if !ok || !validValidatorTransferMAC(r, key, domain, raw) {
		writeValidatorTransferJSON(w, http.StatusForbidden, map[string]any{"error": "invalid_authorization"})
		return
	}
	var job validatorCOSTransferJob
	if common.Unmarshal(raw, &job) != nil {
		writeValidatorTransferJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_body"})
		return
	}
	var (
		maxBytes     int64
		allowedMimes []string
		valid        bool
	)
	if isMPSStage {
		maxBytes, allowedMimes, valid = validValidatorMPSStageTransferJob(job)
	} else {
		maxBytes, allowedMimes, valid = validValidatorCOSTransferJob(job, allowedHost, isVideo)
	}
	if !valid {
		writeValidatorTransferJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_transfer"})
		return
	}
	started := time.Now()
	transferTimeout := validatorImageTransferTimeout
	stallTimeout := validatorImageStallTimeout
	if isVideo {
		transferTimeout = mediaTransferStreamTimeout
		stallTimeout = validatorVideoStallTimeout
	}
	streamCtx, cancelStream := context.WithCancel(r.Context())
	defer cancelStream()
	client := &http.Client{
		Transport:     referenceValidatorTransport,
		Timeout:       transferTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	srcTransport := resolveValidatorSourceTransferTransport(allowedHost)
	srcClient := &http.Client{
		Transport:     srcTransport,
		Timeout:       transferTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	// Only route non-domestic sources through an explicit upstream proxy when
	// the target host is explicitly allowlisted via REFERENCE_VALIDATOR_PROXY_ALLOWED_HOSTS.
	// Arbitrary external hosts must stay on the IP-pinned direct dialer so a
	// remote proxy cannot reopen DNS-rebinding TOCTOU.
	if rawProxy := strings.TrimSpace(os.Getenv("REFERENCE_VALIDATOR_UPSTREAM_PROXY")); rawProxy != "" &&
		!isDomesticMediaSourceURL(job.SourceURL) &&
		isAllowedValidatorProxySourceURL(job.SourceURL) {
		if proxyURL, proxyErr := url.Parse(rawProxy); proxyErr == nil && proxyURL.Host != "" {
			srcClient = &http.Client{
				Transport: &http.Transport{
					Proxy: http.ProxyURL(proxyURL), DisableCompression: true, ForceAttemptHTTP2: true,
					DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
					TLSHandshakeTimeout:   10 * time.Second,
					ResponseHeaderTimeout: 15 * time.Second,
					IdleConnTimeout:       60 * time.Second,
					MaxIdleConns:          8,
				},
				Timeout:       transferTimeout,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
		}
	}
	sourceURL := job.SourceURL
	visited := make(map[string]bool)
	var srcResp *http.Response
	for redirects := 0; ; redirects++ {
		if !safeImageTransferSource(sourceURL) || visited[sourceURL] || redirects > 20 {
			writeValidatorTransferJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "source_redirect_invalid"})
			return
		}
		if !validValidatorTransferSourceDNSForAllowedHost(streamCtx, sourceURL, allowedHost) {
			writeValidatorTransferJSON(w, http.StatusBadGateway, map[string]any{"error": "source_fetch_failed"})
			return
		}
		visited[sourceURL] = true
		srcReq, reqErr := http.NewRequestWithContext(streamCtx, http.MethodGet, sourceURL, nil) // #nosec G704 -- source URL passed HMAC verification, safeImageTransferSource, and public DNS validation above.
		if reqErr != nil {
			writeValidatorTransferJSON(w, http.StatusBadGateway, map[string]any{"error": "source_fetch_failed"})
			return
		}
		if isVideo {
			if job.MediaType == "audio" {
				srcReq.Header.Set("Accept", "audio/*")
			} else {
				srcReq.Header.Set("Accept", "video/*")
			}
		} else {
			srcReq.Header.Set("Accept", "image/png, image/jpeg, image/webp, image/gif, image/svg+xml")
		}
		srcReq.Header.Set("Accept-Encoding", "identity")
		resp, doErr := srcClient.Do(srcReq) // #nosec G704 -- redirects and environment proxies are disabled on client.
		if doErr != nil {
			writeValidatorTransferJSON(w, http.StatusBadGateway, map[string]any{"error": "source_fetch_failed"})
			return
		}
		if (!isVideo || isMPSStage) && (resp.StatusCode == 301 || resp.StatusCode == 302 || resp.StatusCode == 303 || resp.StatusCode == 307 || resp.StatusCode == 308) {
			loc := resp.Header.Get("Location")
			_ = resp.Body.Close()
			base, baseErr := url.Parse(sourceURL)
			next, nextErr := url.Parse(loc)
			if loc == "" || baseErr != nil || nextErr != nil {
				writeValidatorTransferJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "source_redirect_invalid", "source_status": resp.StatusCode})
				return
			}
			sourceURL = base.ResolveReference(next).String()
			continue
		}
		srcResp = resp
		break
	}
	defer srcResp.Body.Close()
	size := srcResp.ContentLength
	mime := strings.ToLower(strings.TrimSpace(strings.Split(srcResp.Header.Get("Content-Type"), ";")[0]))
	encoding := strings.ToLower(strings.TrimSpace(srcResp.Header.Get("Content-Encoding")))
	mimeAllowed := false
	for _, m := range allowedMimes {
		if mime == m {
			mimeAllowed = true
			break
		}
	}
	if srcResp.StatusCode != http.StatusOK || (isVideo && size <= 0) || (!isVideo && size == 0) || size > maxBytes || !mimeAllowed || (encoding != "" && encoding != "identity") {
		writeValidatorTransferJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "source_invalid", "source_status": srcResp.StatusCode})
		return
	}
	if isVideo && mime == "application/octet-stream" {
		mime = "video/mp4"
	}
	sourceHeadersMS := time.Since(started).Milliseconds()
	stallReader := newStallTimeoutReader(srcResp.Body, stallTimeout, cancelStream)
	defer stallReader.Stop()
	var bodyReader io.Reader
	if size > 0 {
		bodyReader = &exactTransferBody{r: io.LimitReader(stallReader, size+1), expected: size, onComplete: stallReader.Stop}
	} else {
		bufLimit := min(maxBytes, MaxGeneratedImageBytes)
		data, readErr := io.ReadAll(io.LimitReader(stallReader, bufLimit+1))
		if readErr != nil || len(data) == 0 || int64(len(data)) > bufLimit {
			errCode := "cos_stream_failed"
			if stallReader.TimedOut() {
				errCode = "source_read_timeout"
			}
			writeValidatorTransferJSON(w, http.StatusBadGateway, map[string]any{"error": errCode})
			return
		}
		size = int64(len(data))
		bodyReader = bytes.NewReader(data)
	}
	putReq, err := http.NewRequestWithContext(streamCtx, http.MethodPut, job.TargetURL, bodyReader) // #nosec G704 -- target URL passed exact COS host, path, and AWS4 signature validation above.
	if err != nil {
		writeValidatorTransferJSON(w, http.StatusBadGateway, map[string]any{"error": "cos_stream_failed"})
		return
	}
	putReq.ContentLength = size
	putReq.Header.Set("Content-Type", mime)
	putReq.Header.Set("x-cos-forbid-overwrite", "true")
	putReq.Header.Set("x-cos-meta-expected-bytes", strconv.FormatInt(size, 10))
	putResp, err := client.Do(putReq) // #nosec G704 -- redirects and environment proxies are disabled on client.
	if err != nil {
		errCode := "cos_stream_failed"
		if stallReader.TimedOut() {
			errCode = "source_read_timeout"
		}
		writeValidatorTransferJSON(w, http.StatusBadGateway, map[string]any{"error": errCode})
		return
	}
	defer putResp.Body.Close()
	if putResp.StatusCode == http.StatusConflict {
		writeValidatorTransferJSON(w, http.StatusConflict, map[string]any{"error": "cos_object_exists", "storage_status": http.StatusConflict, "size": size})
		return
	}
	if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
		writeValidatorTransferJSON(w, http.StatusBadGateway, map[string]any{
			"error":              "cos_put_failed",
			"storage_status":     putResp.StatusCode,
			"storage_request_id": safeMediaStorageRequestID(putResp.Header.Get("X-Cos-Request-Id")),
		})
		return
	}
	writeValidatorTransferJSON(w, http.StatusOK, map[string]any{
		"size":              size,
		"content_type":      mime,
		"transfer_ms":       time.Since(started).Milliseconds(),
		"source_headers_ms": sourceHeadersMS,
	})
}

type validatorCOSInlineUploadJob struct {
	ObjectKey   string `json:"object_key"`
	TargetURL   string `json:"target_url"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	ContentMD5  string `json:"content_md5"`
	ExpiresAt   int64  `json:"expires_at"`
}

func handleValidatorCOSInlineUpload(w http.ResponseWriter, r *http.Request, keyring *DeliveryKeyring, allowedHost string) {
	if r.Method != http.MethodPost {
		writeValidatorTransferJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	encodedMeta := strings.TrimSpace(r.Header.Get("X-Transfer-Metadata"))
	if encodedMeta == "" || len(encodedMeta) > 22000 {
		writeValidatorTransferJSON(w, http.StatusForbidden, map[string]any{"error": "invalid_authorization"})
		return
	}
	rawMeta, err := base64.RawURLEncoding.DecodeString(encodedMeta)
	if err != nil || len(rawMeta) == 0 {
		writeValidatorTransferJSON(w, http.StatusForbidden, map[string]any{"error": "invalid_authorization"})
		return
	}
	isReceipt := r.URL.Path == "/internal/cos-receipt-upload"
	domain := "cos-image-upload-v1"
	if isReceipt {
		domain = "cos-receipt-upload-v1"
	}
	keyID := r.Header.Get("X-Transfer-Key-Id")
	if keyID == "" {
		keyID = r.Header.Get("X-Validator-Key-Id")
	}
	key, ok := keyring.lookup(keyID)
	if !ok || !validValidatorTransferMAC(r, key, domain, rawMeta) {
		writeValidatorTransferJSON(w, http.StatusForbidden, map[string]any{"error": "invalid_authorization"})
		return
	}
	var job validatorCOSInlineUploadJob
	if common.Unmarshal(rawMeta, &job) != nil {
		writeValidatorTransferJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_transfer"})
		return
	}
	now := time.Now().Unix()
	u, urlErr := url.Parse(job.TargetURL)
	if urlErr != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.EscapedPath() != "/"+job.ObjectKey ||
		!validValidatorTransferTargetHost(u.Host, allowedHost, true) ||
		job.ExpiresAt <= now || job.ExpiresAt > now+120 || job.Size <= 0 || job.Size > 5<<30 || job.ContentMD5 == "" ||
		r.ContentLength != job.Size {
		writeValidatorTransferJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_transfer"})
		return
	}
	const inlineUploadTimeout = 300 * time.Second
	// Extend the connection read deadline after authentication and metadata
	// validation so large streaming bodies (up to 64-70 MiB) are not aborted by
	// the validator server's short default ReadTimeout.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(inlineUploadTimeout))
	started := time.Now()
	client := &http.Client{
		Transport:     referenceValidatorTransport,
		Timeout:       inlineUploadTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	putReq, err := http.NewRequestWithContext(r.Context(), http.MethodPut, job.TargetURL, &exactTransferBody{r: io.LimitReader(r.Body, job.Size+1), expected: job.Size}) // #nosec G704 -- target URL passed exact COS host and path validation above.
	if err != nil {
		writeValidatorTransferJSON(w, http.StatusBadGateway, map[string]any{"error": "image_stream_failed"})
		return
	}
	putReq.ContentLength = job.Size
	putReq.Header.Set("Content-Type", job.ContentType)
	putReq.Header.Set("Content-MD5", job.ContentMD5)
	putReq.Header.Set("x-cos-forbid-overwrite", "true")
	putResp, err := client.Do(putReq) // #nosec G704 -- redirects and environment proxies are disabled on client.
	if err != nil {
		streamErr := "image_stream_failed"
		if isReceipt {
			streamErr = "receipt_stream_failed"
		}
		writeValidatorTransferJSON(w, http.StatusBadGateway, map[string]any{"error": streamErr})
		return
	}
	defer putResp.Body.Close()
	if putResp.StatusCode == http.StatusConflict {
		writeValidatorTransferJSON(w, http.StatusConflict, map[string]any{"error": "cos_object_exists", "storage_status": http.StatusConflict, "size": job.Size})
		return
	}
	if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
		writeValidatorTransferJSON(w, http.StatusBadGateway, map[string]any{
			"error":              "cos_put_failed",
			"storage_status":     putResp.StatusCode,
			"storage_request_id": safeMediaStorageRequestID(putResp.Header.Get("X-Cos-Request-Id")),
		})
		return
	}
	writeValidatorTransferJSON(w, http.StatusOK, map[string]any{
		"size":        job.Size,
		"transfer_ms": time.Since(started).Milliseconds(),
	})
}
