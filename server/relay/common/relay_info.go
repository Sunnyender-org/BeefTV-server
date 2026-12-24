package common

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

type ThinkingContentInfo struct {
	IsFirstThinkingContent  bool
	SendLastThinkingContent bool
	HasSentThinkingContent  bool
}

type BillingSubscriptionAllocation struct {
	SubscriptionId int    `json:"subscription_id"`
	PeriodEpoch    int64  `json:"period_epoch"`
	PreConsumed    int64  `json:"pre_consumed"`
	SettledAmount  int64  `json:"settled_amount"`
	AppliedDelta   int64  `json:"applied_delta"`
	AbsorbedAmount int64  `json:"absorbed_amount,omitempty"`
	AbsorbedReason string `json:"absorbed_reason,omitempty"`
}

const (
	LastMessageTypeNone     = "none"
	LastMessageTypeText     = "text"
	LastMessageTypeTools    = "tools"
	LastMessageTypeThinking = "thinking"
)

type ClaudeConvertInfo struct {
	LastMessagesType string
	Index            int
	Usage            *dto.Usage
	FinishReason     string
	Done             bool

	ToolCallBaseIndex      int
	ToolCallMaxIndexOffset int
}

type RerankerInfo struct {
	Documents       []any
	ReturnDocuments bool
}

type BuildInToolInfo struct {
	ToolName          string
	CallCount         int
	SearchContextSize string
}

type ResponsesUsageInfo struct {
	BuiltInTools map[string]*BuildInToolInfo
}

func (info *ResponsesUsageInfo) WebSearchToolInfo() (*BuildInToolInfo, bool) {
	if info == nil || info.BuiltInTools == nil {
		return nil, false
	}
	for _, toolType := range []string{
		dto.BuildInToolWebSearch,
		dto.BuildInToolWebSearchPreview,
	} {
		if tool, ok := info.BuiltInTools[toolType]; ok && tool != nil {
			return tool, true
		}
	}
	return nil, false
}

func (info *ResponsesUsageInfo) EnsureWebSearchToolInfo() *BuildInToolInfo {
	if info == nil {
		return nil
	}
	if tool, ok := info.WebSearchToolInfo(); ok {
		return tool
	}
	if info.BuiltInTools == nil {
		info.BuiltInTools = make(map[string]*BuildInToolInfo)
	}
	tool := &BuildInToolInfo{
		ToolName:          dto.BuildInToolWebSearch,
		SearchContextSize: "medium",
	}
	info.BuiltInTools[dto.BuildInToolWebSearch] = tool
	return tool
}

type ChannelMeta struct {
	ChannelType          int
	ChannelId            int
	ChannelIsMultiKey    bool
	ChannelMultiKeyIndex int
	ChannelBaseUrl       string
	ApiType              int
	ApiVersion           string
	ApiKey               string
	Organization         string
	ChannelCreateTime    int64
	ParamOverride        map[string]interface{}
	HeadersOverride      map[string]interface{}
	ChannelSetting       dto.ChannelSettings
	ChannelOtherSettings dto.ChannelOtherSettings
	UpstreamModelName    string
	IsModelMapped        bool
	SupportStreamOptions bool // 是否支持流式选项
}

type TokenCountMeta struct {
	//promptTokens int
	estimatePromptTokens int
}

type RelayInfo struct {
	// Frozen from the request, independent of channel changes during retries.
	ImageMediaProtocol  string
	ImageReferenceSlots []ReferenceMediaSlot
	// Per-attempt response outcome; reset in BeginChannelAttempt.
	DirectImageDelivery bool
	// FailedUsage contains only observed usage retained from a failed Cursor operation.
	FailedUsage *dto.Usage

	TokenId           int
	SiteBrand         string
	TokenKey          string
	TokenGroup        string
	UserId            int
	UsingGroup        string // 使用的分组，当auto跨分组重试时，会变动
	UserGroup         string // 用户所在分组
	TokenUnlimited    bool
	StartTime         time.Time
	FirstResponseTime time.Time
	isFirstResponse   bool
	//SendLastReasoningResponse bool
	IsStream               bool
	ClientWantsStream      bool
	IsGeminiBatchEmbedding bool
	IsPlayground           bool
	UsePrice               bool
	RelayMode              int
	OriginModelName        string
	RequestURLPath         string
	RequestHeaders         map[string]string
	ShouldIncludeUsage     bool
	DisablePing            bool // 是否禁止向下游发送自定义 Ping
	OpenAIPreOutputProbe   bool // type-1 GPT stream has not passed the buffered pre-output gate.
	// ContinueUpstreamAfterClientDisconnect keeps reading a billable upstream
	// response after the downstream client has gone away, but only after the
	// first semantic upstream event has been observed. This is a generic relay
	// capability for runtimes whose authoritative usage arrives at the terminal
	// event; it is not tied to one provider.
	ContinueUpstreamAfterClientDisconnect bool
	drainUpstreamBeforeSemanticOutput     bool
	upstreamLifecycle                     *atomic.Int32
	deferBillingUntilTerminalUsage        *atomic.Bool
	failedBillingFinalizationStarted      *atomic.Bool
	ClientWs                              *websocket.Conn
	TargetWs                              *websocket.Conn
	InputAudioFormat                      string
	OutputAudioFormat                     string
	RealtimeTools                         []dto.RealTimeTool
	IsFirstRequest                        bool
	AudioUsage                            bool
	ReasoningEffort                       string
	UserSetting                           dto.UserSetting
	UserEmail                             string
	UserQuota                             int
	WalletMarket                          string
	TeamID                                int
	TeamPublicID                          string
	TeamBillingMonth                      string
	RelayFormat                           types.RelayFormat
	SendResponseCount                     int
	ReceivedResponseCount                 int
	FinalPreConsumedQuota                 int // 最终预消耗的配额
	// PreConsumeChannelType is the distributor-selected channel type captured
	// during pricing, before InitChannelMeta populates the full upstream metadata.
	// Billing admission must use this field rather than assuming ChannelMeta is
	// already available.
	PreConsumeChannelType int
	// PreConsumeDurableSyncImage records whether the distributor-selected image
	// channel uses Tencent VOD credentials before InitChannelMeta runs in getChannel.
	PreConsumeDurableSyncImage bool
	// PreConsumeCursorRuntimeProfile is the distributor-selected type-64 channel's
	// resolved runtime profile ("sand" or "sdk"), captured with PreConsumeChannelType
	// for transport/attempt attribution. Both profiles share native billing rules.
	PreConsumeCursorRuntimeProfile string
	// CursorPreConsume* records the type-62 SDK calibration applied
	// before the common wallet/membership reservation path. It is diagnostic
	// metadata only; terminal billing continues to use the returned usage.
	CursorPreConsumeEstimateVersion         string
	CursorPreConsumeBaseQuota               int
	CursorPreConsumeEstimatedQuota          int
	CursorPreConsumeMultiplier              float64
	CursorPreConsumeMinimumEquivalentTokens int
	// ForcePreConsume 为 true 时禁用 BillingSession 的信任额度旁路，
	// 强制预扣全额。用于异步任务（视频/音乐生成等），因为请求返回后任务仍在运行，
	// 必须在提交前锁定全额。
	ForcePreConsume bool
	// Billing 是计费会话，封装了预扣费/结算/退款的统一生命周期。
	// 免费模型时为 nil。
	Billing BillingSettler
	// BillingSource indicates whether this request is billed from wallet quota or subscription.
	// "" or "wallet" => wallet; "subscription" => subscription; "composite" => both buckets
	// (monthly-card fallback: subscription segment first, wallet covers the overflow).
	BillingSource string
	// SubscriptionId is the user_subscriptions.id used when BillingSource == "subscription" or "composite"
	SubscriptionId int
	// SubscriptionPreConsumed is the amount pre-consumed on subscription item (quota units or 1)
	SubscriptionPreConsumed int64
	// SubscriptionAllocations is the per-membership breakdown for durable
	// pooled billing. SubscriptionId remains populated only for a true
	// single-membership request so legacy logs never imply a false owner.
	SubscriptionAllocations []BillingSubscriptionAllocation
	// WalletPreConsumed is the amount pre-consumed on the wallet bucket. For "composite" this is the
	// wallet overflow segment; for a pure-wallet request it equals the full pre-consumed amount;
	// for a pure-subscription request it is 0.
	WalletPreConsumed int64
	// WalletPostDelta is the post-consume delta applied to the wallet bucket during settle
	// (positive = extra charge, negative = refund). Only the composite path populates this.
	WalletPostDelta int64
	// SubscriptionPostDelta is the post-consume delta applied to amount_used (quota units; can be negative).
	SubscriptionPostDelta int64
	// SubscriptionPlanId / SubscriptionPlanTitle are used for logging/UI display.
	SubscriptionPlanId    int
	SubscriptionPlanTitle string
	// RequestId is used for idempotent pre-consume/refund
	RequestId string
	// UsageReceiptId identifies one authoritative upstream usage settlement.
	// Retries/replays of the same provider run carry the same receipt so billing
	// can settle it once across processes and blue/green instances.
	UsageReceiptProvider string
	UsageReceiptId       string
	// CursorNativeRunId and CursorNativeRuntimeProfile are operator diagnostics
	// for the concrete Native V2 Run that served this request. They are not
	// client-controlled and do not participate in billing or routing.
	CursorNativeRunId          int64
	CursorNativeRuntimeProfile string
	// UsageReceiptReplay is diagnostic only. UsageReceiptId is the billing
	// authority; this flag helps operators distinguish a replayed response.
	UsageReceiptReplay bool
	// BillingShortfallQuota is the authoritative portion of actual usage that
	// neither subscription nor wallet settlement could fund.
	BillingShortfallQuota int64
	// SubscriptionAmountTotal / SubscriptionAmountUsedAfterPreConsume are used to compute remaining in logs.
	SubscriptionAmountTotal               int64
	SubscriptionAmountUsedAfterPreConsume int64
	IsClaudeBetaQuery                     bool // /v1/messages?beta=true
	IsChannelTest                         bool // channel test request
	RetryIndex                            int
	LastError                             *types.NewAPIError
	RuntimeHeadersOverride                map[string]interface{}
	UseRuntimeHeadersOverride             bool
	ParamOverrideAudit                    []string

	PriceData types.PriceData

	Request dto.Request

	// RequestConversionChain records request format conversions in order, e.g.
	// ["openai", "openai_responses"] or ["openai", "claude"].
	RequestConversionChain []types.RelayFormat
	// 最终请求到上游的格式。可由 adaptor 显式设置；
	// 若为空，调用 GetFinalRequestRelayFormat 会回退到 RequestConversionChain 的最后一项或 RelayFormat。
	FinalRequestRelayFormat types.RelayFormat

	StreamStatus *StreamStatus

	ThinkingContentInfo
	TokenCountMeta
	*ClaudeConvertInfo
	*RerankerInfo
	*ResponsesUsageInfo
	*ChannelMeta
	*TaskRelayInfo
}

// SettlementChannelType returns the channel type that owns terminal usage.
// PreConsumeChannelType is intentionally request-admission state: it records
// the distributor's first choice before the retry loop. Once an attempt has
// selected a concrete channel, terminal billing must follow that attempt.
func (info *RelayInfo) SettlementChannelType() int {
	if info == nil {
		return constant.ChannelTypeUnknown
	}
	if info.ChannelMeta != nil && info.ChannelMeta.ChannelType != constant.ChannelTypeUnknown {
		return info.ChannelMeta.ChannelType
	}
	return info.PreConsumeChannelType
}

// SettlementCursorRuntimeProfile resolves the runtime profile of the channel
// that owns terminal usage. The pre-consume snapshot remains only as a fallback
// for callers that have not initialized ChannelMeta (mainly admission tests).
func (info *RelayInfo) SettlementCursorRuntimeProfile() string {
	if info == nil || info.SettlementChannelType() != constant.ChannelTypeCursorAgentV1 {
		return ""
	}
	if info.ChannelMeta != nil {
		return info.ChannelMeta.ChannelSetting.ResolveCursorAgentV1RuntimeProfile()
	}
	return info.PreConsumeCursorRuntimeProfile
}

// UsesCursorAgentV1EstimatedSettlement is true only when both admission and
// terminal usage belong to type 64. A reverse provider failover (for example
// Anthropic -> Cursor) did not reserve a Cursor request boundary, so it must
// settle the usage returned by the final attempt instead of treating the
// first provider's hold as a Cursor estimate.
func (info *RelayInfo) UsesCursorAgentV1EstimatedSettlement() bool {
	return info != nil &&
		info.PreConsumeChannelType == constant.ChannelTypeCursorAgentV1 &&
		info.SettlementChannelType() == constant.ChannelTypeCursorAgentV1
}

// BeginChannelAttempt clears state produced by the previous upstream attempt.
// Request-level identity, reservation and pre-consume diagnostics deliberately
// survive; receipts, failure usage and disconnect/terminal state do not.
func (info *RelayInfo) BeginChannelAttempt(c *gin.Context) {
	info.OpenAIPreOutputProbe = false
	if info == nil {
		return
	}
	if c != nil {
		c.Set("analytics_operation_id", "")
		c.Set("analytics_terminal_success", false)
		c.Set("analytics_output_observed", false)
		c.Set("analytics_terminal_rejected", false)
		c.Set("analytics_usage_incomplete", false)
	}
	info.FailedUsage = nil
	info.DirectImageDelivery = false
	info.UsageReceiptProvider = ""
	info.UsageReceiptId = ""
	info.UsageReceiptReplay = false
	info.CursorNativeRunId = 0
	info.CursorNativeRuntimeProfile = ""
	info.ContinueUpstreamAfterClientDisconnect = false
	info.drainUpstreamBeforeSemanticOutput = false
	info.upstreamLifecycle = nil
	info.deferBillingUntilTerminalUsage = nil
	info.failedBillingFinalizationStarted = nil
	info.FinalRequestRelayFormat = ""
	info.RequestConversionChain = nil
	info.InitRequestConversionChain()
	info.SendResponseCount = 0
	info.ReceivedResponseCount = 0
	info.StreamStatus = nil
	info.ClaudeConvertInfo = nil
	if info.RelayFormat == types.RelayFormatClaude {
		info.ClaudeConvertInfo = &ClaudeConvertInfo{LastMessagesType: LastMessageTypeNone}
	}
	info.ThinkingContentInfo = ThinkingContentInfo{IsFirstThinkingContent: true}
	info.isFirstResponse = true
	info.FirstResponseTime = info.StartTime.Add(-time.Second)
	if info.ChannelMeta != nil {
		info.UpstreamModelName = info.OriginModelName
	}
	info.RuntimeHeadersOverride = nil
	info.UseRuntimeHeadersOverride = false
	info.ParamOverrideAudit = nil
	if info.ResponsesUsageInfo != nil {
		for _, tool := range info.ResponsesUsageInfo.BuiltInTools {
			if tool == nil {
				continue
			}
			tool.CallCount = 0
			if info.RelayMode == relayconstant.RelayModeWebSearch && tool.ToolName == dto.BuildInToolWebSearch {
				tool.CallCount = 1
			}
		}
	}
	clearAttemptContextEvidence(c)
}

func clearAttemptContextEvidence(c *gin.Context) {
	if c == nil {
		return
	}
	keys := []string{
		"cursor_agent_v1_usage_pending",
		string(constant.ContextKeyCursorAgentV1HostedSearchRequests),
		string(constant.ContextKeyCursorAgentV1HostedSearchObserved),
		string(constant.ContextKeyCursorAgentV1CompletedSearchCount),
		string(constant.ContextKeyCursorAgentV1CitationCount),
		string(constant.ContextKeyCursorAgentV1ProgressEventCount),
		string(constant.ContextKeyCursorAgentV1OutputDeltaObserved),
		string(constant.ContextKeyCursorAgentV1OutputDeltaCount),
		string(constant.ContextKeyCursorAgentV1TurnEndedObservation),
		"claude_web_search_requests",
		"image_generation_call",
		"image_generation_call_quality",
		"image_generation_call_size",
	}
	for _, key := range keys {
		c.Set(key, nil)
	}
	if raw, exists := c.Get(string(constant.ContextKeyAdminMetadata)); exists {
		if admin, ok := raw.(map[string]any); ok {
			delete(admin, "cursor_conversation_hash")
		}
	}
}

// EnableUpstreamDrainAfterClientDisconnect opts this relay into terminal-usage
// draining. It must be called before the upstream request is created.
func (info *RelayInfo) EnableUpstreamDrainAfterClientDisconnect() {
	if info == nil {
		return
	}
	info.ContinueUpstreamAfterClientDisconnect = true
	if info.upstreamLifecycle == nil {
		info.upstreamLifecycle = &atomic.Int32{}
	}
	if info.deferBillingUntilTerminalUsage == nil {
		info.deferBillingUntilTerminalUsage = &atomic.Bool{}
	}
	if info.failedBillingFinalizationStarted == nil {
		info.failedBillingFinalizationStarted = &atomic.Bool{}
	}
}

// EnableUpstreamDrainImmediately keeps a dispatched unary operation alive
// before it can expose semantic output. Billing still depends on a later
// MarkUpstreamSemanticOutput call, so transport failures remain refundable.
func (info *RelayInfo) EnableUpstreamDrainImmediately() {
	info.EnableUpstreamDrainAfterClientDisconnect()
	if info != nil {
		info.drainUpstreamBeforeSemanticOutput = true
	}
}

// MarkUpstreamSemanticOutput records the point after which canceling the
// upstream would lose already-incurred usage. The marker is safe to read from
// the transport cancellation watcher while the stream scanner writes it.
func (info *RelayInfo) MarkUpstreamSemanticOutput() {
	info.TryMarkUpstreamSemanticOutput()
}

// EnableUpstreamOutputTracking reuses the attempt lifecycle without enabling
// detached execution after a client disconnect.
func (info *RelayInfo) EnableUpstreamOutputTracking() {
	if info != nil && info.upstreamLifecycle == nil {
		info.upstreamLifecycle = &atomic.Int32{}
	}
}

// TryMarkUpstreamSemanticOutput atomically chooses the post-semantic drain
// state. It returns false only when downstream cancellation already won the
// pre-semantic race.
func (info *RelayInfo) TryMarkUpstreamSemanticOutput() bool {
	if info == nil || info.upstreamLifecycle == nil {
		return false
	}
	state := info.upstreamLifecycle.Load()
	if state == 1 {
		return true
	}
	return state == 0 && info.upstreamLifecycle.CompareAndSwap(0, 1)
}

func (info *RelayInfo) HasUpstreamSemanticOutput() bool {
	return info != nil && info.upstreamLifecycle != nil && info.upstreamLifecycle.Load() == 1
}

// CancelUpstreamIfPreSemantic atomically chooses cancellation over draining.
// A semantic event that already won the same state transition keeps ownership
// of the upstream response until its body is closed.
func (info *RelayInfo) CancelUpstreamIfPreSemantic(cancel func()) {
	info.CaptureUpstreamCancelGuard()(cancel)
}

// CaptureUpstreamCancelGuard binds a disconnect callback to this attempt's
// lifecycle. A prior request context may finish after the retry loop has begun
// another attempt; capturing the pointer prevents that stale callback from
// cancelling or marking the new attempt pre-semantic.
func (info *RelayInfo) CaptureUpstreamCancelGuard() func(func()) {
	if info == nil {
		return func(cancel func()) {
			if cancel != nil {
				cancel()
			}
		}
	}
	lifecycle := info.upstreamLifecycle
	drainImmediately := info.drainUpstreamBeforeSemanticOutput
	return func(cancel func()) {
		if cancel == nil || drainImmediately {
			return
		}
		if lifecycle == nil || lifecycle.CompareAndSwap(0, 2) {
			cancel()
		}
	}
}

func (info *RelayInfo) MarkBillingDeferredUntilTerminalUsage() {
	if info != nil && info.deferBillingUntilTerminalUsage != nil {
		info.deferBillingUntilTerminalUsage.Store(true)
	}
}

func (info *RelayInfo) IsBillingDeferredUntilTerminalUsage() bool {
	return info != nil && info.deferBillingUntilTerminalUsage != nil && info.deferBillingUntilTerminalUsage.Load()
}

// TryBeginFailedBillingFinalization elects one owner for the estimated
// settlement used when a relay fails after semantic output. The guard keeps
// accounting projections and consume logs single-shot even if more than one
// failure path attempts cleanup.
func (info *RelayInfo) TryBeginFailedBillingFinalization() bool {
	return info != nil &&
		info.failedBillingFinalizationStarted != nil &&
		info.failedBillingFinalizationStarted.CompareAndSwap(false, true)
}

func (info *RelayInfo) InitChannelMeta(c *gin.Context) {
	channelType := common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	paramOverride := common.GetContextKeyStringMap(c, constant.ContextKeyChannelParamOverride)
	headerOverride := common.GetContextKeyStringMap(c, constant.ContextKeyChannelHeaderOverride)
	apiType, _ := common.ChannelType2APIType(channelType)
	channelMeta := &ChannelMeta{
		ChannelType:          channelType,
		ChannelId:            common.GetContextKeyInt(c, constant.ContextKeyChannelId),
		ChannelIsMultiKey:    common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey),
		ChannelMultiKeyIndex: common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex),
		ChannelBaseUrl:       common.GetContextKeyString(c, constant.ContextKeyChannelBaseUrl),
		ApiType:              apiType,
		ApiVersion:           c.GetString("api_version"),
		ApiKey:               common.GetContextKeyString(c, constant.ContextKeyChannelKey),
		Organization:         c.GetString("channel_organization"),
		ChannelCreateTime:    c.GetInt64("channel_create_time"),
		ParamOverride:        paramOverride,
		HeadersOverride:      headerOverride,
		UpstreamModelName:    common.GetContextKeyString(c, constant.ContextKeyOriginalModel),
		IsModelMapped:        false,
		SupportStreamOptions: false,
	}

	if channelType == constant.ChannelTypeAzure {
		channelMeta.ApiVersion = GetAPIVersion(c)
	}
	if channelType == constant.ChannelTypeVertexAi {
		channelMeta.ApiVersion = c.GetString("region")
	}

	channelSetting, ok := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	if ok {
		channelMeta.ChannelSetting = channelSetting
	}
	if prompt, override, ok := setting.SensitiveSystemPromptForGroup(info.UsingGroup); ok {
		channelMeta.ChannelSetting.SystemPrompt = setting.MergeSystemPrompts(prompt, channelMeta.ChannelSetting.SystemPrompt)
		channelMeta.ChannelSetting.SystemPromptOverride = channelMeta.ChannelSetting.SystemPromptOverride || override
	}

	channelOtherSettings, ok := common.GetContextKeyType[dto.ChannelOtherSettings](c, constant.ContextKeyChannelOtherSetting)
	if ok {
		channelMeta.ChannelOtherSettings = channelOtherSettings
	}

	if streamSupportedChannels[channelMeta.ChannelType] {
		channelMeta.SupportStreamOptions = true
	}

	info.ChannelMeta = channelMeta

	// reset some fields based on channel meta
	// 重置某些字段，例如模型名称等
	if info.Request != nil {
		info.Request.SetModelName(info.OriginModelName)
	}
}

func (info *RelayInfo) ToString() string {
	if info == nil {
		return "RelayInfo<nil>"
	}

	// Basic info
	b := &strings.Builder{}
	fmt.Fprintf(b, "RelayInfo{ ")
	fmt.Fprintf(b, "RelayFormat: %s, ", info.RelayFormat)
	fmt.Fprintf(b, "RelayMode: %d, ", info.RelayMode)
	fmt.Fprintf(b, "IsStream: %t, ", info.IsStream)
	fmt.Fprintf(b, "IsPlayground: %t, ", info.IsPlayground)
	fmt.Fprintf(b, "RequestURLPath: %q, ", info.RequestURLPath)
	fmt.Fprintf(b, "OriginModelName: %q, ", info.OriginModelName)
	fmt.Fprintf(b, "EstimatePromptTokens: %d, ", info.estimatePromptTokens)
	fmt.Fprintf(b, "ShouldIncludeUsage: %t, ", info.ShouldIncludeUsage)
	fmt.Fprintf(b, "DisablePing: %t, ", info.DisablePing)
	fmt.Fprintf(b, "SendResponseCount: %d, ", info.SendResponseCount)
	fmt.Fprintf(b, "FinalPreConsumedQuota: %d, ", info.FinalPreConsumedQuota)

	// User & token info (mask secrets)
	fmt.Fprintf(b, "User{ Id: %d, Email: %q, Group: %q, UsingGroup: %q, Quota: %d }, ",
		info.UserId, common.MaskEmail(info.UserEmail), info.UserGroup, info.UsingGroup, info.UserQuota)
	fmt.Fprintf(b, "Token{ Id: %d, Unlimited: %t, Key: ***masked*** }, ", info.TokenId, info.TokenUnlimited)

	// Time info
	latencyMs := info.FirstResponseTime.Sub(info.StartTime).Milliseconds()
	fmt.Fprintf(b, "Timing{ Start: %s, FirstResponse: %s, LatencyMs: %d }, ",
		info.StartTime.Format(time.RFC3339Nano), info.FirstResponseTime.Format(time.RFC3339Nano), latencyMs)

	// Audio / realtime
	if info.InputAudioFormat != "" || info.OutputAudioFormat != "" || len(info.RealtimeTools) > 0 || info.AudioUsage {
		fmt.Fprintf(b, "Realtime{ AudioUsage: %t, InFmt: %q, OutFmt: %q, Tools: %d }, ",
			info.AudioUsage, info.InputAudioFormat, info.OutputAudioFormat, len(info.RealtimeTools))
	}

	// Reasoning
	if info.ReasoningEffort != "" {
		fmt.Fprintf(b, "ReasoningEffort: %q, ", info.ReasoningEffort)
	}

	// Price data (non-sensitive)
	if info.PriceData.UsePrice {
		fmt.Fprintf(b, "PriceData{ %s }, ", info.PriceData.ToSetting())
	}

	// Channel metadata (mask ApiKey)
	if info.ChannelMeta != nil {
		cm := info.ChannelMeta
		fmt.Fprintf(b, "ChannelMeta{ Type: %d, Id: %d, IsMultiKey: %t, MultiKeyIndex: %d, BaseURL: %q, ApiType: %d, ApiVersion: %q, Organization: %q, CreateTime: %d, UpstreamModelName: %q, IsModelMapped: %t, SupportStreamOptions: %t, ApiKey: ***masked*** }, ",
			cm.ChannelType, cm.ChannelId, cm.ChannelIsMultiKey, cm.ChannelMultiKeyIndex, cm.ChannelBaseUrl, cm.ApiType, cm.ApiVersion, cm.Organization, cm.ChannelCreateTime, cm.UpstreamModelName, cm.IsModelMapped, cm.SupportStreamOptions)
	}

	// Responses usage info (non-sensitive)
	if info.ResponsesUsageInfo != nil && len(info.ResponsesUsageInfo.BuiltInTools) > 0 {
		fmt.Fprintf(b, "ResponsesTools{ ")
		first := true
		for name, tool := range info.ResponsesUsageInfo.BuiltInTools {
			if !first {
				fmt.Fprintf(b, ", ")
			}
			first = false
			if tool != nil {
				fmt.Fprintf(b, "%s: calls=%d", name, tool.CallCount)
			} else {
				fmt.Fprintf(b, "%s: calls=0", name)
			}
		}
		fmt.Fprintf(b, " }, ")
	}

	fmt.Fprintf(b, "}")
	return b.String()
}

// 定义支持流式选项的通道类型
var streamSupportedChannels = map[int]bool{
	constant.ChannelTypeNotion:        true,
	constant.ChannelTypeOpenAI:        true,
	constant.ChannelTypeAnthropic:     true,
	constant.ChannelTypeClaudeWeb:     true,
	constant.ChannelTypeAws:           true,
	constant.ChannelTypeGemini:        true,
	constant.ChannelCloudflare:        true,
	constant.ChannelTypeAzure:         true,
	constant.ChannelTypeVolcEngine:    true,
	constant.ChannelTypeOllama:        true,
	constant.ChannelTypeXai:           true,
	constant.ChannelTypeDeepSeek:      true,
	constant.ChannelTypeBaiduV2:       true,
	constant.ChannelTypeZhipu_v4:      true,
	constant.ChannelTypeAli:           true,
	constant.ChannelTypeSubmodel:      true,
	constant.ChannelTypeCodex:         true,
	constant.ChannelTypeKiro:          true,
	constant.ChannelTypeCursorAgent:   true,
	constant.ChannelTypeGrokBuild:     true,
	constant.ChannelTypeCursorAgentV1: true,
	constant.ChannelTypeMoonshot:      true,
	constant.ChannelTypeMiniMax:       true,
	constant.ChannelTypeSiliconFlow:   true,
	constant.ChannelTypeTencent:       true,
}

func GenRelayInfoWs(c *gin.Context, ws *websocket.Conn) *RelayInfo {
	info := genBaseRelayInfo(c, nil)
	info.RelayFormat = types.RelayFormatOpenAIRealtime
	info.ClientWs = ws
	info.InputAudioFormat = "pcm16"
	info.OutputAudioFormat = "pcm16"
	info.IsFirstRequest = true
	return info
}

func GenRelayInfoClaude(c *gin.Context, request dto.Request) *RelayInfo {
	info := genBaseRelayInfo(c, request)
	info.RelayFormat = types.RelayFormatClaude
	info.ShouldIncludeUsage = false
	info.ClaudeConvertInfo = &ClaudeConvertInfo{
		LastMessagesType: LastMessageTypeNone,
	}
	info.IsClaudeBetaQuery = c.Query("beta") == "true"
	return info
}

func GenRelayInfoRerank(c *gin.Context, request *dto.RerankRequest) *RelayInfo {
	info := genBaseRelayInfo(c, request)
	info.RelayMode = relayconstant.RelayModeRerank
	info.RelayFormat = types.RelayFormatRerank
	info.RerankerInfo = &RerankerInfo{
		Documents:       request.Documents,
		ReturnDocuments: request.GetReturnDocuments(),
	}
	return info
}

func GenRelayInfoOpenAIAudio(c *gin.Context, request dto.Request) *RelayInfo {
	info := genBaseRelayInfo(c, request)
	info.RelayFormat = types.RelayFormatOpenAIAudio
	return info
}

func GenRelayInfoEmbedding(c *gin.Context, request dto.Request) *RelayInfo {
	info := genBaseRelayInfo(c, request)
	info.RelayFormat = types.RelayFormatEmbedding
	return info
}

func GenRelayInfoResponses(c *gin.Context, request *dto.OpenAIResponsesRequest) *RelayInfo {
	info := genBaseRelayInfo(c, request)
	info.RelayMode = relayconstant.RelayModeResponses
	info.RelayFormat = types.RelayFormatOpenAIResponses

	info.ResponsesUsageInfo = &ResponsesUsageInfo{
		BuiltInTools: make(map[string]*BuildInToolInfo),
	}
	if len(request.Tools) > 0 {
		for _, tool := range request.GetToolsMap() {
			toolType := common.Interface2String(tool["type"])
			info.ResponsesUsageInfo.BuiltInTools[toolType] = &BuildInToolInfo{
				ToolName:  toolType,
				CallCount: 0,
			}
			switch toolType {
			case dto.BuildInToolWebSearch, dto.BuildInToolWebSearchPreview:
				searchContextSize := common.Interface2String(tool["search_context_size"])
				if searchContextSize == "" {
					searchContextSize = "medium"
				}
				info.ResponsesUsageInfo.BuiltInTools[toolType].SearchContextSize = searchContextSize
			}
		}
	}
	return info
}

func GenRelayInfoWebSearch(c *gin.Context, request *dto.OpenAIWebSearchRequest) *RelayInfo {
	info := genBaseRelayInfo(c, request)
	info.RelayMode = relayconstant.RelayModeWebSearch
	info.RelayFormat = types.RelayFormatOpenAIWebSearch
	info.ResponsesUsageInfo = &ResponsesUsageInfo{
		BuiltInTools: map[string]*BuildInToolInfo{
			dto.BuildInToolWebSearch: {
				ToolName:          dto.BuildInToolWebSearch,
				CallCount:         1,
				SearchContextSize: request.GetSearchContextSize(),
			},
		},
	}
	return info
}

func GenRelayInfoGemini(c *gin.Context, request dto.Request) *RelayInfo {
	info := genBaseRelayInfo(c, request)
	info.RelayFormat = types.RelayFormatGemini
	info.ShouldIncludeUsage = false

	return info
}

func GenRelayInfoImage(c *gin.Context, request dto.Request) *RelayInfo {
	info := genBaseRelayInfo(c, request)
	info.RelayFormat = types.RelayFormatOpenAIImage
	channelType := common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	channelSetting, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	originModel := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyOriginalModel))
	if originModel == "" {
		originModel = strings.TrimSpace(info.OriginModelName)
	}
	upstreamModel := originModel
	if rawMapping := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyChannelModelMapping)); rawMapping != "" && originModel != "" {
		var mapping map[string]string
		if err := common.Unmarshal([]byte(rawMapping), &mapping); err == nil {
			if mapped := strings.TrimSpace(mapping[originModel]); mapped != "" {
				upstreamModel = mapped
			}
		}
	}
	aliDurable := constant.IsAliDashScopeAsyncImageProtocol(channelType, originModel, upstreamModel, channelSetting.AliImageProtocol)
	info.PreConsumeDurableSyncImage = (channelType == constant.ChannelTypeTencent &&
		strings.HasPrefix(common.GetContextKeyString(c, constant.ContextKeyChannelKey), "vod|")) ||
		channelType == constant.ChannelTypeKlingV4 ||
		aliDurable
	return info
}

func GenRelayInfoOpenAI(c *gin.Context, request dto.Request) *RelayInfo {
	info := genBaseRelayInfo(c, request)
	info.RelayFormat = types.RelayFormatOpenAI
	return info
}

func genBaseRelayInfo(c *gin.Context, request dto.Request) *RelayInfo {

	//channelType := common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	//channelId := common.GetContextKeyInt(c, constant.ContextKeyChannelId)
	//paramOverride := common.GetContextKeyStringMap(c, constant.ContextKeyChannelParamOverride)

	tokenGroup := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
	// 当令牌分组为空时，表示使用用户分组
	if tokenGroup == "" {
		tokenGroup = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}

	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = time.Now()
	}

	isStream := false

	if request != nil {
		isStream = request.IsStream(c)
	}
	c.Set(string(constant.ContextKeyIsStream), isStream)

	// firstResponseTime = time.Now() - 1 second

	reqId := common.GetContextKeyString(c, common.RequestIdKey)
	if reqId == "" {
		reqId = common.GetTimeString() + common.GetRandomString(8)
	}
	info := &RelayInfo{
		Request: request,

		RequestId:  reqId,
		UserId:     common.GetContextKeyInt(c, constant.ContextKeyUserId),
		UsingGroup: common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
		UserGroup:  common.GetContextKeyString(c, constant.ContextKeyUserGroup),
		UserQuota:  common.GetContextKeyInt(c, constant.ContextKeyUserQuota),
		WalletMarket: func() string {
			market := c.GetString("token_site_scope")
			if market == "" {
				market = c.GetString("market")
			}
			return market
		}(),
		TeamID:       common.GetContextKeyInt(c, constant.ContextKeyTeamId),
		TeamPublicID: common.GetContextKeyString(c, constant.ContextKeyTeamPublicId),
		UserEmail:    common.GetContextKeyString(c, constant.ContextKeyUserEmail),

		OriginModelName: common.GetContextKeyString(c, constant.ContextKeyOriginalModel),

		TokenId:        common.GetContextKeyInt(c, constant.ContextKeyTokenId),
		SiteBrand:      c.GetString("site_brand"),
		TokenKey:       common.GetContextKeyString(c, constant.ContextKeyTokenKey),
		TokenUnlimited: common.GetContextKeyBool(c, constant.ContextKeyTokenUnlimited),
		TokenGroup:     tokenGroup,

		isFirstResponse:   true,
		RelayMode:         relayconstant.Path2RelayMode(c.Request.URL.Path),
		RequestURLPath:    c.Request.URL.String(),
		RequestHeaders:    cloneRequestHeaders(c),
		IsStream:          isStream,
		ClientWantsStream: isStream,

		StartTime:         startTime,
		FirstResponseTime: startTime.Add(-time.Second),
		ThinkingContentInfo: ThinkingContentInfo{
			IsFirstThinkingContent:  true,
			SendLastThinkingContent: false,
		},
		TokenCountMeta: TokenCountMeta{
			//promptTokens: common.GetContextKeyInt(c, constant.ContextKeyPromptTokens),
			estimatePromptTokens: common.GetContextKeyInt(c, constant.ContextKeyEstimatedTokens),
		},
	}

	if info.RelayMode == relayconstant.RelayModeUnknown {
		info.RelayMode = c.GetInt("relay_mode")
	}

	if strings.HasPrefix(c.Request.URL.Path, "/pg") {
		info.IsPlayground = true
		info.RequestURLPath = strings.TrimPrefix(info.RequestURLPath, "/pg")
		info.RequestURLPath = "/v1" + info.RequestURLPath
	}

	userSetting, ok := common.GetContextKeyType[dto.UserSetting](c, constant.ContextKeyUserSetting)
	if ok {
		info.UserSetting = userSetting
	}

	return info
}

func cloneRequestHeaders(c *gin.Context) map[string]string {
	if c == nil || c.Request == nil {
		return nil
	}
	if len(c.Request.Header) == 0 {
		return nil
	}
	headers := make(map[string]string, len(c.Request.Header))
	for key := range c.Request.Header {
		value := strings.TrimSpace(c.Request.Header.Get(key))
		if value == "" {
			continue
		}
		headers[key] = value
	}
	if len(headers) == 0 {
		return nil
	}
	return headers
}

func GenRelayInfo(c *gin.Context, relayFormat types.RelayFormat, request dto.Request, ws *websocket.Conn) (*RelayInfo, error) {
	var info *RelayInfo
	var err error
	switch relayFormat {
	case types.RelayFormatOpenAI:
		info = GenRelayInfoOpenAI(c, request)
	case types.RelayFormatOpenAIAudio:
		info = GenRelayInfoOpenAIAudio(c, request)
	case types.RelayFormatOpenAIImage:
		info = GenRelayInfoImage(c, request)
	case types.RelayFormatOpenAIRealtime:
		info = GenRelayInfoWs(c, ws)
	case types.RelayFormatClaude:
		info = GenRelayInfoClaude(c, request)
	case types.RelayFormatRerank:
		if request, ok := request.(*dto.RerankRequest); ok {
			info = GenRelayInfoRerank(c, request)
			break
		}
		err = errors.New("request is not a RerankRequest")
	case types.RelayFormatGemini:
		info = GenRelayInfoGemini(c, request)
	case types.RelayFormatEmbedding:
		info = GenRelayInfoEmbedding(c, request)
	case types.RelayFormatOpenAIResponses:
		if request, ok := request.(*dto.OpenAIResponsesRequest); ok {
			info = GenRelayInfoResponses(c, request)
			break
		}
		err = errors.New("request is not a OpenAIResponsesRequest")
	case types.RelayFormatOpenAIResponsesCompaction:
		if request, ok := request.(*dto.OpenAIResponsesCompactionRequest); ok {
			return GenRelayInfoResponsesCompaction(c, request), nil
		}
		return nil, errors.New("request is not a OpenAIResponsesCompactionRequest")
	case types.RelayFormatOpenAIWebSearch:
		if request, ok := request.(*dto.OpenAIWebSearchRequest); ok {
			info = GenRelayInfoWebSearch(c, request)
			break
		}
		err = errors.New("request is not an OpenAIWebSearchRequest")
	case types.RelayFormatTask:
		info = genBaseRelayInfo(c, nil)
		info.TaskRelayInfo = &TaskRelayInfo{}
	case types.RelayFormatMjProxy:
		info = genBaseRelayInfo(c, nil)
		info.TaskRelayInfo = &TaskRelayInfo{}
	default:
		err = errors.New("invalid relay format")
	}

	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, errors.New("failed to build relay info")
	}

	info.InitRequestConversionChain()
	return info, nil
}

func (info *RelayInfo) InitRequestConversionChain() {
	if info == nil {
		return
	}
	if len(info.RequestConversionChain) > 0 {
		return
	}
	if info.RelayFormat == "" {
		return
	}
	info.RequestConversionChain = []types.RelayFormat{info.RelayFormat}
}

func (info *RelayInfo) AppendRequestConversion(format types.RelayFormat) {
	if info == nil {
		return
	}
	if format == "" {
		return
	}
	if len(info.RequestConversionChain) == 0 {
		info.RequestConversionChain = []types.RelayFormat{format}
		return
	}
	last := info.RequestConversionChain[len(info.RequestConversionChain)-1]
	if last == format {
		return
	}
	info.RequestConversionChain = append(info.RequestConversionChain, format)
}

func (info *RelayInfo) GetFinalRequestRelayFormat() types.RelayFormat {
	if info == nil {
		return ""
	}
	if info.FinalRequestRelayFormat != "" {
		return info.FinalRequestRelayFormat
	}
	if n := len(info.RequestConversionChain); n > 0 {
		return info.RequestConversionChain[n-1]
	}
	return info.RelayFormat
}

func GenRelayInfoResponsesCompaction(c *gin.Context, request *dto.OpenAIResponsesCompactionRequest) *RelayInfo {
	info := genBaseRelayInfo(c, request)
	if info.RelayMode == relayconstant.RelayModeUnknown {
		info.RelayMode = relayconstant.RelayModeResponsesCompact
	}
	info.RelayFormat = types.RelayFormatOpenAIResponsesCompaction
	return info
}

//func (info *RelayInfo) SetPromptTokens(promptTokens int) {
//	info.promptTokens = promptTokens
//}

func (info *RelayInfo) SetEstimatePromptTokens(promptTokens int) {
	info.estimatePromptTokens = promptTokens
}

func (info *RelayInfo) GetEstimatePromptTokens() int {
	return info.estimatePromptTokens
}

func (info *RelayInfo) SetFirstResponseTime() {
	if info.isFirstResponse {
		info.FirstResponseTime = time.Now()
		info.isFirstResponse = false
	}
}

func (info *RelayInfo) HasSendResponse() bool {
	return info.FirstResponseTime.After(info.StartTime)
}

type TaskRelayInfo struct {
	Action       string
	OriginTaskID string
	// PublicTaskID 是提交时预生成的 task_xxxx 格式公开 ID，
	// 供 DoResponse 在返回给客户端时使用（避免暴露上游真实 ID）。
	PublicTaskID string
	// ManagedVideoObjectKey and ManagedVideoUploadURL persist the one-time R2
	// destination across channel retries so the stable idempotency key never
	// points at a different upload target.
	ManagedVideoObjectKey    string
	ManagedVideoUploadURL    string
	ExternalVideoOutput      bool
	DirectVideoDelivery      bool
	ReferenceVideoObjectKeys []string
	// ReferenceMediaKinds records the ordered media kinds (image/video/audio/first_frame/last_frame)
	// sent in mixed upstream arrays (such as Wan 3.0 input.media) so async media[N] errors attribute
	// the exact per-kind reference slot (@图片N / @视频N / @音频N).
	ReferenceMediaKinds []string

	ConsumeQuota bool

	// LockedChannel holds the full channel object when the request is bound to
	// a specific channel (e.g., remix on origin task's channel). Stored as any
	// to avoid an import cycle with model; callers type-assert to *model.Channel.
	LockedChannel any

	// PinnedChannelKeyFingerprint keeps origin-bound task retries (draft_to_final
	// and remix) on a multi-key channel pinned to the exact upstream credential.
	PinnedChannelKeyFingerprint string
}

type TaskSubmitReq struct {
	Media             json.RawMessage `json:"media,omitempty"`
	Seed              *int            `json:"seed,omitempty"`
	Watermark         *bool           `json:"watermark,omitempty"`
	PromptExtend      *bool           `json:"prompt_extend,omitempty"`
	Audio             *bool           `json:"audio,omitempty"`
	ReturnLastFrame   *dto.BoolValue  `json:"return_last_frame,omitempty"`
	ReferenceTaskType *string         `json:"reference_task_type,omitempty"`
	OutputFormat      *string         `json:"output_format,omitempty"`
	DynamicRange      *string         `json:"dynamic_range,omitempty"`

	Prompt         string                 `json:"prompt"`
	Model          string                 `json:"model,omitempty"`
	Mode           string                 `json:"mode,omitempty"`
	Operation      *string                `json:"operation,omitempty"`
	Image          string                 `json:"image,omitempty"`
	Images         []string               `json:"images,omitempty"`
	Size           string                 `json:"size,omitempty"`
	Duration       int                    `json:"duration,omitempty"`
	Seconds        string                 `json:"seconds,omitempty"`
	InputReference string                 `json:"input_reference,omitempty"`
	Metadata       map[string]interface{} `json:"metadata,omitempty"`

	// Content preserves the provider content array until the selected adapter validates it.
	Content          json.RawMessage `json:"content,omitempty"`
	Resolution       *string         `json:"resolution,omitempty"`
	AspectRatio      *string         `json:"aspect_ratio,omitempty"`
	Ratio            *string         `json:"ratio,omitempty"`
	GenerateAudio    *dto.BoolValue  `json:"generate_audio,omitempty"`
	DraftTaskID      string          `json:"draft_task_id,omitempty"`
	durationProvided bool
}

// HasDuration distinguishes an explicit zero from an omitted JSON duration.
func (t *TaskSubmitReq) HasDuration() bool {
	return t.durationProvided || t.Duration != 0
}

func (t *TaskSubmitReq) GetPrompt() string {
	return t.Prompt
}

func (t *TaskSubmitReq) HasImage() bool {
	return len(t.Images) > 0
}

func (t *TaskSubmitReq) UnmarshalJSON(data []byte) error {
	type Alias TaskSubmitReq
	aux := &struct {
		Metadata       json.RawMessage `json:"metadata,omitempty"`
		Duration       json.RawMessage `json:"duration,omitempty"`
		Seconds        json.RawMessage `json:"seconds,omitempty"`
		Size           json.RawMessage `json:"size,omitempty"`
		Image          json.RawMessage `json:"image,omitempty"`
		Images         json.RawMessage `json:"images,omitempty"`
		InputReference json.RawMessage `json:"input_reference,omitempty"`
		*Alias
	}{
		Alias: (*Alias)(t),
	}

	if err := common.Unmarshal(data, &aux); err != nil {
		return err
	}

	t.durationProvided = len(aux.Duration) > 0 && string(aux.Duration) != "null"
	if len(aux.Duration) > 0 {
		var durationInt int
		if err := common.Unmarshal(aux.Duration, &durationInt); err == nil {
			t.Duration = durationInt
		} else {
			var durationStr string
			if err := common.Unmarshal(aux.Duration, &durationStr); err == nil && durationStr != "" {
				if v, err := strconv.Atoi(durationStr); err == nil {
					t.Duration = v
				}
			}
		}
	}

	if seconds, err := flexibleScalarString(aux.Seconds); err != nil {
		return fmt.Errorf("seconds %w", err)
	} else if seconds != "" {
		t.Seconds = seconds
	}
	if size, err := flexibleSizeString(aux.Size); err != nil {
		return fmt.Errorf("size %w", err)
	} else if size != "" {
		t.Size = size
	}

	if len(aux.Metadata) > 0 {
		var metadataStr string
		if err := common.Unmarshal(aux.Metadata, &metadataStr); err == nil && metadataStr != "" {
			var metadataObj map[string]interface{}
			if err := common.Unmarshal([]byte(metadataStr), &metadataObj); err == nil {
				t.Metadata = metadataObj
			}
		}
		if t.Metadata == nil {
			var metadataObj map[string]interface{}
			if err := common.Unmarshal(aux.Metadata, &metadataObj); err == nil {
				t.Metadata = metadataObj
			}
		}
	}

	var raw map[string]any
	if err := common.Unmarshal(data, &raw); err != nil {
		return err
	}
	return t.adoptFlexibleMedia(raw)
}
func (t *TaskSubmitReq) UnmarshalMetadata(v any) error {
	metadata := t.Metadata
	if metadata != nil {
		metadataBytes, err := common.Marshal(metadata)
		if err != nil {
			return fmt.Errorf("marshal metadata failed: %w", err)
		}
		err = common.Unmarshal(metadataBytes, v)
		if err != nil {
			return fmt.Errorf("unmarshal metadata to target failed: %w", err)
		}
	}
	return nil
}

type TaskInfo struct {
	SupplierInvoiceNanoUSD *int64   `json:"supplier_invoice_nano_usd,omitempty"`
	ErrorCode              string   `json:"error_code,omitempty"`
	BillableSeconds        float64  `json:"billable_seconds,omitempty"`
	BillableOutputSeconds  *float64 `json:"billable_output_seconds,omitempty"`
	BillableInputSeconds   *float64 `json:"billable_input_seconds,omitempty"`
	BillingResolution      string   `json:"billing_resolution,omitempty"`
	BillingDynamicRange    string   `json:"billing_dynamic_range,omitempty"`
	ServedModel            string   `json:"served_model,omitempty"`
	ExecPool               string   `json:"exec_pool,omitempty"`

	Code             int    `json:"code"`
	TaskID           string `json:"task_id"`
	Status           string `json:"status"`
	Reason           string `json:"reason,omitempty"`
	Url              string `json:"url,omitempty"`
	LastFrameURL     string `json:"last_frame_url,omitempty"`
	RemoteUrl        string `json:"remote_url,omitempty"`
	Progress         string `json:"progress,omitempty"`
	QueuePosition    *int   `json:"queue_position,omitempty"`
	CompletionTokens int    `json:"completion_tokens,omitempty"` // 用于按倍率计费
	TotalTokens      int    `json:"total_tokens,omitempty"`      // 用于按倍率计费
}

func FailTaskInfo(reason string) *TaskInfo {
	return &TaskInfo{
		Status: "FAILURE",
		Reason: reason,
	}
}

// NormalizeSelfHostedExecPool restricts execution pool attribution to known
// internal self-hosted pool keys so arbitrary upstream strings never enter DB or logs.
func NormalizeSelfHostedExecPool(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pro5000", "b70":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

// RemoveDisabledFields 从请求 JSON 数据中移除渠道设置中禁用的字段
// service_tier: 服务层级字段，可能导致额外计费（OpenAI、Claude、Responses API 支持）
// inference_geo: Claude 数据驻留推理区域字段（仅 Claude 支持，默认过滤）
// store: 数据存储授权字段，涉及用户隐私（仅 OpenAI、Responses API 支持，默认允许透传，禁用后可能导致 Codex 无法使用）
// safety_identifier: 安全标识符，用于向 OpenAI 报告违规用户（仅 OpenAI 支持，涉及用户隐私）
// stream_options.include_obfuscation: 响应流混淆控制字段（仅 OpenAI Responses API 支持）
func RemoveDisabledFields(jsonData []byte, channelOtherSettings dto.ChannelOtherSettings, channelPassThroughEnabled bool) ([]byte, error) {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || channelPassThroughEnabled {
		return jsonData, nil
	}

	var data map[string]interface{}
	if err := common.Unmarshal(jsonData, &data); err != nil {
		common.SysError("RemoveDisabledFields Unmarshal error :" + err.Error())
		return jsonData, nil
	}

	changed := false
	// 默认移除 service_tier，除非明确允许（避免额外计费风险）
	if !channelOtherSettings.AllowServiceTier {
		if _, exists := data["service_tier"]; exists {
			delete(data, "service_tier")
			changed = true
		}
	}

	// 默认移除 inference_geo，除非明确允许（避免在未授权情况下透传数据驻留区域）
	if !channelOtherSettings.AllowInferenceGeo {
		if _, exists := data["inference_geo"]; exists {
			delete(data, "inference_geo")
			changed = true
		}
	}

	// 默认允许 store 透传，除非明确禁用（禁用可能影响 Codex 使用）
	if channelOtherSettings.DisableStore {
		if _, exists := data["store"]; exists {
			delete(data, "store")
			changed = true
		}
	}

	// 默认移除 safety_identifier，除非明确允许（保护用户隐私，避免向 OpenAI 报告用户信息）
	if !channelOtherSettings.AllowSafetyIdentifier {
		if _, exists := data["safety_identifier"]; exists {
			delete(data, "safety_identifier")
			changed = true
		}
	}

	// 默认移除 stream_options.include_obfuscation，除非明确允许（避免关闭响应流混淆保护）
	if !channelOtherSettings.AllowIncludeObfuscation {
		if streamOptionsAny, exists := data["stream_options"]; exists {
			if streamOptions, ok := streamOptionsAny.(map[string]interface{}); ok {
				if _, includeExists := streamOptions["include_obfuscation"]; includeExists {
					delete(streamOptions, "include_obfuscation")
					changed = true
				}
				if len(streamOptions) == 0 {
					if _, stillExists := data["stream_options"]; stillExists {
						delete(data, "stream_options")
						changed = true
					}
				} else {
					data["stream_options"] = streamOptions
				}
			}
		}
	}

	if !changed {
		return jsonData, nil
	}

	jsonDataAfter, err := common.Marshal(data)
	if err != nil {
		common.SysError("RemoveDisabledFields Marshal error :" + err.Error())
		return jsonData, nil
	}
	return jsonDataAfter, nil
}

// RemoveGeminiDisabledFields removes disabled fields from Gemini request JSON data
// Currently supports removing functionResponse.id field which Vertex AI does not support
func RemoveGeminiDisabledFields(jsonData []byte) ([]byte, error) {
	if !model_setting.GetGeminiSettings().RemoveFunctionResponseIdEnabled {
		return jsonData, nil
	}

	var data map[string]interface{}
	if err := common.Unmarshal(jsonData, &data); err != nil {
		common.SysError("RemoveGeminiDisabledFields Unmarshal error: " + err.Error())
		return jsonData, nil
	}

	// Process contents array
	// Handle both camelCase (functionResponse) and snake_case (function_response)
	if contents, ok := data["contents"].([]interface{}); ok {
		for _, content := range contents {
			if contentMap, ok := content.(map[string]interface{}); ok {
				if parts, ok := contentMap["parts"].([]interface{}); ok {
					for _, part := range parts {
						if partMap, ok := part.(map[string]interface{}); ok {
							// Check functionResponse (camelCase)
							if funcResp, ok := partMap["functionResponse"].(map[string]interface{}); ok {
								delete(funcResp, "id")
							}
							// Check function_response (snake_case)
							if funcResp, ok := partMap["function_response"].(map[string]interface{}); ok {
								delete(funcResp, "id")
							}
						}
					}
				}
			}
		}
	}

	jsonDataAfter, err := common.Marshal(data)
	if err != nil {
		common.SysError("RemoveGeminiDisabledFields Marshal error: " + err.Error())
		return jsonData, nil
	}
	return jsonDataAfter, nil
}
