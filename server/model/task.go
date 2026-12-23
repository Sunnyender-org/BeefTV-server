package model

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	commonRelay "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
)

type TaskStatus string

func (t TaskStatus) ToVideoStatus() string {
	var status string
	switch t {
	case TaskStatusNotStart, TaskStatusQueued, TaskStatusSubmitted, TaskStatusSubmitting:
		status = dto.VideoStatusQueued
	case TaskStatusInProgress:
		status = dto.VideoStatusInProgress
	case TaskStatusSuccess:
		status = dto.VideoStatusCompleted
	case TaskStatusFailure:
		status = dto.VideoStatusFailed
	default:
		status = dto.VideoStatusUnknown // Default fallback
	}
	return status
}

const (
	TaskStatusNotStart   TaskStatus = "NOT_START"
	TaskStatusSubmitted             = "SUBMITTED"
	TaskStatusQueued                = "QUEUED"
	TaskStatusInProgress            = "IN_PROGRESS"
	TaskStatusFailure               = "FAILURE"
	TaskStatusSuccess               = "SUCCESS"
	TaskStatusUnknown               = "UNKNOWN"
)

type Task struct {
	// Immutable create-time projection for indexed market filtering; billing uses PrivateData.WalletMarket.
	SiteMarket string                `json:"-" gorm:"type:varchar(16);default:'';index"`
	ID         int64                 `json:"id" gorm:"primary_key;AUTO_INCREMENT"`
	CreatedAt  int64                 `json:"created_at" gorm:"index"`
	UpdatedAt  int64                 `json:"updated_at"`
	TaskID     string                `json:"task_id" gorm:"type:varchar(191);index"` // 第三方id，不一定有/ song id\ Task id
	Platform   constant.TaskPlatform `json:"platform" gorm:"type:varchar(30);index"` // 平台
	UserId     int                   `json:"user_id" gorm:"index"`
	Group      string                `json:"group" gorm:"type:varchar(50)"` // 修正计费用
	ChannelId  int                   `json:"channel_id" gorm:"index"`
	Quota      int                   `json:"quota"`
	Action     string                `json:"action" gorm:"type:varchar(40);index"` // 任务类型, song, lyrics, description-mode
	Status     TaskStatus            `json:"status" gorm:"type:varchar(20);index"` // 任务状态
	FailReason string                `json:"fail_reason"`
	SubmitTime int64                 `json:"submit_time" gorm:"index"`
	StartTime  int64                 `json:"start_time" gorm:"index"`
	FinishTime int64                 `json:"finish_time" gorm:"index"`
	Progress   string                `json:"progress" gorm:"type:varchar(20);index"`
	Properties Properties            `json:"properties" gorm:"type:json"`
	Username   string                `json:"username,omitempty" gorm:"-"`
	// 禁止返回给用户，内部可能包含key等隐私信息
	PrivateData TaskPrivateData `json:"-" gorm:"column:private_data;type:json"`
	Data        json.RawMessage `json:"data" gorm:"type:json"`
}

func (t *Task) SetData(data any) {
	b, _ := common.Marshal(data)
	t.Data = json.RawMessage(b)
}

func (t *Task) GetData(v any) error {
	return common.Unmarshal(t.Data, &v)
}

type Properties struct {
	Input             string `json:"input"`
	UpstreamModelName string `json:"upstream_model_name,omitempty"`
	OriginModelName   string `json:"origin_model_name,omitempty"`
	VideoProvider     string `json:"video_provider,omitempty"`
	// Deleted hides the task from public list/content without removing the ledger row.
	Deleted bool `json:"deleted,omitempty"`
}

func (m *Properties) Scan(val interface{}) error {
	bytesValue, _ := val.([]byte)
	if len(bytesValue) == 0 {
		*m = Properties{}
		return nil
	}
	return common.Unmarshal(bytesValue, m)
}

func (m Properties) Value() (driver.Value, error) {
	if m == (Properties{}) {
		return nil, nil
	}
	return common.Marshal(m)
}

type TaskPrivateData struct {
	MediaProtocol                 string                `json:"media_protocol,omitempty"`
	MediaDispatchStarted          bool                  `json:"media_dispatch_started,omitempty"`
	MediaDispatchStartedAt        int64                 `json:"media_dispatch_started_at,omitempty"`
	DirectImageDelivery           bool                  `json:"direct_image_delivery,omitempty"`
	DirectVideoDelivery           bool                  `json:"direct_video_delivery,omitempty"`
	DirectVideoDeliveryByChannel  bool                  `json:"direct_video_delivery_by_channel,omitempty"`
	VideoDeliveryManaged          bool                  `json:"video_delivery_managed,omitempty"`
	ImageRecovery                 *ImageRecovery        `json:"image_recovery,omitempty"`
	VideoFallbackHistory          []VideoFaceFallback   `json:"video_fallback_history,omitempty"`
	VideoSubmitAttempt            int                   `json:"video_submit_attempt,omitempty"`
	VideoRoutePinned              bool                  `json:"video_route_pinned,omitempty"`
	VideoFaceFallback             *VideoFaceFallback    `json:"video_face_fallback,omitempty"`
	VideoFaceRejection            string                `json:"video_face_rejection,omitempty"`
	VideoProviderBaseURL          string                `json:"video_provider_base_url,omitempty"`
	VideoSubmissionDiagnostic     string                `json:"video_submission_diagnostic,omitempty"`
	VideoSubmissionHTTPStatus     int                   `json:"video_submission_http_status,omitempty"`
	VideoAcceptanceQuota          *int                  `json:"video_acceptance_quota,omitempty"`
	VideoAcceptanceBillingContext *TaskBillingContext   `json:"video_acceptance_billing_context,omitempty"`
	VideoSubmissionID             string                `json:"video_submission_id,omitempty"`
	SubmitPriority                string                `json:"submit_priority,omitempty"`
	ExecPool                      string                `json:"exec_pool,omitempty"`
	VideoDispatchStarted          bool                  `json:"video_dispatch_started,omitempty"`
	VideoDispatchStartedAt        int64                 `json:"video_dispatch_started_at,omitempty"`
	Key                           string                `json:"key,omitempty"`
	CredentialFingerprint         string                `json:"credential_fingerprint,omitempty"`
	UpstreamTaskID                string                `json:"upstream_task_id,omitempty"` // 上游真实 task ID
	UpstreamRequestID             string                `json:"upstream_request_id,omitempty"`
	QueuePosition                 *int                  `json:"queue_position,omitempty"`
	ResultURL                     string                `json:"result_url,omitempty"`           // 任务成功后的结果 URL（视频地址等）
	LastFrameURL                  string                `json:"last_frame_url,omitempty"`       // 可选：任务成功后的尾帧图片 URL
	ResultObjectKey               string                `json:"result_object_key,omitempty"`    // 受管对象存储 key；禁止返回给用户
	ResultArtifacts               []ManagedTaskArtifact `json:"result_artifacts,omitempty"`     // 多产物（如分轨多音频、翻译配音视频+音频）的受管对象存储清单
	Subtitles                     *ManagedTaskSubtitles `json:"subtitles,omitempty"`            // 受管任务的源/目标字幕正文
	VideoDeliveryState            string                `json:"video_delivery_state,omitempty"` // public delivery projection, updated with its outbox
	VideoDeliveryErrorCode        string                `json:"video_delivery_error_code,omitempty"`
	FailureErrorCode              string                `json:"failure_error_code,omitempty"`
	ExternalVideoOutput           bool                  `json:"external_video_output,omitempty"` // 调用方自管存储；不得持久化其预签名 URL
	ReferenceVideoObjectKeys      []string              `json:"reference_video_object_keys,omitempty"`
	ReferenceMediaKinds           []string              `json:"reference_media_kinds,omitempty"`
	// 计费上下文：用于异步退款/差额结算（轮询阶段读取）
	BillingSource           string `json:"billing_source,omitempty"` // "wallet" 或 "subscription"
	ImageCompositeFunding   bool   `json:"image_composite_funding,omitempty"`
	SubscriptionId          int    `json:"subscription_id,omitempty"` // 订阅 ID，用于订阅退款
	SubscriptionPreConsumed int64  `json:"subscription_pre_consumed,omitempty"`
	WalletPreConsumed       int64  `json:"wallet_pre_consumed,omitempty"`
	// Original hold at first reserve. Acceptance may change Wallet/Subscription
	// preconsume; this stays the usage-log 预扣.
	OriginalReservedQuota       int64               `json:"original_reserved_quota,omitempty"`
	WalletMarket                string              `json:"wallet_market,omitempty"`
	TeamID                      int                 `json:"team_id,omitempty"`
	TeamPublicID                string              `json:"team_public_id,omitempty"`
	TeamBillingMonth            string              `json:"team_billing_month,omitempty"`
	BillingReservationRequestID string              `json:"billing_reservation_request_id,omitempty"`
	FundingRequestID            string              `json:"funding_request_id,omitempty"`
	SubscriptionPeriodEpoch     *int64              `json:"subscription_period_epoch,omitempty"`
	BillingState                string              `json:"billing_state,omitempty"`
	BillingAppliedDelta         int64               `json:"billing_applied_delta,omitempty"`
	BillingShortfallQuota       int64               `json:"billing_shortfall_quota,omitempty"`
	TokenId                     int                 `json:"token_id,omitempty"`        // 令牌 ID，用于令牌额度退款
	BillingContext              *TaskBillingContext `json:"billing_context,omitempty"` // 计费参数快照（用于轮询阶段重新计算）
}

type ManagedTaskArtifact struct {
	Kind        string         `json:"kind"`                 // "audio" or "video"
	ObjectKey   string         `json:"object_key,omitempty"` // owned COS object key once transferred
	SourceURL   string         `json:"source_url,omitempty"` // internal upstream URL; never returned publicly
	Bytes       int64          `json:"bytes,omitempty"`
	ContentType string         `json:"content_type,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

type ManagedTaskSubtitles struct {
	Format         string `json:"format,omitempty"`
	OriginText     string `json:"origin_text,omitempty"`
	TranslatedText string `json:"translated_text,omitempty"`
	TargetLang     string `json:"target_lang,omitempty"`
}

// VideoFaceFallback records why a rejected channel could safely be replaced.
// The legacy singleton retains the FIRST channel for original reserve attribution;
// VideoFallbackHistory records every rejected attempt for replay exclusion.
type VideoFaceFallback struct {
	ChannelID      int    `json:"channel_id"`
	UpstreamTaskID string `json:"upstream_task_id,omitempty"`
	ErrorCode      string `json:"error_code"`
	CreatedAt      int64  `json:"created_at"`
}

// TaskBillingContext 记录任务提交时的计费参数，以便轮询阶段可以重新计算额度。
type TaskBillingContext struct {
	WandVideoBilling    *commonRelay.WandVideoBilling `json:"wand_video_billing,omitempty"`
	VideoSecondBilling  map[string]any                `json:"video_second_billing,omitempty"`
	PricebookID         string                        `json:"pricebook_id,omitempty"`
	PricingVersion      string                        `json:"pricing_version,omitempty"`
	BillingCurrency     string                        `json:"billing_currency,omitempty"`
	ModelPrice          float64                       `json:"model_price,omitempty"`           // 模型单价
	DowngradeModelPrice float64                       `json:"downgrade_model_price,omitempty"` // 降级结算模型单价（如 wan3.0-video-prime 降级为 wan3.0-video）
	GroupRatio          float64                       `json:"group_ratio,omitempty"`           // 分组倍率
	ModelRatio          float64                       `json:"model_ratio,omitempty"`           // 模型倍率
	OtherRatios         map[string]float64            `json:"other_ratios,omitempty"`          // 附加倍率（时长、分辨率等）
	OriginModelName     string                        `json:"origin_model_name,omitempty"`     // 模型名称，必须为OriginModelName
	PerCallBilling      bool                          `json:"per_call_billing,omitempty"`      // 按次计费：跳过轮询阶段的差额结算
	PreConsumed         bool                          `json:"pre_consumed,omitempty"`          // 任务创建时已完成预扣
}

// GetUpstreamTaskID 获取上游真实 task ID（用于与 provider 通信）
// 旧数据没有 UpstreamTaskID 时，TaskID 本身就是上游 ID
func (t *Task) GetUpstreamTaskID() string {
	if t.PrivateData.UpstreamTaskID != "" {
		return t.PrivateData.UpstreamTaskID
	}
	return t.TaskID
}

// GetResultURL 获取任务结果 URL（视频地址等）
// 新数据存在 PrivateData.ResultURL 中；旧数据回退到 FailReason（历史兼容）
func (t *Task) GetResultURL() string {
	if t.ResultHidden() {
		return ""
	}
	if t.Platform == constant.TaskPlatformTokenHub3D {
		if t.Status != TaskStatusSuccess || (t.PrivateData.BillingState != "" && t.PrivateData.BillingState != TaskBillingSettled) {
			return ""
		}
		origin := system_setting.ServerAddress
		if t.PrivateData.WalletMarket == WalletMarketEnterprise {
			origin = constant.EnterpriseOrigin
		}
		return fmt.Sprintf("%s/v1/3d/tasks/%s/content", origin, t.TaskID)
	}
	if t.PrivateData.DirectVideoDelivery && strings.TrimSpace(t.PrivateData.ResultObjectKey) == "" {
		if t.Status != TaskStatusSuccess || (t.PrivateData.BillingState != "" && t.PrivateData.BillingState != TaskBillingSettled) {
			return ""
		}
		return t.DirectVideoSource()
	}
	source := t.PrivateData.ResultURL
	if source == "" {
		source = t.FailReason
	}
	if t.PrivateData.VideoDeliveryState != "" || (IsVideoTaskPlatform(t.Platform) && videoSourceContainsCredential(source, t.PrivateData.Key)) {
		origin := system_setting.ServerAddress
		if t.PrivateData.WalletMarket == WalletMarketEnterprise {
			origin = constant.EnterpriseOrigin
		}
		return fmt.Sprintf("%s/v1/videos/%s/content", origin, t.TaskID)
	}
	return source
}

func (t *Task) PublicFailReason() string {
	return t.PublicFailReasonForLang(true)
}

func (t *Task) PublicFailReasonForLang(zh bool) string {
	if IsVideoTaskPlatform(t.Platform) && videoSourceContainsCredential(t.FailReason, t.PrivateData.Key) {
		return ""
	}
	trimmed := strings.TrimSpace(t.FailReason)
	lowerTrimmed := strings.ToLower(trimmed)
	hasUpstreamReqID := commonRelay.ContainsTaskPublicRequestID(trimmed)
	hasFailureURL := t.Status != TaskStatusSuccess && (strings.Contains(lowerTrimmed, "https://") || strings.Contains(lowerTrimmed, "http://"))
	if trimmed != "" && (hasFailureURL || commonRelay.ShouldNormalizeTaskPublicError(t.PrivateData.FailureErrorCode, trimmed)) {
		fallbackCode := "video_generation_failed"
		if code := strings.TrimSpace(t.PrivateData.FailureErrorCode); code != "" {
			fallbackCode = code
		}
		msg, code := commonRelay.NormalizeTaskPublicErrorForLang(trimmed, fallbackCode, t.PrivateData.ReferenceMediaKinds, zh)
		if msg != "" {
			isPureVideo := IsVideoTaskPlatform(t.Platform) &&
				!constant.IsMediaUpscalePlatform(t.Platform) &&
				!constant.IsMPSTaskPlatform(t.Platform)
			if !isPureVideo {
				if zh {
					switch code {
					case "upstream_crowded":
						return commonRelay.NeutralCrowdedTaskPublicMessage
					case "upstream_error":
						return commonRelay.NeutralInternalTaskPublicMessage
					}
				} else {
					switch code {
					case "upstream_crowded":
						return "The generation channel is currently busy; no charge was incurred, please retry later"
					case "upstream_error":
						return "Upstream service encountered an internal error; no charge was incurred, please retry later"
					}
				}
			}
			return msg
		}
		if hasUpstreamReqID || hasFailureURL {
			return ""
		}
	}
	return t.FailReason
}

// GenerateTaskID 生成对外暴露的 task_xxxx 格式 ID
func GenerateTaskID() string {
	key, _ := common.GenerateRandomCharsKey(32)
	return "task_" + key
}

func LooksLikeOfficialVideoTaskID(id string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(id)), "cgt-")
}

func TaskDataID(data json.RawMessage) string {
	if len(data) == 0 {
		return ""
	}
	var payload struct {
		ID string `json:"id"`
	}
	if err := common.Unmarshal(data, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.ID)
}

func OfficialVideoTaskID(task *Task) string {
	if task == nil {
		return ""
	}
	for _, id := range []string{task.PrivateData.UpstreamTaskID, TaskDataID(task.Data)} {
		if LooksLikeOfficialVideoTaskID(id) && id != task.TaskID {
			return id
		}
	}
	return ""
}

func isUsableAdminUpstreamID(id, publicTaskID string) bool {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || trimmed == strings.TrimSpace(publicTaskID) {
		return false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "local:") {
		return false
	}
	return true
}

type taskDataNestedIDs struct {
	ID        string `json:"id"`
	TaskID    string `json:"task_id"`
	TaskIdAlt string `json:"taskId"`
	RequestID string `json:"request_id"`
	ReqIdAlt  string `json:"requestId"`
}

func taskDataUpstreamFallbackID(data json.RawMessage, publicTaskID string) string {
	if len(data) == 0 {
		return ""
	}
	var payload struct {
		TaskID    string          `json:"task_id"`
		TaskIdAlt string          `json:"taskId"`
		RequestID string          `json:"request_id"`
		ReqIdAlt  string          `json:"requestId"`
		Response  json.RawMessage `json:"Response"`
		Data      json.RawMessage `json:"data"`
	}
	if err := common.Unmarshal(data, &payload); err != nil {
		return ""
	}
	candidates := []string{
		payload.TaskID,
		payload.TaskIdAlt,
	}
	if len(payload.Response) > 0 {
		var tcResp struct {
			TaskId    string `json:"TaskId"`
			RequestId string `json:"RequestId"`
		}
		if common.Unmarshal(payload.Response, &tcResp) == nil {
			candidates = append(candidates, tcResp.TaskId, tcResp.RequestId)
		}
	}
	if len(payload.Data) > 0 {
		var nested taskDataNestedIDs
		if common.Unmarshal(payload.Data, &nested) == nil {
			candidates = append(candidates, nested.ID, nested.TaskID, nested.TaskIdAlt, nested.RequestID, nested.ReqIdAlt)
		} else {
			var nestedSlice []taskDataNestedIDs
			if common.Unmarshal(payload.Data, &nestedSlice) == nil && len(nestedSlice) > 0 {
				first := nestedSlice[0]
				candidates = append(candidates, first.ID, first.TaskID, first.TaskIdAlt, first.RequestID, first.ReqIdAlt)
			}
		}
	}
	candidates = append(candidates, payload.RequestID, payload.ReqIdAlt)
	for _, id := range candidates {
		if isUsableAdminUpstreamID(id, publicTaskID) {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

// AdminUpstreamTaskID returns the upstream supplier task ID or request ID for
// authenticated operator views across all async platforms (Seedance cgt-*,
// Tencent MPS WorkflowTask-*, Tencent VOD task IDs, MiniMax, fal, or provider
// RequestId fallbacks). Must only be exposed via admin DTOs.
func AdminUpstreamTaskID(task *Task) string {
	if task == nil {
		return ""
	}
	for _, id := range []string{task.PrivateData.UpstreamTaskID, TaskDataID(task.Data)} {
		if isUsableAdminUpstreamID(id, task.TaskID) {
			return strings.TrimSpace(id)
		}
	}
	return taskDataUpstreamFallbackID(task.Data, task.TaskID)
}

const (
	TaskUsagePending   = "pending"
	TaskUsageCompleted = "completed"
	TaskUsageFailed    = "failed"
)

// TaskUsageDisplay is the public receipt view of a task row. It does not
// change the journal: reserved stays reserved, charged is the paid net.
type TaskUsageDisplay struct {
	State           string
	ReservedQuota   int
	ChargedQuota    int
	AdjustmentQuota int
}

func TaskUsageDisplayOf(task *Task) TaskUsageDisplay {
	if task == nil {
		return TaskUsageDisplay{State: TaskUsagePending}
	}
	reserved := int(task.PrivateData.OriginalReservedQuota)
	if reserved <= 0 {
		reserved = int(task.PrivateData.WalletPreConsumed) + int(task.PrivateData.SubscriptionPreConsumed)
	}
	settled := task.PrivateData.BillingState == TaskBillingSettled || task.PrivateData.BillingState == TaskBillingRefunded
	if reserved <= 0 {
		if settled && task.PrivateData.BillingAppliedDelta != 0 {
			reserved = task.Quota - int(task.PrivateData.BillingAppliedDelta)
		} else {
			reserved = task.Quota
		}
	}
	if reserved < 0 {
		reserved = 0
	}

	state := TaskUsagePending
	charged := reserved
	if settled {
		if task.Status == TaskStatusFailure || task.PrivateData.BillingState == TaskBillingRefunded {
			state = TaskUsageFailed
		} else {
			state = TaskUsageCompleted
		}
		charged = task.Quota - int(task.PrivateData.BillingShortfallQuota)
		if charged < 0 {
			charged = 0
		}
	} else if task.Status == TaskStatusSuccess && !task.FalUpscaleInvoicePending() &&
		task.PrivateData.WalletPreConsumed == 0 &&
		task.PrivateData.SubscriptionPreConsumed == 0 &&
		task.PrivateData.OriginalReservedQuota == 0 {
		state = TaskUsageCompleted
		charged = task.Quota
		if reserved == 0 {
			reserved = charged
		}
	} else if task.Status == TaskStatusFailure && task.Quota == 0 {
		state = TaskUsageFailed
		charged = 0
	}

	return TaskUsageDisplay{
		State:           state,
		ReservedQuota:   reserved,
		ChargedQuota:    charged,
		AdjustmentQuota: charged - reserved,
	}
}

// HydrateOriginalReservedQuota copies the first video-reserve amount onto
// older rows that never stored it. Display only; it does not write the journal.
func HydrateOriginalReservedQuota(tasks []*Task) {
	if DB == nil || len(tasks) == 0 {
		return
	}
	ids := make([]string, 0, len(tasks))
	seen := make(map[string]struct{}, len(tasks))
	for _, task := range tasks {
		if task == nil || task.PrivateData.OriginalReservedQuota > 0 {
			continue
		}
		id := task.PrivateData.VideoSubmissionID
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return
	}
	var rows []VideoSubmission
	if err := DB.Select("id", "reserved_quota").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return
	}
	byID := make(map[string]int, len(rows))
	for _, row := range rows {
		if row.ReservedQuota > 0 {
			byID[row.ID] = row.ReservedQuota
		}
	}
	for _, task := range tasks {
		if task == nil || task.PrivateData.OriginalReservedQuota > 0 {
			continue
		}
		if quota := byID[task.PrivateData.VideoSubmissionID]; quota > 0 {
			task.PrivateData.OriginalReservedQuota = int64(quota)
		}
	}
}

func PersistOfficialVideoTaskID(task *Task) error {
	return SaveOfficialVideoTaskID(task, OfficialVideoTaskID(task))
}

func SaveOfficialVideoTaskID(task *Task, official string) error {
	if task == nil || official == "" || task.PrivateData.UpstreamTaskID == official {
		return nil
	}
	task.PrivateData.UpstreamTaskID = official
	if task.ID == 0 || DB == nil {
		return nil
	}
	return DB.Model(task).Update("private_data", task.PrivateData).Error
}

func (p *TaskPrivateData) Scan(val interface{}) error {
	*p = TaskPrivateData{}
	bytesValue, _ := val.([]byte)
	if len(bytesValue) == 0 {
		return nil
	}
	return common.Unmarshal(bytesValue, p)
}

func (p TaskPrivateData) Value() (driver.Value, error) {
	data, err := common.Marshal(p)
	if err != nil {
		return nil, err
	}
	if string(data) == "{}" {
		return nil, nil
	}
	return data, nil
}

// SyncTaskQueryParams 用于包含所有搜索条件的结构体，可以根据需求添加更多字段
type SyncTaskQueryParams struct {
	SiteMarket     string
	Market         string
	Platform       constant.TaskPlatform
	ChannelID      string
	TaskID         string
	ModelName      string
	Group          string
	Username       string
	UserID         string
	Action         string
	Status         string
	StartTimestamp int64
	EndTimestamp   int64
	UserIDs        []int
}

func taskJSONTextExpr(col string) string {
	if common.UsingMySQL {
		return "CAST(" + col + " AS CHAR)"
	}
	return "CAST(" + col + " AS TEXT)"
}

func applySyncTaskQueryParams(query *gorm.DB, queryParams SyncTaskQueryParams, isAdmin bool) *gorm.DB {
	if isAdmin {
		if queryParams.ChannelID != "" {
			query = query.Where("channel_id = ?", queryParams.ChannelID)
		}
		if queryParams.UserID != "" {
			query = query.Where("user_id = ?", queryParams.UserID)
		}
		if len(queryParams.UserIDs) != 0 {
			query = query.Where("user_id in (?)", queryParams.UserIDs)
		}
		if username := strings.TrimSpace(queryParams.Username); username != "" {
			pattern := "%" + escapeLikeLiteral(username) + "%"
			query = query.Where("user_id IN (SELECT id FROM users WHERE username = ? OR username LIKE ? ESCAPE '!')", username, pattern)
		}
		switch strings.ToLower(strings.TrimSpace(queryParams.Market)) {
		case WalletMarketEnterprise:
			query = query.Where("site_market = ?", WalletMarketEnterprise)
		case WalletMarketGlobal:
			query = query.Where("site_market = ?", WalletMarketGlobal)
		case WalletMarketDomestic:
			query = query.Where("(site_market = ? OR site_market = '' OR site_market IS NULL)", WalletMarketDomestic)
		}
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if taskID := strings.TrimSpace(queryParams.TaskID); taskID != "" {
		if strings.HasPrefix(taskID, "task_") {
			query = query.Where("task_id = ?", taskID)
		} else {
			pattern := "%" + escapeLikeLiteral(taskID) + "%"
			query = query.Where(
				"(task_id = ? OR "+taskJSONTextExpr("private_data")+" LIKE ? ESCAPE '!' OR "+taskJSONTextExpr("data")+" LIKE ? ESCAPE '!')",
				taskID, pattern, pattern,
			)
		}
	}
	if modelName := strings.TrimSpace(queryParams.ModelName); modelName != "" {
		pattern := "%" + escapeLikeLiteral(modelName) + "%"
		query = query.Where(taskJSONTextExpr("properties")+" LIKE ? ESCAPE '!'", pattern)
	}
	if group := strings.TrimSpace(queryParams.Group); group != "" {
		query = query.Where(quotedLogGroupCol()+" = ?", group)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	return query
}

// OriginCredentialFingerprint returns the stable non-secret fingerprint of the
// upstream credential that created this task, falling back to PrivateData.Key
// for legacy rows created before CredentialFingerprint was persisted.
func (t *Task) OriginCredentialFingerprint() string {
	if t == nil {
		return ""
	}
	if fp := strings.TrimSpace(t.PrivateData.CredentialFingerprint); fp != "" {
		return fp
	}
	return ChannelCredentialFingerprint(t.PrivateData.Key)
}

func InitTask(platform constant.TaskPlatform, relayInfo *commonRelay.RelayInfo) *Task {
	properties := Properties{}
	privateData := TaskPrivateData{
		WalletMarket:     normalizeWalletMarket(relayInfo.WalletMarket),
		TeamID:           relayInfo.TeamID,
		TeamPublicID:     relayInfo.TeamPublicID,
		FundingRequestID: relayInfo.RequestId,
	}
	if relayInfo != nil && relayInfo.ChannelMeta != nil {
		if fp := ChannelCredentialFingerprint(relayInfo.ChannelMeta.ApiKey); fp != "" {
			privateData.CredentialFingerprint = fp
		}
		if relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeGemini ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeVertexAi ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeDoubaoVideo ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeHiggsfield ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeSandAI ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeKlingV4 ||
			ratio_setting.IsTokenHubMagiRoute(relayInfo.ChannelMeta.ChannelType, relayInfo.ChannelMeta.ApiKey, relayInfo.UsingGroup, relayInfo.OriginModelName, relayInfo.UpstreamModelName) ||
			ratio_setting.IsVODMagiRoute(relayInfo.ChannelMeta.ChannelType, relayInfo.ChannelMeta.ApiKey, relayInfo.UsingGroup, relayInfo.OriginModelName, relayInfo.UpstreamModelName) ||
			ratio_setting.IsVODKlingRoute(relayInfo.ChannelMeta.ChannelType, relayInfo.ChannelMeta.ApiKey, relayInfo.UsingGroup, relayInfo.OriginModelName, relayInfo.UpstreamModelName) ||
			ratio_setting.IsVODPixVerseRoute(relayInfo.ChannelMeta.ChannelType, relayInfo.ChannelMeta.ApiKey, relayInfo.UsingGroup, relayInfo.OriginModelName, relayInfo.UpstreamModelName) ||
			constant.IsMPSTaskPlatform(platform) {
			privateData.Key = relayInfo.ChannelMeta.ApiKey
		}
		if relayInfo.UpstreamModelName != "" {
			properties.UpstreamModelName = relayInfo.UpstreamModelName
		}
		if relayInfo.OriginModelName != "" {
			properties.OriginModelName = relayInfo.OriginModelName
			if relayInfo.ChannelType == constant.ChannelTypeSora && relayInfo.ChannelSetting.LaoliVideo != nil {
				properties.VideoProvider = "laoli"
				privateData.Key = relayInfo.ApiKey
				privateData.VideoProviderBaseURL = relayInfo.ChannelBaseUrl
			}
		}
	}

	// 使用预生成的公开 ID（如果有），否则新生成
	taskID := ""
	if relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.PublicTaskID != "" {
		taskID = relayInfo.TaskRelayInfo.PublicTaskID
	} else {
		taskID = GenerateTaskID()
	}

	t := &Task{
		TaskID:      taskID,
		UserId:      relayInfo.UserId,
		Group:       relayInfo.UsingGroup,
		SubmitTime:  time.Now().Unix(),
		Status:      TaskStatusNotStart,
		Progress:    "0%",
		ChannelId:   relayInfo.ChannelId,
		Platform:    platform,
		Properties:  properties,
		PrivateData: privateData,
	}
	return t
}

func TaskGetAllUserTask(userId int, startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	query := applySyncTaskQueryParams(scopeTaskEnterpriseMarket(DB.Where("user_id = ?", userId), queryParams.SiteMarket), queryParams, false)
	if err := query.Omit("channel_id").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error; err != nil {
		return nil
	}
	return tasks
}

func TaskGetAllTasks(startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	query := applySyncTaskQueryParams(DB, queryParams, true)
	if err := query.Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error; err != nil {
		return nil
	}
	return tasks
}

func GetTimedOutUnfinishedTasks(cutoffUnix int64, limit int) []*Task {
	var tasks []*Task
	err := DB.Where("progress != ?", "100%").
		Where("status NOT IN ?", []string{TaskStatusFailure, TaskStatusSuccess}).
		// Only legacy non-video tasks may expire locally. Video execution can
		// still be active upstream; missing status requires reconciliation, not
		// an inferred failure/refund. Filter before LIMIT to avoid starvation.
		Where("platform IN ?", []constant.TaskPlatform{constant.TaskPlatformSuno, constant.TaskPlatformMidjourney, constant.TaskPlatformGptImage}).
		Where("submit_time < ?", cutoffUnix).
		Order("submit_time").
		Limit(limit).
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

func GetStalePresentationTasks(heartbeatCutoffUnix int64, submitCutoffUnix int64, limit int) []*Task {
	var tasks []*Task
	if limit <= 0 {
		limit = 100
	}
	err := DB.Where("platform = ?", constant.TaskPlatformPresentation).
		Where("progress != ?", "100%").
		Where("status NOT IN ?", []string{TaskStatusFailure, TaskStatusSuccess}).
		Where("(status = ? AND updated_at < ?) OR submit_time < ?", TaskStatusInProgress, heartbeatCutoffUnix, submitCutoffUnix).
		Order("updated_at ASC, submit_time ASC").
		Limit(limit).
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

func GetAllUnFinishSyncTasks(limit int) []*Task {
	var tasks []*Task
	var err error
	// get all tasks progress is not 100%
	err = DB.Where("platform NOT IN ?", []constant.TaskPlatform{constant.TaskPlatformOnlineImage, constant.TaskPlatformOnlineVideoPending}).
		Where("progress != ?", "100%").
		Where("status != ?", TaskStatusFailure).
		Where("status != ?", TaskStatusSuccess).
		Limit(limit).
		Order("id").
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

func GetByOnlyTaskId(taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("task_id = ?", taskId).First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

func GetByTaskId(userId int, taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("user_id = ? and task_id = ?", userId, taskId).
		First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

func ResolveUserDraftVideoTask(userId int, draftTaskID string) (*Task, bool, error) {
	draftTaskID = strings.TrimSpace(draftTaskID)
	if draftTaskID == "" || DB == nil {
		return nil, false, nil
	}
	if task, exist, err := GetByTaskId(userId, draftTaskID); err != nil || exist {
		return task, exist, err
	}
	if strings.HasPrefix(draftTaskID, "task_") {
		return nil, false, nil
	}
	var tasks []*Task
	if err := DB.Where("user_id = ?", userId).Order("id desc").Limit(100).Find(&tasks).Error; err != nil {
		return nil, false, err
	}
	for _, t := range tasks {
		if t == nil {
			continue
		}
		if t.GetUpstreamTaskID() == draftTaskID || OfficialVideoTaskID(t) == draftTaskID {
			return t, true, nil
		}
		if klingDraftID, _, _, ok := ExtractKlingDraftOutput(t.Data); ok && klingDraftID == draftTaskID {
			return t, true, nil
		}
	}
	return nil, false, nil
}

// ExtractKlingDraftOutput extracts the upstream video output ID (draft_id),
// optional draft expiration timestamp (ms), and billable output duration from a
// persisted Kling 4.x poll response stored in Task.Data.
func ExtractKlingDraftOutput(data []byte) (draftID string, expiresAtMs int64, outputDuration float64, ok bool) {
	if len(data) == 0 {
		return "", 0, 0, false
	}
	var parsed struct {
		Data []struct {
			Outputs []struct {
				Type      string          `json:"type"`
				ID        string          `json:"id"`
				Duration  json.RawMessage `json:"duration"`
				ExpiresAt int64           `json:"expires_at"`
			} `json:"outputs"`
			Usage *struct {
				OutputDuration json.RawMessage `json:"output_duration"`
			} `json:"usage"`
		} `json:"data"`
	}
	if err := common.Unmarshal(data, &parsed); err != nil || len(parsed.Data) == 0 {
		return "", 0, 0, false
	}
	item := parsed.Data[0]
	parseDur := func(raw json.RawMessage) float64 {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return 0
		}
		var f float64
		if json.Unmarshal(trimmed, &f) == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 {
			return f
		}
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			if parsedF, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && !math.IsNaN(parsedF) && !math.IsInf(parsedF, 0) && parsedF > 0 {
				return parsedF
			}
		}
		return 0
	}
	if item.Usage != nil {
		outputDuration = parseDur(item.Usage.OutputDuration)
	}
	for _, out := range item.Outputs {
		if strings.EqualFold(strings.TrimSpace(out.Type), "video") && strings.TrimSpace(out.ID) != "" {
			draftID = strings.TrimSpace(out.ID)
			expiresAtMs = out.ExpiresAt
			if outputDuration <= 0 {
				outputDuration = parseDur(out.Duration)
			}
			return draftID, expiresAtMs, outputDuration, true
		}
	}
	return "", 0, outputDuration, false
}

func ExtractDraftTaskDurationSeconds(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	var parsed struct {
		Duration float64 `json:"duration"`
		Response struct {
			Task struct {
				Input struct {
					ModelName    string `json:"ModelName"`
					ModelVersion string `json:"ModelVersion"`
					OutputConfig struct {
						Duration float64 `json:"Duration"`
					} `json:"OutputConfig"`
				} `json:"Input"`
				Output struct {
					Files []struct {
						MetaData *struct {
							VideoDuration float64 `json:"VideoDuration"`
						} `json:"MetaData"`
					} `json:"FileInfos"`
					Usage struct {
						TotalSeconds  float64  `json:"TotalSeconds"`
						OutputSeconds *float64 `json:"OutputSeconds"`
					} `json:"Usage"`
				} `json:"Output"`
			} `json:"AigcVideoTask"`
		} `json:"Response"`
	}
	if err := common.Unmarshal(data, &parsed); err != nil {
		return 0
	}
	isV45VOD := strings.EqualFold(strings.TrimSpace(parsed.Response.Task.Input.ModelName), "Kling") &&
		strings.EqualFold(strings.TrimSpace(parsed.Response.Task.Input.ModelVersion), "4.5-preview")
	seconds := parsed.Duration
	if seconds <= 0 && parsed.Response.Task.Output.Usage.OutputSeconds != nil {
		seconds = *parsed.Response.Task.Output.Usage.OutputSeconds
	}
	maxSeconds := 30.0
	if isV45VOD {
		maxSeconds = 45.0
		if seconds <= 0 && parsed.Response.Task.Output.Usage.TotalSeconds > 0 {
			seconds = parsed.Response.Task.Output.Usage.TotalSeconds
		}
		if seconds <= 0 {
			for _, f := range parsed.Response.Task.Output.Files {
				if f.MetaData != nil && f.MetaData.VideoDuration > 0 && !math.IsNaN(f.MetaData.VideoDuration) && !math.IsInf(f.MetaData.VideoDuration, 0) {
					seconds = math.Round(f.MetaData.VideoDuration)
					break
				}
			}
		}
		if seconds <= 0 {
			cfgDur := parsed.Response.Task.Input.OutputConfig.Duration
			if cfgDur > 0 && !math.IsNaN(cfgDur) && !math.IsInf(cfgDur, 0) {
				seconds = math.Round(cfgDur)
			}
		}
	}
	if seconds <= 0 {
		if _, _, klingDur, ok := ExtractKlingDraftOutput(data); ok && klingDur > 0 {
			seconds = klingDur
			maxSeconds = 45.0
		}
	}
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 || seconds > maxSeconds {
		return 0
	}
	return int(seconds + 0.999999)
}

func GetByTaskIds(userId int, taskIds []any) ([]*Task, error) {
	if len(taskIds) == 0 {
		return nil, nil
	}
	var task []*Task
	var err error
	err = DB.Where("user_id = ? and task_id in (?)", userId, taskIds).
		Find(&task).Error
	if err != nil {
		return nil, err
	}
	return task, nil
}

func (Task *Task) Insert() error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := snapshotTaskSubscriptionPeriod(tx, Task); err != nil {
			return err
		}
		return tx.Create(Task).Error
	})
}

type taskSnapshot struct {
	Status           TaskStatus
	Progress         string
	StartTime        int64
	FinishTime       int64
	FailReason       string
	ResultURL        string
	HasQueuePosition bool
	QueuePosition    int
	Data             json.RawMessage
}

func (s taskSnapshot) Equal(other taskSnapshot) bool {
	return s.Status == other.Status &&
		s.Progress == other.Progress &&
		s.StartTime == other.StartTime &&
		s.FinishTime == other.FinishTime &&
		s.FailReason == other.FailReason &&
		s.ResultURL == other.ResultURL &&
		s.HasQueuePosition == other.HasQueuePosition &&
		s.QueuePosition == other.QueuePosition &&
		bytes.Equal(s.Data, other.Data)
}

func (t *Task) Snapshot() taskSnapshot {
	hasQueuePos := t.PrivateData.QueuePosition != nil
	queuePos := 0
	if hasQueuePos {
		queuePos = *t.PrivateData.QueuePosition
	}
	return taskSnapshot{
		Status:           t.Status,
		Progress:         t.Progress,
		StartTime:        t.StartTime,
		FinishTime:       t.FinishTime,
		FailReason:       t.FailReason,
		ResultURL:        t.PrivateData.ResultURL,
		HasQueuePosition: hasQueuePos,
		QueuePosition:    queuePos,
		Data:             t.Data,
	}
}

func (Task *Task) Update() error {
	var err error
	err = DB.Save(Task).Error
	return err
}

// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus (CAS).
// Returns (true, nil) if this caller won the update, (false, nil) if
// another process already moved the task out of fromStatus.
//
// Uses Model().Select("*").Updates() instead of Save() because GORM's Save
// falls back to INSERT ON CONFLICT when the WHERE-guarded UPDATE matches
// zero rows, which silently bypasses the CAS guard.
func (t *Task) UpdateWithStatus(fromStatus TaskStatus) (bool, error) {
	result := DB.Model(t).Where("status = ?", fromStatus).Select("*").Updates(t)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

func HeartbeatTaskIfStatus(taskID string, status TaskStatus, timestamp int64) (bool, error) {
	result := DB.Model(&Task{}).
		Where("task_id = ? AND status = ?", taskID, status).
		Update("updated_at", timestamp)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// TaskBulkUpdateByID performs an unconditional bulk UPDATE by primary key IDs.
// WARNING: This function has NO CAS (Compare-And-Swap) guard — it will overwrite
// any concurrent status changes. DO NOT use in billing/quota lifecycle flows
// (e.g., timeout, success, failure transitions that trigger refunds or settlements).
// For status transitions that involve billing, use Task.UpdateWithStatus() instead.
func TaskBulkUpdateByID(ids []int64, params map[string]any) error {
	if len(ids) == 0 {
		return nil
	}
	return DB.Model(&Task{}).
		Where("id in (?)", ids).
		Updates(params).Error
}

type TaskQuotaUsage struct {
	Mode  string  `json:"mode"`
	Count float64 `json:"count"`
}

// TaskCountAllTasks returns total tasks that match the given query params (admin usage)
func TaskCountAllTasks(queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := applySyncTaskQueryParams(DB.Model(&Task{}), queryParams, true)
	_ = query.Count(&total).Error
	return total
}

// TaskCountAllUserTask returns total tasks for given user
func TaskCountAllUserTask(userId int, queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := applySyncTaskQueryParams(scopeTaskEnterpriseMarket(DB.Model(&Task{}).Where("user_id = ?", userId), queryParams.SiteMarket), queryParams, false)
	_ = query.Count(&total).Error
	return total
}

// UserTaskSummary aggregates customer-visible task billing totals across all
// matching rows using the same settlement semantics as TaskUsageDisplayOf and
// online image billing ledgers.
type UserTaskSummary struct {
	TotalCount           int64 `json:"total_count"`
	CompletedCount       int64 `json:"completed_count"`
	PendingCount         int64 `json:"pending_count"`
	FailedCount          int64 `json:"failed_count"`
	ChargedQuota         int64 `json:"charged_quota"`
	PendingReservedQuota int64 `json:"pending_reserved_quota"`
}

const userTaskSummaryBatchSize = 500

func TaskSummarizeUserTasks(ctx context.Context, userId int, queryParams SyncTaskQueryParams) (UserTaskSummary, error) {
	var summary UserTaskSummary
	if DB == nil || userId <= 0 {
		return summary, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var lastID int64
	for {
		var batch []*Task
		q := applySyncTaskQueryParams(
			scopeTaskEnterpriseMarket(DB.WithContext(ctx).Model(&Task{}).Where("user_id = ?", userId), queryParams.SiteMarket),
			queryParams,
			false,
		).Select("id, task_id, user_id, platform, status, quota, private_data").
			Where("id > ?", lastID).
			Order("id ASC").
			Limit(userTaskSummaryBatchSize)
		if err := q.Find(&batch).Error; err != nil {
			return UserTaskSummary{}, err
		}
		if len(batch) == 0 {
			break
		}
		lastID = batch[len(batch)-1].ID

		var needsReserveHydration []*Task
		var onlineImageIDs []string
		for _, task := range batch {
			if task == nil {
				continue
			}
			if task.Platform == constant.TaskPlatformOnlineImage && task.TaskID != "" {
				onlineImageIDs = append(onlineImageIDs, task.TaskID)
				continue
			}
			if task.PrivateData.OriginalReservedQuota <= 0 &&
				task.PrivateData.VideoSubmissionID != "" {
				needsReserveHydration = append(needsReserveHydration, task)
			}
		}
		if len(needsReserveHydration) > 0 {
			HydrateOriginalReservedQuota(needsReserveHydration)
		}
		onlineLedgers := map[string]OnlineTaskBillingLedger{}
		if len(onlineImageIDs) > 0 {
			var ledgers []OnlineTaskBillingLedger
			if err := DB.WithContext(ctx).Where("user_id = ? AND task_id IN ?", userId, onlineImageIDs).Find(&ledgers).Error; err != nil {
				return UserTaskSummary{}, err
			}
			for _, ledger := range ledgers {
				onlineLedgers[ledger.TaskID] = ledger
			}
		}
		for _, task := range batch {
			if task == nil {
				continue
			}
			summary.TotalCount++
			if ledger, ok := onlineLedgers[task.TaskID]; ok && task.Platform == constant.TaskPlatformOnlineImage {
				switch ledger.State {
				case OnlineTaskBillingStateSettled:
					summary.CompletedCount++
					charged := ledger.ActualQuota - ledger.ShortfallQuota
					if charged < 0 {
						charged = 0
					}
					summary.ChargedQuota += charged
				case OnlineTaskBillingStateRefunded:
					summary.FailedCount++
				default:
					summary.PendingCount++
					if ledger.ReservedQuota > 0 {
						summary.PendingReservedQuota += ledger.ReservedQuota
					}
				}
				continue
			}
			usage := TaskUsageDisplayOf(task)
			switch usage.State {
			case TaskUsageCompleted:
				summary.CompletedCount++
				if usage.ChargedQuota > 0 {
					summary.ChargedQuota += int64(usage.ChargedQuota)
				}
			case TaskUsageFailed:
				summary.FailedCount++
			default:
				summary.PendingCount++
				if usage.ReservedQuota > 0 {
					summary.PendingReservedQuota += int64(usage.ReservedQuota)
				}
			}
		}
		if len(batch) < userTaskSummaryBatchSize {
			break
		}
	}
	return summary, nil
}
func (t *Task) ToOpenAIVideo() *dto.OpenAIVideo {
	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = t.TaskID
	openAIVideo.Status = t.Status.ToVideoStatus()
	openAIVideo.Model = t.Properties.OriginModelName
	openAIVideo.SetProgressStr(t.Progress)
	openAIVideo.CreatedAt = t.CreatedAt
	openAIVideo.CompletedAt = t.UpdatedAt
	openAIVideo.SetMetadata("url", t.GetResultURL())
	return openAIVideo
}

// ToPublicOpenAIVideo is the list/delete summary: public id, model, status,
// and a content path. It does not copy adaptor-only usage fields or signed URLs.
func (t *Task) ToPublicOpenAIVideo() *dto.OpenAIVideo {
	video := t.ToOpenAIVideo()
	if t.Status == TaskStatusSuccess && !t.ResultHidden() {
		video.SetMetadata("url", "/v1/videos/"+t.TaskID+"/content")
	} else {
		video.Metadata = nil
		if video.Status == dto.VideoStatusQueued && t.PrivateData.QueuePosition != nil && *t.PrivateData.QueuePosition > 0 {
			video.SetMetadata("queue_position", *t.PrivateData.QueuePosition)
		}
	}
	if t.FinishTime > 0 {
		video.CompletedAt = t.FinishTime
	}
	if t.Status == TaskStatusFailure {
		reason := strings.TrimSpace(t.PublicFailReason())
		if reason != "" && !strings.Contains(strings.ToLower(reason), "http") {
			video.Error = &dto.OpenAIVideoError{Message: reason, Code: "failed"}
		}
	}
	return video
}

func (t *Task) BeforeCreate(tx *gorm.DB) error {
	t.SiteMarket = normalizeWalletMarket(t.PrivateData.WalletMarket)
	return nil
}
func scopeTaskEnterpriseMarket(query *gorm.DB, market string) *gorm.DB {
	if market == WalletMarketEnterprise {
		return query.Where("site_market = ?", WalletMarketEnterprise)
	}
	if market == WalletMarketDomestic || market == WalletMarketGlobal {
		return query.Where("site_market IS NULL OR site_market <> ?", WalletMarketEnterprise)
	}
	return query
}
