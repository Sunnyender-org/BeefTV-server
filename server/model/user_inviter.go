package model

import (
	"errors"
	"sort"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Reassigning a user's inviter, with every row lock taken in one order.
//
// Two hazards are handled here, both of which the previous in-controller
// transaction had:
//
//  1. Lock order. The transaction used to lock the *target* row implicitly with
//     its UPDATE and only afterwards lock the old and the new inviter (in
//     ascending order). The pair being sorted was not the whole set, so the
//     target row could sit on either side of it. Two admins crossing each other
//     — one setting B's inviter to C while the other sets C's inviter to B —
//     would then hold their own target and wait for the other's: a genuine ABBA
//     deadlock. Each call is individually acyclic when the cycle pre-check runs,
//     so the pre-check does not prevent the interleaving. Every row this
//     transaction touches is therefore locked in ONE ascending order before the
//     first write.
//  2. Scope. The lock read used the default scope, so an old inviter that had
//     been soft-deleted made `First` return ErrRecordNotFound and the whole
//     reassignment failed — exactly the case an operator is trying to repair.
//     The lock and the counter write are Unscoped; the proposal of a
//     soft-deleted *new* inviter is still refused.
//
// The `inviteUser` fast path (`aff_count + 1`) takes a single row lock, so it
// cannot form a cycle with this ordered set; it either commits before the lock
// is granted or blocks until this transaction ends. `applyRegistrationInviteBonuses`
// holds no two locks at once either: IncreaseUserQuota and inviteUser each run in
// their own transaction, sequentially.
func ReassignUserInviter(targetID int, newInviterID int) error {
	if targetID <= 0 {
		return errors.New("id 为空！")
	}
	if newInviterID < 0 {
		return errors.New("邀请人 id 不合法")
	}
	if newInviterID == targetID {
		return errors.New("不能把用户设为自己的邀请人")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var target User
		if err := tx.Select("id", "inviter_id").Where("id = ?", targetID).First(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBindTargetMissing
			}
			return err
		}
		oldInviterID := target.InviterId

		// One lock set, one order, before any write.
		alive, err := lockUserRowsAscendingTx(tx, targetID, oldInviterID, newInviterID)
		if err != nil {
			return err
		}
		if newInviterID > 0 && !alive[newInviterID] {
			// Re-checked under the lock: the pre-check in the handler can be
			// invalidated by a concurrent delete.
			return errors.New("邀请人不存在")
		}

		if err := tx.Model(&User{}).Where("id = ?", targetID).
			Update("inviter_id", newInviterID).Error; err != nil {
			return err
		}

		if oldInviterID != newInviterID {
			// The affected rows are already locked, so the re-derivation cannot be
			// overtaken by the `aff_count + 1` fast path.
			for _, inviterID := range ascendingPositiveIDs(oldInviterID, newInviterID) {
				if err := recountInviteesTx(tx, inviterID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// lockUserRowsAscendingTx locks every given user row in ascending id order and
// reports, per id, whether the row exists and is not soft-deleted.
//
// A missing id is not an error: there is simply nothing to lock, and the caller
// decides whether the id had to exist.
func lockUserRowsAscendingTx(tx *gorm.DB, ids ...int) (map[int]bool, error) {
	alive := make(map[int]bool, len(ids))
	for _, id := range ascendingPositiveIDs(ids...) {
		var row User
		err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "deleted_at").First(&row, id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			alive[id] = false
			continue
		}
		if err != nil {
			return nil, err
		}
		alive[id] = !row.DeletedAt.Valid
	}
	return alive, nil
}

// recountInviteesTx re-derives aff_count from the invitee table.
//
// aff_count is a derived cache of COUNT(users WHERE inviter_id = id); the
// registration path bumps it with an atomic `aff_count + 1` fast path instead.
// Those two can interleave: a COUNT read here can miss an invitee whose row
// committed after it, and the absolute UPDATE would then overwrite the increment
// that invitee's registration had already applied. The caller must hold this
// row's lock for the duration, which ReassignUserInviter does.
//
// The count keeps the scope the display path uses (CountInviteesByInviterId
// counts live invitees), while the lock and the write are Unscoped so a
// soft-deleted inviter's derived counter can still be repaired. The affiliate
// rules, rates and payout targets are not touched.
func recountInviteesTx(tx *gorm.DB, inviterID int) error {
	if inviterID <= 0 {
		return nil
	}
	var count int64
	if err := tx.Model(&User{}).Where("inviter_id = ?", inviterID).Count(&count).Error; err != nil {
		return err
	}
	return tx.Unscoped().Model(&User{}).Where("id = ?", inviterID).
		Update("aff_count", count).Error
}

// ascendingPositiveIDs returns the distinct, positive ids in ascending order.
func ascendingPositiveIDs(ids ...int) []int {
	seen := make(map[int]struct{}, len(ids))
	ordered := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ordered = append(ordered, id)
	}
	sort.Ints(ordered)
	return ordered
}
