package controller

import (
	"context"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"gorm.io/gorm"
)

const (
	enterpriseCardOrderQueryTimeout = 10 * time.Second
	enterpriseCardRunTimeout        = 90 * time.Second
	enterpriseCardReconcileMinAge   = 90 * time.Second
	enterpriseCardReconcileMaxAge   = 48 * time.Hour
	enterpriseCardReconcileBatch    = 20
)

var (
	enterpriseCardReconcileRunning   atomic.Bool
	enterpriseCardScanCursor         atomic.Int64
	enterpriseCardLastQueryTimestamp sync.Map
)

type EnterpriseCardReconciliationSummary struct {
	Queried   int
	Completed int
	Expired   int
	Pending   int
	Errors    int
}

func enterpriseCardReconcileQueryInterval(createdAt int64, now time.Time) (time.Duration, bool) {
	age := now.Sub(time.Unix(createdAt, 0))
	if age < enterpriseCardReconcileMinAge || age > enterpriseCardReconcileMaxAge {
		return 0, false
	}
	switch {
	case age < 15*time.Minute:
		return 2 * time.Minute, true
	case age < 2*time.Hour:
		return 10 * time.Minute, true
	default:
		return 30 * time.Minute, true
	}
}

func shouldQueryPendingEnterpriseCardOrder(tradeNo string, createdAt int64, now time.Time) bool {
	interval, eligible := enterpriseCardReconcileQueryInterval(createdAt, now)
	if !eligible {
		return false
	}
	lastValue, ok := enterpriseCardLastQueryTimestamp.Load(tradeNo)
	if !ok {
		return true
	}
	lastTimestamp, ok := lastValue.(int64)
	if !ok || now.Unix() < lastTimestamp {
		return true
	}
	return now.Unix()-lastTimestamp >= int64(interval.Seconds())
}

func prunePendingEnterpriseCardQueryTimes(now time.Time) {
	cutoff := now.Add(-2 * enterpriseCardReconcileMaxAge).Unix()
	enterpriseCardLastQueryTimestamp.Range(func(key, value any) bool {
		timestamp, ok := value.(int64)
		if !ok || timestamp < cutoff {
			enterpriseCardLastQueryTimestamp.Delete(key)
		}
		return true
	})
}

func pendingEnterpriseCardOrdersQuery(ctx context.Context, now time.Time) *gorm.DB {
	return model.DB.WithContext(ctx).
		Model(&model.TopUp{}).
		Select("top_ups.*").
		Joins("JOIN payment_transactions ON payment_transactions.top_up_id = top_ups.id").
		Where("top_ups.status = ? AND top_ups.payment_method = ? AND top_ups.product_type = ? AND top_ups.product_key = ?",
			common.TopUpStatusPending,
			"anyway",
			model.TopUpProductTypeEnterpriseCredit,
			model.EnterpriseCardCreditProductID,
		).
		Where("top_ups.create_time >= ? AND top_ups.create_time <= ?",
			now.Add(-enterpriseCardReconcileMaxAge).Unix(),
			now.Add(-enterpriseCardReconcileMinAge).Unix(),
		).
		Where("payment_transactions.provider = ? AND payment_transactions.market = ? AND payment_transactions.status = ? AND payment_transactions.provider_checkout_id <> ''",
			"anyway",
			model.WalletMarketEnterprise,
			model.PaymentStatusPending,
		)
}

func loadPendingEnterpriseCardBatch(ctx context.Context, now time.Time) ([]model.TopUp, error) {
	cursorID := enterpriseCardScanCursor.Load()
	orders := make([]model.TopUp, 0, enterpriseCardReconcileBatch)
	query := pendingEnterpriseCardOrdersQuery(ctx, now)
	if cursorID > 0 {
		query = query.Where("top_ups.id > ?", cursorID)
	}
	if err := query.Order("top_ups.id ASC").Limit(enterpriseCardReconcileBatch).Find(&orders).Error; err != nil {
		return nil, err
	}
	if cursorID > 0 && len(orders) < enterpriseCardReconcileBatch {
		var wrapped []model.TopUp
		if err := pendingEnterpriseCardOrdersQuery(ctx, now).
			Where("top_ups.id <= ?", cursorID).
			Order("top_ups.id ASC").
			Limit(enterpriseCardReconcileBatch - len(orders)).
			Find(&wrapped).Error; err != nil {
			return nil, err
		}
		orders = append(orders, wrapped...)
	}
	if len(orders) > 0 {
		enterpriseCardScanCursor.Store(int64(orders[len(orders)-1].Id))
	}
	return orders, nil
}

// RunEnterpriseCardReconciliationOnce scans pending BeefTV Anyway card orders
// and verifies them directly against Anyway's authoritative session and order
// endpoints. It intentionally does NOT consult EnterpriseAnywayEnabled or
// GlobalAnywayEnabled so pausing new checkouts never strands already-paid orders.
func RunEnterpriseCardReconciliationOnce(ctx context.Context, now time.Time) EnterpriseCardReconciliationSummary {
	summary := EnterpriseCardReconciliationSummary{}
	if ctx == nil {
		ctx = context.Background()
	}
	config := setting.GetGlobalAnywayConfiguration()
	if strings.TrimSpace(config.MerchantAPIKey) == "" {
		return summary
	}
	prunePendingEnterpriseCardQueryTimes(now)
	runCtx, runCancel := context.WithTimeout(ctx, enterpriseCardRunTimeout)
	defer runCancel()

	orders, err := loadPendingEnterpriseCardBatch(runCtx, now)
	if err != nil {
		summary.Errors++
		log.Printf("国际银行卡自动查单读取订单失败: %v", err)
		return summary
	}
	for index := range orders {
		if runCtx.Err() != nil {
			break
		}
		order := &orders[index]
		if !shouldQueryPendingEnterpriseCardOrder(order.TradeNo, order.CreateTime, now) {
			continue
		}
		var payment model.PaymentTransaction
		if err := model.DB.WithContext(runCtx).
			Where("top_up_id = ? AND market = ? AND provider = ?", order.Id, model.WalletMarketEnterprise, "anyway").
			First(&payment).Error; err != nil {
			summary.Errors++
			continue
		}
		queryCtx, cancel := context.WithTimeout(runCtx, enterpriseCardOrderQueryTimeout)
		outcome := reconcileEnterpriseCardOrder(queryCtx, &payment, order, config)
		cancel()
		queriedAt := time.Now().Unix()
		if now.Unix() > queriedAt {
			queriedAt = now.Unix()
		}
		enterpriseCardLastQueryTimestamp.Store(order.TradeNo, queriedAt)
		summary.Queried++
		if outcome.InternalErr != nil || outcome.ErrMessage != "" {
			summary.Errors++
			log.Printf("国际银行卡自动查单未完成: trade_no=%s err=%v msg=%s", order.TradeNo, outcome.InternalErr, outcome.ErrMessage)
			continue
		}
		switch outcome.Status {
		case common.TopUpStatusSuccess:
			if outcome.Credited {
				summary.Completed++
			}
			enterpriseCardLastQueryTimestamp.Delete(order.TradeNo)
		case common.TopUpStatusExpired, common.TopUpStatusFailed:
			summary.Expired++
			enterpriseCardLastQueryTimestamp.Delete(order.TradeNo)
		default:
			summary.Pending++
		}
	}
	return summary
}

func runScheduledEnterpriseCardReconciliation(ctx context.Context, now time.Time) {
	if !enterpriseCardReconcileRunning.CompareAndSwap(false, true) {
		return
	}
	defer enterpriseCardReconcileRunning.Store(false)

	summary := RunEnterpriseCardReconciliationOnce(ctx, now)
	if summary.Completed > 0 || summary.Expired > 0 || summary.Errors > 0 {
		log.Printf(
			"国际银行卡自动查单完成: queried=%d completed=%d expired=%d pending=%d errors=%d",
			summary.Queried,
			summary.Completed,
			summary.Expired,
			summary.Pending,
			summary.Errors,
		)
	}
}
