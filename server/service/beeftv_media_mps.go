package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentmps"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BeefTVMediaComposeStandardCNYPerMin = 0.25
	BeefTVMediaComposeTopSpeedCNYPerMin = 0.65
	BeefTVMediaEditCNYPerMin            = 0.15
	BeefTVMediaTranscribeCNYPerMin      = 0.15

	BeefTVMediaComposeStandardUSDPerMin = 0.05
	BeefTVMediaComposeTopSpeedUSDPerMin = 0.12
	BeefTVMediaEditUSDPerMin            = 0.03
	BeefTVMediaTranscribeUSDPerMin      = 0.03

	beefTVMediaDefaultEstimatedSec   = 60.0
	beefTVMediaMaxRequestIDLen       = 96
	beefTVMediaPresignTTL            = 15 * time.Minute
	beefTVMediaDetachedTimeout       = 15 * time.Second
	beefTVMediaSubtitleReadCap       = 4 * 1024 * 1024
	beefTVMediaProcessingTimeout     = int64(2 * 3600)
	beefTVMediaReconcilerInterval    = 5 * time.Minute
	beefTVMediaReconcilerTickTimeout = 2 * time.Minute
	beefTVMediaReconcilerBatch       = 50
)

var (
	beefTVMediaOutputKeyRegex  = regexp.MustCompile(`^sync/mps-out/v1/(?:u[1-9][0-9]*|t[1-9][0-9]*)/mjob_[A-Za-z0-9]+/[A-Za-z0-9_.-]+$`)
	beefTVMediaReconcilerOnce  sync.Once
)

// BeefTVMediaMPSRuntimeConfig holds the resolved Tencent Cloud MPS endpoint,
// credential key, and COS bucket/region for a media job.
type BeefTVMediaMPSRuntimeConfig struct {
	ChannelID  int
	Endpoint   string
	ChannelKey string
	Region     string
	Bucket     string
	Proxy      string
}

// BeefTVMediaMPSClient abstracts Tencent Cloud MPS v2019-06-12 API calls.
type BeefTVMediaMPSClient interface {
	EditMedia(ctx context.Context, cfg BeefTVMediaMPSRuntimeConfig, req *tencentmps.EditMediaRequest) (string, error)
	ProcessMedia(ctx context.Context, cfg BeefTVMediaMPSRuntimeConfig, req *tencentmps.ProcessMediaRequest) (string, error)
	DescribeTaskDetail(ctx context.Context, cfg BeefTVMediaMPSRuntimeConfig, mpsTaskID string) (*tencentmps.TaskDetailResult, error)
}

type httpBeefTVMediaMPSClient struct{}

func (httpBeefTVMediaMPSClient) EditMedia(ctx context.Context, cfg BeefTVMediaMPSRuntimeConfig, req *tencentmps.EditMediaRequest) (string, error) {
	return submitMPSAction(ctx, cfg, "EditMedia", req)
}

func (httpBeefTVMediaMPSClient) ProcessMedia(ctx context.Context, cfg BeefTVMediaMPSRuntimeConfig, req *tencentmps.ProcessMediaRequest) (string, error) {
	return submitMPSAction(ctx, cfg, "ProcessMedia", req)
}

func (httpBeefTVMediaMPSClient) DescribeTaskDetail(ctx context.Context, cfg BeefTVMediaMPSRuntimeConfig, mpsTaskID string) (*tencentmps.TaskDetailResult, error) {
	raw, statusCode, err := callMPSJSONAction(ctx, cfg, "DescribeTaskDetail", map[string]string{"TaskId": mpsTaskID})
	if err != nil {
		return nil, err
	}
	if statusCode != http.StatusOK {
		return nil, fmt.Errorf("MPS DescribeTaskDetail HTTP %d", statusCode)
	}
	return tencentmps.ParseDescribeTaskDetail(raw, mpsTaskID)
}

func submitMPSAction(ctx context.Context, cfg BeefTVMediaMPSRuntimeConfig, action string, body any) (string, error) {
	raw, statusCode, err := callMPSJSONAction(ctx, cfg, action, body)
	if err != nil {
		return "", err
	}
	if statusCode != http.StatusOK {
		return "", fmt.Errorf("MPS %s HTTP %d", action, statusCode)
	}
	var env tencentmps.TaskResponseEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", fmt.Errorf("invalid MPS %s response", action)
	}
	if env.Response.Error != nil {
		return "", fmt.Errorf("MPS %s rejected (%s): %s", action, env.Response.Error.Code, env.Response.Error.Message)
	}
	taskID := strings.TrimSpace(env.Response.TaskId)
	if taskID == "" {
		return "", fmt.Errorf("MPS %s returned empty TaskId", action)
	}
	return taskID, nil
}

func callMPSJSONAction(ctx context.Context, cfg BeefTVMediaMPSRuntimeConfig, action string, body any) ([]byte, int, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}
	endpoint := tencentmps.ResolveEndpoint(cfg.Endpoint)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(payload)))
	if err != nil {
		return nil, 0, err
	}
	if err := tencentmps.SignRequest(req, cfg.ChannelKey, action, cfg.Region, payload, cloudSyncNow().Unix()); err != nil {
		return nil, 0, err
	}
	hc, err := GetHttpClientWithProxy(cfg.Proxy)
	if err != nil {
		return nil, 0, err
	}
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	copyClient := *hc
	copyClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := copyClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if readErr != nil || len(data) > 1<<20 {
		return nil, resp.StatusCode, errors.New("MPS response exceeded limit or failed to read")
	}
	return data, resp.StatusCode, nil
}

// ---------------------------------------------------------------------------
// Request / Response DTOs
// ---------------------------------------------------------------------------

type BeefTVMediaComposeRequest struct {
	RequestID  string                    `json:"request_id"`
	TeamID     string                    `json:"team_id"`
	Quality    string                    `json:"quality"`
	OutputName string                    `json:"output_name"`
	Target     BeefTVMediaComposeTarget  `json:"target"`
	Tracks     []BeefTVMediaComposeTrack `json:"tracks"`
}

type BeefTVMediaComposeTarget struct {
	Width       int64   `json:"width"`
	Height      int64   `json:"height"`
	Fps         float64 `json:"fps"`
	Codec       string  `json:"codec"`
	Container   string  `json:"container"`
	Bitrate     int64   `json:"bitrate,omitempty"`
	CanvasColor string  `json:"canvas_color,omitempty"`
}

type BeefTVMediaComposeTrack struct {
	Type  string                        `json:"type"`
	Items []BeefTVMediaComposeTrackItem `json:"items"`
}

type BeefTVMediaComposeTrackItem struct {
	Type               string                      `json:"type"`
	SHA256             string                      `json:"sha256,omitempty"`
	SourceStartTime    float64                     `json:"source_start_time,omitempty"`
	SourceDuration     float64                     `json:"source_duration,omitempty"`
	StartTime          float64                     `json:"start_time,omitempty"`
	TrackStartTime     float64                     `json:"track_start_time,omitempty"`
	Duration           float64                     `json:"duration,omitempty"`
	Speed              *float64                    `json:"speed,omitempty"`
	Volume             *float64                    `json:"volume,omitempty"`
	FadeIn             *float64                    `json:"fade_in,omitempty"`
	FadeOut            *float64                    `json:"fade_out,omitempty"`
	AudioOperations    []BeefTVMediaComposeAudioOp `json:"audio_operations,omitempty"`
	Transition         string                      `json:"transition,omitempty"`
	TransitionDuration *float64                    `json:"transition_duration,omitempty"`
	Text               string                      `json:"text,omitempty"`
	FontSize           int                         `json:"font_size,omitempty"`
	FontColor          string                      `json:"font_color,omitempty"`
	X                  string                      `json:"x,omitempty"`
	Y                  string                      `json:"y,omitempty"`
	Width              string                      `json:"width,omitempty"`
	Height             string                      `json:"height,omitempty"`
}

type BeefTVMediaComposeAudioOp struct {
	Type     string   `json:"type"`
	Volume   *float64 `json:"volume,omitempty"`
	Duration *float64 `json:"duration,omitempty"`
}

type BeefTVMediaEditRequest struct {
	RequestID       string                   `json:"request_id"`
	TeamID          string                   `json:"team_id"`
	Operation       string                   `json:"operation"`
	OutputName      string                   `json:"output_name"`
	Container       string                   `json:"container"`
	SHA256          string                   `json:"sha256"`
	StartTime       *float64                 `json:"start_time"`
	EndTime         *float64                 `json:"end_time"`
	DurationSeconds *float64                 `json:"duration_seconds"`
	Width           int                      `json:"width"`
	Height          int                      `json:"height"`
	Fps             float64                  `json:"fps"`
	LabelText       string                   `json:"label_text"`
	Segments        []BeefTVMediaTrimSegment `json:"segments"`
	Clips           []BeefTVMediaMergeClip   `json:"clips"`
}

type BeefTVMediaTrimSegment struct {
	StartTime  float64 `json:"start_time"`
	EndTime    float64 `json:"end_time"`
	OutputName string  `json:"output_name"`
}

type BeefTVMediaMergeClip struct {
	SHA256          string   `json:"sha256"`
	StartTime       *float64 `json:"start_time"`
	EndTime         *float64 `json:"end_time"`
	DurationSeconds *float64 `json:"duration_seconds"`
}

type BeefTVMediaTranscribeRequest struct {
	RequestID       string   `json:"request_id"`
	TeamID          string   `json:"team_id"`
	SHA256          string   `json:"sha256"`
	Language        string   `json:"language"`
	Format          string   `json:"format"`
	TranslateTo     string   `json:"translate_to"`
	HotWordsLibrary string   `json:"hot_words_library"`
	DurationSeconds *float64 `json:"duration_seconds"`
	OutputName      string   `json:"output_name"`
}

type BeefTVMediaOutputBlob struct {
	ObjectKey   string `json:"object_key"`
	SizeBytes   int64  `json:"size_bytes"`
	MimeType    string `json:"mime_type"`
	DownloadURL string `json:"download_url"`
	ExpiresAt   int64  `json:"expires_at"`
}

type BeefTVMediaJobResponse struct {
	JobID               string                       `json:"job_id"`
	Operation           string                       `json:"operation"`
	Quality             string                       `json:"quality"`
	Status              string                       `json:"status"`
	Progress            int64                        `json:"progress"`
	ScopeType           string                       `json:"scope_type"`
	TeamID              string                       `json:"team_id,omitempty"`
	BillingMonth        string                       `json:"billing_month"`
	EstimatedMinutes    float64                      `json:"estimated_minutes"`
	ActualMinutes       float64                      `json:"actual_minutes"`
	IncludedMinutesUsed float64                      `json:"included_minutes_used"`
	PreholdQuota        int64                        `json:"prehold_quota"`
	SettledQuota        int64                        `json:"settled_quota"`
	BillingSettled      bool                         `json:"billing_settled"`
	Outputs             []BeefTVMediaOutputBlob      `json:"outputs"`
	Transcript          *tencentmps.TranscriptResult `json:"transcript,omitempty"`
	ErrorCode           string                       `json:"error_code,omitempty"`
	ErrorMessage        string                       `json:"error_message,omitempty"`
	CreatedAt           int64                        `json:"created_at"`
	UpdatedAt           int64                        `json:"updated_at"`
	CompletedAt         int64                        `json:"completed_at,omitempty"`
}

type BeefTVMediaPricingSchedule struct {
	Currency                 string  `json:"currency,omitempty"`
	ComposeStandardCNYPerMin float64 `json:"compose_standard_cny_per_min"`
	ComposeTopSpeedCNYPerMin float64 `json:"compose_top_speed_cny_per_min"`
	EditCNYPerMin            float64 `json:"edit_cny_per_min"`
	TranscribeCNYPerMin      float64 `json:"transcribe_cny_per_min"`
	ComposeStandardUSDPerMin float64 `json:"compose_standard_usd_per_min,omitempty"`
	ComposeTopSpeedUSDPerMin float64 `json:"compose_top_speed_usd_per_min,omitempty"`
	EditUSDPerMin            float64 `json:"edit_usd_per_min,omitempty"`
	TranscribeUSDPerMin      float64 `json:"transcribe_usd_per_min,omitempty"`
}

type BeefTVMediaQuotaResponse struct {
	Eligible                 bool                       `json:"eligible"`
	PlanCode                 string                     `json:"plan_code"`
	PlanName                 string                     `json:"plan_name"`
	PlanStatus               string                     `json:"plan_status"`
	SpaceType                string                     `json:"space_type"`
	TeamID                   string                     `json:"team_id,omitempty"`
	UsageMonth               string                     `json:"usage_month"`
	IncludedMinutesLimit     float64                    `json:"included_minutes_limit"`
	IncludedMinutesUsed      float64                    `json:"included_minutes_used"`
	IncludedMinutesRemaining float64                    `json:"included_minutes_remaining"`
	OverageMinutesUsed       float64                    `json:"overage_minutes_used"`
	Pricing                  BeefTVMediaPricingSchedule `json:"pricing"`
}

// ---------------------------------------------------------------------------
// Internal job metadata persisted in InputSummaryJSON
// ---------------------------------------------------------------------------

type beefTVMediaJobMeta struct {
	RequestFingerprint string   `json:"request_fingerprint,omitempty"`
	RateCNYPerMin      float64  `json:"rate_cny_per_min"`
	RateUSDPerMin      float64  `json:"rate_usd_per_min,omitempty"`
	WalletMarket       string   `json:"wallet_market,omitempty"`
	StorageBackend     string   `json:"storage_backend,omitempty"`
	StorageRegion      string   `json:"storage_region,omitempty"`
	StorageBucket      string   `json:"storage_bucket,omitempty"`
	OverageMinutesPre  float64  `json:"overage_minutes_pre,omitempty"`
	SubTaskIDs         []string `json:"sub_task_ids,omitempty"`
	ExpectedOutputs    []string `json:"expected_outputs,omitempty"`
	Language           string   `json:"language,omitempty"`
	Format             string   `json:"format,omitempty"`
	ChannelID          int      `json:"channel_id,omitempty"`
	Backend            string   `json:"backend,omitempty"`
	SCFFunctionName    string   `json:"scf_function_name,omitempty"`
	SCFRegion          string   `json:"scf_region,omitempty"`
	SCFReceiptKey      string   `json:"scf_receipt_key,omitempty"`
	SCFRequestSHA256   string   `json:"scf_request_sha256,omitempty"`
	SCFFinishedSeenAt  int64    `json:"scf_finished_seen_at,omitempty"`
}

func (m beefTVMediaJobMeta) effectiveStorageBackend() string {
	return normalizeCloudSyncStorageBackend(m.StorageBackend)
}

func (m beefTVMediaJobMeta) effectiveWalletMarket() string {
	if strings.EqualFold(strings.TrimSpace(m.WalletMarket), model.WalletMarketGlobal) {
		return model.WalletMarketGlobal
	}
	return model.WalletMarketEnterprise
}

func (m beefTVMediaJobMeta) effectiveRatePerMin() float64 {
	if m.effectiveWalletMarket() == model.WalletMarketGlobal {
		return m.RateUSDPerMin
	}
	return m.RateCNYPerMin
}

func mediaWalletMarketFromContext(ctx context.Context) string {
	if CloudSyncMarketFromContext(ctx) == SiteMarketGlobal {
		return model.WalletMarketGlobal
	}
	return model.WalletMarketEnterprise
}

// mediaWalletMarketForSpace keeps CNY-denominated BeefTVTeam shared wallets on
// Enterprise CNY pricing even if accessed via the global API host.
func mediaWalletMarketForSpace(ctx context.Context, space cloudSyncSpaceContext) string {
	if space.TeamID > 0 {
		return model.WalletMarketEnterprise
	}
	return mediaWalletMarketFromContext(ctx)
}

// ---------------------------------------------------------------------------
// Entitlement, Storage & Config Helpers
// ---------------------------------------------------------------------------

func mediaScopeType(space cloudSyncSpaceContext) string {
	if space.TeamID > 0 {
		return model.BeefTVMediaScopeTeam
	}
	return model.BeefTVMediaScopePersonal
}

func mediaScopeID(space cloudSyncSpaceContext) int {
	if space.TeamID > 0 {
		return space.TeamID
	}
	return space.OwnerUserID
}

func mediaScopeFolder(space cloudSyncSpaceContext) string {
	if space.TeamID > 0 {
		return fmt.Sprintf("t%d", space.TeamID)
	}
	return fmt.Sprintf("u%d", space.OwnerUserID)
}

func resolveBeefTVMediaSpace(ctx context.Context, userID int, teamPublicID string) (cloudSyncSpaceContext, CloudSyncBlobStore, CloudSyncConfig, float64, error) {
	if userID <= 0 {
		return cloudSyncSpaceContext{}, nil, CloudSyncConfig{}, 0, newCloudSyncError(http.StatusUnauthorized, "unauthorized", "未登录或凭证无效")
	}
	if model.DB == nil {
		return cloudSyncSpaceContext{}, nil, CloudSyncConfig{}, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "数据库服务暂不可用")
	}
	store := GetCloudSyncBlobStore()
	cfg := GetCloudSyncConfig()
	if (store == nil && GetGlobalCloudSyncCOSStore() == nil) || cfg.EffectiveAccessMode() == CloudSyncAccessModeDisabled {
		return cloudSyncSpaceContext{}, nil, cfg, 0, newCloudSyncError(http.StatusServiceUnavailable, "media_service_disabled", "云端媒体处理服务尚未启用")
	}
	if !cfg.IsUserAllowed(userID) {
		return cloudSyncSpaceContext{}, nil, cfg, 0, newCloudSyncError(http.StatusForbidden, "sync_beta_restricted", "当前账号暂无权使用云端媒体处理")
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return cloudSyncSpaceContext{}, nil, cfg, 0, err
	}
	if !space.WebAccessEnabled {
		return space, store, cfg, 0, newCloudSyncError(http.StatusForbidden, "web_membership_required", "当前套餐暂未开通云端媒体处理权益，请升级支持网页版的套餐")
	}
	if !space.CanWrite {
		return space, store, cfg, 0, newCloudSyncError(http.StatusForbidden, "web_membership_required", "当前空间会员状态不允许发起媒体处理")
	}
	allowance := float64(max(0, space.MonthlyCloudExportMinutes))
	return space, store, cfg, allowance, nil
}

func buildMPSRuntimeConfigFromChannel(chosen *model.Channel) (BeefTVMediaMPSRuntimeConfig, error) {
	return buildMPSRuntimeConfigFromChannelForBackend(chosen, model.CloudSyncStorageBackendCOS, "", "")
}

func buildMPSRuntimeConfigFromChannelForBackend(chosen *model.Channel, storageBackend, overrideRegion, overrideBucket string) (BeefTVMediaMPSRuntimeConfig, error) {
	if normalizeCloudSyncStorageBackend(storageBackend) == model.CloudSyncStorageBackendCOSGlobal {
		for _, name := range []string{"BEEFTV_GLOBAL_MPS_SECRET_ID", "BEEFTV_GLOBAL_MPS_SECRET_KEY"} {
			if strings.TrimSpace(os.Getenv(name)) != "" {
				return BeefTVMediaMPSRuntimeConfig{}, fmt.Errorf("%s must not be set; provide %s_FILE instead", name, name)
			}
		}
		region := strings.TrimSpace(overrideRegion)
		bucket := strings.TrimSpace(overrideBucket)
		if region == "" || bucket == "" {
			if globalCOS, ok := GetGlobalCloudSyncCOSStore().(*COSCloudSyncStore); ok && globalCOS != nil {
				if region == "" {
					region = globalCOS.Region()
				}
				if bucket == "" {
					bucket = globalCOS.Bucket()
				}
			}
		}
		if !cosGlobalRegion.MatchString(region) || !cosVideoBucket.MatchString(bucket) {
			return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_storage_unavailable", "海外云同步 COS 存储桶未配置")
		}

		sidFile := strings.TrimSpace(os.Getenv("BEEFTV_GLOBAL_MPS_SECRET_ID_FILE"))
		skeyFile := strings.TrimSpace(os.Getenv("BEEFTV_GLOBAL_MPS_SECRET_KEY_FILE"))
		globalProxy := strings.TrimSpace(os.Getenv("BEEFTV_GLOBAL_MPS_PROXY"))
		if sidFile != "" || skeyFile != "" {
			if sidFile == "" || skeyFile == "" {
				return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_channel_unavailable", "海外腾讯 MPS 凭证文件配置不完整")
			}
			sid, err := common.ReadRestrictedSingleLineSecretFile("BEEFTV_GLOBAL_MPS_SECRET_ID", "BEEFTV_GLOBAL_MPS_SECRET_ID_FILE")
			if err != nil {
				return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_channel_unavailable", "海外腾讯 MPS SecretId 文件读取失败")
			}
			skey, err := common.ReadRestrictedSingleLineSecretFile("BEEFTV_GLOBAL_MPS_SECRET_KEY", "BEEFTV_GLOBAL_MPS_SECRET_KEY_FILE")
			if err != nil {
				return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_channel_unavailable", "海外腾讯 MPS SecretKey 文件读取失败")
			}
			selectedKey := fmt.Sprintf("mps|%s|%s|%s|%s", region, bucket, sid, skey)
			if _, _, parseErr := tencentmps.ParseCredential(selectedKey); parseErr != nil {
				return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_channel_unavailable", "海外腾讯 MPS 凭证格式无效")
			}
			endpoint := tencentmps.ResolveEndpoint(strings.TrimSpace(os.Getenv("BEEFTV_GLOBAL_MPS_ENDPOINT")))
			return BeefTVMediaMPSRuntimeConfig{
				ChannelID:  0,
				Endpoint:   endpoint,
				ChannelKey: selectedKey,
				Region:     region,
				Bucket:     bucket,
				Proxy:      globalProxy,
			}, nil
		}

		// Same-account fallback: reuse the enabled domestic tencent-mps-media channel.
		if chosen == nil {
			return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_channel_unavailable", "腾讯 MPS 媒体处理渠道未配置")
		}
		keys := chosen.GetKeys()
		if len(keys) == 0 && strings.TrimSpace(chosen.Key) != "" {
			keys = []string{chosen.Key}
		}
		var selectedKey string
		for _, k := range keys {
			if _, _, err := tencentmps.ParseCredential(k); err != nil {
				continue
			}
			selectedKey = k
			break
		}
		if selectedKey == "" {
			return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_channel_unavailable", "腾讯 MPS 渠道凭证格式无效")
		}
		endpoint := tencentmps.ResolveEndpoint(chosen.GetBaseURL())
		if globalEP := strings.TrimSpace(os.Getenv("BEEFTV_GLOBAL_MPS_ENDPOINT")); globalEP != "" {
			endpoint = tencentmps.ResolveEndpoint(globalEP)
		}
		proxy := chosen.GetSetting().Proxy
		if globalProxy != "" {
			proxy = globalProxy
		}
		return BeefTVMediaMPSRuntimeConfig{
			ChannelID:  chosen.Id,
			Endpoint:   endpoint,
			ChannelKey: selectedKey,
			Region:     region,
			Bucket:     bucket,
			Proxy:      proxy,
		}, nil
	}

	if chosen == nil {
		return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_channel_unavailable", "腾讯 MPS 媒体处理渠道未配置")
	}
	keys := chosen.GetKeys()
	if len(keys) == 0 && strings.TrimSpace(chosen.Key) != "" {
		keys = []string{chosen.Key}
	}
	var selectedKey string
	var storageRegion, storageBucket string
	for _, k := range keys {
		if _, _, err := tencentmps.ParseCredential(k); err != nil {
			continue
		}
		selectedKey = k
		if r, b, _, _, sErr := tencentmps.ParseStorage(k); sErr == nil {
			storageRegion = r
			storageBucket = b
		}
		break
	}
	if selectedKey == "" {
		return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_channel_unavailable", "腾讯 MPS 渠道凭证格式无效")
	}

	syncBucket := strings.TrimSpace(os.Getenv("SYNC_COS_BUCKET"))
	syncRegion := strings.TrimSpace(os.Getenv("SYNC_COS_REGION"))
	region := syncRegion
	bucket := syncBucket
	if region == "" {
		region = storageRegion
	}
	if bucket == "" {
		bucket = storageBucket
	}
	if !tencentmps.ValidDNSLabel(region) || !tencentmps.ValidDNSLabel(bucket) {
		return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_storage_unavailable", "云同步 COS 存储桶未配置")
	}
	return BeefTVMediaMPSRuntimeConfig{
		ChannelID:  chosen.Id,
		Endpoint:   tencentmps.ResolveEndpoint(chosen.GetBaseURL()),
		ChannelKey: selectedKey,
		Region:     region,
		Bucket:     bucket,
		Proxy:      chosen.GetSetting().Proxy,
	}, nil
}

func resolveBeefTVMediaMPSConfigForChannel(ctx context.Context, channelID int) (BeefTVMediaMPSRuntimeConfig, error) {
	return resolveBeefTVMediaMPSConfigForChannelAndBackend(ctx, channelID, model.CloudSyncStorageBackendCOS, "", "")
}

func resolveBeefTVMediaMPSConfigForChannelAndBackend(ctx context.Context, channelID int, storageBackend, overrideRegion, overrideBucket string) (BeefTVMediaMPSRuntimeConfig, error) {
	if channelID <= 0 {
		return resolveBeefTVMediaMPSConfigForBackend(ctx, storageBackend, overrideRegion, overrideBucket)
	}
	ch, err := model.CacheGetChannel(channelID)
	if err != nil || ch == nil {
		ch, err = model.GetChannelById(channelID, true)
	}
	if err != nil || ch == nil || ch.Type != constant.ChannelTypeTencent {
		return BeefTVMediaMPSRuntimeConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "mps_channel_unavailable", "原任务关联的腾讯 MPS 渠道已不可用")
	}
	return buildMPSRuntimeConfigFromChannelForBackend(ch, storageBackend, overrideRegion, overrideBucket)
}

func resolveBeefTVMediaMPSConfig(ctx context.Context) (BeefTVMediaMPSRuntimeConfig, error) {
	return resolveBeefTVMediaMPSConfigForBackend(ctx, model.CloudSyncStorageBackendCOS, "", "")
}

func resolveBeefTVMediaMPSConfigForBackend(ctx context.Context, storageBackend, overrideRegion, overrideBucket string) (BeefTVMediaMPSRuntimeConfig, error) {
	var chosen *model.Channel
	for _, chID := range model.GetEnabledChannelIDsForAbility(EnterpriseUserGroup, "tencent-mps-media", constant.ChannelTypeTencent) {
		ch, err := model.CacheGetChannel(chID)
		if err != nil || ch == nil {
			ch, err = model.GetChannelById(chID, true)
		}
		if err == nil && ch != nil && ch.Type == constant.ChannelTypeTencent && ch.Status == common.ChannelStatusEnabled {
			chosen = ch
			break
		}
	}
	if chosen == nil && model.DB != nil {
		var channels []model.Channel
		if err := model.DB.WithContext(ctx).
			Where("type = ? AND status = ? AND (cooldown_until = 0 OR cooldown_until IS NULL OR cooldown_until <= ?)",
				constant.ChannelTypeTencent, common.ChannelStatusEnabled, common.GetTimestamp()).
			Order("priority DESC, id ASC").
			Limit(20).
			Find(&channels).Error; err == nil {
			for i := range channels {
				keys := channels[i].GetKeys()
				if len(keys) == 0 && strings.TrimSpace(channels[i].Key) != "" {
					keys = []string{channels[i].Key}
				}
				for _, k := range keys {
					if strings.HasPrefix(strings.TrimSpace(k), "mps|") {
						if _, _, parseErr := tencentmps.ParseCredential(k); parseErr == nil {
							chosen = &channels[i]
							break
						}
					}
				}
				if chosen != nil {
					break
				}
			}
		}
	}
	return buildMPSRuntimeConfigFromChannelForBackend(chosen, storageBackend, overrideRegion, overrideBucket)
}

// ---------------------------------------------------------------------------
// Zero-SSRF Blob Lookup & Output Store Wrappers
// ---------------------------------------------------------------------------

func resolveVerifiedSpaceBlobs(ctx context.Context, space cloudSyncSpaceContext, rawSHAs []string) (map[string]model.CloudSyncBlob, string, error) {
	if len(rawSHAs) == 0 {
		return nil, "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "缺少输入素材 sha256")
	}
	seen := make(map[string]struct{}, len(rawSHAs))
	shas := make([]string, 0, len(rawSHAs))
	for _, raw := range rawSHAs {
		s := strings.ToLower(strings.TrimSpace(raw))
		if !cloudSyncSHA256Regex.MatchString(s) {
			return nil, "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "输入素材必须为合法的 sha256 摘要")
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			shas = append(shas, s)
		}
	}

	var rows []model.CloudSyncBlob
	if err := model.DB.WithContext(ctx).
		Where("team_id = ? AND user_id = ? AND status = ? AND sha256 IN ?", space.TeamID, space.OwnerUserID, model.CloudSyncBlobStatusReady, shas).
		Find(&rows).Error; err != nil {
		return nil, "", newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "查询云端素材失败")
	}
	bySHA := make(map[string]model.CloudSyncBlob, len(rows))
	expectedPrefix := space.objectPrefix()
	resolvedBackend := ""
	for _, r := range rows {
		if !strings.HasPrefix(r.ObjectKey, expectedPrefix) || !IsValidCloudSyncObjectKey(r.ObjectKey) {
			return nil, "", newCloudSyncError(http.StatusForbidden, "sync_access_denied", "无权访问该素材对象")
		}
		backend := normalizeCloudSyncStorageBackend(r.StorageBackend)
		if backend == model.CloudSyncStorageBackendR2 {
			return nil, "", newCloudSyncError(http.StatusNotImplemented, "media_storage_unsupported", "Cloud media processing is not yet supported for global R2 media blobs.")
		}
		if resolvedBackend == "" {
			resolvedBackend = backend
		} else if resolvedBackend != backend {
			return nil, "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "Input media blobs must belong to the same storage region")
		}
		bySHA[r.SHA256] = r
	}

	var missing []string
	for _, sha := range shas {
		if _, ok := bySHA[sha]; !ok {
			missing = append(missing, sha)
		}
	}
	if len(missing) > 0 {
		var crossSpaceCount int64
		if err := model.DB.WithContext(ctx).
			Model(&model.CloudSyncBlob{}).
			Where("status = ? AND sha256 IN ?", model.CloudSyncBlobStatusReady, missing).
			Count(&crossSpaceCount).Error; err == nil && crossSpaceCount > 0 {
			return nil, "", newCloudSyncError(http.StatusForbidden, "sync_access_denied", "无权访问其他空间的素材对象")
		}
		sort.Strings(missing)
		return nil, "", &CloudSyncError{
			HTTPStatus:    http.StatusNotFound,
			Code:          "sync_blob_not_found",
			Message:       "输入素材不存在或尚未完成上传确认",
			MissingSHA256: missing,
			Data:          map[string]any{"missing_sha256s": missing},
		}
	}
	if resolvedBackend == "" {
		resolvedBackend = model.CloudSyncStorageBackendCOS
	}
	return bySHA, resolvedBackend, nil
}

func isValidBeefTVMediaOutputKey(objectKey string) bool {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	return !strings.Contains(clean, "..") && beefTVMediaOutputKeyRegex.MatchString(clean)
}

func headMediaOutputObject(ctx context.Context, store CloudSyncBlobStore, objectKey string) (bool, int64, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !isValidBeefTVMediaOutputKey(clean) {
		return false, 0, errors.New("invalid MPS output object key")
	}
	if store == nil {
		return false, 0, errors.New("cloud sync storage is not configured")
	}
	if cosStore, ok := store.(*COSCloudSyncStore); ok {
		if cosStore == nil || cosStore.api == nil || cosStore.bucket == "" {
			return false, 0, errors.New("cloud sync storage is not configured")
		}
		out, err := cosStore.api.HeadObject(ctx, &s3.HeadObjectInput{
			Bucket: aws.String(cosStore.bucket),
			Key:    aws.String(clean),
		})
		if err != nil {
			if isCloudSyncObjectNotFound(err) {
				return false, 0, nil
			}
			return false, 0, classifyObjectStoreError(err)
		}
		var size int64
		if out != nil && out.ContentLength != nil {
			size = *out.ContentLength
		}
		return true, size, nil
	}
	return store.HeadObject(ctx, clean)
}

func presignMediaOutputGet(ctx context.Context, store CloudSyncBlobStore, objectKey string, ttl time.Duration) (string, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !isValidBeefTVMediaOutputKey(clean) {
		return "", errors.New("invalid MPS output object key")
	}
	if ttl <= 0 {
		ttl = beefTVMediaPresignTTL
	}
	if store == nil {
		return "", errors.New("cloud sync storage is not configured")
	}
	if cosStore, ok := store.(*COSCloudSyncStore); ok {
		if cosStore == nil || cosStore.presigner == nil || cosStore.bucket == "" {
			return "", errors.New("cloud sync storage is not configured")
		}
		req, err := cosStore.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
			Bucket:                     aws.String(cosStore.bucket),
			Key:                        aws.String(clean),
			ResponseContentDisposition: aws.String("attachment"),
		}, func(o *s3.PresignOptions) {
			o.Expires = ttl
		})
		if err != nil {
			return "", classifyObjectStoreError(err)
		}
		if req == nil || strings.TrimSpace(req.URL) == "" {
			return "", errors.New("presigned download returned empty url")
		}
		return req.URL, nil
	}
	return store.PresignGet(ctx, clean, ttl)
}

// HeadBeefTVMediaOutputObject checks whether a validated sync/mps-out/v1/... object exists and returns its byte size.
func HeadBeefTVMediaOutputObject(ctx context.Context, store CloudSyncBlobStore, objectKey string) (bool, int64, error) {
	return headMediaOutputObject(ctx, store, objectKey)
}

// DeleteBeefTVMediaOutputObject removes a validated sync/mps-out/v1/... object idempotently.
func DeleteBeefTVMediaOutputObject(ctx context.Context, store CloudSyncBlobStore, objectKey string) error {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !isValidBeefTVMediaOutputKey(clean) {
		return errors.New("invalid MPS output object key")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if store == nil {
		return errors.New("cloud sync storage is not configured")
	}
	if cosStore, ok := store.(*COSCloudSyncStore); ok {
		if cosStore == nil || cosStore.api == nil || cosStore.bucket == "" {
			return errors.New("cloud sync storage is not configured")
		}
		_, err := cosStore.api.DeleteObject(ctx, &s3.DeleteObjectInput{
			Bucket: aws.String(cosStore.bucket),
			Key:    aws.String(clean),
		})
		if err != nil {
			if isCloudSyncObjectNotFound(err) {
				return nil
			}
			return classifyObjectStoreError(err)
		}
		return nil
	}
	return store.DeleteObject(ctx, clean)
}

type mediaOutputReader interface {
	ReadObject(ctx context.Context, objectKey string) ([]byte, error)
}

func readMediaOutputSubtitle(ctx context.Context, store CloudSyncBlobStore, objectKey string) ([]byte, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !isValidBeefTVMediaOutputKey(clean) {
		return nil, errors.New("invalid MPS subtitle object key")
	}
	if reader, ok := store.(mediaOutputReader); ok {
		data, err := reader.ReadObject(ctx, clean)
		if err != nil {
			return nil, err
		}
		if len(data) > beefTVMediaSubtitleReadCap {
			return nil, errors.New("subtitle object exceeds maximum size")
		}
		return data, nil
	}
	signedURL, err := presignMediaOutputGet(ctx, store, clean, 5*time.Minute)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(signedURL)
	if err != nil || (parsed.Scheme != "https" && !isLoopbackURL(parsed)) {
		return nil, errors.New("subtitle download URL must be HTTPS")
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
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("subtitle object GET HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, beefTVMediaSubtitleReadCap+1))
	if err != nil {
		return nil, err
	}
	if len(data) > beefTVMediaSubtitleReadCap {
		return nil, errors.New("subtitle object exceeds maximum size")
	}
	return data, nil
}

func isLoopbackURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	h := u.Hostname()
	return u.Scheme == "http" && (h == "127.0.0.1" || h == "localhost" || h == "::1")
}

// ---------------------------------------------------------------------------
// Billing & Quota Math
// ---------------------------------------------------------------------------

func durationSecondsToMinutes(seconds float64) float64 {
	billable := math.Max(1.0, seconds)
	return math.Round((billable/60.0)*1e6) / 1e6
}

func currencyAmountToQuota(amount float64) int64 {
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0
	}
	unit := common.QuotaPerUnit
	if unit <= 0 {
		unit = 500_000
	}
	q := int64(common.QuotaRound(amount * unit))
	if q == 0 && amount > 0 {
		return 1
	}
	return q
}

func cnyToEnterpriseQuota(cny float64) int64 {
	return currencyAmountToQuota(cny)
}

func mediaRateForOpAndMarket(op, quality, walletMarket string) float64 {
	isGlobal := strings.EqualFold(strings.TrimSpace(walletMarket), model.WalletMarketGlobal)
	switch op {
	case model.BeefTVMediaOpCompose:
		if quality == model.BeefTVMediaQualityTopSpeed {
			if isGlobal {
				return BeefTVMediaComposeTopSpeedUSDPerMin
			}
			return BeefTVMediaComposeTopSpeedCNYPerMin
		}
		if isGlobal {
			return BeefTVMediaComposeStandardUSDPerMin
		}
		return BeefTVMediaComposeStandardCNYPerMin
	case model.BeefTVMediaOpTranscribe:
		if isGlobal {
			return BeefTVMediaTranscribeUSDPerMin
		}
		return BeefTVMediaTranscribeCNYPerMin
	default:
		if isGlobal {
			return BeefTVMediaEditUSDPerMin
		}
		return BeefTVMediaEditCNYPerMin
	}
}

func validateBeefTVMediaRequestID(raw string) (*string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if len(trimmed) > beefTVMediaMaxRequestIDLen {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", fmt.Sprintf("request_id 长度不能超过 %d 字节", beefTVMediaMaxRequestIDLen))
	}
	return &trimmed, nil
}

func computeRequestFingerprint(operation string, payload any) string {
	raw, _ := json.Marshal(struct {
		Op      string `json:"op"`
		Payload any    `json:"payload"`
	}{Op: operation, Payload: payload})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func resolveOutputNameOrDefault(raw, fallback string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback, nil
	}
	if !tencentmps.ValidOutputFilename(trimmed) {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "output_name 仅支持字母、数字、下划线和连字符，长度 1-64 位")
	}
	return trimmed, nil
}

func mimeTypeForPath(objectKey string) string {
	lower := strings.ToLower(objectKey)
	switch {
	case strings.HasSuffix(lower, ".mp4"):
		return "video/mp4"
	case strings.HasSuffix(lower, ".mov"):
		return "video/quicktime"
	case strings.HasSuffix(lower, ".mp3"):
		return "audio/mpeg"
	case strings.HasSuffix(lower, ".aac"):
		return "audio/aac"
	case strings.HasSuffix(lower, ".srt"):
		return "application/x-subrip"
	case strings.HasSuffix(lower, ".vtt"):
		return "text/vtt"
	default:
		return "application/octet-stream"
	}
}

// ---------------------------------------------------------------------------
// Prehold, Commit, Refund, Settle Transactions
// ---------------------------------------------------------------------------

type mediaPreholdParams struct {
	UserID       int
	Space        cloudSyncSpaceContext
	AllowanceMin float64
	RequestID    *string
	Operation    string
	Quality      string
	EstSeconds   float64
	RateCNY      float64
	Meta         beefTVMediaJobMeta
}

func preholdBeefTVMediaJob(ctx context.Context, p mediaPreholdParams) (*model.BeefTVMediaJob, bool, error) {
	scopeType := mediaScopeType(p.Space)
	scopeID := mediaScopeID(p.Space)
	nowTime := cloudSyncNow()
	now := nowTime.Unix()
	billingMonth := model.BeefTVBillingMonthCST(nowTime)
	estMinutes := durationSecondsToMinutes(p.EstSeconds)

	unlock := acquireCloudSyncSpaceSQLiteLock(p.Space)
	defer unlock()

	var job model.BeefTVMediaJob
	var replayed bool

	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if p.RequestID != nil {
			var existing model.BeefTVMediaJob
			findErr := model.BeefTVMediaForUpdateTx(tx).
				Where("scope_type = ? AND scope_id = ? AND request_id = ?", scopeType, scopeID, *p.RequestID).
				First(&existing).Error
			if findErr == nil {
				var existingMeta beefTVMediaJobMeta
				_ = json.Unmarshal([]byte(existing.InputSummaryJSON), &existingMeta)
				if existing.Operation != p.Operation || (existingMeta.RequestFingerprint != "" && existingMeta.RequestFingerprint != p.Meta.RequestFingerprint) {
					return newCloudSyncError(http.StatusConflict, "idempotency_conflict", "相同的 request_id 不允许用于不同的请求参数")
				}
				job = existing
				replayed = true
				return nil
			} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}
		}

		// Ensure usage row exists, then lock it exclusively.
		usageSeed := model.BeefTVMediaMonthlyUsage{
			ScopeType:  scopeType,
			ScopeID:    scopeID,
			UsageMonth: billingMonth,
			UpdatedAt:  now,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "scope_type"}, {Name: "scope_id"}, {Name: "usage_month"}},
			DoNothing: true,
		}).Create(&usageSeed).Error; err != nil {
			return err
		}

		var usage model.BeefTVMediaMonthlyUsage
		if err := model.BeefTVMediaForUpdateTx(tx).
			Where("scope_type = ? AND scope_id = ? AND usage_month = ?", scopeType, scopeID, billingMonth).
			First(&usage).Error; err != nil {
			return err
		}

		remainingIncluded := math.Max(0, p.AllowanceMin-usage.IncludedMinutesUsed)
		includedUsed := math.Min(estMinutes, remainingIncluded)
		includedUsed = math.Round(includedUsed*1e6) / 1e6
		overageMin := math.Max(0, estMinutes-includedUsed)
		overageMin = math.Round(overageMin*1e6) / 1e6
		walletMarket := p.Meta.effectiveWalletMarket()
		effectiveRate := p.RateCNY
		if walletMarket == model.WalletMarketGlobal {
			if p.Meta.RateUSDPerMin <= 0 {
				return newCloudSyncError(http.StatusInternalServerError, "media_billing_error", "海外媒体处理美元单价未配置")
			}
			effectiveRate = p.Meta.RateUSDPerMin
		}
		preholdQuota := currencyAmountToQuota(overageMin * effectiveRate)

		if preholdQuota > 0 {
			if p.Space.TeamID > 0 {
				if _, decErr := model.DecreaseTeamQuotaStrictWithDB(tx, p.Space.TeamID, p.UserID, preholdQuota, nowTime); decErr != nil {
					return mapBillingDebitError(decErr)
				}
			} else {
				if decErr := model.DecreaseUserQuotaStrictForMarketWithDB(tx, p.UserID, walletMarket, int(preholdQuota)); decErr != nil {
					return mapBillingDebitError(decErr)
				}
			}
		}

		if includedUsed > 0 || overageMin > 0 {
			if err := tx.Model(&model.BeefTVMediaMonthlyUsage{}).
				Where("id = ?", usage.ID).
				Updates(map[string]any{
					"included_minutes_used": usage.IncludedMinutesUsed + includedUsed,
					"overage_minutes_used":  usage.OverageMinutesUsed + overageMin,
					"updated_at":            now,
				}).Error; err != nil {
				return err
			}
		}

		pubID, idErr := model.GenerateBeefTVMediaJobPublicID()
		if idErr != nil {
			return idErr
		}
		meta := p.Meta
		meta.OverageMinutesPre = overageMin
		metaBytes, _ := json.Marshal(meta)

		job = model.BeefTVMediaJob{
			PublicID:            pubID,
			UserID:              p.UserID,
			TeamID:              p.Space.TeamID,
			ScopeType:           scopeType,
			ScopeID:             scopeID,
			RequestID:           p.RequestID,
			Operation:           p.Operation,
			Quality:             p.Quality,
			Status:              model.BeefTVMediaStatusQueued,
			ChannelID:           meta.ChannelID,
			BillingMonth:        billingMonth,
			InputSummaryJSON:    string(metaBytes),
			OutputBlobsJSON:     "[]",
			TranscriptJSON:      "null",
			EstimatedMinutes:    estMinutes,
			IncludedMinutesUsed: includedUsed,
			PreholdQuota:        preholdQuota,
			BillingSettled:      false,
			CreatedAt:           now,
			UpdatedAt:           now,
		}
		if err := tx.Create(&job).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		// Handle concurrent unique constraint collision on ux_btv_media_job_req.
		if p.RequestID != nil && isDuplicateKeyError(err) {
			var existing model.BeefTVMediaJob
			if findErr := model.DB.WithContext(ctx).
				Where("scope_type = ? AND scope_id = ? AND request_id = ?", scopeType, scopeID, *p.RequestID).
				First(&existing).Error; findErr == nil {
				var existingMeta beefTVMediaJobMeta
				_ = json.Unmarshal([]byte(existing.InputSummaryJSON), &existingMeta)
				if existing.Operation != p.Operation || (existingMeta.RequestFingerprint != "" && existingMeta.RequestFingerprint != p.Meta.RequestFingerprint) {
					return nil, false, newCloudSyncError(http.StatusConflict, "idempotency_conflict", "相同的 request_id 不允许用于不同的请求参数")
				}
				return &existing, true, nil
			}
		}
		var syncErr *CloudSyncError
		if errors.As(err, &syncErr) {
			return nil, false, syncErr
		}
		return nil, false, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "创建媒体处理任务失败")
	}
	return &job, replayed, nil
}

func mapBillingDebitError(err error) error {
	switch {
	case errors.Is(err, model.ErrInsufficientWalletQuota),
		errors.Is(err, model.ErrBeefTVTeamQuotaInsufficient):
		return newCloudSyncError(http.StatusPaymentRequired, "insufficient_quota", "算力余额不足，请先充值后再试")
	case errors.Is(err, model.ErrBeefTVTeamMemberLimitExceeded):
		return newCloudSyncError(http.StatusPaymentRequired, "team_member_limit_exceeded", "已达到你在当前团队的消费限额")
	case errors.Is(err, model.ErrBeefTVTeamMemberFrozen),
		errors.Is(err, model.ErrBeefTVTeamMemberNotFound),
		errors.Is(err, model.ErrBeefTVTeamInactive):
		return newCloudSyncError(http.StatusForbidden, "sync_team_access_denied", err.Error())
	default:
		return newCloudSyncError(http.StatusInternalServerError, "media_billing_error", "扣减预占算力失败")
	}
}

func isDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "unique constraint") || strings.Contains(lower, "duplicate key") || strings.Contains(lower, "duplicate entry")
}

func markJobSubmitted(ctx context.Context, jobID int64, primaryTaskID string, meta beefTVMediaJobMeta) error {
	detachCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), beefTVMediaDetachedTimeout)
	defer cancel()

	metaBytes, _ := json.Marshal(meta)
	now := cloudSyncNow().Unix()
	res := model.DB.WithContext(detachCtx).Model(&model.BeefTVMediaJob{}).
		Where("id = ? AND status = ?", jobID, model.BeefTVMediaStatusQueued).
		Updates(map[string]any{
			"status":             model.BeefTVMediaStatusProcessing,
			"mps_task_id":        primaryTaskID,
			"input_summary_json": string(metaBytes),
			"updated_at":         now,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("markJobSubmitted affected %d rows for job %d", res.RowsAffected, jobID)
	}
	return nil
}

func failAndRefundBeefTVMediaJob(ctx context.Context, space cloudSyncSpaceContext, jobRowID int64, errCode, errMsg string) (*model.BeefTVMediaJob, error) {
	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	defer unlock()

	detachCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), beefTVMediaDetachedTimeout)
	defer cancel()

	nowTime := cloudSyncNow()
	now := nowTime.Unix()
	var updated model.BeefTVMediaJob

	err := model.DB.WithContext(detachCtx).Transaction(func(tx *gorm.DB) error {
		var job model.BeefTVMediaJob
		if err := model.BeefTVMediaForUpdateTx(tx).First(&job, jobRowID).Error; err != nil {
			return err
		}
		if job.BillingSettled || job.Status == model.BeefTVMediaStatusSucceeded || job.Status == model.BeefTVMediaStatusFailed {
			updated = job
			return nil
		}

		var meta beefTVMediaJobMeta
		_ = json.Unmarshal([]byte(job.InputSummaryJSON), &meta)
		overagePre := meta.OverageMinutesPre
		if overagePre <= 0 && job.EstimatedMinutes > job.IncludedMinutesUsed {
			overagePre = math.Round((job.EstimatedMinutes-job.IncludedMinutesUsed)*1e6) / 1e6
		}

		var usage model.BeefTVMediaMonthlyUsage
		findErr := model.BeefTVMediaForUpdateTx(tx).
			Where("scope_type = ? AND scope_id = ? AND usage_month = ?", job.ScopeType, job.ScopeID, job.BillingMonth).
			First(&usage).Error
		if findErr == nil {
			nextInc := math.Max(0, math.Round((usage.IncludedMinutesUsed-job.IncludedMinutesUsed)*1e6)/1e6)
			nextOvg := math.Max(0, math.Round((usage.OverageMinutesUsed-overagePre)*1e6)/1e6)
			if err := tx.Model(&model.BeefTVMediaMonthlyUsage{}).Where("id = ?", usage.ID).Updates(map[string]any{
				"included_minutes_used": nextInc,
				"overage_minutes_used":  nextOvg,
				"updated_at":            now,
			}).Error; err != nil {
				return err
			}
		} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}

		if job.PreholdQuota > 0 {
			if job.TeamID > 0 {
				if err := model.RefundTeamQuotaWithDB(tx, job.TeamID, job.UserID, job.PreholdQuota, job.BillingMonth, true, nowTime); err != nil {
					return err
				}
			} else {
				if err := model.IncreaseUserQuotaForMarketWithDB(tx, job.UserID, meta.effectiveWalletMarket(), int(job.PreholdQuota)); err != nil {
					return err
				}
			}
		}

		if err := tx.Model(&model.BeefTVMediaJob{}).Where("id = ? AND billing_settled = ?", job.ID, false).Updates(map[string]any{
			"status":                model.BeefTVMediaStatusFailed,
			"included_minutes_used": 0.0,
			"settled_quota":         int64(0),
			"billing_settled":       true,
			"error_code":            truncateUTF8Bytes(strings.TrimSpace(errCode), 64),
			"error_message":         truncateUTF8Bytes(strings.TrimSpace(errMsg), 512),
			"updated_at":            now,
			"completed_at":          now,
		}).Error; err != nil {
			return err
		}
		return tx.First(&updated, job.ID).Error
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func settleSucceededBeefTVMediaJob(
	ctx context.Context,
	space cloudSyncSpaceContext,
	allowanceMin float64,
	jobRowID int64,
	actualSeconds float64,
	outputs []BeefTVMediaOutputBlob,
	transcript *tencentmps.TranscriptResult,
) (*model.BeefTVMediaJob, error) {
	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	defer unlock()

	detachCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), beefTVMediaDetachedTimeout)
	defer cancel()

	nowTime := cloudSyncNow()
	now := nowTime.Unix()
	var updated model.BeefTVMediaJob

	err := model.DB.WithContext(detachCtx).Transaction(func(tx *gorm.DB) error {
		var job model.BeefTVMediaJob
		if err := model.BeefTVMediaForUpdateTx(tx).First(&job, jobRowID).Error; err != nil {
			return err
		}
		if job.BillingSettled || job.Status == model.BeefTVMediaStatusSucceeded || job.Status == model.BeefTVMediaStatusFailed {
			updated = job
			return nil
		}

		var meta beefTVMediaJobMeta
		_ = json.Unmarshal([]byte(job.InputSummaryJSON), &meta)
		actualMinutes := job.EstimatedMinutes
		if actualSeconds > 0 && !math.IsNaN(actualSeconds) && !math.IsInf(actualSeconds, 0) {
			actualMinutes = durationSecondsToMinutes(actualSeconds)
		}

		prevInc := job.IncludedMinutesUsed
		prevOvg := meta.OverageMinutesPre
		if prevOvg <= 0 && job.EstimatedMinutes > prevInc {
			prevOvg = math.Round((job.EstimatedMinutes-prevInc)*1e6) / 1e6
		}

		var usage model.BeefTVMediaMonthlyUsage
		usageErr := model.BeefTVMediaForUpdateTx(tx).
			Where("scope_type = ? AND scope_id = ? AND usage_month = ?", job.ScopeType, job.ScopeID, job.BillingMonth).
			First(&usage).Error
		if usageErr != nil && !errors.Is(usageErr, gorm.ErrRecordNotFound) {
			return usageErr
		}

		var newInc, newOvg float64
		if actualMinutes <= job.EstimatedMinutes {
			if actualMinutes <= prevInc {
				newInc = actualMinutes
				newOvg = 0
			} else {
				newInc = prevInc
				newOvg = math.Round((actualMinutes-prevInc)*1e6) / 1e6
			}
		} else {
			extraMin := math.Round((actualMinutes-job.EstimatedMinutes)*1e6) / 1e6
			availIncluded := math.Max(0, allowanceMin-usage.IncludedMinutesUsed)
			extraInc := math.Min(extraMin, availIncluded)
			extraInc = math.Round(extraInc*1e6) / 1e6
			extraOvg := math.Max(0, math.Round((extraMin-extraInc)*1e6)/1e6)
			newInc = math.Round((prevInc+extraInc)*1e6) / 1e6
			newOvg = math.Round((prevOvg+extraOvg)*1e6) / 1e6
		}

		walletMarket := meta.effectiveWalletMarket()
		ratePerMin := meta.effectiveRatePerMin()
		if walletMarket == model.WalletMarketGlobal && ratePerMin <= 0 {
			return newCloudSyncError(http.StatusInternalServerError, "media_billing_error", "海外媒体处理美元单价未配置")
		}
		settledQuota := currencyAmountToQuota(newOvg * ratePerMin)
		deltaQuota := settledQuota - job.PreholdQuota
		if deltaQuota < 0 {
			refund := -deltaQuota
			if job.TeamID > 0 {
				if err := model.RefundTeamQuotaWithDB(tx, job.TeamID, job.UserID, refund, job.BillingMonth, false, nowTime); err != nil {
					return err
				}
			} else {
				if err := model.IncreaseUserQuotaForMarketWithDB(tx, job.UserID, walletMarket, int(refund)); err != nil {
					return err
				}
			}
		} else if deltaQuota > 0 {
			if job.TeamID > 0 {
				if err := model.AdjustTeamQuotaSettlementWithDB(tx, job.TeamID, job.UserID, deltaQuota, job.BillingMonth, 0, nowTime); err != nil {
					return err
				}
			} else {
				if err := model.DecreaseUserQuotaForMarketWithDB(tx, job.UserID, walletMarket, int(deltaQuota)); err != nil {
					return err
				}
			}
		}

		if usage.ID > 0 {
			nextInc := math.Max(0, math.Round((usage.IncludedMinutesUsed+(newInc-prevInc))*1e6)/1e6)
			nextOvg := math.Max(0, math.Round((usage.OverageMinutesUsed+(newOvg-prevOvg))*1e6)/1e6)
			if err := tx.Model(&model.BeefTVMediaMonthlyUsage{}).Where("id = ?", usage.ID).Updates(map[string]any{
				"included_minutes_used": nextInc,
				"overage_minutes_used":  nextOvg,
				"updated_at":            now,
			}).Error; err != nil {
				return err
			}
		}

		storedBlobs := make([]BeefTVMediaOutputBlob, len(outputs))
		for i, o := range outputs {
			o.DownloadURL = ""
			o.ExpiresAt = 0
			storedBlobs[i] = o
		}
		blobsBytes, _ := json.Marshal(storedBlobs)
		transcriptRaw := "null"
		if transcript != nil {
			tb, _ := json.Marshal(transcript)
			transcriptRaw = string(tb)
		}

		if err := tx.Model(&model.BeefTVMediaJob{}).Where("id = ? AND billing_settled = ?", job.ID, false).Updates(map[string]any{
			"status":                model.BeefTVMediaStatusSucceeded,
			"actual_minutes":        actualMinutes,
			"included_minutes_used": newInc,
			"settled_quota":         settledQuota,
			"billing_settled":       true,
			"output_blobs_json":     string(blobsBytes),
			"transcript_json":       transcriptRaw,
			"updated_at":            now,
			"completed_at":          now,
		}).Error; err != nil {
			return err
		}
		return tx.First(&updated, job.ID).Error
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// ---------------------------------------------------------------------------
// Public Service Entrypoints
// ---------------------------------------------------------------------------

func checkBeefTVMediaStorageHeadroom(ctx context.Context, space cloudSyncSpaceContext) error {
	if space.StorageLimitBytes <= 0 || model.DB == nil {
		return nil
	}
	readyBytes, _, sumErr := sumCloudSyncSpaceReadyBytes(model.DB.WithContext(ctx), space.TeamID, space.OwnerUserID)
	if sumErr == nil && readyBytes >= space.StorageLimitBytes {
		return newCloudSyncQuotaExceededError(space.StorageLimitBytes, readyBytes, 0, 0)
	}
	return nil
}

// CreateBeefTVMediaComposeJob validates multi-track ComposeConfig inputs,
// pre-holds included minutes / overage quota, and dispatches EditMedia to MPS.
func CreateBeefTVMediaComposeJob(ctx context.Context, userID int, teamPublicID string, req BeefTVMediaComposeRequest) (*BeefTVMediaJobResponse, error) {
	space, store, _, allowanceMin, err := resolveBeefTVMediaSpace(ctx, userID, teamPublicID)
	if err != nil {
		return nil, err
	}
	if err := checkBeefTVMediaStorageHeadroom(ctx, space); err != nil {
		return nil, err
	}
	reqID, err := validateBeefTVMediaRequestID(req.RequestID)
	if err != nil {
		return nil, err
	}

	quality := strings.ToLower(strings.TrimSpace(req.Quality))
	if quality == "" {
		quality = model.BeefTVMediaQualityStandard
	}
	if quality != model.BeefTVMediaQualityStandard && quality != model.BeefTVMediaQualityTopSpeed {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "quality 仅支持 standard 或 top_speed")
	}
	walletMarket := mediaWalletMarketForSpace(ctx, space)
	rateCNY := mediaRateForOpAndMarket(model.BeefTVMediaOpCompose, quality, model.WalletMarketEnterprise)
	rateUSD := mediaRateForOpAndMarket(model.BeefTVMediaOpCompose, quality, model.WalletMarketGlobal)

	outName, err := resolveOutputNameOrDefault(req.OutputName, "compose")
	if err != nil {
		return nil, err
	}

	var shaList []string
	for _, tr := range req.Tracks {
		for _, item := range tr.Items {
			switch strings.ToLower(strings.TrimSpace(item.Type)) {
			case "video", "audio", "image":
				shaList = append(shaList, item.SHA256)
			}
		}
	}
	blobsBySHA, storageBackend, err := resolveVerifiedSpaceBlobs(ctx, space, shaList)
	if err != nil {
		return nil, err
	}
	jobStore := cloudSyncStoreForBackend(storageBackend, store)
	if jobStore == nil {
		return nil, newCloudSyncError(http.StatusServiceUnavailable, "media_service_disabled", "云端媒体处理服务尚未启用")
	}
	mpsCfg, err := resolveBeefTVMediaMPSConfigForBackend(ctx, storageBackend, "", "")
	if err != nil {
		return nil, err
	}

	// Build compose spec with a placeholder job ID first to validate timeline & compute duration.
	scopeFolder := mediaScopeFolder(space)
	tracks, err := convertComposeTracks(req.Tracks, blobsBySHA)
	if err != nil {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", err.Error())
	}
	container := strings.ToLower(strings.TrimSpace(req.Target.Container))
	if container == "" {
		container = "mp4"
	}
	probeSpec := tencentmps.ComposeSpec{
		Region:           mpsCfg.Region,
		Bucket:           mpsCfg.Bucket,
		OutputObjectPath: fmt.Sprintf("/sync/mps-out/v1/%s/mjob_validate/%s.%s", scopeFolder, outName, container),
		CanvasColor:      req.Target.CanvasColor,
		Width:            req.Target.Width,
		Height:           req.Target.Height,
		Fps:              req.Target.Fps,
		Codec:            req.Target.Codec,
		Container:        container,
		Bitrate:          req.Target.Bitrate,
		Tracks:           tracks,
	}
	_, estSeconds, buildErr := tencentmps.BuildEditMediaComposeRequest(probeSpec)
	if buildErr != nil {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", buildErr.Error())
	}

	fp := computeRequestFingerprint(model.BeefTVMediaOpCompose, req)
	jobRateUSD := 0.0
	if walletMarket == model.WalletMarketGlobal {
		jobRateUSD = rateUSD
	}
	job, replayed, err := preholdBeefTVMediaJob(ctx, mediaPreholdParams{
		UserID:       userID,
		Space:        space,
		AllowanceMin: allowanceMin,
		RequestID:    reqID,
		Operation:    model.BeefTVMediaOpCompose,
		Quality:      quality,
		EstSeconds:   estSeconds,
		RateCNY:      rateCNY,
		Meta: beefTVMediaJobMeta{
			RequestFingerprint: fp,
			RateCNYPerMin:      rateCNY,
			RateUSDPerMin:      jobRateUSD,
			WalletMarket:       walletMarket,
			StorageBackend:     storageBackend,
			StorageRegion:      mpsCfg.Region,
			StorageBucket:      mpsCfg.Bucket,
			ChannelID:          mpsCfg.ChannelID,
		},
	})
	if err != nil {
		return nil, err
	}
	if replayed {
		return buildMediaJobResponse(ctx, jobStore, space, job, 0)
	}

	outKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s.%s", scopeFolder, job.PublicID, outName, container)
	probeSpec.OutputObjectPath = "/" + outKey
	probeSpec.SessionID = job.PublicID
	editReq, _, err := tencentmps.BuildEditMediaComposeRequest(probeSpec)
	if err != nil {
		failedJob, refundErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "invalid_request", err.Error())
		if refundErr != nil {
			logger.LogError(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media compose failAndRefund failed job=%s: %v", job.PublicID, refundErr))
		}
		if failedJob != nil {
			job = failedJob
		}
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", err.Error())
	}

	mpsTaskID, submitErr := httpBeefTVMediaMPSClient{}.EditMedia(ctx, mpsCfg, editReq)
	if submitErr != nil {
		if _, refundErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "mps_submit_failed", submitErr.Error()); refundErr != nil {
			logger.LogError(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media compose failAndRefund failed job=%s: %v", job.PublicID, refundErr))
		}
		return nil, newCloudSyncError(http.StatusBadGateway, "mps_upstream_error", "提交云端合成任务失败，已自动退回预扣额度")
	}

	meta := beefTVMediaJobMeta{
		RequestFingerprint: fp,
		RateCNYPerMin:      rateCNY,
		RateUSDPerMin:      jobRateUSD,
		WalletMarket:       walletMarket,
		StorageBackend:     storageBackend,
		StorageRegion:      mpsCfg.Region,
		StorageBucket:      mpsCfg.Bucket,
		SubTaskIDs:         []string{mpsTaskID},
		ExpectedOutputs:    []string{outKey},
		ChannelID:          mpsCfg.ChannelID,
	}
	if err := markJobSubmitted(ctx, job.ID, mpsTaskID, meta); err != nil {
		logger.LogError(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media compose markJobSubmitted failed job=%s task=%s: %v", job.PublicID, mpsTaskID, err))
		return nil, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "更新任务状态失败")
	}
	job.Status = model.BeefTVMediaStatusProcessing
	job.MPSTaskID = mpsTaskID
	return buildMediaJobResponse(ctx, nil, space, job, 0)
}

func convertComposeTracks(
	tracks []BeefTVMediaComposeTrack,
	blobsBySHA map[string]model.CloudSyncBlob,
) ([]tencentmps.ComposeInputTrack, error) {
	out := make([]tencentmps.ComposeInputTrack, 0, len(tracks))
	for _, tr := range tracks {
		cItems := make([]tencentmps.ComposeInputItem, 0, len(tr.Items))
		for _, item := range tr.Items {
			iType := strings.ToLower(strings.TrimSpace(item.Type))
			var objKey string
			switch iType {
			case "video", "audio", "image":
				blob, ok := blobsBySHA[strings.ToLower(strings.TrimSpace(item.SHA256))]
				if !ok {
					return nil, fmt.Errorf("missing %s blob", iType)
				}
				objKey = blob.ObjectKey
			case "subtitle", "empty", "transition":
			default:
				return nil, fmt.Errorf("unsupported track item type %q", item.Type)
			}
			if item.StartTime < 0 || math.IsNaN(item.StartTime) || math.IsInf(item.StartTime, 0) {
				return nil, errors.New("start_time must be finite and non-negative")
			}
			if item.SourceStartTime > 0 && item.StartTime > 0 && item.SourceStartTime != item.StartTime {
				return nil, errors.New("start_time and source_start_time cannot both be set to different values")
			}
			srcStart := item.SourceStartTime
			if srcStart == 0 && item.StartTime > 0 {
				srcStart = item.StartTime
			}
			cItems = append(cItems, tencentmps.ComposeInputItem{
				Type:               iType,
				ObjectKey:          objKey,
				SourceStartTime:    srcStart,
				SourceDuration:     item.SourceDuration,
				TrackStartTime:     item.TrackStartTime,
				Duration:           item.Duration,
				Speed:              item.Speed,
				AudioOperations:    buildComposeInputAudioOps(item),
				Transition:         item.Transition,
				TransitionDuration: item.TransitionDuration,
				Text:               item.Text,
				FontSize:           item.FontSize,
				FontColor:          item.FontColor,
				XPos:               item.X,
				YPos:               item.Y,
				Width:              item.Width,
				Height:             item.Height,
			})
		}
		out = append(out, tencentmps.ComposeInputTrack{Type: tr.Type, Items: cItems})
	}
	return out, nil
}

func buildComposeInputAudioOps(item BeefTVMediaComposeTrackItem) []tencentmps.ComposeInputAudioOp {
	var ops []tencentmps.ComposeInputAudioOp
	for _, op := range item.AudioOperations {
		ops = append(ops, tencentmps.ComposeInputAudioOp{
			Type:     op.Type,
			Volume:   op.Volume,
			Duration: op.Duration,
		})
	}
	if item.Volume != nil {
		v := *item.Volume
		ops = append(ops, tencentmps.ComposeInputAudioOp{Type: "Volume", Volume: &v})
	}
	if item.FadeIn != nil {
		d := *item.FadeIn
		ops = append(ops, tencentmps.ComposeInputAudioOp{Type: "FadeIn", Duration: &d})
	}
	if item.FadeOut != nil {
		d := *item.FadeOut
		ops = append(ops, tencentmps.ComposeInputAudioOp{Type: "FadeOut", Duration: &d})
	}
	return ops
}

// CreateBeefTVMediaEditJob handles atomic video operations:
// crop | trim_batch | merge | label | separate_audio | transcode_playback.
func CreateBeefTVMediaEditJob(ctx context.Context, userID int, teamPublicID string, req BeefTVMediaEditRequest) (*BeefTVMediaJobResponse, error) {
	space, store, _, allowanceMin, err := resolveBeefTVMediaSpace(ctx, userID, teamPublicID)
	if err != nil {
		return nil, err
	}
	if err := checkBeefTVMediaStorageHeadroom(ctx, space); err != nil {
		return nil, err
	}
	op := strings.ToLower(strings.TrimSpace(req.Operation))
	switch op {
	case model.BeefTVMediaOpCrop,
		model.BeefTVMediaOpTrimBatch,
		model.BeefTVMediaOpMerge,
		model.BeefTVMediaOpLabel,
		model.BeefTVMediaOpSeparateAudio,
		model.BeefTVMediaOpTranscodePlayback:
	default:
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "不支持的媒体编辑操作类型")
	}

	reqID, err := validateBeefTVMediaRequestID(req.RequestID)
	if err != nil {
		return nil, err
	}

	outName, err := resolveOutputNameOrDefault(req.OutputName, op)
	if err != nil {
		return nil, err
	}
	container := strings.ToLower(strings.TrimSpace(req.Container))
	if container == "" {
		container = "mp4"
	}
	if container != "mp4" && container != "mov" {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "container 仅支持 mp4 或 mov")
	}

	var shaList []string
	if op == model.BeefTVMediaOpMerge {
		if len(req.Clips) == 0 {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "merge 操作需要至少 1 个 clips 片段")
		}
		for _, cl := range req.Clips {
			shaList = append(shaList, cl.SHA256)
		}
	} else {
		shaList = append(shaList, req.SHA256)
	}
	blobsBySHA, storageBackend, err := resolveVerifiedSpaceBlobs(ctx, space, shaList)
	if err != nil {
		return nil, err
	}
	jobStore := cloudSyncStoreForBackend(storageBackend, store)
	if jobStore == nil {
		return nil, newCloudSyncError(http.StatusServiceUnavailable, "media_service_disabled", "云端媒体处理服务尚未启用")
	}

	useSCF := shouldUseSCFForEditOp(op)
	var mpsCfg BeefTVMediaMPSRuntimeConfig
	var scfCfg BeefTVMediaSCFRuntimeConfig
	if useSCF {
		var scfEnabled bool
		scfCfg, scfEnabled, err = resolveBeefTVMediaSCFConfigForBackend(storageBackend)
		if err != nil {
			return nil, err
		}
		if !scfEnabled {
			useSCF = false
		}
	}
	if !useSCF {
		mpsCfg, err = resolveBeefTVMediaMPSConfigForBackend(ctx, storageBackend, "", "")
		if err != nil {
			return nil, err
		}
	}

	estSeconds, validateErr := estimateEditSeconds(op, req)
	if validateErr != nil {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", validateErr.Error())
	}

	// Pre-validate MPS builders before preholding funds.
	scopeFolder := mediaScopeFolder(space)
	if !useSCF && op == model.BeefTVMediaOpLabel {
		if container != "mp4" {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "label 操作仅支持 mp4 容器")
		}
		mainBlob := blobsBySHA[strings.ToLower(strings.TrimSpace(req.SHA256))]
		labelSpec, lErr := buildLabelComposeSpec(mpsCfg, fmt.Sprintf("sync/mps-out/v1/%s/mjob_validate/%s.mp4", scopeFolder, outName), "validate", mainBlob.ObjectKey, req, estSeconds)
		if lErr != nil {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", lErr.Error())
		}
		if _, _, bErr := tencentmps.BuildEditMediaComposeRequest(labelSpec); bErr != nil {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", bErr.Error())
		}
	} else if !useSCF && op == model.BeefTVMediaOpTrimBatch {
		mainBlob := blobsBySHA[strings.ToLower(strings.TrimSpace(req.SHA256))]
		segs, segErr := buildTrimBatchSegments(scopeFolder, "mjob_validate", outName, container, req.Segments)
		if segErr != nil {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", segErr.Error())
		}
		if _, _, bErr := tencentmps.BuildEditMediaTrimBatchRequests(mpsCfg.Region, mpsCfg.Bucket, mainBlob.ObjectKey, container, "validate", segs); bErr != nil {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", bErr.Error())
		}
	} else if !useSCF && op == model.BeefTVMediaOpTranscodePlayback {
		mainBlob := blobsBySHA[strings.ToLower(strings.TrimSpace(req.SHA256))]
		if _, bErr := tencentmps.BuildTranscodePlaybackRequest(mpsCfg.Region, mpsCfg.Bucket, mainBlob.ObjectKey, fmt.Sprintf("/sync/mps-out/v1/%s/mjob_validate/%s.mp4", scopeFolder, outName), "validate", req.Width, req.Height, req.Fps); bErr != nil {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", bErr.Error())
		}
	} else if useSCF && op == model.BeefTVMediaOpTranscodePlayback {
		if req.Width < 0 || req.Width > 3840 || req.Height < 0 || req.Height > 3840 {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "width/height 必须在 0 到 3840 之间")
		}
		if math.IsNaN(req.Fps) || math.IsInf(req.Fps, 0) || req.Fps < 0 || req.Fps > 60 {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "fps 必须在 0 到 60 之间")
		}
	} else if useSCF && op == model.BeefTVMediaOpTrimBatch {
		if _, segErr := buildTrimBatchSegments(scopeFolder, "mjob_validate", outName, container, req.Segments); segErr != nil {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", segErr.Error())
		}
	} else if useSCF && op == model.BeefTVMediaOpMerge {
		if len(req.Clips) > 64 {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "merge 片段数量不能超过 64 个")
		}
	}

	walletMarket := mediaWalletMarketForSpace(ctx, space)
	jobRateUSD := 0.0
	if walletMarket == model.WalletMarketGlobal {
		jobRateUSD = BeefTVMediaEditUSDPerMin
	}
	fp := computeRequestFingerprint(op, req)
	jobMeta := beefTVMediaJobMeta{
		RequestFingerprint: fp,
		RateCNYPerMin:      BeefTVMediaEditCNYPerMin,
		RateUSDPerMin:      jobRateUSD,
		WalletMarket:       walletMarket,
		StorageBackend:     storageBackend,
		StorageRegion:      mpsCfg.Region,
		StorageBucket:      mpsCfg.Bucket,
		ChannelID:          mpsCfg.ChannelID,
	}
	if useSCF {
		jobMeta.Backend = beefTVMediaBackendSCF
		jobMeta.SCFFunctionName = scfCfg.FunctionName
		jobMeta.SCFRegion = scfCfg.Region
		if cs, ok := jobStore.(*COSCloudSyncStore); ok && cs != nil {
			jobMeta.StorageRegion = cs.Region()
			jobMeta.StorageBucket = cs.Bucket()
		}
	}
	job, replayed, err := preholdBeefTVMediaJob(ctx, mediaPreholdParams{
		UserID:       userID,
		Space:        space,
		AllowanceMin: allowanceMin,
		RequestID:    reqID,
		Operation:    op,
		Quality:      model.BeefTVMediaQualityStandard,
		EstSeconds:   estSeconds,
		RateCNY:      BeefTVMediaEditCNYPerMin,
		Meta:         jobMeta,
	})
	if err != nil {
		return nil, err
	}
	if replayed {
		return buildMediaJobResponse(ctx, jobStore, space, job, 0)
	}

	var primaryTaskID string
	var subTaskIDs, expectedOutputs []string
	var scfReceiptKey, scfReqSHA string
	var submitErr error
	if useSCF {
		primaryTaskID, scfReceiptKey, scfReqSHA, expectedOutputs, submitErr = dispatchEditJobToSCF(ctx, scfCfg, jobStore, space, job.PublicID, op, outName, container, req, blobsBySHA)
		if submitErr == nil {
			subTaskIDs = []string{primaryTaskID}
		}
	} else {
		subTaskIDs, expectedOutputs, submitErr = dispatchEditJobToMPS(ctx, mpsCfg, space, job.PublicID, op, outName, container, estSeconds, req, blobsBySHA)
		if submitErr == nil && len(subTaskIDs) > 0 {
			primaryTaskID = subTaskIDs[0]
		}
	}
	if submitErr != nil {
		errCode := "mps_submit_failed"
		errMsg := submitErr.Error()
		if useSCF {
			errCode = "scf_submit_failed"
			logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media edit scf submit failed job=%s: %v", job.PublicID, sanitizeSCFHTTPError(submitErr)))
			errMsg = "提交云端处理任务失败，已自动退回预扣额度"
		}
		if _, refundErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, errCode, errMsg); refundErr != nil {
			logger.LogError(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media edit failAndRefund failed job=%s: %v", job.PublicID, refundErr))
		}
		return nil, newCloudSyncError(http.StatusBadGateway, "mps_upstream_error", "提交媒体编辑任务失败，已自动退回预扣额度")
	}

	meta := beefTVMediaJobMeta{
		RequestFingerprint: fp,
		RateCNYPerMin:      BeefTVMediaEditCNYPerMin,
		RateUSDPerMin:      jobRateUSD,
		WalletMarket:       walletMarket,
		StorageBackend:     storageBackend,
		StorageRegion:      jobMeta.StorageRegion,
		StorageBucket:      jobMeta.StorageBucket,
		SubTaskIDs:         subTaskIDs,
		ExpectedOutputs:    expectedOutputs,
		ChannelID:          mpsCfg.ChannelID,
	}
	if useSCF {
		meta.Backend = beefTVMediaBackendSCF
		meta.SCFFunctionName = scfCfg.FunctionName
		meta.SCFRegion = scfCfg.Region
		meta.SCFReceiptKey = scfReceiptKey
		meta.SCFRequestSHA256 = scfReqSHA
	}
	if err := markJobSubmitted(ctx, job.ID, primaryTaskID, meta); err != nil {
		logger.LogError(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media edit markJobSubmitted failed job=%s task=%s: %v", job.PublicID, primaryTaskID, err))
		return nil, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "更新任务状态失败")
	}
	job.Status = model.BeefTVMediaStatusProcessing
	job.MPSTaskID = primaryTaskID
	return buildMediaJobResponse(ctx, nil, space, job, 0)
}

func estimateEditSeconds(op string, req BeefTVMediaEditRequest) (float64, error) {
	if req.DurationSeconds != nil && (*req.DurationSeconds <= 0 || math.IsNaN(*req.DurationSeconds) || math.IsInf(*req.DurationSeconds, 0) || *req.DurationSeconds > tencentmps.MaxOutputDurationSeconds) {
		return 0, fmt.Errorf("duration_seconds must be between 0 and %d", int(tencentmps.MaxOutputDurationSeconds))
	}
	switch op {
	case model.BeefTVMediaOpCrop:
		if req.StartTime == nil || req.EndTime == nil {
			return 0, errors.New("crop requires start_time and end_time")
		}
		if *req.StartTime < 0 || *req.EndTime <= *req.StartTime {
			return 0, errors.New("crop requires 0 <= start_time < end_time")
		}
		dur := *req.EndTime - *req.StartTime
		if dur > tencentmps.MaxOutputDurationSeconds {
			return 0, fmt.Errorf("crop duration exceeds %d seconds", int(tencentmps.MaxOutputDurationSeconds))
		}
		return dur, nil
	case model.BeefTVMediaOpTrimBatch:
		if len(req.Segments) == 0 || len(req.Segments) > tencentmps.MaxTrimBatchSegments {
			return 0, fmt.Errorf("trim_batch segments must be between 1 and %d", tencentmps.MaxTrimBatchSegments)
		}
		total := 0.0
		for i, seg := range req.Segments {
			if seg.StartTime < 0 || math.IsNaN(seg.EndTime) || math.IsInf(seg.EndTime, 0) || seg.EndTime <= seg.StartTime {
				return 0, fmt.Errorf("segment %d requires 0 <= start_time < end_time", i)
			}
			if seg.OutputName != "" && !tencentmps.ValidOutputFilename(seg.OutputName) {
				return 0, fmt.Errorf("segment %d output_name invalid", i)
			}
			total += seg.EndTime - seg.StartTime
		}
		if total > tencentmps.MaxOutputDurationSeconds {
			return 0, fmt.Errorf("trim_batch total duration exceeds %d seconds", int(tencentmps.MaxOutputDurationSeconds))
		}
		return total, nil
	case model.BeefTVMediaOpMerge:
		total := 0.0
		for i, cl := range req.Clips {
			if cl.StartTime != nil && *cl.StartTime < 0 {
				return 0, fmt.Errorf("clip %d start_time must be non-negative", i)
			}
			if cl.EndTime != nil {
				start := 0.0
				if cl.StartTime != nil {
					start = *cl.StartTime
				}
				if *cl.EndTime <= start {
					return 0, fmt.Errorf("clip %d end_time must exceed start_time", i)
				}
				total += *cl.EndTime - start
			} else if cl.DurationSeconds != nil && *cl.DurationSeconds > 0 {
				total += *cl.DurationSeconds
			} else {
				total += beefTVMediaDefaultEstimatedSec
			}
		}
		if total > tencentmps.MaxOutputDurationSeconds {
			return 0, fmt.Errorf("merge total duration exceeds %d seconds", int(tencentmps.MaxOutputDurationSeconds))
		}
		return total, nil
	default:
		if op == model.BeefTVMediaOpSeparateAudio || op == model.BeefTVMediaOpTranscodePlayback {
			if req.StartTime != nil || req.EndTime != nil {
				return 0, fmt.Errorf("%s does not support start_time or end_time", op)
			}
			if req.DurationSeconds != nil {
				return *req.DurationSeconds, nil
			}
			return beefTVMediaDefaultEstimatedSec, nil
		}
		if op == model.BeefTVMediaOpLabel {
			if strings.TrimSpace(req.LabelText) == "" {
				return 0, errors.New("label requires non-empty label_text")
			}
			if req.DurationSeconds == nil && req.EndTime == nil {
				return 0, errors.New("label requires duration_seconds or end_time")
			}
		}
		if req.StartTime != nil && (*req.StartTime < 0 || math.IsNaN(*req.StartTime) || math.IsInf(*req.StartTime, 0)) {
			return 0, errors.New("start_time must be finite and non-negative")
		}
		if req.EndTime != nil {
			start := 0.0
			if req.StartTime != nil {
				start = *req.StartTime
			}
			if math.IsNaN(*req.EndTime) || math.IsInf(*req.EndTime, 0) || *req.EndTime <= start {
				return 0, errors.New("end_time must be greater than start_time")
			}
			dur := *req.EndTime - start
			if dur > tencentmps.MaxOutputDurationSeconds {
				return 0, fmt.Errorf("duration exceeds %d seconds", int(tencentmps.MaxOutputDurationSeconds))
			}
			return dur, nil
		}
		if req.DurationSeconds != nil {
			return *req.DurationSeconds, nil
		}
		return beefTVMediaDefaultEstimatedSec, nil
	}
}

func buildTrimBatchSegments(scopeFolder, jobPublicID, baseName, container string, segs []BeefTVMediaTrimSegment) ([]tencentmps.TrimBatchSegment, error) {
	out := make([]tencentmps.TrimBatchSegment, 0, len(segs))
	seenNames := make(map[string]struct{}, len(segs))
	maxBaseLen := tencentmps.MaxOutputFilenameLen - 3
	basePrefix := baseName
	if len(basePrefix) > maxBaseLen {
		basePrefix = basePrefix[:maxBaseLen]
	}
	for i, seg := range segs {
		name := fmt.Sprintf("%s_%02d", basePrefix, i+1)
		if strings.TrimSpace(seg.OutputName) != "" {
			if !tencentmps.ValidOutputFilename(seg.OutputName) {
				return nil, fmt.Errorf("segment %d output_name invalid", i)
			}
			name = strings.TrimSpace(seg.OutputName)
		}
		if _, dup := seenNames[name]; dup {
			return nil, fmt.Errorf("segment %d has duplicate output_name %q", i, name)
		}
		seenNames[name] = struct{}{}
		out = append(out, tencentmps.TrimBatchSegment{
			StartTime:        seg.StartTime,
			EndTime:          seg.EndTime,
			OutputObjectPath: fmt.Sprintf("/sync/mps-out/v1/%s/%s/%s.%s", scopeFolder, jobPublicID, name, container),
		})
	}
	return out, nil
}

func buildLabelComposeSpec(
	mpsCfg BeefTVMediaMPSRuntimeConfig,
	outKey, jobPublicID, objectKey string,
	req BeefTVMediaEditRequest,
	estSeconds float64,
) (tencentmps.ComposeSpec, error) {
	labelText := strings.TrimSpace(req.LabelText)
	if labelText == "" {
		return tencentmps.ComposeSpec{}, errors.New("label requires non-empty label_text")
	}
	var srcStart, srcDur float64
	if req.StartTime != nil {
		srcStart = *req.StartTime
		srcDur = estSeconds
	}
	if req.EndTime != nil || req.DurationSeconds != nil {
		srcDur = estSeconds
	}
	return tencentmps.ComposeSpec{
		Region:           mpsCfg.Region,
		Bucket:           mpsCfg.Bucket,
		OutputObjectPath: "/" + strings.TrimPrefix(outKey, "/"),
		SessionID:        jobPublicID,
		Width:            int64(req.Width),
		Height:           int64(req.Height),
		Fps:              req.Fps,
		Container:        "mp4",
		Tracks: []tencentmps.ComposeInputTrack{
			{
				Type: "title",
				Items: []tencentmps.ComposeInputItem{{
					Type:      "subtitle",
					Text:      labelText,
					Duration:  estSeconds,
					FontSize:  36,
					FontColor: "#FFFFFFFF",
				}},
			},
			{
				Type: "video",
				Items: []tencentmps.ComposeInputItem{{
					Type:            "video",
					ObjectKey:       objectKey,
					SourceStartTime: srcStart,
					SourceDuration:  srcDur,
					Duration:        estSeconds,
				}},
			},
		},
	}, nil
}

func dispatchEditJobToMPS(
	ctx context.Context,
	mpsCfg BeefTVMediaMPSRuntimeConfig,
	space cloudSyncSpaceContext,
	jobPublicID, op, outName, container string,
	estSeconds float64,
	req BeefTVMediaEditRequest,
	blobsBySHA map[string]model.CloudSyncBlob,
) ([]string, []string, error) {
	client := httpBeefTVMediaMPSClient{}
	scopeFolder := mediaScopeFolder(space)
	mainBlob := blobsBySHA[strings.ToLower(strings.TrimSpace(req.SHA256))]

	switch op {
	case model.BeefTVMediaOpCrop:
		outKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s.%s", scopeFolder, jobPublicID, outName, container)
		editReq, _, err := tencentmps.BuildEditMediaSimpleRequest(tencentmps.SimpleEditSpec{
			Region:           mpsCfg.Region,
			Bucket:           mpsCfg.Bucket,
			OutputObjectPath: "/" + outKey,
			Container:        container,
			SessionID:        jobPublicID,
			Clips: []tencentmps.SimpleClipInput{{
				ObjectKey: mainBlob.ObjectKey,
				StartTime: req.StartTime,
				EndTime:   req.EndTime,
			}},
		})
		if err != nil {
			return nil, nil, err
		}
		taskID, err := client.EditMedia(ctx, mpsCfg, editReq)
		if err != nil {
			return nil, nil, err
		}
		return []string{taskID}, []string{outKey}, nil

	case model.BeefTVMediaOpLabel:
		outKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s.mp4", scopeFolder, jobPublicID, outName)
		labelSpec, err := buildLabelComposeSpec(mpsCfg, outKey, jobPublicID, mainBlob.ObjectKey, req, estSeconds)
		if err != nil {
			return nil, nil, err
		}
		editReq, _, err := tencentmps.BuildEditMediaComposeRequest(labelSpec)
		if err != nil {
			return nil, nil, err
		}
		taskID, err := client.EditMedia(ctx, mpsCfg, editReq)
		if err != nil {
			return nil, nil, err
		}
		return []string{taskID}, []string{outKey}, nil

	case model.BeefTVMediaOpMerge:
		outKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s.%s", scopeFolder, jobPublicID, outName, container)
		clips := make([]tencentmps.SimpleClipInput, 0, len(req.Clips))
		for _, cl := range req.Clips {
			b := blobsBySHA[strings.ToLower(strings.TrimSpace(cl.SHA256))]
			endPtr := cl.EndTime
			if endPtr == nil && cl.DurationSeconds != nil && *cl.DurationSeconds > 0 {
				start := 0.0
				if cl.StartTime != nil && *cl.StartTime > 0 {
					start = *cl.StartTime
				}
				endVal := start + *cl.DurationSeconds
				endPtr = &endVal
			}
			clips = append(clips, tencentmps.SimpleClipInput{
				ObjectKey: b.ObjectKey,
				StartTime: cl.StartTime,
				EndTime:   endPtr,
			})
		}
		editReq, _, err := tencentmps.BuildEditMediaSimpleRequest(tencentmps.SimpleEditSpec{
			Region:           mpsCfg.Region,
			Bucket:           mpsCfg.Bucket,
			OutputObjectPath: "/" + outKey,
			Container:        container,
			SessionID:        jobPublicID,
			Clips:            clips,
		})
		if err != nil {
			return nil, nil, err
		}
		taskID, err := client.EditMedia(ctx, mpsCfg, editReq)
		if err != nil {
			return nil, nil, err
		}
		return []string{taskID}, []string{outKey}, nil

	case model.BeefTVMediaOpTrimBatch:
		segs, err := buildTrimBatchSegments(scopeFolder, jobPublicID, outName, container, req.Segments)
		if err != nil {
			return nil, nil, err
		}
		reqs, _, err := tencentmps.BuildEditMediaTrimBatchRequests(mpsCfg.Region, mpsCfg.Bucket, mainBlob.ObjectKey, container, jobPublicID, segs)
		if err != nil {
			return nil, nil, err
		}
		taskIDs := make([]string, 0, len(reqs))
		expected := make([]string, 0, len(reqs))
		for _, r := range reqs {
			taskID, err := client.EditMedia(ctx, mpsCfg, r)
			if err != nil {
				return nil, nil, err
			}
			taskIDs = append(taskIDs, taskID)
			expected = append(expected, strings.TrimPrefix(r.OutputObjectPath, "/"))
		}
		return taskIDs, expected, nil

	case model.BeefTVMediaOpSeparateAudio:
		audioKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s_audio.mp3", scopeFolder, jobPublicID, outName)
		videoKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s_video.mp4", scopeFolder, jobPublicID, outName)
		procReq, err := tencentmps.BuildSeparateAudioRequest(mpsCfg.Region, mpsCfg.Bucket, mainBlob.ObjectKey, "/"+audioKey, "/"+videoKey, jobPublicID)
		if err != nil {
			return nil, nil, err
		}
		taskID, err := client.ProcessMedia(ctx, mpsCfg, procReq)
		if err != nil {
			return nil, nil, err
		}
		return []string{taskID}, []string{audioKey, videoKey}, nil

	case model.BeefTVMediaOpTranscodePlayback:
		outKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s.mp4", scopeFolder, jobPublicID, outName)
		procReq, err := tencentmps.BuildTranscodePlaybackRequest(mpsCfg.Region, mpsCfg.Bucket, mainBlob.ObjectKey, "/"+outKey, jobPublicID, req.Width, req.Height, req.Fps)
		if err != nil {
			return nil, nil, err
		}
		taskID, err := client.ProcessMedia(ctx, mpsCfg, procReq)
		if err != nil {
			return nil, nil, err
		}
		return []string{taskID}, []string{outKey}, nil
	}
	return nil, nil, errors.New("unsupported edit operation")
}

// CreateBeefTVMediaTranscribeJob submits an ASR SmartSubtitlesTask via ProcessMedia.
func CreateBeefTVMediaTranscribeJob(ctx context.Context, userID int, teamPublicID string, req BeefTVMediaTranscribeRequest) (*BeefTVMediaJobResponse, error) {
	space, store, _, allowanceMin, err := resolveBeefTVMediaSpace(ctx, userID, teamPublicID)
	if err != nil {
		return nil, err
	}
	if err := checkBeefTVMediaStorageHeadroom(ctx, space); err != nil {
		return nil, err
	}
	reqID, err := validateBeefTVMediaRequestID(req.RequestID)
	if err != nil {
		return nil, err
	}
	outName, err := resolveOutputNameOrDefault(req.OutputName, "transcript")
	if err != nil {
		return nil, err
	}
	if req.DurationSeconds != nil && (*req.DurationSeconds <= 0 || math.IsNaN(*req.DurationSeconds) || math.IsInf(*req.DurationSeconds, 0) || *req.DurationSeconds > tencentmps.MaxOutputDurationSeconds) {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", fmt.Sprintf("duration_seconds 须在 0 到 %d 秒之间", int(tencentmps.MaxOutputDurationSeconds)))
	}

	blobsBySHA, storageBackend, err := resolveVerifiedSpaceBlobs(ctx, space, []string{req.SHA256})
	if err != nil {
		return nil, err
	}
	jobStore := cloudSyncStoreForBackend(storageBackend, store)
	if jobStore == nil {
		return nil, newCloudSyncError(http.StatusServiceUnavailable, "media_service_disabled", "云端媒体处理服务尚未启用")
	}
	mpsCfg, err := resolveBeefTVMediaMPSConfigForBackend(ctx, storageBackend, "", "")
	if err != nil {
		return nil, err
	}
	blob := blobsBySHA[strings.ToLower(strings.TrimSpace(req.SHA256))]
	scopeFolder := mediaScopeFolder(space)

	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "srt"
	}
	lang := strings.ToLower(strings.TrimSpace(req.Language))
	if lang == "" {
		lang = "zh_en"
	}

	// Validate ASR params before prehold.
	if _, bErr := tencentmps.BuildASRTranscribeRequest(tencentmps.ASRTranscribeSpec{
		Region:           mpsCfg.Region,
		Bucket:           mpsCfg.Bucket,
		InputObjectKey:   blob.ObjectKey,
		OutputDir:        fmt.Sprintf("/sync/mps-out/v1/%s/mjob_validate/", scopeFolder),
		OutputObjectPath: fmt.Sprintf("/sync/mps-out/v1/%s/mjob_validate/%s.%s", scopeFolder, outName, format),
		Language:         lang,
		Format:           format,
		TranslateTo:      req.TranslateTo,
		HotWordsLibrary:  req.HotWordsLibrary,
		SessionID:        "validate",
	}); bErr != nil {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", bErr.Error())
	}

	estSeconds := beefTVMediaDefaultEstimatedSec
	if req.DurationSeconds != nil {
		estSeconds = *req.DurationSeconds
	}

	walletMarket := mediaWalletMarketForSpace(ctx, space)
	jobRateUSD := 0.0
	if walletMarket == model.WalletMarketGlobal {
		jobRateUSD = BeefTVMediaTranscribeUSDPerMin
	}
	fp := computeRequestFingerprint(model.BeefTVMediaOpTranscribe, req)
	job, replayed, err := preholdBeefTVMediaJob(ctx, mediaPreholdParams{
		UserID:       userID,
		Space:        space,
		AllowanceMin: allowanceMin,
		RequestID:    reqID,
		Operation:    model.BeefTVMediaOpTranscribe,
		Quality:      model.BeefTVMediaQualityStandard,
		EstSeconds:   estSeconds,
		RateCNY:      BeefTVMediaTranscribeCNYPerMin,
		Meta: beefTVMediaJobMeta{
			RequestFingerprint: fp,
			RateCNYPerMin:      BeefTVMediaTranscribeCNYPerMin,
			RateUSDPerMin:      jobRateUSD,
			WalletMarket:       walletMarket,
			StorageBackend:     storageBackend,
			StorageRegion:      mpsCfg.Region,
			StorageBucket:      mpsCfg.Bucket,
			Language:           lang,
			Format:             format,
			ChannelID:          mpsCfg.ChannelID,
		},
	})
	if err != nil {
		return nil, err
	}
	if replayed {
		return buildMediaJobResponse(ctx, jobStore, space, job, 0)
	}

	outDir := fmt.Sprintf("/sync/mps-out/v1/%s/%s/", scopeFolder, job.PublicID)
	outKey := fmt.Sprintf("sync/mps-out/v1/%s/%s/%s.%s", scopeFolder, job.PublicID, outName, format)
	asrReq, err := tencentmps.BuildASRTranscribeRequest(tencentmps.ASRTranscribeSpec{
		Region:           mpsCfg.Region,
		Bucket:           mpsCfg.Bucket,
		InputObjectKey:   blob.ObjectKey,
		OutputDir:        outDir,
		OutputObjectPath: "/" + outKey,
		Language:         lang,
		Format:           format,
		TranslateTo:      req.TranslateTo,
		HotWordsLibrary:  req.HotWordsLibrary,
		SessionID:        job.PublicID,
	})
	if err != nil {
		if _, refundErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "invalid_request", err.Error()); refundErr != nil {
			logger.LogError(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media transcribe failAndRefund failed job=%s: %v", job.PublicID, refundErr))
		}
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", err.Error())
	}

	mpsTaskID, submitErr := httpBeefTVMediaMPSClient{}.ProcessMedia(ctx, mpsCfg, asrReq)
	if submitErr != nil {
		if _, refundErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "mps_submit_failed", submitErr.Error()); refundErr != nil {
			logger.LogError(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media transcribe failAndRefund failed job=%s: %v", job.PublicID, refundErr))
		}
		return nil, newCloudSyncError(http.StatusBadGateway, "mps_upstream_error", "提交语音转写任务失败，已自动退回预扣额度")
	}

	meta := beefTVMediaJobMeta{
		RequestFingerprint: fp,
		RateCNYPerMin:      BeefTVMediaTranscribeCNYPerMin,
		RateUSDPerMin:      jobRateUSD,
		WalletMarket:       walletMarket,
		StorageBackend:     storageBackend,
		StorageRegion:      mpsCfg.Region,
		StorageBucket:      mpsCfg.Bucket,
		SubTaskIDs:         []string{mpsTaskID},
		ExpectedOutputs:    []string{outKey},
		Language:           lang,
		Format:             format,
		ChannelID:          mpsCfg.ChannelID,
	}
	if err := markJobSubmitted(ctx, job.ID, mpsTaskID, meta); err != nil {
		logger.LogError(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media transcribe markJobSubmitted failed job=%s task=%s: %v", job.PublicID, mpsTaskID, err))
		return nil, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "更新任务状态失败")
	}
	job.Status = model.BeefTVMediaStatusProcessing
	job.MPSTaskID = mpsTaskID
	return buildMediaJobResponse(ctx, nil, space, job, 0)
}

func reconcileBeefTVMediaJob(ctx context.Context, store CloudSyncBlobStore, space cloudSyncSpaceContext, job *model.BeefTVMediaJob) (*model.BeefTVMediaJob, int64, error) {
	if job == nil {
		return nil, 0, newCloudSyncError(http.StatusNotFound, "media_job_not_found", "任务不存在")
	}
	if job.Status == model.BeefTVMediaStatusSucceeded || job.Status == model.BeefTVMediaStatusFailed {
		progress := int64(0)
		if job.Status == model.BeefTVMediaStatusSucceeded {
			progress = 100
		}
		return job, progress, nil
	}

	ageSec := cloudSyncNow().Unix() - job.CreatedAt
	if job.Status == model.BeefTVMediaStatusQueued && strings.TrimSpace(job.MPSTaskID) == "" && ageSec > 120 {
		failedJob, fErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "mps_submit_interrupted", "任务提交超时中断，已自动退回预扣额度")
		if fErr != nil {
			return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "任务异常恢复失败")
		}
		return failedJob, 0, nil
	}
	if job.Status == model.BeefTVMediaStatusProcessing && ageSec > beefTVMediaProcessingTimeout {
		failedJob, fErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, "mps_task_timeout", "云端媒体处理超时，已自动退回预扣额度")
		if fErr != nil {
			return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "任务超时结算失败")
		}
		return failedJob, 0, nil
	}

	var meta beefTVMediaJobMeta
	_ = json.Unmarshal([]byte(job.InputSummaryJSON), &meta)
	jobStore := cloudSyncStoreForBackend(meta.effectiveStorageBackend(), store)
	if meta.Backend == beefTVMediaBackendSCF || strings.HasPrefix(strings.TrimSpace(job.MPSTaskID), "scf:") {
		return reconcileBeefTVMediaSCFJob(ctx, jobStore, space, job, meta)
	}

	mpsCfg, cfgErr := resolveBeefTVMediaMPSConfigForChannelAndBackend(ctx, job.ChannelID, meta.effectiveStorageBackend(), meta.StorageRegion, meta.StorageBucket)
	if cfgErr != nil {
		logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media poll channel resolve failed job=%s ch=%d: %v", job.PublicID, job.ChannelID, cfgErr))
		return job, 0, nil
	}

	taskIDs := meta.SubTaskIDs
	if len(taskIDs) == 0 && job.MPSTaskID != "" {
		taskIDs = []string{job.MPSTaskID}
	}
	if len(taskIDs) == 0 {
		return job, 0, nil
	}

	client := httpBeefTVMediaMPSClient{}
	allSucceeded := true
	var progressSum int64
	var totalDurationSec float64
	var collectedPaths []string
	var subtitlePaths []string

	for _, tid := range taskIDs {
		detail, pollErr := client.DescribeTaskDetail(ctx, mpsCfg, tid)
		if pollErr != nil {
			logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media DescribeTaskDetail failed job=%s task=%s: %v", job.PublicID, tid, pollErr))
			return job, 0, nil
		}
		switch detail.Status {
		case "FAIL":
			failedJob, fErr := failAndRefundBeefTVMediaJob(ctx, space, job.ID, detail.ErrorCode, detail.ErrorMessage)
			if fErr != nil {
				return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "任务失败结算异常")
			}
			return failedJob, 0, nil
		case "WAITING", "PROCESSING":
			allSucceeded = false
			progressSum += detail.Progress
		case "SUCCESS":
			progressSum += 100
			totalDurationSec += detail.DurationSeconds
			collectedPaths = append(collectedPaths, detail.OutputPaths...)
			subtitlePaths = append(subtitlePaths, detail.SubtitlePaths...)
		}
	}

	avgProgress := progressSum / int64(len(taskIDs))
	if !allSucceeded {
		return job, avgProgress, nil
	}

	if len(collectedPaths) == 0 && len(meta.ExpectedOutputs) > 0 {
		collectedPaths = meta.ExpectedOutputs
	}
	expectedJobPrefix := fmt.Sprintf("sync/mps-out/v1/%s/%s/", mediaScopeFolder(space), job.PublicID)
	outputs := make([]BeefTVMediaOutputBlob, 0, len(collectedPaths))
	for _, rawKey := range collectedPaths {
		key := strings.TrimPrefix(strings.TrimSpace(rawKey), "/")
		if !strings.HasPrefix(key, expectedJobPrefix) || !isValidBeefTVMediaOutputKey(key) {
			return nil, 0, newCloudSyncError(http.StatusBadGateway, "mps_invalid_output", "任务输出路径校验失败")
		}
		exists, sizeBytes, headErr := headMediaOutputObject(ctx, jobStore, key)
		if headErr != nil {
			return nil, 0, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验输出文件失败，请稍后重试")
		}
		if !exists {
			return nil, 0, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "输出文件尚未落盘，请稍后重试")
		}
		outputs = append(outputs, BeefTVMediaOutputBlob{
			ObjectKey: key,
			SizeBytes: sizeBytes,
			MimeType:  mimeTypeForPath(key),
		})
	}

	var transcript *tencentmps.TranscriptResult
	if job.Operation == model.BeefTVMediaOpTranscribe {
		subKey := ""
		if len(subtitlePaths) > 0 {
			subKey = strings.TrimPrefix(strings.TrimSpace(subtitlePaths[0]), "/")
		} else if len(outputs) > 0 {
			subKey = outputs[0].ObjectKey
		}
		if subKey == "" || !strings.HasPrefix(subKey, expectedJobPrefix) {
			return nil, 0, newCloudSyncError(http.StatusBadGateway, "mps_invalid_output", "转写任务缺少有效字幕输出")
		}
		subBytes, readErr := readMediaOutputSubtitle(ctx, jobStore, subKey)
		if readErr != nil {
			logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv media inline subtitle hydration skipped job=%s key=%s: %v", job.PublicID, subKey, readErr))
		} else {
			transcript = tencentmps.ParseSubtitleTranscript(string(subBytes), meta.Format, meta.Language)
			if totalDurationSec <= 0 && transcript != nil && len(transcript.Segments) > 0 {
				var maxEndMs int64
				for _, seg := range transcript.Segments {
					if seg.EndMs > maxEndMs {
						maxEndMs = seg.EndMs
					}
				}
				if maxEndMs > 0 {
					totalDurationSec = float64(maxEndMs) / 1000.0
				}
			}
		}
	}

	allowanceMin := float64(max(0, space.MonthlyCloudExportMinutes))
	settledJob, settleErr := settleSucceededBeefTVMediaJob(ctx, space, allowanceMin, job.ID, totalDurationSec, outputs, transcript)
	if settleErr != nil {
		return nil, 0, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "结算媒体处理任务失败")
	}
	return settledJob, 100, nil
}

// GetBeefTVMediaJobForSpace polls MPS status (if active), verifies COS outputs,
// settles minutes/quota, signs fresh download URLs, and enforces space isolation.
func GetBeefTVMediaJobForSpace(ctx context.Context, userID int, teamPublicID, jobPublicID string) (*BeefTVMediaJobResponse, error) {
	if userID <= 0 {
		return nil, newCloudSyncError(http.StatusUnauthorized, "unauthorized", "未登录或凭证无效")
	}
	if model.DB == nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "数据库服务暂不可用")
	}
	store := GetCloudSyncBlobStore()
	cfg := GetCloudSyncConfig()
	if (store == nil && GetGlobalCloudSyncCOSStore() == nil) || cfg.EffectiveAccessMode() == CloudSyncAccessModeDisabled {
		return nil, newCloudSyncError(http.StatusServiceUnavailable, "media_service_disabled", "云端媒体处理服务尚未启用")
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}

	pubID := strings.TrimSpace(jobPublicID)
	if pubID == "" || len(pubID) > 64 {
		return nil, newCloudSyncError(http.StatusNotFound, "media_job_not_found", "任务不存在")
	}
	var job model.BeefTVMediaJob
	if err := model.DB.WithContext(ctx).Where("public_id = ?", pubID).First(&job).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newCloudSyncError(http.StatusNotFound, "media_job_not_found", "任务不存在")
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "查询任务失败")
	}
	if job.ScopeType != mediaScopeType(space) || job.ScopeID != mediaScopeID(space) {
		return nil, newCloudSyncError(http.StatusNotFound, "media_job_not_found", "任务不存在")
	}

	var jobMeta beefTVMediaJobMeta
	_ = json.Unmarshal([]byte(job.InputSummaryJSON), &jobMeta)
	jobStore := cloudSyncStoreForBackend(jobMeta.effectiveStorageBackend(), store)
	resolvedJob, progress, err := reconcileBeefTVMediaJob(ctx, store, space, &job)
	if err != nil {
		return nil, err
	}
	return buildMediaJobResponse(ctx, jobStore, space, resolvedJob, progress)
}

// StartBeefTVMediaReconcilerTask launches the master-only periodic worker that
// reconciles abandoned queued/processing MPS jobs so settlements and refunds
// still complete without an active client poll.
func StartBeefTVMediaReconcilerTask() {
	beefTVMediaReconcilerOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			ticker := time.NewTicker(beefTVMediaReconcilerInterval)
			defer ticker.Stop()
			for range ticker.C {
				runCtx, cancel := context.WithTimeout(context.Background(), beefTVMediaReconcilerTickTimeout)
				RunBeefTVMediaReconcilerOnce(runCtx)
				cancel()
			}
		})
	})
}

func settlementSpaceForJob(ctx context.Context, j model.BeefTVMediaJob) (cloudSyncSpaceContext, bool) {
	nowUnix := cloudSyncNow().Unix()
	if j.TeamID > 0 {
		var team model.BeefTVTeam
		_ = model.DB.WithContext(ctx).Select("public_id, name").Where("id = ?", j.TeamID).First(&team).Error
		space := cloudSyncSpaceContext{
			TeamID:       j.TeamID,
			TeamPublicID: team.PublicID,
			TeamName:     team.Name,
			CallerUserID: j.UserID,
			SpaceType:    CloudSyncSpaceTypeTeam,
			ScopeType:    model.BeefTVMediaScopeTeam,
			ScopeID:      j.TeamID,
			UsageMonth:   j.BillingMonth,
		}
		if eff, err := model.ResolveEffectiveTeamMembership(j.TeamID, nowUnix); err == nil && eff != nil {
			space.PlanCode = eff.PlanCode
			space.PlanStatus = eff.Status
			space.WebAccessEnabled = eff.WebAccessEnabled
			space.MonthlyCloudExportMinutes = eff.MonthlyCloudExportMinutes
		}
		return space, true
	}
	space := cloudSyncSpaceContext{
		OwnerUserID:  j.UserID,
		CallerUserID: j.UserID,
		SpaceType:    CloudSyncSpaceTypePersonal,
		ScopeType:    model.BeefTVMediaScopePersonal,
		ScopeID:      j.UserID,
		UsageMonth:   j.BillingMonth,
	}
	if eff, err := model.ResolveEffectiveUserMembership(j.UserID, nowUnix); err == nil && eff != nil {
		space.PlanCode = eff.PlanCode
		space.PlanStatus = eff.Status
		space.WebAccessEnabled = eff.WebAccessEnabled
		space.MonthlyCloudExportMinutes = eff.MonthlyCloudExportMinutes
	}
	return space, true
}

// RunBeefTVMediaReconcilerOnce executes a bounded paginated pass over stale/active
// media jobs on the master node so refunds and settlements never stall even if
// the submitting team member leaves or storage/service flags change.
func RunBeefTVMediaReconcilerOnce(ctx context.Context) {
	if model.DB == nil {
		return
	}
	store := GetCloudSyncBlobStore()
	cutoff := cloudSyncNow().Unix() - 120
	var lastID int64
	for page := 0; page < 5; page++ {
		var jobs []model.BeefTVMediaJob
		if err := model.DB.WithContext(ctx).
			Where("status IN ? AND created_at <= ? AND id > ?", []string{model.BeefTVMediaStatusQueued, model.BeefTVMediaStatusProcessing}, cutoff, lastID).
			Order("id ASC").
			Limit(beefTVMediaReconcilerBatch).
			Find(&jobs).Error; err != nil || len(jobs) == 0 {
			return
		}
		for i := range jobs {
			j := jobs[i]
			lastID = j.ID
			space, ok := settlementSpaceForJob(ctx, j)
			if !ok {
				continue
			}
			if _, _, err := reconcileBeefTVMediaJob(ctx, store, space, &j); err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("beeftv media reconciler skipped job=%s: %v", j.PublicID, err))
			}
		}
		if len(jobs) < beefTVMediaReconcilerBatch {
			return
		}
	}
}

func buildMediaJobResponse(
	ctx context.Context,
	store CloudSyncBlobStore,
	space cloudSyncSpaceContext,
	job *model.BeefTVMediaJob,
	progress int64,
) (*BeefTVMediaJobResponse, error) {
	if job == nil {
		return nil, newCloudSyncError(http.StatusNotFound, "media_job_not_found", "任务不存在")
	}
	var outputs []BeefTVMediaOutputBlob
	if strings.TrimSpace(job.OutputBlobsJSON) != "" && job.OutputBlobsJSON != "[]" {
		_ = json.Unmarshal([]byte(job.OutputBlobsJSON), &outputs)
	}
	if outputs == nil {
		outputs = []BeefTVMediaOutputBlob{}
	}
	if job.Status == model.BeefTVMediaStatusSucceeded && store != nil {
		expiresAt := cloudSyncNow().Add(beefTVMediaPresignTTL).Unix()
		for i := range outputs {
			if signed, err := presignMediaOutputGet(ctx, store, outputs[i].ObjectKey, beefTVMediaPresignTTL); err == nil {
				outputs[i].DownloadURL = signed
				outputs[i].ExpiresAt = expiresAt
			}
		}
	}
	var transcript *tencentmps.TranscriptResult
	if strings.TrimSpace(job.TranscriptJSON) != "" && job.TranscriptJSON != "null" {
		var tr tencentmps.TranscriptResult
		if err := json.Unmarshal([]byte(job.TranscriptJSON), &tr); err == nil {
			transcript = &tr
		}
	}
	if job.Status == model.BeefTVMediaStatusSucceeded {
		progress = 100
	}
	return &BeefTVMediaJobResponse{
		JobID:               job.PublicID,
		Operation:           job.Operation,
		Quality:             job.Quality,
		Status:              job.Status,
		Progress:            progress,
		ScopeType:           job.ScopeType,
		TeamID:              space.TeamPublicID,
		BillingMonth:        job.BillingMonth,
		EstimatedMinutes:    job.EstimatedMinutes,
		ActualMinutes:       job.ActualMinutes,
		IncludedMinutesUsed: job.IncludedMinutesUsed,
		PreholdQuota:        job.PreholdQuota,
		SettledQuota:        job.SettledQuota,
		BillingSettled:      job.BillingSettled,
		Outputs:             outputs,
		Transcript:          transcript,
		ErrorCode:           job.ErrorCode,
		ErrorMessage:        job.ErrorMessage,
		CreatedAt:           job.CreatedAt,
		UpdatedAt:           job.UpdatedAt,
		CompletedAt:         job.CompletedAt,
	}, nil
}

// GetBeefTVMediaQuotaForSpace returns the caller's space monthly MPS minute allowance & pricing.
func GetBeefTVMediaQuotaForSpace(ctx context.Context, userID int, teamPublicID string) (*BeefTVMediaQuotaResponse, error) {
	if userID <= 0 {
		return nil, newCloudSyncError(http.StatusUnauthorized, "unauthorized", "未登录或凭证无效")
	}
	if model.DB == nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "数据库服务暂不可用")
	}
	store := GetCloudSyncBlobStore()
	cfg := GetCloudSyncConfig()
	if (store == nil && GetGlobalCloudSyncCOSStore() == nil) || cfg.EffectiveAccessMode() == CloudSyncAccessModeDisabled {
		return nil, newCloudSyncError(http.StatusServiceUnavailable, "media_service_disabled", "云端媒体处理服务尚未启用")
	}
	if !cfg.IsUserAllowed(userID) {
		return nil, newCloudSyncError(http.StatusForbidden, "sync_beta_restricted", "当前账号暂无权使用云端媒体处理")
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	allowance := float64(max(0, space.MonthlyCloudExportMinutes))
	eligible := space.WebAccessEnabled
	scopeType := mediaScopeType(space)
	scopeID := mediaScopeID(space)
	usageMonth := space.UsageMonth

	var incUsed, ovgUsed float64
	var usage model.BeefTVMediaMonthlyUsage
	findErr := model.DB.WithContext(ctx).
		Where("scope_type = ? AND scope_id = ? AND usage_month = ?", scopeType, scopeID, usageMonth).
		First(&usage).Error
	if findErr == nil {
		incUsed = usage.IncludedMinutesUsed
		ovgUsed = usage.OverageMinutesUsed
	} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
		return nil, newCloudSyncError(http.StatusInternalServerError, "media_internal_error", "查询媒体处理额度失败")
	}
	rem := math.Max(0, math.Round((allowance-incUsed)*1e6)/1e6)
	pricing := BeefTVMediaPricingSchedule{
		Currency:                 "CNY",
		ComposeStandardCNYPerMin: BeefTVMediaComposeStandardCNYPerMin,
		ComposeTopSpeedCNYPerMin: BeefTVMediaComposeTopSpeedCNYPerMin,
		EditCNYPerMin:            BeefTVMediaEditCNYPerMin,
		TranscribeCNYPerMin:      BeefTVMediaTranscribeCNYPerMin,
	}
	if mediaWalletMarketForSpace(ctx, space) == model.WalletMarketGlobal {
		pricing.Currency = "USD"
		pricing.ComposeStandardUSDPerMin = BeefTVMediaComposeStandardUSDPerMin
		pricing.ComposeTopSpeedUSDPerMin = BeefTVMediaComposeTopSpeedUSDPerMin
		pricing.EditUSDPerMin = BeefTVMediaEditUSDPerMin
		pricing.TranscribeUSDPerMin = BeefTVMediaTranscribeUSDPerMin
	}
	return &BeefTVMediaQuotaResponse{
		Eligible:                 eligible && space.CanWrite,
		PlanCode:                 space.PlanCode,
		PlanName:                 LocalizePlanNameForMarket(CloudSyncMarketFromContext(ctx), space.PlanCode, space.PlanName),
		PlanStatus:               space.PlanStatus,
		SpaceType:                space.SpaceType,
		TeamID:                   space.TeamPublicID,
		UsageMonth:               usageMonth,
		IncludedMinutesLimit:     allowance,
		IncludedMinutesUsed:      incUsed,
		IncludedMinutesRemaining: rem,
		OverageMinutesUsed:       ovgUsed,
		Pricing:                  pricing,
	}, nil
}
