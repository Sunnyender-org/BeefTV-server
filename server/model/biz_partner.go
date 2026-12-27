package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrBizPartnerNotFound       = errors.New("partner not found")
	ErrBizPartnerDisabled       = errors.New("partner is disabled")
	ErrBizPartnerNonceReplayed  = errors.New("partner nonce already used")
	ErrBizPartnerInvalidRequest = errors.New("invalid partner request")
)

const maxBizMigrationCNY = 1_000_000

// BizPartner defines a B2B/OEM partner authorized to issue SSO tickets and
// query settlement reconciliation on Enterprise Biz Edition.
type BizPartner struct {
	Id            int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	Code          string `json:"code" gorm:"type:varchar(64);not null;uniqueIndex"`
	Name          string `json:"name" gorm:"type:varchar(128);not null"`
	SigningSecret string `json:"-" gorm:"type:varchar(256);not null"`
	WebhookURL    string `json:"webhook_url" gorm:"type:varchar(512);default:''"`
	Enabled       bool   `json:"enabled" gorm:"not null;default:true"`
	CreatedAt     int64  `json:"created_at" gorm:"not null"`
	UpdatedAt     int64  `json:"updated_at" gorm:"not null"`
}

// BizPartnerIdentity binds a partner's external user ID to a BeefTV user.
type BizPartnerIdentity struct {
	Id          int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	PartnerCode string `json:"partner_code" gorm:"type:varchar(64);not null;uniqueIndex:idx_biz_partner_ext_uid,priority:1"`
	ExternalUID string `json:"external_uid" gorm:"type:varchar(128);not null;uniqueIndex:idx_biz_partner_ext_uid,priority:2"`
	UserID      int    `json:"user_id" gorm:"not null;index"`
	CreatedAt   int64  `json:"created_at" gorm:"not null"`
}

// BizPartnerMigration holds pre-imported legacy partner credits that are
// credited once on the user's first Enterprise Biz login (with next-month-end expiry).
type BizPartnerMigration struct {
	Id            int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	PartnerCode   string `json:"partner_code" gorm:"type:varchar(64);not null;uniqueIndex:idx_biz_mig_partner_uid,priority:1"`
	ExternalUID   string `json:"external_uid" gorm:"type:varchar(128);not null;uniqueIndex:idx_biz_mig_partner_uid,priority:2"`
	AmountCNY     string `json:"amount_cny" gorm:"type:varchar(32);not null"`
	Quota         int64  `json:"quota" gorm:"not null"`
	ClaimedUserID int    `json:"claimed_user_id" gorm:"not null;default:0;index"`
	ClaimedAt     int64  `json:"claimed_at" gorm:"not null;default:0"`
	CreatedAt     int64  `json:"created_at" gorm:"not null"`
}

// BizPartnerNonce is the durable canonical replay-protection table.
type BizPartnerNonce struct {
	Id          int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	PartnerCode string `json:"partner_code" gorm:"type:varchar(64);not null;uniqueIndex:idx_biz_nonce_unique,priority:1"`
	Purpose     string `json:"purpose" gorm:"type:varchar(24);not null;uniqueIndex:idx_biz_nonce_unique,priority:2"`
	Nonce       string `json:"nonce" gorm:"type:varchar(128);not null;uniqueIndex:idx_biz_nonce_unique,priority:3"`
	ExpiresAt   int64  `json:"expires_at" gorm:"not null;index"`
	CreatedAt   int64  `json:"created_at" gorm:"not null"`
}

type BizPartnerSeedConfig struct {
	Code          string `json:"code"`
	Name          string `json:"name"`
	SigningSecret string `json:"signing_secret"`
	WebhookURL    string `json:"webhook_url"`
	Enabled       *bool  `json:"enabled"`
}

type BizPartnerMigrationInput struct {
	UID       string `json:"uid"`
	AmountCNY string `json:"amount_cny,omitempty"`
	Credits   int64  `json:"credits,omitempty"`
}

type BizPartnerReconciliationSummary struct {
	PartnerCode             string `json:"partner_code"`
	ExternalUID             string `json:"external_uid,omitempty"`
	StartTime               int64  `json:"start_time"`
	EndTime                 int64  `json:"end_time"`
	CreditsPerCNY           int    `json:"credits_per_cny"`
	UserCount               int64  `json:"user_count"`
	OrderCount              int64  `json:"order_count"`
	TotalTopUpCNY           string `json:"total_topup_cny"`
	TotalTopUpCredits       int64  `json:"total_topup_credits"`
	TotalMigrationCredits   int64  `json:"total_migration_credits"`
	TotalConsumedCredits    int64  `json:"total_consumed_credits"`
	TotalRefundedCredits    int64  `json:"total_refunded_credits"`
	TotalExpiredCredits     int64  `json:"total_expired_credits"`
	NetSettledCredits       int64  `json:"net_settled_credits"`
	CurrentRemainingCredits int64  `json:"current_remaining_credits"`
}

type BizPartnerOrderItem struct {
	TradeNo       string  `json:"trade_no"`
	ExternalUID   string  `json:"external_uid"`
	UserID        int     `json:"user_id"`
	AmountCNY     float64 `json:"amount_cny"`
	Credits       int64   `json:"credits"`
	PaymentMethod string  `json:"payment_method"`
	Status        string  `json:"status"`
	CreateTime    int64   `json:"create_time"`
	CompleteTime  int64   `json:"complete_time"`
}

func normalizePartnerCode(code string) string {
	return strings.ToLower(strings.TrimSpace(code))
}

func generateRandomPartnerUsername() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "p_" + hex.EncodeToString(buf), nil
}

func migrationSourceRef(partnerCode, externalUID string) string {
	raw := fmt.Sprintf("migration:%s:%s", partnerCode, externalUID)
	if len(raw) <= 120 {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	return "mig:" + hex.EncodeToString(sum[:16])
}

// UpsertBizPartner creates or updates a partner configuration.
func UpsertBizPartner(code, name, signingSecret, webhookURL string, enabled bool) (*BizPartner, error) {
	code = normalizePartnerCode(code)
	name = strings.TrimSpace(name)
	signingSecret = strings.TrimSpace(signingSecret)
	webhookURL = strings.TrimSpace(webhookURL)
	if code == "" || len(code) > 64 || common.HasControlChars(code) || signingSecret == "" {
		return nil, ErrBizPartnerInvalidRequest
	}
	if name == "" {
		name = code
	}
	now := time.Now().Unix()
	var existing BizPartner
	err := DB.Where("code = ?", code).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		p := BizPartner{
			Code:          code,
			Name:          name,
			SigningSecret: signingSecret,
			WebhookURL:    webhookURL,
			Enabled:       enabled,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		if createErr := DB.Create(&p).Error; createErr != nil {
			return nil, createErr
		}
		return &p, nil
	}
	if err != nil {
		return nil, err
	}
	updates := map[string]any{
		"name":           name,
		"signing_secret": signingSecret,
		"webhook_url":    webhookURL,
		"enabled":        enabled,
		"updated_at":     now,
	}
	if err := DB.Model(&existing).Updates(updates).Error; err != nil {
		return nil, err
	}
	existing.Name = name
	existing.SigningSecret = signingSecret
	existing.WebhookURL = webhookURL
	existing.Enabled = enabled
	existing.UpdatedAt = now
	return &existing, nil
}

// SyncBizPartnersFromEnv seeds partner configs from BEEFTV_BIZ_PARTNERS_JSON at startup.
func SyncBizPartnersFromEnv() error {
	if !common.IsBizEdition() {
		return nil
	}
	raw := strings.TrimSpace(os.Getenv("BEEFTV_BIZ_PARTNERS_JSON"))
	if raw == "" {
		return nil
	}
	var seeds []BizPartnerSeedConfig
	if err := json.Unmarshal([]byte(raw), &seeds); err != nil {
		return fmt.Errorf("invalid BEEFTV_BIZ_PARTNERS_JSON: %w", err)
	}
	for _, s := range seeds {
		enabled := true
		if s.Enabled != nil {
			enabled = *s.Enabled
		}
		if _, err := UpsertBizPartner(s.Code, s.Name, s.SigningSecret, s.WebhookURL, enabled); err != nil {
			return err
		}
	}
	return nil
}

func GetBizPartnerByCode(code string) (*BizPartner, error) {
	code = normalizePartnerCode(code)
	if code == "" {
		return nil, ErrBizPartnerNotFound
	}
	var p BizPartner
	if err := DB.Where("code = ?", code).First(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBizPartnerNotFound
		}
		return nil, err
	}
	if !p.Enabled {
		return nil, ErrBizPartnerDisabled
	}
	return &p, nil
}

func GetBizPartnerIdentityByUserID(userID int) (*BizPartnerIdentity, error) {
	if userID <= 0 || DB == nil || !DB.Migrator().HasTable(&BizPartnerIdentity{}) {
		return nil, nil
	}
	var id BizPartnerIdentity
	if err := DB.Where("user_id = ?", userID).Order("id ASC").First(&id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &id, nil
}

// ConsumeBizPartnerNonce enforces strict single-use replay protection backed by
// the durable DB unique constraint (Redis is never trusted alone so Redis flaps
// or restarts cannot re-open a replay window).
func ConsumeBizPartnerNonce(partnerCode, purpose, nonce string, ttl time.Duration) error {
	partnerCode = normalizePartnerCode(partnerCode)
	purpose = strings.TrimSpace(purpose)
	nonce = strings.TrimSpace(nonce)
	if partnerCode == "" || purpose == "" || len(nonce) < 16 || len(nonce) > 128 || common.HasControlChars(nonce) {
		return ErrBizPartnerInvalidRequest
	}
	if ttl <= 0 {
		ttl = 3 * time.Minute
	}
	now := time.Now().Unix()
	record := BizPartnerNonce{
		PartnerCode: partnerCode,
		Purpose:     purpose,
		Nonce:       nonce,
		ExpiresAt:   now + int64(ttl.Seconds()),
		CreatedAt:   now,
	}
	res := DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "partner_code"}, {Name: "purpose"}, {Name: "nonce"}},
		DoNothing: true,
	}).Create(&record)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrBizPartnerNonceReplayed
	}
	return nil
}

// PruneExpiredBizPartnerNonces deletes expired replay records in the background sweeper.
func PruneExpiredBizPartnerNonces(now time.Time) (int64, error) {
	if DB == nil || !DB.Migrator().HasTable(&BizPartnerNonce{}) {
		return 0, nil
	}
	res := DB.Where("expires_at <= ?", now.Unix()).Delete(&BizPartnerNonce{})
	return res.RowsAffected, res.Error
}

const (
	legacyBizPartnerDisplayNameMaxRunes = 20
)

// FindOrCreateBizPartnerUser maps (partnerCode, externalUID) to a BeefTV user,
// creating an enterprise user with a non-guessable username on first login (safe
// under concurrent PostgreSQL transactions without 25P02 aborts) and claiming
// any pre-imported legacy migration balance once.
func FindOrCreateBizPartnerUser(partnerCode, externalUID string) (*User, int64, error) {
	partnerCode = normalizePartnerCode(partnerCode)
	externalUID = strings.TrimSpace(externalUID)
	if partnerCode == "" || externalUID == "" || len(externalUID) > 128 || common.HasControlChars(externalUID) {
		return nil, 0, ErrBizPartnerInvalidRequest
	}
	fullDisplayName := fmt.Sprintf("%s:%s", partnerCode, externalUID)
	desiredDisplayName := common.TruncateRunes(fullDisplayName, UserDisplayNameMaxLength)
	legacyDisplayName := common.TruncateRunes(fullDisplayName, legacyBizPartnerDisplayNameMaxRunes)

	var identity BizPartnerIdentity
	err := DB.Where("partner_code = ? AND external_uid = ?", partnerCode, externalUID).First(&identity).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Create user + identity cleanly; if a concurrent first-login wins the
		// unique index on (partner_code, external_uid), rollback and re-read in a fresh tx.
		createErr := DB.Transaction(func(tx *gorm.DB) error {
			username, randErr := generateRandomPartnerUsername()
			if randErr != nil {
				return randErr
			}
			newUser := User{
				Username:    username,
				DisplayName: desiredDisplayName,
				Password:    "",
				Role:        common.RoleCommonUser,
				Status:      common.UserStatusEnabled,
				Group:       "enterprise",
				AffCode:     common.GetRandomString(8),
			}
			if err := tx.Create(&newUser).Error; err != nil {
				return err
			}
			newIdentity := BizPartnerIdentity{
				PartnerCode: partnerCode,
				ExternalUID: externalUID,
				UserID:      newUser.Id,
				CreatedAt:   time.Now().Unix(),
			}
			if err := tx.Create(&newIdentity).Error; err != nil {
				return err
			}
			identity = newIdentity
			return nil
		})
		if createErr != nil {
			// Check whether a concurrent request created the identity first.
			if lookupErr := DB.Where("partner_code = ? AND external_uid = ?", partnerCode, externalUID).First(&identity).Error; lookupErr != nil {
				return nil, 0, createErr
			}
		}
	} else if err != nil {
		return nil, 0, err
	}

	var user User
	var claimedQuota int64
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ?", identity.UserID).First(&user).Error; err != nil {
			return err
		}
		if user.DisplayName == legacyDisplayName && user.DisplayName != desiredDisplayName {
			if err := tx.Model(&User{}).Where("id = ?", user.Id).Update("display_name", desiredDisplayName).Error; err != nil {
				return err
			}
			user.DisplayName = desiredDisplayName
		}
		if err := ensureUserWalletWithDB(tx, user.Id, WalletMarketEnterprise); err != nil {
			return err
		}
		var mig BizPartnerMigration
		migErr := forUpdateTx(tx).
			Where("partner_code = ? AND external_uid = ? AND claimed_at = 0", partnerCode, externalUID).
			First(&mig).Error
		if migErr == nil && mig.Quota > 0 {
			nowUnix := time.Now().Unix()
			res := tx.Model(&BizPartnerMigration{}).
				Where("id = ? AND claimed_at = 0", mig.Id).
				Updates(map[string]any{
					"claimed_user_id": user.Id,
					"claimed_at":      nowUnix,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 1 {
				sourceRef := migrationSourceRef(partnerCode, externalUID)
				if err := IncreaseUserQuotaWithBizLotTx(tx, user.Id, WalletMarketEnterprise, int(mig.Quota), partnerCode, BizCreditLotSourceMigration, sourceRef); err != nil {
					return err
				}
				claimedQuota = mig.Quota
			}
		} else if migErr != nil && !errors.Is(migErr, gorm.ErrRecordNotFound) {
			return migErr
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return &user, claimedQuota, nil
}

// ImportBizPartnerMigrations idempotently imports legacy credits for a partner.
// Each item specifies either amount_cny (decimal string) OR credits (positive int), not both.
func ImportBizPartnerMigrations(partnerCode string, items []BizPartnerMigrationInput) (inserted int, skipped int, err error) {
	partnerCode = normalizePartnerCode(partnerCode)
	if partnerCode == "" {
		return 0, 0, ErrBizPartnerInvalidRequest
	}
	now := time.Now().Unix()
	maxCNY := decimal.NewFromInt(maxBizMigrationCNY)
	err = DB.Transaction(func(tx *gorm.DB) error {
		for _, item := range items {
			uid := strings.TrimSpace(item.UID)
			amtStr := strings.TrimSpace(item.AmountCNY)
			if uid == "" || len(uid) > 128 || common.HasControlChars(uid) {
				return ErrBizPartnerInvalidRequest
			}
			hasAmt := amtStr != ""
			hasCredits := item.Credits > 0
			if hasAmt == hasCredits || item.Credits < 0 {
				return ErrBizPartnerInvalidRequest
			}
			var amt decimal.Decimal
			var quota int64
			if hasAmt {
				parsed, parseErr := decimal.NewFromString(amtStr)
				if parseErr != nil || !parsed.IsPositive() || parsed.GreaterThan(maxCNY) {
					return ErrBizPartnerInvalidRequest
				}
				amt = parsed
				quota = common.CNYDecimalToQuota(amt)
			} else {
				quota = common.BizCreditsToQuota(item.Credits)
				amt = decimal.NewFromInt(item.Credits).Div(decimal.NewFromInt(int64(common.BizCreditsPerCNY())))
				if amt.GreaterThan(maxCNY) {
					return ErrBizPartnerInvalidRequest
				}
			}
			if quota <= 0 {
				return ErrBizPartnerInvalidRequest
			}
			row := BizPartnerMigration{
				PartnerCode: partnerCode,
				ExternalUID: uid,
				AmountCNY:   amt.StringFixed(2),
				Quota:       quota,
				CreatedAt:   now,
			}
			res := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "partner_code"}, {Name: "external_uid"}},
				DoNothing: true,
			}).Create(&row)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 1 {
				inserted++
			} else {
				skipped++
			}
		}
		return nil
	})
	return inserted, skipped, err
}

// topUpCreditedCNYAndQuota normalizes a TopUp row's actual credited CNY and quota
// across epay/wechat/alipay (CNY Money) and enterprise USD card orders (Amount = quota).
func topUpCreditedCNYAndQuota(r TopUp) (decimal.Decimal, int64) {
	if r.ProductKey == EnterpriseCardCreditProductID && r.Amount > 0 && common.QuotaPerUnit > 0 {
		cny := decimal.NewFromInt(r.Amount).Div(decimal.NewFromFloat(common.QuotaPerUnit))
		return cny, r.Amount
	}
	cny := decimal.NewFromFloat(r.Money)
	return cny, common.CNYDecimalToQuota(cny)
}

func expireDueLotsForPartnerScope(partnerCode, externalUID string, now time.Time) {
	if DB == nil || !common.IsBizCreditsEnabled() || !DB.Migrator().HasTable(&BizCreditLot{}) {
		return
	}
	q := DB.Table("biz_credit_lots").
		Select("DISTINCT biz_credit_lots.user_id").
		Joins("JOIN biz_partner_identities ON biz_partner_identities.user_id = biz_credit_lots.user_id").
		Where("biz_partner_identities.partner_code = ? AND biz_credit_lots.status = ? AND biz_credit_lots.remaining_quota > 0 AND biz_credit_lots.expires_at <= ?",
			partnerCode, BizCreditLotStatusActive, now.Unix())
	if externalUID != "" {
		q = q.Where("biz_partner_identities.external_uid = ?", externalUID)
	}
	var overdueUsers []int
	if err := q.Pluck("biz_credit_lots.user_id", &overdueUsers).Error; err != nil {
		return
	}
	for _, uid := range overdueUsers {
		_, _ = ExpireDueBizCreditLotsForUser(uid, now)
	}
}

// GetBizPartnerReconciliation aggregates partner top-ups, migrations,
// consumption, refunds, expirations, and current unexpired remaining credits
// using SQL JOINs (no IN-clause parameter cap, no global DB sweep).
func GetBizPartnerReconciliation(partnerCode string, startUnix, endUnix int64, externalUID string) (*BizPartnerReconciliationSummary, error) {
	partnerCode = normalizePartnerCode(partnerCode)
	externalUID = strings.TrimSpace(externalUID)

	now := time.Now()
	expireDueLotsForPartnerScope(partnerCode, externalUID, now)

	out := &BizPartnerReconciliationSummary{
		PartnerCode:   partnerCode,
		ExternalUID:   externalUID,
		StartTime:     startUnix,
		EndTime:       endUnix,
		CreditsPerCNY: common.BizCreditsPerCNY(),
		TotalTopUpCNY: "0.00",
	}

	idQ := DB.Model(&BizPartnerIdentity{}).Where("partner_code = ?", partnerCode)
	if externalUID != "" {
		idQ = idQ.Where("external_uid = ?", externalUID)
	}
	if err := idQ.Count(&out.UserCount).Error; err != nil {
		return nil, err
	}
	if out.UserCount == 0 {
		return out, nil
	}

	// 1. Successful top-up orders completed in period (normalizes USD card orders to credited CNY)
	topupQ := DB.Table("top_ups").
		Select("top_ups.amount, top_ups.money, top_ups.product_key").
		Joins("JOIN biz_partner_identities ON biz_partner_identities.user_id = top_ups.user_id").
		Where("biz_partner_identities.partner_code = ? AND top_ups.status = ?", partnerCode, common.TopUpStatusSuccess)
	if externalUID != "" {
		topupQ = topupQ.Where("biz_partner_identities.external_uid = ?", externalUID)
	}
	if startUnix > 0 {
		topupQ = topupQ.Where("top_ups.complete_time >= ?", startUnix)
	}
	if endUnix > 0 {
		topupQ = topupQ.Where("top_ups.complete_time <= ?", endUnix)
	}
	var paidOrders []TopUp
	if err := topupQ.Find(&paidOrders).Error; err != nil {
		return nil, err
	}
	out.OrderCount = int64(len(paidOrders))
	totalCNY := decimal.Zero
	for _, ord := range paidOrders {
		cny, _ := topUpCreditedCNYAndQuota(ord)
		totalCNY = totalCNY.Add(cny)
	}
	out.TotalTopUpCNY = totalCNY.StringFixed(2)

	// 2. Credit lot grants in period (topup+bonus vs migration)
	lotQ := DB.Table("biz_credit_lots").
		Select("biz_credit_lots.source_type, COALESCE(SUM(biz_credit_lots.total_quota), 0) AS total_quota").
		Joins("JOIN biz_partner_identities ON biz_partner_identities.user_id = biz_credit_lots.user_id").
		Where("biz_partner_identities.partner_code = ?", partnerCode)
	if externalUID != "" {
		lotQ = lotQ.Where("biz_partner_identities.external_uid = ?", externalUID)
	}
	if startUnix > 0 {
		lotQ = lotQ.Where("biz_credit_lots.created_at >= ?", startUnix)
	}
	if endUnix > 0 {
		lotQ = lotQ.Where("biz_credit_lots.created_at <= ?", endUnix)
	}
	var lotAgg []struct {
		SourceType string
		TotalQuota int64
	}
	if err := lotQ.Group("biz_credit_lots.source_type").Scan(&lotAgg).Error; err != nil {
		return nil, err
	}
	var topupQuota, migrationQuota int64
	for _, row := range lotAgg {
		switch row.SourceType {
		case BizCreditLotSourceTopUp, BizCreditLotSourceBonus:
			topupQuota += row.TotalQuota
		case BizCreditLotSourceMigration:
			migrationQuota += row.TotalQuota
		}
	}
	out.TotalTopUpCredits = common.QuotaToBizCredits(topupQuota)
	out.TotalMigrationCredits = common.QuotaToBizCredits(migrationQuota)

	// 3. Events in period (consume, refund, expire)
	evQ := DB.Table("biz_credit_lot_events").
		Select("biz_credit_lot_events.event_type, COALESCE(SUM(biz_credit_lot_events.quota_delta), 0) AS quota_delta").
		Joins("JOIN biz_partner_identities ON biz_partner_identities.user_id = biz_credit_lot_events.user_id").
		Where("biz_partner_identities.partner_code = ?", partnerCode)
	if externalUID != "" {
		evQ = evQ.Where("biz_partner_identities.external_uid = ?", externalUID)
	}
	if startUnix > 0 {
		evQ = evQ.Where("biz_credit_lot_events.created_at >= ?", startUnix)
	}
	if endUnix > 0 {
		evQ = evQ.Where("biz_credit_lot_events.created_at <= ?", endUnix)
	}
	var evAgg []struct {
		EventType  string
		QuotaDelta int64
	}
	if err := evQ.Group("biz_credit_lot_events.event_type").Scan(&evAgg).Error; err != nil {
		return nil, err
	}
	var consumedQuota, refundedQuota, expiredQuota int64
	for _, row := range evAgg {
		switch row.EventType {
		case BizCreditEventConsume:
			consumedQuota += -row.QuotaDelta
		case BizCreditEventRefund:
			refundedQuota += row.QuotaDelta
		case BizCreditEventExpire:
			expiredQuota += -row.QuotaDelta
		}
	}
	netConsumedQuota := consumedQuota - refundedQuota
	if netConsumedQuota < 0 {
		netConsumedQuota = 0
	}
	out.TotalConsumedCredits = common.QuotaToBizCredits(netConsumedQuota)
	out.TotalRefundedCredits = common.QuotaToBizCredits(refundedQuota)
	out.TotalExpiredCredits = common.QuotaToBizCredits(expiredQuota)
	out.NetSettledCredits = common.QuotaToBizCredits(netConsumedQuota + expiredQuota)

	// 4. Current unexpired remaining liability snapshot across matching partner users
	remQ := DB.Table("biz_credit_lots").
		Select("COALESCE(SUM(biz_credit_lots.remaining_quota), 0)").
		Joins("JOIN biz_partner_identities ON biz_partner_identities.user_id = biz_credit_lots.user_id").
		Where("biz_partner_identities.partner_code = ? AND biz_credit_lots.status = ? AND biz_credit_lots.remaining_quota > 0 AND biz_credit_lots.expires_at > ?",
			partnerCode, BizCreditLotStatusActive, now.Unix())
	if externalUID != "" {
		remQ = remQ.Where("biz_partner_identities.external_uid = ?", externalUID)
	}
	var remQuota int64
	if err := remQ.Scan(&remQuota).Error; err != nil {
		return nil, err
	}
	out.CurrentRemainingCredits = common.QuotaToBizCredits(remQuota)
	return out, nil
}

// ListBizPartnerOrders lists paginated completed/pending top-up orders for a partner
// using SQL JOINs and the same complete_time anchor as reconciliation for paid orders.
func ListBizPartnerOrders(partnerCode, externalUID string, startUnix, endUnix int64, page, pageSize int) ([]BizPartnerOrderItem, int64, error) {
	partnerCode = normalizePartnerCode(partnerCode)
	externalUID = strings.TrimSpace(externalUID)
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	baseQ := DB.Table("top_ups").
		Joins("JOIN biz_partner_identities ON biz_partner_identities.user_id = top_ups.user_id").
		Where("biz_partner_identities.partner_code = ?", partnerCode)
	if externalUID != "" {
		baseQ = baseQ.Where("biz_partner_identities.external_uid = ?", externalUID)
	}
	if startUnix > 0 {
		baseQ = baseQ.Where("COALESCE(NULLIF(top_ups.complete_time, 0), top_ups.create_time) >= ?", startUnix)
	}
	if endUnix > 0 {
		baseQ = baseQ.Where("COALESCE(NULLIF(top_ups.complete_time, 0), top_ups.create_time) <= ?", endUnix)
	}
	var total int64
	if err := baseQ.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []BizPartnerOrderItem{}, 0, nil
	}
	type orderJoinRow struct {
		TopUp
		ExternalUID string `gorm:"column:external_uid"`
	}
	var rows []orderJoinRow
	if err := baseQ.
		Select("top_ups.*, biz_partner_identities.external_uid").
		Order("top_ups.id DESC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	items := make([]BizPartnerOrderItem, 0, len(rows))
	for _, r := range rows {
		cny, quota := topUpCreditedCNYAndQuota(r.TopUp)
		cnyFloat, _ := cny.Round(2).Float64()
		items = append(items, BizPartnerOrderItem{
			TradeNo:       r.TradeNo,
			ExternalUID:   r.ExternalUID,
			UserID:        r.UserId,
			AmountCNY:     cnyFloat,
			Credits:       common.QuotaToBizCredits(quota),
			PaymentMethod: r.PaymentMethod,
			Status:        r.Status,
			CreateTime:    r.CreateTime,
			CompleteTime:  r.CompleteTime,
		})
	}
	return items, total, nil
}
