package model

import (
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type journeyPayment struct {
	order                          string
	at                             int64
	usd, cny, refundUSD, refundCNY float64
}

// TopUp is the order projection, PaymentTransaction supplies authoritative market,
// currency and refund facts where present. Never count both as separate payments.
func loadJourneyPayments(ids []int, market string, now int64) (map[int][]journeyPayment, error) {
	out := map[int][]journeyPayment{}
	seen := map[int]bool{}
	unique := []int{}
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	for start := 0; start < len(unique); start += 500 {
		batch := unique[start:min(start+500, len(unique))]
		var tops []TopUp
		if err := DB.Where("user_id IN ? AND status = ?", batch, common.TopUpStatusSuccess).Find(&tops).Error; err != nil {
			return nil, err
		}
		var transactions []PaymentTransaction
		if err := DB.Where("user_id IN ?", batch).Find(&transactions).Error; err != nil {
			return nil, err
		}
		txByTop := map[int]PaymentTransaction{}
		for _, tx := range transactions {
			txByTop[tx.TopUpID] = tx
		}
		topUpTradeNos := map[string]struct{}{}
		for _, top := range tops {
			m := top.WalletMarket()
			p := journeyPayment{at: top.CompleteTime, order: top.TradeNo}
			if tx, ok := txByTop[top.Id]; ok {
				if tx.UserID != top.UserId {
					continue
				}
				m = tx.Market
				if tx.Status != PaymentStatusPaid && tx.Status != PaymentStatusRefunded && tx.Status != PaymentStatusPartiallyRefunded {
					continue
				}
				p.at = tx.PaidAt
				switch tx.PaymentCurrency {
				case "USD":
					p.usd = float64(tx.PaymentAmountMinor) / 100
				case "CNY":
					p.cny = float64(tx.PaymentAmountMinor) / 100
				}
				switch tx.RefundCurrency {
				case "USD":
					p.refundUSD = float64(tx.RefundAmountMinor) / 100
				case "CNY":
					p.refundCNY = float64(tx.RefundAmountMinor) / 100
				}
			} else {
				p.cny, p.usd = splitTopUpAnalyticsAmount(top.PaymentMethod, top.Money)
			}
			if market != BusinessMarketConsolidated && m != market {
				continue
			}
			// Missing completion time cannot establish when conversion happened.
			if p.at <= 0 || p.at > now {
				continue
			}
			out[top.UserId] = append(out[top.UserId], p)
			if top.TradeNo != "" {
				topUpTradeNos[top.TradeNo] = struct{}{}
			}
		}
		// Legacy subscription orders do not carry a trustworthy market. Retain their
		// monetary facts only in the explicitly consolidated view rather than infer
		// market from today's user group or from provider currency.
		if market == BusinessMarketConsolidated {
			var subs []SubscriptionOrder
			if err := DB.Where("user_id IN ? AND status = ? AND complete_time > 0 AND complete_time <= ?", batch, common.TopUpStatusSuccess, now).Find(&subs).Error; err != nil {
				return nil, err
			}
			for _, s := range subs {
				// CompleteSubscriptionOrder mirrors settled subscription orders into top_ups
				// with the same trade_no; skip mirrored rows to prevent double counting.
				if s.TradeNo != "" {
					if _, mirrored := topUpTradeNos[s.TradeNo]; mirrored {
						continue
					}
				}
				cny, usd := splitSubscriptionAnalyticsAmount(s.PaymentMethod, s.Money)
				out[s.UserId] = append(out[s.UserId], journeyPayment{order: s.TradeNo, at: s.CompleteTime, usd: usd, cny: cny})
			}
		}
		if (market == BusinessMarketConsolidated || market == BusinessMarketEnterprise || market == BusinessMarketGlobal) &&
			DB != nil && DB.Migrator().HasTable(&BeefTVMembershipOrder{}) {
			q := DB.Where("user_id IN ? AND status = ? AND complete_time > 0 AND complete_time <= ?", batch, common.TopUpStatusSuccess, now)
			if market == BusinessMarketGlobal {
				q = q.Where("UPPER(TRIM(currency)) = 'USD'")
			} else if market == BusinessMarketEnterprise {
				q = q.Where("COALESCE(NULLIF(UPPER(TRIM(currency)), ''), 'CNY') = 'CNY'")
			}
			var btOrders []BeefTVMembershipOrder
			if err := q.Find(&btOrders).Error; err != nil {
				return nil, err
			}
			for _, o := range btOrders {
				amt := float64(o.AmountFen) / 100.0
				var cny, usd float64
				if strings.EqualFold(strings.TrimSpace(o.Currency), "USD") {
					usd = amt
				} else {
					cny = amt
				}
				out[o.UserID] = append(out[o.UserID], journeyPayment{
					order: o.TradeNo,
					at:    o.CompleteTime,
					usd:   usd,
					cny:   cny,
				})
			}
		}
	}
	for id := range out {
		sort.Slice(out[id], func(i, j int) bool { return out[id][i].at < out[id][j].at })
	}
	return out, nil
}
