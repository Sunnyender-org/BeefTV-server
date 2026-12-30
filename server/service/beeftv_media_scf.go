package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentscf"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const (
	scfRequestHMACDomain     = "scf-ffmpeg-request-v1"
	scfReceiptHMACDomain     = "scf-ffmpeg-receipt-v1"
	beefTVMediaSCFReceiptCap = 64 * 1024
	beefTVMediaSCFJobTTL     = 15 * time.Minute
	beefTVMediaBackendSCF    = "scf"
)

// BeefTVMediaSCFRuntimeConfig holds minimal-privilege SCF invocation config.
type BeefTVMediaSCFRuntimeConfig struct {
	Region       string
	Namespace    string
	FunctionName string
	SecretID     string
	SecretKey    string
	HMACSecret   []byte
	Endpoint     string
}

type scfJobEnvelope struct {
	PayloadB64 string `json:"payload_b64"`
	Signature  string `json:"signature"`
}

type scfJobPayload struct {
	JobID         string         `json:"job_id"`
	Op            string         `json:"op"`
	Container     string         `json:"container,omitempty"`
	Inputs        []scfJobInput  `json:"inputs"`
	Outputs       []scfJobOutput `json:"outputs"`
	ReceiptPutURL string         `json:"receipt_put_url"`
	Params        scfJobParams   `json:"params"`
	ExpiresAt     int64          `json:"expires_at"`
	Nonce         string         `json:"nonce"`
}

type scfJobInput struct {
	Key    string `json:"key"`
	GetURL string `json:"get_url"`
}

type scfJobOutput struct {
	Key      string `json:"key"`
	PutURL   string `json:"put_url"`
	MimeType string `json:"mime_type"`
}

type scfJobParams struct {
	StartTime *float64         `json:"start_time,omitempty"`
	EndTime   *float64         `json:"end_time,omitempty"`
	Width     int              `json:"width,omitempty"`
	Height    int              `json:"height,omitempty"`
	Fps       float64          `json:"fps,omitempty"`
	Segments  []scfTrimSegment `json:"segments,omitempty"`
	Clips     []scfMergeClip   `json:"clips,omitempty"`
}

type scfTrimSegment struct {
	StartTime float64 `json:"start_time"`
	EndTime   float64 `json:"end_time"`
	OutputKey string  `json:"output_key"`
}

type scfMergeClip struct {
	InputKey  string   `json:"input_key"`
	StartTime *float64 `json:"start_time,omitempty"`
	EndTime   *float64 `json:"end_time,omitempty"`
}

type scfReceiptPayload struct {
	JobID           string `json:"job_id"`
	RequestSHA256   string `json:"request_sha256"`
	Status          string `json:"status"`
	DurationSeconds float64 `json:"duration_seconds"`
	ErrorCode       string `json:"error_code,omitempty"`
	ErrorMessage    string `json:"error_message,omitempty"`
	CompletedAt     int64  `json:"completed_at"`
}

func scfSignMAC(secret []byte, domain string, body []byte) string {
	m := hmac.New(sha256.New, secret)
	_, _ = m.Write([]byte(domain + "\n"))
	_, _ = m.Write(body)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func scfVerifyMAC(secret []byte, domain string, body []byte, sig string) bool {
	if len(secret) == 0 || strings.TrimSpace(sig) == "" {
		return false
	}
	return hmac.Equal([]byte(scfSignMAC(secret, domain, body)), []byte(strings.TrimSpace(sig)))
}

func cleanupBeefTVMediaSCFOutputs(ctx context.Context, store CloudSyncBlobStore, expectedJobPrefix string, meta beefTVMediaJobMeta) {
	if store == nil || expectedJobPrefix == "" {
		return
	}
	dCtx := context.WithoutCancel(ctx)
	if meta.SCFReceiptKey != "" && strings.HasPrefix(meta.SCFReceiptKey, expectedJobPrefix) && isValidBeefTVMediaOutputKey(meta.SCFReceiptKey) {
		_ = DeleteBeefTVMediaOutputObject(dCtx, store, meta.SCFReceiptKey)
	}
	for _, rawKey := range meta.ExpectedOutputs {
		key := strings.TrimPrefix(strings.TrimSpace(rawKey), "/")
		if strings.HasPrefix(key, expectedJobPrefix) && isValidBeefTVMediaOutputKey(key) {
			_ = DeleteBeefTVMediaOutputObject(dCtx, store, key)
		}
	}
}

func sanitizeSCFHTTPError(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %v", ue.Op, ue.Err)
	}
	return err
}

func beefTVMediaSCFReceiptTimeoutSeconds() int64 {
	if raw := strings.TrimSpace(os.Getenv("BEEFTV_SCF_RECEIPT_TIMEOUT_SECONDS")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n >= 60 && n <= 7200 {
			return n
		}
	}
	return int64(beefTVMediaSCFJobTTL / time.Second)
}

func shouldUseSCFForEditOp(op string) bool {
	backend := strings.ToLower(strings.TrimSpace(os.Getenv("BEEFTV_MEDIA_BACKEND_EDIT_OPS")))
	if backend != beefTVMediaBackendSCF {
		return false
	}
	switch op {
	case model.BeefTVMediaOpTranscodePlayback,
		model.BeefTVMediaOpSeparateAudio,
		model.BeefTVMediaOpCrop,
		model.BeefTVMediaOpTrimBatch,
		model.BeefTVMediaOpMerge:
	default:
		return false
	}
	allowRaw := strings.TrimSpace(os.Getenv("BEEFTV_MEDIA_SCF_EDIT_OPS"))
	if allowRaw == "" {
		return true
	}
	for _, entry := range strings.Split(allowRaw, ",") {
		if strings.EqualFold(strings.TrimSpace(entry), op) {
			return true
		}
	}
	return false
}

func resolveBeefTVMediaSCFConfig() (BeefTVMediaSCFRuntimeConfig, error) {
	return resolveBeefTVMediaSCFConfigWithPrefix("BEEFTV_SCF", tencentscf.DefaultRegion)
}

func resolveBeefTVMediaSCFConfigWithPrefix(prefix, defaultRegion string) (BeefTVMediaSCFRuntimeConfig, error) {
	sid, err := common.ReadRestrictedSingleLineSecretFile(prefix+"_SECRET_ID", prefix+"_SECRET_ID_FILE")
	if err != nil {
		return BeefTVMediaSCFRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "scf_config_unavailable", "云端 FFmpeg SCF 计算服务未配置完整")
	}
	skey, err := common.ReadRestrictedSingleLineSecretFile(prefix+"_SECRET_KEY", prefix+"_SECRET_KEY_FILE")
	if err != nil {
		return BeefTVMediaSCFRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "scf_config_unavailable", "云端 FFmpeg SCF 计算服务未配置完整")
	}
	hmacRaw, err := common.ReadRestrictedSingleLineSecretFile(prefix+"_HMAC_SECRET", prefix+"_HMAC_SECRET_FILE")
	if err != nil {
		return BeefTVMediaSCFRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "scf_config_unavailable", "云端 FFmpeg SCF 计算服务未配置完整")
	}
	region := strings.TrimSpace(os.Getenv(prefix + "_REGION"))
	if region == "" {
		region = defaultRegion
	}
	ns := strings.TrimSpace(os.Getenv(prefix + "_NAMESPACE"))
	if ns == "" {
		ns = tencentscf.DefaultNS
	}
	fn := strings.TrimSpace(os.Getenv(prefix + "_FUNCTION_NAME"))
	if fn == "" {
		fn = "beeftv-ffmpeg-worker"
	}
	return BeefTVMediaSCFRuntimeConfig{
		Region:       region,
		Namespace:    ns,
		FunctionName: fn,
		SecretID:     sid,
		SecretKey:    skey,
		HMACSecret:   []byte(hmacRaw),
		Endpoint:     strings.TrimSpace(os.Getenv(prefix + "_ENDPOINT")),
	}, nil
}

// resolveBeefTVMediaSCFConfigForBackend returns (cfg, enabled, err).
// For cos_global, if BEEFTV_GLOBAL_SCF_REGION is empty it returns enabled=false
// so edit jobs cleanly fall back to regional MPS instead of sending overseas
// COS objects to Guangzhou SCF.
func resolveBeefTVMediaSCFConfigForBackend(storageBackend string) (BeefTVMediaSCFRuntimeConfig, bool, error) {
	if normalizeCloudSyncStorageBackend(storageBackend) == model.CloudSyncStorageBackendCOSGlobal {
		for _, name := range []string{"BEEFTV_GLOBAL_SCF_SECRET_ID", "BEEFTV_GLOBAL_SCF_SECRET_KEY", "BEEFTV_GLOBAL_SCF_HMAC_SECRET"} {
			if strings.TrimSpace(os.Getenv(name)) != "" {
				return BeefTVMediaSCFRuntimeConfig{}, false, fmt.Errorf("%s must not be set; provide %s_FILE instead", name, name)
			}
		}
		region := strings.TrimSpace(os.Getenv("BEEFTV_GLOBAL_SCF_REGION"))
		if region == "" {
			return BeefTVMediaSCFRuntimeConfig{}, false, nil
		}
		if !cosGlobalRegion.MatchString(region) {
			return BeefTVMediaSCFRuntimeConfig{}, false, newCloudSyncError(http.StatusServiceUnavailable, "scf_config_unavailable", "海外 SCF 地域配置无效")
		}
		cfg, err := resolveBeefTVMediaSCFConfigWithPrefix("BEEFTV_GLOBAL_SCF", region)
		if err != nil {
			return BeefTVMediaSCFRuntimeConfig{}, false, err
		}
		return cfg, true, nil
	}
	cfg, err := resolveBeefTVMediaSCFConfig()
	if err != nil {
		return BeefTVMediaSCFRuntimeConfig{}, false, err
	}
	return cfg, true, nil
}

// presignMediaDirectInputGet bypasses CDN so Guangzhou SCF reads directly from
// Guangzhou COS over intranet (169.254.0.47, zero egress).
func presignMediaDirectInputGet(ctx context.Context, store CloudSyncBlobStore, objectKey string, ttl time.Duration) (string, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !IsValidCloudSyncObjectKey(clean) {
		return "", errors.New("invalid cloud sync input object key")
	}
	if ttl <= 0 {
		ttl = beefTVMediaSCFJobTTL
	}
	if cosStore, ok := store.(*COSCloudSyncStore); ok {
		if cosStore == nil || cosStore.presigner == nil || cosStore.bucket == "" {
			return "", errors.New("cloud sync storage is not configured")
		}
		req, err := cosStore.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
			Bucket: aws.String(cosStore.bucket),
			Key:    aws.String(clean),
		}, func(o *s3.PresignOptions) {
			o.Expires = ttl
		})
		if err != nil {
			return "", classifyObjectStoreError(err)
		}
		if req == nil || strings.TrimSpace(req.URL) == "" {
			return "", errors.New("presigned direct get returned empty url")
		}
		return req.URL, nil
	}
	return store.PresignGet(ctx, clean, ttl)
}

type mediaOutputPutter interface {
	PresignOutputPut(ctx context.Context, objectKey, contentType string, ttl time.Duration) (string, error)
}

func presignMediaOutputPut(ctx context.Context, store CloudSyncBlobStore, objectKey, contentType string, ttl time.Duration) (string, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !isValidBeefTVMediaOutputKey(clean) {
		return "", errors.New("invalid SCF output object key")
	}
	if ttl <= 0 {
		ttl = beefTVMediaSCFJobTTL
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	if putter, ok := store.(mediaOutputPutter); ok {
		return putter.PresignOutputPut(ctx, clean, contentType, ttl)
	}
	if cosStore, ok := store.(*COSCloudSyncStore); ok {
		if cosStore == nil || cosStore.presigner == nil || cosStore.bucket == "" {
			return "", errors.New("cloud sync storage is not configured")
		}
		req, err := cosStore.presigner.PresignPutObject(ctx, &s3.PutObjectInput{
			Bucket:      aws.String(cosStore.bucket),
			Key:         aws.String(clean),
			ContentType: aws.String(contentType),
		}, func(o *s3.PresignOptions) {
			o.Expires = ttl
		})
		if err != nil {
			return "", classifyObjectStoreError(err)
		}
		if req == nil || strings.TrimSpace(req.URL) == "" {
			return "", errors.New("presigned output put returned empty url")
		}
		return req.URL, nil
	}
	return "", errors.New("SCF output PUT requires COS storage backend")
}

func readMediaOutputReceipt(ctx context.Context, store CloudSyncBlobStore, objectKey string) ([]byte, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !isValidBeefTVMediaOutputKey(clean) {
		return nil, errors.New("invalid SCF receipt object key")
	}
	if reader, ok := store.(mediaOutputReader); ok {
		data, err := reader.ReadObject(ctx, clean)
		if err != nil {
			return nil, err
		}
		if len(data) > beefTVMediaSCFReceiptCap {
			return nil, errors.New("receipt object exceeds maximum size")
		}
		return data, nil
	}
	signedURL, err := presignMediaOutputGet(ctx, store, clean, 5*time.Minute)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(signedURL)
	if err != nil || (parsed.Scheme != "https" && !isLoopbackURL(parsed)) {
		return nil, errors.New("receipt download URL must be HTTPS")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signedURL, nil)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, sanitizeSCFHTTPError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("receipt GET HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, beefTVMediaSCFReceiptCap+1))
	if err != nil || len(data) > beefTVMediaSCFReceiptCap {
		return nil, errors.New("receipt read failed or exceeded cap")
	}
	return data, nil
}

type scfInvokerFunc func(ctx context.Context, cfg tencentscf.Config, payload []byte) (string, error)
type scfStatusFunc func(ctx context.Context, cfg tencentscf.Config, invokeReqID string) (*tencentscf.AsyncEventStatus, error)

var (
	mediaSCFInvokeFn scfInvokerFunc = tencentscf.InvokeAsync
	mediaSCFStatusFn scfStatusFunc  = tencentscf.GetAsyncEventStatus
)

func buildSCFEditPayload(
	ctx context.Context,
	store CloudSyncBlobStore,
	space cloudSyncSpaceContext,
	jobPublicID, op, outName, container string,
	req BeefTVMediaEditRequest,
	blobsBySHA map[string]model.CloudSyncBlob,
) (scfJobPayload, string, []string, error) {
	scopeFolder := mediaScopeFolder(space)
	receiptKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/_scf_receipt.json", scopeFolder, jobPublicID)
	receiptPutURL, err := presignMediaOutputPut(ctx, store, receiptKey, "application/json", beefTVMediaSCFJobTTL)
	if err != nil {
		return scfJobPayload{}, "", nil, err
	}
	var nonceBytes [16]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return scfJobPayload{}, "", nil, err
	}

	payload := scfJobPayload{
		JobID:         jobPublicID,
		Op:            op,
		Container:     container,
		ReceiptPutURL: receiptPutURL,
		ExpiresAt:     cloudSyncNow().Add(beefTVMediaSCFJobTTL).Unix(),
		Nonce:         hex.EncodeToString(nonceBytes[:]),
	}
	var expectedOutputs []string

	addInput := func(key, objectKey string) error {
		getURL, gErr := presignMediaDirectInputGet(ctx, store, objectKey, beefTVMediaSCFJobTTL)
		if gErr != nil {
			return gErr
		}
		payload.Inputs = append(payload.Inputs, scfJobInput{Key: key, GetURL: getURL})
		return nil
	}
	addOutput := func(key, objectKey, mime string) error {
		putURL, pErr := presignMediaOutputPut(ctx, store, objectKey, mime, beefTVMediaSCFJobTTL)
		if pErr != nil {
			return pErr
		}
		payload.Outputs = append(payload.Outputs, scfJobOutput{Key: key, PutURL: putURL, MimeType: mime})
		expectedOutputs = append(expectedOutputs, objectKey)
		return nil
	}

	mainBlob := blobsBySHA[strings.ToLower(strings.TrimSpace(req.SHA256))]
	switch op {
	case model.BeefTVMediaOpTranscodePlayback:
		outKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s.mp4", scopeFolder, jobPublicID, outName)
		if err := addInput("in_0", mainBlob.ObjectKey); err != nil {
			return scfJobPayload{}, "", nil, err
		}
		if err := addOutput("out_0", outKey, "video/mp4"); err != nil {
			return scfJobPayload{}, "", nil, err
		}
		payload.Params = scfJobParams{Width: req.Width, Height: req.Height, Fps: req.Fps}

	case model.BeefTVMediaOpSeparateAudio:
		audioKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s_audio.mp3", scopeFolder, jobPublicID, outName)
		videoKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s_video.mp4", scopeFolder, jobPublicID, outName)
		if err := addInput("in_0", mainBlob.ObjectKey); err != nil {
			return scfJobPayload{}, "", nil, err
		}
		if err := addOutput("audio", audioKey, "audio/mpeg"); err != nil {
			return scfJobPayload{}, "", nil, err
		}
		if err := addOutput("video", videoKey, "video/mp4"); err != nil {
			return scfJobPayload{}, "", nil, err
		}

	case model.BeefTVMediaOpCrop:
		outKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s.%s", scopeFolder, jobPublicID, outName, container)
		if err := addInput("in_0", mainBlob.ObjectKey); err != nil {
			return scfJobPayload{}, "", nil, err
		}
		if err := addOutput("out_0", outKey, mimeTypeForPath(outKey)); err != nil {
			return scfJobPayload{}, "", nil, err
		}
		payload.Params = scfJobParams{StartTime: req.StartTime, EndTime: req.EndTime}

	case model.BeefTVMediaOpTrimBatch:
		segs, segErr := buildTrimBatchSegments(scopeFolder, jobPublicID, outName, container, req.Segments)
		if segErr != nil {
			return scfJobPayload{}, "", nil, segErr
		}
		if err := addInput("in_0", mainBlob.ObjectKey); err != nil {
			return scfJobPayload{}, "", nil, err
		}
		for i, seg := range segs {
			outKey := strings.TrimPrefix(seg.OutputObjectPath, "/")
			keyName := fmt.Sprintf("seg_%02d", i)
			if err := addOutput(keyName, outKey, mimeTypeForPath(outKey)); err != nil {
				return scfJobPayload{}, "", nil, err
			}
			payload.Params.Segments = append(payload.Params.Segments, scfTrimSegment{
				StartTime: seg.StartTime,
				EndTime:   seg.EndTime,
				OutputKey: keyName,
			})
		}

	case model.BeefTVMediaOpMerge:
		outKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s.%s", scopeFolder, jobPublicID, outName, container)
		inputBySHA := make(map[string]string, len(req.Clips))
		for i, cl := range req.Clips {
			sha := strings.ToLower(strings.TrimSpace(cl.SHA256))
			inKey, exists := inputBySHA[sha]
			if !exists {
				inKey = fmt.Sprintf("clip_%02d", i)
				if err := addInput(inKey, blobsBySHA[sha].ObjectKey); err != nil {
					return scfJobPayload{}, "", nil, err
				}
				inputBySHA[sha] = inKey
			}
			endPtr := cl.EndTime
			if endPtr == nil && cl.DurationSeconds != nil && *cl.DurationSeconds > 0 {
				start := 0.0
				if cl.StartTime != nil && *cl.StartTime > 0 {
					start = *cl.StartTime
				}
				v := start + *cl.DurationSeconds
				endPtr = &v
			}
			payload.Params.Clips = append(payload.Params.Clips, scfMergeClip{
				InputKey:  inKey,
				StartTime: cl.StartTime,
				EndTime:   endPtr,
			})
		}
		if err := addOutput("out_0", outKey, mimeTypeForPath(outKey)); err != nil {
			return scfJobPayload{}, "", nil, err
		}

	default:
		return scfJobPayload{}, "", nil, fmt.Errorf("unsupported SCF edit operation %q", op)
	}
	return payload, receiptKey, expectedOutputs, nil
}

func dispatchEditJobToSCF(
	ctx context.Context,
	scfCfg BeefTVMediaSCFRuntimeConfig,
	store CloudSyncBlobStore,
	space cloudSyncSpaceContext,
	jobPublicID, op, outName, container string,
	req BeefTVMediaEditRequest,
	blobsBySHA map[string]model.CloudSyncBlob,
) (string, string, string, []string, error) {
	payload, receiptKey, expectedOutputs, err := buildSCFEditPayload(ctx, store, space, jobPublicID, op, outName, container, req, blobsBySHA)
	if err != nil {
		return "", "", "", nil, err
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return "", "", "", nil, err
	}
	sum := sha256.Sum256(payloadBytes)
	reqSHA := hex.EncodeToString(sum[:])

	envBytes, err := json.Marshal(scfJobEnvelope{
		PayloadB64: base64.StdEncoding.EncodeToString(payloadBytes),
		Signature:  scfSignMAC(scfCfg.HMACSecret, scfRequestHMACDomain, payloadBytes),
	})
	if err != nil {
		return "", "", "", nil, err
	}
	invokeReqID, err := mediaSCFInvokeFn(ctx, tencentscf.Config{
		Endpoint:     scfCfg.Endpoint,
		Region:       scfCfg.Region,
		Namespace:    scfCfg.Namespace,
		FunctionName: scfCfg.FunctionName,
		SecretID:     scfCfg.SecretID,
		SecretKey:    scfCfg.SecretKey,
	}, envBytes)
	if err != nil {
		return "", "", "", nil, err
	}
	return "scf:" + invokeReqID, receiptKey, reqSHA, expectedOutputs, nil
}

func reconcileBeefTVMediaSCFJob(
	ctx context.Context,
	store CloudSyncBlobStore,
	space cloudSyncSpaceContext,
	job *model.BeefTVMediaJob,
	meta beefTVMediaJobMeta,
) (*model.BeefTVMediaJob, int64, error) {
	scfCfg, scfEnabled, cfgErr := resolveBeefTVMediaSCFConfigForBackend(meta.effectiveStorageBackend())
	if cfgErr != nil || !scfEnabled {
		logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media scf poll config missing job=%s backend=%s: %v", job.PublicID, meta.effectiveStorageBackend(), cfgErr))
		return job, 0, nil
	}
	if meta.effectiveStorageBackend() == model.CloudSyncStorageBackendCOSGlobal && cosGlobalRegion.MatchString(strings.TrimSpace(meta.SCFRegion)) {
		scfCfg.Region = strings.TrimSpace(meta.SCFRegion)
	}
	expectedJobPrefix := fmt.Sprintf("sync/mps-out/v1/%s/%s/", mediaScopeFolder(space), job.PublicID)
	if meta.SCFReceiptKey == "" || meta.SCFRequestSHA256 == "" || len(meta.ExpectedOutputs) == 0 {
		logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media scf missing required metadata job=%s", job.PublicID))
		failedJob, fErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "scf_invalid_metadata", "云端处理任务元数据不完整，已自动退回预扣额度")
		if fErr != nil {
			return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "任务失败结算异常")
		}
		return failedJob, 0, nil
	}
	if strings.HasPrefix(meta.SCFReceiptKey, expectedJobPrefix) && isValidBeefTVMediaOutputKey(meta.SCFReceiptKey) {
		exists, _, headErr := headMediaOutputObject(ctx, store, meta.SCFReceiptKey)
		if headErr == nil && exists {
			raw, readErr := readMediaOutputReceipt(ctx, store, meta.SCFReceiptKey)
			if readErr != nil {
				logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media scf receipt read failed job=%s: %v", job.PublicID, sanitizeSCFHTTPError(readErr)))
				return job, 50, nil
			}
			var env scfJobEnvelope
			recPayloadBytes, decErr := []byte(nil), error(nil)
			if err := json.Unmarshal(raw, &env); err == nil {
				recPayloadBytes, decErr = base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(env.PayloadB64))
			} else {
				decErr = err
			}
			if decErr != nil || len(recPayloadBytes) == 0 || !scfVerifyMAC(scfCfg.HMACSecret, scfReceiptHMACDomain, recPayloadBytes, env.Signature) {
				logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media scf receipt signature invalid job=%s", job.PublicID))
				failedJob, fErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "scf_invalid_receipt", "云端处理回执校验失败，已自动退回预扣额度")
				if fErr != nil {
					return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "任务失败结算异常")
				}
				cleanupBeefTVMediaSCFOutputs(ctx, store, expectedJobPrefix, meta)
				return failedJob, 0, nil
			}
			var rec scfReceiptPayload
			if err := json.Unmarshal(recPayloadBytes, &rec); err != nil || rec.JobID != job.PublicID || rec.RequestSHA256 != meta.SCFRequestSHA256 {
				failedJob, fErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "scf_invalid_receipt", "云端处理回执不匹配，已自动退回预扣额度")
				if fErr != nil {
					return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "任务失败结算异常")
				}
				cleanupBeefTVMediaSCFOutputs(ctx, store, expectedJobPrefix, meta)
				return failedJob, 0, nil
			}
			if rec.Status == "failed" {
				code := rec.ErrorCode
				if code == "" {
					code = "scf_ffmpeg_error"
				}
				logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media scf job failed job=%s code=%s detail=%s", job.PublicID, code, sanitizeSCFHTTPError(errors.New(rec.ErrorMessage))))
				failedJob, fErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "scf_ffmpeg_error", "云端 FFmpeg 处理失败，已自动退回预扣额度")
				if fErr != nil {
					return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "任务失败结算异常")
				}
				cleanupBeefTVMediaSCFOutputs(ctx, store, expectedJobPrefix, meta)
				return failedJob, 0, nil
			}
			if rec.Status != "succeeded" {
				return job, 50, nil
			}

			outputs := make([]BeefTVMediaOutputBlob, 0, len(meta.ExpectedOutputs))
			for _, rawKey := range meta.ExpectedOutputs {
				key := strings.TrimPrefix(strings.TrimSpace(rawKey), "/")
				if !strings.HasPrefix(key, expectedJobPrefix) || !isValidBeefTVMediaOutputKey(key) {
					return nil, 0, newCloudSyncError(http.StatusBadGateway, "scf_invalid_output", "任务输出路径校验失败")
				}
				outExists, sizeBytes, outErr := headMediaOutputObject(ctx, store, key)
				if outErr != nil {
					return nil, 0, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验输出文件失败，请稍后重试")
				}
				if !outExists || sizeBytes <= 0 {
					return nil, 0, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "输出文件尚未落盘，请稍后重试")
				}
				outputs = append(outputs, BeefTVMediaOutputBlob{
					ObjectKey: key,
					SizeBytes: sizeBytes,
					MimeType:  mimeTypeForPath(key),
				})
			}
			allowanceMin := float64(max(0, space.MonthlyCloudExportMinutes))
			settledJob, settleErr := settleSucceededBeefTVMediaJob(ctx, space, allowanceMin, job.ID, rec.DurationSeconds, outputs, nil)
			if settleErr != nil {
				return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "结算媒体处理任务失败")
			}
			_ = DeleteBeefTVMediaOutputObject(context.WithoutCancel(ctx), store, meta.SCFReceiptKey)
			return settledJob, 100, nil
		}
	}

	invokeReqID := strings.TrimPrefix(strings.TrimSpace(job.MPSTaskID), "scf:")
	if invokeReqID == "" {
		return job, 10, nil
	}
	st, pollErr := mediaSCFStatusFn(ctx, tencentscf.Config{
		Endpoint:     scfCfg.Endpoint,
		Region:       scfCfg.Region,
		Namespace:    scfCfg.Namespace,
		FunctionName: scfCfg.FunctionName,
		SecretID:     scfCfg.SecretID,
		SecretKey:    scfCfg.SecretKey,
	}, invokeReqID)
	if pollErr != nil {
		// Standard Event invocations (AsyncRunEnable=FALSE) do not populate GetAsyncEventStatus;
		// rely on the COS receipt with a bounded timeout instead of prematurely failing healthy runs.
		if strings.Contains(pollErr.Error(), "ResourceNotFound.AsyncEvent") {
			if cloudSyncNow().Unix()-job.CreatedAt > beefTVMediaSCFReceiptTimeoutSeconds() {
				failedJob, fErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "scf_missing_receipt", "云端处理超时未返回有效回执，已自动退回预扣额度")
				if fErr != nil {
					return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "任务失败结算异常")
				}
				cleanupBeefTVMediaSCFOutputs(ctx, store, expectedJobPrefix, meta)
				return failedJob, 0, nil
			}
			return job, 30, nil
		}
		logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media scf status poll failed job=%s req=%s: %v", job.PublicID, invokeReqID, sanitizeSCFHTTPError(pollErr)))
		return job, 20, nil
	}
	switch st.Status {
	case "RUNNING", "WAITING", "PENDING", "":
		return job, 30, nil
	case "FINISHED":
		// Function finished — wait one short grace window relative to completion time
		// (not job submission time) if the receipt is still landing in COS.
		if meta.SCFReceiptKey != "" {
			if exists, _, _ := headMediaOutputObject(ctx, store, meta.SCFReceiptKey); exists {
				return job, 80, nil
			}
		}
		now := cloudSyncNow().Unix()
		finishedAt := st.EndTime
		if finishedAt <= 0 {
			finishedAt = meta.SCFFinishedSeenAt
		}
		if finishedAt <= 0 {
			meta.SCFFinishedSeenAt = now
			if rawMeta, mErr := json.Marshal(meta); mErr == nil && model.DB != nil {
				_ = model.DB.WithContext(ctx).Model(&model.BeefTVMediaJob{}).
					Where("id = ? AND status = ?", job.ID, model.BeefTVMediaStatusProcessing).
					Update("input_summary_json", string(rawMeta)).Error
			}
			return job, 80, nil
		}
		if now-finishedAt < 30 {
			return job, 80, nil
		}
		failedJob, fErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "scf_missing_receipt", "云端处理未返回有效回执，已自动退回预扣额度")
		if fErr != nil {
			return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "任务失败结算异常")
		}
		cleanupBeefTVMediaSCFOutputs(ctx, store, expectedJobPrefix, meta)
		return failedJob, 0, nil
	case "FAILED", "ABORTED":
		failedJob, fErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "scf_execution_failed", "云端 FFmpeg 执行失败，已自动退回预扣额度")
		if fErr != nil {
			return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "任务失败结算异常")
		}
		cleanupBeefTVMediaSCFOutputs(ctx, store, expectedJobPrefix, meta)
		return failedJob, 0, nil
	default:
		return job, 30, nil
	}
}
