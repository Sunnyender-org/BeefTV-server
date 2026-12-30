package dto

import "github.com/QuantumNous/new-api/constant"

// 这里不好动就不动了，本来想独立出来的（
type OpenAIModels struct {
	MediaCapabilities         map[string]MediaTaskCapability `json:"media_capabilities,omitempty"`
	MediaCapabilitiesVersion  string                         `json:"media_capabilities_version,omitempty"`
	ImageCapabilities         *ImageCapabilityConfig         `json:"image_capabilities,omitempty"`
	ImageCapabilitiesVersion  string                         `json:"image_capabilities_version,omitempty"`
	Id                        string                         `json:"id"`
	Object                    string                         `json:"object"`
	Created                   int                            `json:"created"`
	OwnedBy                   string                         `json:"owned_by"`
	ModelType                 string                         `json:"model_type,omitempty"`
	SupportedEndpointTypes    []constant.EndpointType        `json:"supported_endpoint_types"`
	InputModalities           []string                       `json:"input_modalities,omitempty"`
	SupportsMediaReview       *bool                          `json:"supports_media_review,omitempty"`
	VideoCapabilities         map[string]any                 `json:"video_capabilities,omitempty"`
	VideoCapabilitiesVersion  string                         `json:"video_capabilities_version,omitempty"`
	VideoPricing              map[string]any                 `json:"video_pricing,omitempty"`
	Pricing                   any                            `json:"pricing,omitempty"`
	DisplayName               string                         `json:"display_name,omitempty"`
	Name                      string                         `json:"name,omitempty"`
	Description               string                         `json:"description,omitempty"`
	APIBackend                string                         `json:"api_backend,omitempty"`
	ContextWindow             int                            `json:"context_window,omitempty"`
	ReasoningEffort           string                         `json:"reasoning_effort,omitempty"`
	SupportsReasoningEffort   bool                           `json:"supports_reasoning_effort,omitempty"`
	ReasoningEfforts          []ReasoningEffortOption        `json:"reasoning_efforts,omitempty"`
	StreamToolCalls           *bool                          `json:"stream_tool_calls,omitempty"`
	SupportsParallelToolCalls *bool                          `json:"supports_parallel_tool_calls,omitempty"`
	SupportsBackendSearch     *bool                          `json:"supports_backend_search,omitempty"`
}

type ReasoningEffortOption struct {
	ID          string `json:"id"`
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Default     bool   `json:"default"`
}

type AnthropicModel struct {
	ID             string `json:"id"`
	CreatedAt      string `json:"created_at"`
	DisplayName    string `json:"display_name"`
	Type           string `json:"type"`
	MaxInputTokens int    `json:"max_input_tokens,omitempty"`
	MaxTokens      int    `json:"max_tokens,omitempty"`
}

type GeminiModel struct {
	Name                       interface{}   `json:"name"`
	BaseModelId                interface{}   `json:"baseModelId"`
	Version                    interface{}   `json:"version"`
	DisplayName                interface{}   `json:"displayName"`
	Description                interface{}   `json:"description"`
	InputTokenLimit            interface{}   `json:"inputTokenLimit"`
	OutputTokenLimit           interface{}   `json:"outputTokenLimit"`
	SupportedGenerationMethods []interface{} `json:"supportedGenerationMethods"`
	Thinking                   interface{}   `json:"thinking"`
	Temperature                interface{}   `json:"temperature"`
	MaxTemperature             interface{}   `json:"maxTemperature"`
	TopP                       interface{}   `json:"topP"`
	TopK                       interface{}   `json:"topK"`
}
