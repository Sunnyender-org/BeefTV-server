package dto

// OnlineExperienceCapability is intentionally channel-free. Group is
// server-derived and retained so operations from separate routing pools are
// never merged into a capability that no single group can actually execute.
type OnlineExperienceCapability struct {
	Model              string   `json:"model"`
	Group              string   `json:"group"`
	Operations         []string `json:"operations"`
	Seconds            []int    `json:"seconds,omitempty"`
	Resolutions        []string `json:"resolutions,omitempty"`
	Ratios             []string `json:"ratios,omitempty"`
	DefaultSeconds     *int     `json:"default_seconds,omitempty"`
	DefaultResolution  *string  `json:"default_resolution,omitempty"`
	DefaultRatio       *string  `json:"default_ratio,omitempty"`
	MaxReferenceImages *int     `json:"max_reference_images,omitempty"`
}

type OnlineExperienceBootstrapResponse struct {
	Surface        string                       `json:"surface"`
	RolloutVersion string                       `json:"rollout_version"`
	Capabilities   []OnlineExperienceCapability `json:"capabilities"`
}

// OnlineExperienceTaskSubmitRequest is the typed consumer request persisted
// for the durable Task -> Artifact worker. Optional scalar fields use pointers
// so an explicitly supplied zero/false is not silently dropped before the
// worker converts the request for an upstream provider.
type OnlineExperienceTaskSubmitRequest struct {
	ExpectedPriceVersion *string  `json:"expected_price_version,omitempty"`
	ExpectedQuota        *int64   `json:"expected_quota,omitempty"`
	Operation            string   `json:"operation"`
	Model                string   `json:"model"`
	Group                *string  `json:"group,omitempty"`
	Prompt               string   `json:"prompt"`
	N                    *uint    `json:"n,omitempty"`
	Size                 *string  `json:"size,omitempty"`
	Quality              *string  `json:"quality,omitempty"`
	Background           *string  `json:"background,omitempty"`
	OutputFormat         *string  `json:"output_format,omitempty"`
	OutputCompression    *int     `json:"output_compression,omitempty"`
	InputFidelity        *string  `json:"input_fidelity,omitempty"`
	Watermark            *bool    `json:"watermark,omitempty"`
	SourceArtifactID     *string  `json:"source_artifact_id,omitempty"`
	SourceArtifactIDs    []string `json:"source_artifact_ids,omitempty"`
	Seconds              *int     `json:"seconds,omitempty"`
	InputSeconds         *int     `json:"input_seconds,omitempty"`
	Resolution           *string  `json:"resolution,omitempty"`
	Ratio                *string  `json:"ratio,omitempty"`
	SessionID            *string  `json:"session_id,omitempty"`
	MessageID            *string  `json:"message_id,omitempty"`
}

type OnlineExperienceVideoQuoteRequest struct {
	Operation         string   `json:"operation"`
	Model             string   `json:"model"`
	Group             *string  `json:"group,omitempty"`
	Seconds           *int     `json:"seconds,omitempty"`
	InputSeconds      *int     `json:"input_seconds,omitempty"`
	Resolution        *string  `json:"resolution,omitempty"`
	Ratio             *string  `json:"ratio,omitempty"`
	SourceArtifactID  *string  `json:"source_artifact_id,omitempty"`
	SourceArtifactIDs []string `json:"source_artifact_ids,omitempty"`
}

type OnlineExperienceVideoQuoteBreakdown struct {
	Resolution                 string `json:"resolution"`
	Seconds                    int    `json:"seconds"`
	ReferenceImageCount        int    `json:"reference_image_count"`
	ExtraReferenceVideoSeconds int    `json:"extra_reference_video_seconds"`
}

type OnlineExperienceVideoQuoteResponse struct {
	Currency            string                              `json:"currency"`
	EstimatedAmount     float64                             `json:"estimated_amount"`
	EstimateAssumptions []string                            `json:"estimate_assumptions,omitempty"`
	EstimatedQuota      int64                               `json:"estimated_quota"`
	Approximate         bool                                `json:"approximate,omitempty"`
	Breakdown           OnlineExperienceVideoQuoteBreakdown `json:"breakdown"`
}

type OnlineExperienceTaskSubmitResponse struct {
	TaskID     string `json:"task_id"`
	Status     string `json:"status"`
	PollURL    string `json:"poll_url"`
	ArtifactID string `json:"artifact_id"`
	Replayed   bool   `json:"replayed"`
}

type OnlineExperienceTaskError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type OnlineExperienceTaskErrorResponse struct {
	Success   bool                      `json:"success"`
	Error     OnlineExperienceTaskError `json:"error"`
	RequestID string                    `json:"request_id,omitempty"`
}

// OnlineMediaCapability adds online-task constraints to the channel-free route
// projection. Omitted size/quality enums mean upstream defaults or passthrough;
// they must not be interpreted as a guessed list of provider-supported values.
type OnlineMediaCapability struct {
	OnlineExperienceCapability
	MediaType            string   `json:"media_type"`
	ImageParameterPolicy string   `json:"image_parameter_policy,omitempty"`
	ImageQualities       []string `json:"qualities,omitempty"`
	ImageSizes           []string `json:"sizes,omitempty"`
	DefaultImageQuality  string   `json:"default_quality,omitempty"`
	DefaultImageSize     string   `json:"default_size,omitempty"`
	MaxImages            *int     `json:"max_images,omitempty"`
}

type OnlineMediaCapabilitiesResponse struct {
	Enabled      bool                    `json:"enabled"`
	Capabilities []OnlineMediaCapability `json:"capabilities"`
}

// The quote accepts the same parameters as submit, including the actual prompt
// for token estimation. It never creates a task or reserves funds.
type OnlineExperienceImageQuoteRequest = OnlineExperienceTaskSubmitRequest

type OnlineExperienceImageQuoteResponse struct {
	PricingVersion  string  `json:"pricing_version,omitempty"`
	CurrencySymbol  string  `json:"currency_symbol,omitempty"`
	Model           string  `json:"model"`
	Group           string  `json:"group"`
	EstimatedQuota  int64   `json:"estimated_quota"`
	Approximate     bool    `json:"approximate"`
	Currency        string  `json:"currency"`
	EstimatedAmount float64 `json:"estimated_amount"`
	EstimateBasis   string  `json:"estimate_basis"`
}
