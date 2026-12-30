package controller

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	beefTVActivityTabUsage  = "usage"
	beefTVActivityTabTopUps = "topups"
	beefTVActivityTabLots   = "lots"
	maxBeefTVActivityPage   = 1000
)

type beefTVActivityUsageItem struct {
	Id        int    `json:"id"`
	CreatedAt int64  `json:"created_at"`
	Kind      string `json:"kind"`
	ModelName string `json:"model_name,omitempty"`
	Summary   string `json:"summary"`
	Quota     int64  `json:"quota"`
	AmountCNY string `json:"amount_cny"`
	AmountUSD string `json:"amount_usd,omitempty"`
	Credits   int64  `json:"credits"`
}

type beefTVActivityTopUpItem struct {
	Id              int    `json:"id"`
	TradeNo         string `json:"trade_no"`
	PaymentMethod   string `json:"payment_method"`
	PaymentCurrency string `json:"payment_currency,omitempty"`
	PaymentAmount   string `json:"payment_amount,omitempty"`
	Status          string `json:"status"`
	AmountCNY       string `json:"amount_cny"`
	CreditCNY       string `json:"credit_cny"`
	AmountUSD       string `json:"amount_usd,omitempty"`
	CreditUSD       string `json:"credit_usd,omitempty"`
	Credits         int64  `json:"credits"`
	CreatedAt       int64  `json:"created_at"`
	CompletedAt     int64  `json:"completed_at,omitempty"`
}

type beefTVActivityLotItem struct {
	Id               int64  `json:"id"`
	SourceType       string `json:"source_type"`
	TotalCredits     int64  `json:"total_credits"`
	RemainingCredits int64  `json:"remaining_credits"`
	ExpiredCredits   int64  `json:"expired_credits"`
	ExpiresAt        int64  `json:"expires_at"`
	Status           string `json:"status"`
	CreatedAt        int64  `json:"created_at"`
}

func parsePageSizeQuery(c *gin.Context, fallback, max int) int {
	raw := strings.TrimSpace(c.Query("page_size"))
	if raw == "" {
		raw = strings.TrimSpace(c.Query("pageSize"))
	}
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 1 || v > max {
		return fallback
	}
	return v
}

func quotaToCNYFixed(quota int64) string {
	if common.QuotaPerUnit <= 0 {
		return "0.00"
	}
	return decimal.NewFromInt(quota).
		Div(decimal.NewFromFloat(common.QuotaPerUnit)).
		StringFixed(2)
}

func activityQuotaToCredits(quota int64) int64 {
	if !common.IsBizCreditsEnabled() || quota == 0 {
		return 0
	}
	if quota < 0 {
		return -common.QuotaToBizCredits(-quota)
	}
	return common.QuotaToBizCredits(quota)
}

func activityUsageKind(logType int) string {
	switch logType {
	case model.LogTypeConsume:
		return "consume"
	case model.LogTypeTopup:
		return "topup"
	case model.LogTypeRefund:
		return "refund"
	case model.LogTypeError:
		return "error"
	default:
		return "system"
	}
}

func redactActivityUsageSummary(entry *model.Log) string {
	return redactActivityUsageSummaryForSite(entry, false)
}

func redactActivityUsageSummaryForSite(entry *model.Log, isGlobal bool) string {
	if entry == nil {
		return ""
	}
	if entry.Type == model.LogTypeError {
		if entry.Other != "" {
			var other map[string]any
			if err := json.Unmarshal([]byte(entry.Other), &other); err == nil {
				if msg, ok := other[model.LogOtherUserMessage].(string); ok && strings.TrimSpace(msg) != "" {
					trimmed := strings.TrimSpace(msg)
					if isGlobal && containsHan(trimmed) {
						return "Request failed"
					}
					return trimmed
				}
			}
		}
		if isGlobal {
			return "Request failed"
		}
		return "请求未成功"
	}
	if isGlobal {
		switch entry.Type {
		case model.LogTypeConsume:
			if strings.TrimSpace(entry.ModelName) != "" {
				return "Model usage"
			}
			return "Compute usage"
		case model.LogTypeTopup:
			return "Top up"
		case model.LogTypeRefund:
			return "Refund"
		default:
			return "Account update"
		}
	}
	switch entry.Type {
	case model.LogTypeConsume:
		if strings.TrimSpace(entry.ModelName) != "" {
			return "模型调用"
		}
		return "算力消耗"
	case model.LogTypeTopup:
		return "账户充值"
	case model.LogTypeRefund:
		return "失败退回"
	default:
		return "账户变动"
	}
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func activityAPIError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{
		"success": false,
		"message": message,
		"error": gin.H{
			"code":    code,
			"message": message,
		},
	})
}

func mapActivityTopUpItem(order *model.TopUp) beefTVActivityTopUpItem {
	isCardOrder := order.PaymentMethod == "anyway" && order.ProductKey == model.EnterpriseCardCreditProductID
	payValue := decimal.NewFromFloat(order.Money).StringFixed(2)
	item := beefTVActivityTopUpItem{
		Id:            order.Id,
		TradeNo:       order.TradeNo,
		PaymentMethod: order.PaymentMethod,
		Status:        order.Status,
		CreatedAt:     order.CreateTime,
		CompletedAt:   order.CompleteTime,
	}
	if isCardOrder {
		// Enterprise international card orders store Amount in quota units and Money in USD.
		item.PaymentCurrency = "USD"
		item.PaymentAmount = payValue
		creditDec := decimal.NewFromInt(order.Amount)
		if common.QuotaPerUnit > 0 {
			creditDec = creditDec.Div(decimal.NewFromFloat(common.QuotaPerUnit))
		}
		if order.BonusQuota > 0 && common.QuotaPerUnit > 0 {
			creditDec = creditDec.Add(decimal.NewFromInt(order.BonusQuota).Div(decimal.NewFromFloat(common.QuotaPerUnit)))
		}
		item.CreditCNY = creditDec.StringFixed(2)
		item.AmountCNY = item.CreditCNY
		if common.IsBizCreditsEnabled() {
			totalQuota := order.Amount
			if order.BonusQuota > 0 && totalQuota <= math.MaxInt64-order.BonusQuota {
				totalQuota += order.BonusQuota
			}
			item.Credits = activityQuotaToCredits(totalQuota)
		}
		return item
	}

	item.PaymentCurrency = "CNY"
	item.PaymentAmount = payValue
	item.AmountCNY = payValue
	creditDec := decimal.NewFromFloat(order.Money)
	var credits int64
	if order.Amount > 0 {
		creditDec = decimal.NewFromInt(order.Amount)
		if common.IsBizCreditsEnabled() {
			cVal := decimal.NewFromInt(order.Amount).Mul(decimal.NewFromInt(int64(common.BizCreditsPerCNY())))
			if cVal.LessThanOrEqual(decimal.NewFromInt(math.MaxInt64)) {
				credits = cVal.IntPart()
			}
		}
	}
	if order.BonusQuota > 0 && common.QuotaPerUnit > 0 {
		creditDec = creditDec.Add(decimal.NewFromInt(order.BonusQuota).Div(decimal.NewFromFloat(common.QuotaPerUnit)))
		credits += activityQuotaToCredits(order.BonusQuota)
	}
	item.CreditCNY = creditDec.StringFixed(2)
	item.Credits = credits
	return item
}

func mapActivityTopUpItemForMarket(order *model.TopUp, isGlobal bool) beefTVActivityTopUpItem {
	if isGlobal {
		payValue := decimal.NewFromFloat(order.Money).StringFixed(2)
		creditValue := payValue
		if order.Amount > 0 && common.QuotaPerUnit > 0 {
			creditValue = decimal.NewFromInt(order.Amount).Div(decimal.NewFromFloat(common.QuotaPerUnit)).StringFixed(2)
		}
		if payValue == "0.00" && creditValue != "0.00" {
			payValue = creditValue
		}
		return beefTVActivityTopUpItem{
			Id:              order.Id,
			TradeNo:         order.TradeNo,
			PaymentMethod:   order.PaymentMethod,
			PaymentCurrency: "USD",
			PaymentAmount:   payValue,
			Status:          order.Status,
			AmountUSD:       payValue,
			CreditUSD:       creditValue,
			CreatedAt:       order.CreateTime,
			CompletedAt:     order.CompleteTime,
		}
	}
	return mapActivityTopUpItem(order)
}

func GetBeefTVAccountActivity(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	_, _, user, ok := loadBeefTVMembershipConnection(c)
	if !ok {
		return
	}
	userID := user.Id
	site := middleware.GetSiteContext(c)
	isGlobal := site.Market == service.SiteMarketGlobal

	tab := strings.ToLower(strings.TrimSpace(c.DefaultQuery("tab", beefTVActivityTabUsage)))
	if tab != beefTVActivityTabUsage && tab != beefTVActivityTabTopUps && tab != beefTVActivityTabLots {
		activityAPIError(c, http.StatusBadRequest, "invalid_tab", beefTVSiteMsg(c, "不支持的明细类型", "Unsupported activity tab."))
		return
	}

	page, pageErr := strconv.Atoi(c.DefaultQuery("page", "1"))
	if pageErr != nil || page < 1 {
		page = 1
	}
	if page > maxBeefTVActivityPage {
		page = maxBeefTVActivityPage
	}
	pageSize := parsePageSizeQuery(c, 20, 50)
	offset := (page - 1) * pageSize
	if offset < 0 {
		offset = 0
		page = 1
	}

	market := model.WalletMarketEnterprise
	currency := "CNY"
	if isGlobal {
		market = model.WalletMarketGlobal
		currency = "USD"
	}
	data := gin.H{
		"tab":       tab,
		"page":      page,
		"page_size": pageSize,
		"currency":  currency,
	}
	appendBeefTVWalletFieldsForMarket(data, userID, market)

	switch tab {
	case beefTVActivityTabUsage:
		logs, total, err := model.GetUserConsoleLogs(userID, 0, 0, 0, "", "", offset, pageSize, "", "", false, market)
		if err != nil {
			activityAPIError(c, http.StatusInternalServerError, "activity_read_failed", beefTVSiteMsg(c, "消费明细读取失败，请稍后重试", "Unable to load usage history. Please try again later."))
			return
		}
		items := make([]beefTVActivityUsageItem, 0, len(logs))
		for _, entry := range logs {
			if entry == nil {
				continue
			}
			q := int64(entry.Quota)
			formatted := quotaToCNYFixed(q)
			row := beefTVActivityUsageItem{
				Id:        entry.Id,
				CreatedAt: entry.CreatedAt,
				Kind:      activityUsageKind(entry.Type),
				ModelName: strings.TrimSpace(entry.ModelName),
				Summary:   redactActivityUsageSummaryForSite(entry, isGlobal),
				Quota:     q,
			}
			if isGlobal {
				row.AmountUSD = formatted
			} else {
				row.AmountCNY = formatted
				row.Credits = activityQuotaToCredits(q)
			}
			items = append(items, row)
		}
		data["total"] = total
		data["has_more"] = int64(offset+len(items)) < total
		data["items"] = items

	case beefTVActivityTabTopUps:
		pageInfo := &common.PageInfo{
			Page:     page,
			PageSize: pageSize,
		}
		topups, total, err := model.GetUserTopUps(userID, pageInfo, market)
		if err != nil {
			activityAPIError(c, http.StatusInternalServerError, "activity_read_failed", beefTVSiteMsg(c, "充值记录读取失败，请稍后重试", "Unable to load top-up history. Please try again later."))
			return
		}
		items := make([]beefTVActivityTopUpItem, 0, len(topups))
		for _, order := range topups {
			if order == nil {
				continue
			}
			items = append(items, mapActivityTopUpItemForMarket(order, isGlobal))
		}
		data["total"] = total
		data["has_more"] = int64(offset+len(items)) < total
		data["items"] = items

	case beefTVActivityTabLots:
		if isGlobal || !common.IsBizCreditsEnabled() || model.DB == nil || !model.DB.Migrator().HasTable(&model.BizCreditLot{}) {
			data["total"] = int64(0)
			data["has_more"] = false
			data["items"] = []beefTVActivityLotItem{}
			break
		}
		now := time.Now().Unix()
		var total int64
		base := model.DB.Model(&model.BizCreditLot{}).Where("user_id = ?", userID)
		if err := base.Count(&total).Error; err != nil {
			activityAPIError(c, http.StatusInternalServerError, "activity_read_failed", beefTVSiteMsg(c, "积分有效期读取失败，请稍后重试", "Unable to load credit expiration records. Please try again later."))
			return
		}
		var lots []model.BizCreditLot
		if err := model.DB.Where("user_id = ?", userID).
			Order("CASE WHEN status = 'active' THEN 0 ELSE 1 END ASC, expires_at ASC, id DESC").
			Limit(pageSize).
			Offset(offset).
			Find(&lots).Error; err != nil {
			activityAPIError(c, http.StatusInternalServerError, "activity_read_failed", beefTVSiteMsg(c, "积分有效期读取失败，请稍后重试", "Unable to load credit expiration records. Please try again later."))
			return
		}
		items := make([]beefTVActivityLotItem, 0, len(lots))
		for _, lot := range lots {
			status := lot.Status
			remaining := lot.RemainingQuota
			expired := lot.ExpiredQuota
			if status == model.BizCreditLotStatusActive && lot.ExpiresAt > 0 && lot.ExpiresAt <= now {
				status = model.BizCreditLotStatusExpired
				expired += remaining
				remaining = 0
			}
			items = append(items, beefTVActivityLotItem{
				Id:               lot.Id,
				SourceType:       lot.SourceType,
				TotalCredits:     activityQuotaToCredits(lot.TotalQuota),
				RemainingCredits: activityQuotaToCredits(remaining),
				ExpiredCredits:   activityQuotaToCredits(expired),
				ExpiresAt:        lot.ExpiresAt,
				Status:           status,
				CreatedAt:        lot.CreatedAt,
			})
		}
		data["total"] = total
		data["has_more"] = int64(offset+len(items)) < total
		data["items"] = items
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    data,
	})
}
