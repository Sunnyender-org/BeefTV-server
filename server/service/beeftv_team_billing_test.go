package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func setupTeamBillingFixtures(t *testing.T, teamPoolQuota int64, memberPersonalEnterpriseQuota int, memberLimitMode string, memberLimitQuota int64) (ownerID, memberID int, team *model.BeefTVTeam) {
	t.Helper()
	mcSetup(t)
	mcSetFlag(t, true)
	mcSetPoolMode(t, "on", nil)
	require.NoError(t, model.DB.AutoMigrate(
		&model.BeefTVMembershipPlan{},
		&model.BeefTVMembership{},
		&model.BeefTVTeam{},
		&model.BeefTVTeamMember{},
		&model.BeefTVTeamInvite{},
		&model.BeefTVTeamWalletLedger{},
	))
	for _, tbl := range []string{
		"beeftv_membership_plans",
		"beeftv_memberships",
		"beeftv_teams",
		"beeftv_team_members",
		"beeftv_team_invites",
		"beeftv_team_wallet_ledgers",
	} {
		require.NoError(t, model.DB.Exec("DELETE FROM "+tbl).Error)
	}
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())

	ownerID = mcCreateUser(t, 10000)
	memberID = mcCreateUser(t, 20000) // domestic wallet ¥20000 units — must NEVER be touched
	if teamPoolQuota > 0 {
		require.NoError(t, model.IncreaseUserQuotaForMarket(ownerID, model.WalletMarketEnterprise, int(teamPoolQuota)))
	}
	if memberPersonalEnterpriseQuota > 0 {
		require.NoError(t, model.IncreaseUserQuotaForMarket(memberID, model.WalletMarketEnterprise, memberPersonalEnterpriseQuota))
	}

	now := time.Now()
	var err error
	team, _, err = model.CreateBeefTVTeamForAdmin(ownerID, "计费隔离测试团队", 5, 30, now)
	require.NoError(t, err)
	if teamPoolQuota > 0 {
		team, _, err = model.TransferBeefTVTeamWallet(team.PublicID, ownerID, "to_team", teamPoolQuota, "", "tx_team_setup", now)
		require.NoError(t, err)
	}
	_, code, err := model.CreateBeefTVTeamInvite(model.BeefTVCreateInviteParams{
		TeamPublicID:    team.PublicID,
		ActorUserID:     ownerID,
		Role:            model.BeefTVTeamRoleMember,
		LimitMode:       memberLimitMode,
		SpendLimitQuota: memberLimitQuota,
		MaxUses:         5,
		ExpiresHours:    24,
	}, now)
	require.NoError(t, err)
	_, _, err = model.AcceptBeefTVTeamInvite(code, memberID, now)
	require.NoError(t, err)
	return ownerID, memberID, team
}

func TestTeamBillingSessionZeroPersonalBalanceSucceeds(t *testing.T) {
	_, memberID, team := setupTeamBillingFixtures(t, 1000, 0, model.BeefTVLimitModeUnlimited, 0)

	info := mcRelayInfo(memberID, "team-zero-personal")
	info.WalletMarket = model.WalletMarketEnterprise
	info.TeamID = team.ID
	info.TeamPublicID = team.PublicID

	// PreConsume 300 succeeds even though member personal enterprise balance is 0!
	require.Nil(t, PreConsumeBilling(mcCtx(), 300, info))
	require.NotNil(t, info.Billing)
	require.Equal(t, BillingSourceTeam, info.BillingSource)

	// Settle actual cost = 180 (refunds 120 to team pool). Second settle is idempotent.
	require.NoError(t, info.Billing.Settle(180))
	require.NoError(t, info.Billing.Settle(180))

	freshTeam, err := model.GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.EqualValues(t, 820, freshTeam.Quota)
	require.EqualValues(t, 180, freshTeam.UsedQuota)
	require.EqualValues(t, 1, freshTeam.RequestCount)

	// Member personal enterprise and domestic wallets remain completely untouched.
	entQ, err := model.GetUserQuotaForMarket(memberID, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Zero(t, entQ)
	require.Equal(t, 20000, mcUserQuota(t, memberID))
}

func TestTeamBillingSessionStrictNoFallbackToPersonalWallet(t *testing.T) {
	// Team pool has only 50, member has 5000 in personal enterprise wallet!
	ownerID, memberID, team := setupTeamBillingFixtures(t, 50, 5000, model.BeefTVLimitModeMonthly, 100)

	info := mcRelayInfo(memberID, "team-no-fallback-pool")
	info.WalletMarket = model.WalletMarketEnterprise
	info.TeamID = team.ID
	info.TeamPublicID = team.PublicID

	// Case 1: Request exceeds team pool (80 > 50) -> MUST fail cleanly, NEVER fall back to member's 5000 personal wallet,
	// AND must NOT leak exact team cash balance in the error message to a regular member!
	errResp := PreConsumeBilling(mcCtx(), 80, info)
	require.NotNil(t, errResp)
	require.Equal(t, 403, errResp.StatusCode)
	require.Equal(t, "insufficient_user_quota", string(errResp.GetErrorCode()))
	require.NotContains(t, errResp.Error(), "¥", "regular member must not see exact team cash balance in billing errors")

	// VideoReservationTaskError must also hide team pool balance from regular members,
	// while reporting only the member's own remaining cap on ErrBeefTVTeamMemberLimitExceeded.
	vidPoolErr := VideoReservationTaskError(mcCtx(), info, model.ErrBeefTVTeamQuotaInsufficient, 80)
	require.NotNil(t, vidPoolErr.Data)
	poolDetails := vidPoolErr.Data.(*VideoReservationDetails)
	require.Nil(t, poolDetails.AvailableQuota, "regular member must not receive team pool AvailableQuota")

	vidCapErr := VideoReservationTaskError(mcCtx(), info, model.ErrBeefTVTeamMemberLimitExceeded, 120)
	capDetails := vidCapErr.Data.(*VideoReservationDetails)
	require.NotNil(t, capDetails.AvailableQuota)
	require.Equal(t, 100, *capDetails.AvailableQuota, "member cap error must report personal cap remaining, not team pool balance")

	entQ, err := model.GetUserQuotaForMarket(memberID, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 5000, entQ, "personal enterprise wallet must never be touched on team pool exhaustion")

	// Top up team pool to 500 so member cap (100) is tested.
	require.NoError(t, model.IncreaseUserQuotaForMarket(ownerID, model.WalletMarketEnterprise, 500))
	_, _, err = model.TransferBeefTVTeamWallet(team.PublicID, ownerID, "to_team", 500, "", "tx_more", time.Now())
	require.NoError(t, err)

	// Case 2: Request exceeds member monthly cap (120 > 100) -> MUST fail cleanly, NEVER fall back to member personal wallet!
	infoCap := mcRelayInfo(memberID, "team-no-fallback-cap")
	infoCap.WalletMarket = model.WalletMarketEnterprise
	infoCap.TeamID = team.ID
	infoCap.TeamPublicID = team.PublicID
	errCap := PreConsumeBilling(mcCtx(), 120, infoCap)
	require.NotNil(t, errCap)
	require.Equal(t, 403, errCap.StatusCode)
	require.Equal(t, "insufficient_user_quota", string(errCap.GetErrorCode()))

	entQ, err = model.GetUserQuotaForMarket(memberID, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 5000, entQ, "personal enterprise wallet must never be touched on member cap exceeded")

	// Case 3: Freeze member -> MUST fail with 403, NEVER fall back to personal wallet!
	frozen := model.BeefTVTeamMemberStatusFrozen
	_, err = model.UpdateBeefTVTeamMember(model.BeefTVUpdateMemberParams{
		TeamPublicID: team.PublicID,
		ActorUserID:  ownerID,
		TargetUserID: memberID,
		Status:       &frozen,
	})
	require.NoError(t, err)

	infoFrozen := mcRelayInfo(memberID, "team-no-fallback-frozen")
	infoFrozen.WalletMarket = model.WalletMarketEnterprise
	infoFrozen.TeamID = team.ID
	infoFrozen.TeamPublicID = team.PublicID
	errFrozen := PreConsumeBilling(mcCtx(), 10, infoFrozen)
	require.NotNil(t, errFrozen)
	require.Equal(t, 403, errFrozen.StatusCode)

	entQ, err = model.GetUserQuotaForMarket(memberID, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 5000, entQ, "personal enterprise wallet must never be touched for frozen team member")
}

func TestTeamBillingSessionExcludedModel(t *testing.T) {
	owner, member, team := setupTeamBillingFixtures(t, 1000, 500, model.BeefTVLimitModeUnlimited, 0)
	excluded := []string{"gpt-image-1"}
	params := model.BeefTVUpdateMemberParams{TeamPublicID: team.PublicID, ActorUserID: owner, TargetUserID: member, ExcludedModels: &excluded}
	_, err := model.UpdateBeefTVTeamMember(params)
	require.NoError(t, err)
	info := mcRelayInfo(member, "team-exclusions")
	info.TeamID, info.TeamPublicID, info.WalletMarket = team.ID, team.PublicID, model.WalletMarketEnterprise
	info.OriginModelName = "gpt-image-1"
	denied := PreConsumeBilling(mcCtx(), 100, info)
	require.NotNil(t, denied)
	require.Equal(t, 403, denied.StatusCode)
	fresh, err := model.GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1000, fresh.Quota)
	excluded = []string{}
	_, err = model.UpdateBeefTVTeamMember(params)
	require.NoError(t, err)
	require.Nil(t, PreConsumeBilling(mcCtx(), 100, info))
}
