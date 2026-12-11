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
		&BeefTVTeam{},
		&BeefTVTeamMember{},
		&BeefTVTeamInvite{},
		&BeefTVTeamWalletLedger{},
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

func TestBeefTVMembershipWalletSubscribeRenewAndSeatUpgrade(t *testing.T) {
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

	// Subscribe to Pro monthly (¥29) from enterprise wallet.
	proRes, err := SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanPro,
		BillingCycle: BeefTVBillingCycleMonthly,
		RequestID:    "sub_pro_1",
	}, now)
	require.NoError(t, err)
	require.EqualValues(t, 2900, proRes.PaidFen)
	require.Equal(t, BeefTVPlanPro, proRes.Membership.PlanCode)
	require.Equal(t, now.Add(30*24*time.Hour).Unix(), proRes.Membership.CurrentPeriodEnd)

	// Idempotent replay with the same RequestID must NOT double-charge.
	proReplay, err := SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanPro,
		BillingCycle: BeefTVBillingCycleMonthly,
		RequestID:    "sub_pro_1",
	}, now.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, proRes.Membership.ID, proReplay.Membership.ID)
	require.EqualValues(t, 0, proReplay.PaidFen)

	// Domestic wallet untouched; enterprise wallet deducted ¥29 once.
	entQuota, err := GetUserQuotaForMarket(owner.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, (1000-29)*500000, entQuota)
	domQuota, err := GetUserQuotaForMarket(owner.Id, WalletMarketDomestic, true)
	require.NoError(t, err)
	require.Equal(t, 999*500000, domQuota)

	// Renew Pro stacks another 30 days on top of existing CurrentPeriodEnd.
	proRenew, err := SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanPro,
		BillingCycle: BeefTVBillingCycleMonthly,
		RequestID:    "sub_pro_2",
	}, now.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, now.Add(60*24*time.Hour).Unix(), proRenew.Membership.CurrentPeriodEnd)

	// Historical request_id ("sub_pro_1") MUST survive subsequent renewals without double-charging!
	proOldReplay, err := SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanPro,
		BillingCycle: BeefTVBillingCycleMonthly,
		RequestID:    "sub_pro_1",
	}, now.Add(2*time.Hour))
	require.NoError(t, err)
	require.Equal(t, proRes.Membership.ID, proOldReplay.Membership.ID)
	require.EqualValues(t, 0, proOldReplay.PaidFen)
	require.EqualValues(t, 0, proOldReplay.PaidQuota)

	// Replaying same request_id with mismatched billing cycle fails cleanly.
	_, err = SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanPro,
		BillingCycle: BeefTVBillingCycleYearly,
		RequestID:    "sub_pro_1",
	}, now.Add(2*time.Hour))
	require.ErrorIs(t, err, ErrBeefTVInvalidInput)

	// Overlong request_id (>96 bytes) fails with ErrBeefTVInvalidInput (HTTP 400, not MySQL 500).
	_, err = SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanPro,
		BillingCycle: BeefTVBillingCycleMonthly,
		RequestID:    string(make([]byte, 120)),
	}, now.Add(2*time.Hour))
	require.ErrorIs(t, err, ErrBeefTVInvalidInput)

	// Subscribe to Studio monthly with 1 extra seat (¥299 + ¥49 = ¥348) -> 6 seats total.
	oneExtra := 1
	studioRes, err := SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamName:     "后期主力团队",
		ExtraSeats:   &oneExtra,
		RequestID:    "sub_studio_1",
	}, now)
	require.NoError(t, err)
	require.NotNil(t, studioRes.Team)
	require.EqualValues(t, 29900+4900, studioRes.PaidFen)
	require.Equal(t, 6, studioRes.Membership.SeatLimit)

	// Mid-cycle seat upgrade (+2 seats with 15 days left -> ceiling 1 billing month: 2 * 4900 = 9800 fen).
	halfTime := now.Add(15 * 24 * time.Hour)
	seatRes, err := AddBeefTVTeamSeatsFromWallet(owner.Id, studioRes.Team.PublicID, 2, "seat_up_1", halfTime)
	require.NoError(t, err)
	require.Equal(t, 8, seatRes.Membership.SeatLimit)
	require.Equal(t, 3, seatRes.Membership.ExtraSeats)
	require.EqualValues(t, 9800, seatRes.PaidFen)

	// Replay seat upgrade with same request_id is idempotent (no double seats, no double charge).
	seatReplay, err := AddBeefTVTeamSeatsFromWallet(owner.Id, studioRes.Team.PublicID, 2, "seat_up_1", halfTime.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, 8, seatReplay.Membership.SeatLimit)
	require.EqualValues(t, 0, seatReplay.PaidFen)

	// Reusing seat_upgrade request_id on wallet transfer MUST fail with ErrBeefTVInvalidInput.
	_, _, err = TransferBeefTVTeamWallet(studioRes.Team.PublicID, owner.Id, "to_team", 500000, "", "seat_up_1", halfTime)
	require.ErrorIs(t, err, ErrBeefTVInvalidInput)

	// Confirm seat_upgrade ledger row was recorded.
	ledgers, total, err := ListBeefTVTeamLedger(studioRes.Team.ID, 1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, "seat_upgrade", ledgers[0].EntryType)

	// Active Studio renewal MUST reject changing extra_seats (prevents both silent seat drop and pricing bypass).
	zeroExtra := 0
	_, err = SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamPublicID: studioRes.Team.PublicID,
		ExtraSeats:   &zeroExtra,
		RequestID:    "sub_studio_shrink",
	}, halfTime)
	require.ErrorIs(t, err, ErrBeefTVInvalidSeatCount)

	// Active Studio renewal with ExtraSeats == nil preserves all 3 paid extra seats (8 seats total).
	renewKeepSeats, err := SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamPublicID: studioRes.Team.PublicID,
		RequestID:    "sub_studio_keep_seats",
	}, halfTime)
	require.NoError(t, err)
	require.Equal(t, 8, renewKeepSeats.Membership.SeatLimit)
	require.Equal(t, 3, renewKeepSeats.Membership.ExtraSeats)
	require.EqualValues(t, 29900+3*4900, renewKeepSeats.PaidFen)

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

	// Invite admin (code stored as SHA-256 hash only).
	invAdmin, codeAdmin, err := CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID: team.PublicID,
		ActorUserID:  owner.Id,
		Role:         BeefTVTeamRoleAdmin,
		MaxUses:      1,
		ExpiresHours: 24,
	}, now)
	require.NoError(t, err)
	require.NotEqual(t, codeAdmin, invAdmin.TokenHash)
	require.Equal(t, HashBeefTVInviteCode(codeAdmin), invAdmin.TokenHash)

	_, mAdmin, err := AcceptBeefTVTeamInvite(codeAdmin, admin.Id, now)
	require.NoError(t, err)
	require.Equal(t, BeefTVTeamRoleAdmin, mAdmin.Role)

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
		TeamPublicID:    team.PublicID,
		ActorUserID:     admin.Id,
		Role:            BeefTVTeamRoleMember,
		LimitMode:       BeefTVLimitModeMonthly,
		SpendLimitQuota: 30 * 500000,
		MaxUses:         5,
		ExpiresHours:    24,
	}, now)
	require.NoError(t, err)

	_, mMember, err := AcceptBeefTVTeamInvite(codeMember, member.Id, now)
	require.NoError(t, err)
	require.Equal(t, BeefTVLimitModeMonthly, mMember.LimitMode)
	require.EqualValues(t, 30*500000, mMember.SpendLimitQuota)

	// Seat cap is 3 (owner + admin + member = 3): 4th user must be blocked with ErrBeefTVTeamSeatFull.
	_, _, err = AcceptBeefTVTeamInvite(codeMember, extra.Id, now)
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

	// Frozen member can still voluntarily leave the team, freeing 1 seat!
	require.NoError(t, RemoveBeefTVTeamMember(team.PublicID, member.Id, member.Id))

	// Frozen/removed member MUST NOT self-rejoin using an old invite issued before they left!
	_, _, err = AcceptBeefTVTeamInvite(codeMember, member.Id, now.Add(time.Minute))
	require.ErrorIs(t, err, ErrBeefTVTeamInviteInvalid)

	// Now extra user can join using the freed seat!
	_, _, err = AcceptBeefTVTeamInvite(codeMember, extra.Id, now)
	require.NoError(t, err)

	// Extra user spends 20*500000, leaves, and is re-invited with a FRESH invite: spend history MUST be preserved!
	_, err = DecreaseTeamQuotaStrict(team.ID, extra.Id, 20*500000, now)
	require.NoError(t, err)
	require.NoError(t, RemoveBeefTVTeamMember(team.PublicID, extra.Id, extra.Id))
	_, freshCode, err := CreateBeefTVTeamInvite(BeefTVCreateInviteParams{
		TeamPublicID:    team.PublicID,
		ActorUserID:     admin.Id,
		Role:            BeefTVTeamRoleMember,
		LimitMode:       BeefTVLimitModeMonthly,
		SpendLimitQuota: 30 * 500000,
		MaxUses:         1,
		ExpiresHours:    24,
	}, time.Now().Add(2*time.Second))
	require.NoError(t, err)
	_, rejoined, err := AcceptBeefTVTeamInvite(freshCode, extra.Id, time.Now().Add(3*time.Second))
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
	sub1, err := SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamName:     "阿尔法剪辑组",
		RequestID:    "admin_gov_sub_1",
	}, now)
	require.NoError(t, err)
	team1 := sub1.Team

	sub2, err := SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       owner.Id,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamName:     "贝塔后期组",
		RequestID:    "admin_gov_sub_2",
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

	// 2. Admin adds u1 directly into team1 with monthly limit ¥100.
	joinedTeam, joinedMember, err := AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:       common.RoleAdminUser,
		TeamPublicID:    team1.PublicID,
		TargetUserID:    u1.Id,
		Role:            BeefTVTeamRoleMember,
		LimitMode:       BeefTVLimitModeMonthly,
		SpendLimitQuota: 100 * 500000,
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

	// 3. Fill remaining seats (u2, u3, u4 -> 5/5 seats used), then u5 hits seat cap!
	for _, u := range []*User{u2, u3, u4} {
		_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
			ActorRole:    common.RoleAdminUser,
			TeamPublicID: team1.PublicID,
			TargetUserID: u.Id,
			Role:         BeefTVTeamRoleMember,
		}, now)
		require.NoError(t, err)
	}
	_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:    common.RoleAdminUser,
		TeamPublicID: team1.PublicID,
		TargetUserID: u5.Id,
		Role:         BeefTVTeamRoleMember,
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

	// 7. Adding to an expired Studio team is rejected with ErrBeefTVStudioRequired.
	futureAfterExpiry := now.Add(45 * 24 * time.Hour)
	_, _, err = AdminAddBeefTVTeamMember(AdminAddBeefTVTeamMemberParams{
		ActorRole:    common.RoleAdminUser,
		TeamPublicID: team2.PublicID,
		TargetUserID: u5.Id,
		Role:         BeefTVTeamRoleMember,
	}, futureAfterExpiry)
	require.ErrorIs(t, err, ErrBeefTVStudioRequired)

	// 8. SiteAdmin (role=10) cannot view or mutate a Root-owned team!
	rootOwner := createEnterpriseTestUser(t, 0, 2000*500000)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", rootOwner.Id).Update("role", common.RoleRootUser).Error)
	rootSub, err := SubscribeBeefTVMembershipFromWallet(BeefTVSubscribeParams{
		UserID:       rootOwner.Id,
		PlanCode:     BeefTVPlanStudio,
		BillingCycle: BeefTVBillingCycleMonthly,
		TeamName:     "超管专属团队",
		RequestID:    "admin_gov_sub_root",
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
