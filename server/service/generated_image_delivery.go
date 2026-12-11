package service

import (
	"context"
	"crypto/md5" // #nosec G501 -- verifies single-part S3/COS HeadObject ETag against local bytes; receipts bind SHA-256.
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/tidwall/sjson"
)

// GeneratedImageObject is a verified, immutable result. Receipts contain these
// small locators rather than another Base64 copy of every output image.
type GeneratedImageObject struct {
	Key         string `json:"key"`
	SizeBytes   int64  `json:"bytes"`
	ContentType string `json:"mime"`
	SHA256Hex   string `json:"sha256"`
}

// Roll out only after both the Worker and validator understand the protocol.
// Once selected, failures must not silently move media back through the API.
func COSImageTransferEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("COS_IMAGE_TRANSFER_ENABLED")), "true") && ImageDeliveryMode() == ImageDeliveryModeCOSRedirect
}

// ManagedMediaImageStorageReady is a local configuration check before a paid
// create. It never downloads media or probes a provider.
func ManagedMediaImageStorageReady() bool {
	if !COSImageTransferEnabled() {
		return false
	}
	_, _, err := generatedImageStore()
	return err == nil
}

func generatedImageStore() (*COSObjectStore, string, error) {
	endpoint := strings.TrimSpace(os.Getenv("REFERENCE_VALIDATOR_URL"))
	if cosObjectStore == nil || endpoint == "" || getImageDelivery().keyring == nil {
		return nil, "", errors.New("generated image transfer is not configured")
	}
	return cosObjectStore, endpoint, nil
}

func generatedImageKey(identity string) (string, error) {
	if identity != "" {
		sum := sha256.Sum256([]byte("generated-image-v1:" + identity))
		return BuildCOSObjectKey(ObjectKindTransientImage, sum[:16])
	}
	id, err := newObjectID()
	if err != nil {
		return "", err
	}
	return BuildCOSObjectKey(ObjectKindTransientImage, id)
}

// A repeat uses the same immutable object, including a PUT whose receipt was
// lost. Only confirmed absence permits another transfer of the original URL.
func storeGeneratedImageURL(ctx context.Context, source, identity string) (GeneratedImageObject, error) {
	key, err := generatedImageKey(identity)
	if err != nil {
		return GeneratedImageObject{}, err
	}
	object, existed, err := storeGeneratedImageURLAtKeyWithState(ctx, source, key)
	if existed && identity != "" && (errors.Is(err, errVideoReferenceUploadFormat) || errors.Is(err, errVideoReferenceUploadMismatch)) {
		return storeGeneratedImageURL(ctx, source, "")
	}
	return object, err
}

// The caller owns the deadline. Persistent jobs always reuse this exact private
// key, including lost acknowledgements; this function never chooses a new key.
func storeGeneratedImageURLAtKey(ctx context.Context, source, key string) (GeneratedImageObject, error) {
	object, _, err := storeGeneratedImageURLAtKeyWithState(ctx, source, key)
	return object, err
}

func storeGeneratedImageURLAtKeyWithState(ctx context.Context, source, key string) (GeneratedImageObject, bool, error) {
	store, validator, err := generatedImageStore()
	if err != nil {
		return GeneratedImageObject{}, false, generatedTransferFailure("configure", err)
	}
	if err = store.retain(ctx, key, ImageReceiptRetention+time.Hour); err != nil {
		return GeneratedImageObject{}, false, generatedTransferFailure("retention", err)
	}
	meta, headErr := store.Head(ctx, key)
	existed := headErr == nil
	if headErr != nil && !isObjectNotFound(headErr) {
		return GeneratedImageObject{}, false, generatedTransferFailure("object_head", headErr)
	}
	if headErr != nil {
		target, signErr := presignCOSPut(ctx, store.getPresigner, &s3.PutObjectInput{Bucket: aws.String(store.bucket), Key: aws.String(key)})
		if signErr != nil {
			return GeneratedImageObject{}, false, generatedTransferFailure("target_sign", signErr)
		}
		d := getImageDelivery()
		overseasTarget, accelErr := store.presignOverseasTransferPut(ctx, d, key)
		if accelErr != nil {
			if ctx.Err() != nil {
				return GeneratedImageObject{}, false, generatedTransferFailure("target_sign", accelErr)
			}
			common.SysLog(fmt.Sprintf("COS accelerate image target presign failed; continuing with regional target: %v", accelErr))
			overseasTarget = ""
		}
		size, transferErr := transferCOSMediaControlWithOverseasTarget(ctx, d, "/internal/cos-image-transfer", "cos-image-transfer-v1", map[string]any{
			"object_key": key, "source_url": strings.TrimSpace(source), "target_url": target,
			"expires_at": time.Now().Unix() + 90,
		}, overseasTarget)
		// An ambiguous transport response may follow a committed PUT. The
		// independent HEAD and full validator read establish the actual result.
		meta, headErr = store.Head(ctx, key)
		if headErr != nil {
			if transferErr != nil {
				return GeneratedImageObject{}, false, generatedTransferFailure("cf_transfer", transferErr)
			}
			return GeneratedImageObject{}, false, generatedTransferFailure("verify_head", headErr)
		}
		var invalidReceipt *videoTransferError
		if errors.As(transferErr, &invalidReceipt) && invalidReceipt.Code == "worker_receipt_invalid" {
			return GeneratedImageObject{}, false, generatedTransferFailure("verify_receipt", transferErr)
		}
		if transferErr == nil && meta.SizeBytes != size {
			return GeneratedImageObject{}, false, generatedTransferFailure("verify_size", errors.New("generated image transfer size mismatch"))
		}
	}
	object, err := verifyGeneratedImageObject(ctx, store, validator, key, meta, "")
	if err != nil {
		err = generatedTransferFailure("verify_image", err)
	}
	return object, existed, err
}

func generatedTransferFailure(stage string, err error) error {
	failure := &ReferenceStorageError{Stage: stage, Backend: "cos", Code: storageDiagnosticCode(err), cause: err}
	var validation *ReferenceStorageError
	if errors.As(err, &validation) {
		failure.Code, failure.Status = validation.Code, validation.Status
	}
	return failure
}

func verifyGeneratedImageObject(ctx context.Context, store *COSObjectStore, validator, key string, meta ObjectMeta, expectedDigest string) (GeneratedImageObject, error) {
	if meta.SizeBytes <= 0 || meta.SizeBytes > MaxGeneratedImageBytes {
		return GeneratedImageObject{}, errors.New("generated image size invalid")
	}
	verified, err := InspectManagedImage(ctx, store, key, meta.SizeBytes, normalizeDeliveryContentType(meta.ContentType), expectedDigest, validator)
	if err != nil {
		return GeneratedImageObject{}, err
	}
	// Streaming has no short runtime budget. Start the advertised read lifetime
	// from successful validation, rather than from a potentially long PUT.
	if err := store.retain(ctx, key, getImageDelivery().proxyTTL+time.Hour); err != nil {
		return GeneratedImageObject{}, err
	}
	return GeneratedImageObject{Key: key, SizeBytes: verified.SizeBytes, ContentType: verified.ContentType, SHA256Hex: verified.SHA256Hex}, nil
}

// Providers that only emit Base64 still reach the API once. Reuse the existing
// body upload bridge and remote readback instead of API PUT followed by GET.
func storeGeneratedImageBytes(ctx context.Context, body []byte, mime, identity string, kind ObjectKind) (GeneratedImageObject, error) {
	store, validator, err := generatedImageStore()
	if err != nil {
		return GeneratedImageObject{}, err
	}
	actual, err := imagefetch.Validate(body)
	if err != nil || actual != normalizeDeliveryContentType(mime) || int64(len(body)) > MaxGeneratedImageBytes {
		return GeneratedImageObject{}, errors.New("generated image is invalid")
	}
	key, err := generatedImageKey(identity)
	if err != nil {
		return GeneratedImageObject{}, err
	}
	if kind != ObjectKindTransientImage && kind != ObjectKindTransientImageJob {
		return GeneratedImageObject{}, errors.New("generated image kind invalid")
	}
	_, id, _ := ParseObjectKey(key)
	key, err = BuildCOSObjectKey(kind, id)
	if err != nil {
		return GeneratedImageObject{}, err
	}
	if err = store.retain(ctx, key, ImageReceiptRetention+time.Hour); err != nil {
		return GeneratedImageObject{}, err
	}
	sum := sha256.Sum256(body)
	meta, headErr := store.Head(ctx, key)
	if headErr != nil && !isObjectNotFound(headErr) {
		return GeneratedImageObject{}, headErr
	}
	if headErr != nil {
		if err = store.putReferenceImage(ctx, key, body, actual); err != nil {
			return GeneratedImageObject{}, err
		}
		meta, err = store.Head(ctx, key)
		if err != nil {
			return GeneratedImageObject{}, err
		}
	}
	if meta.SizeBytes != int64(len(body)) {
		return GeneratedImageObject{}, errors.New("generated image stored size mismatch")
	}
	return verifyGeneratedImageObject(ctx, store, validator, key, meta, hex.EncodeToString(sum[:]))
}

var errGeneratedImageStoredIntegrity = errors.New("generated image stored integrity mismatch")

func storeGeneratedAnyImageBytes(ctx context.Context, body []byte, mime, identity string, kind ObjectKind) (GeneratedImageObject, error) {
	normalized := normalizeDeliveryContentType(mime)
	if normalized == "image/gif" || normalized == "image/svg+xml" {
		return storeGeneratedGIFOrSVGBytes(ctx, body, normalized, identity, kind)
	}
	return storeGeneratedImageBytes(ctx, body, normalized, identity, kind)
}

func storeGeneratedGIFOrSVGBytes(ctx context.Context, body []byte, mime, identity string, kind ObjectKind) (GeneratedImageObject, error) {
	store := cosObjectStore
	d := getImageDelivery()
	if store == nil || d == nil || d.keyring == nil {
		return GeneratedImageObject{}, errors.New("generated image transfer is not configured")
	}
	actual, err := imagefetch.ValidateGIFOrSVG(body)
	if err != nil || actual != normalizeDeliveryContentType(mime) || int64(len(body)) > MaxGeneratedImageBytes {
		return GeneratedImageObject{}, errors.New("generated image is invalid")
	}
	key, err := generatedImageKey(identity)
	if err != nil {
		return GeneratedImageObject{}, err
	}
	if kind != ObjectKindTransientImage && kind != ObjectKindTransientImageJob {
		return GeneratedImageObject{}, errors.New("generated image kind invalid")
	}
	_, id, _ := ParseObjectKey(key)
	key, err = BuildCOSObjectKey(kind, id)
	if err != nil {
		return GeneratedImageObject{}, err
	}
	if err = store.retain(ctx, key, ImageReceiptRetention+time.Hour); err != nil {
		return GeneratedImageObject{}, err
	}
	sum := sha256.Sum256(body)
	md5Sum := md5.Sum(body) // #nosec G401 -- compares COS HeadObject ETag only; receipts bind SHA-256.
	expectedETag := hex.EncodeToString(md5Sum[:])
	meta, headErr := store.Head(ctx, key)
	if headErr != nil && !isObjectNotFound(headErr) {
		return GeneratedImageObject{}, headErr
	}
	if headErr == nil {
		actualETag := strings.Trim(strings.TrimSpace(meta.ETag), "\"")
		if meta.SizeBytes != int64(len(body)) || normalizeDeliveryContentType(meta.ContentType) != actual || !strings.EqualFold(actualETag, expectedETag) {
			if identity != "" {
				return storeGeneratedGIFOrSVGBytes(ctx, body, mime, "", kind)
			}
			return GeneratedImageObject{}, fmt.Errorf("%w: generated image stored digest mismatch", errGeneratedImageStoredIntegrity)
		}
	} else {
		if err = store.putReferenceImage(ctx, key, body, actual); err != nil {
			return GeneratedImageObject{}, err
		}
		meta, err = store.Head(ctx, key)
		if err != nil {
			return GeneratedImageObject{}, err
		}
		if meta.SizeBytes != int64(len(body)) || normalizeDeliveryContentType(meta.ContentType) != actual {
			return GeneratedImageObject{}, fmt.Errorf("%w: generated image stored metadata mismatch", errGeneratedImageStoredIntegrity)
		}
		actualETag := strings.Trim(strings.TrimSpace(meta.ETag), "\"")
		if !strings.EqualFold(actualETag, expectedETag) {
			return GeneratedImageObject{}, fmt.Errorf("%w: generated image stored digest mismatch", errGeneratedImageStoredIntegrity)
		}
	}
	if err := store.retain(ctx, key, d.proxyTTL+time.Hour); err != nil {
		return GeneratedImageObject{}, err
	}
	return GeneratedImageObject{Key: key, SizeBytes: meta.SizeBytes, ContentType: actual, SHA256Hex: hex.EncodeToString(sum[:])}, nil
}

func (object GeneratedImageObject) token(d *ImageDelivery, namespace string) (string, error) {
	claims := referenceValidationRequest{Kind: generatedImageValidationKind, Key: object.Key, Bytes: object.SizeBytes, Mime: object.ContentType, SHA256: object.SHA256Hex}
	if d == nil || d.keyring == nil || !validGeneratedImageClaims(claims) || object.SHA256Hex == "" {
		return "", errors.New("stored generated image invalid")
	}
	kind, id, _ := ParseObjectKey(object.Key)
	digest, _ := hex.DecodeString(object.SHA256Hex)
	return EncodeProxyV2Token(d.keyring, ProxyV2Claims{Namespace: namespace, Kind: kind, ObjectID: id,
		Expiry: d.now().Add(d.proxyTTL), DigestPrefix: digest[:8], COS: true})
}

func ValidImagePublicBaseSchemeAndHost(base *url.URL) bool {
	if base == nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return false
	}
	if base.Scheme == "https" {
		return true
	}
	return base.Scheme == "http" && IsAllowedDedicatedHTTPHost(base.Hostname())
}

func (object GeneratedImageObject) publicURL() (string, error) {
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/"))
	if err != nil || !ValidImagePublicBaseSchemeAndHost(base) {
		return "", errors.New("generated image public endpoint unavailable")
	}
	token, err := object.token(getImageDelivery(), deliveryNamespaceOpenAIImage)
	if err != nil {
		return "", err
	}
	return base.String() + "/v1/images/proxy?t=" + url.QueryEscape(token), nil
}

// Explicit Base64 response contracts still require a body. URL reads never
// call this compatibility path and never re-upload or re-encode the image.
func (object GeneratedImageObject) readBytes(ctx context.Context) ([]byte, error) {
	if _, err := object.token(getImageDelivery(), deliveryNamespaceOpenAIImage); err != nil {
		return nil, err
	}
	reader, meta, err := GetArtifactObjectStore().Get(ctx, object.Key)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	body, err := io.ReadAll(io.LimitReader(reader, object.SizeBytes+1))
	if err != nil || int64(len(body)) != object.SizeBytes || meta.SizeBytes != object.SizeBytes {
		return nil, errors.New("stored generated image read failed")
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != object.SHA256Hex {
		return nil, errors.New("stored generated image digest mismatch")
	}
	return body, nil
}

func recordGeneratedImageTransfer(object GeneratedImageObject) {
	common.SysLog(fmt.Sprintf("generated_image_transfer backend=cf_cos bytes=%d api_media_readback_bytes=0", object.SizeBytes))
}

func readGeneratedImageReceipt(ctx context.Context, saved durableImageResult, count int, format string) ([]byte, error) {
	if count == 0 || count != len(saved.Objects) || len(saved.Images) != 0 {
		return nil, errors.New("stored generated image response invalid")
	}
	body := saved.Response
	for index, object := range saved.Objects {
		var value, field string
		if format == "b64_json" {
			data, err := object.readBytes(ctx)
			if err != nil {
				return nil, err
			}
			value, field = base64.StdEncoding.EncodeToString(data), "b64_json"
		} else {
			if cosObjectStore == nil {
				return nil, errors.New("generated image storage unavailable")
			}
			meta, err := cosObjectStore.Head(ctx, object.Key)
			if err != nil || meta.SizeBytes != object.SizeBytes || normalizeDeliveryContentType(meta.ContentType) != object.ContentType {
				return nil, errors.New("stored generated image unavailable")
			}
			value, err = object.publicURL()
			if err != nil {
				return nil, err
			}
			field = "url"
		}
		var err error
		body, err = sjson.SetBytes(body, fmt.Sprintf("data.%d.%s", index, field), value)
		if err != nil {
			return nil, err
		}
	}
	return body, nil
}
