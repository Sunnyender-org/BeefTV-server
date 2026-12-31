package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentscf"
	"gorm.io/gorm"
)

const maxBeefTVMediaInspectBytes int64 = 256 << 20

// BeefTVMediaInspectEvidenceSpec mirrors the agent media.overview evidence option.
type BeefTVMediaInspectEvidenceSpec struct {
	StartMs int64    `json:"start_ms"`
	EndMs   int64    `json:"end_ms"`
	Modes   []string `json:"modes"`
	Checks  bool     `json:"checks,omitempty"`
}

// BeefTVMediaInspectRequest is accepted by POST /v1/beeftv/media/inspect.
type BeefTVMediaInspectRequest struct {
	TeamID         string                          `json:"team_id,omitempty"`
	SHA256         string                          `json:"sha256"`
	Operation      string                          `json:"operation"`
	StartMs        int64                           `json:"start_ms,omitempty"`
	EndMs          int64                           `json:"end_ms,omitempty"`
	Mode           string                          `json:"mode,omitempty"`
	DetectScenes   bool                            `json:"detect_scenes,omitempty"`
	SceneThreshold *float64                        `json:"scene_threshold,omitempty"`
	SilenceNoiseDB *float64                        `json:"silence_noise_db,omitempty"`
	SilenceMinMs   *int                            `json:"silence_min_ms,omitempty"`
	Evidence       *BeefTVMediaInspectEvidenceSpec `json:"evidence,omitempty"`
}

// BeefTVMediaInspectInterval is a millisecond interval relative to source start.
type BeefTVMediaInspectInterval struct {
	StartMs int64 `json:"start_ms"`
	EndMs   int64 `json:"end_ms"`
}

// BeefTVMediaInspectPart is one extracted media fragment returned inline.
type BeefTVMediaInspectPart struct {
	Type          string `json:"type"`
	MimeType      string `json:"mime_type"`
	Data          string `json:"data"`
	SHA256        string `json:"sha256"`
	StartMs       int64  `json:"start_ms"`
	EndMs         int64  `json:"end_ms"`
	TimestampKind string `json:"timestamp_kind,omitempty"`
}

// BeefTVMediaInspectSilenceMeta describes silence detection parameters.
type BeefTVMediaInspectSilenceMeta struct {
	NoiseDB           float64 `json:"noise_db"`
	MinimumDurationMs int64   `json:"minimum_duration_ms"`
	TimestampKind     string  `json:"timestamp_kind"`
}

// BeefTVMediaInspectSceneMeta describes scene-cut detection parameters.
type BeefTVMediaInspectSceneMeta struct {
	Threshold     float64 `json:"threshold"`
	TimestampKind string  `json:"timestamp_kind"`
}

// BeefTVMediaInspectResult is returned synchronously by POST /v1/beeftv/media/inspect.
type BeefTVMediaInspectResult struct {
	DurationMs       int64                          `json:"duration_ms"`
	HasVideo         bool                           `json:"has_video"`
	HasAudio         bool                           `json:"has_audio"`
	StartMs          int64                          `json:"start_ms"`
	EndMs            int64                          `json:"end_ms"`
	Width            int                            `json:"width,omitempty"`
	Height           int                            `json:"height,omitempty"`
	Content          []BeefTVMediaInspectPart       `json:"content,omitempty"`
	BlackIntervals   []BeefTVMediaInspectInterval   `json:"black_intervals,omitempty"`
	FreezeIntervals  []BeefTVMediaInspectInterval   `json:"freeze_intervals,omitempty"`
	SilenceIntervals []BeefTVMediaInspectInterval   `json:"silence_intervals,omitempty"`
	SilenceDetection *BeefTVMediaInspectSilenceMeta `json:"silence_detection,omitempty"`
	SceneCutsMs      []int64                        `json:"scene_cuts_ms,omitempty"`
	SceneDetection   *BeefTVMediaInspectSceneMeta   `json:"scene_detection,omitempty"`
	MeanDB           *float64                       `json:"mean_db,omitempty"`
	PeakDB           *float64                       `json:"peak_db,omitempty"`
	LoudnessLUFS     *float64                       `json:"loudness_lufs,omitempty"`
	TruePeakDBFS     *float64                       `json:"true_peak_dbfs,omitempty"`
	Evidence         []string                       `json:"evidence,omitempty"`
	Note             string                         `json:"note,omitempty"`
}

type scfInspectJobParams struct {
	Inspect *BeefTVMediaInspectRequest `json:"inspect,omitempty"`
}

type scfInspectReceipt struct {
	JobID         string                    `json:"job_id"`
	RequestSHA256 string                    `json:"request_sha256"`
	Status        string                    `json:"status"`
	ErrorCode     string                    `json:"error_code,omitempty"`
	ErrorMessage  string                    `json:"error_message,omitempty"`
	Inspect       *BeefTVMediaInspectResult `json:"inspect,omitempty"`
	CompletedAt   int64                     `json:"completed_at"`
}

type scfSyncInvokerFunc func(ctx context.Context, cfg tencentscf.Config, payload []byte) ([]byte, error)

var mediaSCFSyncInvokeFn scfSyncInvokerFunc = tencentscf.InvokeSync

func validateBeefTVMediaInspectRequest(req BeefTVMediaInspectRequest) (string, error) {
	sha := strings.ToLower(strings.TrimSpace(req.SHA256))
	if !cloudSyncSHA256Regex.MatchString(sha) {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "sha256 必须是 64 位十六进制摘要")
	}
	switch req.Operation {
	case "media.overview", "media.inspect", "media.check":
	default:
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "operation 仅支持 media.overview、media.inspect 或 media.check")
	}
	if req.StartMs < 0 || req.EndMs < 0 || (req.EndMs > 0 && req.EndMs <= req.StartMs) {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_media_interval", "片段时间区间无效")
	}
	if req.Operation == "media.inspect" {
		if req.EndMs == 0 || req.EndMs <= req.StartMs {
			return "", newCloudSyncError(http.StatusBadRequest, "invalid_media_interval", "请提供有效的检查起止时间")
		}
		if req.EndMs-req.StartMs > 15000 {
			return "", newCloudSyncError(http.StatusBadRequest, "media_interval_too_long", "每次查看或听取最多 15 秒")
		}
	}
	switch req.Mode {
	case "", "frames", "video", "audio":
	default:
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "mode 仅支持 frames、video 或 audio")
	}
	if req.Operation == "media.check" && req.EndMs > req.StartMs && req.EndMs-req.StartMs > 300000 {
		return "", newCloudSyncError(http.StatusBadRequest, "media_interval_too_long", "每次客观检测最多 5 分钟")
	}
	if req.SceneThreshold != nil && (math.IsNaN(*req.SceneThreshold) || math.IsInf(*req.SceneThreshold, 0) || *req.SceneThreshold < 0.05 || *req.SceneThreshold > 0.9) {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_media_check", "scene_threshold 必须在 0.05 到 0.9 之间")
	}
	if req.SilenceNoiseDB != nil && (math.IsNaN(*req.SilenceNoiseDB) || math.IsInf(*req.SilenceNoiseDB, 0) || *req.SilenceNoiseDB < -60 || *req.SilenceNoiseDB > -10) {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_media_check", "silence_noise_db 必须在 -60 到 -10 dB 之间")
	}
	if req.SilenceMinMs != nil && (*req.SilenceMinMs < 100 || *req.SilenceMinMs > 5000) {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_media_check", "silence_min_ms 必须在 100 到 5000 毫秒之间")
	}
	if req.Evidence != nil {
		if req.Operation != "media.overview" || len(req.Evidence.Modes) == 0 || len(req.Evidence.Modes) > 3 {
			return "", newCloudSyncError(http.StatusBadRequest, "invalid_media_evidence", "仅 media.overview 支持 evidence（1-3 种模式）")
		}
		if req.Evidence.StartMs < 0 || req.Evidence.EndMs <= req.Evidence.StartMs || req.Evidence.EndMs-req.Evidence.StartMs > 15000 {
			return "", newCloudSyncError(http.StatusBadRequest, "invalid_media_interval", "证据区间必须为正区间且最多 15 秒")
		}
		seen := map[string]bool{}
		for _, m := range req.Evidence.Modes {
			if (m != "frames" && m != "video" && m != "audio") || seen[m] {
				return "", newCloudSyncError(http.StatusBadRequest, "invalid_media_evidence", "证据模式仅支持不重复的 frames、video、audio")
			}
			seen[m] = true
		}
	}
	return sha, nil
}

// InspectBeefTVMedia dispatches a synchronous media_inspect job to the
// same-region SCF FFmpeg worker without moving media bytes through the API host
// or Web Edition host.
func InspectBeefTVMedia(ctx context.Context, userID int, teamPublicID string, req BeefTVMediaInspectRequest) (*BeefTVMediaInspectResult, error) {
	sha, err := validateBeefTVMediaInspectRequest(req)
	if err != nil {
		return nil, err
	}
	store, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	var blob model.CloudSyncBlob
	if err := model.DB.WithContext(ctx).
		Where("team_id = ? AND user_id = ? AND status = ? AND sha256 = ?", space.TeamID, space.OwnerUserID, model.CloudSyncBlobStatusReady, sha).
		First(&blob).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newCloudSyncError(http.StatusNotFound, "sync_blob_not_found", "云端素材记录不存在或尚未就绪")
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询素材记录失败")
	}
	if !IsValidCloudSyncObjectKey(blob.ObjectKey) || !strings.HasPrefix(blob.ObjectKey, space.objectPrefix()) || !strings.HasSuffix(blob.ObjectKey, "/"+sha) {
		return nil, newCloudSyncError(http.StatusForbidden, "sync_access_denied", "无权访问该素材对象")
	}
	if blob.SizeBytes <= 0 || blob.SizeBytes > maxBeefTVMediaInspectBytes {
		return nil, newCloudSyncError(http.StatusPreconditionFailed, "media_too_large", "当前云端媒体检查支持 256 MiB 以内的素材")
	}
	if normalizeCloudSyncStorageBackend(blob.StorageBackend) == model.CloudSyncStorageBackendR2 {
		return nil, newCloudSyncError(http.StatusNotImplemented, "media_storage_unsupported", "当前存储区域暂不支持云端媒体检查")
	}

	scfCfg, enabled, err := resolveBeefTVMediaSCFConfigForBackend(blob.StorageBackend)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, newCloudSyncError(http.StatusServiceUnavailable, "scf_config_unavailable", "当前区域的云端媒体检查服务尚未配置")
	}

	rowStore := cloudSyncStoreForBackend(blob.StorageBackend, store)
	if rowStore == nil {
		return nil, newCloudSyncError(http.StatusServiceUnavailable, "sync_storage_error", "云端存储服务暂不可用")
	}
	getURL, err := presignMediaDirectInputGet(ctx, rowStore, blob.ObjectKey, 5*time.Minute)
	if err != nil {
		return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "生成云端读取凭证失败")
	}

	var nonceBytes [16]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "media_inspect_failed", "初始化检查任务失败")
	}
	jobID := "minsp_" + hex.EncodeToString(nonceBytes[:8])
	cleanReq := req
	cleanReq.TeamID = ""
	cleanReq.SHA256 = sha

	payload := struct {
		JobID     string              `json:"job_id"`
		Op        string              `json:"op"`
		Inputs    []scfJobInput       `json:"inputs"`
		Params    scfInspectJobParams `json:"params"`
		ExpiresAt int64               `json:"expires_at"`
		Nonce     string              `json:"nonce"`
	}{
		JobID:     jobID,
		Op:        "media_inspect",
		Inputs:    []scfJobInput{{Key: "in_0", GetURL: getURL}},
		Params:    scfInspectJobParams{Inspect: &cleanReq},
		ExpiresAt: cloudSyncNow().Add(5 * time.Minute).Unix(),
		Nonce:     hex.EncodeToString(nonceBytes[:]),
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "media_inspect_failed", "编码检查请求失败")
	}
	reqSum := sha256.Sum256(payloadBytes)
	expectedReqSHA := hex.EncodeToString(reqSum[:])

	envelopeBytes, err := json.Marshal(scfJobEnvelope{
		PayloadB64: base64.StdEncoding.EncodeToString(payloadBytes),
		Signature:  scfSignMAC(scfCfg.HMACSecret, scfRequestHMACDomain, payloadBytes),
	})
	if err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "media_inspect_failed", "签名检查请求失败")
	}

	retRaw, err := mediaSCFSyncInvokeFn(ctx, tencentscf.Config{
		Endpoint:     scfCfg.Endpoint,
		Region:       scfCfg.Region,
		Namespace:    scfCfg.Namespace,
		FunctionName: scfCfg.FunctionName,
		SecretID:     scfCfg.SecretID,
		SecretKey:    scfCfg.SecretKey,
	}, envelopeBytes)
	if err != nil {
		common.SysError("beeftv media inspect invoke failed: " + err.Error())
		return nil, newCloudSyncError(http.StatusBadGateway, "media_inspect_failed", "云端媒体检查服务暂时不可用，请稍后重试")
	}

	var respEnv scfJobEnvelope
	if err := json.Unmarshal(retRaw, &respEnv); err != nil {
		return nil, newCloudSyncError(http.StatusBadGateway, "media_inspect_failed", "云端媒体检查返回格式无效")
	}
	receiptBytes, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(respEnv.PayloadB64))
	if err != nil || len(receiptBytes) == 0 || !scfVerifyMAC(scfCfg.HMACSecret, scfReceiptHMACDomain, receiptBytes, respEnv.Signature) {
		return nil, newCloudSyncError(http.StatusBadGateway, "media_inspect_failed", "云端媒体检查回执签名校验失败")
	}
	var receipt scfInspectReceipt
	if err := json.Unmarshal(receiptBytes, &receipt); err != nil {
		return nil, newCloudSyncError(http.StatusBadGateway, "media_inspect_failed", "解析云端媒体检查回执失败")
	}
	if receipt.JobID != jobID || receipt.RequestSHA256 != expectedReqSHA {
		return nil, newCloudSyncError(http.StatusBadGateway, "media_inspect_failed", "云端媒体检查回执不匹配")
	}
	if receipt.Status != "succeeded" || receipt.Inspect == nil {
		msg := strings.TrimSpace(receipt.ErrorMessage)
		if msg == "" {
			msg = "云端媒体检查未返回有效结果"
		}
		return nil, newCloudSyncError(http.StatusPreconditionFailed, "media_processing_failed", msg)
	}
	return receipt.Inspect, nil
}
