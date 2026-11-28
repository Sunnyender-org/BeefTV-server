package model

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Real-engine identity-schema checks.
//
// These exist because SQLite cannot show either of the two defects they cover:
//
//   - MySQL's default `varchar` collation is case-insensitive, so a unique key on
//     the *value* treated "AbC" and "abc" as one identity. Provider ids are opaque
//     and case-sensitive, so that both rejected two genuinely different provider
//     accounts and reported a case variant as already taken. The key is now a hex
//     digest, which is byte-exact on every engine.
//   - a claim insert that is not serialised per account let two concurrent binds of
//     ONE account to two different targets both release the same previous value,
//     orphaning the target the other bind did not keep.
//
// Same isolation contract as the rest of the phase-2 harness: opt-in, loopback
// only, marker in the database and user name.

// The unique index must exist and be unique on the byte-exact digest, on the real
// engine, with the real DDL.
func TestPhase2CRealEngineClaimKeyIndexIsRealAndByteExact(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	require.True(t, db.Migrator().HasTable(&UserIdentityClaim{}), "the claim table must exist")
	require.True(t, db.Migrator().HasColumn(&UserIdentityClaim{}, "ClaimKey"), "claim_key must exist")
	require.True(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "ux_user_identity_claim_key"),
		"the unique index on claim_key must be really created, not assumed")
	// The old collation-dependent unique index must be gone: on MySQL it would
	// keep folding case and reject two different provider ids.
	require.False(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "idx_user_identity_claims_kind_value"),
		"the collation-dependent (kind, normalized_value) unique index must not survive")

	// Two case-variant provider ids: distinct keys, both claimable.
	lower := 9601
	upper := 9602
	phase2SeedUser(t, db, lower, 0, 0)
	phase2SeedUser(t, db, upper, 0, 0)
	require.NoError(t, BindUserProviderIdentity(IdentityKindGitHub, lower, "Real-AbC"))
	require.NoError(t, BindUserProviderIdentity(IdentityKindGitHub, upper, "real-abc"),
		"engine=%s: two provider ids differing only in case must both be bindable", engine)

	var storedLower, storedUpper User
	require.NoError(t, db.First(&storedLower, lower).Error)
	require.NoError(t, db.First(&storedUpper, upper).Error)
	require.Equal(t, "Real-AbC", storedLower.GitHubId)
	require.Equal(t, "real-abc", storedUpper.GitHubId, "the stored provider id must keep its case")

	// Neither byte-exact id may be taken twice.
	third := 9603
	phase2SeedUser(t, db, third, 0, 0)
	require.ErrorIs(t, BindUserProviderIdentity(IdentityKindGitHub, third, "Real-AbC"), ErrIdentityAlreadyBound)
	require.ErrorIs(t, BindUserProviderIdentity(IdentityKindGitHub, third, "real-abc"), ErrIdentityAlreadyBound)

	// The database itself must reject a duplicate digest, whatever the collation.
	var existing UserIdentityClaim
	require.NoError(t, db.Where("claim_key = ?", ClaimKeyFor(IdentityKindGitHub, "Real-AbC")).First(&existing).Error)
	duplicate := UserIdentityClaim{
		Kind: IdentityKindGitHub, NormalizedValue: "Real-AbC", ClaimKey: existing.ClaimKey,
		UserId: third, Status: identityClaimStatusClaimed,
		CreatedAt: common.GetTimestamp(), UpdatedAt: common.GetTimestamp(),
	}
	require.Error(t, db.Create(&duplicate).Error, "the unique index must reject a duplicate claim key")

	// Email stays case-insensitive: a case variant of a held address is refused.
	fourth := 9604
	fifth := 9605
	phase2SeedUser(t, db, fourth, 0, 0)
	phase2SeedUser(t, db, fifth, 0, 0)
	require.NoError(t, BindUserEmail(fourth, "Real-Mixed@example.com"))
	require.ErrorIs(t, BindUserEmail(fifth, "real-mixed@example.com"), ErrEmailAlreadyBound,
		"engine=%s: an email case variant must stay a conflict", engine)

	// The occupancy query agrees: a case variant is not "taken" for a provider.
	require.False(t, IsGitHubIdAlreadyTaken("REAL-abc"), "a provider case variant must not read as taken")
	require.True(t, IsGitHubIdAlreadyTaken("real-abc"))
}

// The backfill must classify case-variant provider ids as two distinct
// single-owner values, never as one conflict.
func TestPhase2CRealEngineBackfillKeepsCaseVariantProvidersSeparate(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const first, second = 9611, 9612
	phase2SeedUser(t, db, first, 0, 0)
	phase2SeedUser(t, db, second, 0, 0)
	require.NoError(t, db.Model(&User{}).Where("id = ?", first).Update("github_id", "BackFill-AbC").Error)
	require.NoError(t, db.Model(&User{}).Where("id = ?", second).Update("github_id", "backfill-abc").Error)

	require.NoError(t, RunUserIdentityClaimBackfill())

	for userID, value := range map[int]string{first: "BackFill-AbC", second: "backfill-abc"} {
		var claim UserIdentityClaim
		require.NoError(t, db.Where("claim_key = ?", ClaimKeyFor(IdentityKindGitHub, value)).First(&claim).Error,
			"engine=%s: each case variant must have its own claim row", engine)
		require.Equal(t, identityClaimStatusClaimed, claim.Status,
			"a case variant is a different identity, not a conflict")
		require.Equal(t, userID, claim.UserId)
	}
}

// Two processes binding two DIFFERENT targets for the SAME account.
//
// Without the per-account lock both read the same previous value and each release
// it, so the target one of them does not keep stays claimed by an account that no
// longer carries it — unclaimable by anyone afterwards. The invariants below are
// exactly that property, plus no deadlock and no orphan.
func TestPhase2CMultiProcessSameAccountTwoTargets(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const userID = 9621
	const original = "same-account-original@example.com"
	const targetA = "same-account-a@example.com"
	const targetB = "same-account-b@example.com"
	phase2SeedUser(t, db, userID, 0, 0)
	require.NoError(t, BindUserEmail(userID, original))

	results := runPhase2Workers(t, "bind", []map[string]string{
		{"PHASE2_WORKER_USER_ID": fmt.Sprint(userID), "PHASE2_WORKER_ADDRESS": targetA},
		{"PHASE2_WORKER_USER_ID": fmt.Sprint(userID), "PHASE2_WORKER_ADDRESS": targetB},
	})
	for i, result := range results {
		require.True(t, result.OK, "worker %d must not fail (a failure here is a deadlock or a lost row): %+v", i, result)
	}

	var user User
	require.NoError(t, db.First(&user, userID).Error)
	require.Contains(t, []string{targetA, targetB}, user.Email, "the account must end on one of the two targets")

	// Exactly one claim is owned by this account, and it is the value the account
	// actually holds. Anything else is an orphan.
	var owned []UserIdentityClaim
	require.NoError(t, db.Where("user_id = ? AND kind = ? AND status = ?", userID, IdentityKindEmail, identityClaimStatusClaimed).
		Find(&owned).Error)
	require.Len(t, owned, 1, "engine=%s: the account must own exactly one claim; owned=%+v email=%s", engine, owned, user.Email)
	require.Equal(t, ClaimKeyFor(IdentityKindEmail, user.Email), owned[0].ClaimKey,
		"the surviving claim must be the address the account actually holds")

	// The address it did not keep must be free for somebody else.
	notKept := targetA
	if strings.EqualFold(user.Email, targetA) {
		notKept = targetB
	}
	other := 9622
	phase2SeedUser(t, db, other, 0, 0)
	require.NoError(t, BindUserEmail(other, notKept),
		"the target that was not kept must not stay reserved by an account that does not hold it")

	// The original address was released as well.
	third := 9623
	phase2SeedUser(t, db, third, 0, 0)
	require.NoError(t, BindUserEmail(third, original))
}

// In-process variant of the same property, with several rounds so a lost update
// has more than one chance to show up.
func TestPhase2CRealEngineSameAccountConcurrentRebindKeepsOneClaim(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const userID = 9631
	phase2SeedUser(t, db, userID, 0, 0)
	require.NoError(t, BindUserEmail(userID, "round-base@example.com"))

	for round := 0; round < 6; round++ {
		addresses := []string{
			fmt.Sprintf("round-%d-a@example.com", round),
			fmt.Sprintf("round-%d-b@example.com", round),
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make([]error, len(addresses))
		for i := range addresses {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				<-start
				errs[index] = BindUserEmail(userID, addresses[index])
			}(i)
		}
		close(start)
		wg.Wait()

		for i, err := range errs {
			require.NoError(t, err, "round %d bind %d must succeed: %v", round, i, errs)
		}

		var user User
		require.NoError(t, db.First(&user, userID).Error)
		var owned []UserIdentityClaim
		require.NoError(t, db.Where("user_id = ? AND kind = ? AND status = ?", userID, IdentityKindEmail, identityClaimStatusClaimed).
			Find(&owned).Error)
		require.Len(t, owned, 1, "round %d: exactly one claim may survive; email=%s owned=%+v", round, user.Email, owned)
		require.Equal(t, ClaimKeyFor(IdentityKindEmail, user.Email), owned[0].ClaimKey,
			"round %d: the surviving claim must match the address the account holds", round)
	}
}

// MySQL can be configured to report MATCHED rows instead of CHANGED rows
// (`clientFoundRows=true`). Under that flag the `ON DUPLICATE KEY UPDATE id=id`
// form that GORM emits for `OnConflict{DoNothing: true}` reports 1 for a row that
// already existed and was not modified — so any code that reads RowsAffected as
// "I inserted it" hands the identity to whoever asked second.
//
// This test proves the hazard on the real engine with that exact client flag, and
// then proves that ClaimIdentityTx is unaffected because it decides ownership by
// reading the row.
func TestPhase2CRealEngineClaimSurvivesClientFoundRows(t *testing.T) {
	if engine := strings.ToLower(strings.TrimSpace(os.Getenv(phase2EngineEnv))); engine != "mysql" {
		t.Skip("clientFoundRows is a MySQL client flag; this counterexample is MySQL-only")
	}
	db, _ := phase2OpenEngine(t)

	const holder, second = 9701, 9702
	phase2SeedUser(t, db, holder, 0, 0)
	phase2SeedUser(t, db, second, 0, 0)

	require.NoError(t, BindUserProviderIdentity(IdentityKindGitHub, holder, "ClientFoundRows-Probe"))

	// A second connection to the same database, with the flag the hazard needs.
	dsn := strings.TrimSpace(os.Getenv(phase2DSNMySQL))
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	flagged, err := gorm.Open(mysql.Open(dsn+separator+"clientFoundRows=true"), &gorm.Config{})
	require.NoError(t, err)
	flaggedSQL, err := flagged.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = flaggedSQL.Close() })

	// Hazard: the raw DoNothing insert reports 1 even though nothing changed.
	existingKey := ClaimKeyFor(IdentityKindGitHub, "ClientFoundRows-Probe")
	raw := UserIdentityClaim{
		Kind: IdentityKindGitHub, NormalizedValue: "ClientFoundRows-Probe", ClaimKey: existingKey,
		UserId: second, Status: identityClaimStatusClaimed,
		CreatedAt: common.GetTimestamp(), UpdatedAt: common.GetTimestamp(),
	}
	result := flagged.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "claim_key"}},
		DoNothing: true,
	}).Create(&raw)
	require.NoError(t, result.Error)
	require.EqualValues(t, 1, result.RowsAffected,
		"the control must show that clientFoundRows makes an unchanged duplicate report 1; without this the fix below proves nothing")

	// Fix: ClaimIdentityTx must still refuse, because it reads the row.
	ctx := flagged.Begin()
	require.NoError(t, ctx.Error)
	err = ClaimIdentityTx(ctx, IdentityKindGitHub, "ClientFoundRows-Probe", second)
	require.ErrorIs(t, err, ErrIdentityTaken,
		"ownership must come from the stored row, never from RowsAffected")
	require.NoError(t, ctx.Rollback().Error)

	// And the stored owner is untouched.
	var stored UserIdentityClaim
	require.NoError(t, db.Where("claim_key = ?", existingKey).First(&stored).Error)
	require.Equal(t, holder, stored.UserId)
	require.Equal(t, identityClaimStatusClaimed, stored.Status)
}

// The claim table's real index set, and why the value column cannot carry an index
// on this repository's supported MySQL floor.
//
// MySQL 5.7 with COMPACT row format allows a 767-byte index key. utf8mb4 spends 4
// bytes per character, so (varchar(32), varchar(255)) needs 1148 bytes and cannot be
// indexed there, while the varchar(64) digest needs 256 and fits. The test proves
// both directions on the real engine instead of asserting the arithmetic.
func TestPhase2CRealEngineClaimIndexesFitTheSupportedFloor(t *testing.T) {
	db, engine := phase2OpenEngine(t)

	if strings.ToLower(strings.TrimSpace(os.Getenv(phase2EngineEnv))) == "mysql" {
		require.NoError(t, db.Exec("DROP TABLE IF EXISTS phase2_index_probe_wide").Error)
		wide := db.Exec(`CREATE TABLE phase2_index_probe_wide (
			kind varchar(32) NOT NULL,
			normalized_value varchar(255) NOT NULL,
			UNIQUE KEY ux_wide (kind, normalized_value)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 ROW_FORMAT=COMPACT`).Error
		require.Error(t, wide,
			"the control must show that a (varchar(32), varchar(255)) key does not fit MySQL 5.7's COMPACT 767-byte limit")
		t.Logf("engine=%s the wide value index is rejected by the engine: %v", engine, wide)

		require.NoError(t, db.Exec("DROP TABLE IF EXISTS phase2_index_probe_digest").Error)
		require.NoError(t, db.Exec(`CREATE TABLE phase2_index_probe_digest (
			claim_key varchar(64) NOT NULL,
			UNIQUE KEY ux_digest (claim_key)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 ROW_FORMAT=COMPACT`).Error,
			"the digest key must fit the same limit")
		require.NoError(t, db.Exec("DROP TABLE IF EXISTS phase2_index_probe_wide").Error)
		require.NoError(t, db.Exec("DROP TABLE IF EXISTS phase2_index_probe_digest").Error)

		// The real table carries the digest key and none of the wide-value indexes.
		require.True(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "ux_user_identity_claim_key"))
		require.False(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "idx_user_identity_claim_lookup"),
			"engine=%s: the oversize (kind, value) lookup index must not exist", engine)
		require.False(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "idx_user_identity_claims_kind_value"))

		type indexRow struct {
			KeyName    string `gorm:"column:Key_name"`
			ColumnName string `gorm:"column:Column_name"`
			SubPart    int64  `gorm:"column:Sub_part"`
			NonUnique  int64  `gorm:"column:Non_unique"`
		}
		var indexes []indexRow
		require.NoError(t, db.Raw("SHOW INDEX FROM user_identity_claims").Scan(&indexes).Error)
		foundUniqueKey := false
		for _, index := range indexes {
			if index.KeyName == "ux_user_identity_claim_key" {
				foundUniqueKey = true
				require.Equal(t, "claim_key", index.ColumnName)
				require.Zero(t, index.NonUnique, "the claim key index must be unique")
			}
		}
		require.True(t, foundUniqueKey, "the digest index must be present in the real schema")
		t.Logf("engine=%s claim indexes: %+v", engine, indexes)
		return
	}

	// PostgreSQL and SQLite: the same two facts, without the 767-byte rule.
	require.True(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "ux_user_identity_claim_key"))
	require.False(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "idx_user_identity_claim_lookup"))
	require.False(t, db.Migrator().HasIndex(&UserIdentityClaim{}, "idx_user_identity_claims_kind_value"))
}

// The same property under real overlap: with an explicit unbound expectation on
// both sides, exactly one FIRST bind may win whatever the interleaving, because the
// loser's expectation can no longer be true once the winner holds the account lock.
// The overlap case belongs on a real engine: SQLite serialises writers on the whole
// database and reports "database is deadlocked" rather than letting the account lock
// do its job.
func TestPhase2CRealEngineFirstBindExpectationAdmitsExactlyOneWinner(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)
	const userID = 9810
	phase2SeedUser(t, db, userID, 0, 0)

	const addresses = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, addresses)
	unbound := ""
	for i := 0; i < addresses; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			expectation := unbound
			errs[index] = BindUserEmailExpectingCurrent(userID, fmt.Sprintf("first-winner-%d@example.com", index), &expectation)
		}(i)
	}
	close(start)
	wg.Wait()

	succeeded := 0
	for i, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrIdentityReplaced):
		default:
			require.NoError(t, err, "goroutine %d failed for an unexpected reason", i)
		}
	}
	require.Equal(t, 1, succeeded, "exactly one first bind may win; errs=%v", errs)

	var owned []UserIdentityClaim
	require.NoError(t, db.Where("user_id = ? AND kind = ? AND status = ?", userID, IdentityKindEmail, identityClaimStatusClaimed).
		Find(&owned).Error)
	require.Len(t, owned, 1, "the losers must not leave claims behind")

	var refreshed User
	require.NoError(t, db.First(&refreshed, userID).Error)
	require.Equal(t, ClaimKeyFor(IdentityKindEmail, refreshed.Email), owned[0].ClaimKey)
}

// A case-only rebind of one account's provider id must release ONLY the old claim.
//
// The release used to be a DELETE predicated on (kind, normalized_value, user_id).
// On MySQL the value column is compared case-insensitively, so for a rebind
// "CaseOnly-ABC" -> "caseonly-abc" of the SAME account that predicate matched both
// the old row and the row just claimed for the new value: the new claim was deleted
// with it, freeing an identity the account still holds. The control below shows the
// collation really does fold the two values on this engine; the assertions show the
// fixed release keeps exactly one claim.
func TestPhase2CRealEngineCaseOnlyRebindReleasesOnlyTheOldClaim(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const userID, otherID = 9820, 9821
	phase2SeedUser(t, db, userID, 0, 0)
	phase2SeedUser(t, db, otherID, 0, 0)

	require.NoError(t, BindUserProviderIdentity(IdentityKindGitHub, userID, "CaseOnly-ABC"))
	// The case-only rebind goes through the real path (claim the new digest, release
	// the superseded one).
	require.NoError(t, BindUserProviderIdentity(IdentityKindGitHub, userID, "caseonly-abc"),
		"a provider id that differs only in case is a different identity and must be bindable by the same account")

	var refreshed User
	require.NoError(t, db.First(&refreshed, userID).Error)
	require.Equal(t, "caseonly-abc", refreshed.GitHubId, "the stored value must be the new one, byte for byte")

	newClaim := claimByKey(t, db, IdentityKindGitHub, "caseonly-abc")
	require.NotNil(t, newClaim, "the new claim must survive the release of the old one")
	require.Equal(t, userID, newClaim.UserId)
	require.Equal(t, identityClaimStatusClaimed, newClaim.Status)
	require.Nil(t, claimByKey(t, db, IdentityKindGitHub, "CaseOnly-ABC"),
		"the superseded value must be released")

	// Control: on this engine the OLD release predicate would have matched the new row
	// too, which is what made the bug destructive.
	var foldedRows int64
	require.NoError(t, db.Model(&UserIdentityClaim{}).
		Where("kind = ? AND normalized_value = ? AND user_id = ?", IdentityKindGitHub, "CaseOnly-ABC", userID).
		Count(&foldedRows).Error)
	if strings.EqualFold(engine, "mysql") {
		require.EqualValues(t, 1, foldedRows,
			"the control must show the case-insensitive predicate matching the NEW value's row; without it the fix above proves nothing")
	} else {
		require.EqualValues(t, 0, foldedRows,
			"a byte-exact engine must not fold the two values, so the old predicate could not have matched the new row there")
	}

	// The identity the account still holds cannot be taken by anybody else...
	require.ErrorIs(t, BindUserProviderIdentity(IdentityKindGitHub, otherID, "caseonly-abc"), ErrIdentityAlreadyBound)
	// ...while the superseded one was really released, so another account can take it.
	require.NoError(t, BindUserProviderIdentity(IdentityKindGitHub, otherID, "CaseOnly-ABC"))
}

// claimByKey reads a claim the way production does, by its byte-exact digest.
func claimByKey(t *testing.T, db *gorm.DB, kind string, value string) *UserIdentityClaim {
	t.Helper()
	var claim UserIdentityClaim
	err := db.Where("claim_key = ?", ClaimKeyFor(kind, value)).First(&claim).Error
	if err != nil {
		return nil
	}
	return &claim
}
