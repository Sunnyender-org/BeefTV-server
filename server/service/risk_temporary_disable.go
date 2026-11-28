package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

const (
	riskTemporaryDisableRestoreTickInterval = time.Minute
	riskTemporaryDisableRestoreBatchSize    = 100
)

var (
	riskTemporaryDisableRestoreOnce    sync.Once
	riskTemporaryDisableRestoreRunning atomic.Bool
)

func StartRiskTemporaryDisableRestoreTask() {
	riskTemporaryDisableRestoreOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			logger.LogInfo(context.Background(), fmt.Sprintf(
				"risk temporary disable restore task started: tick=%s",
				riskTemporaryDisableRestoreTickInterval,
			))
			ticker := time.NewTicker(riskTemporaryDisableRestoreTickInterval)
			defer ticker.Stop()

			runRiskTemporaryDisableRestoreOnce()
			for range ticker.C {
				runRiskTemporaryDisableRestoreOnce()
			}
		})
	})
}

func runRiskTemporaryDisableRestoreOnce() {
	if !riskTemporaryDisableRestoreRunning.CompareAndSwap(false, true) {
		return
	}
	defer riskTemporaryDisableRestoreRunning.Store(false)

	ctx := context.Background()
	now := time.Now()
	states, err := model.ListDueTemporaryDisabledRiskUserStates(now, riskTemporaryDisableRestoreBatchSize)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("risk temporary disable restore task: find failed: %v", err))
		return
	}

	restored := 0
	for i := range states {
		if restoreRiskTemporaryDisabledUser(ctx, states[i], now) {
			restored++
		}
	}
	if common.DebugEnabled && (len(states) > 0 || restored > 0) {
		logger.LogDebug(ctx, "risk temporary disable restore task tick: scanned=%d restored=%d", len(states), restored)
	}
}

func restoreRiskTemporaryDisabledUser(ctx context.Context, state model.RiskUserState, now time.Time) bool {
	if state.UserId <= 0 || !model.IsRiskTemporaryDisableReasonCode(state.ReasonCode) {
		return false
	}
	if state.FrozenUntil == nil || now.Before(*state.FrozenUntil) {
		return false
	}

	restored := false
	var noticeAudience string
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var audienceErr error
		noticeAudience, audienceErr = riskRestoreEmailAudience(tx, state)
		if audienceErr != nil {
			return audienceErr
		}
		var user model.User
		err := tx.Where("id = ?", state.UserId).Select("id", "status").First(&user).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if clearErr := model.ClearTemporaryRiskUserDisableStateWithDB(tx, state.UserId, "用户不存在，取消临时风控恢复", "risk-control:auto"); clearErr != nil {
				return clearErr
			}
			return model.ResolveTemporaryDisabledReviewItemsWithDB(tx, state.UserId)
		}
		if err != nil {
			return err
		}

		if user.Status == common.UserStatusDisabled {
			result := tx.Model(&model.User{}).
				Where("id = ? AND status = ?", state.UserId, common.UserStatusDisabled).
				Update("status", common.UserStatusEnabled)
			if result.Error != nil {
				return result.Error
			}
			restored = result.RowsAffected > 0
		}

		if err := model.ClearTemporaryRiskUserDisableStateWithDB(tx, state.UserId, "临时停用到期，账号已自动恢复", "risk-control:auto"); err != nil {
			return err
		}
		if err := model.ResolveTemporaryDisabledReviewItemsWithDB(tx, state.UserId); err != nil {
			return err
		}
		if restored {
			return model.RecordRiskEventWithDB(tx, &model.RiskEvent{
				UserId:         state.UserId,
				Provider:       model.RiskProviderOpenAI,
				Source:         model.RiskSourceManual,
				Signal:         model.RiskSignalManualTempRestoreUser,
				Severity:       model.RiskSeverityInfo,
				Mode:           "auto",
				Action:         model.RiskActionNone,
				MetadataJson:   common.MapToJsonStr(map[string]any{"temporary_disable_until": state.FrozenUntil.Format(time.RFC3339), riskEmailAudienceKey: noticeAudience}),
				CategoriesJson: "{}",
				ScoresJson:     "{}",
			})
		}
		return nil
	})
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("risk temporary disable restore task: restore failed user=%d: %v", state.UserId, err))
		return false
	}
	if !restored {
		return false
	}
	if err := model.InvalidateUserCache(state.UserId); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("risk temporary disable restore task: cache invalidate failed user=%d: %v", state.UserId, err))
	}
	SendRiskAccountRestoredNoticeForUser(state.UserId, noticeAudience)
	return true
}
