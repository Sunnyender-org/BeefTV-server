package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RiskProviderOpenAI = "openai"

	RiskIdentifierTypeSafetyIdentifier = "safety_identifier"

	RiskStateClear      = "clear"
	RiskStateWatch      = "watch"
	RiskStateThrottled  = "throttled"
	RiskStateReview     = "review"
	RiskStateRestricted = "restricted"
	RiskStateFrozen     = "frozen"

	RiskReviewStatusOpen         = "open"
	RiskReviewStatusDismissed    = "dismissed"
	RiskReviewStatusWarned       = "warned"
	RiskReviewStatusRestricted   = "restricted"
	RiskReviewStatusFrozen       = "frozen"
	RiskReviewStatusDisabled     = "disabled"
	RiskReviewStatusTempDisabled = "temporary_disabled"
	RiskReviewStatusResolved     = "resolved"

	RiskProviderScopeProvider    = "provider"
	RiskProviderScopeChannelType = "channel_type"
	RiskProviderScopeChannelID   = "channel_id"

	RiskSourceOpenAISafetyIdentifier = "openai_safety_identifier"
	RiskSourceOpenAIModeration       = "openai_moderation"
	RiskSourceUpstreamPolicyError    = "upstream_policy_error"
	RiskSourceLocalSensitiveWord     = "local_sensitive_word"
	RiskSourceRateLimit              = "rate_limit"
	RiskSourceManual                 = "manual"
	RiskSourceAuto                   = "auto"

	RiskSignalIdentifierBlocked     = "identifier_blocked"
	RiskSignalPolicyViolation       = "policy_violation"
	RiskSignalModerationFlagged     = "moderation_flagged"
	RiskSignalKnownBadBlocked       = "known_bad_blocked"
	RiskSignalThrottleHit           = "throttle_hit"
	RiskSignalManualDismiss         = "manual_dismiss"
	RiskSignalManualWarn            = "manual_warn"
	RiskSignalManualRestrict        = "manual_restrict_provider"
	RiskSignalManualUnrestrict      = "manual_unrestrict_provider"
	RiskSignalManualFreeze          = "manual_freeze"
	RiskSignalManualUnfreeze        = "manual_unfreeze"
	RiskSignalManualDisableUser     = "manual_disable_user"
	RiskSignalManualTempDisableUser = "manual_temp_disable_user"
	RiskSignalManualTempRestoreUser = "manual_temp_restore_user"
	RiskSignalManualEnableUser      = "manual_enable_user"
	RiskSignalAutoDisableUser       = "auto_disable_user"
	RiskSignalAutoTempDisableUser   = "auto_temp_disable_user"
	RiskSignalAutoCyberWarning      = "auto_cyber_warning"

	RiskPolicyFamilyCyber                 = "cyber_policy"
	RiskPolicyFamilyImage                 = "image_policy"
	RiskNotificationKindCyberFirstWarning = "cyber_first_warning"

	RiskSeverityInfo     = "info"
	RiskSeverityLow      = "low"
	RiskSeverityMedium   = "medium"
	RiskSeverityHigh     = "high"
	RiskSeverityCritical = "critical"

	RiskActionNone             = "none"
	RiskActionLog              = "log"
	RiskActionThrottle         = "throttle"
	RiskActionReview           = "review"
	RiskActionRestrictProvider = "restrict_provider"
	RiskActionFreeze           = "freeze"
	RiskActionDisableUser      = "disable_user"
	RiskActionBlockRequest     = "block_request"
)

type RiskIdentityMapping struct {
	Id              int64     `json:"id" gorm:"primaryKey"`
	UserId          int       `json:"user_id" gorm:"index:idx_risk_identity_user_provider_version,priority:1;not null"`
	Provider        string    `json:"provider" gorm:"type:varchar(32);not null;uniqueIndex:idx_risk_identity_provider_type_value,priority:1;index:idx_risk_identity_user_provider_version,priority:2"`
	IdentifierType  string    `json:"identifier_type" gorm:"type:varchar(64);not null;uniqueIndex:idx_risk_identity_provider_type_value,priority:2"`
	IdentifierValue string    `json:"identifier_value" gorm:"type:varchar(128);not null;uniqueIndex:idx_risk_identity_provider_type_value,priority:3"`
	SecretVersion   string    `json:"secret_version" gorm:"type:varchar(64);not null;index:idx_risk_identity_user_provider_version,priority:3"`
	CreatedAt       time.Time `json:"created_at"`
	LastUsedAt      time.Time `json:"last_used_at"`
}

type RiskEvent struct {
	Id             int64  `json:"id" gorm:"primaryKey"`
	RequestId      string `json:"request_id" gorm:"type:varchar(64);index:idx_risk_events_request_id"`
	UserId         int    `json:"user_id" gorm:"index:idx_risk_events_user_created,priority:1;not null"`
	TokenId        int    `json:"token_id" gorm:"index"`
	ChannelId      int    `json:"channel_id" gorm:"index"`
	ModelName      string `json:"model_name" gorm:"type:varchar(255)"`
	Provider       string `json:"provider" gorm:"type:varchar(32);index"`
	Source         string `json:"source" gorm:"type:varchar(64);index:idx_risk_events_source_signal_created,priority:1"`
	Signal         string `json:"signal" gorm:"type:varchar(64);index:idx_risk_events_source_signal_created,priority:2"`
	Severity       string `json:"severity" gorm:"type:varchar(32)"`
	Mode           string `json:"mode" gorm:"type:varchar(32)"`
	Action         string `json:"action" gorm:"type:varchar(32)"`
	CategoriesJson string `json:"categories_json" gorm:"type:text"`
	ScoresJson     string `json:"scores_json" gorm:"type:text"`
	// ContentHash is reserved for keyed/salted HMAC fingerprints only.
	// Never store full content, excerpts, or plain unsalted prompt/output hashes here.
	ContentHash  string    `json:"content_hash" gorm:"type:varchar(128)"`
	MetadataJson string    `json:"metadata_json" gorm:"type:text"`
	CreatedAt    time.Time `json:"created_at" gorm:"index:idx_risk_events_user_created,priority:2;index:idx_risk_events_source_signal_created,priority:3"`
}

type RiskUserState struct {
	UserId        int        `json:"user_id" gorm:"primaryKey"`
	State         string     `json:"state" gorm:"type:varchar(32);index;not null;default:clear"`
	Score         int        `json:"score" gorm:"default:0"`
	FrozenUntil   *time.Time `json:"frozen_until" gorm:"index"`
	ReasonCode    string     `json:"reason_code" gorm:"type:varchar(128)"`
	ReasonSummary string     `json:"reason_summary" gorm:"type:text"`
	UpdatedBy     string     `json:"updated_by" gorm:"type:varchar(128)"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type RiskProviderState struct {
	Id            int64      `json:"id" gorm:"primaryKey"`
	UserId        int        `json:"user_id" gorm:"uniqueIndex:idx_risk_provider_state_user_scope,priority:1;not null"`
	Provider      string     `json:"provider" gorm:"type:varchar(32);uniqueIndex:idx_risk_provider_state_user_scope,priority:2;index;not null"`
	Scope         string     `json:"scope" gorm:"type:varchar(32);uniqueIndex:idx_risk_provider_state_user_scope,priority:3;not null"`
	ScopeValue    string     `json:"scope_value" gorm:"type:varchar(64);uniqueIndex:idx_risk_provider_state_user_scope,priority:4;not null"`
	State         string     `json:"state" gorm:"type:varchar(32);index;not null;default:clear"`
	ReasonCode    string     `json:"reason_code" gorm:"type:varchar(128)"`
	ReasonSummary string     `json:"reason_summary" gorm:"type:text"`
	ExpiresAt     *time.Time `json:"expires_at" gorm:"index"`
	UpdatedBy     string     `json:"updated_by" gorm:"type:varchar(128)"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type RiskNotificationClaim struct {
	Id             int64     `json:"id" gorm:"primaryKey"`
	UserId         int       `json:"user_id" gorm:"uniqueIndex:idx_risk_notification_claim_scope,priority:1;index;not null"`
	Provider       string    `json:"provider" gorm:"type:varchar(32);uniqueIndex:idx_risk_notification_claim_scope,priority:2;not null"`
	Kind           string    `json:"kind" gorm:"type:varchar(64);uniqueIndex:idx_risk_notification_claim_scope,priority:3;not null"`
	ClaimedAt      time.Time `json:"claimed_at" gorm:"index;not null"`
	TriggerEventId int64     `json:"trigger_event_id" gorm:"index"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type RiskReviewItem struct {
	Id            int64      `json:"id" gorm:"primaryKey"`
	OpenKey       string     `json:"open_key" gorm:"type:varchar(192);uniqueIndex;not null"`
	UserId        int        `json:"user_id" gorm:"index:idx_risk_review_user_status_updated,priority:1;not null"`
	Provider      string     `json:"provider" gorm:"type:varchar(32);index;not null"`
	Signal        string     `json:"signal" gorm:"type:varchar(64);index;not null"`
	Source        string     `json:"source" gorm:"type:varchar(64);index"`
	Severity      string     `json:"severity" gorm:"type:varchar(32);index"`
	Status        string     `json:"status" gorm:"type:varchar(32);index:idx_risk_review_user_status_updated,priority:2;not null;default:open"`
	EventCount    int        `json:"event_count" gorm:"not null;default:0"`
	FirstEventId  int64      `json:"first_event_id" gorm:"index"`
	LastEventId   int64      `json:"last_event_id" gorm:"index"`
	ReasonCode    string     `json:"reason_code" gorm:"type:varchar(128)"`
	ReasonSummary string     `json:"reason_summary" gorm:"type:text"`
	MetadataJson  string     `json:"metadata_json" gorm:"type:text"`
	FirstEventAt  time.Time  `json:"first_event_at"`
	LastEventAt   time.Time  `json:"last_event_at"`
	EmailSentAt   *time.Time `json:"email_sent_at" gorm:"index"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at" gorm:"index:idx_risk_review_user_status_updated,priority:3"`

	CurrentUserStatus    int                `json:"current_user_status,omitempty" gorm:"-"`
	CurrentUserState     *RiskUserState     `json:"current_user_state,omitempty" gorm:"-"`
	CurrentProviderState *RiskProviderState `json:"current_provider_state,omitempty" gorm:"-"`
}

type RiskReviewEventDetail struct {
	RiskEvent
	TokenName    string `json:"token_name"`
	TokenGroup   string `json:"token_group"`
	ChannelName  string `json:"channel_name"`
	ChannelType  int    `json:"channel_type"`
	ChannelGroup string `json:"channel_group"`
}

type RiskReviewItemDetail struct {
	RiskReviewItem
	Events   []RiskReviewEventDetail `json:"events"`
	Timeline []RiskReviewEventDetail `json:"timeline"`
}

type RiskEventAuditFilter struct {
	UserId          int
	ChannelId       int
	Provider        string
	Source          string
	Signal          string
	PolicyFamily    string
	RequestId       string
	RiskWhitelisted *bool
	Since           *time.Time
	Until           *time.Time
}

type RiskEventAuditItem struct {
	RiskReviewEventDetail
	Username             string `json:"username"`
	CurrentUserStatus    int    `json:"current_user_status"`
	PolicyFamily         string `json:"policy_family"`
	RiskWhitelisted      bool   `json:"risk_whitelisted"`
	UpstreamErrorCode    string `json:"upstream_error_code"`
	UpstreamErrorType    string `json:"upstream_error_type"`
	ReviewItemId         int64  `json:"review_item_id,omitempty"`
	ReviewStatus         string `json:"review_status,omitempty"`
	ProviderAccountAlert bool   `json:"provider_account_alert"`
}

type RiskEventAuditSummary struct {
	Total             int64 `json:"total"`
	CyberPolicyEvents int64 `json:"cyber_policy_events"`
	WhitelistedEvents int64 `json:"whitelisted_events"`
	DistinctUsers     int64 `json:"distinct_users"`
	DistinctChannels  int64 `json:"distinct_channels"`
}

func UpsertRiskIdentityMapping(mapping *RiskIdentityMapping) error {
	if mapping == nil {
		return nil
	}
	now := time.Now()
	var existing RiskIdentityMapping
	err := DB.Where("provider = ? AND identifier_type = ? AND identifier_value = ?",
		mapping.Provider, mapping.IdentifierType, mapping.IdentifierValue).First(&existing).Error
	if err == nil {
		updates := map[string]any{
			"user_id":        mapping.UserId,
			"secret_version": mapping.SecretVersion,
			"last_used_at":   now,
		}
		return DB.Model(&existing).Updates(updates).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	mapping.CreatedAt = now
	mapping.LastUsedAt = now
	return DB.Create(mapping).Error
}

func RecordRiskEvent(event *RiskEvent) error {
	return RecordRiskEventWithDB(DB, event)
}

func RecordRiskEventWithDB(db *gorm.DB, event *RiskEvent) error {
	if event == nil {
		return nil
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now()
	}
	if event.CategoriesJson == "" {
		event.CategoriesJson = "{}"
	}
	if event.ScoresJson == "" {
		event.ScoresJson = "{}"
	}
	if event.MetadataJson == "" {
		event.MetadataJson = "{}"
	}
	return db.Create(event).Error
}

func ListRiskEventAudit(filter RiskEventAuditFilter, startIdx int, pageSize int) ([]RiskEventAuditItem, int64, RiskEventAuditSummary, error) {
	if startIdx < 0 {
		startIdx = 0
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}

	var summary RiskEventAuditSummary
	totalQuery := applyRiskEventAuditFilter(DB.Model(&RiskEvent{}), filter)
	if err := totalQuery.Count(&summary.Total).Error; err != nil {
		return nil, 0, summary, err
	}

	cyberQuery := applyRiskEventAuditFilter(DB.Model(&RiskEvent{}), filter)
	cyberQuery = applyRiskEventMetadataStringFilter(cyberQuery, "policy_family", "cyber_policy")
	if err := cyberQuery.Count(&summary.CyberPolicyEvents).Error; err != nil {
		return nil, 0, summary, err
	}

	whitelistedQuery := applyRiskEventAuditFilter(DB.Model(&RiskEvent{}), filter)
	whitelistedQuery = applyRiskEventMetadataBooleanFilter(whitelistedQuery, "risk_whitelisted", true)
	if err := whitelistedQuery.Count(&summary.WhitelistedEvents).Error; err != nil {
		return nil, 0, summary, err
	}

	usersQuery := applyRiskEventAuditFilter(DB.Model(&RiskEvent{}), filter).Where("user_id > 0")
	if err := usersQuery.Distinct("user_id").Count(&summary.DistinctUsers).Error; err != nil {
		return nil, 0, summary, err
	}

	channelsQuery := applyRiskEventAuditFilter(DB.Model(&RiskEvent{}), filter).Where("channel_id > 0")
	if err := channelsQuery.Distinct("channel_id").Count(&summary.DistinctChannels).Error; err != nil {
		return nil, 0, summary, err
	}

	var events []RiskEvent
	itemsQuery := applyRiskEventAuditFilter(DB.Model(&RiskEvent{}), filter)
	if err := itemsQuery.
		Order("created_at desc, id desc").
		Offset(startIdx).
		Limit(pageSize).
		Find(&events).Error; err != nil {
		return nil, 0, summary, err
	}
	if len(events) == 0 {
		return []RiskEventAuditItem{}, summary.Total, summary, nil
	}

	details, err := riskReviewEventDetailsFromEvents(events)
	if err != nil {
		return nil, 0, summary, err
	}
	items, err := riskEventAuditItemsFromDetails(details)
	if err != nil {
		return nil, 0, summary, err
	}
	return items, summary.Total, summary, nil
}

func applyRiskEventAuditFilter(query *gorm.DB, filter RiskEventAuditFilter) *gorm.DB {
	if filter.UserId > 0 {
		query = query.Where("user_id = ?", filter.UserId)
	}
	if filter.ChannelId > 0 {
		query = query.Where("channel_id = ?", filter.ChannelId)
	}
	if filter.Provider != "" {
		query = query.Where("provider = ?", filter.Provider)
	}
	if filter.Source != "" {
		query = query.Where("source = ?", filter.Source)
	}
	if filter.Signal != "" {
		query = query.Where("signal = ?", filter.Signal)
	}
	if filter.PolicyFamily != "" {
		query = applyRiskEventMetadataStringFilter(query, "policy_family", filter.PolicyFamily)
	}
	if filter.RequestId != "" {
		query = query.Where("request_id = ?", filter.RequestId)
	}
	if filter.RiskWhitelisted != nil {
		query = applyRiskEventMetadataBooleanFilter(query, "risk_whitelisted", *filter.RiskWhitelisted)
	}
	if filter.Since != nil {
		query = query.Where("created_at >= ?", *filter.Since)
	}
	if filter.Until != nil {
		query = query.Where("created_at <= ?", *filter.Until)
	}
	return query
}

func applyRiskEventMetadataStringFilter(query *gorm.DB, key string, value string) *gorm.DB {
	compact := riskEventMetadataLikePattern(key, `"`+value+`"`, false)
	spaced := riskEventMetadataLikePattern(key, `"`+value+`"`, true)
	return query.Where(
		"(COALESCE(metadata_json, '') LIKE ? ESCAPE '!' OR COALESCE(metadata_json, '') LIKE ? ESCAPE '!')",
		compact,
		spaced,
	)
}

func applyRiskEventMetadataBooleanFilter(query *gorm.DB, key string, value bool) *gorm.DB {
	compact := riskEventMetadataLikePattern(key, "true", false)
	spaced := riskEventMetadataLikePattern(key, "true", true)
	clause := "(COALESCE(metadata_json, '') LIKE ? ESCAPE '!' OR COALESCE(metadata_json, '') LIKE ? ESCAPE '!')"
	if value {
		return query.Where(clause, compact, spaced)
	}
	return query.Where("NOT "+clause, compact, spaced)
}

func riskEventMetadataLikePattern(key string, value string, spaced bool) string {
	escapedKey := riskEventLikeEscape(key)
	escapedValue := riskEventLikeEscape(value)
	separator := ":"
	if spaced {
		separator = ": "
	}
	return "%\"" + escapedKey + "\"" + separator + escapedValue + "%"
}

func riskEventLikeEscape(value string) string {
	value = strings.ReplaceAll(value, "!", "!!")
	value = strings.ReplaceAll(value, "%", "!%")
	return strings.ReplaceAll(value, "_", "!_")
}

func riskEventAuditItemsFromDetails(details []RiskReviewEventDetail) ([]RiskEventAuditItem, error) {
	userIDs := make([]int, 0)
	seenUsers := map[int]struct{}{}
	for _, detail := range details {
		if detail.UserId <= 0 {
			continue
		}
		if _, ok := seenUsers[detail.UserId]; ok {
			continue
		}
		seenUsers[detail.UserId] = struct{}{}
		userIDs = append(userIDs, detail.UserId)
	}

	userByID := map[int]User{}
	if len(userIDs) > 0 {
		var users []User
		if err := DB.Unscoped().Select("id", "username", "status").Where("id IN ?", userIDs).Find(&users).Error; err != nil {
			return nil, err
		}
		for _, user := range users {
			userByID[user.Id] = user
		}
	}

	reviewByEventID := map[int64]RiskReviewItem{}
	reviewsByUserID := map[int][]RiskReviewItem{}
	if len(userIDs) > 0 {
		var reviewItems []RiskReviewItem
		if err := DB.
			Where("user_id IN ?", userIDs).
			Order("first_event_at desc, id desc").
			Find(&reviewItems).Error; err != nil {
			return nil, err
		}
		for _, item := range reviewItems {
			reviewsByUserID[item.UserId] = append(reviewsByUserID[item.UserId], item)
			if item.FirstEventId > 0 {
				if _, exists := reviewByEventID[item.FirstEventId]; !exists {
					reviewByEventID[item.FirstEventId] = item
				}
			}
			if item.LastEventId > 0 {
				if _, exists := reviewByEventID[item.LastEventId]; !exists {
					reviewByEventID[item.LastEventId] = item
				}
			}
		}
	}

	items := make([]RiskEventAuditItem, 0, len(details))
	for _, detail := range details {
		item := RiskEventAuditItem{RiskReviewEventDetail: detail}
		if user, ok := userByID[detail.UserId]; ok {
			item.Username = user.Username
			item.CurrentUserStatus = user.Status
		}
		metadata := riskEventAuditMetadata(detail.MetadataJson)
		item.PolicyFamily = riskEventMetadataString(metadata, "policy_family")
		item.RiskWhitelisted = riskEventMetadataBool(metadata, "risk_whitelisted")
		item.UpstreamErrorCode = riskEventMetadataString(metadata, "upstream_error_code")
		item.UpstreamErrorType = riskEventMetadataString(metadata, "upstream_error_type")
		item.ProviderAccountAlert = item.PolicyFamily == "cyber_policy"
		review, linked := reviewByEventID[detail.Id]
		if !linked && riskEventCanEnterReview(detail.RiskEvent) {
			for _, candidate := range reviewsByUserID[detail.UserId] {
				if riskReviewItemContainsEvent(candidate, detail.RiskEvent) {
					review = candidate
					linked = true
					break
				}
			}
		}
		if linked {
			item.ReviewItemId = review.Id
			item.ReviewStatus = review.Status
		}
		items = append(items, item)
	}
	return items, nil
}

func riskEventCanEnterReview(event RiskEvent) bool {
	return event.Action == RiskActionReview || event.Action == RiskActionBlockRequest
}

func riskReviewItemContainsEvent(item RiskReviewItem, event RiskEvent) bool {
	if item.UserId != event.UserId || item.Provider != event.Provider || item.Signal != event.Signal {
		return false
	}
	if item.FirstEventAt.IsZero() || item.LastEventAt.IsZero() || event.CreatedAt.IsZero() {
		return false
	}
	return !event.CreatedAt.Before(item.FirstEventAt) && !event.CreatedAt.After(item.LastEventAt)
}

func riskEventAuditMetadata(metadataJSON string) map[string]any {
	metadata := map[string]any{}
	if strings.TrimSpace(metadataJSON) == "" {
		return metadata
	}
	if err := common.UnmarshalJsonStr(metadataJSON, &metadata); err != nil {
		return map[string]any{}
	}
	return metadata
}

func riskEventMetadataString(metadata map[string]any, key string) string {
	value, ok := metadata[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	default:
		return fmt.Sprintf("%v", typed)
	}
}

func riskEventMetadataBool(metadata map[string]any, key string) bool {
	value, ok := metadata[key]
	if !ok {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(typed))
		return err == nil && parsed
	case float64:
		return typed != 0
	case json.Number:
		parsed, err := typed.Int64()
		return err == nil && parsed != 0
	default:
		return false
	}
}

func CountRiskEventsSince(userID int, provider string, signal string, since time.Time) (int64, error) {
	var count int64
	err := DB.Model(&RiskEvent{}).
		Where("user_id = ? AND provider = ? AND signal = ? AND created_at >= ?", userID, provider, signal, since).
		Where("action NOT IN ?", []string{RiskActionLog, RiskActionNone}).
		Count(&count).Error
	return count, err
}

// CountRiskEventsSinceForPolicyFamily counts actionable events whose metadata
// carries the given policy_family. Image rejections are tallied separately
// from text policy violations so a strict image safety filter cannot push a
// user into text-tier review or provider restriction.
func CountRiskEventsSinceForPolicyFamily(userID int, provider string, signal string, since time.Time, family string) (int64, error) {
	var count int64
	query := DB.Model(&RiskEvent{}).
		Where("user_id = ? AND provider = ? AND signal = ? AND created_at >= ?", userID, provider, signal, since).
		Where("action NOT IN ?", []string{RiskActionLog, RiskActionNone})
	query = applyRiskEventMetadataStringFilter(query, "policy_family", family)
	err := query.Count(&count).Error
	return count, err
}

// CountRiskEventsSinceExcludingPolicyFamily is the complement of
// CountRiskEventsSinceForPolicyFamily.
func CountRiskEventsSinceExcludingPolicyFamily(userID int, provider string, signal string, since time.Time, family string) (int64, error) {
	var count int64
	compact := riskEventMetadataLikePattern("policy_family", `"`+family+`"`, false)
	spaced := riskEventMetadataLikePattern("policy_family", `"`+family+`"`, true)
	err := DB.Model(&RiskEvent{}).
		Where("user_id = ? AND provider = ? AND signal = ? AND created_at >= ?", userID, provider, signal, since).
		Where("action NOT IN ?", []string{RiskActionLog, RiskActionNone}).
		Where(
			"NOT (COALESCE(metadata_json, '') LIKE ? ESCAPE '!' OR COALESCE(metadata_json, '') LIKE ? ESCAPE '!')",
			compact,
			spaced,
		).
		Count(&count).Error
	return count, err
}

func ClaimRiskCyberWarningEvent(event *RiskEvent, warningEvent *RiskEvent, since time.Time) (bool, error) {
	if event == nil || warningEvent == nil || event.UserId <= 0 || event.Provider == "" {
		return false, nil
	}
	claimAt := warningEvent.CreatedAt
	if claimAt.IsZero() {
		claimAt = event.CreatedAt
	}
	if claimAt.IsZero() {
		claimAt = time.Now()
	}
	warningEvent.CreatedAt = claimAt

	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		claimed := false
		warningAttempt := *warningEvent
		warningAttempt.Id = 0
		err := DB.Transaction(func(tx *gorm.DB) error {
			var user User
			if err := tx.
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("id", "status").
				Where("id = ?", event.UserId).
				First(&user).Error; err != nil {
				return err
			}
			if user.Status != common.UserStatusEnabled {
				return nil
			}

			now := time.Now()
			claim := &RiskNotificationClaim{
				UserId:         event.UserId,
				Provider:       event.Provider,
				Kind:           RiskNotificationKindCyberFirstWarning,
				ClaimedAt:      claimAt,
				TriggerEventId: event.Id,
				CreatedAt:      now,
				UpdatedAt:      now,
			}
			createResult := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(claim)
			if createResult.Error != nil {
				return createResult.Error
			}
			if createResult.RowsAffected == 0 {
				var existing RiskNotificationClaim
				if err := tx.
					Clauses(clause.Locking{Strength: "UPDATE"}).
					Where(
						"user_id = ? AND provider = ? AND kind = ?",
						event.UserId,
						event.Provider,
						RiskNotificationKindCyberFirstWarning,
					).
					First(&existing).Error; err != nil {
					return err
				}
				if !existing.ClaimedAt.Before(since) {
					return nil
				}
				updateResult := tx.Model(&RiskNotificationClaim{}).
					Where("id = ? AND claimed_at < ?", existing.Id, since).
					Updates(map[string]any{
						"claimed_at":       claimAt,
						"trigger_event_id": event.Id,
						"updated_at":       now,
					})
				if updateResult.Error != nil {
					return updateResult.Error
				}
				if updateResult.RowsAffected == 0 {
					return nil
				}
			}
			if err := RecordRiskEventWithDB(tx, &warningAttempt); err != nil {
				return err
			}
			claimed = true
			return nil
		})
		if err == nil {
			if claimed {
				*warningEvent = warningAttempt
			}
			return claimed, nil
		}
		if !isRiskSQLiteBusyError(err) {
			return false, err
		}
		lastErr = err
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
	return false, lastErr
}

func isRiskSQLiteBusyError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "sqlite_busy") ||
		strings.Contains(message, "database is locked") ||
		strings.Contains(message, "database table is locked")
}

func CountModerationActionEligibleEventsSince(userID int, provider string, minTopScore float64, since time.Time) (int64, error) {
	var events []RiskEvent
	err := DB.
		Where("user_id = ? AND provider = ? AND signal = ? AND created_at >= ?", userID, provider, RiskSignalModerationFlagged, since).
		Find(&events).Error
	if err != nil {
		return 0, err
	}
	var count int64
	for _, event := range events {
		if event.Action == RiskActionLog || event.Action == RiskActionNone {
			continue
		}
		if RiskEventModerationActionScore(event) >= minTopScore {
			count++
		}
	}
	return count, nil
}

// RiskEventModerationActionScore returns the highest score among the
// action-eligible categories recorded on the event. Events written before
// category gating existed carry no action_score and fall back to top_score.
func RiskEventModerationActionScore(event RiskEvent) float64 {
	var metadata map[string]any
	if err := common.UnmarshalJsonStr(event.MetadataJson, &metadata); err == nil {
		if _, present := metadata["action_score"]; present {
			if score, ok := riskFloatValue(metadata["action_score"]); ok {
				return score
			}
		}
	}
	return RiskEventModerationTopScore(event)
}

func RiskEventModerationTopScore(event RiskEvent) float64 {
	var metadata map[string]any
	if err := common.UnmarshalJsonStr(event.MetadataJson, &metadata); err == nil {
		if score, ok := riskFloatValue(metadata["top_score"]); ok {
			return score
		}
	}
	var scores map[string]any
	if err := common.UnmarshalJsonStr(event.ScoresJson, &scores); err != nil {
		return 0
	}
	topScore := 0.0
	for _, value := range scores {
		score, ok := riskFloatValue(value)
		if ok && score > topScore {
			topScore = score
		}
	}
	return topScore
}

func riskFloatValue(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func UpsertRiskProviderState(state *RiskProviderState) error {
	return UpsertRiskProviderStateWithDB(DB, state)
}

func UpsertRiskProviderStateWithDB(db *gorm.DB, state *RiskProviderState) error {
	if state == nil {
		return nil
	}
	if state.Scope == "" {
		state.Scope = RiskProviderScopeProvider
	}
	if state.ScopeValue == "" {
		state.ScopeValue = state.Provider
	}
	if state.State == "" {
		state.State = RiskStateClear
	}
	now := time.Now()
	var existing RiskProviderState
	err := db.Where("user_id = ? AND provider = ? AND scope = ? AND scope_value = ?",
		state.UserId, state.Provider, state.Scope, state.ScopeValue).First(&existing).Error
	if err == nil {
		updates := map[string]any{
			"state":          state.State,
			"reason_code":    state.ReasonCode,
			"reason_summary": state.ReasonSummary,
			"expires_at":     state.ExpiresAt,
			"updated_by":     state.UpdatedBy,
			"updated_at":     now,
		}
		return db.Model(&existing).Updates(updates).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	state.CreatedAt = now
	state.UpdatedAt = now
	return db.Create(state).Error
}

func GetRiskProviderState(userID int, provider string, scope string, scopeValue string) (*RiskProviderState, error) {
	if scope == "" {
		scope = RiskProviderScopeProvider
	}
	if scopeValue == "" {
		scopeValue = provider
	}
	var state RiskProviderState
	err := DB.Where("user_id = ? AND provider = ? AND scope = ? AND scope_value = ?",
		userID, provider, scope, scopeValue).First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &state, nil
}

func IsRiskProviderStateActive(state *RiskProviderState) bool {
	if state == nil {
		return false
	}
	if state.ExpiresAt != nil && time.Now().After(*state.ExpiresAt) {
		return false
	}
	return state.State == RiskStateRestricted
}

func ClearUserRiskProviderRestrictions(userID int, reasonSummary string, updatedBy string) (int64, error) {
	return ClearUserRiskProviderRestrictionsWithDB(DB, userID, reasonSummary, updatedBy)
}

func ClearUserRiskProviderRestrictionsWithDB(db *gorm.DB, userID int, reasonSummary string, updatedBy string) (int64, error) {
	if userID <= 0 {
		return 0, nil
	}
	if db == nil {
		db = DB
	}
	if !db.Migrator().HasTable(&RiskProviderState{}) {
		return 0, nil
	}
	if updatedBy == "" {
		updatedBy = "admin:unknown"
	}
	now := time.Now()
	result := db.Model(&RiskProviderState{}).
		Where("user_id = ? AND state <> ?", userID, RiskStateClear).
		Updates(map[string]any{
			"state":          RiskStateClear,
			"reason_code":    RiskSignalManualUnrestrict,
			"reason_summary": reasonSummary,
			"expires_at":     nil,
			"updated_by":     updatedBy,
			"updated_at":     now,
		})
	return result.RowsAffected, result.Error
}

func UpsertRiskUserState(state *RiskUserState) error {
	return UpsertRiskUserStateWithDB(DB, state)
}

func UpsertRiskUserStateWithDB(db *gorm.DB, state *RiskUserState) error {
	if state == nil || state.UserId <= 0 {
		return nil
	}
	if state.State == "" {
		state.State = RiskStateClear
	}
	state.UpdatedAt = time.Now()
	var existing RiskUserState
	err := db.Where("user_id = ?", state.UserId).First(&existing).Error
	if err == nil {
		updates := map[string]any{
			"state":          state.State,
			"score":          state.Score,
			"frozen_until":   state.FrozenUntil,
			"reason_code":    state.ReasonCode,
			"reason_summary": state.ReasonSummary,
			"updated_by":     state.UpdatedBy,
			"updated_at":     state.UpdatedAt,
		}
		return db.Model(&existing).Updates(updates).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return db.Create(state).Error
}

func GetRiskUserState(userID int) (*RiskUserState, error) {
	var state RiskUserState
	err := DB.Where("user_id = ?", userID).First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &state, nil
}

func ListDueTemporaryDisabledRiskUserStates(now time.Time, limit int) ([]RiskUserState, error) {
	if now.IsZero() {
		now = time.Now()
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var states []RiskUserState
	err := DB.Where("state = ? AND reason_code IN ? AND frozen_until IS NOT NULL AND frozen_until <= ?",
		RiskStateFrozen, RiskTemporaryDisableReasonCodes(), now).
		Order("frozen_until asc, user_id asc").
		Limit(limit).
		Find(&states).Error
	return states, err
}

func ClearTemporaryRiskUserDisableStateWithDB(db *gorm.DB, userID int, reasonSummary string, updatedBy string) error {
	if userID <= 0 {
		return nil
	}
	if db == nil {
		db = DB
	}
	if updatedBy == "" {
		updatedBy = "risk-control:auto"
	}
	now := time.Now()
	return db.Model(&RiskUserState{}).
		Where("user_id = ? AND reason_code IN ?", userID, RiskTemporaryDisableReasonCodes()).
		Updates(map[string]any{
			"state":          RiskStateClear,
			"frozen_until":   nil,
			"reason_code":    RiskSignalManualTempRestoreUser,
			"reason_summary": reasonSummary,
			"updated_by":     updatedBy,
			"updated_at":     now,
		}).Error
}

func RiskTemporaryDisableReasonCodes() []string {
	return []string{RiskSignalManualTempDisableUser, RiskSignalAutoTempDisableUser}
}

func IsRiskTemporaryDisableReasonCode(reasonCode string) bool {
	for _, candidate := range RiskTemporaryDisableReasonCodes() {
		if reasonCode == candidate {
			return true
		}
	}
	return false
}

func ResolveTemporaryDisabledReviewItemsWithDB(db *gorm.DB, userID int) error {
	if userID <= 0 {
		return nil
	}
	if db == nil {
		db = DB
	}
	return db.Model(&RiskReviewItem{}).
		Where("user_id = ? AND status = ?", userID, RiskReviewStatusTempDisabled).
		Updates(map[string]any{
			"status":     RiskReviewStatusResolved,
			"updated_at": time.Now(),
		}).Error
}

func RiskReviewOpenKey(userID int, provider string, signal string) string {
	return fmt.Sprintf("open:%d:%s:%s", userID, provider, signal)
}

func UpsertRiskReviewItemFromEvent(event *RiskEvent, reasonSummary string) error {
	_, _, err := UpsertRiskReviewItemFromEventWithResult(event, reasonSummary)
	return err
}

func UpsertRiskReviewItemFromEventWithResult(event *RiskEvent, reasonSummary string) (*RiskReviewItem, bool, error) {
	var result *RiskReviewItem
	created := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		result, created, err = UpsertRiskReviewItemFromEventWithDB(tx, event, reasonSummary)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return result, created, nil
}

func UpsertRiskReviewItemFromEventWithDB(db *gorm.DB, event *RiskEvent, reasonSummary string) (*RiskReviewItem, bool, error) {
	if event == nil {
		return nil, false, nil
	}
	if event.UserId <= 0 || event.Provider == "" || event.Signal == "" {
		return nil, false, nil
	}
	if db == nil {
		db = DB
	}
	now := time.Now()
	eventAt := event.CreatedAt
	if eventAt.IsZero() {
		eventAt = now
	}
	openKey := RiskReviewOpenKey(event.UserId, event.Provider, event.Signal)

	var result RiskReviewItem
	created := false

	var existing RiskReviewItem
	err := db.Where("open_key = ?", openKey).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		item := &RiskReviewItem{
			OpenKey:       openKey,
			UserId:        event.UserId,
			Provider:      event.Provider,
			Signal:        event.Signal,
			Source:        event.Source,
			Severity:      event.Severity,
			Status:        RiskReviewStatusOpen,
			EventCount:    1,
			FirstEventId:  event.Id,
			LastEventId:   event.Id,
			ReasonCode:    event.Signal,
			ReasonSummary: reasonSummary,
			MetadataJson:  riskReviewItemMetadataFromEvent(event),
			FirstEventAt:  eventAt,
			LastEventAt:   eventAt,
			EmailSentAt:   &now,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		createResult := db.Clauses(clause.OnConflict{DoNothing: true}).Create(item)
		if createResult.Error != nil {
			return nil, false, createResult.Error
		}
		if createResult.RowsAffected > 0 {
			result = *item
			created = true
			return &result, created, nil
		}
		err = db.Where("open_key = ?", openKey).First(&existing).Error
	}
	if err != nil {
		return nil, false, err
	}
	if event.Id > 0 && existing.LastEventId == event.Id {
		result = existing
		return &result, false, nil
	}
	updates := map[string]any{
		"source":         event.Source,
		"severity":       event.Severity,
		"last_event_id":  event.Id,
		"last_event_at":  eventAt,
		"metadata_json":  riskReviewItemMetadataFromEvent(event),
		"reason_code":    event.Signal,
		"reason_summary": reasonSummary,
		"updated_at":     now,
		"event_count":    gorm.Expr("event_count + ?", 1),
	}
	if err := db.Model(&RiskReviewItem{}).Where("open_key = ?", openKey).Updates(updates).Error; err != nil {
		return nil, false, err
	}
	if err := db.Where("open_key = ?", openKey).First(&result).Error; err != nil {
		return nil, false, err
	}
	return &result, created, nil
}

func riskReviewItemMetadataFromEvent(event *RiskEvent) string {
	if event == nil {
		return "{}"
	}
	metadata := map[string]any{}
	var eventMetadata map[string]any
	if err := common.UnmarshalJsonStr(event.MetadataJson, &eventMetadata); err == nil {
		for _, key := range []string{
			"top_category",
			"top_score",
			"input_count",
			"flagged_count",
			"target",
			"moderation_model",
		} {
			if value, ok := eventMetadata[key]; ok {
				metadata[key] = value
			}
		}
	}
	if categories := riskReviewEnabledCategories(event.CategoriesJson); len(categories) > 0 {
		metadata["categories"] = categories
	}
	if len(metadata) == 0 {
		return "{}"
	}
	return common.MapToJsonStr(metadata)
}

func riskReviewEnabledCategories(raw string) []string {
	var categories map[string]any
	if err := common.UnmarshalJsonStr(raw, &categories); err != nil {
		return nil
	}
	keys := make([]string, 0, len(categories))
	for category, enabled := range categories {
		if !riskReviewCategoryEnabled(enabled) {
			continue
		}
		keys = append(keys, category)
	}
	sort.Strings(keys)
	return keys
}

func riskReviewCategoryEnabled(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1"
	case float64:
		return v != 0
	case int:
		return v != 0
	default:
		return false
	}
}

type RiskReviewItemFilter struct {
	UserId   int
	Provider string
	Signal   string
	Status   string
}

func ListRiskReviewItems(filter RiskReviewItemFilter, startIdx int, pageSize int) ([]RiskReviewItem, int64, error) {
	query := DB.Model(&RiskReviewItem{})
	query = applyRiskReviewItemFilter(query, filter)

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var items []RiskReviewItem
	if err := query.Order("updated_at desc, id desc").Offset(startIdx).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	enrichRiskReviewItemsMetadataFromLastEvent(items)
	if err := enrichRiskReviewItemsCurrentUserContext(items); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func enrichRiskReviewItemsMetadataFromLastEvent(items []RiskReviewItem) {
	eventIDs := make([]int64, 0)
	seen := map[int64]struct{}{}
	for _, item := range items {
		metadata := strings.TrimSpace(item.MetadataJson)
		if item.LastEventId <= 0 || (metadata != "" && metadata != "{}") {
			continue
		}
		if _, ok := seen[item.LastEventId]; ok {
			continue
		}
		seen[item.LastEventId] = struct{}{}
		eventIDs = append(eventIDs, item.LastEventId)
	}
	if len(eventIDs) == 0 {
		return
	}
	var events []RiskEvent
	if err := DB.Where("id IN ?", eventIDs).Find(&events).Error; err != nil {
		return
	}
	eventByID := make(map[int64]RiskEvent, len(events))
	for _, event := range events {
		eventByID[event.Id] = event
	}
	for i := range items {
		event, ok := eventByID[items[i].LastEventId]
		if !ok {
			continue
		}
		if metadata := riskReviewItemMetadataFromEvent(&event); metadata != "{}" {
			items[i].MetadataJson = metadata
		}
	}
}

func GetRiskReviewItemById(id int64) (*RiskReviewItem, error) {
	var item RiskReviewItem
	err := DB.Where("id = ?", id).First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func GetRiskReviewItemDetailById(id int64, eventLimit int) (*RiskReviewItemDetail, error) {
	item, err := GetRiskReviewItemById(id)
	if err != nil || item == nil {
		return nil, err
	}
	events, err := ListRiskReviewEventDetailsForItem(item, eventLimit)
	if err != nil {
		return nil, err
	}
	timeline, err := ListRiskReviewAccountTimelineEventDetailsForItem(item, eventLimit)
	if err != nil {
		return nil, err
	}
	enrichedItems := []RiskReviewItem{*item}
	if err := enrichRiskReviewItemsCurrentUserContext(enrichedItems); err != nil {
		return nil, err
	}
	return &RiskReviewItemDetail{
		RiskReviewItem: enrichedItems[0],
		Events:         events,
		Timeline:       timeline,
	}, nil
}

func enrichRiskReviewItemsCurrentUserContext(items []RiskReviewItem) error {
	if len(items) == 0 {
		return nil
	}
	userIDs := make([]int, 0, len(items))
	seen := map[int]struct{}{}
	for _, item := range items {
		if item.UserId <= 0 {
			continue
		}
		if _, ok := seen[item.UserId]; ok {
			continue
		}
		seen[item.UserId] = struct{}{}
		userIDs = append(userIDs, item.UserId)
	}
	if len(userIDs) == 0 {
		return nil
	}

	var states []RiskUserState
	if err := DB.Where("user_id IN ?", userIDs).Find(&states).Error; err != nil {
		return err
	}
	stateByUserID := make(map[int]RiskUserState, len(states))
	for _, state := range states {
		stateByUserID[state.UserId] = state
	}

	var users []User
	if err := DB.Unscoped().Select("id", "status").Where("id IN ?", userIDs).Find(&users).Error; err != nil {
		return err
	}
	statusByUserID := make(map[int]int, len(users))
	for _, user := range users {
		statusByUserID[user.Id] = user.Status
	}

	providerStateByKey := map[string]RiskProviderState{}
	if DB.Migrator().HasTable(&RiskProviderState{}) {
		var providerStates []RiskProviderState
		if err := DB.Where("user_id IN ? AND scope = ?", userIDs, RiskProviderScopeProvider).Find(&providerStates).Error; err != nil {
			return err
		}
		for _, providerState := range providerStates {
			key := fmt.Sprintf("%d:%s", providerState.UserId, providerState.Provider)
			providerStateByKey[key] = providerState
		}
	}

	for i := range items {
		items[i].CurrentUserStatus = statusByUserID[items[i].UserId]
		if state, ok := stateByUserID[items[i].UserId]; ok {
			currentState := state
			items[i].CurrentUserState = &currentState
		}
		if providerState, ok := providerStateByKey[fmt.Sprintf("%d:%s", items[i].UserId, items[i].Provider)]; ok {
			currentProviderState := providerState
			items[i].CurrentProviderState = &currentProviderState
		}
	}
	return nil
}

func ListRiskReviewEventDetailsForItem(item *RiskReviewItem, limit int) ([]RiskReviewEventDetail, error) {
	if item == nil || item.UserId <= 0 || item.Provider == "" || item.Signal == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}

	query := DB.Where("user_id = ? AND provider = ? AND signal = ?", item.UserId, item.Provider, item.Signal)
	if !item.FirstEventAt.IsZero() && !item.LastEventAt.IsZero() {
		query = query.Where("created_at >= ? AND created_at <= ?", item.FirstEventAt.Add(-24*time.Hour), item.LastEventAt.Add(time.Second))
	}

	var events []RiskEvent
	if err := query.Order("created_at desc, id desc").Limit(limit).Find(&events).Error; err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return []RiskReviewEventDetail{}, nil
	}

	return riskReviewEventDetailsFromEvents(events)
}

func ListRiskReviewAccountTimelineEventDetailsForItem(item *RiskReviewItem, limit int) ([]RiskReviewEventDetail, error) {
	if item == nil || item.UserId <= 0 || item.Provider == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 50
	}

	query := DB.Where(
		"user_id = ? AND provider = ? AND signal IN ?",
		item.UserId,
		item.Provider,
		riskReviewAccountTimelineSignals(item.Signal),
	)
	if !item.FirstEventAt.IsZero() {
		query = query.Where("created_at >= ?", item.FirstEventAt.Add(-24*time.Hour))
	}

	var events []RiskEvent
	if err := query.Order("created_at desc, id desc").Limit(limit).Find(&events).Error; err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return []RiskReviewEventDetail{}, nil
	}

	return riskReviewEventDetailsFromEvents(events)
}

func riskReviewAccountTimelineSignals(baseSignal string) []string {
	signals := []string{
		baseSignal,
		RiskSignalManualDismiss,
		RiskSignalManualWarn,
		RiskSignalManualRestrict,
		RiskSignalManualUnrestrict,
		RiskSignalManualFreeze,
		RiskSignalManualUnfreeze,
		RiskSignalManualDisableUser,
		RiskSignalManualTempDisableUser,
		RiskSignalManualTempRestoreUser,
		RiskSignalManualEnableUser,
		RiskSignalAutoDisableUser,
		RiskSignalAutoTempDisableUser,
	}
	seen := map[string]struct{}{}
	unique := make([]string, 0, len(signals))
	for _, signal := range signals {
		signal = strings.TrimSpace(signal)
		if signal == "" {
			continue
		}
		if _, ok := seen[signal]; ok {
			continue
		}
		seen[signal] = struct{}{}
		unique = append(unique, signal)
	}
	return unique
}

func riskReviewEventDetailsFromEvents(events []RiskEvent) ([]RiskReviewEventDetail, error) {
	tokenIDs := make([]int, 0)
	channelIDs := make([]int, 0)
	seenTokens := map[int]bool{}
	seenChannels := map[int]bool{}
	for _, event := range events {
		if event.TokenId > 0 && !seenTokens[event.TokenId] {
			seenTokens[event.TokenId] = true
			tokenIDs = append(tokenIDs, event.TokenId)
		}
		if event.ChannelId > 0 && !seenChannels[event.ChannelId] {
			seenChannels[event.ChannelId] = true
			channelIDs = append(channelIDs, event.ChannelId)
		}
	}

	tokenByID := map[int]Token{}
	if len(tokenIDs) > 0 {
		var tokens []Token
		if err := DB.Unscoped().Where("id IN ?", tokenIDs).Find(&tokens).Error; err != nil {
			return nil, err
		}
		for _, token := range tokens {
			tokenByID[token.Id] = token
		}
	}

	channelByID := map[int]Channel{}
	if len(channelIDs) > 0 {
		var channels []Channel
		if err := DB.Where("id IN ?", channelIDs).Find(&channels).Error; err != nil {
			return nil, err
		}
		for _, channel := range channels {
			channelByID[channel.Id] = channel
		}
	}

	details := make([]RiskReviewEventDetail, 0, len(events))
	for _, event := range events {
		detail := RiskReviewEventDetail{RiskEvent: event}
		if token, ok := tokenByID[event.TokenId]; ok {
			detail.TokenName = token.Name
			detail.TokenGroup = token.Group
		}
		if channel, ok := channelByID[event.ChannelId]; ok {
			detail.ChannelName = channel.Name
			detail.ChannelType = channel.Type
			detail.ChannelGroup = channel.Group
		}
		details = append(details, detail)
	}
	return details, nil
}

func applyRiskReviewItemFilter(query *gorm.DB, filter RiskReviewItemFilter) *gorm.DB {
	if filter.UserId > 0 {
		query = query.Where("user_id = ?", filter.UserId)
	}
	if filter.Provider != "" {
		query = query.Where("provider = ?", filter.Provider)
	}
	if filter.Signal != "" {
		query = query.Where("signal = ?", filter.Signal)
	}
	if filter.Status != "" {
		query = query.Where("status = ?", filter.Status)
	}
	return query
}
