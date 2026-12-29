package model

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	BeefTVMembershipOrderActionSubscribe = "subscribe"
	BeefTVMembershipOrderActionAddSeats  = "add_seats"
)

var (
	ErrBeefTVMembershipOrderNotFound       = errors.New("会员订单不存在")
	ErrBeefTVMembershipOrderStatusInvalid  = errors.New("会员订单状态不可入账")
	ErrBeefTVMembershipOrderAmountMismatch = errors.New("会员订单实付金额与应付金额不一致")
	ErrBeefTVMembershipOrderConflict       = errors.New("当前团队存在未完成的冲突会员订单，请先完成付款或等待原订单过期后再试")
)

const beefTVMembershipOrderPendingGraceSec int64 = 60

func countTeamOccupiedSeatsWithDB(db *gorm.DB, teamID int) (int64, error) {
	return countTeamCloudSyncSeatsWithDB(db, teamID)
}

func hasConflictingPendingTeamOrderWithDB(db *gorm.DB, teamPublicID, action string, nowUnix int64) (bool, error) {
	trimmedTeam := strings.TrimSpace(teamPublicID)
	if trimmedTeam == "" {
		return false, nil
	}
	var count int64
	err := db.Model(&BeefTVMembershipOrder{}).
		Where(
			"team_public_id = ? AND status = ? AND action <> ? AND (expires_at = 0 OR expires_at + ? > ?)",
			trimmedTeam, common.TopUpStatusPending, action, beefTVMembershipOrderPendingGraceSec, nowUnix,
		).Count(&count).Error
	return count > 0, err
}

// BeefTVMembershipOrder records a standalone cash payment order (WeChat Pay Native
// or Alipay Direct) for BeefTV cloud-sync memberships and Studio team seat expansions.
// It is intentionally separated from compute wallet top-ups and NEVER mutates user_wallets.
type BeefTVMembershipOrder struct {
	ID                  int     `json:"id" gorm:"primaryKey;autoIncrement"`
	TradeNo             string  `json:"trade_no" gorm:"type:varchar(48);uniqueIndex;not null"`
	UserID              int     `json:"user_id" gorm:"index;not null"`
	Action              string  `json:"action" gorm:"type:varchar(24);not null"`
	PlanCode            string  `json:"plan_code" gorm:"type:varchar(32);not null"`
	PlanName            string  `json:"plan_name" gorm:"type:varchar(64);not null;default:''"`
	BillingCycle        string  `json:"billing_cycle" gorm:"type:varchar(16);not null"`
	TeamPublicID        string  `json:"team_public_id" gorm:"type:varchar(64);not null;default:''"`
	TeamName            string  `json:"team_name" gorm:"type:varchar(80);not null;default:''"`
	ExtraSeats          int     `json:"extra_seats" gorm:"not null;default:0"`
	AddSeats            int     `json:"add_seats" gorm:"not null;default:0"`
	AmountFen           int64   `json:"amount_fen" gorm:"not null;default:0"`
	Currency            string  `json:"currency" gorm:"type:varchar(8);not null;default:'CNY'"`
	Money               float64 `json:"money" gorm:"not null;default:0"`
	PaymentMethod       string  `json:"payment_method" gorm:"type:varchar(32);not null"`
	Status              string  `json:"status" gorm:"type:varchar(24);index;not null;default:'pending'"`
	ProviderCheckoutID  string  `json:"provider_checkout_id" gorm:"type:varchar(96);not null;default:''"`
	ProviderTradeNo     string  `json:"provider_trade_no" gorm:"type:varchar(96);not null;default:''"`
	CreatedTeamPublicID string  `json:"created_team_public_id" gorm:"type:varchar(64);not null;default:''"`
	MembershipID        int     `json:"membership_id" gorm:"not null;default:0"`
	EntryHost           string  `json:"entry_host" gorm:"type:varchar(128);not null;default:''"`
	ExpiresAt           int64   `json:"expires_at" gorm:"bigint;not null;default:0"`
	CreateTime          int64   `json:"create_time" gorm:"bigint;index;not null;default:0"`
	CompleteTime        int64   `json:"complete_time" gorm:"bigint;not null;default:0"`
	UpdatedAt           int64   `json:"updated_at" gorm:"bigint;not null;default:0"`
}

func (BeefTVMembershipOrder) TableName() string {
	return "beeftv_membership_orders"
}

type BeefTVMembershipOrderQuoteParams struct {
	UserID       int
	Action       string
	PlanCode     string
	BillingCycle string
	TeamPublicID string
	TeamName     string
	ExtraSeats   *int
	AddSeats     int
	Currency     string
}

type BeefTVMembershipOrderQuote struct {
	Action       string
	PlanCode     string
	PlanName     string
	BillingCycle string
	TeamPublicID string
	TeamName     string
	ExtraSeats   int
	AddSeats     int
	AmountFen    int64
	Currency     string
	Description  string
}

func normalizeMembershipOrderCurrency(raw string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if c == "" {
		return "CNY", nil
	}
	if c == "CNY" || c == "USD" {
		return c, nil
	}
	return "", fmt.Errorf("%w: unsupported currency %q", ErrBeefTVInvalidInput, raw)
}

func paymentMethodDisplayCN(method string) string {
	switch strings.TrimSpace(method) {
	case "wechat_native":
		return "微信支付"
	case "alipay_direct":
		return "支付宝"
	case "anyway_card":
		return "Anyway Card"
	default:
		return "在线支付"
	}
}

func billingCycleDisplayEN(cycle string) string {
	if cycle == BeefTVBillingCycleYearly {
		return "Yearly"
	}
	return "Monthly"
}

func billingCycleDisplayCN(cycle string) string {
	if cycle == BeefTVBillingCycleYearly {
		return "按年"
	}
	return "按月"
}

// PrepareBeefTVMembershipOrderQuote validates permissions, seats, and pricing
// against the authoritative DB plan table before creating any external payment order.
func PrepareBeefTVMembershipOrderQuote(params BeefTVMembershipOrderQuoteParams, now time.Time) (*BeefTVMembershipOrderQuote, error) {
	if params.UserID <= 0 {
		return nil, fmt.Errorf("%w: 无效用户", ErrBeefTVInvalidInput)
	}
	currency, err := normalizeMembershipOrderCurrency(params.Currency)
	if err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	action := strings.ToLower(strings.TrimSpace(params.Action))
	if action == "" {
		action = BeefTVMembershipOrderActionSubscribe
	}

	switch action {
	case BeefTVMembershipOrderActionSubscribe:
		cycle := strings.ToLower(strings.TrimSpace(params.BillingCycle))
		if _, err := billingCycleDurationSeconds(cycle); err != nil {
			return nil, err
		}
		planCode := strings.ToLower(strings.TrimSpace(params.PlanCode))
		if planCode == BeefTVPlanFree {
			return nil, ErrBeefTVPlanNotPurchasable
		}
		plan, err := GetBeefTVMembershipPlanByCodeWithDB(DB, planCode)
		if err != nil {
			return nil, err
		}
		if !plan.Enabled {
			return nil, ErrBeefTVPlanNotFound
		}

		var ownerType string
		var ownerID int
		teamPublicID := strings.TrimSpace(params.TeamPublicID)
		teamName := strings.TrimSpace(params.TeamName)

		if plan.Scope == BeefTVMembershipScopeTeam {
			ownerType = BeefTVMembershipOwnerTeam
			if teamPublicID != "" {
				team, tErr := GetBeefTVTeamByPublicID(teamPublicID)
				if tErr != nil {
					return nil, tErr
				}
				if team.OwnerUserID != params.UserID {
					return nil, ErrBeefTVTeamPermissionDenied
				}
				if team.Status != BeefTVTeamStatusActive {
					return nil, ErrBeefTVTeamInactive
				}
				ownerID = team.ID
				teamName = team.Name
			} else {
				if teamName != "" && len([]rune(teamName)) > 60 {
					return nil, ErrBeefTVTeamInvalidName
				}
				ownedCount, cErr := countUserOwnedActiveTeamsWithDB(DB, params.UserID)
				if cErr != nil {
					return nil, cErr
				}
				if int(ownedCount) >= BeefTVUserMaxOwnedTeams {
					return nil, ErrBeefTVUserOwnedTeamCapReached
				}
			}
		} else {
			ownerType = BeefTVMembershipOwnerUser
			ownerID = params.UserID
			teamPublicID = ""
			teamName = ""
		}

		extraSeats := 0
		if plan.Scope == BeefTVMembershipScopeTeam {
			var current BeefTVMembership
			hasCurrent := false
			if ownerID > 0 {
				if findErr := DB.Where(
					"owner_type = ? AND owner_id = ? AND plan_code = ? AND status NOT IN ?",
					ownerType, ownerID, plan.Code, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded},
				).Order("current_period_end DESC, id DESC").First(&current).Error; findErr == nil {
					hasCurrent = true
				} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
					return nil, findErr
				}
			}
			if hasCurrent && current.CurrentPeriodEnd > nowUnix {
				if params.ExtraSeats == nil {
					extraSeats = current.ExtraSeats
				} else if *params.ExtraSeats != current.ExtraSeats {
					return nil, fmt.Errorf("%w：当前套餐仍在有效期内，续费须保持现有 %d 个额外席位；如需扩容请使用「增购席位」", ErrBeefTVInvalidSeatCount, current.ExtraSeats)
				} else {
					extraSeats = *params.ExtraSeats
				}
			} else if params.ExtraSeats != nil {
				if *params.ExtraSeats < 0 {
					return nil, ErrBeefTVInvalidSeatCount
				}
				extraSeats = *params.ExtraSeats
			}
			if plan.MaxSeats > 0 && plan.IncludedSeats+extraSeats > plan.MaxSeats {
				return nil, fmt.Errorf("%w: 最多支持 %d 个席位", ErrBeefTVInvalidSeatCount, plan.MaxSeats)
			}
			if ownerID > 0 {
				seatUsed, sErr := countTeamOccupiedSeatsWithDB(DB, ownerID)
				if sErr != nil {
					return nil, sErr
				}
				if plan.IncludedSeats+extraSeats < int(seatUsed) {
					return nil, fmt.Errorf("%w：当前团队已分配 %d 个云同步席位，总席位不能低于已分配席位数", ErrBeefTVTeamSeatFull, seatUsed)
				}
				conflict, cErr := hasConflictingPendingTeamOrderWithDB(DB, teamPublicID, BeefTVMembershipOrderActionSubscribe, nowUnix)
				if cErr != nil {
					return nil, cErr
				}
				if conflict {
					return nil, ErrBeefTVMembershipOrderConflict
				}
			}
		}

		priceMinor, err := computeSubscriptionPriceMinor(plan, cycle, extraSeats, currency)
		if err != nil {
			return nil, err
		}
		if priceMinor <= 0 {
			return nil, ErrBeefTVPlanNotPurchasable
		}

		var desc string
		if currency == "USD" {
			desc = fmt.Sprintf("BeefTV %s (%s)", plan.Name, billingCycleDisplayEN(cycle))
			if plan.Scope == BeefTVMembershipScopeTeam && extraSeats > 0 {
				desc = fmt.Sprintf("BeefTV %s (%s, %d seats)", plan.Name, billingCycleDisplayEN(cycle), plan.IncludedSeats+extraSeats)
			}
		} else {
			desc = fmt.Sprintf("BeefTV %s（%s）", plan.Name, billingCycleDisplayCN(cycle))
			if plan.Scope == BeefTVMembershipScopeTeam && extraSeats > 0 {
				desc = fmt.Sprintf("BeefTV %s（%s·含%d席）", plan.Name, billingCycleDisplayCN(cycle), plan.IncludedSeats+extraSeats)
			}
		}
		return &BeefTVMembershipOrderQuote{
			Action:       BeefTVMembershipOrderActionSubscribe,
			PlanCode:     plan.Code,
			PlanName:     plan.Name,
			BillingCycle: cycle,
			TeamPublicID: teamPublicID,
			TeamName:     truncateBeefTVRunes(teamName, 60),
			ExtraSeats:   extraSeats,
			AddSeats:     0,
			AmountFen:    priceMinor,
			Currency:     currency,
			Description:  truncateBeefTVRunes(desc, 120),
		}, nil

	case BeefTVMembershipOrderActionAddSeats:
		teamPublicID := strings.TrimSpace(params.TeamPublicID)
		if teamPublicID == "" {
			return nil, ErrBeefTVTeamNotFound
		}
		if params.AddSeats <= 0 || params.AddSeats > 100 {
			return nil, ErrBeefTVInvalidSeatCount
		}
		team, err := GetBeefTVTeamByPublicID(teamPublicID)
		if err != nil {
			return nil, err
		}
		if team.OwnerUserID != params.UserID {
			return nil, ErrBeefTVTeamPermissionDenied
		}
		if team.Status != BeefTVTeamStatusActive {
			return nil, ErrBeefTVTeamInactive
		}
		var membership BeefTVMembership
		if err := DB.Where(
			"owner_type = ? AND owner_id = ? AND status NOT IN ?",
			BeefTVMembershipOwnerTeam, team.ID, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded},
		).Order("current_period_end DESC, id DESC").First(&membership).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrBeefTVStudioRequired
			}
			return nil, err
		}
		if effectiveMembershipStatus(&membership, nowUnix) != BeefTVMembershipStatusActive {
			return nil, ErrBeefTVStudioRequired
		}
		plan, err := GetBeefTVMembershipPlanByCodeWithDB(DB, membership.PlanCode)
		if err != nil {
			return nil, err
		}
		nextSeats := membership.SeatLimit + params.AddSeats
		if plan.MaxSeats > 0 && nextSeats > plan.MaxSeats {
			return nil, fmt.Errorf("%w: 最多支持 %d 个席位", ErrBeefTVInvalidSeatCount, plan.MaxSeats)
		}
		conflict, cErr := hasConflictingPendingTeamOrderWithDB(DB, team.PublicID, BeefTVMembershipOrderActionAddSeats, nowUnix)
		if cErr != nil {
			return nil, cErr
		}
		if conflict {
			return nil, ErrBeefTVMembershipOrderConflict
		}
		priceMinor := ComputeSeatExpansionPriceMinor(plan, membership.BillingCycle, params.AddSeats, nowUnix, membership.CurrentPeriodEnd, currency)
		if priceMinor <= 0 {
			return nil, fmt.Errorf("%w: 当前无可计费扩容周期，请先续费团队套餐", ErrBeefTVInvalidInput)
		}
		desc := fmt.Sprintf("BeefTV %s 增购 %d 席位", plan.Name, params.AddSeats)
		if currency == "USD" {
			desc = fmt.Sprintf("BeefTV %s +%d seats", plan.Name, params.AddSeats)
		}
		return &BeefTVMembershipOrderQuote{
			Action:       BeefTVMembershipOrderActionAddSeats,
			PlanCode:     plan.Code,
			PlanName:     plan.Name,
			BillingCycle: membership.BillingCycle,
			TeamPublicID: team.PublicID,
			TeamName:     team.Name,
			ExtraSeats:   membership.ExtraSeats,
			AddSeats:     params.AddSeats,
			AmountFen:    priceMinor,
			Currency:     currency,
			Description:  truncateBeefTVRunes(desc, 120),
		}, nil

	default:
		return nil, fmt.Errorf("%w: 不支持的会员订单类型", ErrBeefTVInvalidInput)
	}
}

func CreateBeefTVMembershipOrder(order *BeefTVMembershipOrder) error {
	if order == nil {
		return errors.New("nil membership order")
	}
	teamPublicID := strings.TrimSpace(order.TeamPublicID)
	if teamPublicID == "" {
		return DB.Create(order).Error
	}
	nowUnix := order.CreateTime
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var lockedTeam BeefTVTeam
		if err := forUpdateTx(tx).Where("public_id = ?", teamPublicID).First(&lockedTeam).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamNotFound
			}
			return err
		}
		conflict, err := hasConflictingPendingTeamOrderWithDB(tx, teamPublicID, order.Action, nowUnix)
		if err != nil {
			return err
		}
		if conflict {
			return ErrBeefTVMembershipOrderConflict
		}
		return tx.Create(order).Error
	})
}

func CountRecentPendingBeefTVMembershipOrders(userID int, sinceUnix int64) (int64, error) {
	nowUnix := time.Now().Unix()
	var count int64
	err := DB.Model(&BeefTVMembershipOrder{}).
		Where(
			"user_id = ? AND status = ? AND create_time >= ? AND (expires_at = 0 OR expires_at + ? > ?)",
			userID, common.TopUpStatusPending, sinceUnix, beefTVMembershipOrderPendingGraceSec, nowUnix,
		).
		Count(&count).Error
	return count, err
}

func FindBeefTVMembershipOrderByTradeNo(tradeNo string) (*BeefTVMembershipOrder, error) {
	trimmed := strings.TrimSpace(tradeNo)
	if trimmed == "" {
		return nil, nil
	}
	var order BeefTVMembershipOrder
	err := DB.Where("trade_no = ?", trimmed).First(&order).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &order, nil
}

func ListUserBeefTVMembershipOrders(userID int, limit int) ([]BeefTVMembershipOrder, error) {
	return ListUserBeefTVMembershipOrdersForCurrency(userID, limit, "")
}

func ListUserBeefTVMembershipOrdersForCurrency(userID int, limit int, currency string) ([]BeefTVMembershipOrder, error) {
	if userID <= 0 {
		return []BeefTVMembershipOrder{}, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 15
	}
	q := DB.Where("user_id = ?", userID)
	if normCur := strings.ToUpper(strings.TrimSpace(currency)); normCur == "USD" {
		q = q.Where("UPPER(TRIM(currency)) = 'USD'")
	} else if normCur == "CNY" {
		q = q.Where("COALESCE(NULLIF(UPPER(TRIM(currency)), ''), 'CNY') = 'CNY'")
	}
	var orders []BeefTVMembershipOrder
	err := q.Order("create_time DESC, id DESC").
		Limit(limit).
		Find(&orders).Error
	return orders, err
}

func ExpireBeefTVMembershipOrder(tradeNo string, nowUnix int64) error {
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	return DB.Model(&BeefTVMembershipOrder{}).
		Where("trade_no = ? AND status = ?", strings.TrimSpace(tradeNo), common.TopUpStatusPending).
		Updates(map[string]any{
			"status":     common.TopUpStatusExpired,
			"updated_at": nowUnix,
		}).Error
}

func MarkBeefTVMembershipOrderFailed(tradeNo string, nowUnix int64) error {
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	return DB.Model(&BeefTVMembershipOrder{}).
		Where("trade_no = ? AND status = ?", strings.TrimSpace(tradeNo), common.TopUpStatusPending).
		Updates(map[string]any{
			"status":     common.TopUpStatusFailed,
			"updated_at": nowUnix,
		}).Error
}

func SetBeefTVMembershipOrderProviderCheckoutID(tradeNo, checkoutID string) error {
	trimmedTradeNo := strings.TrimSpace(tradeNo)
	trimmedCheckoutID := strings.TrimSpace(checkoutID)
	if trimmedTradeNo == "" || trimmedCheckoutID == "" {
		return ErrBeefTVInvalidInput
	}
	res := DB.Model(&BeefTVMembershipOrder{}).
		Where("trade_no = ? AND (provider_checkout_id = '' OR provider_checkout_id = ?)", trimmedTradeNo, trimmedCheckoutID).
		Updates(map[string]any{
			"provider_checkout_id": trimmedCheckoutID,
			"updated_at":           time.Now().Unix(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		var current BeefTVMembershipOrder
		if err := DB.Select("provider_checkout_id").Where("trade_no = ?", trimmedTradeNo).First(&current).Error; err != nil {
			return err
		}
		if current.ProviderCheckoutID != trimmedCheckoutID {
			return ErrBeefTVMembershipOrderConflict
		}
	}
	return nil
}

// CompleteBeefTVMembershipOrder atomically verifies paidFen == order.AmountFen,
// activates/renews the target membership or expands Studio seats, and marks the
// order succeeded. It NEVER reads or mutates compute wallet balances.
func CompleteBeefTVMembershipOrder(tradeNo, providerTradeNo string, paidFen int64, now time.Time) (*BeefTVMembershipOrder, *BeefTVSubscribeResult, bool, error) {
	trimmedTradeNo := strings.TrimSpace(tradeNo)
	if trimmedTradeNo == "" {
		return nil, nil, false, ErrBeefTVMembershipOrderNotFound
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()

	var finalOrder BeefTVMembershipOrder
	var finalResult *BeefTVSubscribeResult
	transitioned := false

	err := DB.Transaction(func(tx *gorm.DB) error {
		var order BeefTVMembershipOrder
		if err := forUpdateTx(tx).Where("trade_no = ?", trimmedTradeNo).First(&order).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVMembershipOrderNotFound
			}
			return err
		}
		if order.Status == common.TopUpStatusSuccess {
			finalOrder = order
			transitioned = false
			return nil
		}
		if order.Status != common.TopUpStatusPending {
			return fmt.Errorf("%w: status=%s", ErrBeefTVMembershipOrderStatusInvalid, order.Status)
		}
		if paidFen != order.AmountFen || order.AmountFen <= 0 {
			return fmt.Errorf("%w: expected=%d paid=%d", ErrBeefTVMembershipOrderAmountMismatch, order.AmountFen, paidFen)
		}

		// Lock user in canonical order (User -> Team -> Membership).
		var user User
		if err := forUpdateTx(tx).Select("id", "display_name", "username").First(&user, order.UserID).Error; err != nil {
			return err
		}

		methodLabel := paymentMethodDisplayCN(order.PaymentMethod)
		orderCurrency := strings.ToUpper(strings.TrimSpace(order.Currency))
		if orderCurrency == "" {
			orderCurrency = "CNY"
		}
		paidAmountLabel := fmt.Sprintf("¥%.2f", float64(order.AmountFen)/100.0)
		if orderCurrency == "USD" {
			paidAmountLabel = fmt.Sprintf("$%.2f", float64(order.AmountFen)/100.0)
		}
		reqID := order.TradeNo

		switch order.Action {
		case BeefTVMembershipOrderActionSubscribe:
			plan, pErr := GetBeefTVMembershipPlanByCodeWithDB(tx, order.PlanCode)
			if pErr != nil {
				return pErr
			}
			durationSec, dErr := billingCycleDurationSeconds(order.BillingCycle)
			if dErr != nil {
				return dErr
			}
			var ownerType string
			var ownerID int
			var team *BeefTVTeam
			if plan.Scope == BeefTVMembershipScopeTeam {
				ownerType = BeefTVMembershipOwnerTeam
				if strings.TrimSpace(order.TeamPublicID) != "" {
					var lockedTeam BeefTVTeam
					if tErr := forUpdateTx(tx).Where("public_id = ?", strings.TrimSpace(order.TeamPublicID)).First(&lockedTeam).Error; tErr != nil {
						return tErr
					}
					if lockedTeam.OwnerUserID != order.UserID {
						return ErrBeefTVTeamPermissionDenied
					}
					if lockedTeam.Status != BeefTVTeamStatusActive {
						return ErrBeefTVTeamInactive
					}
					team = &lockedTeam
					ownerID = lockedTeam.ID
				} else {
					name := strings.TrimSpace(order.TeamName)
					if name == "" {
						label := strings.TrimSpace(user.DisplayName)
						if label == "" {
							label = strings.TrimSpace(user.Username)
						}
						if label != "" {
							name = truncateBeefTVRunes(label, 55) + " 的团队"
						} else {
							name = "我的团队"
						}
					}
					createdTeam, cErr := createBeefTVTeamWithDB(tx, order.UserID, name, nowUnix)
					if cErr != nil {
						return cErr
					}
					team = createdTeam
					ownerID = createdTeam.ID
				}
			} else {
				ownerType = BeefTVMembershipOwnerUser
				ownerID = order.UserID
			}

			var current BeefTVMembership
			hasCurrent := false
			if findErr := forUpdateTx(tx).
				Where("owner_type = ? AND owner_id = ? AND plan_code = ? AND status NOT IN ?",
					ownerType, ownerID, plan.Code, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded}).
				Order("current_period_end DESC, id DESC").
				First(&current).Error; findErr == nil {
				hasCurrent = true
			} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}

			periodStart := nowUnix
			periodEnd := nowUnix + durationSec
			if hasCurrent && current.CurrentPeriodEnd > nowUnix {
				periodStart = current.CurrentPeriodStart
				if periodStart <= 0 {
					periodStart = nowUnix
				}
				periodEnd = current.CurrentPeriodEnd + durationSec
			}

			extraSeats := 0
			if plan.Scope == BeefTVMembershipScopeTeam {
				extraSeats = order.ExtraSeats
				if extraSeats < 0 {
					return ErrBeefTVInvalidSeatCount
				}
				// Re-verify TOCTOU seat invariant: never silently grant unpaid extra seats
				// when an active team's paid extra_seats changed between checkout and settlement.
				if hasCurrent && current.CurrentPeriodEnd > nowUnix && current.ExtraSeats != extraSeats {
					return fmt.Errorf("%w：结算时团队额外席位已变更（下单 %d，当前 %d），请联系管理员核对处理", ErrBeefTVMembershipOrderConflict, extraSeats, current.ExtraSeats)
				}
				if plan.MaxSeats > 0 && plan.IncludedSeats+extraSeats > plan.MaxSeats {
					return fmt.Errorf("%w: 最多支持 %d 个席位", ErrBeefTVInvalidSeatCount, plan.MaxSeats)
				}
				if ownerID > 0 {
					seatUsed, sErr := countTeamOccupiedSeatsWithDB(tx, ownerID)
					if sErr != nil {
						return sErr
					}
					if plan.IncludedSeats+extraSeats < int(seatUsed) {
						return fmt.Errorf("%w：当前团队已分配 %d 个云同步席位，总席位不能低于已分配席位数", ErrBeefTVTeamSeatFull, seatUsed)
					}
				}
			}

			if hasCurrent {
				if err := tx.Model(&BeefTVMembership{}).
					Where("id = ?", current.ID).
					Updates(map[string]any{
						"status":     BeefTVMembershipStatusSuperseded,
						"updated_at": nowUnix,
					}).Error; err != nil {
					return err
				}
			}

			seatLimit := plan.IncludedSeats + extraSeats
			graceUntil := periodEnd + int64(BeefTVMembershipGraceDays)*86400
			actionLabel := "开通"
			if hasCurrent {
				actionLabel = "续费"
			}
			saved := BeefTVMembership{
				OwnerType:            ownerType,
				OwnerID:              ownerID,
				PlanCode:             plan.Code,
				BillingCycle:         order.BillingCycle,
				Status:               BeefTVMembershipStatusActive,
				SeatLimit:            seatLimit,
				ExtraSeats:           extraSeats,
				StorageLimitBytes:    plan.StorageLimitBytes,
				MonthlyDownloadBytes: plan.MonthlyDownloadBytes,
				VersionHistoryDays:   plan.VersionHistoryDays,
				CurrentPeriodStart:   periodStart,
				CurrentPeriodEnd:     periodEnd,
				GraceUntil:           graceUntil,
				Source:               order.PaymentMethod,
				PaidQuota:            0,
				RequestID:            &reqID,
				Note:                 truncateBeefTVRunes(fmt.Sprintf("%s%s %s（%s，实付 %s）", methodLabel, actionLabel, plan.Name, billingCycleDisplayCN(order.BillingCycle), paidAmountLabel), 255),
				CreatedAt:            nowUnix,
				UpdatedAt:            nowUnix,
			}
			if err := tx.Create(&saved).Error; err != nil {
				return err
			}
			if ownerType == BeefTVMembershipOwnerTeam {
				if err := ensureTeamCloudSyncOwnerSeatWithDB(tx, ownerID, nowUnix); err != nil {
					return err
				}
			}

			order.MembershipID = saved.ID
			if team != nil {
				order.CreatedTeamPublicID = team.PublicID
				if order.TeamPublicID == "" {
					order.TeamPublicID = team.PublicID
				}
				order.TeamName = team.Name
			}
			finalResult = &BeefTVSubscribeResult{
				Membership: &saved,
				Team:       team,
				PaidFen:    order.AmountFen,
				PaidQuota:  0,
			}

		case BeefTVMembershipOrderActionAddSeats:
			var team BeefTVTeam
			if err := forUpdateTx(tx).Where("public_id = ?", strings.TrimSpace(order.TeamPublicID)).First(&team).Error; err != nil {
				return err
			}
			if team.OwnerUserID != order.UserID {
				return ErrBeefTVTeamPermissionDenied
			}
			if team.Status != BeefTVTeamStatusActive {
				return ErrBeefTVTeamInactive
			}
			var membership BeefTVMembership
			if err := forUpdateTx(tx).
				Where("owner_type = ? AND owner_id = ? AND status NOT IN ?",
					BeefTVMembershipOwnerTeam, team.ID, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded}).
				Order("current_period_end DESC, id DESC").
				First(&membership).Error; err != nil {
				return err
			}
			if effectiveMembershipStatus(&membership, nowUnix) != BeefTVMembershipStatusActive {
				return ErrBeefTVStudioRequired
			}
			plan, pErr := GetBeefTVMembershipPlanByCodeWithDB(tx, membership.PlanCode)
			if pErr != nil {
				return pErr
			}
			nextSeats := membership.SeatLimit + order.AddSeats
			if plan.MaxSeats > 0 && nextSeats > plan.MaxSeats {
				return fmt.Errorf("%w: 最多支持 %d 个席位", ErrBeefTVInvalidSeatCount, plan.MaxSeats)
			}
			membership.SeatLimit = nextSeats
			membership.ExtraSeats += order.AddSeats
			membership.UpdatedAt = nowUnix
			if err := tx.Save(&membership).Error; err != nil {
				return err
			}
			seatLedger := BeefTVTeamWalletLedger{
				TeamID:       team.ID,
				ActorUserID:  order.UserID,
				EntryType:    "seat_upgrade",
				DeltaQuota:   0,
				BalanceAfter: team.Quota,
				RequestID:    &reqID,
				Note:         truncateBeefTVRunes(fmt.Sprintf("%s增购 %d 个席位（总席位 %d，实付 %s）", methodLabel, order.AddSeats, nextSeats, paidAmountLabel), 255),
				CreatedAt:    nowUnix,
			}
			if err := tx.Create(&seatLedger).Error; err != nil {
				return err
			}
			order.MembershipID = membership.ID
			order.CreatedTeamPublicID = team.PublicID
			finalResult = &BeefTVSubscribeResult{
				Membership: &membership,
				Team:       &team,
				PaidFen:    order.AmountFen,
				PaidQuota:  0,
			}

		default:
			return fmt.Errorf("%w: 未知会员订单类型 %s", ErrBeefTVInvalidInput, order.Action)
		}

		order.Status = common.TopUpStatusSuccess
		order.ProviderTradeNo = strings.TrimSpace(providerTradeNo)
		order.CompleteTime = nowUnix
		order.UpdatedAt = nowUnix
		upd := tx.Model(&BeefTVMembershipOrder{}).
			Where("id = ? AND status = ?", order.ID, common.TopUpStatusPending).
			Updates(map[string]any{
				"status":                 order.Status,
				"provider_trade_no":      order.ProviderTradeNo,
				"membership_id":          order.MembershipID,
				"created_team_public_id": order.CreatedTeamPublicID,
				"team_public_id":         order.TeamPublicID,
				"team_name":              order.TeamName,
				"complete_time":          order.CompleteTime,
				"updated_at":             order.UpdatedAt,
			})
		if upd.Error != nil {
			return upd.Error
		}
		if upd.RowsAffected != 1 {
			return ErrBeefTVMembershipOrderStatusInvalid
		}
		finalOrder = order
		transitioned = true
		return nil
	})
	if err != nil {
		return nil, nil, false, err
	}
	return &finalOrder, finalResult, transitioned, nil
}

// SumSuccessfulBeefTVMembershipOrdersBetween returns count, paid CNY/USD cash, and
// plan breakdown of settled BeefTV standalone membership / seat-expansion orders
// in [start, end] (by complete_time). These orders never write to top_ups.
func SumSuccessfulBeefTVMembershipOrdersBetween(start, end int64) (SubscriptionOrdersSummary, error) {
	return sumSuccessfulBeefTVMembershipOrders(nil, start, end, "")
}

// SumSuccessfulBeefTVMembershipOrdersForCurrencyBetween scopes settled BeefTV
// membership orders to one currency ("CNY" or "USD").
func SumSuccessfulBeefTVMembershipOrdersForCurrencyBetween(start, end int64, currency string) (SubscriptionOrdersSummary, error) {
	return sumSuccessfulBeefTVMembershipOrders(nil, start, end, currency)
}

// SumSuccessfulBeefTVMembershipOrdersForUsersBetween scopes settled BeefTV
// membership orders to the given user IDs.
func SumSuccessfulBeefTVMembershipOrdersForUsersBetween(userIDs []int, start, end int64) (SubscriptionOrdersSummary, error) {
	if len(userIDs) == 0 {
		return SubscriptionOrdersSummary{}, nil
	}
	return sumSuccessfulBeefTVMembershipOrders(userIDs, start, end, "")
}

// SumSuccessfulBeefTVMembershipOrdersForUsersCurrencyBetween scopes settled BeefTV
// membership orders for specific users to a single currency ("CNY" or "USD").
func SumSuccessfulBeefTVMembershipOrdersForUsersCurrencyBetween(userIDs []int, start, end int64, currency string) (SubscriptionOrdersSummary, error) {
	if len(userIDs) == 0 {
		return SubscriptionOrdersSummary{}, nil
	}
	return sumSuccessfulBeefTVMembershipOrders(userIDs, start, end, currency)
}

func beefTVMembershipOrderSummaryTitle(action, planName, planCode string) string {
	base := strings.TrimSpace(planName)
	if base == "" {
		base = strings.TrimSpace(planCode)
	}
	if strings.TrimSpace(action) == BeefTVMembershipOrderActionAddSeats {
		if base == "" {
			return "团队增购席位"
		}
		return base + " · 增购席位"
	}
	if base == "" {
		return "BeefTV 会员"
	}
	return base
}

func sumSuccessfulBeefTVMembershipOrders(userIDs []int, start, end int64, currencyFilter string) (SubscriptionOrdersSummary, error) {
	if DB == nil || !DB.Migrator().HasTable(&BeefTVMembershipOrder{}) {
		return SubscriptionOrdersSummary{}, nil
	}
	type aggRow struct {
		Action     string
		PlanCode   string
		PlanName   string
		Currency   string
		Count      int64
		TotalMinor int64
	}
	q := DB.Model(&BeefTVMembershipOrder{}).Where("status = ?", common.TopUpStatusSuccess)
	if normCur := strings.ToUpper(strings.TrimSpace(currencyFilter)); normCur == "USD" {
		q = q.Where("UPPER(TRIM(currency)) = 'USD'")
	} else if normCur == "CNY" {
		q = q.Where("COALESCE(NULLIF(UPPER(TRIM(currency)), ''), 'CNY') = 'CNY'")
	}
	if len(userIDs) > 0 {
		q = q.Where("user_id IN ?", userIDs)
	}
	if start > 0 {
		q = q.Where("complete_time >= ?", start)
	}
	if end > 0 {
		q = q.Where("complete_time <= ?", end)
	}
	var rows []aggRow
	if err := q.Select("action, plan_code, plan_name, COALESCE(NULLIF(UPPER(TRIM(currency)), ''), 'CNY') AS currency, COUNT(*) AS count, COALESCE(SUM(amount_fen), 0) AS total_minor").
		Group("action, plan_code, plan_name, COALESCE(NULLIF(UPPER(TRIM(currency)), ''), 'CNY')").
		Scan(&rows).Error; err != nil {
		return SubscriptionOrdersSummary{}, err
	}
	var totalCount int64
	var totalFen int64
	var totalUSDCents int64
	byTitle := make(map[string]int64, len(rows))
	for _, r := range rows {
		totalCount += r.Count
		if r.Currency == "USD" {
			totalUSDCents += r.TotalMinor
		} else {
			totalFen += r.TotalMinor
		}
		title := beefTVMembershipOrderSummaryTitle(r.Action, r.PlanName, r.PlanCode)
		byTitle[title] += r.Count
	}
	plans := make([]SubscriptionPlanSalesSummary, 0, len(byTitle))
	for title, cnt := range byTitle {
		plans = append(plans, SubscriptionPlanSalesSummary{
			PlanId:    0,
			PlanTitle: title,
			Count:     cnt,
		})
	}
	sort.Slice(plans, func(i, j int) bool {
		if plans[i].Count != plans[j].Count {
			return plans[i].Count > plans[j].Count
		}
		return plans[i].PlanTitle < plans[j].PlanTitle
	})
	return SubscriptionOrdersSummary{
		Count:    totalCount,
		MoneyCNY: float64(totalFen) / 100.0,
		MoneyUSD: float64(totalUSDCents) / 100.0,
		Plans:    plans,
	}, nil
}

// MergeSubscriptionOrdersSummary combines legacy domestic subscription summaries
// with BeefTV standalone membership order summaries without mutating inputs.
func MergeSubscriptionOrdersSummary(a, b SubscriptionOrdersSummary) SubscriptionOrdersSummary {
	if a.Count == 0 && a.MoneyCNY == 0 && a.MoneyUSD == 0 && len(a.Plans) == 0 {
		return b
	}
	if b.Count == 0 && b.MoneyCNY == 0 && b.MoneyUSD == 0 && len(b.Plans) == 0 {
		return a
	}
	type planKey struct {
		id    int
		title string
	}
	mergedMap := make(map[planKey]SubscriptionPlanSalesSummary, len(a.Plans)+len(b.Plans))
	for _, list := range [][]SubscriptionPlanSalesSummary{a.Plans, b.Plans} {
		for _, p := range list {
			k := planKey{id: p.PlanId, title: p.PlanTitle}
			existing := mergedMap[k]
			existing.PlanId = p.PlanId
			existing.PlanTitle = p.PlanTitle
			existing.Count += p.Count
			mergedMap[k] = existing
		}
	}
	plans := make([]SubscriptionPlanSalesSummary, 0, len(mergedMap))
	for _, p := range mergedMap {
		plans = append(plans, p)
	}
	sort.Slice(plans, func(i, j int) bool {
		if plans[i].Count != plans[j].Count {
			return plans[i].Count > plans[j].Count
		}
		return plans[i].PlanTitle < plans[j].PlanTitle
	})
	return SubscriptionOrdersSummary{
		Count:    a.Count + b.Count,
		MoneyCNY: a.MoneyCNY + b.MoneyCNY,
		MoneyUSD: a.MoneyUSD + b.MoneyUSD,
		Plans:    plans,
	}
}
