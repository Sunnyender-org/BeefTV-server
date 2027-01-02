package model

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func setupBeefTVTeamTestTables(t *testing.T) {
	t.Helper()
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(
		&BeefTVMembershipPlan{},
		&BeefTVMembership{},
		&BeefTVMembershipOrder{},
		&BeefTVTeam{},
		&BeefTVTeamMember{},
		&BeefTVTeamInvite{},
		&BeefTVTeamWalletLedger{},
		&Option{},
		&Task{},
		&Token{},
		&VideoSubmission{},
		&VideoAdmissionGate{},
		&VideoBatch{},
		&VideoBatchItem{},
		&VideoPoll{},
	))
	for _, tbl := range []string{
		"beeftv_membership_plans",
		"beeftv_memberships",
		"beeftv_membership_orders",
		"beeftv_teams",
		"beeftv_team_members",
		"beeftv_team_invites",
		"beeftv_team_wallet_ledgers",
		"video_batch_items",
		"video_batches",
		"video_submissions",
		"video_polls",
		"tasks",
	} {
		require.NoError(t, DB.Exec("DELETE FROM "+tbl).Error)
	}
	require.NoError(t, DB.Where(&Option{Key: beefTVWebEntitlementBackfillOptionKey}).Delete(&Option{}).Error)
	require.NoError(t, DB.Where(&Option{Key: beefTVWebCopyV1OptionKey}).Delete(&Option{}).Error)
	require.NoError(t, EnsureDefaultBeefTVMembershipPlans())
}

func createEnterpriseTestUser(t *testing.T, domesticQuota int, enterpriseQuota int) *User {
	t.Helper()
	u := &User{
		Username:    "u_" + common.GetUUID()[:12],
		DisplayName: "Tester",
		Email:       common.GetUUID()[:8] + "@beeftv.local",
		AffCode:     common.GetUUID()[:8],
		Password:    "password",
		Quota:       domesticQuota,
		Status:      common.UserStatusEnabled,
	}
	require.NoError(t, DB.Create(u).Error)
	if enterpriseQuota > 0 {
		require.NoError(t, IncreaseUserQuotaForMarket(u.Id, WalletMarketEnterprise, enterpriseQuota))
	}
	return u
}

func TestBeefTVMembershipPlanSeedingAndLiveUpdate(t *testing.T) {
	setupBeefTVTeamTestTables(t)

	// Re-running EnsureDefaultBeefTVMembershipPlans must be idempotent.
	require.NoError(t, EnsureDefaultBeefTVMembershipPlans())
	plans, err := ListBeefTVMembershipPlans(true)
	require.NoError(t, err)
	require.Len(t, plans, 3)
	require.Equal(t, BeefTVPlanFree, plans[0].Code)
	require.Equal(t, BeefTVPlanPro, plans[1].Code)
	require.Equal(t, BeefTVPlanStudio, plans[2].Code)

	// Live-tune Pro plan price without code changes; non-zero monthly bonus quota is rejected in Phase A.
	newMonthly := int64(3900)
	updated, err := UpdateBeefTVMembershipPlan(BeefTVPlanPro, BeefTVPlanUpdateInput{
		MonthlyPriceFen: &newMonthly,
	})
	require.NoError(t, err)
	require.EqualValues(t, 3900, updated.MonthlyPriceFen)

	badBonus := 10 * 500000
	_, err = UpdateBeefTVMembershipPlan(BeefTVPlanPro, BeefTVPlanUpdateInput{
		MonthlyBonusQuota: &badBonus,
	})
	require.ErrorIs(t, err, ErrBeefTVInvalidInput)

	// EnsureDefaultBeefTVMembershipPlans must NOT overwrite customized values.
	require.NoError(t, EnsureDefaultBeefTVMembershipPlans())
	reloaded, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanPro)
	require.NoError(t, err)
	require.EqualValues(t, 3900, reloaded.MonthlyPriceFen)
}

func createAndCompleteTestMembershipOrder(t *testing.T, tradeNo string, params BeefTVMembershipOrderQuoteParams, now time.Time) (*BeefTVMembershipOrder, *BeefTVSubscribeResult, error) {
	t.Helper()
	quote, err := PrepareBeefTVMembershipOrderQuote(params, now)
	if err != nil {
		return nil, nil, err
	}
	order := &BeefTVMembershipOrder{
		TradeNo:       tradeNo,
		UserID:        params.UserID,
		Action:        quote.Action,
		PlanCode:      quote.PlanCode,
		PlanName:      quote.PlanName,
		BillingCycle:  quote.BillingCycle,
		TeamPublicID:  quote.TeamPublicID,
		TeamName:      quote.TeamName,
		ExtraSeats:    quote.ExtraSeats,
		AddSeats:      quote.AddSeats,
		AmountFen:     quote.AmountFen,
		Money:         float64(quote.AmountFen) / 100.0,
		PaymentMethod: "wechat_native",
		Status:        common.TopUpStatusPending,
		ExpiresAt:     now.Add(3 * time.Minute).Unix(),
		CreateTime:    now.Unix(),
		UpdatedAt:     now.Unix(),
	}
	if err := CreateBeefTVMembershipOrder(order); err != nil {
		return nil, nil, err
	}
	completed, res, _, err := CompleteBeefTVMembershipOrder(tradeNo, "wx_tx_"+tradeNo, quote.AmountFen, now)
	return completed, res, err
}

func TestBeefTVMembershipDirectOrderSubscribeRenewSeatsAndTOCTOU(t *testing.T) {
	setupBeefTVTeamTestTables(t)
	oldQPU := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQPU })

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	owner := createEnterpriseTestUser(t, 999*500000, 1000*500000)

	// Default effective personal membership is Free.
	effFree, err := ResolveEffectiveUserMembership(owner.Id, now.Unix())
	require.NoError(t, err)
	require.Equal(t, BeefTVPlanFree, effFree.PlanCode)

	// Subscribe to Pro monthly (¥29) via standalone cash order.
	_, proRes, err := createAndCompleteTestMembershipOrder(t, "WXMPRO000000000001", BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanPro,
		BillingCycle: BeefTVBillingCycleMonthly,
	}, now)
	require.NoError(t, err)
	require.EqualValues(t, 2900, proRes.PaidFen)
	require.EqualValues(t, 0, proRes.PaidQuota)
	require.Equal(t, BeefTVPlanPro, proRes.Membership.PlanCode)
	require.Equal(t, now.Add(30*24*time.Hour).Unix(), proRes.Membership.CurrentPeriodEnd)

	// Replaying CompleteBeefTVMembershipOrder on the same trade_no is strictly idempotent.
	replayed, _, transitioned, err := CompleteBeefTVMembershipOrder("WXMPRO000000000001", "wx_tx_WXMPRO000000000001", 2900, now.Add(time.Minute))
	require.NoError(t, err)
	require.False(t, transitioned)
	require.Equal(t, proRes.Membership.ID, replayed.MembershipID)

	// Both enterprise and domestic compute wallets remain 100% UNTOUCHED.
	entQuota, err := GetUserQuotaForMarket(owner.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 1000*500000, entQuota)
	domQuota, err := GetUserQuotaForMarket(owner.Id, WalletMarketDomestic, true)
	require.NoError(t, err)
	require.Equal(t, 999*500000, domQuota)

	// Renew Pro stacks another 30 days on top of existing CurrentPeriodEnd.
	_, proRenew, err := createAndCompleteTestMembershipOrder(t, "WXMPRO000000000002", BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanPro,
		BillingCycle: BeefTVBillingCycleMonthly,
	}, now.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, now.Add(60*24*time.Hour).Unix(), proRenew.Membership.CurrentPeriodEnd)

	// Fallback team name with 60-rune DisplayName truncates safely on settlement.
	longOwner := createEnterpriseTestUser(t, 0, 0)
	longName := "长名称测试用户零一二三四五六七八九零一二三四五六七八九零一二三四五六七八九零一二三四五六七八九零一二三四五六七八九零一二"
	require.NoError(t, DB.Model(&User{}).Where("id = ?", longOwner.Id).Update("display_name", longName).Error)
	_, longStudioRes, err := createAndCompleteTestMembershipOrder(t, "WXMSTDLONGNAME0001", BeefTVMembershipOrderQuoteParams{
		UserID:       longOwner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
	}, now)
	require.NoError(t, err)
	require.LessOrEqual(t, len([]rune(longStudioRes.Team.Name)), 60)

	// Subscribe to Studio monthly with 1 extra seat (¥299 + ¥49 = ¥348) -> 6 seats total.
	oneExtra := 1
	_, studioRes, err := createAndCompleteTestMembershipOrder(t, "WXMSTUDIO000000001", BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamName:     "后期主力团队",
		ExtraSeats:   &oneExtra,
	}, now)
	require.NoError(t, err)
	require.NotNil(t, studioRes.Team)
	require.EqualValues(t, 29900+4900, studioRes.PaidFen)
	require.Equal(t, 6, studioRes.Membership.SeatLimit)

	// Mid-cycle seat upgrade (+2 seats with 15 days left -> ceiling 1 billing month: 2 * 4900 = 9800 fen).
	halfTime := now.Add(15 * 24 * time.Hour)
	_, seatRes, err := createAndCompleteTestMembershipOrder(t, "WXMSTUDIOSEAT00001", BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionAddSeats,
		TeamPublicID: studioRes.Team.PublicID,
		AddSeats:     2,
	}, halfTime)
	require.NoError(t, err)
	require.Equal(t, 8, seatRes.Membership.SeatLimit)
	require.Equal(t, 3, seatRes.Membership.ExtraSeats)
	require.EqualValues(t, 9800, seatRes.PaidFen)

	// Confirm seat_upgrade ledger row was recorded with 0 delta_quota.
	ledgers, total, err := ListBeefTVTeamLedger(studioRes.Team.ID, 1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, "seat_upgrade", ledgers[0].EntryType)

	// Active Studio renewal MUST reject changing extra_seats at quote time.
	zeroExtra := 0
	_, err = PrepareBeefTVMembershipOrderQuote(BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamPublicID: studioRes.Team.PublicID,
		ExtraSeats:   &zeroExtra,
	}, halfTime)
	require.ErrorIs(t, err, ErrBeefTVInvalidSeatCount)

	// Pending conflicting team order guard: pending renew order blocks creating add_seats order.
	pendingRenewQuote, err := PrepareBeefTVMembershipOrderQuote(BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleYearly,
		TeamPublicID: studioRes.Team.PublicID,
	}, halfTime)
	require.NoError(t, err)
	require.Equal(t, 3, pendingRenewQuote.ExtraSeats)
	pendingRenewOrder := &BeefTVMembershipOrder{
		TradeNo:       "WXMCONFLICTRENEW01",
		UserID:        owner.Id,
		Action:        BeefTVMembershipOrderActionSubscribe,
		PlanCode:      pendingRenewQuote.PlanCode,
		PlanName:      pendingRenewQuote.PlanName,
		BillingCycle:  pendingRenewQuote.BillingCycle,
		TeamPublicID:  pendingRenewQuote.TeamPublicID,
		TeamName:      pendingRenewQuote.TeamName,
		ExtraSeats:    pendingRenewQuote.ExtraSeats,
		AmountFen:     pendingRenewQuote.AmountFen,
		Money:         float64(pendingRenewQuote.AmountFen) / 100.0,
		PaymentMethod: "wechat_native",
		Status:        common.TopUpStatusPending,
		ExpiresAt:     halfTime.Add(3 * time.Minute).Unix(),
		CreateTime:    halfTime.Unix(),
		UpdatedAt:     halfTime.Unix(),
	}
	require.NoError(t, CreateBeefTVMembershipOrder(pendingRenewOrder))
	_, err = PrepareBeefTVMembershipOrderQuote(BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionAddSeats,
		TeamPublicID: studioRes.Team.PublicID,
		AddSeats:     5,
	}, halfTime.Add(10*time.Second))
	require.ErrorIs(t, err, ErrBeefTVMembershipOrderConflict)

	// Even if a conflicting add_seats order somehow completed first (e.g. legacy pending),
	// settling an outdated subscribe order whose ExtraSeats no longer matches current.ExtraSeats MUST FAIL (no free seat arbitrage!).
	require.NoError(t, ExpireBeefTVMembershipOrder("WXMCONFLICTRENEW01", halfTime.Unix()))
	staleRenewOrder := &BeefTVMembershipOrder{
		TradeNo:       "WXMSTALERENEW00001",
		UserID:        owner.Id,
		Action:        BeefTVMembershipOrderActionSubscribe,
		PlanCode:      BeefTVPlanStudio,
		PlanName:      "Studio 团队版",
		BillingCycle:  BeefTVBillingCycleYearly,
		TeamPublicID:  studioRes.Team.PublicID,
		TeamName:      studioRes.Team.Name,
		ExtraSeats:    0, // priced for 0 extra seats, but team currently has 3!
		AmountFen:     298000,
		Money:         2980,
		PaymentMethod: "wechat_native",
		Status:        common.TopUpStatusPending,
		ExpiresAt:     halfTime.Add(3 * time.Minute).Unix(),
		CreateTime:    halfTime.Unix(),
		UpdatedAt:     halfTime.Unix(),
	}
	require.NoError(t, CreateBeefTVMembershipOrder(staleRenewOrder))
	_, _, _, err = CompleteBeefTVMembershipOrder("WXMSTALERENEW00001", "wx_stale_1", 298000, halfTime.Add(time.Minute))
	require.ErrorIs(t, err, ErrBeefTVMembershipOrderConflict)
	require.NoError(t, ExpireBeefTVMembershipOrder("WXMSTALERENEW00001", halfTime.Unix()))

	// Amount mismatch at settlement MUST FAIL.
	_, err = PrepareBeefTVMembershipOrderQuote(BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanPro,
		BillingCycle: BeefTVBillingCycleMonthly,
	}, halfTime)
	require.NoError(t, err)
	badAmtOrder := &BeefTVMembershipOrder{
		TradeNo:       "WXMBADAMOUNT000001",
		UserID:        owner.Id,
		Action:        BeefTVMembershipOrderActionSubscribe,
		PlanCode:      BeefTVPlanPro,
		PlanName:      "Pro 个人版",
		BillingCycle:  BeefTVBillingCycleMonthly,
		AmountFen:     2900,
		Money:         29,
		PaymentMethod: "wechat_native",
		Status:        common.TopUpStatusPending,
		ExpiresAt:     halfTime.Add(3 * time.Minute).Unix(),
		CreateTime:    halfTime.Unix(),
		UpdatedAt:     halfTime.Unix(),
	}
	require.NoError(t, CreateBeefTVMembershipOrder(badAmtOrder))
	_, _, _, err = CompleteBeefTVMembershipOrder("WXMBADAMOUNT000001", "wx_bad_amt", 100, halfTime.Add(time.Minute))
	require.ErrorIs(t, err, ErrBeefTVMembershipOrderAmountMismatch)

	// Active Studio renewal with ExtraSeats == nil preserves all 3 paid extra seats (8 seats total).
	_, renewKeepSeats, err := createAndCompleteTestMembershipOrder(t, "WXMSTUDIOKEEP00001", BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamPublicID: studioRes.Team.PublicID,
	}, halfTime)
	require.NoError(t, err)
	require.Equal(t, 8, renewKeepSeats.Membership.SeatLimit)
	require.Equal(t, 3, renewKeepSeats.Membership.ExtraSeats)
	require.EqualValues(t, 29900+3*4900, renewKeepSeats.PaidFen)

	// Add 5 extra members WITH cloud-sync seats (total 6 seated: owner + 5) then let membership expire:
	// renewing with extra_seats=0 (5 seats < 6 occupied cloud-sync seats) MUST be rejected at quote AND settlement!
	for i := 0; i < 5; i++ {
		m := createEnterpriseTestUser(t, 0, 0)
		_, _, addErr := AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
			ActorRole:        common.RoleRootUser,
			TeamPublicID:     studioRes.Team.PublicID,
			TargetUserID:     m.Id,
			Role:             BeefTVTeamRoleMember,
			CloudSyncEnabled: true,
		}, halfTime)
		require.NoError(t, addErr)
	}
	afterExpiry := time.Unix(renewKeepSeats.Membership.CurrentPeriodEnd+86400, 0)
	_, err = PrepareBeefTVMembershipOrderQuote(BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamPublicID: studioRes.Team.PublicID,
		ExtraSeats:   &zeroExtra,
	}, afterExpiry)
	require.ErrorIs(t, err, ErrBeefTVTeamSeatFull)

	// Also verify add_seats order created before expiry CANNOT settle after membership expires!
	preExpirySeatOrder := &BeefTVMembershipOrder{
		TradeNo:       "WXMEXPSEAT00000001",
		UserID:        owner.Id,
		Action:        BeefTVMembershipOrderActionAddSeats,
		PlanCode:      BeefTVPlanStudio,
		PlanName:      "Studio 团队版",
		BillingCycle:  BeefTVBillingCycleMonthly,
		TeamPublicID:  studioRes.Team.PublicID,
		TeamName:      studioRes.Team.Name,
		AddSeats:      2,
		AmountFen:     9800,
		Money:         98,
		PaymentMethod: "wechat_native",
		Status:        common.TopUpStatusPending,
		ExpiresAt:     afterExpiry.Add(3 * time.Minute).Unix(),
		CreateTime:    afterExpiry.Unix(),
		UpdatedAt:     afterExpiry.Unix(),
	}
	require.NoError(t, CreateBeefTVMembershipOrder(preExpirySeatOrder))
	_, _, _, err = CompleteBeefTVMembershipOrder("WXMEXPSEAT00000001", "wx_exp_seat", 9800, afterExpiry.Add(time.Minute))
	require.ErrorIs(t, err, ErrBeefTVStudioRequired)

	// Yearly Studio seat expansion caps per-seat fee at ExtraSeatYearlyFen (¥490, NOT 12*¥49=¥588).
	studioPlan, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanStudio)
	require.NoError(t, err)
	require.EqualValues(t, 49000*2, ComputeSeatExpansionPriceFen(studioPlan, BeefTVBillingCycleYearly, 2, now.Unix(), now.Add(360*24*time.Hour).Unix()))
}

func TestBeefTVTeamWalletTransferInvitesAndMemberGovernance(t *testing.T) {
	setupBeefTVTeamTestTables(t)
	oldQPU := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQPU })

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	owner := createEnterpriseTestUser(t, 0, 500*500000)
	admin := createEnterpriseTestUser(t, 0, 100*500000)
	member := createEnterpriseTestUser(t, 0, 0)
	extra := createEnterpriseTestUser(t, 0, 0)

	// Admin grants a 3-seat Studio team to owner.
	team, _, err := CreateBeefTVTeamForAdmin(owner.Id, "视觉制作组", 3, 30, now)
	require.NoError(t, err)

	// Transfer ¥200 in from owner personal enterprise wallet to team pool.
	updatedTeam, ledgerIn, err := TransferBeefTVTeamWallet(team.PublicID, owner.Id, "to_team", 200*500000, "预算转入", "tx_in_1", now)
	require.NoError(t, err)
	require.EqualValues(t, 200*500000, updatedTeam.Quota)
	require.Equal(t, BeefTVLedgerTransferIn, ledgerIn.EntryType)

	// Idempotent replay does not double-transfer.
	updatedReplay, ledgerReplay, err := TransferBeefTVTeamWallet(team.PublicID, owner.Id, "to_team", 200*500000, "预算转入", "tx_in_1", now)
	require.NoError(t, err)
	require.Equal(t, ledgerIn.ID, ledgerReplay.ID)
	require.EqualValues(t, 200*500000, updatedReplay.Quota)

	// Transfer ¥50 back out to owner personal wallet.
	updatedTeam, ledgerOut, err := TransferBeefTVTeamWallet(team.PublicID, owner.Id, "to_personal", 50*500000, "余额回收", "tx_out_1", now)
	require.NoError(t, err)
	require.EqualValues(t, 150*500000, updatedTeam.Quota)
	require.Equal(t, BeefTVLedgerTransferOut, ledgerOut.EntryType)

	ownerEnt, err := GetUserQuotaForMarket(owner.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 350*500000, ownerEnt)

	// Non-owner cannot transfer funds.
	_, _, err = TransferBeefTVTeamWallet(team.PublicID, admin.Id, "to_team", 10*500000, "", "tx_bad", now)
	require.ErrorIs(t, err, ErrBeefTVTeamPermissionDenied)

	// Invite admin (code stored as SHA-256 hash only) WITH cloud-sync seat.
	invAdmin, codeAdmin, err := CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID:     team.PublicID,
		ActorUserID:      owner.Id,
		Role:             BeefTVTeamRoleAdmin,
		CloudSyncEnabled: true,
		MaxUses:          1,
		ExpiresHours:     24,
	}, now)
	require.NoError(t, err)
	require.NotEqual(t, codeAdmin, invAdmin.TokenHash)
	require.Equal(t, HashBeefTVInviteCode(codeAdmin), invAdmin.TokenHash)

	_, mAdmin, err := AcceptBeefTVTeamInvite(codeAdmin, admin.Id, now)
	require.NoError(t, err)
	require.Equal(t, BeefTVTeamRoleAdmin, mAdmin.Role)
	require.True(t, mAdmin.CloudSyncEnabled)

	// Re-using exhausted invite fails.
	_, _, err = AcceptBeefTVTeamInvite(codeAdmin, member.Id, now)
	require.ErrorIs(t, err, ErrBeefTVTeamInviteInvalid)

	// Admin cannot invite another admin.
	_, _, err = CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID: team.PublicID,
		ActorUserID:  admin.Id,
		Role:         BeefTVTeamRoleAdmin,
		MaxUses:      1,
		ExpiresHours: 24,
	}, now)
	require.ErrorIs(t, err, ErrBeefTVTeamPermissionDenied)

	_, codeMember, err := CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID:     team.PublicID,
		ActorUserID:      admin.Id,
		Role:             BeefTVTeamRoleMember,
		LimitMode:        BeefTVLimitModeMonthly,
		SpendLimitQuota:  30 * 500000,
		CloudSyncEnabled: true,
		MaxUses:          5,
		ExpiresHours:     24,
	}, now)
	require.NoError(t, err)

	_, mMember, err := AcceptBeefTVTeamInvite(codeMember, member.Id, now)
	require.NoError(t, err)
	require.Equal(t, BeefTVLimitModeMonthly, mMember.LimitMode)
	require.EqualValues(t, 30*500000, mMember.SpendLimitQuota)
	require.True(t, mMember.CloudSyncEnabled)

	// Cloud-sync seat cap is 3 (owner + admin + member = 3): 4th user STILL joins compute team freely
	// (with CloudSyncEnabled=false), and trying to assign them a 4th cloud-sync seat fails with ErrBeefTVTeamSeatFull!
	_, mExtra, err := AcceptBeefTVTeamInvite(codeMember, extra.Id, now)
	require.NoError(t, err)
	require.False(t, mExtra.CloudSyncEnabled)
	enableSeat := true
	_, err = UpdateBeefTVTeamMember(BeefTVUpdateMemberParams{
		TeamPublicID:     team.PublicID,
		ActorUserID:      admin.Id,
		TargetUserID:     extra.Id,
		CloudSyncEnabled: &enableSeat,
	})
	require.ErrorIs(t, err, ErrBeefTVTeamSeatFull)

	// Admin freezes member.
	frozen := BeefTVTeamMemberStatusFrozen
	_, err = UpdateBeefTVTeamMember(BeefTVUpdateMemberParams{
		TeamPublicID: team.PublicID,
		ActorUserID:  admin.Id,
		TargetUserID: member.Id,
		Status:       &frozen,
	})
	require.NoError(t, err)

	// Frozen member can still voluntarily leave the team, freeing 1 cloud-sync seat!
	require.NoError(t, RemoveBeefTVTeamMember(team.PublicID, member.Id, member.Id))

	// Frozen/removed member MUST NOT self-rejoin using an old invite issued before they left!
	_, _, err = AcceptBeefTVTeamInvite(codeMember, member.Id, now.Add(time.Minute))
	require.ErrorIs(t, err, ErrBeefTVTeamInviteInvalid)

	// Now extra user can be granted the freed cloud-sync seat!
	mExtraUpdated, err := UpdateBeefTVTeamMember(BeefTVUpdateMemberParams{
		TeamPublicID:     team.PublicID,
		ActorUserID:      admin.Id,
		TargetUserID:     extra.Id,
		CloudSyncEnabled: &enableSeat,
	})
	require.NoError(t, err)
	require.True(t, mExtraUpdated.CloudSyncEnabled)

	// Extra user spends 20*500000, leaves, and is re-invited with a FRESH invite: spend history MUST be preserved!
	_, err = DecreaseTeamQuotaStrict(team.ID, extra.Id, 20*500000, now)
	require.NoError(t, err)
	require.NoError(t, RemoveBeefTVTeamMember(team.PublicID, extra.Id, extra.Id))
	// Pin updated_at to the deterministic test timeline so month-rollover assertions stay stable across calendar months.
	require.NoError(t, DB.Model(&BeefTVTeamMember{}).Where("team_id = ? AND user_id = ?", team.ID, extra.Id).UpdateColumn("updated_at", now.Add(time.Second).Unix()).Error)
	_, freshCode, err := CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID:    team.PublicID,
		ActorUserID:     admin.Id,
		Role:            BeefTVTeamRoleMember,
		LimitMode:       BeefTVLimitModeMonthly,
		SpendLimitQuota: 30 * 500000,
		MaxUses:         1,
		ExpiresHours:    24,
	}, now.Add(2*time.Second))
	require.NoError(t, err)
	_, rejoined, err := AcceptBeefTVTeamInvite(freshCode, extra.Id, now.Add(3*time.Second))
	require.NoError(t, err)
	require.EqualValues(t, 20*500000, rejoined.TotalUsedQuota)
	require.EqualValues(t, 20*500000, rejoined.MonthUsedQuota)
	require.EqualValues(t, 1, rejoined.RequestCount)

	// Owner cannot be removed or modified.
	require.ErrorIs(t, RemoveBeefTVTeamMember(team.PublicID, owner.Id, owner.Id), ErrBeefTVTeamCannotModifyOwner)
}

func TestBeefTVTeamComputeDebitRolloverRefundAndConcurrency(t *testing.T) {
	setupBeefTVTeamTestTables(t)
	cst := time.FixedZone("CST", 8*3600)
	dec31 := time.Date(2026, 12, 31, 23, 59, 50, 0, cst)
	jan01 := time.Date(2027, 1, 1, 0, 0, 10, 0, cst)

	owner := createEnterpriseTestUser(t, 0, 10000)
	member := createEnterpriseTestUser(t, 0, 0)
	team, _, err := CreateBeefTVTeamForAdmin(owner.Id, "并发与月限额测试团队", 5, 60, dec31)
	require.NoError(t, err)
	_, _, err = TransferBeefTVTeamWallet(team.PublicID, owner.Id, "to_team", 1000, "", "tx_pool", dec31)
	require.NoError(t, err)

	_, code, err := CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID:    team.PublicID,
		ActorUserID:     owner.Id,
		Role:            BeefTVTeamRoleMember,
		LimitMode:       BeefTVLimitModeMonthly,
		SpendLimitQuota: 100,
		MaxUses:         2,
		ExpiresHours:    24,
	}, dec31)
	require.NoError(t, err)
	_, _, err = AcceptBeefTVTeamInvite(code, member.Id, dec31)
	require.NoError(t, err)

	// Spend 80 in Dec 2026 CST.
	bmDec, err := DecreaseTeamQuotaStrict(team.ID, member.Id, 80, dec31)
	require.NoError(t, err)
	require.Equal(t, "2026-12", bmDec)

	// Trying to spend 30 more in Dec 2026 exceeds 100 monthly cap.
	_, err = DecreaseTeamQuotaStrict(team.ID, member.Id, 30, dec31)
	require.ErrorIs(t, err, ErrBeefTVTeamMemberLimitExceeded)

	// 20 seconds later -> Jan 1, 2027 00:00:10 CST: monthly cap resets automatically!
	bmJan, err := DecreaseTeamQuotaStrict(team.ID, member.Id, 60, jan01)
	require.NoError(t, err)
	require.Equal(t, "2027-01", bmJan)

	// Cross-month refund of Dec's 80 credits pool & TotalUsedQuota, without corrupting Jan's MonthUsedQuota (60)!
	require.NoError(t, RefundTeamQuota(team.ID, member.Id, 80, bmDec, true, jan01))

	freshTeam, err := GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.EqualValues(t, 940, freshTeam.Quota)
	require.EqualValues(t, 60, freshTeam.UsedQuota)
	require.EqualValues(t, 1, freshTeam.RequestCount)

	freshMember, err := GetBeefTVTeamMember(team.ID, member.Id)
	require.NoError(t, err)
	require.EqualValues(t, 60, freshMember.TotalUsedQuota)
	require.EqualValues(t, 60, freshMember.MonthUsedQuota)
	require.Equal(t, "2027-01", freshMember.UsageMonth)

	// Concurrency safety: 10 goroutines race to debit 20 each when member has only 40 remaining in Jan (100 - 60 = 40).
	var okCount int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, dErr := DecreaseTeamQuotaStrict(team.ID, member.Id, 20, jan01); dErr == nil {
				atomic.AddInt32(&okCount, 1)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 2, okCount)

	afterRace, err := GetBeefTVTeamMember(team.ID, member.Id)
	require.NoError(t, err)
	require.EqualValues(t, 100, afterRace.MonthUsedQuota)
}

func TestBeefTVTeamAsyncVideoTaskAndBatchFundingIsolation(t *testing.T) {
	setupBeefTVTeamTestTables(t)
	ctx := context.Background()
	now := time.Now()
	owner := createEnterpriseTestUser(t, 0, 10000)
	// Member has ZERO personal enterprise wallet, and 5000 domestic wallet that must stay untouched.
	member := createEnterpriseTestUser(t, 5000, 0)

	team, _, err := CreateBeefTVTeamForAdmin(owner.Id, "视频批量任务团队", 5, 30, now)
	require.NoError(t, err)
	_, _, err = TransferBeefTVTeamWallet(team.PublicID, owner.Id, "to_team", 1000, "", "tx_vid", now)
	require.NoError(t, err)
	_, code, err := CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID: team.PublicID,
		ActorUserID:  owner.Id,
		Role:         BeefTVTeamRoleMember,
		MaxUses:      2,
		ExpiresHours: 24,
	}, now)
	require.NoError(t, err)
	_, _, err = AcceptBeefTVTeamInvite(code, member.Id, now)
	require.NoError(t, err)

	// Create a team-bound enterprise token for the member.
	tok := &Token{
		UserId:         member.Id,
		Key:            "team-vid-tok-" + common.GetUUID()[:8],
		Name:           "team-vid",
		Status:         common.TokenStatusEnabled,
		SiteScope:      WalletMarketEnterprise,
		UnlimitedQuota: true,
		TeamID:         team.ID,
	}
	require.NoError(t, DB.Create(tok).Error)

	// 1. Single async video task funded from team pool: reserve 300 -> accept -> fail & refund 300.
	sub1 := &VideoSubmission{
		ID:           "sub_team_1",
		RequestHash:  "hash_team_1",
		UserID:       member.Id,
		TokenID:      tok.Id,
		Market:       WalletMarketEnterprise,
		PublicTaskID: "vid_team_1",
	}
	won, err := ClaimVideoSubmission(ctx, sub1)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, AdmitVideoSubmission(ctx, sub1, 254, 0, 0))

	task := &Task{
		TaskID:     "vid_team_1",
		Platform:   "63",
		UserId:     member.Id,
		ChannelId:  254,
		Quota:      300,
		Status:     TaskStatusNotStart,
		SubmitTime: now.Unix(),
		Progress:   "0%",
		Properties: Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: TaskPrivateData{
			TokenId:      tok.Id,
			WalletMarket: WalletMarketEnterprise,
			TeamID:       team.ID,
			TeamPublicID: team.PublicID,
		},
	}
	setExclusions := func(names []string) {
		t.Helper()
		_, updateErr := UpdateBeefTVTeamMember(BeefTVUpdateMemberParams{
			TeamPublicID: team.PublicID, ActorUserID: owner.Id, TargetUserID: member.Id, ExcludedModels: &names,
		})
		require.NoError(t, updateErr)
	}
	setExclusions([]string{"seedance-2.0-fast"})
	require.ErrorIs(t, ReserveVideoTask(ctx, sub1.ID, task, "wallet_only", ""), ErrBeefTVTeamModelExcluded)
	setExclusions([]string{"other-model"})
	require.NoError(t, ReserveVideoTask(ctx, sub1.ID, task, "wallet_only", ""))
	require.NotEmpty(t, task.PrivateData.TeamBillingMonth)

	tAfterReserve, err := GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.EqualValues(t, 700, tAfterReserve.Quota)

	task.PrivateData.UpstreamTaskID = "upstream_vid_1"
	require.NoError(t, AttachVideoTaskAcceptance(ctx, sub1.ID, task, 250))

	// Terminal failure refunds remaining quota back to team pool.
	require.NoError(t, DB.First(task, task.ID).Error)
	fromStatus := task.Status
	task.Status = TaskStatusFailure
	task.FailReason = "upstream failed"
	res, err := CompleteTaskBilling(task, fromStatus, 0, true)
	require.NoError(t, err)
	require.True(t, res.Won)

	tAfterRefund, err := GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1000, tAfterRefund.Quota)

	// 2. Batch video tasks (2 tasks x 150 = 300 total) funded from team pool.
	subBatch := &VideoSubmission{
		ID:           "sub_team_batch",
		RequestHash:  "hash_team_batch",
		UserID:       member.Id,
		TokenID:      tok.Id,
		Market:       WalletMarketEnterprise,
		PublicTaskID: "vid_batch_0",
	}
	won, err = ClaimVideoSubmission(ctx, subBatch)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, AdmitVideoSubmission(ctx, subBatch, 254, 0, 0))

	batchTasks := make([]*Task, 0, 2)
	batchItems := make([]VideoBatchItem, 0, 2)
	for i := 0; i < 2; i++ {
		pid := fmt.Sprintf("vid_batch_%d", i)
		batchTasks = append(batchTasks, &Task{
			TaskID:     pid,
			Platform:   "63",
			UserId:     member.Id,
			ChannelId:  254,
			Quota:      150,
			Status:     TaskStatusNotStart,
			SubmitTime: now.Unix(),
			Progress:   "0%",
			Properties: Properties{OriginModelName: "seedance-2.0-fast"},
			PrivateData: TaskPrivateData{
				TokenId:      tok.Id,
				WalletMarket: WalletMarketEnterprise,
				TeamID:       team.ID,
				TeamPublicID: team.PublicID,
			},
		})
		batchItems = append(batchItems, VideoBatchItem{ItemIndex: i, PublicTaskID: pid})
	}
	batch := &VideoBatch{ID: "batch_team_1", SubmissionID: subBatch.ID, RequestedCount: 2}
	batchTasks[1].Properties.OriginModelName = "other-model"
	require.ErrorIs(t, ReserveVideoBatch(ctx, subBatch.ID, batch, batchTasks, batchItems, "wallet_only", ""), ErrBeefTVTeamModelExcluded)
	batchTasks[1].Properties.OriginModelName = "seedance-2.0-fast"
	require.NoError(t, ReserveVideoBatch(ctx, subBatch.ID, batch, batchTasks, batchItems, "wallet_only", ""))

	tAfterBatch, err := GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.EqualValues(t, 700, tAfterBatch.Quota)

	// Settle first task as success (150) and second task as failure (refund 150).
	require.NoError(t, DB.First(batchTasks[0], batchTasks[0].ID).Error)
	st0 := batchTasks[0].Status
	batchTasks[0].Status = TaskStatusSuccess
	_, err = CompleteTaskBilling(batchTasks[0], st0, 150, false)
	require.NoError(t, err)

	require.NoError(t, DB.First(batchTasks[1], batchTasks[1].ID).Error)
	st1 := batchTasks[1].Status
	batchTasks[1].Status = TaskStatusFailure
	_, err = CompleteTaskBilling(batchTasks[1], st1, 0, true)
	require.NoError(t, err)

	tFinal, err := GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.EqualValues(t, 850, tFinal.Quota)
	require.EqualValues(t, 150, tFinal.UsedQuota)

	// Verify member personal wallets and stats were NEVER touched!
	entPersonal, err := GetUserQuotaForMarket(member.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Zero(t, entPersonal)
	domPersonal, err := GetUserQuotaForMarket(member.Id, WalletMarketDomestic, true)
	require.NoError(t, err)
	require.Equal(t, 5000, domPersonal)
	var freshUser User
	require.NoError(t, DB.First(&freshUser, member.Id).Error)
	require.Zero(t, freshUser.UsedQuota)
	require.Zero(t, freshUser.RequestCount)

	// 3. Web tool atomic team reserve + refund with zero personal enterprise balance.
	bmWT, err := ReserveWebToolTeamQuota(team.ID, member.Id, tok.Id, tok.Key, 100, now)
	require.NoError(t, err)
	require.NotEmpty(t, bmWT)
	tAfterWT, err := GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.EqualValues(t, 750, tAfterWT.Quota)
	require.NoError(t, RefundWebToolTeamQuota(team.ID, member.Id, tok.Id, tok.Key, bmWT, 100, now))
	tAfterWTRefund, err := GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.EqualValues(t, 850, tAfterWTRefund.Quota)
	entPersonalAfterWT, err := GetUserQuotaForMarket(member.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Zero(t, entPersonalAfterWT)
}

func TestAdminBeefTVTeamMemberGovernance(t *testing.T) {
	setupBeefTVTeamTestTables(t)

	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	owner := createEnterpriseTestUser(t, 0, 2000*500000)
	u1 := createEnterpriseTestUser(t, 0, 0)
	u2 := createEnterpriseTestUser(t, 0, 0)
	u3 := createEnterpriseTestUser(t, 0, 0)
	u4 := createEnterpriseTestUser(t, 0, 0)
	u5 := createEnterpriseTestUser(t, 0, 0)

	// Create a Studio team (default 5 seats: owner + 4 members) and a second team.
	_, sub1, err := createAndCompleteTestMembershipOrder(t, "WXMADMINGOV0000001", BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamName:     "阿尔法剪辑组",
	}, now)
	require.NoError(t, err)
	team1 := sub1.Team

	_, sub2, err := createAndCompleteTestMembershipOrder(t, "WXMADMINGOV0000002", BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamName:     "贝塔后期组",
	}, now)
	require.NoError(t, err)
	team2 := sub2.Team

	// 1. Admin list & keyword filter (Root sees all; SiteAdmin only sees common-owner teams).
	allItems, total, err := ListAllBeefTVTeamsForAdmin(common.RoleRootUser, "", 1, 20, now)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, allItems, 2)

	kwItems, kwTotal, err := ListAllBeefTVTeamsForAdmin(common.RoleAdminUser, "阿尔法", 1, 20, now)
	require.NoError(t, err)
	require.EqualValues(t, 1, kwTotal)
	require.Len(t, kwItems, 1)
	require.Equal(t, team1.PublicID, kwItems[0].ID)
	require.Equal(t, owner.Username, kwItems[0].OwnerUsername)
	require.Equal(t, 1, kwItems[0].SeatUsed)
	require.Equal(t, 5, kwItems[0].SeatLimit)
	require.Equal(t, BeefTVMembershipStatusActive, kwItems[0].PlanStatus)

	byIDItems, byIDTotal, err := ListAllBeefTVTeamsForAdmin(common.RoleAdminUser, team2.PublicID, 1, 20, now)
	require.NoError(t, err)
	require.EqualValues(t, 1, byIDTotal)
	require.Equal(t, team2.PublicID, byIDItems[0].ID)

	// 2. Admin adds u1 directly into team1 with monthly limit ¥100 and a cloud-sync seat.
	joinedTeam, joinedMember, err := AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:        common.RoleAdminUser,
		TeamPublicID:     team1.PublicID,
		TargetUserID:     u1.Id,
		Role:             BeefTVTeamRoleMember,
		LimitMode:        BeefTVLimitModeMonthly,
		SpendLimitQuota:  100 * 500000,
		CloudSyncEnabled: true,
	}, now)
	require.NoError(t, err)
	require.Equal(t, team1.PublicID, joinedTeam.PublicID)
	require.Equal(t, BeefTVTeamRoleMember, joinedMember.Role)
	require.Equal(t, BeefTVTeamMemberStatusActive, joinedMember.Status)
	require.EqualValues(t, 100*500000, joinedMember.SpendLimitQuota)

	// Reject duplicate add and nonexistent user.
	_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:    common.RoleAdminUser,
		TeamPublicID: team1.PublicID,
		TargetUserID: u1.Id,
		Role:         BeefTVTeamRoleMember,
	}, now)
	require.ErrorIs(t, err, ErrBeefTVTeamAlreadyMember)

	_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:    common.RoleAdminUser,
		TeamPublicID: team1.PublicID,
		TargetUserID: 99999999,
		Role:         BeefTVTeamRoleMember,
	}, now)
	require.ErrorIs(t, err, ErrBeefTVInvalidInput)

	// 3. Fill remaining cloud-sync seats (u2, u3, u4 -> 5/5 seats used), then u5 requesting a seat hits seat cap!
	for _, u := range []*User{u2, u3, u4} {
		_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
			ActorRole:        common.RoleAdminUser,
			TeamPublicID:     team1.PublicID,
			TargetUserID:     u.Id,
			Role:             BeefTVTeamRoleMember,
			CloudSyncEnabled: true,
		}, now)
		require.NoError(t, err)
	}
	_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:        common.RoleAdminUser,
		TeamPublicID:     team1.PublicID,
		TargetUserID:     u5.Id,
		Role:             BeefTVTeamRoleMember,
		CloudSyncEnabled: true,
	}, now)
	require.ErrorIs(t, err, ErrBeefTVTeamSeatFull)

	// 4. Simulate spend by u1 so we can verify historical spend survives remove + re-add.
	_, _, err = TransferBeefTVTeamWallet(team1.PublicID, owner.Id, "to_team", 200*500000, "pool", "admin_gov_tx_1", now)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&BeefTVTeamMember{}).
		Where("team_id = ? AND user_id = ?", team1.ID, u1.Id).
		Updates(map[string]any{
			"total_used_quota": 30 * 500000,
			"month_used_quota": 20 * 500000,
			"request_count":    7,
		}).Error)

	// 5. Admin updates u1 role -> admin, status -> frozen, limit -> total ¥300.
	newRole := BeefTVTeamRoleAdmin
	newStatus := BeefTVTeamMemberStatusFrozen
	newMode := BeefTVLimitModeTotal
	newLimit := int64(300 * 500000)
	updatedU1, err := AdminUpdateBeefTVTeamMember(common.RoleAdminUser, team1.PublicID, u1.Id, &newRole, &newStatus, &newMode, &newLimit)
	require.NoError(t, err)
	require.Equal(t, BeefTVTeamRoleAdmin, updatedU1.Role)
	require.Equal(t, BeefTVTeamMemberStatusFrozen, updatedU1.Status)
	require.Equal(t, BeefTVLimitModeTotal, updatedU1.LimitMode)
	require.EqualValues(t, 300*500000, updatedU1.SpendLimitQuota)

	// Owner cannot be demoted or frozen, but owner's spend limit CAN be updated.
	memberRole := BeefTVTeamRoleMember
	_, err = AdminUpdateBeefTVTeamMember(common.RoleAdminUser, team1.PublicID, owner.Id, &memberRole, nil, nil, nil)
	require.ErrorIs(t, err, ErrBeefTVTeamCannotModifyOwner)
	_, err = AdminUpdateBeefTVTeamMember(common.RoleAdminUser, team1.PublicID, owner.Id, nil, &newStatus, nil, nil)
	require.ErrorIs(t, err, ErrBeefTVTeamCannotModifyOwner)
	ownerMode := BeefTVLimitModeMonthly
	ownerLimit := int64(500 * 500000)
	updatedOwner, err := AdminUpdateBeefTVTeamMember(common.RoleAdminUser, team1.PublicID, owner.Id, nil, nil, &ownerMode, &ownerLimit)
	require.NoError(t, err)
	require.Equal(t, BeefTVTeamRoleOwner, updatedOwner.Role)
	require.Equal(t, BeefTVLimitModeMonthly, updatedOwner.LimitMode)
	require.EqualValues(t, 500*500000, updatedOwner.SpendLimitQuota)

	// 6. Owner cannot be removed; removing u1 frees 1 seat and lets u1 be re-added preserving spend history.
	require.ErrorIs(t, AdminRemoveBeefTVTeamMember(common.RoleAdminUser, team1.PublicID, owner.Id), ErrBeefTVTeamCannotModifyOwner)
	require.NoError(t, AdminRemoveBeefTVTeamMember(common.RoleAdminUser, team1.PublicID, u1.Id))

	kwAfterRemove, _, err := ListAllBeefTVTeamsForAdmin(common.RoleAdminUser, team1.PublicID, 1, 10, now)
	require.NoError(t, err)
	require.Equal(t, 4, kwAfterRemove[0].SeatUsed)

	// Re-add u1 -> succeeds and preserves TotalUsedQuota / MonthUsedQuota / RequestCount!
	_, restoredU1, err := AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:       common.RoleAdminUser,
		TeamPublicID:    team1.PublicID,
		TargetUserID:    u1.Id,
		Role:            BeefTVTeamRoleMember,
		LimitMode:       BeefTVLimitModeMonthly,
		SpendLimitQuota: 150 * 500000,
	}, now.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, BeefTVTeamMemberStatusActive, restoredU1.Status)
	require.EqualValues(t, 30*500000, restoredU1.TotalUsedQuota)
	require.EqualValues(t, 20*500000, restoredU1.MonthUsedQuota)
	require.EqualValues(t, 7, restoredU1.RequestCount)

	// 7. Assigning a cloud-sync seat on an expired Studio team is rejected with ErrBeefTVTeamCloudSyncRequired
	//    (while adding a compute-only member without cloud_sync_enabled is still allowed).
	futureAfterExpiry := now.Add(45 * 24 * time.Hour)
	_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:        common.RoleAdminUser,
		TeamPublicID:     team2.PublicID,
		TargetUserID:     u5.Id,
		Role:             BeefTVTeamRoleMember,
		CloudSyncEnabled: true,
	}, futureAfterExpiry)
	require.ErrorIs(t, err, ErrBeefTVTeamCloudSyncRequired)

	// 8. SiteAdmin (role=10) cannot view or mutate a Root-owned team!
	rootOwner := createEnterpriseTestUser(t, 0, 2000*500000)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", rootOwner.Id).Update("role", common.RoleRootUser).Error)
	_, rootSub, err := createAndCompleteTestMembershipOrder(t, "WXMADMINGOVROOT001", BeefTVMembershipOrderQuoteParams{
		UserID:       rootOwner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamName:     "超管专属团队",
	}, now)
	require.NoError(t, err)

	adminVisible, _, err := ListAllBeefTVTeamsForAdmin(common.RoleAdminUser, "超管专属", 1, 20, now)
	require.NoError(t, err)
	require.Empty(t, adminVisible, "site admin must not see root-owned teams")

	_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:    common.RoleAdminUser,
		TeamPublicID: rootSub.Team.PublicID,
		TargetUserID: u5.Id,
		Role:         BeefTVTeamRoleAdmin,
	}, now)
	require.ErrorIs(t, err, ErrBeefTVTeamPermissionDenied)

	// Root CAN add u5 to the root-owned team, and SiteAdmin still cannot update/remove u5 inside it.
	_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:    common.RoleRootUser,
		TeamPublicID: rootSub.Team.PublicID,
		TargetUserID: u5.Id,
		Role:         BeefTVTeamRoleMember,
	}, now)
	require.NoError(t, err)

	_, err = AdminUpdateBeefTVTeamMember(common.RoleAdminUser, rootSub.Team.PublicID, u5.Id, &newRole, nil, nil, nil)
	require.ErrorIs(t, err, ErrBeefTVTeamPermissionDenied)
	require.ErrorIs(t, AdminRemoveBeefTVTeamMember(common.RoleAdminUser, rootSub.Team.PublicID, u5.Id), ErrBeefTVTeamPermissionDenied)
}

func TestBeefTVMembershipWebAccessEntitlementAndBackfill(t *testing.T) {
	setupBeefTVTeamTestTables(t)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))

	// 1. Seeded plan defaults: free(false,10), pro(true,60), studio(true,300).
	freePlan, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanFree)
	require.NoError(t, err)
	require.False(t, freePlan.WebAccessEnabled)
	require.Equal(t, 10, freePlan.MonthlyCloudExportMinutes)

	proPlan, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanPro)
	require.NoError(t, err)
	require.True(t, proPlan.WebAccessEnabled)
	require.Equal(t, 60, proPlan.MonthlyCloudExportMinutes)

	studioPlan, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanStudio)
	require.NoError(t, err)
	require.True(t, studioPlan.WebAccessEnabled)
	require.Equal(t, 300, studioPlan.MonthlyCloudExportMinutes)

	// 2. One-time backfill: simulate pre-migration pro/studio rows at (false, 0) without backfill marker ->
	// EnsureDefaultBeefTVMembershipPlans backfills once and sets persistent Option marker.
	require.NoError(t, DB.Where(&Option{Key: beefTVWebEntitlementBackfillOptionKey}).Delete(&Option{}).Error)
	require.NoError(t, DB.Model(&BeefTVMembershipPlan{}).
		Where("code IN ?", []string{BeefTVPlanPro, BeefTVPlanStudio}).
		Updates(map[string]any{"web_access_enabled": false, "monthly_cloud_export_minutes": 0}).Error)
	require.NoError(t, EnsureDefaultBeefTVMembershipPlans())

	proBackfilled, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanPro)
	require.NoError(t, err)
	require.True(t, proBackfilled.WebAccessEnabled)
	require.Equal(t, 60, proBackfilled.MonthlyCloudExportMinutes)

	studioBackfilled, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanStudio)
	require.NoError(t, err)
	require.True(t, studioBackfilled.WebAccessEnabled)
	require.Equal(t, 300, studioBackfilled.MonthlyCloudExportMinutes)

	var backfillOpt Option
	require.NoError(t, DB.Where(&Option{Key: beefTVWebEntitlementBackfillOptionKey}).First(&backfillOpt).Error)
	require.Equal(t, "true", backfillOpt.Value)

	// 2b. One-time Free 10-minute cloud export backfill upgrades legacy 0 -> 10 once
	// and preserves subsequent operator edits.
	require.NoError(t, DB.Where(&Option{Key: beefTVFreeCloudExport10mV1OptionKey}).Delete(&Option{}).Error)
	require.NoError(t, DB.Model(&BeefTVMembershipPlan{}).
		Where("code = ?", BeefTVPlanFree).
		Update("monthly_cloud_export_minutes", 0).Error)
	require.NoError(t, EnsureDefaultBeefTVMembershipPlans())
	freeBackfilled, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanFree)
	require.NoError(t, err)
	require.Equal(t, 10, freeBackfilled.MonthlyCloudExportMinutes)
	var freeExportOpt Option
	require.NoError(t, DB.Where(&Option{Key: beefTVFreeCloudExport10mV1OptionKey}).First(&freeExportOpt).Error)
	require.Equal(t, "true", freeExportOpt.Value)

	// Operator override setting Free export minutes back to 0 must survive subsequent restarts.
	zeroFreeAfterBackfill := 0
	_, err = UpdateBeefTVMembershipPlan(BeefTVPlanFree, BeefTVPlanUpdateInput{
		MonthlyCloudExportMinutes: &zeroFreeAfterBackfill,
	})
	require.NoError(t, err)
	require.NoError(t, EnsureDefaultBeefTVMembershipPlans())
	freeCustomZero, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanFree)
	require.NoError(t, err)
	require.Zero(t, freeCustomZero.MonthlyCloudExportMinutes)
	restoreFreeTen := 10
	_, err = UpdateBeefTVMembershipPlan(BeefTVPlanFree, BeefTVPlanUpdateInput{
		MonthlyCloudExportMinutes: &restoreFreeTen,
	})
	require.NoError(t, err)

	// 3. Intentionally setting Pro to (false, 0) (or any admin customization) MUST survive restarts / re-seeding.
	customWeb := false
	zeroMinutes := 0
	_, err = UpdateBeefTVMembershipPlan(BeefTVPlanPro, BeefTVPlanUpdateInput{
		WebAccessEnabled:          &customWeb,
		MonthlyCloudExportMinutes: &zeroMinutes,
	})
	require.NoError(t, err)
	require.NoError(t, EnsureDefaultBeefTVMembershipPlans())
	proCustom, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanPro)
	require.NoError(t, err)
	require.False(t, proCustom.WebAccessEnabled)
	require.Zero(t, proCustom.MonthlyCloudExportMinutes)

	// 3b. Canonical IsWebEditionEntitled predicate edge cases (driven by admin-configurable WebAccessEnabled).
	require.False(t, IsWebEditionEntitled(nil))
	require.False(t, IsWebEditionEntitled(&EffectiveBeefTVMembership{PlanCode: BeefTVPlanFree, Status: BeefTVMembershipStatusActive, WebAccessEnabled: false}))
	require.True(t, IsWebEditionEntitled(&EffectiveBeefTVMembership{PlanCode: BeefTVPlanFree, Status: BeefTVMembershipStatusActive, WebAccessEnabled: true}))
	require.False(t, IsWebEditionEntitled(&EffectiveBeefTVMembership{PlanCode: BeefTVPlanPro, Status: BeefTVMembershipStatusActive, WebAccessEnabled: false}))
	require.False(t, IsWebEditionEntitled(&EffectiveBeefTVMembership{PlanCode: BeefTVPlanPro, Status: BeefTVMembershipStatusExpired, WebAccessEnabled: true}))
	require.True(t, IsWebEditionEntitled(&EffectiveBeefTVMembership{PlanCode: BeefTVPlanPro, Status: BeefTVMembershipStatusActive, WebAccessEnabled: true}))
	require.True(t, IsWebEditionEntitled(&EffectiveBeefTVMembership{PlanCode: BeefTVPlanStudio, Status: BeefTVMembershipStatusGrace, WebAccessEnabled: true}))

	// 3c. Enabling Free Web Edition dynamically via UpdateBeefTVMembershipPlan grants access & minutes.
	enableFreeWeb := true
	freeMinutes := 15
	_, err = UpdateBeefTVMembershipPlan(BeefTVPlanFree, BeefTVPlanUpdateInput{
		WebAccessEnabled:          &enableFreeWeb,
		MonthlyCloudExportMinutes: &freeMinutes,
	})
	require.NoError(t, err)
	freeEnabledUser := createEnterpriseTestUser(t, 0, 0)
	freeEff, err := ResolveEffectiveUserMembership(freeEnabledUser.Id, now.Unix())
	require.NoError(t, err)
	require.True(t, freeEff.WebAccessEnabled)
	require.Equal(t, 15, freeEff.MonthlyCloudExportMinutes)
	freeAllowed, freePlanCode, err := HasUserWebEditionAccessWithDB(DB, freeEnabledUser.Id, now.Unix())
	require.NoError(t, err)
	require.True(t, freeAllowed)
	require.Equal(t, BeefTVPlanFree, freePlanCode)

	disableFreeWeb := false
	zeroFreeMinutes := 0
	_, err = UpdateBeefTVMembershipPlan(BeefTVPlanFree, BeefTVPlanUpdateInput{
		WebAccessEnabled:          &disableFreeWeb,
		MonthlyCloudExportMinutes: &zeroFreeMinutes,
	})
	require.NoError(t, err)

	// Restore Pro defaults for entitlement checks.
	restoreWeb := true
	restoreMinutes := 60
	_, err = UpdateBeefTVMembershipPlan(BeefTVPlanPro, BeefTVPlanUpdateInput{
		WebAccessEnabled:          &restoreWeb,
		MonthlyCloudExportMinutes: &restoreMinutes,
	})
	require.NoError(t, err)

	// 4. HasUserWebEditionAccess checks: Free, Pro (active/grace/expired), Studio (active/frozen/removed/expired team).
	freeUser := createEnterpriseTestUser(t, 0, 0)
	proUser := createEnterpriseTestUser(t, 0, 0)
	teamOwner := createEnterpriseTestUser(t, 0, 0)
	teamMember := createEnterpriseTestUser(t, 0, 0)

	allowed, planCode, err := HasUserWebEditionAccess(context.Background(), freeUser.Id)
	require.NoError(t, err)
	require.False(t, allowed)
	require.Equal(t, BeefTVPlanFree, planCode)

	_, err = AdminGrantBeefTVMembership(BeefTVAdminGrantParams{
		OwnerType:    BeefTVMembershipOwnerUser,
		UserID:       proUser.Id,
		PlanCode:     BeefTVPlanPro,
		DurationDays: 30,
	}, now)
	require.NoError(t, err)
	allowed, planCode, err = HasUserWebEditionAccessWithDB(DB, proUser.Id, now.Unix())
	require.NoError(t, err)
	require.True(t, allowed)
	require.Equal(t, BeefTVPlanPro, planCode)

	// Pro in grace period (+35 days, within 14-day grace) still allowed.
	allowed, planCode, err = HasUserWebEditionAccessWithDB(DB, proUser.Id, now.Add(35*24*time.Hour).Unix())
	require.NoError(t, err)
	require.True(t, allowed)
	require.Equal(t, BeefTVPlanPro, planCode)

	// Pro expired (+60 days) denied.
	allowed, planCode, err = HasUserWebEditionAccessWithDB(DB, proUser.Id, now.Add(60*24*time.Hour).Unix())
	require.NoError(t, err)
	require.False(t, allowed)
	require.Equal(t, BeefTVPlanFree, planCode)

	// Studio team active member WITHOUT cloud-sync seat must NOT inherit Studio Web Edition.
	team, _, err := CreateBeefTVTeamForAdmin(teamOwner.Id, "Studio Web Team", 5, 30, now)
	require.NoError(t, err)
	_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:    common.RoleRootUser,
		TeamPublicID: team.PublicID,
		TargetUserID: teamMember.Id,
		Role:         BeefTVTeamRoleMember,
	}, now)
	require.NoError(t, err)

	allowed, _, err = HasUserWebEditionAccessWithDB(DB, teamMember.Id, now.Unix())
	require.NoError(t, err)
	require.False(t, allowed)

	// Once assigned a Studio cloud-sync seat, active team member IS allowed.
	seatOn := true
	_, err = AdminUpdateBeefTVTeamMemberFull(common.RoleRootUser, team.PublicID, teamMember.Id, nil, nil, nil, nil, nil, &seatOn)
	require.NoError(t, err)

	allowed, planCode, err = HasUserWebEditionAccessWithDB(DB, teamMember.Id, now.Unix())
	require.NoError(t, err)
	require.True(t, allowed)
	require.Equal(t, BeefTVPlanStudio, planCode)

	// Studio team expired (+60 days) denied.
	allowed, _, err = HasUserWebEditionAccessWithDB(DB, teamMember.Id, now.Add(60*24*time.Hour).Unix())
	require.NoError(t, err)
	require.False(t, allowed)

	// Frozen Studio team member denied.
	frozenStatus := BeefTVTeamMemberStatusFrozen
	_, err = AdminUpdateBeefTVTeamMember(common.RoleRootUser, team.PublicID, teamMember.Id, nil, &frozenStatus, nil, nil)
	require.NoError(t, err)
	allowed, _, err = HasUserWebEditionAccessWithDB(DB, teamMember.Id, now.Unix())
	require.NoError(t, err)
	require.False(t, allowed)

	// Unfrozen back to active -> allowed; removed -> denied.
	activeStatus := BeefTVTeamMemberStatusActive
	_, err = AdminUpdateBeefTVTeamMember(common.RoleRootUser, team.PublicID, teamMember.Id, nil, &activeStatus, nil, nil)
	require.NoError(t, err)
	allowed, _, err = HasUserWebEditionAccessWithDB(DB, teamMember.Id, now.Unix())
	require.NoError(t, err)
	require.True(t, allowed)

	require.NoError(t, AdminRemoveBeefTVTeamMember(common.RoleRootUser, team.PublicID, teamMember.Id))
	allowed, _, err = HasUserWebEditionAccessWithDB(DB, teamMember.Id, now.Unix())
	require.NoError(t, err)
	require.False(t, allowed)

	// Plan lookup & web-token provenance database failures must fail closed cleanly,
	// and shared test schema is restored in cleanup.
	t.Cleanup(func() {
		_ = DB.Exec("DROP TABLE IF EXISTS beeftv_web_auth_codes").Error
		_ = DB.AutoMigrate(&BeefTVMembershipPlan{}, &WebAuthCode{})
		_ = EnsureDefaultBeefTVMembershipPlans()
	})
	require.NoError(t, DB.Exec("DROP TABLE beeftv_membership_plans").Error)
	eff, err := ResolveEffectiveUserMembership(proUser.Id, now.Unix())
	require.Error(t, err)
	require.Nil(t, eff)
	allowed, _, err = HasUserWebEditionAccessWithDB(DB, proUser.Id, now.Unix())
	require.NoError(t, err)
	require.False(t, allowed)

	require.NoError(t, DB.Exec("DROP TABLE IF EXISTS beeftv_web_auth_codes").Error)
	require.NoError(t, DB.Exec("CREATE TABLE beeftv_web_auth_codes (bad_col INTEGER)").Error)
	isWeb, webErr := IsBeefTVWebAuthTokenID(123)
	require.Error(t, webErr)
	require.False(t, isWeb)
}

func TestBeefTVFreeTeamCreationCloudSyncSeatsAndBackfill(t *testing.T) {
	setupBeefTVTeamTestTables(t)
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	owner := createEnterpriseTestUser(t, 0, 1000*500000)
	// 1. Free user can create up to BeefTVUserMaxOwnedTeams (5) free teams; 6th rejected.
	var teams []*BeefTVTeam
	for i := 1; i <= BeefTVUserMaxOwnedTeams; i++ {
		tm, err := CreateBeefTVTeamForUser(owner.Id, fmt.Sprintf("免费协作团队 %d", i), now)
		require.NoError(t, err)
		require.NotNil(t, tm)
		teams = append(teams, tm)
	}
	_, err := CreateBeefTVTeamForUser(owner.Id, "超出上限团队 6", now)
	require.ErrorIs(t, err, ErrBeefTVUserOwnedTeamCapReached)

	freeTeam := teams[0]
	effNone, err := ResolveEffectiveTeamMembership(freeTeam.ID, now.Unix())
	require.NoError(t, err)
	require.Equal(t, BeefTVMembershipStatusNone, effNone.Status)
	require.Equal(t, 0, effNone.SeatLimit)
	require.EqualValues(t, 0, effNone.StorageLimitBytes)

	// 2. Free team supports shared wallet + inviting/joining 6 members WITHOUT Studio.
	_, _, err = TransferBeefTVTeamWallet(freeTeam.PublicID, owner.Id, "to_team", 300*500000, "免费团队预算", "free_tx_1", now)
	require.NoError(t, err)

	// Trying to create an invite WITH cloud_sync_enabled=true on a free team must fail cleanly.
	_, _, err = CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID:     freeTeam.PublicID,
		ActorUserID:      owner.Id,
		Role:             BeefTVTeamRoleMember,
		CloudSyncEnabled: true,
		MaxUses:          1,
		ExpiresHours:     24,
	}, now)
	require.ErrorIs(t, err, ErrBeefTVTeamCloudSyncRequired)

	_, code, err := CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID: freeTeam.PublicID,
		ActorUserID:  owner.Id,
		Role:         BeefTVTeamRoleMember,
		MaxUses:      10,
		ExpiresHours: 24,
	}, now)
	require.NoError(t, err)

	members := make([]*User, 0, 6)
	for i := 0; i < 6; i++ {
		u := createEnterpriseTestUser(t, 0, 0)
		_, m, jErr := AcceptBeefTVTeamInvite(code, u.Id, now)
		require.NoError(t, jErr)
		require.False(t, m.CloudSyncEnabled)
		members = append(members, u)
	}

	// Free team member can consume shared compute pool normally.
	_, err = DecreaseTeamQuotaStrict(freeTeam.ID, members[0].Id, 10*500000, now)
	require.NoError(t, err)

	// 3. Free team with 7 total members (0 cloud-sync seats assigned) can activate Studio 5-seat cloud space!
	// Owner automatically receives cloud-sync seat #1 on activation.
	zeroExtra := 0
	quote, err := PrepareBeefTVMembershipOrderQuote(BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamPublicID: freeTeam.PublicID,
		ExtraSeats:   &zeroExtra,
	}, now)
	require.NoError(t, err)
	require.Equal(t, 0, quote.ExtraSeats)
	require.EqualValues(t, 29900, quote.AmountFen)

	order := &BeefTVMembershipOrder{
		TradeNo:       "WXMFREETEAM00001",
		UserID:        owner.Id,
		Action:        BeefTVMembershipOrderActionSubscribe,
		PlanCode:      BeefTVPlanStudio,
		PlanName:      quote.PlanName,
		BillingCycle:  BeefTVBillingCycleMonthly,
		TeamPublicID:  freeTeam.PublicID,
		TeamName:      freeTeam.Name,
		ExtraSeats:    0,
		AmountFen:     quote.AmountFen,
		Money:         299,
		PaymentMethod: "wechat_native",
		Status:        common.TopUpStatusPending,
		ExpiresAt:     now.Add(10 * time.Minute).Unix(),
		CreateTime:    now.Unix(),
		UpdatedAt:     now.Unix(),
	}
	require.NoError(t, CreateBeefTVMembershipOrder(order))
	_, _, _, err = CompleteBeefTVMembershipOrder(order.TradeNo, "wx_free_1", quote.AmountFen, now.Add(time.Minute))
	require.NoError(t, err)

	ownerRow, err := GetBeefTVTeamMember(freeTeam.ID, owner.Id)
	require.NoError(t, err)
	require.True(t, ownerRow.CloudSyncEnabled, "owner should auto-receive cloud-sync seat #1 on Studio activation")

	// 4. Assign 4 more seats (total 5/5); 5th member fails with ErrBeefTVTeamCloudSyncSeatFull!
	seatOn := true
	seatOff := false
	for i := 0; i < 4; i++ {
		upd, uErr := UpdateBeefTVTeamMember(BeefTVUpdateMemberParams{
			TeamPublicID:     freeTeam.PublicID,
			ActorUserID:      owner.Id,
			TargetUserID:     members[i].Id,
			CloudSyncEnabled: &seatOn,
		})
		require.NoError(t, uErr)
		require.True(t, upd.CloudSyncEnabled)
	}
	_, err = UpdateBeefTVTeamMember(BeefTVUpdateMemberParams{
		TeamPublicID:     freeTeam.PublicID,
		ActorUserID:      owner.Id,
		TargetUserID:     members[4].Id,
		CloudSyncEnabled: &seatOn,
	})
	require.ErrorIs(t, err, ErrBeefTVTeamCloudSyncSeatFull)

	// Releasing seat from members[0] lets members[4] take it cleanly.
	_, err = UpdateBeefTVTeamMember(BeefTVUpdateMemberParams{
		TeamPublicID:     freeTeam.PublicID,
		ActorUserID:      owner.Id,
		TargetUserID:     members[0].Id,
		CloudSyncEnabled: &seatOff,
	})
	require.NoError(t, err)
	upd4, err := UpdateBeefTVTeamMember(BeefTVUpdateMemberParams{
		TeamPublicID:     freeTeam.PublicID,
		ActorUserID:      owner.Id,
		TargetUserID:     members[4].Id,
		CloudSyncEnabled: &seatOn,
	})
	require.NoError(t, err)
	require.True(t, upd4.CloudSyncEnabled)

	// 5. BackfillExistingStudioTeamCloudSyncSeats runs strictly once via options sentinel:
	//    first run restores up to SeatLimit seats for legacy Studio teams with 0 assigned;
	//    second run after owner intentionally clears seats MUST be a no-op!
	require.NoError(t, DB.Where(&Option{Key: beefTVTeamCloudSyncSeatsBackfillOptionKey}).Delete(&Option{}).Error)
	require.NoError(t, DB.Model(&BeefTVTeamMember{}).Where("team_id = ?", freeTeam.ID).Update("cloud_sync_enabled", false).Error)
	require.NoError(t, BackfillExistingStudioTeamCloudSyncSeats(DB))
	usedAfterBackfill, err := countTeamCloudSyncSeatsWithDB(DB, freeTeam.ID)
	require.NoError(t, err)
	require.EqualValues(t, 5, usedAfterBackfill)
	ownerAfterBackfill, err := GetBeefTVTeamMember(freeTeam.ID, owner.Id)
	require.NoError(t, err)
	require.True(t, ownerAfterBackfill.CloudSyncEnabled)

	// Owner intentionally clears all seats -> subsequent restart backfill MUST NOT re-grant seats!
	require.NoError(t, DB.Model(&BeefTVTeamMember{}).Where("team_id = ?", freeTeam.ID).Update("cloud_sync_enabled", false).Error)
	require.NoError(t, BackfillExistingStudioTeamCloudSyncSeats(DB))
	usedAfterSecondRestart, err := countTeamCloudSyncSeatsWithDB(DB, freeTeam.ID)
	require.NoError(t, err)
	require.Zero(t, usedAfterSecondRestart)

	// 6. Paid Studio new-team checkout quote MUST also enforce the 5-owned-team cap!
	_, err = PrepareBeefTVMembershipOrderQuote(BeefTVMembershipOrderQuoteParams{
		UserID:       owner.Id,
		Action:       BeefTVMembershipOrderActionSubscribe,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamName:     "Paid 6th Team",
	}, now)
	require.ErrorIs(t, err, ErrBeefTVUserOwnedTeamCapReached)

	// 7. Frozen member MUST NOT be assigned a new cloud-sync seat until restored active.
	frozenStatus := BeefTVTeamMemberStatusFrozen
	_, err = UpdateBeefTVTeamMember(BeefTVUpdateMemberParams{
		TeamPublicID: freeTeam.PublicID,
		ActorUserID:  owner.Id,
		TargetUserID: members[1].Id,
		Status:       &frozenStatus,
	})
	require.NoError(t, err)
	_, err = UpdateBeefTVTeamMember(BeefTVUpdateMemberParams{
		TeamPublicID:     freeTeam.PublicID,
		ActorUserID:      owner.Id,
		TargetUserID:     members[1].Id,
		CloudSyncEnabled: &seatOn,
	})
	require.ErrorIs(t, err, ErrBeefTVInvalidInput)

	// 8. Legacy pending invite backfill & Studio copy v2 migration (preserving custom operator edits).
	require.NoError(t, DB.Where(&Option{Key: beefTVTeamCloudSyncSeatsBackfillOptionKey}).Delete(&Option{}).Error)
	legacyInv, _, err := CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID:     freeTeam.PublicID,
		ActorUserID:      owner.Id,
		Role:             BeefTVTeamRoleMember,
		LimitMode:        BeefTVLimitModeUnlimited,
		CloudSyncEnabled: false,
		MaxUses:          5,
		ExpiresHours:     24,
	}, now)
	require.NoError(t, err)
	require.False(t, legacyInv.CloudSyncEnabled)
	require.NoError(t, BackfillExistingStudioTeamCloudSyncSeats(DB))
	var reloadedInv BeefTVTeamInvite
	require.NoError(t, DB.First(&reloadedInv, legacyInv.ID).Error)
	require.True(t, reloadedInv.CloudSyncEnabled, "active invite on legacy Studio team should be backfilled once")

	require.NoError(t, DB.Where(&Option{Key: beefTVStudioPlanCopyV2OptionKey}).Delete(&Option{}).Error)
	require.NoError(t, DB.Model(&BeefTVMembershipPlan{}).Where("code = ?", BeefTVPlanStudio).Update("name", "Studio 团队版").Error)
	require.NoError(t, EnsureDefaultBeefTVMembershipPlans())
	studioAfterCopy, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanStudio)
	require.NoError(t, err)
	require.Equal(t, "Studio 团队云空间", studioAfterCopy.Name)

	// 9. Historical logs.team_id one-time backfill from other JSON.
	require.NoError(t, DB.AutoMigrate(&Log{}))
	prevLogDB := LOG_DB
	LOG_DB = DB
	defer func() { LOG_DB = prevLogDB }()
	legacyLog := Log{
		UserId:    owner.Id,
		TeamId:    0,
		CreatedAt: now.Unix() + 10,
		Type:      LogTypeConsume,
		ModelName: "seedance-legacy",
		Quota:     250000,
		Other:     fmt.Sprintf(`{"team_id":%d,"billing_source":"team"}`, freeTeam.ID),
	}
	require.NoError(t, DB.Create(&legacyLog).Error)
	require.NoError(t, DB.Where(&Option{Key: beefTVLogsTeamIDBackfillOptionKey}).Delete(&Option{}).Error)
	require.NoError(t, BackfillBeefTVTeamLogIDsOnce(DB, DB))
	var backfilledLog Log
	require.NoError(t, DB.First(&backfilledLog, legacyLog.Id).Error)
	require.Equal(t, freeTeam.ID, backfilledLog.TeamId)
	items, total, netQuota, err := ListBeefTVTeamUsageLogs(freeTeam.ID, 0, "seedance", 0, 0, 1, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, items, 1)
	require.EqualValues(t, 250000, netQuota)

	// 10. Admin team list exposes member_cap and respects non-default plan StorageLimitBytes while gating custom storage on plan activation.
	require.NoError(t, DB.Model(&BeefTVMembership{}).
		Where("owner_type = ? AND owner_id = ?", BeefTVMembershipOwnerTeam, freeTeam.ID).
		Updates(map[string]any{"storage_limit_bytes": int64(500 * beefTVGiB), "seat_limit": 120}).Error)
	adminTeams, _, err := ListAllBeefTVTeamsForAdmin(common.RoleRootUser, freeTeam.PublicID, 1, 20, now.Add(2*time.Minute))
	require.NoError(t, err)
	require.Len(t, adminTeams, 1)
	require.Equal(t, 120, adminTeams[0].MemberCap)
	require.Equal(t, int64(500*beefTVGiB), adminTeams[0].StorageLimitBytes)
}

func TestBeefTVMembershipPlanWebCopyBackfill(t *testing.T) {
	setupBeefTVTeamTestTables(t)
	oldStudioFeatures := `["含 5 个可分配的团队云同步席位（超出可按需增购）","200 GB 团队共享云空间（每月 1 TB 云端下载流量，90 天历史版本）","云同步席位成员享 Web 版访问与团队画布多人协作","团队共享算力余额池、成员限额与消费明细本身免费不限席位"]`
	require.NoError(t, DB.Model(&BeefTVMembershipPlan{}).Where("code = ?", BeefTVPlanFree).Update("description", "默认纯本地创作，适合个人体验云同步").Error)
	require.NoError(t, DB.Model(&BeefTVMembershipPlan{}).Where("code = ?", BeefTVPlanStudio).Update("features_json", oldStudioFeatures).Error)
	require.NoError(t, DB.Where(&Option{Key: beefTVWebCopyV1OptionKey}).Delete(&Option{}).Error)
	require.NoError(t, EnsureDefaultBeefTVMembershipPlans())

	freePlan, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanFree)
	require.NoError(t, err)
	require.Equal(t, "默认个人创作，含 1 GB 云空间与跨设备云同步", freePlan.Description)
	studioPlan, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanStudio)
	require.NoError(t, err)
	require.Contains(t, studioPlan.FeaturesJSON, "云同步席位成员可参与团队画布多人协作")
	require.NotContains(t, studioPlan.FeaturesJSON, "享 Web 版访问")

	// Operator-customized copy must survive re-seeding.
	require.NoError(t, DB.Model(&BeefTVMembershipPlan{}).Where("code = ?", BeefTVPlanFree).Update("description", "自定义免费版说明").Error)
	require.NoError(t, DB.Model(&BeefTVMembershipPlan{}).Where("code = ?", BeefTVPlanStudio).Update("features_json", `["自定义权益"]`).Error)
	require.NoError(t, DB.Where(&Option{Key: beefTVWebCopyV1OptionKey}).Delete(&Option{}).Error)
	require.NoError(t, EnsureDefaultBeefTVMembershipPlans())
	freeCustom, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanFree)
	require.NoError(t, err)
	require.Equal(t, "自定义免费版说明", freeCustom.Description)
	studioCustom, err := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanStudio)
	require.NoError(t, err)
	require.Equal(t, `["自定义权益"]`, studioCustom.FeaturesJSON)
}
