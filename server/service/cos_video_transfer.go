package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// TransferVideo sends capabilities only. Failures never fall back to moving a
// public video over the API server's shared outbound connection.
func (s *COSVideoStore) TransferVideo(ctx context.Context, job *model.VideoDelivery) (int64, error) {
	return s.transferMedia(ctx, job, false)
}

func (s *COSVideoStore) TransferAudio(ctx context.Context, job *model.VideoDelivery) (int64, error) {
	return s.transferMedia(ctx, job, true)
}

func (s *COSVideoStore) transferMedia(ctx context.Context, job *model.VideoDelivery, audio bool) (int64, error) {
	verify := verifiedCOSVideoSize
	limit := int64(MaxManagedVideoBytes)
	if audio {
		verify = verifiedCOSAudioSize
		limit = MaxManagedAudioBytes
	}

	meta, expected, err := s.headTransferMetadata(ctx, job.ObjectKey)
	if err == nil && expected > 0 {
		verified, verifyErr := verify(meta)
		if verifyErr == nil && verified == expected {
			return verified, nil
		}
		_ = s.Delete(ctx, job.ObjectKey)
		return 0, fmt.Errorf("COS stored transfer length invalid")
	}
	if err != nil && !errors.Is(err, errCOSVideoObjectMissing) {
		return 0, err
	}
	putTTL := mediaTransferVideoPutTTL
	if audio {
		putTTL = mediaTransferAudioPutTTL
	}
	target, err := s.presignTransferPutWithExpiry(ctx, job.ObjectKey, putTTL)
	if err != nil {
		return 0, err
	}
	delivery := getImageDelivery()
	overseasTarget, accelErr := s.presignOverseasTransferPutWithExpiry(ctx, delivery, job.ObjectKey, putTTL)
	if accelErr != nil {
		if ctx.Err() != nil {
			return 0, accelErr
		}
		common.SysLog(fmt.Sprintf("COS accelerate video target presign failed; continuing with regional target: %v", accelErr))
		overseasTarget = ""
	}
	control := map[string]any{
		"object_key": job.ObjectKey, "source_url": job.SourceURL, "target_url": target,
		"expires_at": time.Now().Unix() + 90, "max_bytes": limit,
	}
	if audio {
		control["media_type"] = "audio"
	}
	size, err := transferCOSMediaControlWithOverseasTarget(ctx, delivery, "/internal/cos-video-transfer", "cos-video-transfer-v1", control, overseasTarget)

	if err != nil {
		var control *videoTransferError
		if !errors.As(err, &control) || control.Code != "cos_object_exists" {
			return 0, err
		}
	}
	// The Worker receipt alone cannot publish a task. Verify with our own COS
	// credentials, including on a duplicate concurrent upload.
	meta, expected, headErr := s.headTransferMetadata(ctx, job.ObjectKey)
	if headErr != nil {
		return 0, fmt.Errorf("COS transfer verification failed")
	}
	verified, verifyErr := verify(meta)
	if verifyErr != nil || verified != size || (expected > 0 && expected != verified) || (err == nil && expected != verified) {
		_ = s.Delete(ctx, job.ObjectKey)
		return 0, fmt.Errorf("COS transfer object size mismatch")
	}
	return verified, nil
}

func verifiedCOSVideoSize(meta ObjectMeta) (int64, error) {
	if meta.SizeBytes <= 0 || meta.SizeBytes > MaxManagedVideoBytes || !validVideoContentType(meta.ContentType) {
		return 0, fmt.Errorf("COS transfer metadata invalid")
	}
	return meta.SizeBytes, nil
}

func (s *COSVideoStore) presignTransferPut(ctx context.Context, key string) (string, error) {
	return s.presignTransferPutWithExpiry(ctx, key, mediaTransferVideoPutTTL)
}

func (s *COSVideoStore) presignTransferPutWithExpiry(ctx context.Context, key string, expires time.Duration) (string, error) {
	kind, _, err := ParseObjectKey(key)
	if err != nil || kind != ObjectKindTransientVideo || s.presigner == nil {
		return "", fmt.Errorf("COS transfer signing unavailable")
	}
	return presignCOSPutWithExpiry(ctx, s.presigner, &s3.PutObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)}, expires)
}

func (s *COSVideoStore) presignOverseasTransferPutWithExpiry(ctx context.Context, d *ImageDelivery, key string, expires time.Duration) (string, error) {
	if s == nil || !cosOverseasPutAccelerateEnabled() || s.acceleratePutPresigner == nil || !hasDistinctOverseasTransferEndpoint(d) {
		return "", nil
	}
	kind, _, err := ParseObjectKey(key)
	if err != nil || kind != ObjectKindTransientVideo {
		return "", fmt.Errorf("COS transfer signing unavailable")
	}
	return presignCOSPutWithSigner(ctx, s.acceleratePutPresigner, &s3.PutObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)}, expires)
}

func (s *COSVideoStore) presignCOSPut(ctx context.Context, input *s3.PutObjectInput) (string, error) {
	return presignCOSPut(ctx, s.presigner, input)
}

func presignCOSPut(ctx context.Context, presigner cosVideoPresigner, input *s3.PutObjectInput) (string, error) {
	return presignCOSPutWithExpiry(ctx, presigner, input, mediaTransferAudioPutTTL)
}

func presignCOSPutWithExpiry(ctx context.Context, presigner cosVideoPresigner, input *s3.PutObjectInput, expires time.Duration) (string, error) {
	signer, ok := presigner.(r2S3PresignAPI)
	if !ok {
		return "", fmt.Errorf("COS transfer signing unavailable")
	}
	return presignCOSPutWithSigner(ctx, signer, input, expires)
}

func presignCOSPutWithSigner(ctx context.Context, signer r2S3PresignAPI, input *s3.PutObjectInput, expires time.Duration) (string, error) {
	if signer == nil {
		return "", fmt.Errorf("COS transfer signing unavailable")
	}
	if expires <= 0 {
		expires = 10 * time.Minute
	}
	request, err := signer.PresignPutObject(ctx, input, func(o *s3.PresignOptions) {
		o.Expires = expires
		o.ClientOptions = append(o.ClientOptions, func(options *s3.Options) {
			options.APIOptions = append(options.APIOptions, func(stack *middleware.Stack) error {
				return stack.Build.Add(middleware.BuildMiddlewareFunc("COSForbidOverwrite", func(ctx context.Context, input middleware.BuildInput, next middleware.BuildHandler) (middleware.BuildOutput, middleware.Metadata, error) {
					input.Request.(*smithyhttp.Request).Header.Set("x-cos-forbid-overwrite", "true")
					return next.HandleBuild(ctx, input)
				}), middleware.After)
			})
		})
	})
	if err != nil {
		return "", &objectStoreError{message: "COS transfer signing failed", cause: err}
	}
	forbidSigned := false
	for name, values := range request.SignedHeader {
		if strings.EqualFold(name, "x-cos-forbid-overwrite") && len(values) == 1 && values[0] == "true" {
			forbidSigned = true
		}
	}
	signed, parseErr := url.Parse(request.URL)
	if parseErr != nil || signed.Query().Get("X-Amz-Signature") == "" ||
		!strings.Contains(";"+signed.Query().Get("X-Amz-SignedHeaders")+";", ";x-cos-forbid-overwrite;") ||
		!forbidSigned {
		return "", fmt.Errorf("COS transfer signature missing")
	}
	return request.URL, nil
}

// COS preserves x-cos-meta headers; AWS's standard metadata deserializer only
// understands x-amz-meta. Read the COS field from the raw HEAD response as well.
func (s *COSVideoStore) headTransferMetadata(ctx context.Context, key string) (ObjectMeta, int64, error) {
	out, err := s.api.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		if isObjectNotFound(err) {
			return ObjectMeta{}, 0, errCOSVideoObjectMissing
		}
		return ObjectMeta{}, 0, classifyObjectStoreError(err)
	}
	raw := out.Metadata["expected-bytes"]
	if response, ok := awsmiddleware.GetRawResponse(out.ResultMetadata).(*smithyhttp.Response); ok && raw == "" {
		raw = response.Header.Get("x-cos-meta-expected-bytes")
	}
	expected, _ := strconv.ParseInt(raw, 10, 64)
	return ObjectMeta{SizeBytes: aws.ToInt64(out.ContentLength), ContentType: aws.ToString(out.ContentType)}, expected, nil
}
