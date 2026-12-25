package service

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// BillingSession — 统一计费会话
// ---------------------------------------------------------------------------

// BillingSession 封装单次请求的预扣费/结算/退款生命周期。
// 实现 relaycommon.BillingSettler 接口。
type BillingSession struct {
	relayInfo        *relaycommon.RelayInfo
	funding          FundingSource
	preConsumedQuota int  // 实际预扣额度（信任用户可能为 0）
	tokenConsumed    int  // 令牌额度实际扣减量
	fundingSettled   bool // funding.Settle 已成功，资金来源已提交
	settled          bool // Settle 全部完成（资金 + 令牌）
	refunded         bool // Refund 已调用
	mu               sync.Mutex
}

func insufficientQuotaAPIError(c *gin.Context) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		errors.New(i18n.T(c, i18n.MsgBillingTokenQuotaInsufficient)),
		types.ErrorCodeInsufficientUserQuota,
		http.StatusPaymentRequired,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithNoRecordErrorLog(),
	)
}

func insufficientBillingStatus(info *relaycommon.RelayInfo) int {
	if info != nil && (info.PreConsumeChannelType == constant.ChannelTypeCursorAgent || info.PreConsumeChannelType == constant.ChannelTypeCursorAgentV1) {
		return http.StatusPaymentRequired
	}
	return http.StatusForbidden
}

// claimTrustedWalletProvisional keeps the session and durable charge in one
// order. The existing receipt transaction owns wallet/token/receipt atomicity.
func (s *BillingSession) claimTrustedWalletProvisional(receipt model.UsageBillingReceipt) (*model.UsageBillingReceiptClaim, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wallet, ok := s.funding.(*WalletFunding)
	if !ok || s.preConsumedQuota != 0 || s.settled || s.refunded || s.fundingSettled {
		return nil, errors.New("invalid unreserved wallet billing state")
	}
	claim, err := model.AdvanceUsageBillingReceiptWithWalletFunding(receipt)
	if err != nil {
		return nil, err
	}
	if claim.Created {
		wallet.settleDeltaApplied += receipt.Quota
		s.relayInfo.WalletPostDelta = wallet.settleDeltaApplied
		s.relayInfo.BillingSource = BillingSourceWallet
		s.fundingSettled = true
		s.settled = true
	}
	return claim, nil
}

// Settle 根据实际消耗额度进行结算。
// 资金来源和令牌额度分两步提交：若资金来源已提交但令牌调整失败，
// 会标记 fundingSettled 防止 Refund 对已提交的资金来源执行退款。
func (s *BillingSession) Settle(actualQuota int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled {
		return nil
	}
	delta := actualQuota - s.preConsumedQuota
	// 1) 调整资金来源（仅在尚未提交时执行，防止重复调用）
	if !s.fundingSettled {
		if err := s.funding.Settle(delta); err != nil {
			return err
		}
		s.fundingSettled = true
	}
	// 2) 调整令牌额度
	var tokenErr error
	if delta != 0 && !s.relayInfo.IsPlayground {
		if delta > 0 {
			tokenErr = model.DecreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, delta)
		} else {
			tokenErr = model.IncreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, -delta)
		}
		if tokenErr != nil {
			// 资金来源已提交，令牌调整失败只能记录日志；标记 settled 防止 Refund 误退资金
			common.SysLog(fmt.Sprintf("error adjusting token quota after funding settled (userId=%d, tokenId=%d, delta=%d): %s",
				s.relayInfo.UserId, s.relayInfo.TokenId, delta, tokenErr.Error()))
		}
	}
	// 3) 更新 relayInfo 上的订阅 PostDelta / 钱包净扣（用于日志/审计）
	switch f := s.funding.(type) {
	case *WalletFunding:
		s.relayInfo.BillingSource = f.Source()
		s.relayInfo.WalletPostDelta += f.settleDeltaApplied
	case *TeamWalletFunding:
		s.relayInfo.BillingSource = f.Source()
		s.relayInfo.TeamBillingMonth = f.billingMonth
		s.relayInfo.WalletPostDelta += f.settleDeltaApplied
	case *SubscriptionFunding:
		s.relayInfo.BillingSource = f.Source()
		s.relayInfo.SubscriptionPostDelta += int64(delta)
	case *CompositeFunding:
		s.relayInfo.BillingSource = f.Source()
		s.relayInfo.SubscriptionPostDelta = f.subDeltaApplied
		s.relayInfo.WalletPostDelta = f.walletDeltaApplied
		s.relayInfo.BillingShortfallQuota = f.shortfall
	case *PooledFunding:
		s.relayInfo.BillingSource = f.Source()
		s.relayInfo.SubscriptionPostDelta = f.subDeltaApplied
		s.relayInfo.WalletPostDelta = f.walletDeltaApplied
		s.relayInfo.SubscriptionId = f.singleSubscriptionId
		s.relayInfo.SubscriptionAllocations = append(
			s.relayInfo.SubscriptionAllocations[:0],
			f.allocationBreakdown...,
		)
		s.relayInfo.SubscriptionAmountTotal = f.subscriptionTotal
		s.relayInfo.SubscriptionAmountUsedAfterPreConsume = f.subscriptionUsed
		s.relayInfo.UserQuota = f.walletRemaining
		s.relayInfo.BillingShortfallQuota = f.shortfall
		if f.singleSubscriptionId == 0 {
			s.relayInfo.SubscriptionPlanId = 0
			s.relayInfo.SubscriptionPlanTitle = ""
		}
	}
	s.settled = true
	return tokenErr
}

// Refund 退还所有预扣费，幂等安全，异步执行。
func (s *BillingSession) Refund(c *gin.Context) {
	work := s.claimRefund(c)
	if work == nil {
		return
	}
	gopool.Go(func() {
		if err := work.run(); err != nil {
			common.SysLog("error refunding billing session: " + err.Error())
		}
	})
}

type billingRefundWork struct {
	funding       FundingSource
	tokenId       int
	tokenKey      string
	isPlayground  bool
	tokenConsumed int
}

func (w *billingRefundWork) run() error {
	var refundErr error
	if err := w.funding.Refund(); err != nil {
		refundErr = err
	}
	if w.tokenConsumed > 0 && !w.isPlayground {
		if err := model.IncreaseTokenQuota(w.tokenId, w.tokenKey, w.tokenConsumed); err != nil {
			refundErr = errors.Join(refundErr, err)
		}
	}
	return refundErr
}

func (s *BillingSession) claimRefund(c *gin.Context) *billingRefundWork {
	s.mu.Lock()
	if s.settled || s.refunded || !s.needsRefundLocked() {
		s.mu.Unlock()
		return nil
	}
	s.refunded = true
	s.mu.Unlock()

	logger.LogInfo(c, fmt.Sprintf("用户 %d 请求失败, 返还预扣费（token_quota=%s, funding=%s）",
		s.relayInfo.UserId,
		logger.FormatQuota(s.tokenConsumed),
		s.funding.Source(),
	))

	return &billingRefundWork{
		funding:       s.funding,
		tokenId:       s.relayInfo.TokenId,
		tokenKey:      s.relayInfo.TokenKey,
		isPlayground:  s.relayInfo.IsPlayground,
		tokenConsumed: s.tokenConsumed,
	}
}

// RefundImmediately is the synchronous refund path used when a durable
// upstream usage receipt proves this successful HTTP response is a replay.
// The ordinary failure path remains asynchronous through Refund.
func (s *BillingSession) RefundImmediately(c *gin.Context) error {
	work := s.claimRefund(c)
	if work == nil {
		return nil
	}
	return work.run()
}

// NeedsRefund 返回是否存在需要退还的预扣状态。
func (s *BillingSession) NeedsRefund() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.needsRefundLocked()
}

func (s *BillingSession) IsSettled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settled
}

// IsRefunded reports whether this HTTP request's pre-consume was already
// returned. Failed-relay cleanup must not Settle the same request afterward.
func (s *BillingSession) IsRefunded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refunded
}

func (s *BillingSession) needsRefundLocked() bool {
	if s.settled || s.refunded || s.fundingSettled {
		// fundingSettled 时资金来源已提交结算，不能再退预扣费
		return false
	}
	if s.tokenConsumed > 0 {
		return true
	}
	// 订阅可能在 tokenConsumed=0 时仍预扣了额度
	switch f := s.funding.(type) {
	case *TeamWalletFunding:
		return !f.refunded && (f.consumed > 0 || f.requestCounted)
	case *SubscriptionFunding:
		return f.preConsumed > 0
	case *CompositeFunding:
		return f.walletPreConsumed > 0 || (f.sub != nil && f.subPreConsumed > 0)
	case *PooledFunding:
		return f.reservation != nil &&
			f.reservation.State == model.BillingReservationStateReserved &&
			(f.subPreConsumed > 0 || f.walletPreConsumed > 0)
	}
	return false
}

// GetPreConsumedQuota 返回实际预扣的额度。
func (s *BillingSession) GetPreConsumedQuota() int {
	return s.preConsumedQuota
}

// ---------------------------------------------------------------------------
// PreConsume — 统一预扣费入口（含信任额度旁路）
// ---------------------------------------------------------------------------

// preConsume 执行预扣费：信任检查 -> 令牌预扣 -> 资金来源预扣。
// 任一步骤失败时原子回滚已完成的步骤。
func (s *BillingSession) preConsume(c *gin.Context, quota int) *types.NewAPIError {
	effectiveQuota := quota

	// ---- 信任额度旁路 ----
	if !common.IsBizCreditsEnabled() && s.shouldTrust(c) {
		effectiveQuota = 0
		logger.LogInfo(c, fmt.Sprintf("用户 %d 额度充足, 信任且不需要预扣费 (funding=%s)", s.relayInfo.UserId, s.funding.Source()))
	} else if effectiveQuota > 0 {
		logger.LogInfo(c, fmt.Sprintf("用户 %d 需要预扣费 %s (funding=%s)", s.relayInfo.UserId, logger.FormatQuota(effectiveQuota), s.funding.Source()))
	}

	// ---- 1) 预扣令牌额度 ----
	if effectiveQuota > 0 {
		if err := PreConsumeTokenQuota(s.relayInfo, effectiveQuota); err != nil {
			if errors.Is(err, model.ErrTokenQuotaInsufficient) {
				return insufficientQuotaAPIError(c)
			}
			return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusInternalServerError, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		s.tokenConsumed = effectiveQuota
	}

	// ---- 2) 预扣资金来源 ----
	if err := s.funding.PreConsume(effectiveQuota); err != nil {
		// 预扣费失败，回滚令牌额度
		if s.tokenConsumed > 0 && !s.relayInfo.IsPlayground {
			if rollbackErr := model.IncreaseTokenQuota(s.relayInfo.TokenId, s.relayInfo.TokenKey, s.tokenConsumed); rollbackErr != nil {
				common.SysLog(fmt.Sprintf("error rolling back token quota (userId=%d, tokenId=%d, amount=%d, fundingErr=%s): %s",
					s.relayInfo.UserId, s.relayInfo.TokenId, s.tokenConsumed, err.Error(), rollbackErr.Error()))
			}
			s.tokenConsumed = 0
		}
		var pooledInsufficient *model.BillingReservationInsufficientError
		if errors.As(err, &pooledInsufficient) {
			if pooledInsufficient.Preference == "subscription_only" {
				return types.NewErrorWithStatusCode(
					errors.New(i18n.T(c, i18n.MsgBillingSubscriptionOnlyInsufficient, map[string]any{
						"SubscriptionAvailable": logger.FormatQuota(int(pooledInsufficient.SubscriptionAvailable)),
						"Required":              logger.FormatQuota(int(pooledInsufficient.Required)),
					})),
					types.ErrorCodeInsufficientUserQuota,
					insufficientBillingStatus(s.relayInfo),
					types.ErrOptionWithSkipRetry(),
					types.ErrOptionWithNoRecordErrorLog(),
				)
			}
			return types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgBillingPooledInsufficient, map[string]any{
					"SubscriptionAvailable": logger.FormatQuota(int(pooledInsufficient.SubscriptionAvailable)),
					"WalletAvailable":       logger.FormatQuota(int(pooledInsufficient.WalletAvailable)),
					"Required":              logger.FormatQuota(int(pooledInsufficient.Required)),
					"Shortfall":             logger.FormatQuota(int(pooledInsufficient.Shortfall)),
				})),
				types.ErrorCodeInsufficientUserQuota,
				insufficientBillingStatus(s.relayInfo),
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithNoRecordErrorLog(),
			)
		}
		if errors.Is(err, model.ErrNoActiveSubscription) || errors.Is(err, model.ErrSubscriptionQuotaInsufficient) {
			return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgBillingSubscriptionInsufficient, map[string]any{"Error": err.Error()})), types.ErrorCodeInsufficientUserQuota, insufficientBillingStatus(s.relayInfo), types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		// Surface the strict-decrement reject from DecreaseUserQuotaStrict as a
		// clean insufficient-quota response instead of a generic 500. Cursor
		// Agent uses 402; ordinary channels retain their legacy 403 contract.
		// Covers the TOCTOU race where two pre-consumes contend for one balance.
		if errors.Is(err, model.ErrBeefTVTeamQuotaInsufficient) || errors.Is(err, model.ErrBeefTVTeamMemberLimitExceeded) {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, insufficientBillingStatus(s.relayInfo), types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		if errors.Is(err, model.ErrBeefTVTeamMemberFrozen) ||
			errors.Is(err, model.ErrBeefTVTeamInactive) ||
			errors.Is(err, model.ErrBeefTVTeamMemberNotFound) ||
			errors.Is(err, model.ErrBeefTVTeamNotFound) {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		if errors.Is(err, model.ErrInsufficientWalletQuota) {
			return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgBillingWalletInsufficientRace, map[string]any{"Error": err.Error()})), types.ErrorCodeInsufficientUserQuota, insufficientBillingStatus(s.relayInfo), types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}

	s.preConsumedQuota = effectiveQuota

	// ---- 同步 RelayInfo 兼容字段 ----
	s.syncRelayInfo()

	return nil
}

// shouldTrust 统一信任额度检查，适用于钱包和订阅。
func (s *BillingSession) shouldTrust(c *gin.Context) bool {
	if s.relayInfo.WalletMarket == model.WalletMarketEnterprise {
		return false
	}

	// 异步任务（ForcePreConsume=true）必须预扣全额，不允许信任旁路
	if s.relayInfo.ForcePreConsume {
		return false
	}

	trustQuota := common.GetTrustQuota()
	if trustQuota <= 0 {
		return false
	}

	// 检查令牌是否充足
	tokenTrusted := s.relayInfo.TokenUnlimited
	if !tokenTrusted {
		tokenQuota := c.GetInt("token_quota")
		tokenTrusted = tokenQuota > trustQuota
	}
	if !tokenTrusted {
		return false
	}

	// 复合(月卡 fallback)资金来源一律禁用信任旁路：信任旁路会把 effectiveQuota 置 0，
	// 导致 preConsumedQuota 与两段实际锁定额不一致，且丧失预扣保护。
	if _, ok := s.funding.(*CompositeFunding); ok {
		return false
	}
	if _, ok := s.funding.(*PooledFunding); ok {
		return false
	}
	if _, ok := s.funding.(*TeamWalletFunding); ok {
		return false
	}

	switch s.funding.Source() {
	case BillingSourceWallet:
		return s.relayInfo.UserQuota > trustQuota
	case BillingSourceSubscription:
		// 订阅不能启用信任旁路。原因：
		// 1. PreConsumeUserSubscription 要求 amount>0 来创建预扣记录并锁定订阅
		// 2. SubscriptionFunding.PreConsume 忽略参数，始终用 s.amount 预扣
		// 3. 若信任旁路将 effectiveQuota 设为 0，会导致 preConsumedQuota 与实际订阅预扣不一致
		return false
	default:
		return false
	}
}

// syncRelayInfo 将 BillingSession 的状态同步到 RelayInfo 的兼容字段上。
func (s *BillingSession) syncRelayInfo() {
	info := s.relayInfo
	info.FinalPreConsumedQuota = s.preConsumedQuota
	info.BillingSource = s.funding.Source()
	info.SubscriptionPostDelta = 0

	clearSub := func() {
		info.SubscriptionId = 0
		info.SubscriptionPreConsumed = 0
		info.SubscriptionAllocations = nil
		info.SubscriptionAmountTotal = 0
		info.SubscriptionAmountUsedAfterPreConsume = 0
		info.SubscriptionPlanId = 0
		info.SubscriptionPlanTitle = ""
	}

	switch f := s.funding.(type) {
	case *TeamWalletFunding:
		info.WalletPreConsumed = int64(f.consumed)
		clearSub()
	case *SubscriptionFunding:
		info.SubscriptionAllocations = nil
		info.SubscriptionId = f.subscriptionId
		info.SubscriptionPreConsumed = f.preConsumed
		info.WalletPreConsumed = 0
		info.SubscriptionAmountTotal = f.AmountTotal
		info.SubscriptionAmountUsedAfterPreConsume = f.AmountUsedAfter
		info.SubscriptionPlanId = f.PlanId
		info.SubscriptionPlanTitle = f.PlanTitle
	case *CompositeFunding:
		info.SubscriptionAllocations = nil
		info.WalletPreConsumed = f.walletPreConsumed
		if f.sub != nil && f.subPreConsumed > 0 {
			info.SubscriptionId = f.sub.subscriptionId
			info.SubscriptionPreConsumed = f.subPreConsumed
			info.SubscriptionAmountTotal = f.sub.AmountTotal
			info.SubscriptionAmountUsedAfterPreConsume = f.sub.AmountUsedAfter
			info.SubscriptionPlanId = f.sub.PlanId
			info.SubscriptionPlanTitle = f.sub.PlanTitle
		} else {
			clearSub()
		}
	case *PooledFunding:
		info.WalletPreConsumed = f.walletPreConsumed
		info.SubscriptionPreConsumed = f.subPreConsumed
		info.SubscriptionId = f.singleSubscriptionId
		info.SubscriptionAllocations = append(
			info.SubscriptionAllocations[:0],
			f.allocationBreakdown...,
		)
		info.SubscriptionAmountTotal = f.subscriptionTotal
		info.SubscriptionAmountUsedAfterPreConsume = f.subscriptionUsed
		info.UserQuota = f.walletRemaining
		info.SubscriptionPlanId = 0
		info.SubscriptionPlanTitle = ""
		if f.singleSubscriptionId > 0 {
			if planInfo, err := model.GetSubscriptionPlanInfoByUserSubscriptionId(f.singleSubscriptionId); err == nil && planInfo != nil {
				info.SubscriptionPlanId = planInfo.PlanId
				info.SubscriptionPlanTitle = planInfo.PlanTitle
			}
		}
	default: // WalletFunding
		info.WalletPreConsumed = int64(s.preConsumedQuota)
		clearSub()
	}
}

// ---------------------------------------------------------------------------
// NewBillingSession 工厂 — 根据计费偏好创建会话并处理回退
// ---------------------------------------------------------------------------

func clampQuotaInt64ToInt(v int64) int {
	if v > int64(math.MaxInt) {
		return math.MaxInt
	}
	if v < int64(math.MinInt) {
		return math.MinInt
	}
	return int(v)
}

func formatEnterpriseQuotaInt64(quota int64) string {
	return fmt.Sprintf("¥%.6f", float64(quota)/common.QuotaPerUnit)
}

// NewBillingSession 根据用户计费偏好创建 BillingSession，处理 subscription_first / wallet_first 的回退。
func NewBillingSession(c *gin.Context, relayInfo *relaycommon.RelayInfo, preConsumedQuota int) (*BillingSession, *types.NewAPIError) {
	if relayInfo == nil {
		return nil, types.NewError(fmt.Errorf("relayInfo is nil"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	// Strict team billing isolation: enterprise team requests spend ONLY the team pool
	// and must check team/member state BEFORE touching the caller's personal wallet
	// (a team member may legitimately have ¥0 personal balance).
	if isEnterpriseTeamRelay(relayInfo) {
		state, err := model.GetBeefTVTeamBillingState(relayInfo.TeamID, relayInfo.UserId, time.Now())
		if err != nil {
			if errors.Is(err, model.ErrBeefTVTeamNotFound) ||
				errors.Is(err, model.ErrBeefTVTeamInactive) ||
				errors.Is(err, model.ErrBeefTVTeamMemberNotFound) ||
				errors.Is(err, model.ErrBeefTVTeamMemberFrozen) {
				return nil, types.NewErrorWithStatusCode(
					err,
					types.ErrorCodeAccessDenied,
					http.StatusForbidden,
					types.ErrOptionWithSkipRetry(),
					types.ErrOptionWithNoRecordErrorLog(),
				)
			}
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if model.TeamModelExcluded(state.Member.ExcludedModels, relayInfo.OriginModelName) {
			return nil, types.NewErrorWithStatusCode(model.ErrBeefTVTeamModelExcluded, types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		if state.Team.Quota < 0 {
			return nil, types.NewErrorWithStatusCode(
				model.ErrBeefTVTeamQuotaInsufficient,
				types.ErrorCodeInsufficientUserQuota,
				http.StatusPaymentRequired,
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithNoRecordErrorLog(),
			)
		}
		if state.Team.Quota <= 0 || state.Team.Quota < int64(preConsumedQuota) {
			return nil, types.NewErrorWithStatusCode(
				model.ErrBeefTVTeamQuotaInsufficient,
				types.ErrorCodeInsufficientUserQuota,
				insufficientBillingStatus(relayInfo),
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithNoRecordErrorLog(),
			)
		}
		if state.MemberHasLimit && (state.MemberRemaining <= 0 || state.MemberRemaining < int64(preConsumedQuota)) {
			msg := fmt.Sprintf("已达到你在当前团队的消费限额（个人剩余限额 %s，本次预估需要 %s），请联系团队管理员调整限额",
				formatEnterpriseQuotaInt64(state.MemberRemaining),
				formatEnterpriseQuotaInt64(int64(preConsumedQuota)))
			return nil, types.NewErrorWithStatusCode(
				errors.New(msg),
				types.ErrorCodeInsufficientUserQuota,
				insufficientBillingStatus(relayInfo),
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithNoRecordErrorLog(),
			)
		}
		relayInfo.UserQuota = clampQuotaInt64ToInt(state.EffectiveQuota)
		teamFunding := &TeamWalletFunding{
			teamId: relayInfo.TeamID,
			userId: relayInfo.UserId,
		}
		session := &BillingSession{
			relayInfo: relayInfo,
			funding:   teamFunding,
		}
		if apiErr := session.preConsume(c, preConsumedQuota); apiErr != nil {
			return nil, apiErr
		}
		relayInfo.TeamBillingMonth = teamFunding.billingMonth
		return session, nil
	}

	walletQuota, err := model.GetUserQuotaForMarket(relayInfo.UserId, relayInfo.WalletMarket, false)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
	}
	if walletQuota < 0 {
		message := i18n.T(c, i18n.MsgBillingNegativeBalance, map[string]any{
			"Balance": formatWalletQuota(relayInfo.WalletMarket, walletQuota),
			"Zero":    formatWalletQuota(relayInfo.WalletMarket, 0),
		})
		return nil, types.NewErrorWithStatusCode(
			errors.New(message),
			types.ErrorCodeInsufficientUserQuota,
			http.StatusPaymentRequired,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithNoRecordErrorLog(),
		)
	}
	relayInfo.UserQuota = walletQuota

	pref := common.NormalizeBillingPreference(relayInfo.UserSetting.BillingPreference)

	// 钱包路径需要先检查用户额度
	tryWallet := func() (*BillingSession, *types.NewAPIError) {
		if common.IsBizCreditsEnabled() && relayInfo.WalletMarket == model.WalletMarketEnterprise {
			if _, expErr := model.ExpireDueBizCreditLotsForUser(relayInfo.UserId, time.Now()); expErr != nil {
				return nil, types.NewError(expErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
			}
		}
		userQuota, err := model.GetUserQuotaForMarket(relayInfo.UserId, relayInfo.WalletMarket, false)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if userQuota <= 0 {
			message := i18n.T(c, i18n.MsgBillingWalletInsufficient, map[string]any{
				"Balance": formatWalletQuota(relayInfo.WalletMarket, userQuota),
			})
			return nil, types.NewErrorWithStatusCode(
				errors.New(message),
				types.ErrorCodeInsufficientUserQuota, insufficientBillingStatus(relayInfo),
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		if userQuota-preConsumedQuota < 0 {
			message := i18n.T(c, i18n.MsgBillingWalletInsufficientEstimate, map[string]any{
				"Balance":  formatWalletQuota(relayInfo.WalletMarket, userQuota),
				"Required": formatWalletQuota(relayInfo.WalletMarket, preConsumedQuota),
			})
			return nil, types.NewErrorWithStatusCode(
				errors.New(message),
				types.ErrorCodeInsufficientUserQuota, insufficientBillingStatus(relayInfo),
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		relayInfo.UserQuota = userQuota

		session := &BillingSession{
			relayInfo: relayInfo,
			funding: &WalletFunding{
				userId: relayInfo.UserId,
				market: relayInfo.WalletMarket,
			},
		}
		if apiErr := session.preConsume(c, preConsumedQuota); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	// Global calls spend only the independent USD wallet. Domestic balances,
	// subscriptions and promotional grants are not portable to this pricebook.
	if relayInfo.WalletMarket == model.WalletMarketGlobal || relayInfo.WalletMarket == model.WalletMarketEnterprise {
		return tryWallet()
	}

	consumeOrder := common.NormalizeSubscriptionConsumeOrder(relayInfo.UserSetting.SubscriptionConsumeOrder)

	tryPooled := func() (*BillingSession, *types.NewAPIError) {
		poolConsume := preConsumedQuota
		if poolConsume <= 0 {
			poolConsume = 1
		}
		session := &BillingSession{
			relayInfo: relayInfo,
			funding: &PooledFunding{
				requestId:    relayInfo.RequestId,
				userId:       relayInfo.UserId,
				modelName:    relayInfo.OriginModelName,
				groupName:    relayInfo.UsingGroup,
				preference:   pref,
				consumeOrder: consumeOrder,
			},
		}
		if apiErr := session.preConsume(c, poolConsume); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	trySubscription := func() (*BillingSession, *types.NewAPIError) {
		subConsume := int64(preConsumedQuota)
		if subConsume <= 0 {
			subConsume = 1
		}
		session := &BillingSession{
			relayInfo: relayInfo,
			funding: &SubscriptionFunding{
				requestId:    relayInfo.RequestId,
				userId:       relayInfo.UserId,
				modelName:    relayInfo.OriginModelName,
				amount:       subConsume,
				consumeOrder: consumeOrder,
			},
		}
		// 必须传 subConsume 而非 preConsumedQuota，保证 SubscriptionFunding.amount、
		// preConsume 参数和 FinalPreConsumedQuota 三者一致，避免订阅多扣费。
		if apiErr := session.preConsume(c, int(subConsume)); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	// tryComposite: 月卡(订阅)额度优先消耗，缺口溢出钱包余额（monthly-card fallback）。
	tryComposite := func() (*BillingSession, *types.NewAPIError) {
		_, available, unlimited, err := model.GetActiveSubscriptionAvailableQuota(relayInfo.UserId)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		want := int64(preConsumedQuota)
		var subWant int64
		if unlimited {
			subWant = want
		} else if available > 0 {
			subWant = available
			if subWant > want {
				subWant = want
			}
		}
		walletWant := want - subWant
		if walletWant < 0 {
			walletWant = 0
		}

		// 钱包侧预检查（仅针对溢出段）
		userQuota, qerr := model.GetUserQuotaForMarket(relayInfo.UserId, relayInfo.WalletMarket, false)
		if qerr != nil {
			return nil, types.NewError(qerr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		relayInfo.UserQuota = userQuota
		if walletWant > 0 && int64(userQuota)-walletWant < 0 {
			return nil, types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgBillingCompositeWalletInsufficient, map[string]any{
					"SubscriptionAvailable": logger.FormatQuota(int(subWant)),
					"WalletAvailable":       logger.FormatQuota(userQuota),
					"WalletRequired":        logger.FormatQuota(int(walletWant)),
				})),
				types.ErrorCodeInsufficientUserQuota, insufficientBillingStatus(relayInfo),
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}

		var subFunding *SubscriptionFunding
		if subWant > 0 {
			subFunding = &SubscriptionFunding{
				requestId:    relayInfo.RequestId,
				userId:       relayInfo.UserId,
				modelName:    relayInfo.OriginModelName,
				amount:       subWant, // 仅信息性；partial 路径以 PreConsume 实参为准
				consumeOrder: consumeOrder,
			}
		}
		session := &BillingSession{
			relayInfo: relayInfo,
			funding: &CompositeFunding{
				sub: subFunding,
				wallet: &WalletFunding{
					userId: relayInfo.UserId,
					market: relayInfo.WalletMarket,
				},
			},
		}
		if apiErr := session.preConsume(c, preConsumedQuota); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	poolEnabled := operation_setting.IsSubscriptionPoolEnabledForUser(relayInfo.UserId) && !relayInfo.ForcePreConsume
	if poolEnabled {
		switch pref {
		case "subscription_only", "wallet_first":
			return tryPooled()
		case "subscription_first":
			if operation_setting.GetQuotaSetting().EnableSubscriptionWalletFallback {
				return tryPooled()
			}
		}
	}

	switch pref {
	case "subscription_only":
		return trySubscription()
	case "wallet_only":
		return tryWallet()
	case "wallet_first":
		session, err := tryWallet()
		if err != nil {
			if err.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				return trySubscription()
			}
			return nil, err
		}
		return session, nil
	case "subscription_first":
		fallthrough
	default:
		hasSub, subCheckErr := model.HasActiveUserSubscription(relayInfo.UserId)
		if subCheckErr != nil {
			return nil, types.NewError(subCheckErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if !hasSub {
			return tryWallet()
		}
		// 月卡 fallback：开关打开 且 非异步任务 → 走 composite（月卡优先 + 缺口溢出钱包）。
		// 异步任务（ForcePreConsume）永不走 composite，只用钱包，避免持久化双桶 split。
		if operation_setting.GetQuotaSetting().EnableSubscriptionWalletFallback && !relayInfo.ForcePreConsume {
			return tryComposite()
		}
		session, apiErr := trySubscription()
		if apiErr != nil {
			if apiErr.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				return tryWallet()
			}
			return nil, apiErr
		}
		return session, nil
	}
}

func formatWalletQuota(market string, quota int) string {
	if market == model.WalletMarketEnterprise {
		return fmt.Sprintf("¥%.6f", float64(quota)/common.QuotaPerUnit)
	}
	if market != model.WalletMarketGlobal {
		return logger.FormatQuota(quota)
	}
	sign := ""
	value := float64(quota) / common.QuotaPerUnit
	if value < 0 {
		sign = "-"
		value = -value
	}
	return fmt.Sprintf("%s$%.6f", sign, value)
}
