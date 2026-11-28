package model

const (
	OnlineTaskDispatchPhaseImageRecovery  = "image_recovery"
	OnlineTaskDispatchPhaseVideoReady     = "video_ready"
	OnlineTaskDispatchPhaseVideoClaimed   = "video_claimed"
	OnlineTaskDispatchPhaseVideoExecuting = "video_executing"
	OnlineTaskDispatchPhaseVideoFinishing = "video_finishing"
	OnlineTaskDispatchPhaseVideoUnknown   = "video_unknown"

	OnlineTaskDispatchPhaseReady     = "ready"
	OnlineTaskDispatchPhaseClaimed   = "claimed"
	OnlineTaskDispatchPhaseExecuting = "executing"
	OnlineTaskDispatchPhaseLinked    = "linked"
	OnlineTaskDispatchPhaseTerminal  = "terminal"

	OnlineTaskBillingStateReserved  = "reserved"
	OnlineTaskBillingStateSettling  = "settling"
	OnlineTaskBillingStateSettled   = "settled"
	OnlineTaskBillingStateRefunding = "refunding"
	OnlineTaskBillingStateRefunded  = "refunded"

	OnlineTaskFundingSourceFree         = "free"
	OnlineTaskFundingSourceWallet       = "wallet"
	OnlineTaskFundingSourceSubscription = "subscription"
	OnlineTaskFundingSourceComposite    = "composite"

	OnlineTaskUsageLogStatePending  = "pending"
	OnlineTaskUsageLogStateEmitting = "emitting"
	OnlineTaskUsageLogStateEmitted  = "emitted"
)

// OnlineTaskOperation stores the durable orchestration state for one online
// task. The short, explicitly named indexes remain compatible with MySQL 5.7.
// Ownership and lifecycle links are validated by the transaction that creates
// the operation; physical foreign keys are intentionally avoided so additive
// migrations remain safe during rolling upgrades.
type OnlineTaskOperation struct {
	ID int64 `json:"-" gorm:"primaryKey;autoIncrement;index:idx_oe_claim,priority:3;index:idx_oe_stale,priority:3"`

	UserId             int    `json:"user_id" gorm:"not null;uniqueIndex:ux_oe_user_idem,priority:1;index:idx_oe_user_created,priority:1"`
	TaskID             string `json:"task_id" gorm:"type:varchar(64);not null;uniqueIndex:ux_oe_task"`
	ArtifactPublicID   string `json:"artifact_id" gorm:"type:varchar(64);not null;uniqueIndex:ux_oe_artifact"`
	IdempotencyKeyHash string `json:"-" gorm:"type:char(64);not null;uniqueIndex:ux_oe_user_idem,priority:2"`
	RequestHash        string `json:"-" gorm:"type:char(64);not null"`
	Operation          string `json:"operation" gorm:"type:varchar(32)"`
	Model              string `json:"model" gorm:"type:varchar(191)"`
	RoutingGroup       string `json:"-" gorm:"type:varchar(64)"`

	DispatchPhase         string `json:"dispatch_phase" gorm:"type:varchar(32);not null;default:'ready';index:idx_oe_claim,priority:1;index:idx_oe_stale,priority:1"`
	AvailableAt           int64  `json:"available_at" gorm:"type:bigint;not null;default:0;index:idx_oe_claim,priority:2"`
	LeaseOwner            string `json:"-" gorm:"type:varchar(64);not null;default:''"`
	LeaseToken            string `json:"-" gorm:"type:varchar(64);not null;default:''"`
	LeaseVersion          int64  `json:"-" gorm:"type:bigint;not null;default:0"`
	LeaseExpiresAt        int64  `json:"-" gorm:"type:bigint;not null;default:0;index:idx_oe_stale,priority:2"`
	ClaimCount            int    `json:"claim_count" gorm:"type:int;not null;default:0"`
	MaxClaims             int    `json:"max_claims" gorm:"type:int;not null;default:3"`
	CancelRequestedAt     int64  `json:"cancel_requested_at" gorm:"type:bigint;not null;default:0"`
	ErrorCode             string `json:"error_code,omitempty" gorm:"type:varchar(64);not null;default:''"`
	ErrorMessage          string `json:"error_message,omitempty" gorm:"type:varchar(255);not null;default:''"`
	ChannelExclusionsJSON string `json:"-" gorm:"type:varchar(512);not null;default:''"`

	CreatedAt int64 `json:"created_at" gorm:"type:bigint;autoCreateTime;index:idx_oe_user_created,priority:2"`
	UpdatedAt int64 `json:"updated_at" gorm:"type:bigint;autoUpdateTime"`
}

func (OnlineTaskOperation) TableName() string {
	return "online_task_operations"
}

// OnlineTaskPayload is deliberately separate from Task.Data. PayloadJSON may
// contain a prompt and other typed request inputs, so it can never be exposed
// through JSON serialization. Credentials, provider headers, raw upstream
// bodies, and file bytes are forbidden by the service contract.
type OnlineTaskPayload struct {
	ID                     int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	TaskID                 string `json:"task_id" gorm:"type:varchar(64);not null;uniqueIndex:ux_oe_payload_task"`
	UserId                 int    `json:"user_id" gorm:"not null;index:idx_oe_payload_owner_source,priority:1"`
	SourceArtifactPublicID string `json:"source_artifact_id,omitempty" gorm:"type:varchar(64);not null;default:'';index:idx_oe_payload_owner_source,priority:2"`
	SchemaVersion          int    `json:"schema_version" gorm:"type:int;not null;default:1"`
	PayloadJSON            string `json:"-" gorm:"type:text;not null"`
	CreatedAt              int64  `json:"created_at" gorm:"type:bigint;autoCreateTime"`
	UpdatedAt              int64  `json:"updated_at" gorm:"type:bigint;autoUpdateTime"`
}

func (OnlineTaskPayload) TableName() string {
	return "online_task_payloads"
}

// OnlineTaskBillingLedger is the durable source of truth for reservation and
// terminal settlement. Sensitive pricing inputs are never serialized.
type OnlineTaskBillingLedger struct {
	ID                          int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	TaskID                      string `json:"task_id" gorm:"type:varchar(64);not null;uniqueIndex:ux_oe_ledger_task"`
	UserId                      int    `json:"user_id" gorm:"not null;index:idx_oe_ledger_user_state,priority:1"`
	State                       string `json:"state" gorm:"type:varchar(32);not null;default:'reserved';index:idx_oe_ledger_user_state,priority:2;index:idx_oe_ledger_reconcile,priority:1"`
	FundingSource               string `json:"funding_source" gorm:"type:varchar(32);not null"`
	BillingPreference           string `json:"billing_preference" gorm:"type:varchar(32);not null;default:''"`
	EstimatedQuota              int64  `json:"estimated_quota" gorm:"type:bigint;not null;default:0"`
	ReservedQuota               int64  `json:"reserved_quota" gorm:"type:bigint;not null;default:0"`
	ActualQuota                 int64  `json:"actual_quota" gorm:"type:bigint;not null;default:0"`
	WalletReserved              int64  `json:"wallet_reserved" gorm:"type:bigint;not null;default:0"`
	SubscriptionReserved        int64  `json:"subscription_reserved" gorm:"type:bigint;not null;default:0"`
	SubscriptionId              int    `json:"subscription_id" gorm:"type:int;not null;default:0"`
	SubscriptionRequestId       string `json:"-" gorm:"type:varchar(64);not null;default:''"`
	BillingReservationRequestId string `json:"-" gorm:"type:varchar(64);not null;default:''"`
	SubscriptionPeriodEpoch     int64  `json:"-" gorm:"type:bigint;not null;default:0"`
	AppliedPostDelta            int64  `json:"applied_post_delta" gorm:"type:bigint;not null;default:0"`
	ShortfallQuota              int64  `json:"shortfall_quota" gorm:"type:bigint;not null;default:0"`
	PricingSnapshotJSON         string `json:"-" gorm:"type:text;not null"`
	UsagePromptTokens           int    `json:"usage_prompt_tokens" gorm:"type:int;not null;default:0"`
	UsageCompletionTokens       int    `json:"usage_completion_tokens" gorm:"type:int;not null;default:0"`
	UsageTotalTokens            int    `json:"usage_total_tokens" gorm:"type:int;not null;default:0"`
	UsageLogState               string `json:"-" gorm:"type:varchar(16);not null;default:'';index:idx_oe_usage_log,priority:1"`
	UsageLogAvailableAt         int64  `json:"-" gorm:"type:bigint;not null;default:0;index:idx_oe_usage_log,priority:2"`
	UsageLogLeaseToken          string `json:"-" gorm:"type:varchar(64);not null;default:''"`
	UsageLogLeaseExpiresAt      int64  `json:"-" gorm:"type:bigint;not null;default:0"`
	UsageLogAttempts            int    `json:"-" gorm:"type:int;not null;default:0"`
	Version                     int64  `json:"version" gorm:"type:bigint;not null;default:0"`
	TerminalAt                  int64  `json:"terminal_at" gorm:"type:bigint;not null;default:0"`
	CreatedAt                   int64  `json:"created_at" gorm:"type:bigint;autoCreateTime"`
	UpdatedAt                   int64  `json:"updated_at" gorm:"type:bigint;autoUpdateTime;index:idx_oe_ledger_user_state,priority:3;index:idx_oe_ledger_reconcile,priority:2"`
}

func (OnlineTaskBillingLedger) TableName() string {
	return "online_task_billing_ledgers"
}
