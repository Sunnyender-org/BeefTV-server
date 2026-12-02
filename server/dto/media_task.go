package dto

import "encoding/json"

type MediaProtocolDiscovery struct {
	Version              string   `json:"version"`
	SupportedMediaTypes  []string `json:"supported_media_types"`
	TaskSubmitURL        string   `json:"task_submit_url"`
	TaskQueryURLTemplate string   `json:"task_query_url_template"`
	UploadsURL           string   `json:"uploads_url"`
	AsyncSupported       bool     `json:"async_supported,omitempty"`
	SyncCompatEndpoints  []string `json:"sync_compat_endpoints,omitempty"`
}

type MediaTaskWebhook struct {
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

type MediaTaskRequest struct {
	TaskRef   string                     `json:"task_ref"`
	MediaType string                     `json:"media_type"`
	Model     string                     `json:"model"`
	Operation string                     `json:"operation"`
	Input     MediaTaskInput             `json:"input"`
	Options   map[string]json.RawMessage `json:"options,omitempty"`
	Async     bool                       `json:"async,omitempty"`
	Webhook   *MediaTaskWebhook          `json:"webhook,omitempty"`
}

type MediaTaskWebhookEvent struct {
	ID        string              `json:"id"`
	Event     string              `json:"event"`
	CreatedAt int64               `json:"created_at"`
	TaskRef   string              `json:"task_ref"`
	MediaType string              `json:"media_type"`
	Data      MediaTaskProjection `json:"data"`
}
type MediaTaskInput struct {
	Prompt     string           `json:"prompt"`
	References []MediaReference `json:"references,omitempty"`
}
type MediaReference struct {
	Kind string `json:"kind"`
	Role string `json:"role"`
	URL  string `json:"url"`
}

// Output metadata is the original provider item with delivery fields removed.
// It preserves layer index/name/bounds and other supported image result fields.
type MediaTaskOutput struct {
	Kind     string                     `json:"kind"`
	URL      string                     `json:"url"`
	Metadata map[string]json.RawMessage `json:"metadata,omitempty"`
}
type MediaTaskError struct {
	Code     string `json:"code"`
	Category string `json:"category"`
	Message  string `json:"message"`
	// Optional error contract v1 diagnostics. Reason is the original rejection
	// code, UserMessage a specific localized sentence, RequestID the original
	// API request id. All are omitted when unknown.
	Reason      string `json:"reason,omitempty"`
	UserMessage string `json:"user_message,omitempty"`
	RequestID   string `json:"request_id,omitempty"`
}

// WithCause attaches the optional diagnostics without changing the base fields.
func (e *MediaTaskError) WithCause(reason, userMessage, requestID string) *MediaTaskError {
	e.Reason, e.UserMessage, e.RequestID = reason, userMessage, requestID
	return e
}

type MediaResultReceipt struct {
	Format    string `json:"format"`
	URL       string `json:"url"`
	ExpiresAt int64  `json:"expires_at"`
}
type MediaTaskProjection struct {
	TaskRef           string                     `json:"task_ref"`
	MediaType         string                     `json:"media_type"`
	Status            string                     `json:"status"`
	ReconcileDeadline int64                      `json:"reconcile_deadline,omitempty"`
	ReconcilePending  bool                       `json:"-"`
	TaskID            string                     `json:"task_id,omitempty"`
	Outputs           []MediaTaskOutput          `json:"outputs"`
	Metadata          map[string]json.RawMessage `json:"metadata,omitempty"`
	Usage             json.RawMessage            `json:"usage,omitempty"`
	BillingState      string                     `json:"billing_state,omitempty"`
	Quota             *int                       `json:"quota,omitempty"`
	ReservedQuota     *int                       `json:"reserved_quota,omitempty"`
	ChargedQuota      *int                       `json:"charged_quota,omitempty"`
	AdjustmentQuota   *int                       `json:"adjustment_quota,omitempty"`
	UsageState        string                     `json:"usage_state,omitempty"`
	ResultReceipt     *MediaResultReceipt        `json:"result_receipt,omitempty"`
	Error             *MediaTaskError            `json:"error,omitempty"`
}
