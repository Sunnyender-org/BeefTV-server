package service

import (
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// VideoReservationDetails distinguishes the caller's funding limits while the
// existing error code/message prefix stays compatible with desktop clients.
// Available is a fresh read after rollback, not a historical balance snapshot.
type VideoReservationDetails struct {
	Reason          string   `json:"reason"`
	FundingSource   string   `json:"funding_source"`
	RequiredQuota   int      `json:"required_quota"`
	AvailableQuota  *int     `json:"available_quota,omitempty"`
	Currency        string   `json:"currency,omitempty"`
	RequiredAmount  *float64 `json:"required_amount,omitempty"`
	AvailableAmount *float64 `json:"available_amount,omitempty"`
}

func VideoReservationTaskError(c *gin.Context, info *relaycommon.RelayInfo, err error, requiredQuota int) *dto.TaskError {
	if IsTeamFundingForbidden(err) {
		result := TaskErrorWrapperLocal(err, string(types.ErrorCodeAccessDenied), http.StatusForbidden)
		result.UserFacing = true
		return result
	}
	status := http.StatusServiceUnavailable
	if IsVideoFundingInsufficient(err) {
		status = http.StatusPaymentRequired
	}
	result := TaskErrorWrapperLocal(VideoSubmissionError(err), string(types.ErrorCodeVideoReservationFailed), status)
	if status != http.StatusPaymentRequired {
		return result
	}
	result.UserFacing = true
	details := &VideoReservationDetails{RequiredQuota: requiredQuota}
	switch {
	case errors.Is(err, model.ErrTokenQuotaInsufficient):
		details.Reason, details.FundingSource = "token_quota_insufficient", "token"
		var token model.Token
		if model.DB.WithContext(c.Request.Context()).Select("id", "remain_quota").Where("id = ? AND user_id = ?", info.TokenId, info.UserId).First(&token).Error == nil {
			details.AvailableQuota = common.GetPointer(token.RemainQuota)
		}
	case errors.Is(err, model.ErrBeefTVTeamQuotaInsufficient):
		details.Reason, details.FundingSource = "team_quota_insufficient", "team"
		// Role-based privacy: never expose exact team cash pool balance to regular members.
		if info.TeamID > 0 {
			if state, e := model.GetBeefTVTeamBillingState(info.TeamID, info.UserId, time.Now()); e == nil {
				if state.Member.Status == model.BeefTVTeamMemberStatusActive &&
					(state.Member.Role == model.BeefTVTeamRoleOwner || state.Member.Role == model.BeefTVTeamRoleAdmin) {
					avail := clampQuotaInt64ToInt(state.Team.Quota)
					details.AvailableQuota = common.GetPointer(avail)
				}
			}
		}
	case errors.Is(err, model.ErrBeefTVTeamMemberLimitExceeded):
		details.Reason, details.FundingSource = "team_member_limit_exceeded", "team"
		// Only report the caller's own remaining personal spend cap, never the team pool balance.
		if info.TeamID > 0 {
			if state, e := model.GetBeefTVTeamBillingState(info.TeamID, info.UserId, time.Now()); e == nil && state.MemberHasLimit {
				avail := clampQuotaInt64ToInt(state.MemberRemaining)
				details.AvailableQuota = common.GetPointer(avail)
			}
		}
	case errors.Is(err, model.ErrInsufficientWalletQuota):
		details.Reason, details.FundingSource = "wallet_quota_insufficient", "wallet"
		if wallet, e := model.GetUserWalletForMarketWithDB(model.DB.WithContext(c.Request.Context()), info.UserId, info.WalletMarket); e == nil {
			details.AvailableQuota = common.GetPointer(wallet.Quota)
		}
	case errors.Is(err, model.ErrNoActiveSubscription):
		details.Reason, details.FundingSource = "subscription_inactive", "subscription"
	case errors.Is(err, model.ErrSubscriptionQuotaInsufficient):
		details.Reason, details.FundingSource = "subscription_quota_insufficient", "subscription"
	}
	details.Currency = c.GetString("billing_currency")
	if info.WalletMarket == model.WalletMarketEnterprise {
		details.Currency = "CNY"
	}
	if info.WalletMarket == model.WalletMarketGlobal {
		details.Currency = "USD"
	}
	if details.Currency != "" {
		details.RequiredAmount = common.GetPointer(float64(requiredQuota) / common.QuotaPerUnit)
		if details.AvailableQuota != nil {
			details.AvailableAmount = common.GetPointer(float64(*details.AvailableQuota) / common.QuotaPerUnit)
		}
	}
	result.Data = details
	return result
}
