package model

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Backfill of `user_identity_claims` from the existing `users` table.
//
// Properties this must keep, all of which are load-bearing:
//
//   - additive: it only INSERTS/updates rows in the new table. No user row is
//     read back into, so the 5 legacy duplicate groups are never merged,
//     unbound, or assigned an owner.
//   - bounded: the scan pages `users` by `id > last_id` with a fixed LIMIT, so
//     the statement time does not depend on the table size and no long lock is
//     taken. A failed run therefore cannot leave a partially-classified value.
//   - idempotent and INSERT-ONLY on the automatic path: it never updates a claim
//     row, so it can never revoke or downgrade a reservation a live writer just
//     created. A re-run is a no-op once CompletedAt is set, and a restart simply
//     rescans from the beginning — the pass holds its grouping in memory, so it
//     does not pretend to resume mid-scan (the stored LastUserId is diagnostic
//     only, never read back as a resume point).
//   - convergent through an EXPLICIT step: a value that a later pass finds held
//     by more than one account is upgraded to `conflicted` by
//     ReconcileUserIdentityClaims, which is run deliberately (after the previous
//     build's slots are drained) rather than automatically on every boot.
//   - fail-closed but non-blocking: the write paths ALWAYS keep the legacy
//     pre-filter (see SetUserIdentityColumnTx), so an interrupted — or never run —
//     backfill cannot lock accounts out, and the gate can never be the thing that
//     makes a mixed-version window unsafe.
const (
	identityBackfillBatchSize = 500
	// identityBackfillMaxDistinctValues bounds the grouping so a pathologically
	// large table aborts this run (leaving enforcement off) instead of
	// exhausting memory.
	identityBackfillMaxDistinctValues = 500000
)

type identityBackfillGroup struct {
	// UserID is the single owner seen so far. Count > 1 means the value is held
	// by more than one account and must be reserved as `conflicted`.
	UserID int
	Count  int
}

// identityBackfillIdentityColumns is the projection the scan needs.
var identityBackfillIdentityColumns = []string{
	"id", "email", "wechat_id", "github_id", "discord_id",
	"oidc_id", "google_id", "telegram_id", "linux_do_id",
}

// RunUserIdentityClaimBackfill creates the claim tables (if needed) and reserves
// every identity value the legacy data already holds.
//
// It is safe to call on every boot and on an empty database.
func RunUserIdentityClaimBackfill() error {
	return runUserIdentityClaimBackfill(func(format string, args ...any) {
		common.SysLog(fmt.Sprintf(format, args...))
	})
}

func runUserIdentityClaimBackfill(logf func(string, ...any)) error {
	if DB == nil {
		return errors.New("identity backfill: database is not initialised")
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if err := DB.AutoMigrate(&UserIdentityClaim{}, &UserIdentityBackfillState{}); err != nil {
		return fmt.Errorf("identity backfill: migrate: %w", err)
	}
	if err := ensureUserIdentityClaimKey(); err != nil {
		return fmt.Errorf("identity backfill: claim key: %w", err)
	}
	if identityBackfillCompleted(DB) {
		return nil
	}

	now := common.GetTimestamp()
	if err := ensureIdentityBackfillStateRow(now); err != nil {
		return err
	}

	groups, unreservable, lastID, err := identityClaimGroups(func(id int) error {
		// Progress marker for operators only. It is deliberately NOT a resume
		// point: the grouping lives in memory, so resuming mid-scan would classify
		// the remaining rows against an incomplete picture of the earlier ones.
		// A restart rescans from zero, which is safe because the write phase is
		// insert-only and idempotent.
		return DB.Model(&UserIdentityBackfillState{}).Where("id = ?", identityBackfillStateId).
			Update("last_user_id", id).Error
	})
	if err != nil {
		return err
	}

	claimed, conflicted, skipped := 0, 0, 0
	for key, group := range groups {
		kind, normalized, ok := strings.Cut(key, "\x00")
		if !ok {
			continue
		}
		owner := group.UserID
		status := identityClaimStatusClaimed
		if group.Count > 1 {
			owner = identityClaimNoOwner
			status = identityClaimStatusConflicted
		}
		inserted, err := insertIdentityClaimRow(DB, kind, normalized, owner, status, common.GetTimestamp())
		if err != nil {
			return fmt.Errorf("identity backfill: reserve %s: %w", kind, err)
		}
		if !inserted {
			// Somebody already reserved this value — most likely a live bind that
			// happened after this scan read the row. The automatic pass does not
			// touch it: revoking or downgrading a claim a live writer just created
			// would hand a legitimate account's identity to nobody. Converging a
			// value whose holder set changed is ReconcileUserIdentityClaims' job,
			// run explicitly once the previous build's slots are gone.
			skipped++
			continue
		}
		if status == identityClaimStatusConflicted {
			conflicted++
		} else {
			claimed++
		}
	}

	// Completion is the activation gate: only now may the claim table be treated
	// as the authority for "this value is free".
	if err := DB.Model(&UserIdentityBackfillState{}).Where("id = ?", identityBackfillStateId).
		Updates(map[string]interface{}{
			"completed_at":   common.GetTimestamp(),
			"last_user_id":   lastID,
			"claimed_count":  claimed,
			"conflict_count": conflicted,
			"schema_version": identityBackfillSchemaVersion,
		}).Error; err != nil {
		return fmt.Errorf("identity backfill: completion: %w", err)
	}
	logf("identity claim backfill complete: distinct=%d claimed=%d conflicted=%d already_reserved=%d unreservable=%d last_user_id=%d",
		len(groups), claimed, conflicted, skipped, unreservable, lastID)
	return nil
}

// identityValuesOfUser returns the identity value of every backed-up kind for one
// row. Kept in one place so a new identity column cannot be added to the write
// paths without also being reserved here.
func identityValuesOfUser(user *User) map[string]string {
	if user == nil {
		return nil
	}
	return map[string]string{
		IdentityKindEmail:    user.Email,
		IdentityKindWeChat:   user.WeChatId,
		IdentityKindGitHub:   user.GitHubId,
		IdentityKindDiscord:  user.DiscordId,
		IdentityKindOIDC:     user.OidcId,
		IdentityKindGoogle:   user.GoogleId,
		IdentityKindTelegram: user.TelegramId,
		IdentityKindLinuxDO:  user.LinuxDOId,
	}
}

func ensureIdentityBackfillStateRow(now int64) error {
	state := UserIdentityBackfillState{
		Id:            identityBackfillStateId,
		StartedAt:     now,
		CompletedAt:   0,
		SchemaVersion: 0,
	}
	// Do not overwrite an existing row: CompletedAt is the activation gate and
	// must only ever be set by a completed run.
	return DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoNothing: true,
	}).Create(&state).Error
}

// insertIdentityClaimRow writes one backfill decision and reports whether it
// created the row.
//
// It is INSERT-only on purpose. `ON CONFLICT DO NOTHING` used to be paired with an
// explicit downgrade so that a value held by several accounts could not keep a
// single owner — but that downgrade is unconditional, so it also revoked a
// `claimed` row that a live bind had created between the scan and the write.
// The automatic pass therefore only ever inserts, and the "no single owner on a
// duplicated value" rule is enforced by ReconcileUserIdentityClaims, which runs
// when the operator asks for it.
func insertIdentityClaimRow(db *gorm.DB, kind, normalized string, owner int, status string, now int64) (bool, error) {
	if db == nil {
		return false, errors.New("identity claim: database is not initialised")
	}
	row := UserIdentityClaim{
		Kind:            kind,
		NormalizedValue: normalized,
		ClaimKey:        ClaimKeyFor(kind, normalized),
		UserId:          owner,
		Status:          status,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	result := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "claim_key"}},
		DoNothing: true,
	}).Create(&row)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// ReconcileUserIdentityClaims converges the claim table with the current `users`
// data: every value held by more than one account becomes a `conflicted`
// reservation owned by nobody, and a value held by exactly one account ends up
// claimed by that account.
//
// It is the deliberate counterpart to the insert-only automatic pass, and it is
// NOT run on boot: reconciling during a rolling deploy would fight the new build's
// live writers. Run it once after the previous build's slots are drained (see the
// rollout document), enabled per run by IDENTITY_CLAIM_RECONCILE=1.
//
// Every value it is about to CHANGE is re-verified inside a transaction that first
// locks the rows currently holding it. The scan classification is only a hint:
// a value a concurrent bind has just claimed is re-read under the lock, so the
// reconcile can neither revoke a live claim on a single-holder value nor hand a
// value to an account that no longer holds it. Values that already match their
// classification are skipped without taking any lock.
//
// It only ever writes `user_identity_claims`. No user row, balance or historical
// identity is modified, and a value it marks `conflicted` keeps all of its holders
// exactly as they are — they simply cannot be newly claimed.
type IdentityReconcileReport struct {
	Scanned      int
	Claimed      int
	Conflicted   int
	Changed      int
	Unchanged    int
	Unreservable int
}

func ReconcileUserIdentityClaims() (*IdentityReconcileReport, error) {
	if DB == nil {
		return nil, errors.New("identity reconcile: database is not initialised")
	}
	if err := ensureUserIdentityClaimKey(); err != nil {
		return nil, fmt.Errorf("identity reconcile: claim key: %w", err)
	}
	groups, unreservable, _, err := identityClaimGroups(nil)
	if err != nil {
		return nil, err
	}
	report := &IdentityReconcileReport{Scanned: len(groups), Unreservable: unreservable}

	for key, group := range groups {
		kind, normalized, ok := strings.Cut(key, "\x00")
		if !ok {
			continue
		}
		desiredStatus := identityClaimStatusClaimed
		desiredOwner := group.UserID
		if group.Count > 1 {
			desiredStatus = identityClaimStatusConflicted
			desiredOwner = identityClaimNoOwner
		}
		if desiredStatus == identityClaimStatusConflicted {
			report.Conflicted++
		} else {
			report.Claimed++
		}

		claimKey := ClaimKeyFor(kind, normalized)
		var existing UserIdentityClaim
		existingErr := DB.Where("claim_key = ?", claimKey).First(&existing).Error
		if existingErr != nil && !errors.Is(existingErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("identity reconcile: read %s: %w", kind, existingErr)
		}
		exists := existingErr == nil
		if exists && existing.Status == desiredStatus &&
			(existing.UserId == desiredOwner || desiredStatus == identityClaimStatusConflicted) {
			// Already what the classification says, and for a conflicted row the
			// owner is nobody either way.
			report.Unchanged++
			continue
		}

		changed, err := reconcileIdentityValue(kind, normalized, claimKey)
		if err != nil {
			return nil, err
		}
		if changed {
			report.Changed++
		} else {
			report.Unchanged++
		}
	}
	return report, nil
}

// reconcileIdentityValue re-derives one value's holders under their row locks and
// writes the claim row only if the re-derivation still calls for a change.
func reconcileIdentityValue(kind string, normalized string, claimKey string) (bool, error) {
	changed := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		holders, err := lockIdentityHoldersTx(tx, kind, normalized)
		if err != nil {
			return err
		}

		var existing UserIdentityClaim
		existingErr := tx.Where("claim_key = ?", claimKey).First(&existing).Error
		if existingErr != nil && !errors.Is(existingErr, gorm.ErrRecordNotFound) {
			return existingErr
		}
		exists := existingErr == nil
		now := common.GetTimestamp()

		switch {
		case len(holders) >= 2:
			// Genuinely held by several accounts: isolate it, owned by nobody. This
			// never takes a value from a single holder, and it is the only outcome
			// that revokes anything.
			if exists && existing.Status == identityClaimStatusConflicted && existing.UserId == identityClaimNoOwner {
				return nil
			}
			if !exists {
				_, err := insertIdentityClaimRow(tx, kind, normalized, identityClaimNoOwner, identityClaimStatusConflicted, now)
				changed = err == nil
				return err
			}
			if err := tx.Model(&UserIdentityClaim{}).Where("id = ?", existing.Id).
				Updates(map[string]interface{}{
					"user_id":    identityClaimNoOwner,
					"status":     identityClaimStatusConflicted,
					"updated_at": now,
				}).Error; err != nil {
				return err
			}
			changed = true
			return nil
		case len(holders) == 1:
			owner := holders[0]
			if exists && existing.Status == identityClaimStatusClaimed && existing.UserId == owner {
				return nil
			}
			if !exists {
				inserted, err := insertIdentityClaimRow(tx, kind, normalized, owner, identityClaimStatusClaimed, now)
				changed = inserted
				return err
			}
			// The row is owned by an account that does not hold the value (it moved
			// away, or the row is a stale conflict): the single current holder is the
			// right owner.
			if err := tx.Model(&UserIdentityClaim{}).Where("id = ?", existing.Id).
				Updates(map[string]interface{}{
					"user_id":    owner,
					"status":     identityClaimStatusClaimed,
					"updated_at": now,
				}).Error; err != nil {
				return err
			}
			changed = true
			return nil
		default:
			// Nobody holds it: leave whatever is there. Deleting would drop a
			// reservation that a concurrent transaction may be about to rely on, and
			// an absent row is the same as a free value to every writer.
			return nil
		}
	})
	if err != nil {
		return false, fmt.Errorf("identity reconcile: %s: %w", kind, err)
	}
	return changed, nil
}

// lockIdentityHoldersTx returns the ids of every account holding the value, locking
// each row as it is read (paged, ascending) so the set cannot change underneath the
// decision. A concurrent bind needs the account row lock for its own write, so it
// either committed before this scan or waits until the reconcile transaction ends.
func lockIdentityHoldersTx(tx *gorm.DB, kind string, normalized string) ([]int, error) {
	column, ok := identityKindColumns[kind]
	if !ok {
		return nil, fmt.Errorf("identity claim: unsupported kind %q", kind)
	}
	matcher, err := identityValueMatcher(kind, normalized)
	if err != nil {
		return nil, err
	}
	var holders []int
	lastID := 0
	for {
		var rows []User
		query := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).
			Model(&User{}).Select("id", column).
			Where("id > ?", lastID).Order("id ASC").Limit(identityHolderScanBatchSize)
		if kind == IdentityKindEmail {
			query = query.Where("LOWER(TRIM(email)) = ?", normalized)
		}
		if err := query.Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return holders, nil
		}
		for i := range rows {
			row := rows[i]
			lastID = row.Id
			if matcher(&row) {
				holders = append(holders, row.Id)
			}
		}
		if len(rows) < identityHolderScanBatchSize {
			return holders, nil
		}
	}
}

// IdentityClaimReconcileEnv gates the explicit reconcile. It is deliberately
// opt-in per run rather than automatic: reconciling during a rolling deploy would
// fight the new build's live writers.
const IdentityClaimReconcileEnv = "IDENTITY_CLAIM_RECONCILE"

// MaybeReconcileUserIdentityClaims runs the explicit reconcile when the operator
// asks for it, and reports the outcome without ever failing startup.
//
// Runbook: after the previous build's slots are drained (no old-code writer left),
// set IDENTITY_CLAIM_RECONCILE=1 for one boot — or one container run — and read the
// logged report. Values that ended up with more than one holder during the
// mixed-version window become `conflicted` reservations owned by nobody; no user
// row is touched.
func MaybeReconcileUserIdentityClaims() {
	if strings.TrimSpace(os.Getenv(IdentityClaimReconcileEnv)) != "1" {
		return
	}
	report, err := ReconcileUserIdentityClaims()
	if err != nil {
		common.SysError("identity claim reconcile did not complete: " + err.Error())
		return
	}
	common.SysLog(fmt.Sprintf(
		"identity claim reconcile complete: distinct=%d claimed=%d conflicted=%d changed=%d unchanged=%d unreservable=%d",
		report.Scanned, report.Claimed, report.Conflicted, report.Changed, report.Unchanged, report.Unreservable))
}

// identityClaimGroups performs the bounded scan and returns the classification of
// every identity value in `users`: the owner and how many distinct accounts hold
// it. It is shared by the automatic backfill and the explicit reconcile so the two
// can never classify differently.
func identityClaimGroups(onProgress func(lastID int) error) (map[string]*identityBackfillGroup, int, int, error) {
	groups := make(map[string]*identityBackfillGroup)
	unreservable := 0
	lastID := 0
	for {
		var rows []User
		err := DB.Unscoped().Model(&User{}).
			Select(identityBackfillIdentityColumns).
			Where("id > ?", lastID).
			Order("id ASC").
			Limit(identityBackfillBatchSize).
			Find(&rows).Error
		if err != nil {
			return nil, 0, 0, fmt.Errorf("identity backfill: page after id %d: %w", lastID, err)
		}
		if len(rows) == 0 {
			return groups, unreservable, lastID, nil
		}
		for i := range rows {
			row := rows[i]
			lastID = row.Id
			for kind, value := range identityValuesOfUser(&row) {
				normalized := NormalizeIdentityValue(kind, value)
				if normalized == "" {
					continue
				}
				if len(normalized) > identityMaxValueLength {
					// A value that cannot be stored cannot be reserved by anyone,
					// and our own validation refuses to claim it either, so it can
					// never turn into a new collision. Counted, not truncated.
					unreservable++
					continue
				}
				key := kind + "\x00" + normalized
				group, ok := groups[key]
				if !ok {
					if len(groups) >= identityBackfillMaxDistinctValues {
						return nil, 0, 0, fmt.Errorf("identity backfill: more than %d distinct identity values; refusing to continue", identityBackfillMaxDistinctValues)
					}
					groups[key] = &identityBackfillGroup{UserID: row.Id, Count: 1}
					continue
				}
				if group.UserID != row.Id {
					group.Count++
				}
			}
		}
		if onProgress != nil {
			if err := onProgress(lastID); err != nil {
				return nil, 0, 0, fmt.Errorf("identity backfill: checkpoint: %w", err)
			}
		}
		if len(rows) < identityBackfillBatchSize {
			return groups, unreservable, lastID, nil
		}
	}
}

// ensureUserIdentityClaimKey makes the byte-exact uniqueness key real on a table
// that an earlier build may already have created with the collation-dependent
// (kind, normalized_value) key.
//
// Order matters and each step is idempotent:
//  1. add the column if it is missing (AutoMigrate does this for a fresh table);
//  2. backfill every existing row's digest before any index exists, so the unique
//     index cannot be built over a table whose rows all share the empty value;
//  3. create the unique index on the digest, and drop the old composite index if
//     an earlier build created it — on MySQL that index is case-insensitive and
//     would keep rejecting two legitimately different provider ids.
//
// Nothing here touches `users`.
func ensureUserIdentityClaimKey() error {
	if DB == nil {
		return errors.New("identity claim key: database is not initialised")
	}
	migrator := DB.Migrator()
	if !migrator.HasTable(&UserIdentityClaim{}) {
		return nil
	}

	// 1. column
	if !migrator.HasColumn(&UserIdentityClaim{}, "ClaimKey") {
		var rows int64
		if err := DB.Model(&UserIdentityClaim{}).Count(&rows).Error; err != nil {
			return fmt.Errorf("count existing claims: %w", err)
		}
		if rows == 0 {
			// Empty table (the production case: the table does not exist yet):
			// GORM's own DDL is fine and keeps the declared NOT NULL.
			if err := migrator.AddColumn(&UserIdentityClaim{}, "ClaimKey"); err != nil {
				return fmt.Errorf("add claim_key: %w", err)
			}
		} else {
			// A table an earlier build already populated. Adding a NOT NULL column
			// without a default fails on a non-empty table (PostgreSQL refuses it
			// outright; MySQL needs a default in strict mode), so the column is added
			// with an empty default, which is valid on all three engines, and the
			// digests are written immediately below. This path only ever runs for a
			// development table: production has no such table at this point.
			if err := DB.Exec("ALTER TABLE " + identityClaimTableName() +
				" ADD COLUMN claim_key varchar(64) NOT NULL DEFAULT ''").Error; err != nil {
				return fmt.Errorf("add claim_key with a default for a non-empty table: %w", err)
			}
			common.SysLog("identity claims: added claim_key with an empty default to a non-empty table; digests are being backfilled")
		}
	}

	// 2. backfill digests for rows written before the column existed
	var pending []UserIdentityClaim
	if err := DB.Model(&UserIdentityClaim{}).
		Where("claim_key IS NULL OR claim_key = ?", "").
		Find(&pending).Error; err != nil {
		return fmt.Errorf("read rows without a claim key: %w", err)
	}
	for i := range pending {
		row := pending[i]
		key := ClaimKeyFor(row.Kind, row.NormalizedValue)
		if err := DB.Model(&UserIdentityClaim{}).Where("id = ?", row.Id).
			Update("claim_key", key).Error; err != nil {
			return fmt.Errorf("backfill claim key for row %d: %w", row.Id, err)
		}
	}

	// 3. the unique index on the digest. It is varchar(64) — 256 bytes in utf8mb4,
	// inside the 767-byte key limit even for MySQL 5.7 with COMPACT row format.
	if !migrator.HasIndex(&UserIdentityClaim{}, "ux_user_identity_claim_key") {
		if err := migrator.CreateIndex(&UserIdentityClaim{}, "ux_user_identity_claim_key"); err != nil {
			return fmt.Errorf("create unique claim key index: %w", err)
		}
	}
	if !migrator.HasIndex(&UserIdentityClaim{}, "ux_user_identity_claim_key") {
		return errors.New("the unique claim key index could not be created")
	}

	// Indexes from earlier builds of this batch that must not survive:
	//   * the collation-dependent (kind, normalized_value) unique key — on MySQL it
	//     folds case, so it keeps rejecting two legitimately different provider ids;
	//   * the (kind, normalized_value) lookup index — its key exceeds the MySQL 5.7
	//     COMPACT limit and nothing looks claims up by value.
	for _, obsolete := range []string{"idx_user_identity_claims_kind_value", "idx_user_identity_claim_lookup"} {
		if migrator.HasIndex(&UserIdentityClaim{}, obsolete) {
			if err := migrator.DropIndex(&UserIdentityClaim{}, obsolete); err != nil {
				return fmt.Errorf("drop obsolete index %s: %w", obsolete, err)
			}
			common.SysLog("identity claims: dropped obsolete index " + obsolete)
		}
	}
	return nil
}

// identityClaimTableName is the fixed table name, used only for the portable
// ADD COLUMN that GORM cannot express with a default.
func identityClaimTableName() string {
	return UserIdentityClaim{}.TableName()
}
