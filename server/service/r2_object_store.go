package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

type r2S3API interface {
	PutObject(ctx context.Context, params *s3.PutObjectInput, optFns ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	GetObject(ctx context.Context, params *s3.GetObjectInput, optFns ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	DeleteObject(ctx context.Context, params *s3.DeleteObjectInput, optFns ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
	HeadObject(ctx context.Context, params *s3.HeadObjectInput, optFns ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	CopyObject(ctx context.Context, params *s3.CopyObjectInput, optFns ...func(*s3.Options)) (*s3.CopyObjectOutput, error)
}

type r2S3PresignAPI interface {
	PresignPutObject(ctx context.Context, params *s3.PutObjectInput, optFns ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error)
}

type R2ObjectStore struct {
	api             r2S3API
	presigner       r2S3PresignAPI
	bucket          string
	deliveryBaseURL string
	keyring         *DeliveryKeyring
	workerTTL       time.Duration
}

// artifactFileObjectCeiling covers every durable artifact file: PPTX output,
// uploaded documents and user video works. The largest member owns it, and callers
// that assert on it share this owner instead of copying the constant.
func artifactFileObjectCeiling() int64 {
	if MaxPresentationPPTXOutputBytes > MaxUserVideoUploadBytes {
		return MaxPresentationPPTXOutputBytes
	}
	return MaxUserVideoUploadBytes
}

func objectPutMaxBytes(key string) int64 {
	kind, _, err := ParseObjectKey(key)
	if err != nil {
		return MaxArtifactUploadFileSize
	}
	if kind == ObjectKindImageReceipt {
		return MaxImageReceiptBytes
	}
	if kind == ObjectKindTransientImage {
		return VideoReferenceImageMaxBytes
	}
	if kind == ObjectKindTransientVideo {
		// Generated results (up to 2 GiB) and video-tool inputs (up to 1 GiB) share
		// the transient-video namespace; ordinary reference admission keeps its
		// separate 200 MiB cap before storage.
		return max(int64(MaxManagedVideoBytes), MediaToolVideoMaxBytes)
	}
	if kind == ObjectKindArtifactFile {
		return artifactFileObjectCeiling()
	}
	if kind == ObjectKindEcosystemPackage {
		return EcosystemMaxShowArchiveBytes
	}
	return MaxArtifactUploadFileSize
}

// r2VideoSpoolSem bounds concurrent temp-file spools for non-seekable transient
// video uploads (e.g. overseas reference bridge <= 200 MiB) so /tmp cannot fill.
var r2VideoSpoolSem = make(chan struct{}, 4)

func newObjectStoreHTTPClient() *http.Client {
	return &http.Client{
		// Streaming 1-2 GiB object reads/writes rely on per-call context deadlines
		// and transport-level dial/TLS/header timeouts rather than a whole-request cap.
		Timeout: 0,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       90 * time.Second,
			ForceAttemptHTTP2:     true,
		},
	}
}

func NewR2ObjectStore(ctx context.Context, settings ObjectStorageSettings) (*R2ObjectStore, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(settings.Bucket) == "" || strings.TrimSpace(settings.AccountID) == "" {
		return nil, fmt.Errorf("r2 object store is missing required configuration")
	}
	endpoint, err := canonicalizeR2Endpoint(settings.AccountID, settings.Endpoint)
	if err != nil {
		return nil, err
	}
	settings.Endpoint = endpoint
	if settings.AccessKeyID == "" || settings.SecretAccessKey == "" {
		return nil, fmt.Errorf("r2 object store is missing required configuration")
	}
	httpClient := newObjectStoreHTTPClient()
	awsCfg, err := config.LoadDefaultConfig(ctx,
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(settings.AccessKeyID, settings.SecretAccessKey, "")),
		config.WithRegion("auto"),
		config.WithHTTPClient(httpClient),
	)
	if err != nil {
		return nil, redactObjectStoreError(err, settings.AccessKeyID, settings.SecretAccessKey)
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(settings.Endpoint)
		o.AuthSchemePreference = []string{"sigv4"}
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return NewR2ObjectStoreWithClients(client, s3.NewPresignClient(client), settings), nil
}

func NewR2ObjectStoreWithAPI(api r2S3API, settings ObjectStorageSettings) *R2ObjectStore {
	return NewR2ObjectStoreWithClients(api, nil, settings)
}

func NewR2ObjectStoreWithClients(api r2S3API, presigner r2S3PresignAPI, settings ObjectStorageSettings) *R2ObjectStore {
	ttl := settings.WorkerTokenTTL
	if ttl <= 0 {
		ttl = time.Duration(defaultWorkerTokenTTLSeconds) * time.Second
	}
	return &R2ObjectStore{
		api:             api,
		presigner:       presigner,
		bucket:          settings.Bucket,
		deliveryBaseURL: strings.TrimRight(settings.DeliveryBaseURL, "/"),
		keyring:         settings.Keyring,
		workerTTL:       ttl,
	}
}

func (s *R2ObjectStore) hasLiveS3Client() bool {
	if s == nil {
		return false
	}
	_, ok := s.api.(*s3.Client)
	return ok
}

func (s *R2ObjectStore) PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error) {
	result, err := s.PresignConstrainedPut(ctx, key, ttl, "", 0)
	if err != nil {
		return "", err
	}
	return result.URL, nil
}

type ConstrainedPresignedPut struct {
	URL             string
	Method          string
	RequiredHeaders map[string]string
}

// PresignConstrainedPut signs a single-object PUT. Content-Length is included
// when sizeBytes > 0 so the client cannot send a larger body under this URL.
// R2 PutObject does not implement SHA-256 FULL_OBJECT checksums; callers that
// need immutable bytes after publish must copy to a new key.
func (s *R2ObjectStore) PresignConstrainedPut(ctx context.Context, key string, ttl time.Duration, contentType string, sizeBytes int64) (ConstrainedPresignedPut, error) {
	if s == nil || s.api == nil || s.presigner == nil {
		return ConstrainedPresignedPut{}, errors.New("r2 presigned upload is not configured")
	}
	if _, _, err := ParseObjectKey(key); err != nil {
		return ConstrainedPresignedPut{}, err
	}
	if err := ctx.Err(); err != nil {
		return ConstrainedPresignedPut{}, err
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	if sizeBytes > objectPutMaxBytes(key) {
		return ConstrainedPresignedPut{}, fmt.Errorf("object exceeds size limit")
	}
	input := &s3.PutObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	}
	headers := map[string]string{}
	if contentType != "" {
		input.ContentType = aws.String(contentType)
		headers["Content-Type"] = contentType
	}
	if sizeBytes > 0 {
		input.ContentLength = aws.Int64(sizeBytes)
		headers["Content-Length"] = strconv.FormatInt(sizeBytes, 10)
	}
	request, err := s.presigner.PresignPutObject(ctx, input, func(options *s3.PresignOptions) {
		options.Expires = ttl
	})
	if err != nil {
		return ConstrainedPresignedPut{}, classifyObjectStoreError(err)
	}
	if request == nil || strings.TrimSpace(request.URL) == "" {
		return ConstrainedPresignedPut{}, errors.New("r2 presigned upload returned an empty url")
	}
	method := strings.TrimSpace(request.Method)
	if method == "" {
		method = http.MethodPut
	}
	return ConstrainedPresignedPut{URL: request.URL, Method: method, RequiredHeaders: headers}, nil
}

func (s *R2ObjectStore) Copy(ctx context.Context, srcKey, dstKey, contentType string) error {
	_, err := s.copyObject(ctx, srcKey, dstKey, contentType, false)
	return err
}

// CopyIfAbsent commits once across processes. R2 checks this destination
// precondition at commit time, so later finalizers cannot replace published bytes.
func (s *R2ObjectStore) CopyIfAbsent(ctx context.Context, srcKey, dstKey, contentType string) (bool, error) {
	return s.copyObject(ctx, srcKey, dstKey, contentType, true)
}

func (s *R2ObjectStore) copyObject(ctx context.Context, srcKey, dstKey, contentType string, absentOnly bool) (bool, error) {
	if s == nil || s.api == nil {
		return false, errors.New("r2 object store is not configured")
	}
	if _, _, err := ParseObjectKey(srcKey); err != nil {
		return false, err
	}
	if _, _, err := ParseObjectKey(dstKey); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	var options []func(*s3.Options)
	if absentOnly {
		options = append(options, func(o *s3.Options) {
			o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue("cf-copy-destination-if-none-match", "*"))
		})
	}
	_, err := s.api.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:            aws.String(s.bucket),
		Key:               aws.String(dstKey),
		CopySource:        aws.String(s.bucket + "/" + srcKey),
		ContentType:       aws.String(contentType),
		MetadataDirective: types.MetadataDirectiveReplace,
	}, options...)
	var apiErr smithy.APIError
	if absentOnly && errors.As(err, &apiErr) && apiErr.ErrorCode() == "PreconditionFailed" {
		return false, nil
	}
	if err != nil {
		return false, classifyObjectStoreError(err)
	}
	return true, nil
}

func (s *R2ObjectStore) Head(ctx context.Context, key string) (ObjectMeta, error) {
	if s == nil || s.api == nil {
		return ObjectMeta{}, errors.New("r2 object store is not configured")
	}
	if _, _, err := ParseObjectKey(key); err != nil {
		return ObjectMeta{}, err
	}
	if err := ctx.Err(); err != nil {
		return ObjectMeta{}, err
	}
	out, err := s.api.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return ObjectMeta{}, classifyObjectStoreError(err)
	}
	meta := ObjectMeta{}
	if out.ContentType != nil {
		meta.ContentType = *out.ContentType
	}
	if out.ContentLength != nil {
		meta.SizeBytes = *out.ContentLength
	}
	if out.ETag != nil {
		meta.ETag = *out.ETag
	}
	return meta, nil
}

func (s *R2ObjectStore) Put(ctx context.Context, key string, r io.Reader, contentType string) (StoredObject, error) {
	if s == nil || s.api == nil {
		return StoredObject{}, errors.New("r2 object store is not configured")
	}
	if _, _, err := ParseObjectKey(key); err != nil {
		return StoredObject{}, err
	}
	if err := ctx.Err(); err != nil {
		return StoredObject{}, err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	maxBytes := objectPutMaxBytes(key)
	hasher := sha256.New()
	var body io.Reader
	var written int64
	var err error
	kind, _, _ := ParseObjectKey(key)
	if seeker, ok := r.(io.ReadSeeker); ok && (kind == ObjectKindImageReceipt || kind == ObjectKindTransientVideo || kind == ObjectKindEcosystemPackage) {
		// Receipt and video guards already spooled to private files. Hash and
		// rewind rather than allocating another complete object per worker.
		var start int64
		start, err = seeker.Seek(0, io.SeekCurrent)
		if err == nil {
			written, err = io.Copy(hasher, &contextReader{ctx: ctx, r: io.LimitReader(seeker, maxBytes+1)})
		}
		if err == nil {
			_, err = seeker.Seek(start, io.SeekStart)
		}
		body = seeker
	} else if kind == ObjectKindTransientVideo {
		// Spool non-seekable transient video streams to a bounded private temp
		// file (capped at 200 MiB with concurrency semaphore) so 1-2 GiB media
		// never buffers in RAM or exhausts /tmp.
		spoolMax := min(maxBytes, SeedanceReferenceVideoMaxBytes)
		select {
		case r2VideoSpoolSem <- struct{}{}:
			defer func() { <-r2VideoSpoolSem }()
		case <-ctx.Done():
			return StoredObject{}, ctx.Err()
		}
		var spool *os.File
		spool, err = os.CreateTemp("", "r2-video-put-*.bin")
		if err == nil {
			spoolName := spool.Name()
			defer func() {
				_ = spool.Close()
				_ = os.Remove(spoolName)
			}()
			written, err = io.Copy(io.MultiWriter(spool, hasher), &contextReader{ctx: ctx, r: io.LimitReader(r, spoolMax+1)})
			if err == nil && written > spoolMax {
				return StoredObject{}, fmt.Errorf("object exceeds size limit")
			}
			if err == nil {
				_, err = spool.Seek(0, io.SeekStart)
			}
			body = spool
		}
	} else {
		var buf bytes.Buffer
		written, err = io.Copy(io.MultiWriter(&buf, hasher), &contextReader{ctx: ctx, r: io.LimitReader(r, maxBytes+1)})
		body = bytes.NewReader(buf.Bytes())
	}
	if err != nil {
		return StoredObject{}, err
	}
	if written > maxBytes {
		return StoredObject{}, fmt.Errorf("object exceeds size limit")
	}
	if err := ctx.Err(); err != nil {
		return StoredObject{}, err
	}
	sum := hasher.Sum(nil)
	input := &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(key),
		Body:          body,
		ContentType:   aws.String(contentType),
		ContentLength: aws.Int64(written),
	}
	if _, err := s.api.PutObject(ctx, input); err != nil {
		return StoredObject{}, classifyObjectStoreError(err)
	}
	return StoredObject{Key: key, SizeBytes: written, SHA256Hex: fmt.Sprintf("%x", sum)}, nil
}

func (s *R2ObjectStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	if s == nil || s.api == nil {
		return nil, ObjectMeta{}, errors.New("r2 object store is not configured")
	}
	if _, _, err := ParseObjectKey(key); err != nil {
		return nil, ObjectMeta{}, err
	}
	if err := ctx.Err(); err != nil {
		return nil, ObjectMeta{}, err
	}
	out, err := s.api.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, ObjectMeta{}, classifyObjectStoreError(err)
	}
	meta := ObjectMeta{}
	if out.ContentType != nil {
		meta.ContentType = *out.ContentType
	}
	if out.ContentLength != nil {
		meta.SizeBytes = *out.ContentLength
	}
	return out.Body, meta, nil
}

// GetRange reads one bounded byte range through the same S3 path and key rules as
// Get. It exists so a container header can be measured without pulling a large
// upload to the VPS.
func (s *R2ObjectStore) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, ObjectMeta, error) {
	if s == nil || s.api == nil {
		return nil, ObjectMeta{}, errors.New("r2 object store is not configured")
	}
	if offset < 0 || length <= 0 {
		return nil, ObjectMeta{}, errors.New("invalid byte range")
	}
	if _, _, err := ParseObjectKey(key); err != nil {
		return nil, ObjectMeta{}, err
	}
	if err := ctx.Err(); err != nil {
		return nil, ObjectMeta{}, err
	}
	out, err := s.api.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
		Range:  aws.String(byteRangeHeader(offset, length)),
	})
	if err != nil {
		return nil, ObjectMeta{}, classifyObjectStoreError(err)
	}
	defer func() { _ = out.Body.Close() }()
	meta := ObjectMeta{}
	if out.ContentType != nil {
		meta.ContentType = *out.ContentType
	}
	if out.ContentRange != nil {
		if total, ok := objectSizeFromContentRange(*out.ContentRange); ok {
			meta.SizeBytes = total
		}
	}
	data, err := io.ReadAll(io.LimitReader(out.Body, length))
	if err != nil {
		return nil, meta, classifyObjectStoreError(err)
	}
	if meta.SizeBytes == 0 && out.ContentLength != nil {
		meta.SizeBytes = *out.ContentLength
	}
	return data, meta, nil
}

// objectSizeFromContentRange reads the total size out of "bytes start-end/total".
func objectSizeFromContentRange(value string) (int64, bool) {
	slash := strings.LastIndex(value, "/")
	if slash < 0 {
		return 0, false
	}
	total, err := strconv.ParseInt(strings.TrimSpace(value[slash+1:]), 10, 64)
	if err != nil || total <= 0 {
		return 0, false
	}
	return total, true
}

func (s *R2ObjectStore) Delete(ctx context.Context, key string) error {
	if s == nil || s.api == nil {
		return errors.New("r2 object store is not configured")
	}
	if _, _, err := ParseObjectKey(key); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := s.api.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err == nil || isObjectNotFound(err) {
		return nil
	}
	return classifyObjectStoreError(err)
}

func signWorkerDeliveryURL(ctx context.Context, keyring *DeliveryKeyring, baseURL, key string, ttl time.Duration, now time.Time) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	kind, objectID, err := ParseObjectKey(key)
	if err != nil {
		return "", err
	}
	expiry := now.UTC().Add(ttl)
	if ttl >= time.Hour && (kind == ObjectKindTransientImage || kind == ObjectKindTransientVideo) {
		expiry = expiry.Truncate(time.Hour).Add(time.Hour)
	}
	token, err := EncodeWorkerToken(keyring, WorkerClaims{
		Kind:        kind,
		ObjectID:    objectID,
		Expiry:      expiry,
		Disposition: WorkerDispositionAttachment,
	})
	if err != nil {
		return "", err
	}
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmedBase == "" {
		return "", fmt.Errorf("r2 delivery base url is not configured")
	}
	return trimmedBase + "/o/" + token, nil
}

func (s *R2ObjectStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = s.workerTTL
	}
	return signWorkerDeliveryURL(ctx, s.keyring, s.deliveryBaseURL, key, ttl, time.Now())
}

func classifyObjectStoreError(err error) error {
	if err == nil {
		return nil
	}
	// Keep the private cause for typed diagnostics. Error() must remain safe:
	// SDK transport errors can contain signed URLs and request credentials.
	return &objectStoreError{message: objectStoreErrorMessage(err), cause: err}
}

type objectStoreError struct {
	message string
	cause   error
}

func (e *objectStoreError) Error() string { return e.message }
func (e *objectStoreError) Unwrap() error { return e.cause }

func objectStoreErrorMessage(err error) string {
	if errors.Is(err, context.Canceled) {
		return context.Canceled.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded.Error()
	}
	if isObjectNotFound(err) {
		return "object not found"
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := safeStorageDiagnosticToken(apiErr.ErrorCode(), 64)
		if code == "" {
			code = "error"
		}
		return "object store error: " + code
	}
	return "object store error"
}

func isObjectNotFound(err error) bool {
	var nsk *types.NoSuchKey
	if errors.As(err, &nsk) {
		return true
	}
	var nsb *types.NoSuchBucket
	if errors.As(err, &nsb) {
		return true
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NoSuchKey", "NotFound", "NoSuchBucket":
			return true
		}
	}
	return false
}

func redactObjectStoreError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, secret := range secrets {
		if secret != "" && strings.Contains(msg, secret) {
			return fmt.Errorf("r2 configuration error")
		}
	}
	return fmt.Errorf("r2 configuration error")
}
