package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
)

// StartPromotionCashbackTask 启动消费返利周期结算任务。
//
// 任务会以配置中的 scan_interval 为周期，扫描本周（自然周）内有消费的用户，
// 调用 model.SettleUserPromotion 执行补差价累进结算。
// 仅在 master 节点运行以防多节点重复发放。
func StartPromotionCashbackTask() {
	promotionTaskOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			ctx := context.Background()
			logger.LogInfo(ctx, "promotion cashback task started")
			// 启动时先跑一次，避免启动后首个周期等待过久
			runPromotionCashbackOnce()
			for {
				setting := operation_setting.GetPromotionSetting()
				interval := time.Duration(setting.ResolveScanInterval()) * time.Second
				timer := time.NewTimer(interval)
				<-timer.C
				runPromotionCashbackOnce()
			}
		})
	})
}

var (
	promotionTaskOnce    sync.Once
	promotionTaskRunning atomic.Bool
)

func runPromotionCashbackOnce() {
	if !promotionTaskRunning.CompareAndSwap(false, true) {
		return
	}
	defer promotionTaskRunning.Store(false)

	setting := operation_setting.GetPromotionSetting()
	if !setting.Enabled {
		return
	}
	now := time.Now()
	if !setting.InWindow(now.Unix()) {
		return
	}
	tiers := setting.SortedTiers()
	if len(tiers) == 0 {
		return
	}

	periodKey, periodStart, periodEnd := model.CurrentPromotionPeriodKey(now)
	batchSize := setting.ResolveBatchSize()
	ctx := context.Background()

	totalSettled := 0
	totalGranted := int64(0)
	offset := 0
	for {
		userIds, err := model.ListActiveConsumerIds(periodStart, periodEnd, batchSize, offset)
		if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("promotion: failed to list active consumers: %v", err))
			return
		}
		if len(userIds) == 0 {
			break
		}
		for _, uid := range userIds {
			granted, err := model.SettleUserPromotion(uid, periodKey, periodStart, periodEnd, tiers)
			if err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("promotion: settle user=%d failed: %v", uid, err))
				continue
			}
			totalSettled++
			totalGranted += granted
		}
		if len(userIds) < batchSize {
			break
		}
		offset += batchSize
	}

	if common.DebugEnabled || totalGranted > 0 {
		logger.LogInfo(ctx, fmt.Sprintf(
			"promotion cashback settle: period=%s settled=%d granted_total=%d",
			periodKey, totalSettled, totalGranted))
	}
}
