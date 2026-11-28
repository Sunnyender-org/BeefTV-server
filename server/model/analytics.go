package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AnalyticsEventPageView               = "page_view"
	AnalyticsEventClick                  = "click"
	AnalyticsEventActionFailure          = "action_failure"
	AnalyticsEventEntryView              = "entry_view"
	AnalyticsEventEntryClick             = "entry_click"
	AnalyticsEventExperienceView         = "experience_view"
	AnalyticsEventExperienceStart        = "experience_start"
	AnalyticsEventExperienceSuccess      = "experience_success"
	AnalyticsEventExperienceFailure      = "experience_failure"
	AnalyticsEventExperienceCancelled    = "experience_cancelled"
	AnalyticsEventAgentFetch             = "agent_fetch"
	AnalyticsEventRegister               = "register"
	AnalyticsEventFirstSuccessfulRequest = "first_successful_request"
	AnalyticsEventTopUp                  = "topup"
	AnalyticsEventSubscription           = "subscribe"
	AnalyticsEventAPIKeyCreated          = "api_key_created"
	AnalyticsEventCheckoutCreated        = "checkout_created"
	AnalyticsEventModelSuccess           = "model_success"

	BusinessCostDirectionExpense = "expense"
	BusinessCostDirectionIncome  = "income"

	BusinessCostStatusPending    = "pending"
	BusinessCostStatusConfirmed  = "confirmed"
	BusinessCostStatusReimbursed = "reimbursed"
	BusinessCostStatusSettled    = "settled"

	analyticsIdentityMaxBytes   = 128
	analyticsShortTextMaxRunes  = 128
	analyticsEventTypeMaxRunes  = 32
	analyticsPathMaxRunes       = 512
	analyticsMarketMaxRunes     = 16
	analyticsEntryHostMaxRunes  = 255
	analyticsMetadataMaxBytes   = 8192
	analyticsIdentityHashPrefix = "sha256:v1:"
)

type AnalyticsEvent struct {
	Id         int    `json:"id"`
	EventID    string `json:"event_id" gorm:"type:varchar(128);uniqueIndex;not null"`
	EventType  string `json:"event_type" gorm:"type:varchar(32);index;not null"`
	EventKey   string `json:"event_key" gorm:"type:varchar(128);index"`
	EventLabel string `json:"event_label" gorm:"type:varchar(128)"`
	VisitorID  string `json:"visitor_id" gorm:"type:varchar(128);index"`
	SessionID  string `json:"session_id" gorm:"type:varchar(128);index"`
	UserID     int    `json:"user_id" gorm:"index"`
	Source     string `json:"source" gorm:"type:varchar(128);index"`
	Medium     string `json:"medium" gorm:"type:varchar(128);index"`
	Campaign   string `json:"campaign" gorm:"type:varchar(128);index"`
	AdID       string `json:"ad_id" gorm:"type:varchar(128);index"`
	// Market and EntryHost are resolved server-side from the request site so the
	// shared event table can be filtered per site without parsing metadata_text.
	Market       string  `json:"market" gorm:"type:varchar(16);index"`
	EntryHost    string  `json:"entry_host" gorm:"type:varchar(255);index"`
	Path         string  `json:"path" gorm:"type:varchar(512)"`
	Referrer     string  `json:"referrer" gorm:"type:varchar(512)"`
	OrderType    string  `json:"order_type" gorm:"type:varchar(32);index"`
	OrderID      string  `json:"order_id" gorm:"type:varchar(128);index"`
	AmountCNY    float64 `json:"amount_cny"`
	AmountUSD    float64 `json:"amount_usd"`
	Quota        int64   `json:"quota"`
	MetadataText string  `json:"metadata_text" gorm:"type:text"`
	CreatedAt    int64   `json:"created_at" gorm:"bigint;index"`
	OccurredAtMS int64   `json:"occurred_at_ms" gorm:"bigint"`
	Sequence     int64   `json:"sequence" gorm:"bigint"`
}

type AnalyticsUserAttribution struct {
	Id                int    `json:"id"`
	UserID            int    `json:"user_id" gorm:"uniqueIndex;not null"`
	VisitorID         string `json:"visitor_id" gorm:"type:varchar(128);index"`
	SessionID         string `json:"session_id" gorm:"type:varchar(128);index"`
	FirstSource       string `json:"first_source" gorm:"type:varchar(128);index"`
	FirstMedium       string `json:"first_medium" gorm:"type:varchar(128);index"`
	FirstCampaign     string `json:"first_campaign" gorm:"type:varchar(128);index"`
	FirstAdID         string `json:"first_ad_id" gorm:"type:varchar(128);index"`
	FirstAnswerSlug   string `json:"first_answer_slug" gorm:"type:varchar(128);index"`
	LastSource        string `json:"last_source" gorm:"type:varchar(128);index"`
	LastMedium        string `json:"last_medium" gorm:"type:varchar(128);index"`
	LastCampaign      string `json:"last_campaign" gorm:"type:varchar(128);index"`
	LastAdID          string `json:"last_ad_id" gorm:"type:varchar(128);index"`
	LastAnswerSlug    string `json:"last_answer_slug" gorm:"type:varchar(128);index"`
	RegisteredAt      int64  `json:"registered_at" gorm:"bigint;index"`
	FirstSuccessfulAt int64  `json:"first_successful_at" gorm:"bigint;index"`
	LastEventAt       int64  `json:"last_event_at" gorm:"bigint;index"`
	SignupMarket      string `json:"signup_market" gorm:"type:varchar(16);index"`
	SignupLocale      string `json:"signup_locale" gorm:"type:varchar(16);index"`
	SignupEntryHost   string `json:"signup_entry_host" gorm:"type:varchar(255);index"`
}

var analyticsFirstSuccessSeen sync.Map

type BusinessCostEntry struct {
	Id             int     `json:"id"`
	Date           string  `json:"date" gorm:"type:varchar(10);index;not null"`
	Category       string  `json:"category" gorm:"type:varchar(64);index"`
	Source         string  `json:"source" gorm:"type:varchar(128);index"`
	AmountCNY      float64 `json:"amount_cny"`
	Direction      string  `json:"direction" gorm:"type:varchar(16);index"`
	Currency       string  `json:"currency" gorm:"type:varchar(16);index"`
	Status         string  `json:"status" gorm:"type:varchar(32);index"`
	Remark         string  `json:"remark" gorm:"type:text"`
	ExternalLink   string  `json:"external_link" gorm:"type:varchar(512)"`
	ExternalID     string  `json:"external_id" gorm:"type:varchar(128);index"`
	ExternalSource string  `json:"external_source" gorm:"type:varchar(64);index"`
	CreatedAt      int64   `json:"created_at" gorm:"bigint;index"`
	UpdatedAt      int64   `json:"updated_at" gorm:"bigint;index"`
}

type AnalyticsRequestContext struct {
	VisitorID string
	SessionID string
	// UserID is resolved from the server-side session only. Public event
	// payloads cannot choose it.
	UserID     int
	Source     string
	Medium     string
	Campaign   string
	AdID       string
	Path       string
	Referrer   string
	UserAgent  string
	IP         string
	AnswerSlug string
	Market     string
	Locale     string
	EntryHost  string
}

func NormalizeAnalyticsSource(source string) string {
	source = strings.TrimSpace(source)
	if source == "" {
		return "direct"
	}
	return source
}

func IsPublicAnalyticsEventType(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case AnalyticsEventActionFailure,
		AnalyticsEventPageView,
		AnalyticsEventClick,
		AnalyticsEventEntryView,
		AnalyticsEventEntryClick,
		AnalyticsEventExperienceView,
		AnalyticsEventExperienceStart,
		AnalyticsEventExperienceSuccess,
		AnalyticsEventExperienceFailure,
		AnalyticsEventExperienceCancelled:
		return true
	default:
		return false
	}
}

func RecordAnalyticsEvent(event *AnalyticsEvent) error {
	return recordAnalyticsEvent(DB, event)
}

func RecordAnalyticsEvents(events []*AnalyticsEvent) error {
	prepared := make([]*AnalyticsEvent, len(events))
	for index, event := range events {
		if event == nil {
			return errors.New("analytics event is nil")
		}
		clone := *event
		if err := normalizeAnalyticsEvent(&clone); err != nil {
			return err
		}
		prepared[index] = &clone
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		for _, event := range prepared {
			if err := insertAnalyticsEvent(tx, event); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for index := range events {
		*events[index] = *prepared[index]
	}
	return nil
}

func recordAnalyticsEvent(db *gorm.DB, event *AnalyticsEvent) error {
	if event == nil {
		return errors.New("analytics event is nil")
	}
	if err := normalizeAnalyticsEvent(event); err != nil {
		return err
	}
	return insertAnalyticsEvent(db, event)
}

func normalizeAnalyticsEvent(event *AnalyticsEvent) error {
	event.EventType = strings.TrimSpace(event.EventType)
	if event.EventType == "" {
		return errors.New("event_type is required")
	}
	if utf8.RuneCountInString(event.EventType) > analyticsEventTypeMaxRunes {
		return errors.New("event_type is too long")
	}
	if event.EventID == "" {
		event.EventID = common.GetUUID()
	}
	event.EventID = canonicalAnalyticsIdentity(event.EventID, analyticsIdentityMaxBytes)
	event.EventKey = truncateAnalyticsRunes(strings.TrimSpace(event.EventKey), analyticsShortTextMaxRunes)
	event.EventLabel = truncateAnalyticsRunes(strings.TrimSpace(event.EventLabel), analyticsShortTextMaxRunes)
	event.VisitorID = canonicalAnalyticsIdentity(event.VisitorID, analyticsIdentityMaxBytes)
	event.SessionID = canonicalAnalyticsIdentity(event.SessionID, analyticsIdentityMaxBytes)
	event.Source = truncateAnalyticsRunes(NormalizeAnalyticsSource(event.Source), analyticsShortTextMaxRunes)
	event.Medium = truncateAnalyticsRunes(strings.TrimSpace(event.Medium), analyticsShortTextMaxRunes)
	event.Campaign = truncateAnalyticsRunes(strings.TrimSpace(event.Campaign), analyticsShortTextMaxRunes)
	event.AdID = canonicalAnalyticsIdentity(event.AdID, analyticsIdentityMaxBytes)
	event.Market = truncateAnalyticsRunes(strings.TrimSpace(event.Market), analyticsMarketMaxRunes)
	event.EntryHost = truncateAnalyticsRunes(strings.TrimSpace(event.EntryHost), analyticsEntryHostMaxRunes)
	event.Path = truncateAnalyticsRunes(strings.TrimSpace(event.Path), analyticsPathMaxRunes)
	event.Referrer = truncateAnalyticsRunes(strings.TrimSpace(event.Referrer), analyticsPathMaxRunes)
	event.OrderType = truncateAnalyticsRunes(strings.TrimSpace(event.OrderType), analyticsEventTypeMaxRunes)
	event.OrderID = canonicalAnalyticsIdentity(event.OrderID, analyticsIdentityMaxBytes)
	event.MetadataText = truncateAnalyticsBytes(event.MetadataText, analyticsMetadataMaxBytes)
	if event.CreatedAt == 0 {
		event.CreatedAt = common.GetTimestamp()
	}
	return nil
}

func insertAnalyticsEvent(db *gorm.DB, event *AnalyticsEvent) error {
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_id"}}, DoNothing: true}).Create(event).Error
}

func canonicalAnalyticsIdentity(value string, maxBytes int) string {
	value = strings.TrimSpace(value)
	if value == "" || validCanonicalAnalyticsHash(value) {
		return value
	}
	if len(value) <= maxBytes && !strings.HasPrefix(value, analyticsIdentityHashPrefix) {
		return value
	}
	sum := sha256.Sum256([]byte(value))
	return analyticsIdentityHashPrefix + hex.EncodeToString(sum[:])
}

func validCanonicalAnalyticsHash(value string) bool {
	if !strings.HasPrefix(value, analyticsIdentityHashPrefix) {
		return false
	}
	digest := strings.TrimPrefix(value, analyticsIdentityHashPrefix)
	if len(digest) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func truncateAnalyticsRunes(value string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(value) <= maxRunes {
		return value
	}
	runes := []rune(value)
	return string(runes[:maxRunes])
}

func truncateAnalyticsBytes(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	end := maxBytes
	for end > 0 && end < len(value) && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end]
}

func RecordAnalyticsRegistration(userID int, ctx AnalyticsRequestContext) {
	if userID <= 0 {
		return
	}
	now := common.GetTimestamp()
	source := NormalizeAnalyticsSource(ctx.Source)
	attr := AnalyticsUserAttribution{}
	err := DB.Where("user_id = ?", userID).First(&attr).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			common.SysError("analytics registration attribution lookup failed: " + err.Error())
			return
		}
		attr = AnalyticsUserAttribution{
			UserID:          userID,
			VisitorID:       strings.TrimSpace(ctx.VisitorID),
			SessionID:       strings.TrimSpace(ctx.SessionID),
			FirstSource:     source,
			FirstMedium:     strings.TrimSpace(ctx.Medium),
			FirstCampaign:   strings.TrimSpace(ctx.Campaign),
			FirstAdID:       strings.TrimSpace(ctx.AdID),
			FirstAnswerSlug: strings.TrimSpace(ctx.AnswerSlug),
			LastSource:      source,
			LastMedium:      strings.TrimSpace(ctx.Medium),
			LastCampaign:    strings.TrimSpace(ctx.Campaign),
			LastAdID:        strings.TrimSpace(ctx.AdID),
			LastAnswerSlug:  strings.TrimSpace(ctx.AnswerSlug),
			RegisteredAt:    now,
			LastEventAt:     now,
			SignupMarket:    strings.TrimSpace(ctx.Market),
			SignupLocale:    strings.TrimSpace(ctx.Locale),
			SignupEntryHost: strings.TrimSpace(ctx.EntryHost),
		}
		normalizeAnalyticsAttribution(&attr)
		if createErr := DB.Create(&attr).Error; createErr != nil {
			common.SysError("analytics registration attribution failed: " + createErr.Error())
		}
	} else {
		attr.VisitorID = firstNonEmptyAnalyticsString(attr.VisitorID, ctx.VisitorID)
		attr.SessionID = firstNonEmptyAnalyticsString(attr.SessionID, ctx.SessionID)
		attr.LastSource = source
		attr.LastMedium = strings.TrimSpace(ctx.Medium)
		attr.LastCampaign = strings.TrimSpace(ctx.Campaign)
		attr.LastAdID = strings.TrimSpace(ctx.AdID)
		if answerSlug := strings.TrimSpace(ctx.AnswerSlug); answerSlug != "" {
			attr.FirstAnswerSlug = firstNonEmptyAnalyticsString(attr.FirstAnswerSlug, answerSlug)
			attr.LastAnswerSlug = answerSlug
		}
		attr.LastEventAt = now
		if attr.RegisteredAt == 0 {
			attr.RegisteredAt = now
		}
		attr.SignupMarket = firstNonEmptyAnalyticsString(attr.SignupMarket, ctx.Market)
		attr.SignupLocale = firstNonEmptyAnalyticsString(attr.SignupLocale, ctx.Locale)
		attr.SignupEntryHost = firstNonEmptyAnalyticsString(attr.SignupEntryHost, ctx.EntryHost)
		normalizeAnalyticsAttribution(&attr)
		if saveErr := DB.Save(&attr).Error; saveErr != nil {
			common.SysError("analytics registration attribution update failed: " + saveErr.Error())
		}
	}
	event := &AnalyticsEvent{
		EventID:      fmt.Sprintf("%s:user:%d", AnalyticsEventRegister, userID),
		EventType:    AnalyticsEventRegister,
		EventKey:     analyticsAnswerEventKey(ctx.AnswerSlug),
		VisitorID:    strings.TrimSpace(ctx.VisitorID),
		SessionID:    strings.TrimSpace(ctx.SessionID),
		UserID:       userID,
		Source:       source,
		Medium:       strings.TrimSpace(ctx.Medium),
		Campaign:     strings.TrimSpace(ctx.Campaign),
		AdID:         strings.TrimSpace(ctx.AdID),
		Market:       strings.TrimSpace(ctx.Market),
		EntryHost:    strings.TrimSpace(ctx.EntryHost),
		Path:         strings.TrimSpace(ctx.Path),
		Referrer:     strings.TrimSpace(ctx.Referrer),
		MetadataText: analyticsMetadataText(ctx),
		CreatedAt:    now,
	}
	if err := RecordAnalyticsEvent(event); err != nil {
		common.SysError("analytics registration event failed: " + err.Error())
	}
}

func normalizeAnalyticsAttribution(attr *AnalyticsUserAttribution) {
	if attr == nil {
		return
	}
	attr.VisitorID = canonicalAnalyticsIdentity(attr.VisitorID, analyticsIdentityMaxBytes)
	attr.SessionID = canonicalAnalyticsIdentity(attr.SessionID, analyticsIdentityMaxBytes)
	attr.FirstSource = truncateAnalyticsRunes(NormalizeAnalyticsSource(attr.FirstSource), analyticsShortTextMaxRunes)
	attr.FirstMedium = truncateAnalyticsRunes(strings.TrimSpace(attr.FirstMedium), analyticsShortTextMaxRunes)
	attr.FirstCampaign = truncateAnalyticsRunes(strings.TrimSpace(attr.FirstCampaign), analyticsShortTextMaxRunes)
	attr.FirstAdID = canonicalAnalyticsIdentity(attr.FirstAdID, analyticsIdentityMaxBytes)
	attr.FirstAnswerSlug = truncateAnalyticsRunes(strings.TrimSpace(attr.FirstAnswerSlug), analyticsShortTextMaxRunes)
	attr.LastSource = truncateAnalyticsRunes(NormalizeAnalyticsSource(attr.LastSource), analyticsShortTextMaxRunes)
	attr.LastMedium = truncateAnalyticsRunes(strings.TrimSpace(attr.LastMedium), analyticsShortTextMaxRunes)
	attr.LastCampaign = truncateAnalyticsRunes(strings.TrimSpace(attr.LastCampaign), analyticsShortTextMaxRunes)
	attr.LastAdID = canonicalAnalyticsIdentity(attr.LastAdID, analyticsIdentityMaxBytes)
	attr.LastAnswerSlug = truncateAnalyticsRunes(strings.TrimSpace(attr.LastAnswerSlug), analyticsShortTextMaxRunes)
	attr.SignupMarket = truncateAnalyticsRunes(strings.TrimSpace(attr.SignupMarket), 16)
	attr.SignupLocale = truncateAnalyticsRunes(strings.TrimSpace(attr.SignupLocale), 16)
	attr.SignupEntryHost = truncateAnalyticsRunes(strings.TrimSpace(attr.SignupEntryHost), 255)
}

func RecordAnalyticsTopUpSuccess(topUp *TopUp, grantedQuota int64) {
	if topUp == nil || topUp.UserId <= 0 || topUp.TradeNo == "" {
		return
	}
	cny, usd := splitTopUpAnalyticsAmount(topUp.PaymentMethod, topUp.Money)
	ctx := analyticsContextForUser(topUp.UserId)
	event := &AnalyticsEvent{
		EventID:   "topup:" + topUp.TradeNo,
		EventType: AnalyticsEventTopUp,
		EventKey:  analyticsAnswerEventKey(ctx.AnswerSlug),
		UserID:    topUp.UserId,
		Source:    ctx.Source,
		Medium:    ctx.Medium,
		Campaign:  ctx.Campaign,
		AdID:      ctx.AdID,
		OrderType: "topup",
		// The order owns the market: a global credit order must not inherit the
		// signup market of the visitor who happens to be logged in.
		Market:       topUp.WalletMarket(),
		EntryHost:    strings.TrimSpace(ctx.EntryHost),
		MetadataText: common.MapToJsonStr(map[string]interface{}{"market": topUp.WalletMarket(), "product_type": topUp.ProductType}),
		OrderID:      topUp.TradeNo,
		AmountCNY:    cny,
		AmountUSD:    usd,
		Quota:        grantedQuota,
		CreatedAt:    firstNonZeroInt64(topUp.CompleteTime, common.GetTimestamp()),
	}
	if err := RecordAnalyticsEvent(event); err != nil {
		common.SysError("analytics topup event failed: " + err.Error())
	}
}

// RecordAnalyticsGlobalTopUpSuccess projects the immutable payment facts and
// checkout attribution captured for a global credit order. The trade number is
// the idempotency identity shared with domestic top-up analytics.
func RecordAnalyticsGlobalTopUpSuccess(payment *PaymentTransaction, topUp *TopUp) error {
	if payment == nil || topUp == nil || payment.UserID <= 0 || topUp.TradeNo == "" {
		return errors.New("global top-up analytics facts are required")
	}
	createdAt := firstNonZeroInt64(payment.PaidAt, topUp.CompleteTime, common.GetTimestamp())
	event := &AnalyticsEvent{
		EventID:    "topup:" + topUp.TradeNo,
		EventType:  AnalyticsEventTopUp,
		EventLabel: payment.Provider,
		UserID:     payment.UserID,
		Source:     payment.Source,
		Medium:     payment.Medium,
		Campaign:   payment.Campaign,
		AdID:       payment.ClickID,
		OrderType:  "topup",
		OrderID:    topUp.TradeNo,
		AmountUSD:  float64(payment.PaymentAmountMinor) / 100,
		Quota:      payment.QuotaGranted,
		Market:     strings.TrimSpace(payment.Market),
		EntryHost:  strings.TrimSpace(payment.EntryHost),
		MetadataText: common.MapToJsonStr(map[string]interface{}{
			"market":                payment.Market,
			"site_variant":          payment.SiteVariant,
			"entry_host":            payment.EntryHost,
			"pricebook_id":          payment.PricebookID,
			"provider_order_id":     payment.ProviderOrderID,
			"provider_payment_id":   payment.ProviderPaymentID,
			"payment_method":        payment.PaymentMethod,
			"payment_network":       payment.PaymentNetwork,
			"payer_address":         payment.PayerAddress,
			"provider_tx_hash":      payment.ProviderTxHash,
			"payment_amount_minor":  payment.PaymentAmountMinor,
			"payment_currency":      payment.PaymentCurrency,
			"recharge_pay_rate_bps": payment.RechargePayRateBps,
			"strong_attribution":    payment.StrongAttribution,
		}),
		CreatedAt: createdAt,
	}
	if err := normalizeAnalyticsEvent(event); err != nil {
		return err
	}
	return DB.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "event_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"event_type", "event_label", "user_id", "source", "medium", "campaign", "ad_id",
			"market", "entry_host",
			"order_type", "order_id", "amount_cny", "amount_usd", "quota", "metadata_text", "created_at",
		}),
	}).Create(event).Error
}

func RecordAnalyticsSubscriptionSuccess(userID int, tradeNo string, paymentMethod string, money float64, quota int64) {
	if userID <= 0 || tradeNo == "" {
		return
	}
	cny, usd := splitSubscriptionAnalyticsAmount(paymentMethod, money)
	ctx := analyticsContextForUser(userID)
	event := &AnalyticsEvent{
		EventID:   "subscription:" + tradeNo,
		EventType: AnalyticsEventSubscription,
		EventKey:  analyticsAnswerEventKey(ctx.AnswerSlug),
		UserID:    userID,
		Source:    ctx.Source,
		Medium:    ctx.Medium,
		Campaign:  ctx.Campaign,
		AdID:      ctx.AdID,
		Market:    strings.TrimSpace(ctx.Market),
		EntryHost: strings.TrimSpace(ctx.EntryHost),
		OrderType: "subscription",
		OrderID:   tradeNo,
		AmountCNY: cny,
		AmountUSD: usd,
		Quota:     quota,
		CreatedAt: common.GetTimestamp(),
	}
	if err := RecordAnalyticsEvent(event); err != nil {
		common.SysError("analytics subscription event failed: " + err.Error())
	}
}

func analyticsContextForUser(userID int) AnalyticsRequestContext {
	var attr AnalyticsUserAttribution
	if err := DB.Where("user_id = ?", userID).First(&attr).Error; err != nil {
		return AnalyticsRequestContext{Source: "direct"}
	}
	source := attr.LastSource
	if source == "" {
		source = attr.FirstSource
	}
	medium := attr.LastMedium
	if medium == "" {
		medium = attr.FirstMedium
	}
	campaign := attr.LastCampaign
	if campaign == "" {
		campaign = attr.FirstCampaign
	}
	adID := attr.LastAdID
	if adID == "" {
		adID = attr.FirstAdID
	}
	answerSlug := attr.LastAnswerSlug
	if answerSlug == "" {
		answerSlug = attr.FirstAnswerSlug
	}
	return AnalyticsRequestContext{
		VisitorID:  attr.VisitorID,
		SessionID:  attr.SessionID,
		Source:     NormalizeAnalyticsSource(source),
		Medium:     medium,
		Campaign:   campaign,
		AdID:       adID,
		AnswerSlug: answerSlug,
		Market:     attr.SignupMarket,
		Locale:     attr.SignupLocale,
		EntryHost:  attr.SignupEntryHost,
	}
}

func RecordAnalyticsFirstSuccessfulRequest(userID int, modelName string, requestID string, path string) {
	recordAnalyticsFirstSuccessfulRequest(userID, modelName, requestID, path, "", "")
}

func RecordAnalyticsFirstSuccessfulRequestWithSite(userID int, modelName string, requestID string, path string, market string, entryHost string) {
	recordAnalyticsFirstSuccessfulRequest(userID, modelName, requestID, path, market, entryHost)
}

func recordAnalyticsFirstSuccessfulRequest(userID int, modelName string, requestID string, path string, market string, entryHost string) {
	if userID <= 0 || DB == nil {
		return
	}
	if _, loaded := analyticsFirstSuccessSeen.LoadOrStore(userID, struct{}{}); loaded {
		return
	}
	now := common.GetTimestamp()
	result := DB.Model(&AnalyticsUserAttribution{}).
		Where("user_id = ? AND (first_successful_at = 0 OR first_successful_at IS NULL)", userID).
		Update("first_successful_at", now)
	if result.Error != nil {
		analyticsFirstSuccessSeen.Delete(userID)
		common.SysError("analytics first successful request attribution failed: " + result.Error.Error())
		return
	}
	if result.RowsAffected == 0 {
		return
	}
	ctx := analyticsContextForUser(userID)
	metadata, err := common.Marshal(map[string]string{
		"answer_slug": strings.TrimSpace(ctx.AnswerSlug),
		"model":       strings.TrimSpace(modelName),
		"request_id":  strings.TrimSpace(requestID),
		"market":      strings.TrimSpace(market),
		"entry_host":  strings.TrimSpace(entryHost),
	})
	if err != nil {
		metadata = nil
	}
	event := &AnalyticsEvent{
		EventID:      fmt.Sprintf("%s:user:%d", AnalyticsEventFirstSuccessfulRequest, userID),
		EventType:    AnalyticsEventFirstSuccessfulRequest,
		EventKey:     analyticsAnswerEventKey(ctx.AnswerSlug),
		EventLabel:   strings.TrimSpace(modelName),
		VisitorID:    ctx.VisitorID,
		SessionID:    ctx.SessionID,
		UserID:       userID,
		Source:       ctx.Source,
		Medium:       ctx.Medium,
		Campaign:     ctx.Campaign,
		AdID:         ctx.AdID,
		Market:       strings.TrimSpace(market),
		EntryHost:    strings.TrimSpace(entryHost),
		Path:         strings.TrimSpace(path),
		MetadataText: string(metadata),
	}
	if err := RecordAnalyticsEvent(event); err != nil {
		common.SysError("analytics first successful request event failed: " + err.Error())
	}
}

func GetUserAnalyticsRegisteredAt(userID int) (int64, error) {
	if userID <= 0 {
		return 0, nil
	}
	var attr AnalyticsUserAttribution
	if err := DB.Select("registered_at").Where("user_id = ?", userID).First(&attr).Error; err == nil {
		return attr.RegisteredAt, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, err
	}
	var event AnalyticsEvent
	if err := DB.Select("created_at").
		Where("user_id = ? AND event_type = ?", userID, AnalyticsEventRegister).
		Order("created_at ASC").
		First(&event).Error; err == nil {
		return event.CreatedAt, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, err
	}
	return 0, nil
}

func analyticsMetadataText(ctx AnalyticsRequestContext) string {
	meta := map[string]string{}
	if ctx.UserAgent != "" {
		meta["user_agent"] = ctx.UserAgent
	}
	if ctx.IP != "" {
		meta["ip"] = ctx.IP
	}
	if ctx.AnswerSlug != "" {
		meta["answer_slug"] = ctx.AnswerSlug
	}
	if ctx.Market != "" {
		meta["market"] = ctx.Market
	}
	if ctx.Locale != "" {
		meta["locale"] = ctx.Locale
	}
	if ctx.EntryHost != "" {
		meta["entry_host"] = ctx.EntryHost
	}
	if len(meta) == 0 {
		return ""
	}
	data, err := common.Marshal(meta)
	if err != nil {
		return ""
	}
	return string(data)
}

func analyticsAnswerEventKey(answerSlug string) string {
	answerSlug = strings.TrimSpace(answerSlug)
	if answerSlug == "" {
		return ""
	}
	return "geo_answer:" + answerSlug
}

func splitTopUpAnalyticsAmount(paymentMethod string, money float64) (float64, float64) {
	switch strings.ToLower(strings.TrimSpace(paymentMethod)) {
	case "stripe", "infini", "waffo", "paypal", "anyway":
		return 0, money
	case "creem":
		return 0, 0
	default:
		return money, 0
	}
}

func splitSubscriptionAnalyticsAmount(paymentMethod string, money float64) (float64, float64) {
	switch strings.ToLower(strings.TrimSpace(paymentMethod)) {
	case "infini":
		return 0, money
	case "stripe", "creem":
		return 0, 0
	default:
		return money, 0
	}
}

func firstNonEmptyAnalyticsString(current string, candidate string) string {
	if strings.TrimSpace(current) != "" {
		return current
	}
	return strings.TrimSpace(candidate)
}

func firstNonZeroInt64(values ...int64) int64 {
	for _, value := range values {
		if value != 0 {
			return value
		}
	}
	return 0
}

func NormalizeBusinessCostStatus(status string) string {
	switch strings.TrimSpace(status) {
	case BusinessCostStatusConfirmed:
		return BusinessCostStatusConfirmed
	case BusinessCostStatusReimbursed:
		return BusinessCostStatusReimbursed
	case BusinessCostStatusSettled:
		return BusinessCostStatusSettled
	default:
		return BusinessCostStatusPending
	}
}

func NormalizeBusinessCostDirection(direction string) string {
	switch strings.TrimSpace(direction) {
	case BusinessCostDirectionIncome:
		return BusinessCostDirectionIncome
	default:
		return BusinessCostDirectionExpense
	}
}

func ValidateBusinessCostEntry(entry *BusinessCostEntry) error {
	if entry == nil {
		return errors.New("cost entry is nil")
	}
	entry.Date = strings.TrimSpace(entry.Date)
	if entry.Date == "" {
		return errors.New("date is required")
	}
	if len(entry.Date) != 10 {
		return errors.New("date must be YYYY-MM-DD")
	}
	if entry.AmountCNY < 0 {
		return errors.New("amount_cny must be non-negative")
	}
	entry.Category = strings.TrimSpace(entry.Category)
	entry.Source = NormalizeAnalyticsSource(entry.Source)
	entry.Direction = NormalizeBusinessCostDirection(entry.Direction)
	entry.Currency = strings.ToUpper(strings.TrimSpace(entry.Currency))
	if entry.Currency == "" {
		entry.Currency = "CNY"
	}
	entry.Status = NormalizeBusinessCostStatus(entry.Status)
	entry.ExternalLink = strings.TrimSpace(entry.ExternalLink)
	entry.ExternalID = strings.TrimSpace(entry.ExternalID)
	entry.ExternalSource = strings.TrimSpace(entry.ExternalSource)
	return nil
}

func CreateBusinessCostEntry(entry *BusinessCostEntry) error {
	if err := ValidateBusinessCostEntry(entry); err != nil {
		return err
	}
	now := common.GetTimestamp()
	entry.CreatedAt = now
	entry.UpdatedAt = now
	return DB.Create(entry).Error
}

func UpdateBusinessCostEntry(id int, entry *BusinessCostEntry) error {
	if id <= 0 {
		return errors.New("invalid id")
	}
	if err := ValidateBusinessCostEntry(entry); err != nil {
		return err
	}
	updates := map[string]interface{}{
		"date":            entry.Date,
		"category":        entry.Category,
		"source":          entry.Source,
		"amount_cny":      entry.AmountCNY,
		"direction":       entry.Direction,
		"currency":        entry.Currency,
		"status":          entry.Status,
		"remark":          entry.Remark,
		"external_link":   entry.ExternalLink,
		"external_id":     entry.ExternalID,
		"external_source": entry.ExternalSource,
		"updated_at":      common.GetTimestamp(),
	}
	return DB.Model(&BusinessCostEntry{}).Where("id = ?", id).Updates(updates).Error
}

func UpsertBusinessCostEntryByExternal(entry *BusinessCostEntry) (bool, error) {
	if entry == nil {
		return false, errors.New("cost entry is nil")
	}
	if strings.TrimSpace(entry.ExternalID) == "" || strings.TrimSpace(entry.ExternalSource) == "" {
		return false, errors.New("external source and id are required")
	}
	if err := ValidateBusinessCostEntry(entry); err != nil {
		return false, err
	}
	now := common.GetTimestamp()
	var existing BusinessCostEntry
	err := DB.Where("external_source = ? AND external_id = ?", entry.ExternalSource, entry.ExternalID).First(&existing).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
		entry.CreatedAt = now
		entry.UpdatedAt = now
		return true, DB.Create(entry).Error
	}
	updates := map[string]interface{}{
		"date":          entry.Date,
		"category":      entry.Category,
		"source":        entry.Source,
		"amount_cny":    entry.AmountCNY,
		"direction":     entry.Direction,
		"currency":      entry.Currency,
		"status":        entry.Status,
		"remark":        entry.Remark,
		"external_link": entry.ExternalLink,
		"updated_at":    now,
	}
	return false, DB.Model(&BusinessCostEntry{}).Where("id = ?", existing.Id).Updates(updates).Error
}

func DeleteBusinessCostEntry(id int) error {
	if id <= 0 {
		return errors.New("invalid id")
	}
	return DB.Delete(&BusinessCostEntry{}, "id = ?", id).Error
}

type BusinessCostListFilter struct {
	StartDate string
	EndDate   string
	Status    string
	Source    string
	Offset    int
	Limit     int
}

func ListBusinessCostEntries(filter BusinessCostListFilter) ([]BusinessCostEntry, int64, error) {
	var rows []BusinessCostEntry
	var total int64
	query := DB.Model(&BusinessCostEntry{})
	if filter.StartDate != "" {
		query = query.Where("date >= ?", filter.StartDate)
	}
	if filter.EndDate != "" {
		query = query.Where("date <= ?", filter.EndDate)
	}
	if filter.Status != "" {
		query = query.Where("status = ?", NormalizeBusinessCostStatus(filter.Status))
	}
	if strings.TrimSpace(filter.Source) != "" {
		query = query.Where("source = ?", NormalizeAnalyticsSource(filter.Source))
	}
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	err := query.Order("date desc, id desc").Limit(limit).Offset(filter.Offset).Find(&rows).Error
	return rows, total, err
}
