package dto

import (
	"math"
	"strings"
)

type CodexFingerprintSettings struct {
	Originator      string `json:"originator,omitempty"`       // default: "Codex Desktop"
	AppVersion      string `json:"app_version,omitempty"`      // default: "26.318.11754"
	Platform        string `json:"platform,omitempty"`         // default: "darwin"
	Arch            string `json:"arch,omitempty"`             // default: "arm64"
	ChromiumVersion string `json:"chromium_version,omitempty"` // default: "144"
	Residency       string `json:"residency,omitempty"`        // default: "us"
}

func (f *CodexFingerprintSettings) Resolve() CodexFingerprintSettings {
	defaults := CodexFingerprintSettings{
		Originator:      "Codex Desktop",
		AppVersion:      "26.318.11754",
		Platform:        "darwin",
		Arch:            "arm64",
		ChromiumVersion: "144",
		Residency:       "us",
	}
	if f == nil {
		return defaults
	}
	if f.Originator != "" {
		defaults.Originator = f.Originator
	}
	if f.AppVersion != "" {
		defaults.AppVersion = f.AppVersion
	}
	if f.Platform != "" {
		defaults.Platform = f.Platform
	}
	if f.Arch != "" {
		defaults.Arch = f.Arch
	}
	if f.ChromiumVersion != "" {
		defaults.ChromiumVersion = f.ChromiumVersion
	}
	if f.Residency != "" {
		defaults.Residency = f.Residency
	}
	return defaults
}

// LaoliVideoSettings keeps each market's exact CNY sell rates independent.
// Omitted market/model/resolution entries disable that route; zero is not free.
type LaoliVideoSettings struct {
	Prices           map[string]map[string]float64 `json:"prices_cny"`
	EnterprisePrices map[string]map[string]float64 `json:"enterprise_prices_cny,omitempty"`
}

// SeedanceRouteSettings is verified procurement metadata, never a sell price.
// Missing prices leave this route outside cost-based selection and fallback.
type SeedanceRouteSettings struct {
	FacesVerified bool                          `json:"faces_verified,omitempty"`
	PricesCNY     map[string]SeedanceRoutePrice `json:"prices_cny"`
}

type SeedanceRoutePrice struct {
	WithoutReferenceVideo float64 `json:"without_reference_video"`
	WithReferenceVideo    float64 `json:"with_reference_video"`
}

type ChannelSettings struct {
	// ImageMediaProtocol is an operator-verified upstream/default declaration for
	// ordinary OpenAI JSON image routes. Native adapters still verify each route.
	ImageMediaProtocol          map[string]string                `json:"image_media_protocol,omitempty"`
	// AliImageProtocol selects an explicit DashScope image protocol per public/upstream
	// model or "default" on Alibaba Cloud channels. "dashscope_async_v2" opts into the
	// multimodal asynchronous endpoint with durable task recovery.
	AliImageProtocol            map[string]string                `json:"ali_image_protocol,omitempty"`
	ImageCapabilities           map[string]ImageCapabilityConfig `json:"image_capabilities,omitempty"`
	FalUpscale                  *FalUpscaleSettings              `json:"fal_upscale,omitempty"`
	MPSUpscale                  *MPSUpscaleSettings              `json:"mps_upscale,omitempty"`
	ImageRoutes                 map[string][]ImageRoute          `json:"image_routes,omitempty"`
	SeedanceRoutes              map[string]SeedanceRouteSettings `json:"seedance_routes,omitempty"`
	ClaudeCodeSafeguardsEnabled bool                             `json:"claude_code_safeguards_enabled,omitempty"`
	LaoliVideo                  *LaoliVideoSettings              `json:"laoli_video,omitempty"`
	// SeedanceReferenceTransport selects preserve, https, or video_https per
	// upstream model; "default" supplies the channel-wide policy.
	SeedanceReferenceTransport map[string]string `json:"seedance_reference_transport,omitempty"`
	// SeedanceArkAssetMode controls when a Doubao/BytePlus video channel uses
	// the Ark Asset Library (when IAM AK/SK credentials are configured):
	//   - "" or "always": register reference media before submit (default, legacy behavior).
	//   - "privacy_fallback": send direct HTTPS URLs first (substituting any
	//     already-cached asset:// entries from the in-memory LRU with zero RPCs),
	//     and only call CreateAsset + resubmit once with asset:// if BytePlus
	//     synchronously rejects with Input*SensitiveContentDetected.PrivacyInformation.
	SeedanceArkAssetMode string `json:"seedance_ark_asset_mode,omitempty"`
	// ResponsesCompactionSummary opts this OpenAI-compatible channel into portable
	// summary compaction. Leave false for providers with native Codex compaction.
	ResponsesCompactionSummary bool   `json:"responses_compaction_summary,omitempty"`
	ForceFormat                bool   `json:"force_format,omitempty"`
	ThinkingToContent          bool   `json:"thinking_to_content,omitempty"`
	Proxy                      string `json:"proxy"`
	PassThroughBodyEnabled     bool   `json:"pass_through_body_enabled,omitempty"`
	SystemPrompt               string `json:"system_prompt,omitempty"`
	SystemPromptOverride       bool   `json:"system_prompt_override,omitempty"`
	// AutoTestDisabled 控制后台周期性自动测试是否跳过该渠道。
	// 默认值 false 表示参与自动测试；置为 true 后仅排除自动测试，
	// 不影响手动单测和手动批量测试。
	AutoTestDisabled bool `json:"auto_test_disabled,omitempty"`
	// ExternalAPIDisabled controls whether external manual API keys are barred
	// from routing to this channel. When true, only first-party callers (BeefTV
	// desktop-managed sessions, web online experience/playground, and admin tests)
	// may use the channel. Default false preserves existing API access.
	ExternalAPIDisabled bool `json:"external_api_disabled,omitempty"`
	// MediaDeliveryMode controls how this channel delivers generated media outputs
	// (video, audio, and images):
	//   - "" or "cos": managed COS transfer/proxy delivery (default, recommended for overseas/self-hosted/MPS upstreams).
	//   - "direct": return validated public external HTTPS upstream URLs directly without copying output bytes to COS
	//     (recommended only for fast domestic direct upstreams). Explicit caller managed/b64_json overrides still win.
	MediaDeliveryMode string `json:"media_delivery_mode,omitempty"`
	// BeefTVCatalogEnabled explicitly opts an operator-verified OpenAI-compatible
	// first-party/self-hosted channel (or custom Alibaba Cloud gateway endpoint)
	// into the BeefTV catalog without opening third-party relays by default.
	BeefTVCatalogEnabled bool `json:"beeftv_catalog_enabled,omitempty"`

	CodexFingerprint            *CodexFingerprintSettings `json:"codex_fingerprint,omitempty"`
	CodexDefaultReasoningEffort string                    `json:"codex_default_reasoning_effort,omitempty"` // "", "low", "medium", "high"
	// ReasoningEffortModelVariants maps a user-facing model id to the upstream
	// model id used for each reasoning effort, for providers that encode thinking
	// depth in the model id instead of a request parameter. Example for Gemini 3.7
	// Flash: {"gemini-3.7-flash": {"default": "gemini-3.7-flash-medium", "low":
	// "gemini-3.7-flash-low", "high": "gemini-3.7-flash-high"}}. The "default"
	// entry owns the upstream id when the client sends no effort (or "none"), so an
	// opted-in model does not also need a model_mapping entry. Models that are
	// absent are never rewritten, and billing keeps using the user-facing id.
	ReasoningEffortModelVariants      map[string]map[string]string `json:"reasoning_effort_model_variants,omitempty"`
	CodexIdentityConfuse              bool                         `json:"codex_identity_confuse,omitempty"`                // Remap Codex session/install/turn IDs per selected OAuth account.
	CodexResponseHeaderTimeoutSeconds *int                         `json:"codex_response_header_timeout_seconds,omitempty"` // nil inherits the environment; 1-45 seconds overrides it.
	// CodexMaxConcurrent caps inflight requests per selected OAuth account for
	// this channel. 0 inherits the backend default (currently 30).
	CodexMaxConcurrent    int    `json:"codex_max_concurrent,omitempty"`
	CodexCPACompatEnabled bool   `json:"codex_cpa_compat_enabled,omitempty"` // Route channel 57 request shaping through the default-off CPA-compatible Codex engine.
	CodexBPSEnabled       bool   `json:"codex_bps_enabled,omitempty"`        // Opt-in BPS Responses executor; native remains default.
	CodexExecutionEngine  string `json:"codex_execution_engine,omitempty"`   // "legacy", "cpa_sidecar", or "cpa_native"; empty defaults to legacy.
	// CursorNativeRuntimeProfile is "sdk" or "sand". Type 62 defaults to sdk;
	// type 64 defaults to sand (see ResolveCursorAgentV1RuntimeProfile) because
	// the private Agent v1 wire is the legacy, more restrictive data plane.
	CursorNativeRuntimeProfile string `json:"cursor_native_runtime_profile,omitempty"`
	// Deprecated: hosted search/fetch is always available on type 64. The field
	// is kept only so existing channel settings JSON keeps decoding.
	CursorV1NativeWebSearch     bool   `json:"cursor_agent_v1_native_web_search,omitempty"`
	ClaudeWebCPACompatEnabled   bool   `json:"claude_web_cpa_compat_enabled,omitempty"`  // Deprecated compatibility knob; channel 60 now defaults to CPA-compatible shaping.
	ClaudeWebCPACompatDisabled  bool   `json:"claude_web_cpa_compat_disabled,omitempty"` // Emergency rollback for channel 60 CPA-compatible shaping.
	ClaudeWebExecutionEngine    string `json:"claude_web_execution_engine,omitempty"`    // "legacy" or "cpa_sidecar"; empty defaults to legacy.
	OpenAICompatExecutionEngine string `json:"openai_compat_execution_engine,omitempty"` // "legacy" or "cpa_sidecar"; used by API-key OpenAI-compatible upstreams.
	KiroCacheDisabled           bool   `json:"kiro_cache_disabled,omitempty"`            // Emergency rollback for Kiro stable session/cache hint shaping.
	KiroCachePointDisabled      bool   `json:"kiro_cache_point_disabled,omitempty"`      // Disable Kiro cachePoint hints while keeping stable session IDs.

	// GptImageMainModel is the text LLM that drives the image_generation
	// tool when the channel has no override. ChatGPT /v1/responses requires
	// a top-level text model; the actual image model is in tools[0].model.
	// Default empty -> runtime fallback to gpt_image.DefaultImageMainModel
	// ("gpt-5.6-luna"). The Codex backend refuses some mainline models for
	// ChatGPT-account sessions (gpt-5.4-mini in 2026-09); admin sets this to
	// an accepted model such as "gpt-5.5" — no code change needed.
	GptImageMainModel string `json:"gpt_image_main_model,omitempty"`

	// GptImageReasoningEffort controls the top-level Responses reasoning
	// effort that drives the image_generation tool. Empty defaults to "low"
	// because this path only needs the driver to call one forced tool.
	GptImageReasoningEffort string `json:"gpt_image_reasoning_effort,omitempty"`

	// GptImageDisabled is the kill switch for the gpt_image channel. Flip
	// to true when upstream protocol shifts, cf cookies fail at scale, or
	// billing anomalies require an immediate freeze: the channel keeps its
	// 200 channel-test (so it doesn't auto-disable) but rejects every
	// /v1/images/generations request with a clear 4xx.
	GptImageDisabled bool `json:"gpt_image_disabled,omitempty"`

	// OnlineImageOperations declares which online image operations this
	// channel may advertise. OpenAI-compatible gpt-image-2 models, ChatGPTWeb,
	// and GptImage channels retain their audited generate+edit defaults when
	// this list is absent. Other OpenAI-compatible models require an explicit
	// declaration; when present the list restricts or disables the defaults.
	OnlineImageOperations []string `json:"online_image_operations"`

	// GptImageMaxConcurrent caps per-account inflight image requests on the
	// gpt_image channel. 0 means "no per-account cap" (rely only on global
	// limiter). >0 prevents a single account from being saturated by image
	// generation (which can take 30s+ per call). Recommended production
	// value: 2-3.
	GptImageMaxConcurrent int `json:"gpt_image_max_concurrent,omitempty"`

	// VideoMaxConcurrent caps inflight video generation tasks on this channel.
	// 0 means no channel-level cap (falls back to VIDEO_INFLIGHT_PER_CHANNEL /
	// VIDEO_INFLIGHT_CHANNEL_LIMITS). When >0 and another compatible active
	// channel exists in the same routing group, pre-selection overflows excess
	// requests to the fallback channel instead of failing or returning 429.
	VideoMaxConcurrent int `json:"video_max_concurrent,omitempty"`

	// VideoDispatchMaxInflight caps how many upstream video/tool tasks may be
	// simultaneously dispatched to this channel before excess low-priority
	// deferred VideoSubmitPlan entries wait in the durable reservoir queue
	// without returning 429. 0 uses VIDEO_DISPATCH_CHANNEL_LIMITS or the
	// self-hosted FAL default (6); non-self-hosted channels default to uncapped.
	VideoDispatchMaxInflight int `json:"video_dispatch_max_inflight,omitempty"`
}

// Reservations are operator-reviewed ceilings, not supplier invoices or prices.
type FalUpscaleSettings struct {
	USDCNY     float64            `json:"usd_cny"`
	ReserveUSD map[string]float64 `json:"reserve_usd"`
}

// MPSUpscaleSettings controls CNY sell markup over Tencent MPS official list rates.
// A nil pointer or zero Markup defaults to 1.0 (official list price).
// Optional ModelMarkups overrides Markup for specific model IDs; omitted models fall back to Markup.
type MPSUpscaleSettings struct {
	Markup       float64            `json:"markup,omitempty"`
	ModelMarkups map[string]float64 `json:"model_markups,omitempty"`
}

func isValidMPSMarkupValue(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 1.0 && v <= 10.0
}

func (s *MPSUpscaleSettings) EffectiveMarkup() (float64, bool) {
	if s == nil {
		return 1.0, true
	}
	base := 1.0
	if s.Markup != 0 {
		if !isValidMPSMarkupValue(s.Markup) {
			return 0, false
		}
		base = s.Markup
	}
	for k, v := range s.ModelMarkups {
		trimmed := strings.TrimSpace(k)
		if trimmed == "" || trimmed != k || !isValidMPSMarkupValue(v) {
			return 0, false
		}
	}
	return base, true
}

func (s *MPSUpscaleSettings) EffectiveMarkupForModel(modelID string) (float64, bool) {
	base, ok := s.EffectiveMarkup()
	if !ok {
		return 0, false
	}
	if s != nil && len(s.ModelMarkups) > 0 {
		if v, exists := s.ModelMarkups[strings.TrimSpace(modelID)]; exists {
			return v, true
		}
	}
	return base, true
}

const (
	ClaudeWebExecutionEngineLegacy        = "legacy"
	ClaudeWebExecutionEngineCPASidecar    = "cpa_sidecar"
	CodexExecutionEngineLegacy            = "legacy"
	CodexExecutionEngineCPASidecar        = "cpa_sidecar"
	CodexExecutionEngineCPANative         = "cpa_native"
	OpenAICompatExecutionEngineCPASidecar = "cpa_sidecar"
	CursorNativeRuntimeProfileSDK         = "sdk"
	CursorNativeRuntimeProfileSand        = "sand"
	SeedanceArkAssetModeAlways            = "always"
	SeedanceArkAssetModePrivacyFallback   = "privacy_fallback"
	MediaDeliveryModeCOS                  = "cos"
	MediaDeliveryModeDirect               = "direct"
)

func IsValidMediaDeliveryMode(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", MediaDeliveryModeCOS, MediaDeliveryModeDirect:
		return true
	default:
		return false
	}
}

func (s ChannelSettings) IsExternalAPIDisabled() bool {
	return s.ExternalAPIDisabled
}

func (s ChannelSettings) ResolveMediaDeliveryMode() string {
	if strings.EqualFold(strings.TrimSpace(s.MediaDeliveryMode), MediaDeliveryModeDirect) {
		return MediaDeliveryModeDirect
	}
	return MediaDeliveryModeCOS
}

func (s ChannelSettings) UsesDirectMediaDelivery() bool {
	return s.ResolveMediaDeliveryMode() == MediaDeliveryModeDirect
}

func (s ChannelSettings) ResolveSeedanceArkAssetMode() string {
	if strings.EqualFold(strings.TrimSpace(s.SeedanceArkAssetMode), SeedanceArkAssetModePrivacyFallback) {
		return SeedanceArkAssetModePrivacyFallback
	}
	return SeedanceArkAssetModeAlways
}

func (s ChannelSettings) ResolveCursorNativeRuntimeProfile() string {
	if s.CursorNativeRuntimeProfile == CursorNativeRuntimeProfileSand {
		return CursorNativeRuntimeProfileSand
	}
	return CursorNativeRuntimeProfileSDK
}

// ResolveCursorAgentV1RuntimeProfile is the type-64 view of the same field:
// only an explicit "sdk" opts a channel into the legacy Agent v1 wire.
func (s ChannelSettings) ResolveCursorAgentV1RuntimeProfile() string {
	if s.CursorNativeRuntimeProfile == CursorNativeRuntimeProfileSDK {
		return CursorNativeRuntimeProfileSDK
	}
	return CursorNativeRuntimeProfileSand
}

func (s ChannelSettings) UsesOpenAICompatCPASidecar() bool {
	return s.OpenAICompatExecutionEngine == OpenAICompatExecutionEngineCPASidecar
}

func (s ChannelSettings) ResolveClaudeWebExecutionEngine() string {
	switch s.ClaudeWebExecutionEngine {
	case ClaudeWebExecutionEngineCPASidecar:
		return ClaudeWebExecutionEngineCPASidecar
	default:
		return ClaudeWebExecutionEngineLegacy
	}
}

func (s ChannelSettings) ResolveCodexExecutionEngine() string {
	switch s.CodexExecutionEngine {
	case CodexExecutionEngineCPASidecar, CodexExecutionEngineCPANative:
		return s.CodexExecutionEngine
	default:
		return CodexExecutionEngineLegacy
	}
}

func (s ChannelSettings) UsesCodexCPAExecutionEngine() bool {
	engine := s.ResolveCodexExecutionEngine()
	return engine == CodexExecutionEngineCPASidecar || engine == CodexExecutionEngineCPANative
}

func (s ChannelSettings) UsesCodexCPANativeRequests() bool {
	return s.ResolveCodexExecutionEngine() == CodexExecutionEngineCPANative
}

type VertexKeyType string

const (
	VertexKeyTypeJSON   VertexKeyType = "json"
	VertexKeyTypeAPIKey VertexKeyType = "api_key"
)

type AwsKeyType string

const (
	AwsKeyTypeAKSK   AwsKeyType = "ak_sk" // 默认
	AwsKeyTypeApiKey AwsKeyType = "api_key"
)

type ChannelOtherSettings struct {
	AzureResponsesVersion                 string        `json:"azure_responses_version,omitempty"`
	VertexKeyType                         VertexKeyType `json:"vertex_key_type,omitempty"` // "json" or "api_key"
	OpenRouterEnterprise                  *bool         `json:"openrouter_enterprise,omitempty"`
	ClaudeBetaQuery                       bool          `json:"claude_beta_query,omitempty"`         // Claude 渠道是否强制追加 ?beta=true
	AllowServiceTier                      bool          `json:"allow_service_tier,omitempty"`        // 是否允许 service_tier 透传（默认过滤以避免额外计费）
	AllowInferenceGeo                     bool          `json:"allow_inference_geo,omitempty"`       // 是否允许 inference_geo 透传（仅 Claude，默认过滤以满足数据驻留合规
	AllowSafetyIdentifier                 bool          `json:"allow_safety_identifier,omitempty"`   // 是否允许 safety_identifier 透传（默认过滤以保护用户隐私）
	DisableStore                          bool          `json:"disable_store,omitempty"`             // 是否禁用 store 透传（默认允许透传，禁用后可能导致 Codex 无法使用）
	AllowIncludeObfuscation               bool          `json:"allow_include_obfuscation,omitempty"` // 是否允许 stream_options.include_obfuscation 透传（默认过滤以避免关闭流混淆保护）
	AwsKeyType                            AwsKeyType    `json:"aws_key_type,omitempty"`
	UpstreamModelUpdateCheckEnabled       bool          `json:"upstream_model_update_check_enabled,omitempty"`        // 是否检测上游模型更新
	UpstreamModelUpdateAutoSyncEnabled    bool          `json:"upstream_model_update_auto_sync_enabled,omitempty"`    // 是否自动同步上游模型更新
	UpstreamModelUpdateLastCheckTime      int64         `json:"upstream_model_update_last_check_time,omitempty"`      // 上次检测时间
	UpstreamModelUpdateLastDetectedModels []string      `json:"upstream_model_update_last_detected_models,omitempty"` // 上次检测到的可加入模型
	UpstreamModelUpdateLastRemovedModels  []string      `json:"upstream_model_update_last_removed_models,omitempty"`  // 上次检测到的可删除模型
	UpstreamModelUpdateIgnoredModels      []string      `json:"upstream_model_update_ignored_models,omitempty"`       // 手动忽略的模型
	// UpstreamAccessToken 是上游中转站（new-api 系列）的"用户访问令牌"——区别于
	// channel.Key（sk-*，只能查 token 自己的额度）。填了之后 balance fetcher 会
	// 用它调上游 /api/user/self 拿账户的真实剩余 quota（用户在上游充的钱），
	// 而不是受 token 上限影响的伪余额。空字符串 = 不启用，回退到 sk-* 路径。
	UpstreamAccessToken string `json:"upstream_access_token,omitempty"`
	// UpstreamRefreshToken 是 sub2api 登录返回的 refresh_token，用于 access_token
	// 过期后自动续期。它和 UpstreamAccessToken 一样属于敏感凭据，返回给前端前
	// 必须清空。
	UpstreamRefreshToken string `json:"upstream_refresh_token,omitempty"`
	// UpstreamLoginEmail / UpstreamLoginPassword 是 sub2api 的便捷登录输入。
	// Password 只允许作为保存请求里的临时字段：后端用它换 JWT 后会立刻清空，
	// 不落库；Email 可保留，方便下次编辑时知道是哪一个上游账户。
	UpstreamLoginEmail    string `json:"upstream_login_email,omitempty"`
	UpstreamLoginPassword string `json:"upstream_login_password,omitempty"`
	// VolcengineAccessKeyID / VolcengineSecretAccessKey 用于火山费用中心
	// QueryBalanceAcct。它们是账号级 IAM 凭据，不是方舟推理 API Key；两者都
	// 按敏感字段处理，返回管理端前必须清空，编辑时留空表示保留原值。
	VolcengineAccessKeyID     string `json:"volcengine_access_key_id,omitempty"`
	VolcengineSecretAccessKey string `json:"volcengine_secret_access_key,omitempty"`
	// UpstreamUserID 是上游账户的 user_id，**仅 new-api 系列上游需要**——
	// new-api 的 UserAuth 中间件强制要求 New-Api-User 头与 access_token 对应的
	// user_id 匹配（middleware/auth.go authHelper），缺这条就 401。admin 在上游
	// "个人设置"页能看到自己 user_id。值 = 0 表示未配置。sub2api 上游用 JWT
	// 鉴权不需要 user_id，可以留空。
	UpstreamUserID int `json:"upstream_user_id,omitempty"`
	// UpstreamType 标识上游中转站的类型，决定 balance fetcher 走哪条路径：
	//   - ""        : 默认，按 new-api 处理（向后兼容）
	//   - "new-api" : 显式选 new-api，调 /api/user/self + New-Api-User 头
	//   - "sub2api" : Wei-Shaw/sub2api，调 /api/v1/user/profile + Bearer JWT
	//   - "xpiki"   : XPIKI public key-status，调 /api/public/key-status + Bearer API key
	//   - "portal"  : PORTAL/blackheart 类二开面板，调面板的会话端点（默认
	//     <base_url>/api/auth/session）+ Cookie 鉴权，读 user.balance。
	//     余额在面板主机上（host 可能与推理 API 主机不同），用 UpstreamBalanceURL 指定。
	// 后续如果支持更多上游类型（FastAPI / one-hub 等）在这里加 case。
	UpstreamType string `json:"upstream_type,omitempty"`
	// UpstreamBalanceURL 是上游账户余额查询的完整 URL，仅 portal 类上游需要
	// （余额端点通常不在推理 API 主机上）。留空时回退到 <base_url>/api/auth/session。
	UpstreamBalanceURL string `json:"upstream_balance_url,omitempty"`
}

func (s *ChannelOtherSettings) IsOpenRouterEnterprise() bool {
	if s == nil || s.OpenRouterEnterprise == nil {
		return false
	}
	return *s.OpenRouterEnterprise
}
