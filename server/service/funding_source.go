package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// ---------------------------------------------------------------------------
// FundingSource — 资金来源接口（钱包 or 订阅）
// ---------------------------------------------------------------------------

// FundingSource 抽象了预扣费的资金来源。
type FundingSource interface {
	// Source 返回资金来源标识："wallet" 或 "subscription"
	Source() string
	// PreConsume 从该资金来源预扣 amount 额度
	PreConsume(amount int) error
	// Settle 根据差额调整资金来源（正数补扣，负数退还）
	Settle(delta int) error
	// Refund 退还所有预扣费
	Refund() error
}

// ---------------------------------------------------------------------------
// WalletFunding — 钱包资金来源实现
// ---------------------------------------------------------------------------

type WalletFunding struct {
	userId             int
	consumed           int // 实际预扣的用户额度
	market             string
	settleDeltaApplied int64
}

func (w *WalletFunding) Source() string { return BillingSourceWallet }

func (w *WalletFunding) PreConsume(amount int) error {
	if amount <= 0 {
		return nil
	}
	// Strict variant: atomic conditional UPDATE rejects the deduction if
	// the resulting wallet would go negative. This closes the TOCTOU race
	// where two pre-consumes could each see the same snapshot and pass
	// the `userQuota > amount` upper-layer check independently.
	if err := model.DecreaseUserQuotaStrictForMarket(w.userId, w.market, amount); err != nil {
		return err
	}
	w.consumed = amount
	return nil
}

func (w *WalletFunding) Settle(delta int) error {
	if delta == 0 {
		return nil
	}
	if delta > 0 {
		// The upstream request has completed, so the full actual delta stays
		// user-attributed even when this market wallet becomes negative. New
		// requests are blocked separately while the balance is below zero.
		if err := model.DecreaseUserQuotaForMarket(w.userId, w.market, delta); err != nil {
			return err
		}
		w.settleDeltaApplied += int64(delta)
		return nil
	}
	if err := model.IncreaseUserQuotaForMarket(w.userId, w.market, -delta); err != nil {
		return err
	}
	w.settleDeltaApplied += int64(delta)
	return nil
}

func (w *WalletFunding) Refund() error {
	if w.consumed <= 0 {
		return nil
	}
	// IncreaseUserQuota 是 quota += N 的非幂等操作，不能重试，否则会多退额度。
	// 订阅的 RefundSubscriptionPreConsume 有 requestId 幂等保护所以可以重试。
	return model.IncreaseUserQuotaForMarket(w.userId, w.market, w.consumed)
}

// ---------------------------------------------------------------------------
// TeamWalletFunding — BeefTV 企业团队共享资金池实现（严格隔离，永不回退个人钱包）
// ---------------------------------------------------------------------------

type TeamWalletFunding struct {
	teamId             int
	userId             int
	consumed           int
	billingMonth       string
	requestCounted     bool
	settleDeltaApplied int64
	refunded           bool
}

func (t *TeamWalletFunding) Source() string { return BillingSourceTeam }

func (t *TeamWalletFunding) PreConsume(amount int) error {
	if amount < 0 {
		return errors.New("quota cannot be negative")
	}
	month, err := model.DecreaseTeamQuotaStrict(t.teamId, t.userId, int64(amount), time.Now())
	if err != nil {
		return err
	}
	t.consumed = amount
	t.billingMonth = month
	t.requestCounted = true
	return nil
}

func (t *TeamWalletFunding) Settle(delta int) error {
	if delta == 0 {
		return nil
	}
	countDelta := 0
	if !t.requestCounted && delta > 0 {
		countDelta = 1
	}
	if err := model.AdjustTeamQuotaSettlement(t.teamId, t.userId, int64(delta), t.billingMonth, countDelta, time.Now()); err != nil {
		return err
	}
	if countDelta > 0 {
		t.requestCounted = true
	}
	t.settleDeltaApplied += int64(delta)
	return nil
}

func (t *TeamWalletFunding) Refund() error {
	if t.refunded || (t.consumed <= 0 && !t.requestCounted) {
		return nil
	}
	if err := model.RefundTeamQuota(t.teamId, t.userId, int64(t.consumed), t.billingMonth, t.requestCounted, time.Now()); err != nil {
		return err
	}
	t.refunded = true
	return nil
}

// ---------------------------------------------------------------------------
// SubscriptionFunding — 订阅资金来源实现
// ---------------------------------------------------------------------------

type SubscriptionFunding struct {
	requestId      string
	userId         int
	modelName      string
	amount         int64 // 预扣的订阅额度（subConsume）
	subscriptionId int
	preConsumed    int64
	// consumeOrder is the per-user "multi-card walk order" pulled from
	// UserSetting.SubscriptionConsumeOrder. Set by the constructor in
	// billing_session.go. Empty string falls through to the default
	// (expires_first) inside model.PreConsumeUserSubscription.
	consumeOrder string
	// 以下字段在 PreConsume 成功后填充，供 RelayInfo 同步使用
	AmountTotal     int64
	AmountUsedAfter int64
	PlanId          int
	PlanTitle       string
}

func (s *SubscriptionFunding) Source() string { return BillingSourceSubscription }

func (s *SubscriptionFunding) PreConsume(_ int) error {
	// amount 参数被忽略，使用内部 s.amount（已在构造时根据 preConsumedQuota 计算）
	res, err := model.PreConsumeUserSubscription(s.requestId, s.userId, s.modelName, 0, s.amount, s.consumeOrder)
	if err != nil {
		return err
	}
	s.subscriptionId = res.UserSubscriptionId
	s.preConsumed = res.PreConsumed
	s.AmountTotal = res.AmountTotal
	s.AmountUsedAfter = res.AmountUsedAfter
	// 获取订阅计划信息
	if planInfo, err := model.GetSubscriptionPlanInfoByUserSubscriptionId(res.UserSubscriptionId); err == nil && planInfo != nil {
		s.PlanId = planInfo.PlanId
		s.PlanTitle = planInfo.PlanTitle
	}
	return nil
}

func (s *SubscriptionFunding) Settle(delta int) error {
	if delta == 0 {
		return nil
	}
	return model.PostConsumeUserSubscriptionDelta(s.subscriptionId, int64(delta))
}

func (s *SubscriptionFunding) Refund() error {
	if s.preConsumed <= 0 {
		return nil
	}
	return refundWithRetry(func() error {
		return model.RefundSubscriptionPreConsume(s.requestId)
	})
}

// ---------------------------------------------------------------------------
// CompositeFunding — 月卡(订阅) + 钱包 级联资金来源（monthly-card fallback）
// ---------------------------------------------------------------------------
//
// 状态机：
//
//	PreConsume: 先向订阅段预扣 min(quota, 当日月卡余额)，缺口溢出到钱包段。
//	            若钱包段预扣失败 → 回滚订阅段；回滚也失败 → 硬错误（需人工补账）。
//	Settle(delta>0): 补扣全部走钱包（不再回订阅桶，避免并发/日重置竞态）。
//	Settle(delta<0): 退还先退钱包段、再退订阅段；订阅段用 IfSamePeriod 防跨周期冲账。
//	Refund:     未结算时分别退还钱包段（非幂等，内存布尔保护）+ 订阅段（requestId 幂等可重试）。
//
// 仅当订阅段与钱包段都非零时 Source()=="composite"；单段时透传 "subscription"/"wallet"
// 以最大化对现有 BillingSource 判断点的兼容。
type CompositeFunding struct {
	sub    *SubscriptionFunding // nil => 无可用月卡段
	wallet *WalletFunding       // 始终存在

	subPreConsumed    int64 // 订阅段实际锁定额
	walletPreConsumed int64 // 钱包段实际锁定额
	subPeriodEpoch    int64 // 预扣时订阅的 ResetEpoch（周期锚点）

	walletSettled  bool // 钱包段 Settle 已处理
	subSettled     bool // 订阅段 Settle/Refund 已处理（含跨周期跳过）
	walletRefunded bool // 钱包段预扣已退还（非幂等保护）

	subDeltaApplied    int64 // 累计实际作用到订阅 amount_used 的 delta（供 SubscriptionPostDelta）
	walletDeltaApplied int64 // 累计实际作用到钱包 quota 的 delta（settle 阶段；供日志净额）
	shortfall          int64 // 上游实际消耗中未能从订阅或钱包收回的已知平台承担额
}

func (cf *CompositeFunding) Source() string {
	hasSubscription := cf.subPreConsumed > 0 || cf.subDeltaApplied != 0
	hasWallet := cf.walletPreConsumed > 0 || cf.walletDeltaApplied != 0
	if hasSubscription && hasWallet {
		return BillingSourceComposite
	}
	if hasSubscription {
		return BillingSourceSubscription
	}
	return BillingSourceWallet
}

func (cf *CompositeFunding) PreConsume(quota int) error {
	if quota < 0 {
		quota = 0
	}
	remaining := int64(quota)

	// ---- 订阅(月卡)段 ----
	if cf.sub != nil && remaining > 0 {
		res, err := model.PreConsumeUserSubscriptionPartial(cf.sub.requestId, cf.sub.userId, cf.sub.modelName, remaining, cf.sub.consumeOrder)
		if err != nil {
			// 真错误（DB / 已退款等）。此时钱包段还没动，无需回滚。
			return err
		}
		grant := res.PreConsumed
		if grant > 0 {
			cf.sub.subscriptionId = res.UserSubscriptionId
			cf.sub.preConsumed = grant
			cf.sub.AmountTotal = res.AmountTotal
			cf.sub.AmountUsedAfter = res.AmountUsedAfter
			if planInfo, perr := model.GetSubscriptionPlanInfoByUserSubscriptionId(res.UserSubscriptionId); perr == nil && planInfo != nil {
				cf.sub.PlanId = planInfo.PlanId
				cf.sub.PlanTitle = planInfo.PlanTitle
			}
			cf.subPreConsumed = grant
			cf.subPeriodEpoch = res.PeriodEpoch
			remaining -= grant
		} else {
			// 月卡当下没有可用额度，本次请求没有订阅段
			cf.sub = nil
		}
	}

	// ---- 钱包段 ----
	if remaining > 0 {
		// rollbackSub 回滚已锁定的订阅段（幂等，可重试）；回滚也失败 → 硬错误（需人工补账）。
		rollbackSub := func(cause error) error {
			if cf.sub == nil || cf.subPreConsumed <= 0 {
				return cause
			}
			rbErr := refundWithRetry(func() error { return model.RefundSubscriptionPreConsume(cf.sub.requestId) })
			if rbErr != nil {
				common.SysError(fmt.Sprintf(
					"CRITICAL: monthly-card composite pre-consume rollback failed (manual intervention required): requestId=%s userId=%d subscriptionId=%d locked=%d cause=%v rollbackErr=%v",
					cf.sub.requestId, cf.sub.userId, cf.sub.subscriptionId, cf.subPreConsumed, cause, rbErr))
				return fmt.Errorf("composite pre-consume rollback failed (subscription quota locked, see runbook docs/runbooks/monthly-card-rollback.md): cause: %w; rollback error: %v", cause, rbErr)
			}
			cf.subPreConsumed = 0
			cf.sub.preConsumed = 0
			cf.sub = nil
			return cause
		}

		// 钱包充足性复检：订阅段实际 grant 可能比乐观估算少（并发），导致 remaining 比预检查时大，
		// 而 DecreaseUserQuota 没有"余额不得为负"的 DB guard——必须在扣减前重新核对，不足则回滚订阅段。
		if uq, qerr := model.GetUserQuota(cf.wallet.userId, false); qerr != nil {
			return rollbackSub(qerr)
		} else if int64(uq) < remaining {
			return rollbackSub(fmt.Errorf("%w: monthly-card exhausted and wallet balance %d < required overflow %d", model.ErrSubscriptionQuotaInsufficient, uq, remaining))
		}

		if err := cf.wallet.PreConsume(int(remaining)); err != nil {
			return rollbackSub(err)
		}
		cf.walletPreConsumed = remaining
	}
	return nil
}

func (cf *CompositeFunding) Settle(delta int) error {
	if delta == 0 {
		return nil
	}
	if delta > 0 {
		// Sub-first overage absorption (gated by EnableSubscriptionOverageAbsorbsSub, default on).
		// Flag-off keeps the legacy "全 delta 走钱包" behaviour as a kill switch — see
		// docs/monthly-card-overage-sub-first-plan.md §2.4.
		if operation_setting.GetQuotaSetting().EnableSubscriptionOverageAbsorbsSub {
			return cf.settleOverageSubFirst(int64(delta))
		}
		return cf.settleOverageWalletOnly(int64(delta))
	}
	// delta < 0：退还。先退钱包段，再退订阅段。
	refund := int64(-delta)
	if !cf.walletSettled {
		walletRefund := refund
		if walletRefund > cf.walletPreConsumed {
			walletRefund = cf.walletPreConsumed
		}
		if walletRefund > 0 {
			if err := cf.wallet.Settle(int(-walletRefund)); err != nil {
				return err
			}
			cf.walletPreConsumed -= walletRefund
			cf.walletDeltaApplied -= walletRefund
			refund -= walletRefund
		}
		cf.walletSettled = true
	}
	if refund > 0 && cf.sub != nil && cf.subPreConsumed > 0 && !cf.subSettled {
		var applied bool
		err := refundWithRetry(func() error {
			a, e := model.PostConsumeUserSubscriptionDeltaIfSamePeriod(cf.sub.subscriptionId, -refund, cf.subPeriodEpoch)
			applied = a
			return e
		})
		if err != nil {
			// 仅是"少退了"风险（我们在尝试把额度还回去）。记录日志 + metrics 标记，不阻断结算。
			common.SysError(fmt.Sprintf("billing: composite subscription refund failed (under-refund, low impact, metric=billing.composite.sub_refund_failed): subscriptionId=%d refund=%d err=%v", cf.sub.subscriptionId, refund, err))
		} else if applied {
			cf.subDeltaApplied -= refund
		}
		// 无论是否 applied（跨周期则被 reset 吸收）/ 失败，订阅段预扣已处理，避免重复尝试
		cf.subPreConsumed -= refund
		if cf.subPreConsumed < 0 {
			cf.subPreConsumed = 0
		}
		cf.subSettled = true
	}
	return nil
}

// settleOverageSubFirst handles delta>0 by trying to absorb the overage on the subscription bucket
// first (capped at headroom + same-epoch guard), then falling back to wallet for any remainder.
// See docs/monthly-card-overage-sub-first-plan.md §2.2 for full design + state-machine table.
//
// Rollback contract (Codex diff-review BUG 1/2 fix): if the sub side succeeded but the wallet
// side returns a DB error, the sub apply is rolled back via the same epoch-guarded function so
// the caller's retry / Refund path sees consistent state. If the rollback itself fails, that
// is a hard error requiring manual intervention — see docs/runbooks/monthly-card-rollback.md.
func (cf *CompositeFunding) settleOverageSubFirst(delta int64) error {
	remaining := delta
	var subApplied int64 // amount we applied to sub this call (for rollback on wallet err)

	// ---- Sub bucket first (only if sub leg exists, was pre-consumed, and not yet settled) ----
	if cf.sub != nil && cf.subPreConsumed > 0 && !cf.subSettled {
		applied, err := model.PostConsumeUserSubscriptionDeltaCappedIfSamePeriod(
			cf.sub.subscriptionId, remaining, cf.subPeriodEpoch)
		if err != nil {
			// DB / lock failure on the sub side — return the error rather than silently
			// charging the wallet for an amount we are not sure was already taken from sub.
			// Plan §2.2 (Codex condition Q2b): refusing to mask billing errors when sub state
			// is uncertain. Caller can retry or run the manual rollback runbook.
			common.SysError(fmt.Sprintf(
				"billing: composite overage sub-first charge failed (returning err, NOT falling back to wallet): subscriptionId=%d delta=%d err=%v",
				cf.sub.subscriptionId, remaining, err))
			return err
		}
		if applied > 0 {
			cf.subDeltaApplied += applied
			remaining -= applied
			// Plan §2.2 (Codex condition Q2c): mark sub as settled to prevent any future
			// re-entry from double-charging the subscription bucket. subPreConsumed is left
			// untouched because Refund still keys off it.
			cf.subSettled = true
			subApplied = applied
		}
		// applied == 0 with err == nil: cross-epoch or headroom exhausted → legitimate wallet fallback.
	}

	// ---- Wallet bucket for the remainder ----
	if remaining > 0 && !cf.walletSettled {
		err := model.DecreaseUserQuotaForMarket(cf.wallet.userId, cf.wallet.market, int(remaining))
		if err != nil {
			// Wallet DB error after we may have already debited sub — must roll back sub
			// to keep state consistent. Without rollback, caller retry would double-charge
			// (sub +applied + wallet +full-delta) and Refund would leak the sub apply
			// (subSettled=true skips sub refund). See Codex diff-review BUG 1/2.
			if subApplied > 0 {
				rollback, rbErr := model.PostConsumeUserSubscriptionDeltaCappedIfSamePeriod(
					cf.sub.subscriptionId, -subApplied, cf.subPeriodEpoch)
				if rbErr != nil {
					// Hard error: sub is now in an inconsistent state (overage applied,
					// wallet failed, rollback failed). Manual fix required.
					// Wrap both errors so the caller can distinguish "wallet-only failed"
					// from "wallet+rollback double-failed" — matches the pattern used by
					// the preconsume rollback path above.
					common.SysError(fmt.Sprintf(
						"CRITICAL: composite overage rollback failed (manual intervention required, see docs/runbooks/monthly-card-rollback.md): subscriptionId=%d userId=%d request_id=%q subApplied=%d walletDelta=%d walletErr=%v rollbackErr=%v",
						cf.sub.subscriptionId, cf.wallet.userId, cf.sub.requestId, subApplied, remaining, err, rbErr))
					// Leave cf.subSettled=true so a retry does NOT double-apply sub.
					// Operator must unwind manually.
					return fmt.Errorf("composite overage settle failed (wallet debit failed and sub rollback failed, see runbook docs/runbooks/monthly-card-rollback.md): wallet error: %w; sub rollback error: %v", err, rbErr)
				}
				cf.subDeltaApplied -= rollback
				if rollback >= subApplied {
					// Fully rolled back — clear sub state so retry can re-attempt sub-first.
					cf.subSettled = false
				}
				// Partial rollback (cross-period happened in the microsecond window)
				// is harmless: the new-period sub bucket is untouched and the old-period
				// reservation gets absorbed by the reset.
			}
			common.SysError(fmt.Sprintf("billing: composite overage charge failed (under-collected): userId=%d delta=%d err=%v", cf.wallet.userId, remaining, err))
			return err
		}
		cf.walletDeltaApplied += remaining
		// Plan §2.2 (Codex condition Q2d): walletSettled is set ONLY after wallet actually
		// runs. If sub absorbed the entire overage, walletPreConsumed (if any) must remain
		// refundable via the regular Refund path.
		cf.walletSettled = true
	}
	return nil
}

// settleOverageWalletOnly is the legacy (flag-off) path: full delta hits the wallet.
// Preserved as the kill switch fallback for EnableSubscriptionOverageAbsorbsSub=false.
func (cf *CompositeFunding) settleOverageWalletOnly(delta int64) error {
	if cf.walletSettled {
		return nil
	}
	err := model.DecreaseUserQuotaForMarket(cf.wallet.userId, cf.wallet.market, int(delta))
	if err != nil {
		common.SysError(fmt.Sprintf("billing: composite overage charge failed (under-collected): userId=%d delta=%d err=%v", cf.wallet.userId, delta, err))
		return err
	}
	cf.walletDeltaApplied += delta
	cf.walletSettled = true
	return nil
}

func (cf *CompositeFunding) Refund() error {
	var errs []error
	if cf.walletPreConsumed > 0 && !cf.walletRefunded && !cf.walletSettled {
		if err := cf.wallet.Refund(); err != nil {
			errs = append(errs, err)
		} else {
			cf.walletRefunded = true
		}
	}
	if cf.sub != nil && cf.subPreConsumed > 0 && !cf.subSettled {
		if err := refundWithRetry(func() error { return model.RefundSubscriptionPreConsume(cf.sub.requestId) }); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

// refundWithRetry 尝试多次执行退款操作以提高成功率，只能用于基于事务的退款函数！！！！！！
// try to refund with retries, only for refund functions based on transactions!!!
func refundWithRetry(fn func() error) error {
	if fn == nil {
		return nil
	}
	const maxAttempts = 3
	var lastErr error
	for i := 0; i < maxAttempts; i++ {
		if err := fn(); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if i < maxAttempts-1 {
			time.Sleep(time.Duration(200*(i+1)) * time.Millisecond)
		}
	}
	return lastErr
}
