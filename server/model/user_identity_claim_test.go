package model

import (
	"fmt"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Identity-claim regression tests.
//
// These run on the ordinary SQLite test database: the claim key is the
// enforcement, so it behaves the same on every engine. The real-engine
// concurrency runs live in phase2_real_engine_test.go (opt-in, isolated
// instance), and the multi-process acceptance in phase2_multiprocess_test.go.

func setupIdentityClaimTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	prevDB := DB
	prevLogDB := LOG_DB
	prevSQLite, prevMySQL, prevPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL

	dsn := fmt.Sprintf("file:identity-claim-%s?mode=memory&cache=shared", sanitizeTestName(t.Name()))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&User{}, &TopUp{}, &UserIdentityClaim{}, &UserIdentityBackfillState{}, &Log{},
	))
	DB, LOG_DB = db, db
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = true, false, false

	t.Cleanup(func() {
		DB, LOG_DB = prevDB, prevLogDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = prevSQLite, prevMySQL, prevPostgres
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func sanitizeTestName(name string) string {
	out := make([]rune, 0, len(name))
	for _, r := range name {
		if r == '/' || r == ' ' {
			out = append(out, '_')
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

func seedIdentityUser(t *testing.T, db *gorm.DB, id int, email string) *User {
	t.Helper()
	user := &User{
		Id:       id,
		Username: fmt.Sprintf("identity-user-%d", id),
		Email:    email,
		AffCode:  fmt.Sprintf("identity-code-%d", id),
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	return user
}

func claimFor(t *testing.T, db *gorm.DB, kind, value string) *UserIdentityClaim {
	t.Helper()
	var claim UserIdentityClaim
	err := db.Where("kind = ? AND normalized_value = ?", kind, NormalizeIdentityValue(kind, value)).First(&claim).Error
	if err != nil {
		return nil
	}
	return &claim
}

// The claim insert is the race decision: concurrent binds of one address on the
// same database must leave exactly one owner.
func TestIdentityClaimConcurrentBindsHaveOneOwner(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	const address = "claim-race@example.com"
	seedIdentityUser(t, db, 7001, "")
	seedIdentityUser(t, db, 7002, "")

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, 2)
	for i, id := range []int{7001, 7002} {
		wg.Add(1)
		go func(index, userID int) {
			defer wg.Done()
			<-start
			errs[index] = BindUserEmail(userID, address)
		}(i, id)
	}
	close(start)
	wg.Wait()

	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
		}
	}
	require.Equal(t, 1, succeeded, "exactly one concurrent bind may report success; errs=%v", errs)

	var holders int64
	require.NoError(t, db.Model(&User{}).Where("email = ?", address).Count(&holders).Error)
	require.EqualValues(t, 1, holders)

	var claims int64
	require.NoError(t, db.Model(&UserIdentityClaim{}).
		Where("kind = ? AND normalized_value = ?", IdentityKindEmail, address).Count(&claims).Error)
	require.EqualValues(t, 1, claims, "a failed bind must not leave a second claim row")
}

// A conflicted reservation (legacy value held by several accounts) is owned by
// nobody and must refuse new binds without modifying any existing row.
func TestIdentityConflictedReservationBlocksNewBinds(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	const address = "Legacy@Example.com"
	first := seedIdentityUser(t, db, 7010, address)
	second := seedIdentityUser(t, db, 7011, "legacy@example.com")

	require.NoError(t, RunUserIdentityClaimBackfill())

	claim := claimFor(t, db, IdentityKindEmail, address)
	require.NotNil(t, claim)
	require.Equal(t, identityClaimStatusConflicted, claim.Status, "a value held twice must not be owned by one account")
	require.Equal(t, identityClaimNoOwner, claim.UserId)

	attacker := seedIdentityUser(t, db, 7012, "")
	err := BindUserEmail(attacker.Id, "legacy@example.com")
	require.ErrorIs(t, err, ErrEmailAlreadyBound)

	// The legacy rows are untouched.
	var refreshedFirst, refreshedSecond User
	require.NoError(t, db.First(&refreshedFirst, first.Id).Error)
	require.NoError(t, db.First(&refreshedSecond, second.Id).Error)
	require.Equal(t, address, refreshedFirst.Email)
	require.Equal(t, "legacy@example.com", refreshedSecond.Email)

	var attackerRow User
	require.NoError(t, db.First(&attackerRow, attacker.Id).Error)
	require.Empty(t, attackerRow.Email)
}

// A legacy holder re-verifying the address it already holds must succeed, even
// when the value is a conflicted reservation: otherwise the recorded duplicate
// groups would be locked out of their own address.
func TestIdentityHolderCanReVerifyItsOwnAddress(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	const address = "reverify@example.com"
	holder := seedIdentityUser(t, db, 7020, address)
	seedIdentityUser(t, db, 7021, "ReVerify@example.com")

	require.NoError(t, RunUserIdentityClaimBackfill())
	require.Equal(t, identityClaimStatusConflicted, claimFor(t, db, IdentityKindEmail, address).Status)

	require.NoError(t, BindUserEmail(holder.Id, address), "re-verifying your own address must not fail")

	var refreshed User
	require.NoError(t, db.First(&refreshed, holder.Id).Error)
	require.Equal(t, address, refreshed.Email)
}

// Moving to a different address must release the claim on the old one, or the
// old address stays locked to an account that no longer holds it.
func TestIdentityRebindReleasesTheSupersededClaim(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	user := seedIdentityUser(t, db, 7030, "")
	require.NoError(t, BindUserEmail(user.Id, "old-address@example.com"))
	require.NotNil(t, claimFor(t, db, IdentityKindEmail, "old-address@example.com"))

	require.NoError(t, BindUserEmail(user.Id, "new-address@example.com"))
	require.Nil(t, claimFor(t, db, IdentityKindEmail, "old-address@example.com"),
		"the superseded address must no longer be reserved")
	require.NotNil(t, claimFor(t, db, IdentityKindEmail, "new-address@example.com"))

	// And it is genuinely free again.
	other := seedIdentityUser(t, db, 7031, "")
	require.NoError(t, BindUserEmail(other.Id, "old-address@example.com"))
}

// ClearBinding releases the claim so the account can bind it again and so nobody
// is blocked by a binding that no longer exists.
func TestClearBindingReleasesTheClaim(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	user := seedIdentityUser(t, db, 7040, "")
	require.NoError(t, BindUserEmail(user.Id, "clear-me@example.com"))

	loaded := &User{Id: user.Id}
	require.NoError(t, db.First(loaded, user.Id).Error)
	require.NoError(t, loaded.ClearBinding("email"))

	require.Nil(t, claimFor(t, db, IdentityKindEmail, "clear-me@example.com"))
	other := seedIdentityUser(t, db, 7041, "")
	require.NoError(t, BindUserEmail(other.Id, "clear-me@example.com"))
}

// A soft delete keeps the reservation (CheckUserExistOrDeleted and GetMaxUserId
// are Unscoped, so the fork treats a soft-deleted account as still holding its
// address); a hard delete releases it, because the row no longer exists to hold
// anything.
func TestIdentitySoftDeleteKeepsAndHardDeleteReleases(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	soft := seedIdentityUser(t, db, 7050, "")
	require.NoError(t, BindUserEmail(soft.Id, "soft-delete@example.com"))
	require.NoError(t, soft.Delete())
	require.NotNil(t, claimFor(t, db, IdentityKindEmail, "soft-delete@example.com"),
		"a soft-deleted account keeps its address reserved")

	hard := seedIdentityUser(t, db, 7051, "")
	require.NoError(t, BindUserEmail(hard.Id, "hard-delete@example.com"))
	require.NoError(t, hard.HardDelete())
	require.Nil(t, claimFor(t, db, IdentityKindEmail, "hard-delete@example.com"))

	other := seedIdentityUser(t, db, 7052, "")
	require.NoError(t, BindUserEmail(other.Id, "hard-delete@example.com"))
}

// The occupancy query must answer "taken" for a value held by two or more rows.
// The previous implementation compared RowsAffected to exactly 1, so a
// duplicated value was reported as FREE.
func TestIsEmailAlreadyTakenDetectsMultipleHolders(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	seedIdentityUser(t, db, 7060, "dup@example.com")
	seedIdentityUser(t, db, 7061, "dup@example.com")

	require.True(t, IsEmailAlreadyTaken("dup@example.com"), "two holders must read as taken")
	require.True(t, IsEmailAlreadyTaken("DUP@example.com"), "the rule is case-insensitive")
	require.True(t, IsEmailAlreadyTaken("  dup@example.com  "))
	require.False(t, IsEmailAlreadyTaken("nobody@example.com"))
}

// A password reset must touch exactly one confirmed account, and must refuse an
// address that resolves to several accounts instead of overwriting all of them.
func TestResetUserPasswordByEmailRefusesAmbiguousAddress(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	single := seedIdentityUser(t, db, 7070, "single@example.com")
	require.NoError(t, ResetUserPasswordByEmail("SINGLE@example.com", "new-password-1"))

	var refreshed User
	require.NoError(t, db.First(&refreshed, single.Id).Error)
	require.True(t, common.ValidatePasswordAndHash("new-password-1", refreshed.Password),
		"the normalised address must resolve to its single owner")

	first := seedIdentityUser(t, db, 7071, "many@example.com")
	second := seedIdentityUser(t, db, 7072, "many@example.com")
	before := map[int]string{}
	for _, id := range []int{first.Id, second.Id} {
		var row User
		require.NoError(t, db.First(&row, id).Error)
		before[id] = row.Password
	}

	err := ResetUserPasswordByEmail("many@example.com", "should-not-apply")
	require.ErrorIs(t, err, ErrEmailIdentityAmbiguous)
	for _, id := range []int{first.Id, second.Id} {
		var row User
		require.NoError(t, db.First(&row, id).Error)
		require.Equal(t, before[id], row.Password, "an ambiguous address must not reset anything")
	}

	require.ErrorIs(t, ResetUserPasswordByEmail("absent@example.com", "x"), ErrEmailIdentityNotFound)

	// A soft-deleted-only holder is not a reset target.
	gone := seedIdentityUser(t, db, 7073, "gone@example.com")
	require.NoError(t, gone.Delete())
	require.ErrorIs(t, ResetUserPasswordByEmail("gone@example.com", "x"), ErrEmailIdentityNotFound)
}

// The backfill is add-only, idempotent, and never leaves a single owner on a
// value that more than one row holds — including when the duplication appears
// between two runs.
func TestIdentityBackfillIsIdempotentAndNeverLeavesFirstOwner(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	solo := seedIdentityUser(t, db, 7080, "solo@example.com")
	seedIdentityUser(t, db, 7081, "")
	seedIdentityUser(t, db, 7082, "") // no address at all -> no claim row
	soft := seedIdentityUser(t, db, 7083, "soft-backfill@example.com")
	require.NoError(t, soft.Delete())

	require.NoError(t, RunUserIdentityClaimBackfill())
	require.True(t, identityBackfillCompleted(DB))

	soloClaim := claimFor(t, db, IdentityKindEmail, "solo@example.com")
	require.NotNil(t, soloClaim)
	require.Equal(t, solo.Id, soloClaim.UserId)
	require.Equal(t, identityClaimStatusClaimed, soloClaim.Status)

	softClaim := claimFor(t, db, IdentityKindEmail, "soft-backfill@example.com")
	require.NotNil(t, softClaim, "soft-deleted rows are scanned too")
	require.Equal(t, soft.Id, softClaim.UserId)

	require.Nil(t, claimFor(t, db, IdentityKindEmail, ""), "an empty value reserves nothing")

	// A re-run is a no-op.
	var claimsBefore int64
	require.NoError(t, db.Model(&UserIdentityClaim{}).Count(&claimsBefore).Error)
	require.NoError(t, RunUserIdentityClaimBackfill())
	var claimsAfter int64
	require.NoError(t, db.Model(&UserIdentityClaim{}).Count(&claimsAfter).Error)
	require.EqualValues(t, claimsBefore, claimsAfter)

	// The value becomes duplicated. The AUTOMATIC pass must not touch the existing
	// reservation: it is insert-only, so it can never revoke a claim that a live
	// bind created between its scan and its write.
	seedIdentityUser(t, db, 7084, "SOLO@example.com")
	require.NoError(t, db.Model(&UserIdentityBackfillState{}).Where("id = ?", identityBackfillStateId).
		Update("completed_at", 0).Error)
	require.NoError(t, RunUserIdentityClaimBackfill())

	stillClaimed := claimFor(t, db, IdentityKindEmail, "solo@example.com")
	require.NotNil(t, stillClaimed)
	require.Equal(t, identityClaimStatusClaimed, stillClaimed.Status,
		"the automatic pass must never downgrade or revoke an existing reservation")
	require.Equal(t, solo.Id, stillClaimed.UserId)

	// The EXPLICIT reconcile is the step that converges a value whose holder set
	// changed, and it is the one that guarantees the first owner is never kept.
	report, err := ReconcileUserIdentityClaims()
	require.NoError(t, err)
	require.Positive(t, report.Changed, "the reconcile must report the value it reclassified")

	downgraded := claimFor(t, db, IdentityKindEmail, "solo@example.com")
	require.NotNil(t, downgraded)
	require.Equal(t, identityClaimStatusConflicted, downgraded.Status,
		"a duplicated value must never keep its first owner")
	require.Equal(t, identityClaimNoOwner, downgraded.UserId)

	// A single-owner value is left exactly as it was, and the reconcile is
	// idempotent.
	require.Equal(t, identityClaimStatusClaimed, claimFor(t, db, IdentityKindEmail, "soft-backfill@example.com").Status)
	second, err := ReconcileUserIdentityClaims()
	require.NoError(t, err)
	require.Zero(t, second.Changed, "a second reconcile must have nothing left to change")
}

// The legacy pre-filter keeps collisions out while the backfill has not
// completed, and the bind still ends up as exactly one holder.
func TestIdentityBindUsesLegacyPrefilterBeforeBackfill(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	legacy := seedIdentityUser(t, db, 7090, "legacy-holder@example.com")
	require.False(t, identityBackfillCompleted(db), "no completed backfill in this fixture")

	newcomer := seedIdentityUser(t, db, 7091, "")
	err := BindUserEmail(newcomer.Id, "Legacy-Holder@example.com")
	require.ErrorIs(t, err, ErrEmailAlreadyBound,
		"a case-variant of a legacy value must not become a second holder")
	require.Nil(t, claimFor(t, db, IdentityKindEmail, "legacy-holder@example.com"),
		"the refused bind must not leave its claim behind")

	var refreshed User
	require.NoError(t, db.First(&refreshed, legacy.Id).Error)
	require.Equal(t, "legacy-holder@example.com", refreshed.Email)
}

// The billing-email bypass: a conflicting address must not be written, and must
// never fail the settlement of an order that was really paid.
func TestBillingEmailConflictDoesNotFailSettlement(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	holder := seedIdentityUser(t, db, 7100, "billing-holder@example.com")
	payer := seedIdentityUser(t, db, 7101, "")

	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousUnit })

	const tradeNo = "IDENTITY-BILLING-CONFLICT-1"
	require.NoError(t, db.Create(&TopUp{
		UserId: payer.Id, TradeNo: tradeNo, PaymentMethod: "creem",
		Amount: 3, Money: 3, Status: common.TopUpStatusPending, CreateTime: common.GetTimestamp(),
	}).Error)

	require.NoError(t, RechargeCreem(tradeNo, "billing-holder@example.com", "Payer"),
		"an address conflict must not fail a real settlement")

	var refreshedPayer User
	require.NoError(t, db.First(&refreshedPayer, payer.Id).Error)
	require.Empty(t, refreshedPayer.Email, "a conflicting billing address must not be written")
	// Creem's ordinary SKU credits Amount directly as quota (see RechargeCreem).
	require.Equal(t, 3, refreshedPayer.Quota, "the paid order must still credit")

	var refreshedHolder User
	require.NoError(t, db.First(&refreshedHolder, holder.Id).Error)
	require.Equal(t, "billing-holder@example.com", refreshedHolder.Email)

	var succeeded int64
	require.NoError(t, db.Model(&TopUp{}).Where("trade_no = ? AND status = ?", tradeNo, common.TopUpStatusSuccess).Count(&succeeded).Error)
	require.EqualValues(t, 1, succeeded, "the order must still complete")

	// And the free-address case still fills the email and reserves it.
	freePayer := seedIdentityUser(t, db, 7102, "")
	const freeTradeNo = "IDENTITY-BILLING-FREE-1"
	require.NoError(t, db.Create(&TopUp{
		UserId: freePayer.Id, TradeNo: freeTradeNo, PaymentMethod: "creem",
		Amount: 1, Money: 1, Status: common.TopUpStatusPending, CreateTime: common.GetTimestamp(),
	}).Error)
	require.NoError(t, RechargeCreem(freeTradeNo, "free-billing@example.com", "Payer"))
	require.NotNil(t, claimFor(t, db, IdentityKindEmail, "free-billing@example.com"))

	// A second account cannot take the same billing address afterwards.
	late := seedIdentityUser(t, db, 7103, "")
	require.ErrorIs(t, BindUserEmail(late.Id, "free-billing@example.com"), ErrEmailAlreadyBound)
}

// A generic whole-row profile write must not resurrect an identity column from a
// snapshot taken before a bind moved it. Without the Omit, the write would put
// the old address back after the bind had already released its claim, leaving two
// accounts on one address while the claim table still reported a single owner.
func TestGenericProfileUpdateCannotRevertABoundAddress(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	user := seedIdentityUser(t, db, 7110, "")
	require.NoError(t, BindUserEmail(user.Id, "first-address@example.com"))

	// A generic writer such as GetAffCode/GenerateAccessToken reads the row first
	// and writes it back later.
	stale := &User{Id: user.Id}
	require.NoError(t, db.First(stale, user.Id).Error)

	require.NoError(t, BindUserEmail(user.Id, "second-address@example.com"))

	stale.Username = "profile-renamed"
	require.NoError(t, stale.Update(false))

	var refreshed User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, "second-address@example.com", refreshed.Email,
		"a stale profile write must not resurrect the previous address")
	require.Equal(t, "profile-renamed", refreshed.Username, "the profile field itself must still be written")

	require.Nil(t, claimFor(t, db, IdentityKindEmail, "first-address@example.com"),
		"the superseded address must stay released")
	other := seedIdentityUser(t, db, 7111, "")
	require.NoError(t, BindUserEmail(other.Id, "first-address@example.com"),
		"the released address must be genuinely reusable")
}

// A registration that fails must not pay the inviter, and a successful one must
// pay exactly once — the credit now lives in the invitee row's transaction, so
// this also guards against the same reward being applied both inside it and
// again in the post-commit bonus path.
func TestRegistrationRewardIsPaidExactlyOnceAndNeverOnFailure(t *testing.T) {
	db := setupIdentityClaimTestDB(t)

	previousInviter, previousInvitee, previousNew := common.QuotaForInviter, common.QuotaForInvitee, common.QuotaForNewUser
	common.QuotaForInviter = 100
	common.QuotaForInvitee = 0
	common.QuotaForNewUser = 0
	t.Cleanup(func() {
		common.QuotaForInviter, common.QuotaForInvitee, common.QuotaForNewUser = previousInviter, previousInvitee, previousNew
	})

	inviter := seedIdentityUser(t, db, 7300, "")
	seedIdentityUser(t, db, 7301, "already-taken@example.com")

	// The address is taken, so the claim aborts the whole transaction: no account
	// and no reward.
	failing := &User{
		Username: "phase2-reward-failing",
		Email:    "already-taken@example.com",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	err := failing.Insert(inviter.Id)
	require.ErrorIs(t, err, ErrEmailAlreadyBound)

	var afterFailure User
	require.NoError(t, db.First(&afterFailure, inviter.Id).Error)
	require.Zero(t, afterFailure.AffCount, "a failed registration must not pay the inviter")
	require.Zero(t, afterFailure.AffQuota)
	require.Zero(t, afterFailure.AffHistoryQuota)

	var failedRows int64
	require.NoError(t, db.Model(&User{}).Where("username = ?", "phase2-reward-failing").Count(&failedRows).Error)
	require.EqualValues(t, 0, failedRows, "a failed registration must not leave an account behind")

	// A successful registration pays exactly once.
	succeeding := &User{
		Username: "phase2-reward-succeeding",
		Email:    "phase2-reward-ok@example.com",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, succeeding.Insert(inviter.Id))

	var afterSuccess User
	require.NoError(t, db.First(&afterSuccess, inviter.Id).Error)
	require.Equal(t, 1, afterSuccess.AffCount, "exactly one invite must be counted")
	require.Equal(t, 100, afterSuccess.AffQuota, "exactly one reward must be paid")
	require.Equal(t, 100, afterSuccess.AffHistoryQuota)
}

// Provider ids are opaque and case-sensitive; emails are not. Both rules must hold
// on terms that do not depend on an engine's collation, which is why uniqueness
// lives on a hex digest of the normalised value rather than on the value column.
func TestProviderIdentityIsCaseSensitiveWhileEmailIsNot(t *testing.T) {
	db := setupIdentityClaimTestDB(t)

	lower := seedIdentityUser(t, db, 7400, "")
	upper := seedIdentityUser(t, db, 7401, "")
	require.NoError(t, BindUserProviderIdentity(IdentityKindGitHub, lower.Id, "gh-abc123"))
	require.NoError(t, BindUserProviderIdentity(IdentityKindGitHub, upper.Id, "GH-ABC123"),
		"two provider ids that differ only in case are two different identities")

	var refreshedLower, refreshedUpper User
	require.NoError(t, db.First(&refreshedLower, lower.Id).Error)
	require.NoError(t, db.First(&refreshedUpper, upper.Id).Error)
	require.Equal(t, "gh-abc123", refreshedLower.GitHubId)
	require.Equal(t, "GH-ABC123", refreshedUpper.GitHubId, "the stored value must not be folded")

	// The byte-exact id stays single-owner.
	third := seedIdentityUser(t, db, 7402, "")
	require.ErrorIs(t, BindUserProviderIdentity(IdentityKindGitHub, third.Id, "gh-abc123"), ErrIdentityAlreadyBound)
	require.ErrorIs(t, BindUserProviderIdentity(IdentityKindGitHub, third.Id, "GH-ABC123"), ErrIdentityAlreadyBound)

	// Email keeps the case-insensitive rule.
	first := seedIdentityUser(t, db, 7403, "")
	require.NoError(t, BindUserEmail(first.Id, "Mixed@Example.com"))
	second := seedIdentityUser(t, db, 7404, "")
	require.ErrorIs(t, BindUserEmail(second.Id, "mixed@example.com"), ErrEmailAlreadyBound)
	require.ErrorIs(t, BindUserEmail(second.Id, "MIXED@EXAMPLE.COM"), ErrEmailAlreadyBound)

	// The occupancy query follows the same split: a case variant is not "taken" for
	// a provider, and is "taken" for an email.
	require.False(t, IsGitHubIdAlreadyTaken("GH-abc123"), "a case variant must not read as taken")
	require.True(t, IsGitHubIdAlreadyTaken("gh-abc123"))
	require.True(t, IsEmailAlreadyTaken("MIXED@example.com"))
}

// The uniqueness key must be a real, unique index on the byte-exact digest, and
// two values that only differ in case must produce two distinct keys.
func TestClaimKeyIsByteExactAndIndexed(t *testing.T) {
	db := setupIdentityClaimTestDB(t)

	require.NotEqual(t, ClaimKeyFor(IdentityKindGitHub, "gh-abc123"), ClaimKeyFor(IdentityKindGitHub, "GH-ABC123"))
	require.Equal(t, ClaimKeyFor(IdentityKindEmail, "mal@example.com"), ClaimKeyFor(IdentityKindEmail, "MAL@example.com"),
		"the key normalises, so an email's case does not change its key")
	require.NotEqual(t, ClaimKeyFor(IdentityKindEmail, "same"), ClaimKeyFor(IdentityKindGitHub, "same"),
		"the kind is part of the key, so one byte string can be claimed once per kind")

	seedIdentityUser(t, db, 7410, "")
	require.NoError(t, BindUserProviderIdentity(IdentityKindGitHub, 7410, "KeyProbe"))

	expected := ClaimKeyFor(IdentityKindGitHub, "KeyProbe")
	var stored UserIdentityClaim
	require.NoError(t, db.Where("claim_key = ?", expected).First(&stored).Error)
	require.Equal(t, expected, stored.ClaimKey)
	require.Equal(t, "KeyProbe", stored.NormalizedValue)

	// A direct duplicate insert on the same digest must be refused by the database,
	// which is what proves the unique index exists rather than being assumed.
	duplicate := UserIdentityClaim{
		Kind: IdentityKindGitHub, NormalizedValue: "KeyProbe", ClaimKey: expected,
		UserId: 7411, Status: identityClaimStatusClaimed,
		CreatedAt: common.GetTimestamp(), UpdatedAt: common.GetTimestamp(),
	}
	require.Error(t, db.Create(&duplicate).Error, "the unique index on claim_key must reject a duplicate")
}

// B1: the automatic backfill must never revoke a reservation a live writer just
// created, and the explicit reconcile is what converges a value whose holder set
// changed.
//
// The control below reproduces the previous unconditional downgrade — an existing
// `claimed` row whose owner disagrees with the scan's stale classification is
// overwritten as `conflicted` — and shows that it destroys a legitimate claim. The
// automatic pass must therefore leave it alone, which the assertion after the
// control verifies on the same state.
func TestBackfillInsertOnlyDoesNotRevokeALiveClaim(t *testing.T) {
	db := setupIdentityClaimTestDB(t)

	const address = "live-claim@example.com"
	// The scan would classify the value as owned by this legacy row...
	legacy := seedIdentityUser(t, db, 7500, "")
	require.NoError(t, db.Model(&User{}).Where("id = ?", legacy.Id).Update("email", address).Error)
	// ...but the value is actually reserved by another account that bound it after
	// the scan read that row. The claim the live bind created is the authority.
	live := seedIdentityUser(t, db, 7501, "")
	require.NoError(t, ClaimIdentityTx(db, IdentityKindEmail, address, live.Id))

	var before UserIdentityClaim
	require.NoError(t, db.Where("claim_key = ?", ClaimKeyFor(IdentityKindEmail, address)).First(&before).Error)
	require.Equal(t, live.Id, before.UserId)
	require.Equal(t, identityClaimStatusClaimed, before.Status)

	// Control: the OLD write phase downgraded any row whose owner disagreed with the
	// scan. Reproduced here to show it really does revoke the live claim.
	downgrade := func() {
		require.NoError(t, db.Model(&UserIdentityClaim{}).Where("id = ?", before.Id).
			Updates(map[string]interface{}{
				"user_id": identityClaimNoOwner,
				"status":  identityClaimStatusConflicted,
			}).Error)
	}
	downgrade()
	var afterControl UserIdentityClaim
	require.NoError(t, db.First(&afterControl, before.Id).Error)
	require.Equal(t, identityClaimStatusConflicted, afterControl.Status,
		"the control must be able to revoke a live claim, otherwise the insert-only rule proves nothing")

	// Restore the live claim, then run the AUTOMATIC pass: it must not touch it.
	require.NoError(t, db.Model(&UserIdentityClaim{}).Where("id = ?", before.Id).
		Updates(map[string]interface{}{
			"user_id": live.Id,
			"status":  identityClaimStatusClaimed,
		}).Error)
	require.NoError(t, db.Model(&UserIdentityBackfillState{}).Where("id = ?", identityBackfillStateId).
		Update("completed_at", 0).Error)
	require.NoError(t, RunUserIdentityClaimBackfill())

	var afterBackfill UserIdentityClaim
	require.NoError(t, db.First(&afterBackfill, before.Id).Error)
	require.Equal(t, live.Id, afterBackfill.UserId,
		"the automatic pass must not take the value away from the account that holds it")
	require.Equal(t, identityClaimStatusClaimed, afterBackfill.Status)

	// A value the legacy data genuinely holds under two accounts is still isolated:
	// the pass classifies it as conflicted when nothing has reserved it yet.
	seedIdentityUser(t, db, 7502, "dup-backfill@example.com")
	seedIdentityUser(t, db, 7503, "DUP-BACKFILL@example.com")
	require.NoError(t, db.Model(&UserIdentityBackfillState{}).Where("id = ?", identityBackfillStateId).
		Update("completed_at", 0).Error)
	require.NoError(t, RunUserIdentityClaimBackfill())
	conflicted := claimFor(t, db, IdentityKindEmail, "dup-backfill@example.com")
	require.NotNil(t, conflicted)
	require.Equal(t, identityClaimStatusConflicted, conflicted.Status)
	require.Equal(t, identityClaimNoOwner, conflicted.UserId)
}

// B3: the legacy holder check must survive activation.
//
// A blue slot running the previous build writes `users` directly and creates no
// claim, so once the backfill has completed the claim table alone would no longer
// know about that row. The check therefore stays in the write paths for as long as
// such a slot can serve traffic, and a new holder is refused even though nothing
// claimed the value.
func TestIdentityLegacyPrefilterSurvivesActivation(t *testing.T) {
	db := setupIdentityClaimTestDB(t)

	// A completed backfill: enforcement is "active".
	require.NoError(t, RunUserIdentityClaimBackfill())
	require.True(t, identityBackfillCompleted(DB))

	// The old-build write: a user row with an address and no claim row at all.
	blueSlotRow := seedIdentityUser(t, db, 7600, "")
	require.NoError(t, db.Model(&User{}).Where("id = ?", blueSlotRow.Id).
		Update("email", "blue-slot@example.com").Error)
	require.Nil(t, claimFor(t, db, IdentityKindEmail, "blue-slot@example.com"),
		"precondition: the old build left no claim behind")

	// A bind from the new build must still be refused, case-variant included.
	newcomer := seedIdentityUser(t, db, 7601, "")
	require.ErrorIs(t, BindUserEmail(newcomer.Id, "BLUE-SLOT@example.com"), ErrEmailAlreadyBound,
		"the legacy check must not be dropped just because the backfill completed")
	require.ErrorIs(t, BindUserEmail(newcomer.Id, "blue-slot@example.com"), ErrEmailAlreadyBound)

	// Registration is refused the same way.
	registration := &User{
		Username: "blue-window-registration",
		Email:    "blue-slot@example.com",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.ErrorIs(t, registration.Insert(0), ErrEmailAlreadyBound)

	var holders int64
	require.NoError(t, db.Model(&User{}).Where("email = ?", "blue-slot@example.com").Count(&holders).Error)
	require.EqualValues(t, 1, holders, "the mixed-version window must not produce a second holder")
}

// The reconcile's scan is only a hint: a value it is about to change is re-derived
// under the holders' row locks, so a claim a concurrent bind created is not revoked
// by a stale classification.
//
// The scan is taken first (value V on account X), then the live data moves: X
// releases V and Y binds it. The stale classification still says "X owns V"; acting
// on it would take V away from Y, who is the account that actually holds it.
func TestReconcileDoesNotClobberALiveClaimFromAStaleScan(t *testing.T) {
	db := setupIdentityClaimTestDB(t)

	const address = "reconcile-live@example.com"
	x := seedIdentityUser(t, db, 7700, address)
	y := seedIdentityUser(t, db, 7701, "")

	// The scan (as the reconcile would take it).
	groups, _, _, err := identityClaimGroups(nil)
	require.NoError(t, err)
	stale := groups[IdentityKindEmail+"\x00"+address]
	require.NotNil(t, stale, "the scan must have seen the value on X")
	require.Equal(t, x.Id, stale.UserID)

	// Live change: X releases the address, Y binds it.
	require.NoError(t, db.Model(&User{}).Where("id = ?", x.Id).Update("email", "reconcile-live-moved@example.com").Error)
	require.NoError(t, BindUserEmail(y.Id, address))

	var before UserIdentityClaim
	require.NoError(t, db.Where("claim_key = ?", ClaimKeyFor(IdentityKindEmail, address)).First(&before).Error)
	require.Equal(t, y.Id, before.UserId)

	// Control: acting on the stale classification (what the reconcile used to do)
	// really does take the value away from the account that holds it.
	require.NoError(t, db.Model(&UserIdentityClaim{}).Where("id = ?", before.Id).
		Updates(map[string]interface{}{"user_id": x.Id, "status": identityClaimStatusClaimed}).Error)
	var afterControl UserIdentityClaim
	require.NoError(t, db.First(&afterControl, before.Id).Error)
	require.Equal(t, x.Id, afterControl.UserId,
		"the control must be able to hand the value to the stale owner, otherwise the re-verification proves nothing")

	// Restore Y's claim and re-derive the value the way the reconcile now does.
	require.NoError(t, db.Model(&UserIdentityClaim{}).Where("id = ?", before.Id).
		Updates(map[string]interface{}{"user_id": y.Id, "status": identityClaimStatusClaimed}).Error)
	changed, err := reconcileIdentityValue(IdentityKindEmail, address, ClaimKeyFor(IdentityKindEmail, address))
	require.NoError(t, err)
	require.False(t, changed, "the live single holder already owns it, so nothing may change")

	var afterReverify UserIdentityClaim
	require.NoError(t, db.First(&afterReverify, before.Id).Error)
	require.Equal(t, y.Id, afterReverify.UserId, "the account that holds the value keeps it")

	// And a full reconcile run agrees.
	report, err := ReconcileUserIdentityClaims()
	require.NoError(t, err)
	require.NotNil(t, report)

	var afterFull UserIdentityClaim
	require.NoError(t, db.First(&afterFull, before.Id).Error)
	require.Equal(t, y.Id, afterFull.UserId)
	require.Equal(t, identityClaimStatusClaimed, afterFull.Status)
}

// A value genuinely held by two accounts is still isolated by the reconcile, and a
// value nobody holds is left alone rather than deleted.
func TestReconcileIsolatesDuplicatesAndLeavesFreeValuesAlone(t *testing.T) {
	db := setupIdentityClaimTestDB(t)

	seedIdentityUser(t, db, 7710, "reconcile-dup@example.com")
	seedIdentityUser(t, db, 7711, "RECONCILE-DUP@example.com")

	// A value nobody holds, with a claim row left behind (the account moved away and
	// the row must not be deleted by the reconcile).
	free := seedIdentityUser(t, db, 7712, "")
	require.NoError(t, ClaimIdentityTx(db, IdentityKindEmail, "reconcile-free@example.com", free.Id))
	require.NoError(t, db.Model(&User{}).Where("id = ?", free.Id).Update("email", "").Error)

	report, err := ReconcileUserIdentityClaims()
	require.NoError(t, err)
	require.Positive(t, report.Conflicted, "the duplicated value must be classified as a conflict")

	dup := claimFor(t, db, IdentityKindEmail, "reconcile-dup@example.com")
	require.NotNil(t, dup)
	require.Equal(t, identityClaimStatusConflicted, dup.Status)
	require.Equal(t, identityClaimNoOwner, dup.UserId)

	require.NotNil(t, claimFor(t, db, IdentityKindEmail, "reconcile-free@example.com"),
		"a value nobody holds must be left alone, not deleted")
}

// The upgrade path for a claim table an earlier build of this same batch already
// populated: it has rows but no claim_key, so the column has to be added with a
// default, backfilled, and only then may the unique index exist.
func TestClaimKeyMigrationUpgradesAPopulatedLegacyTable(t *testing.T) {
	db := setupIdentityClaimTestDB(t)

	// Recreate the table in its pre-digest shape, with rows.
	require.NoError(t, db.Migrator().DropTable(&UserIdentityClaim{}))
	require.NoError(t, db.Exec(`CREATE TABLE user_identity_claims (
		id integer primary key autoincrement,
		kind varchar(32) not null,
		normalized_value varchar(255) not null,
		user_id integer not null,
		status varchar(16) not null,
		created_at integer not null,
		updated_at integer not null
	)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_user_identity_claims_kind_value ON user_identity_claims (kind, normalized_value)`).Error)
	require.NoError(t, db.Exec(`CREATE INDEX idx_user_identity_claim_lookup ON user_identity_claims (kind, normalized_value)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO user_identity_claims (kind, normalized_value, user_id, status, created_at, updated_at)
		VALUES ('github','LegacyCase',7701,'claimed',1,1), ('github','legacycase',7702,'claimed',1,1),
		       ('email','legacy@example.com',7703,'claimed',1,1)`).Error)

	require.NoError(t, ensureUserIdentityClaimKey())

	// Column present, digests written, unique index real, obsolete indexes gone.
	require.True(t, db.Migrator().HasColumn(&UserIdentityClaim{}, "ClaimKey"))
	require.True(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "ux_user_identity_claim_key"))
	require.False(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "idx_user_identity_claims_kind_value"),
		"the collation-dependent unique index must be dropped")
	require.False(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "idx_user_identity_claim_lookup"),
		"the oversize lookup index must be dropped")

	var migrated []UserIdentityClaim
	require.NoError(t, db.Order("id asc").Find(&migrated).Error)
	require.Len(t, migrated, 3)
	for _, row := range migrated {
		require.Equal(t, ClaimKeyFor(row.Kind, row.NormalizedValue), row.ClaimKey,
			"every existing row must get its digest, and the two case variants must get different ones")
	}
	require.NotEqual(t, migrated[0].ClaimKey, migrated[1].ClaimKey)

	// The migrated table behaves per the rule: case-variant provider ids are two
	// identities, and a duplicate digest is refused.
	seedIdentityUser(t, db, 7704, "")
	require.NoError(t, BindUserProviderIdentity(IdentityKindGitHub, 7704, "ThirdCase"))
	duplicate := UserIdentityClaim{
		Kind: IdentityKindGitHub, NormalizedValue: "ThirdCase", ClaimKey: ClaimKeyFor(IdentityKindGitHub, "ThirdCase"),
		UserId: 7705, Status: identityClaimStatusClaimed,
		CreatedAt: common.GetTimestamp(), UpdatedAt: common.GetTimestamp(),
	}
	require.Error(t, db.Create(&duplicate).Error)

	// Running it again is a no-op.
	require.NoError(t, ensureUserIdentityClaimKey())
}

// Gap: the empty expectation.

// An empty expectation is not "no check". It means "the account must still hold no
// value of this kind", which is what makes two concurrent FIRST binds safe: the
// second one must not overwrite the first without proof. Every step here is
// lock-internal and deterministic — no reliance on goroutine scheduling.
func TestEmailExpectationDistinguishesUnboundFromNoCheck(t *testing.T) {
	db := setupIdentityClaimTestDB(t)
	user := seedIdentityUser(t, db, 7800, "")

	unbound := ""
	require.NoError(t, BindUserEmailExpectingCurrent(user.Id, "exp-first@example.com", &unbound),
		"a first bind with an explicit unbound expectation must succeed")

	// The window: another first bind read the account while it was unbound, and now
	// tries to write. Its expectation is still "unbound", but the account is not.
	err := BindUserEmailExpectingCurrent(user.Id, "exp-second@example.com", &unbound)
	require.ErrorIs(t, err, ErrIdentityReplaced,
		"a first bind whose expectation is no longer true must be refused, even though its target differs")

	var refreshed User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, "exp-first@example.com", refreshed.Email)

	// The refused attempt must have left neither a claim nor a reserved address.
	require.Nil(t, claimFor(t, db, IdentityKindEmail, "exp-second@example.com"))
	other := seedIdentityUser(t, db, 7801, "")
	require.NoError(t, BindUserEmail(other.Id, "exp-second@example.com"))

	// Re-verifying the address the account holds is still a no-op success.
	held := "exp-first@example.com"
	require.NoError(t, BindUserEmailExpectingCurrent(user.Id, held, &held))

	// A legitimate move keeps working while the expectation still matches...
	moved := "exp-moved@example.com"
	require.NoError(t, BindUserEmailExpectingCurrent(user.Id, moved, &held))

	// ...and the same-address re-verification is refused once the account has moved
	// away from it, instead of writing the old address back.
	require.ErrorIs(t, BindUserEmailExpectingCurrent(user.Id, held, &held), ErrIdentityReplaced,
		"a stale same-address re-verification must not write the old address back")
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, moved, refreshed.Email)

	// Control: a nil expectation really is "no check" — the behaviour the handler
	// used to have for a first bind, because the empty string meant both "expect
	// unbound" and "do not check". It still overwrites an address the account holds,
	// which is exactly why the handler must always pass a real expectation and why
	// nil is reserved for the internal writers that own their row.
	require.NoError(t, BindUserEmailExpectingCurrent(user.Id, "exp-nil-overwrite@example.com", nil))
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, "exp-nil-overwrite@example.com", refreshed.Email,
		"the control must show that a nil expectation performs no compare-and-set")

	// A nil expectation keeps the ordinary entry points' no-CAS contract.
	require.NoError(t, BindUserEmail(user.Id, "exp-nil@example.com"))
}
