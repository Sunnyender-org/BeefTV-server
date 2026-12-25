package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"gorm.io/gorm"
)

// ApplyTopupBonus 在用户充值主额度（baseQuota）已落账之后，按运营设置里的
// 大额充值赠送阶梯计算并发放 bonus 到同一账户。
//
//   - userId   : 收款用户 ID
//   - baseQuota: 本次充值入账的主额度（quota 单位，已经加到用户余额上）
//   - moneyDesc: 一段用于 log 的支付金额描述（"$10.00" / "10 元" 等）
//   - tradeNo  : 充值订单的 trade_no，用作幂等键
//
// 返回实际发放的赠送 quota（0 表示未触发、未启用、或已发过）。任何 IO 失败
// 通过 SysError 记录，不抛给调用方——bonus 失败不应让主额度入账事务回滚。
//
// 幂等保证：通过 `top_ups.bonus_quota` 字段做 CAS——只有当行的 bonus_quota
// 当前为 0 时才会被更新到本次计算值，否则跳过。这样同一笔 trade_no 不论被
// webhook 重放多少次，赠送至多发放一次。
//
// 这条路径不会复用 promotion 的"消费返利"那一套（PromotionClaim 表 / 周期
// 状态机），因为 bonus 在每次充值落账瞬间一次性结算，无周期、无累计、无补差。
func ApplyTopupBonus(userId int, baseQuota int64, moneyDesc string, tradeNo string) int64 {
	bonus := operation_setting.ComputeTopupBonus(baseQuota)
	if bonus <= 0 {
		return 0
	}
	if tradeNo == "" {
		// 没有 trade_no 就没有幂等键，这条路径理论上走不到（5 个调用点都有
		// topUp.TradeNo），保险起见拒绝下发并报错，避免无 idempotency 双发。
		common.SysError(fmt.Sprintf(
			"topup bonus refused: missing trade_no, user_id=%d base_quota=%d",
			userId, baseQuota))
		return 0
	}
	var topUp TopUp
	if err := DB.Select("id", "user_id", "product_type", "product_key", "payment_method").Where("trade_no = ?", tradeNo).First(&topUp).Error; err == nil && topUp.IsSupplyPack() {
		return 0
	}
	market := topUp.WalletMarket()

	// CAS：当且仅当 bonus_quota=0 时把它改成本次 bonus，并同步给用户加 quota。
	// 单事务保证幂等键和余额变更原子。
	refCol := "`trade_no`"
	if common.UsingPostgreSQL {
		refCol = `"trade_no"`
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&TopUp{}).
			Where(refCol+" = ? AND bonus_quota = 0", tradeNo).
			Update("bonus_quota", bonus)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			// 已经发过赠送，或者 trade_no 找不到。前者是正常的幂等跳过，
			// 后者只在配置错误下才会发生，统一不报错跳过。
			return errAlreadyGranted
		}
		if err := IncreaseUserQuotaWithBizLotTx(tx, userId, market, int(bonus), "", BizCreditLotSourceBonus, "bonus:"+tradeNo); err != nil {
			return err
		}
		return nil
	})

	if errors.Is(err, errAlreadyGranted) {
		return 0
	}
	if err != nil {
		common.SysError(fmt.Sprintf(
			"topup bonus failed: trade_no=%s user_id=%d base_quota=%d bonus=%d err=%v",
			tradeNo, userId, baseQuota, bonus, err))
		return 0
	}

	if bonus > 0 {
		ResetWalletQuotaAlertIfRecovered(userId, market)
	}
	if market == WalletMarketDomestic {
		// 事务外异步刷缓存，和 IncreaseUserQuota 行为对齐
		go func() {
			_ = cacheIncrUserQuota(userId, bonus)
		}()
	}

	noticeContent := fmt.Sprintf(
		"充值赠送：本次充值 %s（主额度 %s），命中赠送档位，额外发放 %s",
		moneyDesc,
		logger.FormatQuota(int(baseQuota)),
		logger.FormatQuota(int(bonus)),
	)
	RecordActivityReward(ActivityRewardNotification{
		UserId:  userId,
		Title:   "充值赠送已到账",
		Content: noticeContent,
		Market:  market,
	}, noticeContent)
	return bonus
}

// errAlreadyGranted 是 ApplyTopupBonus 内部 sentinel，用来从 tx 返回"幂等
// 跳过"的语义而不被当作 IO 错误。
var errAlreadyGranted = errors.New("topup bonus already granted for this trade_no")
