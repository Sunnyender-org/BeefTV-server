package model

import (
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AdminUserMarketAll      = "all"
	AdminWalletModeAdd      = "add"
	AdminWalletModeSubtract = "subtract"
	AdminWalletModeOverride = "override"
)

// AdminUserView keeps the shared identity flat for frontend compatibility and
// adds the market-scoped facts that must never be inferred from users.quota.
type AdminUserView struct {
	User
	DomesticWallet                  WalletSnapshot                                     `json:"domestic_wallet"`
	GlobalWallet                    WalletSnapshot                                     `json:"global_wallet"`
	EnterpriseWallet                WalletSnapshot                                     `json:"enterprise_wallet"`
	SignupMarket                    string                                             `json:"signup_market"`
	SignupEntryHost                 string                                             `json:"signup_entry_host"`
	DomesticKeyCount                int64                                              `json:"domestic_key_count"`
	GlobalKeyCount                  int64                                              `json:"global_key_count"`
	EnterpriseKeyCount              int64                                              `json:"enterprise_key_count"`
	Markets                         []string                                           `json:"markets"`
	AffRateOverrides                map[string]*float64                                `json:"aff_rate_overrides,omitempty"`
	AffiliateBalances               map[string]AffiliateBalanceSnapshot                `json:"affiliate_balances,omitempty"`
	RelayMaxConcurrent              int                                                `json:"relay_max_concurrent"`
	DefaultRelayMaxConcurrent       int                                                `json:"default_relay_max_concurrent"`
	ExternalAPIMaxConcurrent        int                                                `json:"external_api_max_concurrent"`
	DefaultExternalAPIMaxConcurrent int                                                `json:"default_external_api_max_concurrent"`
	ExternalAPIImageIPM             int                                                `json:"external_api_image_ipm"`
	DefaultExternalAPIImageIPM      int                                                `json:"default_external_api_image_ipm"`
	ExternalAPIRequestRPM           int                                                `json:"external_api_request_rpm"`
	DefaultExternalAPIRequestRPM    int                                                `json:"default_external_api_request_rpm"`
	ExternalAPIModelLimits          map[string]operation_setting.ExternalAPIModelLimit `json:"external_api_model_limits,omitempty"`
	PaymentRiskExempt               bool                                               `json:"payment_risk_exempt"`
	PaymentRiskResetAt              int64                                              `json:"payment_risk_reset_at"`
	PaymentRiskPaused               bool                                               `json:"payment_risk_paused"`
	PaymentRiskPausedMethod         string                                             `json:"payment_risk_paused_method,omitempty"`
	PaymentRiskPayers30d            int                                                `json:"payment_risk_payers_30d"`
}

type adminTokenScopeCount struct {
	UserID    int
	SiteScope string
	Count     int64
}

func normalizeAdminUserMarket(market string) string {
	switch strings.ToLower(strings.TrimSpace(market)) {
	case WalletMarketDomestic:
		return WalletMarketDomestic
	case WalletMarketGlobal:
		return WalletMarketGlobal
	case WalletMarketEnterprise:
		return WalletMarketEnterprise
	default:
		return AdminUserMarketAll
	}
}

func firstOptionalString(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func scopeAdminUsersByMarket(query *gorm.DB, market string) *gorm.DB {
	market = normalizeAdminUserMarket(market)
	if market == AdminUserMarketAll {
		return query
	}
	if market == WalletMarketEnterprise && common.IsDedicatedBeefTVServer() {
		return query
	}
	subquery := query.Session(&gorm.Session{NewDB: true})
	globalWalletUsers := subquery.Model(&UserWallet{}).Select("user_id").Where("market = ?", market)
	marketTokenUsers := subquery.Model(&Token{}).Select("user_id").Where("site_scope = ?", market)
	marketSignupUsers := subquery.Model(&AnalyticsUserAttribution{}).Select("user_id").Where("signup_market = ?", market)
	if market == WalletMarketGlobal || market == WalletMarketEnterprise {
		return query.Where("users.id IN (?) OR users.id IN (?) OR users.id IN (?)", globalWalletUsers, marketTokenUsers, marketSignupUsers)
	}
	allAttributedUsers := subquery.Model(&AnalyticsUserAttribution{}).Select("user_id")
	return query.Where(
		"users.quota <> 0 OR users.used_quota <> 0 OR users.request_count <> 0 OR users.id IN (?) OR users.id IN (?) OR users.id NOT IN (?)",
		marketTokenUsers,
		marketSignupUsers,
		allAttributedUsers,
	)
}

func BuildAdminUserViews(users []*User) ([]*AdminUserView, error) {
	views := make([]*AdminUserView, 0, len(users))
	if len(users) == 0 {
		return views, nil
	}
	ids := make([]int, 0, len(users))
	for _, user := range users {
		if user != nil {
			ids = append(ids, user.Id)
		}
	}

	globalWallets := make([]UserWallet, 0)
	if err := DB.Where("user_id IN ? AND market = ?", ids, WalletMarketGlobal).Find(&globalWallets).Error; err != nil {
		return nil, err
	}
	globalByUser := make(map[int]UserWallet, len(globalWallets))
	for _, wallet := range globalWallets {
		globalByUser[wallet.UserID] = wallet
	}

	enterpriseWallets := make([]UserWallet, 0)
	if err := DB.Where("user_id IN ? AND market = ?", ids, WalletMarketEnterprise).Find(&enterpriseWallets).Error; err != nil {
		return nil, err
	}
	enterpriseByUser := make(map[int]UserWallet, len(enterpriseWallets))
	for _, w := range enterpriseWallets {
		enterpriseByUser[w.UserID] = w
	}
	attributions := make([]AnalyticsUserAttribution, 0)
	if err := DB.Where("user_id IN ?", ids).Find(&attributions).Error; err != nil {
		return nil, err
	}
	attrByUser := make(map[int]AnalyticsUserAttribution, len(attributions))
	for _, attribution := range attributions {
		attrByUser[attribution.UserID] = attribution
	}

	counts := make([]adminTokenScopeCount, 0)
	if err := DB.Model(&Token{}).
		Select("user_id, site_scope, COUNT(*) AS count").
		Where("user_id IN ?", ids).
		Group("user_id, site_scope").
		Scan(&counts).Error; err != nil {
		return nil, err
	}
	domesticKeys := make(map[int]int64)
	globalKeys := make(map[int]int64)
	enterpriseKeys := make(map[int]int64)
	for _, count := range counts {
		if count.SiteScope == WalletMarketGlobal {
			globalKeys[count.UserID] += count.Count
		} else if count.SiteScope == WalletMarketEnterprise {
			enterpriseKeys[count.UserID] += count.Count
		} else if count.SiteScope == "" || count.SiteScope == WalletMarketDomestic {
			domesticKeys[count.UserID] += count.Count
		}
	}

	relayCfg := common.GetRelayIngressLimitConfig()
	defaultRelayMaxConcurrent := max(0, relayCfg.DefaultMaxConcurrentPerUser)
	defaultExternalAPIMaxConcurrent := operation_setting.GetExternalAPIMaxConcurrentPerUser()
	defaultExternalAPIImageIPM := operation_setting.GetExternalAPIImageIPMPerUser()
	defaultExternalAPIRequestRPM := operation_setting.GetExternalAPIRequestRPMPerUser()
	for _, user := range users {
		if user == nil {
			continue
		}
		// Defence in depth for the admin list/search/detail surfaces. The
		// embedded User already tags AccessToken as `json:"-"`, but drop the
		// pointer here as well so a future re-tag or a bespoke serializer
		// cannot turn this view back into an access-token oracle. The owner
		// still receives the token from the dedicated self endpoints.
		sanitized := *user
		sanitized.AccessToken = nil
		sanitized.Password = ""
		globalWallet := globalByUser[user.Id]
		enterpriseWallet := enterpriseByUser[user.Id]
		attribution := attrByUser[user.Id]
		userSetting := user.GetSetting()
		var userModelLimits map[string]operation_setting.ExternalAPIModelLimit
		if len(userSetting.ExternalAPIModelLimits) > 0 {
			for k, v := range userSetting.ExternalAPIModelLimits {
				normKey, kErr := operation_setting.ValidateExternalAPIModelName(k)
				if kErr != nil || (v.MaxConcurrent <= 0 && v.RequestRPM <= 0) {
					continue
				}
				mc := max(0, min(v.MaxConcurrent, operation_setting.MaxExternalAPIMaxConcurrentPerUser))
				rpm := max(0, min(v.RequestRPM, operation_setting.MaxExternalAPIRateLimitPerMinute))
				if mc == 0 && rpm == 0 {
					continue
				}
				if userModelLimits == nil {
					userModelLimits = make(map[string]operation_setting.ExternalAPIModelLimit)
				}
				userModelLimits[normKey] = operation_setting.ExternalAPIModelLimit{
					MaxConcurrent: mc,
					RequestRPM:    rpm,
				}
			}
		}
		view := &AdminUserView{
			User:                            sanitized,
			DomesticWallet:                  WalletSnapshot{UserID: user.Id, Market: WalletMarketDomestic, Quota: user.Quota, UsedQuota: user.UsedQuota, RequestCount: user.RequestCount},
			GlobalWallet:                    WalletSnapshot{UserID: user.Id, Market: WalletMarketGlobal, Quota: globalWallet.Quota, UsedQuota: globalWallet.UsedQuota, RequestCount: globalWallet.RequestCount},
			EnterpriseWallet:                WalletSnapshot{UserID: user.Id, Market: WalletMarketEnterprise, Quota: enterpriseWallet.Quota, UsedQuota: enterpriseWallet.UsedQuota, RequestCount: enterpriseWallet.RequestCount},
			EnterpriseKeyCount:              enterpriseKeys[user.Id],
			SignupMarket:                    attribution.SignupMarket,
			SignupEntryHost:                 attribution.SignupEntryHost,
			DomesticKeyCount:                domesticKeys[user.Id],
			GlobalKeyCount:                  globalKeys[user.Id],
			RelayMaxConcurrent:              max(0, userSetting.RelayMaxConcurrent),
			DefaultRelayMaxConcurrent:       defaultRelayMaxConcurrent,
			ExternalAPIMaxConcurrent:        max(0, userSetting.ExternalAPIMaxConcurrent),
			DefaultExternalAPIMaxConcurrent: defaultExternalAPIMaxConcurrent,
			ExternalAPIImageIPM:             max(0, userSetting.ExternalAPIImageIPM),
			DefaultExternalAPIImageIPM:      defaultExternalAPIImageIPM,
			ExternalAPIRequestRPM:           max(0, userSetting.ExternalAPIRequestRPM),
			DefaultExternalAPIRequestRPM:    defaultExternalAPIRequestRPM,
			ExternalAPIModelLimits:          userModelLimits,
			PaymentRiskExempt:               user.PaymentRiskExempt,
			PaymentRiskResetAt:              user.PaymentRiskResetAt,
		}
		if user.Quota != 0 || user.UsedQuota != 0 || user.RequestCount != 0 || view.DomesticKeyCount > 0 || view.SignupMarket == WalletMarketDomestic {
			view.Markets = append(view.Markets, WalletMarketDomestic)
		}
		if globalWallet.Id != 0 || view.GlobalKeyCount > 0 || view.SignupMarket == WalletMarketGlobal {
			view.Markets = append(view.Markets, WalletMarketGlobal)
		}
		if enterpriseWallet.Id != 0 || view.EnterpriseKeyCount > 0 || view.SignupMarket == WalletMarketEnterprise {
			view.Markets = append(view.Markets, WalletMarketEnterprise)
		}
		views = append(views, view)
	}
	return views, nil
}

type AdminWalletAdjustment struct {
	Id             int    `json:"id"`
	IdempotencyKey string `json:"idempotency_key" gorm:"type:varchar(96);uniqueIndex;not null"`
	UserID         int    `json:"user_id" gorm:"index;not null"`
	Market         string `json:"market" gorm:"type:varchar(16);index;not null"`
	Mode           string `json:"mode" gorm:"type:varchar(16);not null"`
	RequestedQuota int    `json:"requested_quota" gorm:"not null"`
	BeforeQuota    int    `json:"before_quota" gorm:"not null"`
	AfterQuota     int    `json:"after_quota" gorm:"not null"`
	Reason         string `json:"reason" gorm:"type:varchar(255);not null"`
	AdminUserID    int    `json:"admin_user_id" gorm:"index;not null"`
	CreatedAt      int64  `json:"created_at" gorm:"bigint;index;not null"`
}

func AdjustUserWalletByAdmin(userID int, market string, mode string, value int, reason string, adminUserID int, idempotencyKey string) (WalletSnapshot, bool, error) {
	market = strings.ToLower(strings.TrimSpace(market))
	if market != WalletMarketDomestic && market != WalletMarketGlobal && market != WalletMarketEnterprise {
		return WalletSnapshot{}, false, errors.New("invalid wallet adjustment market")
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	reason = strings.TrimSpace(reason)
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if userID <= 0 || adminUserID <= 0 || idempotencyKey == "" || len(idempotencyKey) > 96 {
		return WalletSnapshot{}, false, errors.New("invalid wallet adjustment identity")
	}
	if reason == "" || len([]rune(reason)) > 255 {
		return WalletSnapshot{}, false, errors.New("wallet adjustment reason is required")
	}
	if value < 0 || int64(value) > MaxSingleQuotaIncrease {
		return WalletSnapshot{}, false, errors.New("invalid wallet adjustment value")
	}
	if mode != AdminWalletModeOverride && value == 0 {
		return WalletSnapshot{}, false, errors.New("wallet adjustment value must be positive")
	}
	if mode != AdminWalletModeAdd && mode != AdminWalletModeSubtract && mode != AdminWalletModeOverride {
		return WalletSnapshot{}, false, errors.New("invalid wallet adjustment mode")
	}

	var snapshot WalletSnapshot
	replayed := false
	increased := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing AdminWalletAdjustment
		if err := tx.Where("idempotency_key = ?", idempotencyKey).First(&existing).Error; err == nil {
			if existing.UserID != userID || existing.Market != market {
				return errors.New("idempotency key belongs to another wallet")
			}
			snapshot = WalletSnapshot{UserID: userID, Market: market, Quota: existing.AfterQuota}
			replayed = true
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		before := 0
		if market == WalletMarketDomestic {
			var user User
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "quota", "used_quota", "request_count").First(&user, userID).Error; err != nil {
				return err
			}
			before = user.Quota
			snapshot = WalletSnapshot{UserID: userID, Market: market, UsedQuota: user.UsedQuota, RequestCount: user.RequestCount}
		} else {
			if err := ensureUserWalletWithDB(tx, userID, market); err != nil {
				return err
			}
			var wallet UserWallet
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND market = ?", userID, market).First(&wallet).Error; err != nil {
				return err
			}
			before = wallet.Quota
			snapshot = WalletSnapshot{UserID: userID, Market: market, UsedQuota: wallet.UsedQuota, RequestCount: wallet.RequestCount}
		}

		after := before
		switch mode {
		case AdminWalletModeAdd:
			after = before + value
			if after < before {
				return errors.New("wallet adjustment overflow")
			}
		case AdminWalletModeSubtract:
			if value > before {
				return ErrInsufficientWalletQuota
			}
			after = before - value
		case AdminWalletModeOverride:
			after = value
		}

		if market == WalletMarketDomestic {
			if err := tx.Model(&User{}).Where("id = ?", userID).Update("quota", after).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Model(&UserWallet{}).Where("user_id = ? AND market = ?", userID, market).Update("quota", after).Error; err != nil {
				return err
			}
			if market == WalletMarketEnterprise && common.IsBizCreditsEnabled() {
				if after > before {
					if _, _, lotErr := GrantBizCreditLotWithDB(tx, userID, "", BizCreditLotSourceAdmin, "admin_adj:"+idempotencyKey, int64(after-before), time.Now()); lotErr != nil {
						return lotErr
					}
				} else if after < before {
					if lotErr := ConsumeBizCreditLotsWithDB(tx, userID, int64(before-after), "admin_adj:"+idempotencyKey, time.Now()); lotErr != nil {
						return lotErr
					}
				}
			}
		}

		adjustment := &AdminWalletAdjustment{
			IdempotencyKey: idempotencyKey,
			UserID:         userID,
			Market:         market,
			Mode:           mode,
			RequestedQuota: value,
			BeforeQuota:    before,
			AfterQuota:     after,
			Reason:         reason,
			AdminUserID:    adminUserID,
			CreatedAt:      common.GetTimestamp(),
		}
		if err := tx.Create(adjustment).Error; err != nil {
			return err
		}
		increased = after > before
		snapshot.Quota = after
		return nil
	})
	if err == nil && !replayed && increased {
		if market == WalletMarketDomestic {
			_ = InvalidateUserCache(userID)
		}
		ResetWalletQuotaAlertIfRecovered(userID, market)
	}
	return snapshot, replayed, err
}
