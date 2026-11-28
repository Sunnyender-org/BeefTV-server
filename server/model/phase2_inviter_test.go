package model

import (
	"fmt"
	"sync"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/require"
)

// Phase 2C: inviter reassignment on a real engine.
//
// The admin path had two defects that only a real engine can show:
//
//   - it locked the target row with its UPDATE and only then locked the old and
//     new inviter rows, so the sorted pair did not cover the set and two crossing
//     reassignments could deadlock (each held its own target and waited for the
//     other's);
//   - the lock read used the default scope, so a soft-deleted old inviter turned
//     into ErrRecordNotFound and the operator could not repair the dangling
//     reference at all.
//
// SQLite cannot show either: it serialises writers and drops SELECT ... FOR
// UPDATE. These run only against the opt-in isolated instance.

// Two admins crossing each other. Each call is individually acyclic when the
// handler's cycle pre-check runs (neither target has an inviter yet), so the
// pre-check does not prevent this interleaving — only a single ordered lock set
// does.
func TestPhase2CRealEngineInviterReassignDoesNotDeadlock(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const left, right = 9301, 9302
	phase2SeedUser(t, db, left, 0, 0)
	phase2SeedUser(t, db, right, 0, 0)

	const rounds = 12
	for round := 0; round < rounds; round++ {
		// Reset to "no inviter" between rounds.
		require.NoError(t, db.Model(&User{}).Where("id IN ?", []int{left, right}).
			Update("inviter_id", 0).Error)

		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make([]error, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			errs[0] = ReassignUserInviter(left, right)
		}()
		go func() {
			defer wg.Done()
			<-start
			errs[1] = ReassignUserInviter(right, left)
		}()
		close(start)
		wg.Wait()

		for i, err := range errs {
			require.NoError(t, err,
				"round %d call %d must not fail: a deadlock here means the lock set is not ordered as a whole; errs=%v", round, i, errs)
		}
	}

	// Whatever interleaving won, both counters must still equal the derived value.
	for _, inviterID := range []int{left, right} {
		var stored User
		require.NoError(t, db.First(&stored, inviterID).Error)
		derived, err := CountInviteesByInviterId(inviterID)
		require.NoError(t, err)
		require.EqualValues(t, derived, stored.AffCount,
			"aff_count for %d must match the derived count", inviterID)
	}
}

// A soft-deleted old inviter is the case an operator is repairing: the
// reassignment must succeed instead of failing with "record not found".
func TestPhase2CRealEngineInviterReassignWithSoftDeletedOldInviter(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const targetID, oldInviterID, newInviterID = 9311, 9312, 9313
	phase2SeedUser(t, db, targetID, 0, 0)
	phase2SeedUser(t, db, oldInviterID, 0, 0)
	phase2SeedUser(t, db, newInviterID, 0, 0)

	require.NoError(t, db.Model(&User{}).Where("id = ?", targetID).
		Update("inviter_id", oldInviterID).Error)

	var oldInviter User
	require.NoError(t, db.First(&oldInviter, oldInviterID).Error)
	require.NoError(t, oldInviter.Delete())

	require.NoError(t, ReassignUserInviter(targetID, newInviterID),
		"a soft-deleted old inviter must not block the repair")

	var refreshed User
	require.NoError(t, db.First(&refreshed, targetID).Error)
	require.Equal(t, newInviterID, refreshed.InviterId)
}

// A soft-deleted account cannot become a new inviter, and a refused
// reassignment must leave the target untouched.
func TestPhase2CRealEngineInviterReassignRejectsDeletedNewInviter(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const targetID, currentInviter, deletedCandidate = 9321, 9322, 9323
	phase2SeedUser(t, db, targetID, 0, 0)
	phase2SeedUser(t, db, currentInviter, 0, 0)
	phase2SeedUser(t, db, deletedCandidate, 0, 0)
	require.NoError(t, db.Model(&User{}).Where("id = ?", targetID).
		Update("inviter_id", currentInviter).Error)

	var candidate User
	require.NoError(t, db.First(&candidate, deletedCandidate).Error)
	require.NoError(t, candidate.Delete())

	err := ReassignUserInviter(targetID, deletedCandidate)
	require.Error(t, err, "a soft-deleted account must not be accepted as a new inviter")

	var refreshed User
	require.NoError(t, db.First(&refreshed, targetID).Error)
	require.Equal(t, currentInviter, refreshed.InviterId, "a refused reassignment must change nothing")

	// A missing id is refused the same way.
	require.Error(t, ReassignUserInviter(targetID, 999999))
}

// Both affected counters must be re-derived to the truth after a reassignment.
//
// (The "no lost increment" property under real concurrency is covered by
// TestPhase2CMultiProcessRebateCountersNoLostUpdates and by
// TestPhase2CRealEngineInviteCountersAtomic; this pins the re-derivation itself,
// including for an inviter that has been soft-deleted.)
func TestPhase2CRealEngineInviterReassignRefreshesBothCounters(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const inviterA, inviterB, targetID = 9351, 9352, 9353
	phase2SeedUser(t, db, inviterA, 0, 0)
	phase2SeedUser(t, db, inviterB, 0, 0)
	phase2SeedUser(t, db, targetID, 0, 0)
	// Real invitees, so the derived count is not zero.
	for i := 0; i < 3; i++ {
		phase2SeedUser(t, db, 9360+i, 0, 0)
		require.NoError(t, db.Model(&User{}).Where("id = ?", 9360+i).
			Update("inviter_id", inviterA).Error)
	}
	require.NoError(t, db.Model(&User{}).Where("id = ?", targetID).
		Update("inviter_id", inviterB).Error)

	assertCountersMatchDerived := func(stage string) {
		t.Helper()
		for _, inviterID := range []int{inviterA, inviterB} {
			var stored User
			require.NoError(t, db.First(&stored, inviterID).Error)
			derived, err := CountInviteesByInviterId(inviterID)
			require.NoError(t, err)
			require.EqualValues(t, derived, stored.AffCount, "%s: aff_count for %d", stage, inviterID)
		}
	}

	require.NoError(t, ReassignUserInviter(targetID, inviterA))
	assertCountersMatchDerived("after moving the target to the other inviter")

	var moved User
	require.NoError(t, db.First(&moved, targetID).Error)
	require.Equal(t, inviterA, moved.InviterId)

	require.NoError(t, ReassignUserInviter(targetID, 0))
	assertCountersMatchDerived("after clearing the inviter")

	// With the old inviter soft-deleted, the re-derivation must still reach its
	// row instead of failing with "record not found".
	require.NoError(t, ReassignUserInviter(targetID, inviterB))
	var softDeleted User
	require.NoError(t, db.First(&softDeleted, inviterB).Error)
	require.NoError(t, softDeleted.Delete())
	require.NoError(t, ReassignUserInviter(targetID, inviterA))

	var oldInviterRow User
	require.NoError(t, db.Unscoped().First(&oldInviterRow, inviterB).Error)
	require.Equal(t, 0, oldInviterRow.AffCount,
		"the soft-deleted inviter's derived counter must have been recomputed")
}

// A refused reassignment must not touch either counter.
func TestPhase2CRealEngineInviterReassignRefusalLeavesCountersAlone(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	const inviterID, targetID = 9371, 9372
	phase2SeedUser(t, db, inviterID, 0, 0)
	phase2SeedUser(t, db, targetID, 0, 0)
	require.NoError(t, db.Model(&User{}).Where("id = ?", targetID).
		Update("inviter_id", inviterID).Error)
	require.NoError(t, db.Model(&User{}).Where("id = ?", inviterID).
		Update("aff_count", 7).Error)

	require.Error(t, ReassignUserInviter(targetID, 999999), "a missing inviter must be refused")

	var stored User
	require.NoError(t, db.First(&stored, inviterID).Error)
	require.Equal(t, 7, stored.AffCount, "a refused reassignment must not recompute anything")

	var target User
	require.NoError(t, db.First(&target, targetID).Error)
	require.Equal(t, inviterID, target.InviterId)
}

// The re-derivation window that a row lock alone could not close.
//
// This is the negative control for the test below. It reproduces the PREVIOUS
// ordering exactly — the invitee row commits first, the `+1` is applied after it,
// and a re-derivation lands in between. The recount counts an invitee whose
// increment has not been applied yet (the lock serialises parent-row updates but
// does not bind the child rows the COUNT saw), and the later `+1` then
// double-counts it. The control must be able to produce the over-count, otherwise
// the atomic assertion below proves nothing.
func TestPhase2CRealEngineRegistrationRewardOvercountNegativeControl(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	previousInviter := common.QuotaForInviter
	common.QuotaForInviter = 100
	t.Cleanup(func() { common.QuotaForInviter = previousInviter })

	const inviterID = 9451
	phase2SeedUser(t, db, inviterID, 0, 0)

	// One invitee, counted consistently by both mechanisms.
	phase2SeedUser(t, db, 9453, 0, 0)
	require.NoError(t, db.Model(&User{}).Where("id = ?", 9453).Update("inviter_id", inviterID).Error)
	require.NoError(t, inviteUser(inviterID))

	// The old ordering: the row commits first...
	phase2SeedUser(t, db, 9454, 0, 0)
	require.NoError(t, db.Model(&User{}).Where("id = ?", 9454).Update("inviter_id", inviterID).Error)

	// ...a re-derivation lands — the same lock + COUNT + absolute write the admin
	// reassignment performs, invoked directly so the control isolates the ordering
	// instead of also changing who is an invitee...
	require.NoError(t, phase2RecountInvitees(t, db, inviterID))

	// ...and only now does the pending increment apply.
	require.NoError(t, inviteUser(inviterID))

	var stored User
	require.NoError(t, db.First(&stored, inviterID).Error)
	derived, err := CountInviteesByInviterId(inviterID)
	require.NoError(t, err)

	require.EqualValues(t, 2, derived)
	require.EqualValues(t, 3, stored.AffCount,
		"the control must produce the over-count: an increment applied after a recount that had already counted its row")
}

// phase2AssertAffCountConsistentUnderLock reads the inviter's counter and the
// derived count while HOLDING the inviter row lock, so the comparison is a single
// frozen snapshot.
//
// Holding the lock is what makes this sound: a registering transaction applies its
// `+1` to that same row, so it cannot commit while the lock is held. Every
// committed invitee therefore already had its increment applied — but only if the
// increment really is part of the invitee row's transaction. With the previous
// after-commit increment a row could be committed and visible while its `+1` was
// still waiting for the lock, and this check would see the mismatch.
func phase2AssertAffCountConsistentUnderLock(t *testing.T, db *gorm.DB, inviterID int) {
	t.Helper()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var locked User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "aff_count", "aff_quota").First(&locked, inviterID).Error; err != nil {
			return err
		}
		var derived int64
		if err := tx.Model(&User{}).Where("inviter_id = ?", inviterID).Count(&derived).Error; err != nil {
			return err
		}
		require.EqualValues(t, derived, locked.AffCount,
			"under the inviter's row lock the counter must equal the invitee count: a committed invitee without its increment is the double-count window")
		return nil
	}))
}

// phase2RecountInvitees runs the re-derivation exactly as the admin reassignment
// does: lock the inviter row, count the invitees, write the absolute value, all in
// one transaction. It is invoked directly so the atomicity test can race a recount
// without also changing the invitee set.
func phase2RecountInvitees(t *testing.T, db *gorm.DB, inviterID int) error {
	t.Helper()
	return db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockUserRowsAscendingTx(tx, inviterID); err != nil {
			return err
		}
		return recountInviteesTx(tx, inviterID)
	})
}

// The real registration path must not be able to produce that over-count: the
// invitee row and its increment commit together, so a concurrent re-derivation
// can never see one without the other.
//
// No final recount is performed — the invariant has to hold from the increments
// themselves, which is exactly what the after-commit ordering violated.
func TestPhase2CRealEngineRegistrationRewardIsAtomicWithTheInviteeRow(t *testing.T) {
	db, engine := phase2OpenEngine(t)
	t.Logf("engine=%s", engine)

	previousInviter, previousInvitee, previousNew := common.QuotaForInviter, common.QuotaForInvitee, common.QuotaForNewUser
	previousBatch := common.BatchUpdateEnabled
	common.QuotaForInviter = 100
	common.QuotaForInvitee = 0
	common.QuotaForNewUser = 0
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		common.QuotaForInviter, common.QuotaForInvitee, common.QuotaForNewUser = previousInviter, previousInvitee, previousNew
		common.BatchUpdateEnabled = previousBatch
	})

	const inviterID = 9461
	phase2SeedUser(t, db, inviterID, 0, 0)

	const registrations = 10
	stop := make(chan struct{})
	recountsDone := make(chan struct{})
	go func() {
		defer close(recountsDone)
		for {
			select {
			case <-stop:
				return
			default:
				_ = phase2RecountInvitees(t, db, inviterID)
				phase2AssertAffCountConsistentUnderLock(t, db, inviterID)
			}
		}
	}()

	var wg sync.WaitGroup
	errs := make([]error, registrations)
	for i := 0; i < registrations; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			user := &User{
				Username: fmt.Sprintf("phase2-atomic-reg-%d", index),
				Email:    fmt.Sprintf("phase2-atomic-reg-%d@example.com", index),
				Role:     common.RoleCommonUser,
				Status:   common.UserStatusEnabled,
			}
			errs[index] = user.Insert(inviterID)
		}(i)
	}
	wg.Wait()
	close(stop)
	<-recountsDone

	for i, err := range errs {
		require.NoError(t, err, "registration %d must succeed", i)
	}

	var stored User
	require.NoError(t, db.First(&stored, inviterID).Error)
	derived, err := CountInviteesByInviterId(inviterID)
	require.NoError(t, err)
	require.EqualValues(t, registrations, derived, "every registration must have created an invitee row")
	require.EqualValues(t, derived, stored.AffCount,
		"aff_count must equal the derived count without a final recount: no over-count and no lost increment")
	require.EqualValues(t, derived*100, stored.AffQuota, "the reward must be paid exactly once per invitee")
	require.EqualValues(t, derived*100, stored.AffHistoryQuota)
}
