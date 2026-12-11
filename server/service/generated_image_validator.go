package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
)

const generatedImageValidationKind = "generated_image"

// MaxGeneratedImageBytes follows COS PutObject's single-request capacity.
const MaxGeneratedImageBytes int64 = 5 << 30

// MaxGeneratedImagePixels aliases the shared 8K pixel ceiling in constant.
const MaxGeneratedImagePixels int64 = constant.MaxGeneratedImagePixels
const generatedImageValidationMaxBytes = MaxGeneratedImageBytes
const generatedImageCapabilityTTL = 900 * time.Second

// GeneratedImageValidation describes the complete object decoded by the remote
// validator, authenticated and bound to this inspection's signed request.
type GeneratedImageValidation struct {
	SizeBytes   int64
	ContentType string
	SHA256Hex   string
}

// InspectManagedImage validates an immutable, private COS image without reading
// its media bytes in the API process. The caller must publish only this exact
// object after success; remote failure never falls back to an API download.
// expectedSHA may be empty when an object was copied without reading its bytes.
func InspectManagedImage(ctx context.Context, store *COSObjectStore, key string, size int64, mime, expectedSHA, endpoint string) (GeneratedImageValidation, error) {
	var empty GeneratedImageValidation
	delivery := getImageDelivery()
	u, err := url.Parse(endpoint)
	job := referenceValidationRequest{Key: key, Kind: generatedImageValidationKind, Bytes: size, Mime: mime, SHA256: expectedSHA}
	if store == nil || store.R2ObjectStore == nil || delivery == nil || delivery.keyring == nil ||
		err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" ||
		!validGeneratedImageClaims(job) {
		return empty, validatorFailure("validator_config", "invalid_config", 0, nil)
	}
	job.URL, err = store.signedObjectURL(ctx, key, generatedImageCapabilityTTL, "")
	if err != nil {
		return empty, validatorFailure("source_sign", storageDiagnosticCode(err), 0, err)
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return empty, validatorFailure("validator_request", "nonce_unavailable", 0, err)
	}
	job.Nonce = hex.EncodeToString(nonce[:])
	job.ExpiresAt = time.Now().Add(generatedImageCapabilityTTL).Unix()
	body, err := common.Marshal(job)
	if err != nil {
		return empty, validatorFailure("validator_request", "encode_invalid", 0, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body)) // #nosec G704 -- endpoint is operator-owned and validated above; never client-provided.
	if err != nil {
		return empty, validatorFailure("validator_request", "request_invalid", 0, err)
	}
	keys := delivery.keyring
	id := keys.currentID
	keyMaterial := referenceValidationMAC(keys.keys[id], referenceValidatorKeyDomain, nil)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Validator-Key-Id", id)
	req.Header.Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(keyMaterial, referenceValidatorRequestDomain, body)))
	return callGeneratedImageValidator(req, keyMaterial, body)
}

func callGeneratedImageValidator(req *http.Request, key, body []byte) (GeneratedImageValidation, error) {
	receipt, err := callReferenceValidatorReceipt(req, key, body)
	if err != nil {
		return GeneratedImageValidation{}, err
	}
	var job referenceValidationRequest
	if common.Unmarshal(body, &job) != nil || !validGeneratedImageClaims(job) ||
		receipt.Bytes != job.Bytes || receipt.Mime != job.Mime || !validGeneratedImageDigest(receipt.SHA256) ||
		(job.SHA256 != "" && receipt.SHA256 != job.SHA256) {
		return GeneratedImageValidation{}, validatorFailure("validator_receipt", "result_invalid", http.StatusOK, nil)
	}
	return GeneratedImageValidation{SizeBytes: receipt.Bytes, ContentType: receipt.Mime, SHA256Hex: receipt.SHA256}, nil
}

func validGeneratedImageDigest(value string) bool {
	digest, err := hex.DecodeString(value)
	return err == nil && len(digest) == sha256.Size && value == hex.EncodeToString(digest)
}

func validGeneratedImageClaims(job referenceValidationRequest) bool {
	kind, id, err := ParseObjectKey(job.Key)
	canonicalKey, _ := BuildCOSObjectKey(kind, id)
	// This is an authenticated internal operation, not a customer upload. Do not
	// invent a user/token identity; HMAC, nonce and a one-object capability bind it.
	if job.Kind != generatedImageValidationKind || job.UserID != 0 || job.TokenID != 0 ||
		err != nil || (kind != ObjectKindTransientImage && kind != ObjectKindTransientImageJob) || job.Key != canonicalKey ||
		job.Bytes < 1 || job.Bytes > generatedImageValidationMaxBytes ||
		(job.SHA256 != "" && !validGeneratedImageDigest(job.SHA256)) {
		return false
	}
	switch job.Mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/svg+xml":
		return true
	default:
		return false
	}
}

func validGeneratedImageValidationRequest(job referenceValidationRequest, allowedHost string) bool {
	u, err := url.Parse(job.URL)
	nonce, nonceErr := hex.DecodeString(job.Nonce)
	now := time.Now().Unix()
	return validGeneratedImageClaims(job) && err == nil && u.Scheme == "https" && u.Host == allowedHost &&
		u.User == nil && u.Fragment == "" && u.EscapedPath() == "/"+job.Key && nonceErr == nil && len(nonce) == 16 &&
		job.ExpiresAt > now && job.ExpiresAt <= now+int64(generatedImageCapabilityTTL/time.Second) &&
		u.Query().Get("X-Amz-Signature") != "" && validGeneratedImageSourceTTL(u.Query().Get("X-Amz-Expires"), job.ExpiresAt-now)
}

// Keep accepting the previously issued 120s capabilities while new generated
// image requests use a 900s start capability. Audio/video references keep
// their original 120s URL and request-expiry contract.
func validGeneratedImageSourceTTL(raw string, remaining int64) bool {
	ttl, err := strconv.ParseInt(raw, 10, 64)
	return err == nil && raw == strconv.FormatInt(ttl, 10) && (ttl == 120 || ttl == 900) && remaining <= ttl
}

func inspectGeneratedImageSource(ctx context.Context, source *referenceCapabilitySource, job referenceValidationRequest) (GeneratedImageValidation, error) {
	var empty GeneratedImageValidation
	source.pinImageETag = true
	open := func() (io.ReadCloser, error) {
		body, _, err := source.Get(ctx, job.Key)
		if err != nil {
			return nil, err
		}
		return &limitedGeneratedImageBody{Reader: io.LimitReader(body, job.Bytes+1), Closer: body}, nil
	}
	var (
		result imagefetch.StreamValidation
		err    error
	)
	switch job.Mime {
	case "image/gif", "image/svg+xml":
		result, err = imagefetch.ValidateGIFOrSVGStream(open, MaxGeneratedImagePixels)
	default:
		result, err = imagefetch.ValidateStreamWithFormats(open, MaxGeneratedImagePixels, imagefetch.StandardImageMime)
	}
	if source.failure != nil {
		return empty, source.failure
	}
	if result.SizeBytes > 0 && result.SizeBytes != job.Bytes {
		return empty, errVideoReferenceUploadMismatch
	}
	if err != nil {
		return empty, errVideoReferenceUploadFormat
	}
	if result.SizeBytes != job.Bytes || result.ContentType != job.Mime || (job.SHA256 != "" && job.SHA256 != result.SHA256Hex) {
		return empty, errVideoReferenceUploadMismatch
	}
	return GeneratedImageValidation{SizeBytes: result.SizeBytes, ContentType: result.ContentType, SHA256Hex: result.SHA256Hex}, nil
}

type limitedGeneratedImageBody struct {
	io.Reader
	io.Closer
}
