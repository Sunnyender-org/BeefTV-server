package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Database-enforced account-identity uniqueness.
//
// Why a separate claim table instead of a unique index on `users`:
//
//   - `users.email` holds 41 empty strings in production, so a plain unique
//     index collides on ” for every account without an address;
//   - MySQL 5.7.8 has neither partial nor functional indexes, so
//     "unique where email <> ”" and "unique on lower(trim(email))" are not
//     expressible there;
//   - adding an index to the live `users` table is the long-blocking DDL this
//     repository avoids.
//
// The claim table's unique key on (kind, normalized_value) IS the enforcement:
// the INSERT is the race decision, so it holds across processes and replicas and
// does not depend on a row lock, a gap lock or an in-process mutex. Every writer
// that sets an identity column claims the value in the same transaction as the
// write, so a failure between the two rolls both back and can never leave a
// claim without an owner or an owner without a claim.
const (
	IdentityKindEmail    = "email"
	IdentityKindWeChat   = "wechat"
	IdentityKindGitHub   = "github"
	IdentityKindDiscord  = "discord"
	IdentityKindOIDC     = "oidc"
	IdentityKindGoogle   = "google"
	IdentityKindTelegram = "telegram"
	IdentityKindLinuxDO  = "linuxdo"

	identityClaimStatusClaimed = "claimed"
	// identityClaimStatusConflicted reserves a value that the legacy data holds
	// under more than one account. It is owned by nobody, so a new bind or
	// registration against it is refused while no existing row is modified.
	identityClaimStatusConflicted = "conflicted"
	identityClaimNoOwner          = 0

	// identityMaxValueLength bounds the stored value. Values longer than this are
	// REJECTED, never truncated: truncating would make two distinct identities
	// compare equal and hand one account's identity to another.
	identityMaxValueLength = 255
	identityMaxKindLength  = 32
)

// ErrIdentityTaken is returned when the value is already claimed by another
// account, or reserved as a conflict. Callers translate it to their existing
// "already bound" copy.
var ErrIdentityTaken = errors.New("该身份已被占用")

// UserIdentityClaim is the reservation of one identity value for one account.
//
// The uniqueness lives on ClaimKey, a hex SHA-256 of (kind, normalised value),
// NOT on (kind, normalized_value). The reason is MySQL: a `varchar` column is
// case-insensitive under every default collation (utf8mb4_general_ci /
// utf8mb4_0900_ai_ci), so a unique key on the value would treat "AbC" and "abc"
// as the same identity. That is wrong in both directions for provider ids, which
// are opaque and case-sensitive: two genuinely different provider accounts could
// not both be bound, and a case-variant could be reported as taken.
//
// A hex digest is ASCII and always emitted in lower case, so its unique index is
// byte-exact on MySQL, PostgreSQL and SQLite alike, and its length is fixed and
// short (64 chars) so the index is well inside every supported engine's key
// length limit without truncating anything. The normalised value is kept beside
// it for audit and lookup, with a plain (non-unique) index.
type UserIdentityClaim struct {
	Id   int    `json:"id" gorm:"primaryKey"`
	Kind string `json:"kind" gorm:"type:varchar(32);not null"`
	// NormalizedValue is stored for audit and for reading a claim back; it is NOT
	// indexed. A composite index on (varchar(32), varchar(255)) is 1148 bytes in
	// utf8mb4, which exceeds the 767-byte key limit MySQL 5.7 enforces for COMPACT
	// row format — and that version is this repository's supported floor. Nothing
	// looks a claim up by value: every lookup is by ClaimKey.
	NormalizedValue string `json:"normalized_value" gorm:"type:varchar(255);not null"`
	// ClaimKey is hex(sha256(kind + 0x00 + normalised value)); see above.
	ClaimKey string `json:"claim_key" gorm:"type:varchar(64);not null;uniqueIndex:ux_user_identity_claim_key"`
	// UserId is the owning account, or identityClaimNoOwner for a conflicted
	// reservation.
	UserId    int    `json:"user_id" gorm:"not null;index"`
	Status    string `json:"status" gorm:"type:varchar(16);not null"`
	CreatedAt int64  `json:"created_at" gorm:"not null"`
	UpdatedAt int64  `json:"updated_at" gorm:"not null"`
}

func (UserIdentityClaim) TableName() string {
	return "user_identity_claims"
}

// UserIdentityBackfillState is the singleton progress/activation row. Claim
// enforcement is only treated as authoritative once CompletedAt is non-zero, so
// an interrupted backfill can never lock accounts out on partial data.
type UserIdentityBackfillState struct {
	Id            int   `json:"id" gorm:"primaryKey"`
	StartedAt     int64 `json:"started_at" gorm:"not null"`
	CompletedAt   int64 `json:"completed_at" gorm:"not null"`
	LastUserId    int   `json:"last_user_id" gorm:"not null"`
	ClaimedCount  int   `json:"claimed_count" gorm:"not null"`
	ConflictCount int   `json:"conflict_count" gorm:"not null"`
	// SchemaVersion lets a later change to the normalisation rules re-run the
	// backfill instead of silently reusing rows built under the old rule.
	SchemaVersion int `json:"schema_version" gorm:"not null"`
}

func (UserIdentityBackfillState) TableName() string {
	return "user_identity_backfill_state"
}

// identityBackfillSchemaVersion must be bumped whenever NormalizeIdentityValue
// or the set of backed-up kinds changes.
const identityBackfillSchemaVersion = 1

const identityBackfillStateId = 1

// identityKindColumns maps a claim kind onto its column on `users`.
var identityKindColumns = map[string]string{
	IdentityKindEmail:    "email",
	IdentityKindWeChat:   "wechat_id",
	IdentityKindGitHub:   "github_id",
	IdentityKindDiscord:  "discord_id",
	IdentityKindOIDC:     "oidc_id",
	IdentityKindGoogle:   "google_id",
	IdentityKindTelegram: "telegram_id",
	IdentityKindLinuxDO:  "linux_do_id",
}

// identityBackfillKinds is the set of kinds the backfill reserves, in a stable
// order. Generic custom-provider bindings are deliberately absent: those live in
// user_oauth_bindings, which already carries unique indexes on
// (user_id, provider_id) and (provider_id, provider_user_id).
var identityBackfillKinds = []string{
	IdentityKindEmail,
	IdentityKindWeChat,
	IdentityKindGitHub,
	IdentityKindDiscord,
	IdentityKindOIDC,
	IdentityKindGoogle,
	IdentityKindTelegram,
	IdentityKindLinuxDO,
}

// NormalizeIdentityValue is the single place the uniqueness rule is defined.
//
// Email is case-insensitive and whitespace-trimmed. Provider ids are opaque and
// case-sensitive, so only surrounding whitespace is removed — two GitHub ids
// that differ only in case are two different accounts.
func NormalizeIdentityValue(kind string, value string) string {
	trimmed := strings.TrimSpace(value)
	if kind == IdentityKindEmail {
		return strings.ToLower(trimmed)
	}
	return trimmed
}

// ClaimKeyFor returns the byte-exact uniqueness key of an identity value.
//
// The kind is part of the hash, so the same bytes may be claimed once per kind
// (an address and a provider id that happen to be identical strings are two
// different identities).
//
// The value is normalised here, so passing an already-normalised value is a
// no-op and passing a raw one cannot accidentally produce a different key for the
// same identity.
func ClaimKeyFor(kind string, value string) string {
	normalized := NormalizeIdentityValue(kind, value)
	sum := sha256.Sum256([]byte(kind + "\x00" + normalized))
	return hex.EncodeToString(sum[:])
}

func validateIdentityValue(kind string, normalized string) error {
	if normalized == "" {
		return errors.New("身份值为空")
	}
	if len(kind) == 0 || len(kind) > identityMaxKindLength {
		return errors.New("身份类型不合法")
	}
	if len(normalized) > identityMaxValueLength {
		return fmt.Errorf("身份值过长（最多 %d 字节）", identityMaxValueLength)
	}
	return nil
}

// IdentityColumnForKind returns the `users` column a claim kind guards.
func IdentityColumnForKind(kind string) (string, bool) {
	column, ok := identityKindColumns[kind]
	return column, ok
}

// ClaimIdentityTx reserves `value` for userID inside the caller's transaction.
//
// It returns nil when the caller already owns the value (an idempotent re-bind),
// ErrIdentityTaken when another account or a conflicted reservation holds it, and
// the raw error otherwise. The caller MUST run it in the same transaction as the
// write that sets the column, so the two can never diverge.
func ClaimIdentityTx(tx *gorm.DB, kind string, value string, userID int) error {
	if tx == nil {
		return errors.New("identity claim: nil transaction")
	}
	if userID <= 0 {
		return errors.New("identity claim: invalid user id")
	}
	normalized := NormalizeIdentityValue(kind, value)
	if err := validateIdentityValue(kind, normalized); err != nil {
		return err
	}

	now := common.GetTimestamp()
	row := UserIdentityClaim{
		Kind:            kind,
		NormalizedValue: normalized,
		ClaimKey:        ClaimKeyFor(kind, normalized),
		UserId:          userID,
		Status:          identityClaimStatusClaimed,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	// ON CONFLICT DO NOTHING (MySQL: ON DUPLICATE KEY UPDATE id=id) is the atomic
	// decision, and it is also what keeps the surrounding transaction usable: a
	// raised unique violation would abort the whole transaction on PostgreSQL and
	// the classifying SELECT below could not run. The conflict target is the
	// byte-exact digest, never the collation-dependent value.
	result := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "claim_key"}},
		DoNothing: true,
	}).Create(&row)
	if result.Error != nil {
		return result.Error
	}

	// Ownership is decided by reading the row, NEVER by RowsAffected.
	//
	// RowsAffected is not a reliable "did I insert it" signal across drivers:
	// MySQL's CLIENT_FOUND_ROWS (`clientFoundRows=true` in the DSN) makes the
	// client report *matched* rows, so `ON DUPLICATE KEY UPDATE id=id` returns 1
	// for a row that already existed and was not changed — which would hand the
	// value to whoever asked second. Verifying the stored row (owner, status, kind
	// and the normalised bytes) is correct under either client flag.
	var existing UserIdentityClaim
	if err := tx.Where("claim_key = ?", row.ClaimKey).First(&existing).Error; err != nil {
		return err
	}
	if existing.Kind != kind || existing.NormalizedValue != normalized {
		// Same digest, different identity: either the digest was crafted, or the
		// row was written by code that disagreed about the key. Refuse rather than
		// hand over a value whose bytes do not match.
		return ErrIdentityTaken
	}
	if existing.Status == identityClaimStatusClaimed && existing.UserId == userID {
		// Either this call inserted it, or the account already owned it.
		return nil
	}
	// A conflicted reservation (legacy value shared by several accounts) is
	// owned by nobody and stays unclaimable.
	return ErrIdentityTaken
}

// identityExactMatchClause returns the WHERE fragment that compares the identity
// column byte-exactly, so a compare-and-set on the replaced value cannot inherit a
// case-insensitive collation on MySQL. `COALESCE` makes an unset (NULL) column
// compare equal to the empty expectation, which is what "still unbound" means.
func identityExactMatchClause(kind string) (string, bool) {
	column, ok := identityKindColumns[kind]
	if !ok {
		return "", false
	}
	if kind == IdentityKindEmail {
		// The rule is normalised equality, so both sides are folded here.
		return "LOWER(TRIM(COALESCE(email,''))) = ?", true
	}
	if common.UsingMySQL {
		// `BINARY` is MySQL's byte-exact comparison; PostgreSQL and SQLite compare
		// text case-sensitively by default.
		return "BINARY COALESCE(" + column + ",'') = ?", true
	}
	return "COALESCE(" + column + ",'') = ?", true
}

// ErrIdentityReplaced reports that the account's identity value changed between
// the moment a proof was issued and the moment it was redeemed, so the proof no
// longer describes the value being replaced.
var ErrIdentityReplaced = errors.New("身份已被其他操作修改，请重新发起")

// ReleaseIdentityClaimTx drops the claim this account owns for `value` so the
// address can be used again. A conflicted reservation is never released: it
// records a property of the legacy data, not an ownership.
//
// The caller must already hold the account lock (lockIdentityOwnerTx) so the
// value it releases is the one it actually replaced.
func ReleaseIdentityClaimTx(tx *gorm.DB, kind string, value string, userID int) error {
	if tx == nil || userID <= 0 {
		return nil
	}
	normalized := NormalizeIdentityValue(kind, value)
	if normalized == "" {
		return nil
	}
	// The row is found by its digest, not by (kind, normalized_value).
	//
	// On MySQL the value column is compared under a case-insensitive collation, so a
	// predicate on `normalized_value = 'ABC'` also matches an `abc` row — and for a
	// case-only rebind of one account's provider id, that matched BOTH the old row
	// and the row just claimed for the new value, deleting the new claim and freeing
	// an identity the account still holds. The digest is byte-exact on every engine,
	// and the delete then goes by primary key so exactly one row can be removed.
	var existing UserIdentityClaim
	err := tx.Where("claim_key = ?", ClaimKeyFor(kind, normalized)).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if existing.UserId != userID || existing.Status != identityClaimStatusClaimed {
		// Not this account's live claim: never release a reservation that belongs to
		// somebody else, or a `conflicted` one that records a property of the data.
		return nil
	}
	if existing.Kind != kind || existing.NormalizedValue != normalized {
		// Same digest, different bytes: refuse rather than delete a row whose stored
		// identity is not the one being released.
		return fmt.Errorf("identity claim: release of %s matched a different stored value", kind)
	}
	return tx.Where("id = ?", existing.Id).Delete(&UserIdentityClaim{}).Error
}

// ReleaseAllIdentityClaimsTx drops every claim owned by the account. Used where
// the account's identity columns stop existing altogether (hard delete).
func ReleaseAllIdentityClaimsTx(tx *gorm.DB, userID int) error {
	if tx == nil || userID <= 0 {
		return nil
	}
	return tx.Where("user_id = ? AND status = ?", userID, identityClaimStatusClaimed).
		Delete(&UserIdentityClaim{}).Error
}

// identityValueMatcher is the authoritative, engine-independent comparison of one
// stored identity value against a normalised one.
//
// The comparison is done in Go on purpose. Doing it in SQL means inheriting each
// engine's collation: MySQL's default `varchar` collation is case-insensitive, so
// `github_id = ?` would match a different account whose id differs only in case,
// while PostgreSQL and SQLite would not. Provider ids are opaque and
// case-sensitive, so the SQL layer is used only as a *pre-filter* (which may
// over-match on MySQL) and the decision is made here on the exact bytes.
func identityValueMatcher(kind string, normalized string) (func(*User) bool, error) {
	if _, ok := identityKindColumns[kind]; !ok {
		return nil, fmt.Errorf("identity claim: unsupported kind %q", kind)
	}
	return func(user *User) bool {
		if user == nil {
			return false
		}
		return NormalizeIdentityValue(kind, identityValueOfUser(user, kind)) == normalized
	}, nil
}

// identityValueOfUser reads one identity column from an already-loaded row.
func identityValueOfUser(user *User, kind string) string {
	switch kind {
	case IdentityKindEmail:
		return user.Email
	case IdentityKindWeChat:
		return user.WeChatId
	case IdentityKindGitHub:
		return user.GitHubId
	case IdentityKindDiscord:
		return user.DiscordId
	case IdentityKindOIDC:
		return user.OidcId
	case IdentityKindGoogle:
		return user.GoogleId
	case IdentityKindTelegram:
		return user.TelegramId
	case IdentityKindLinuxDO:
		return user.LinuxDOId
	}
	return ""
}

// findIdentityHolders pages `users` (Unscoped, so soft-deleted rows count — see
// the reservation semantics) and returns up to `limit` account ids whose identity
// value matches exactly, skipping excludeUserID.
//
// Paging by `id > last_id` keeps every statement bounded whatever the table size,
// and the early exit keeps the common case (a match in the first page) cheap.
func findIdentityHolders(tx *gorm.DB, kind string, value string, excludeUserID int, limit int) ([]int, error) {
	normalized := NormalizeIdentityValue(kind, value)
	if normalized == "" {
		return nil, nil
	}
	matcher, err := identityValueMatcher(kind, normalized)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 1
	}

	column := identityKindColumns[kind]
	matches := make([]int, 0, limit)
	lastID := 0
	for {
		var rows []User
		query := tx.Unscoped().Model(&User{}).
			Select("id", column).
			Where("id > ?", lastID).
			Order("id ASC").
			Limit(identityHolderScanBatchSize)
		if kind == IdentityKindEmail {
			// Trim/lower in SQL only as a narrow pre-filter; the matcher above is
			// what decides, so a collation that folds case one way or another
			// cannot change the answer.
			query = query.Where("LOWER(TRIM(email)) = ?", normalized)
		}
		if err := query.Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return matches, nil
		}
		for i := range rows {
			row := rows[i]
			lastID = row.Id
			if excludeUserID > 0 && row.Id == excludeUserID {
				continue
			}
			if matcher(&row) {
				matches = append(matches, row.Id)
				if len(matches) >= limit {
					return matches, nil
				}
			}
		}
		if len(rows) < identityHolderScanBatchSize {
			return matches, nil
		}
	}
}

// identityHolderScanBatchSize bounds each scan statement.
const identityHolderScanBatchSize = 200

// legacyIdentityHolderTx reports whether the legacy `users` table already holds
// this value on a different account.
//
// It is a pre-filter, not the guarantee — the guarantee is the claim insert — but
// it is NOT conditioned on the backfill having completed: an old (blue) slot that
// predates the claim table can still write a user row, so the check has to stay in
// the write paths for as long as such a slot can serve traffic.
func legacyIdentityHolderTx(tx *gorm.DB, kind string, value string, excludeUserID int) (bool, error) {
	ids, err := findIdentityHolders(tx, kind, value, excludeUserID, 1)
	if err != nil {
		return false, err
	}
	return len(ids) > 0, nil
}

// identityBackfillCompleted reports whether a *complete* backfill has been
// recorded for the current normalisation schema. Until then the legacy pre-filter
// stays in the write paths and the claim table is not treated as the whole truth.
//
// It reads the state row through the given handle so callers inside a
// transaction see a consistent snapshot. A missing state row (or a missing table
// on a database that predates the migration) means "not completed".
func identityBackfillCompleted(db *gorm.DB) bool {
	if db == nil {
		return false
	}
	if !db.Migrator().HasTable(&UserIdentityBackfillState{}) {
		return false
	}
	var state UserIdentityBackfillState
	if err := db.Where("id = ?", identityBackfillStateId).First(&state).Error; err != nil {
		return false
	}
	return state.CompletedAt > 0 && state.SchemaVersion == identityBackfillSchemaVersion
}

// IdentityClaimEnforcementActive exposes the same answer for callers outside
// this package (handlers that want to explain the state in an admin view).
func IdentityClaimEnforcementActive() bool {
	return identityBackfillCompleted(DB)
}

// lockIdentityOwnerTx takes the account's own row lock before any identity value
// is read, claimed, released or written.
//
// Without it, two concurrent binds for the SAME account (to two different
// addresses) both read the same previous value, both claim their target, and both
// release that one previous value — so the account ends up holding one target
// while the other target's claim stays behind, owned by an account that no longer
// carries it. That value would then be unclaimable by anybody. Serialising on the
// account row makes the second transaction observe the first one's committed
// value, so exactly the value it replaces is released.
//
// The row is locked Unscoped so a soft-deleted account still serialises (the
// caller decides liveness with its own scoped read). Every identity write takes
// this single lock first and only then touches claim rows, so there is no lock
// cycle: a transaction that holds the account lock never waits on a claim row
// held by a transaction that is itself waiting for the same account lock.
func lockIdentityOwnerTx(tx *gorm.DB, userID int) error {
	if tx == nil {
		return errors.New("identity claim: nil transaction")
	}
	if userID <= 0 {
		return errors.New("identity claim: invalid user id")
	}
	if _, err := lockUserRowsAscendingTx(tx, userID); err != nil {
		return err
	}
	return nil
}

// SetUserIdentityColumnTx writes one identity column narrowly and claims the
// value in the same transaction.
//
// It exists so the several writers of an identity column (bind handlers, OAuth
// binding, Telegram) share one implementation instead of each doing a whole-row
// `Update`, which rewrites unrelated identity columns from a stale snapshot.
func SetUserIdentityColumnTx(tx *gorm.DB, kind string, userID int, value string) error {
	return SetUserIdentityColumnTxExpecting(tx, kind, userID, value, nil)
}

// SetUserIdentityColumnTxExpecting is SetUserIdentityColumnTx with a compare-and-set
// on the value being replaced.
//
// expectedCurrent has three distinct meanings and they must not be conflated:
//   - nil: no compare-and-set. Used by the internal writers that own their row
//     (OAuth account creation on a row this transaction just inserted, the
//     GitHub-id migration, an admin repair) and by the ordinary bind entry points,
//     whose contract is unchanged.
//   - a pointer to "": the account must still hold NO value of this kind, so a
//     concurrent first bind cannot be overwritten by another first bind.
//   - a pointer to a value: the account must still hold exactly that value, so a
//     replacement cannot land on an address nobody proved.
func SetUserIdentityColumnTxExpecting(tx *gorm.DB, kind string, userID int, value string, expectedCurrent *string) error {
	column, ok := identityKindColumns[kind]
	if !ok {
		return fmt.Errorf("identity claim: unsupported kind %q", kind)
	}
	if tx == nil || userID <= 0 {
		return errors.New("identity claim: invalid target")
	}
	// The account row is already locked by the caller in most paths; locking it
	// again in the same transaction is a no-op, and doing it here covers the
	// callers that write a column directly (GitHub id migration, OAuth creation).
	if err := lockIdentityOwnerTx(tx, userID); err != nil {
		return err
	}
	if err := ClaimIdentityTx(tx, kind, value, userID); err != nil {
		return err
	}
	// Always, not only before the backfill completes: a blue slot running the
	// previous build writes `users` without claiming, so the write paths must keep
	// checking the legacy rows for as long as such a slot can serve traffic. The
	// check and the claim together are what keeps a mixed-version window from
	// producing a second holder; the explicit reconcile after the old slots are
	// drained then reports anything the window did produce.
	held, err := legacyIdentityHolderTx(tx, kind, value, userID)
	if err != nil {
		return err
	}
	if held {
		return ErrIdentityTaken
	}
	update := tx.Model(&User{}).Where("id = ?", userID)
	if expectedCurrent != nil {
		clause, ok := identityExactMatchClause(kind)
		if !ok {
			return fmt.Errorf("identity claim: no compare-and-set clause for kind %q", kind)
		}
		// The empty expectation is a real expectation: "still unbound".
		update = update.Where(clause, NormalizeIdentityValue(kind, *expectedCurrent))
	}
	result := update.Update(column, strings.TrimSpace(value))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		// Either the account does not exist (no CAS case) or its value no longer
		// matches the one the caller proved (CAS case). The distinguishing read is
		// not needed to be safe: both mean "this write must not be treated as a
		// completed replacement".
		var exists int64
		if err := tx.Model(&User{}).Where("id = ?", userID).Count(&exists).Error; err != nil {
			return err
		}
		if exists == 0 {
			return ErrBindTargetMissing
		}
		return ErrIdentityReplaced
	}
	return nil
}

// ClaimEmailIdentityTx claims an email for an account that is being created. It
// is separate from SetUserIdentityColumnTx because at creation time the row
// already carries the address; only the reservation is needed.
func ClaimEmailIdentityTx(tx *gorm.DB, userID int, email string) error {
	normalized := NormalizeIdentityValue(IdentityKindEmail, email)
	if normalized == "" {
		// 41 production accounts have no address. An account without an identity
		// reserves nothing, which is exactly what makes the empty value reusable.
		return nil
	}
	if err := ClaimIdentityTx(tx, IdentityKindEmail, normalized, userID); err != nil {
		return err
	}
	// Always — see SetUserIdentityColumnTx.
	held, err := legacyIdentityHolderTx(tx, IdentityKindEmail, normalized, userID)
	if err != nil {
		return err
	}
	if held {
		return ErrIdentityTaken
	}
	return nil
}

// ReleaseIdentitiesForHardDelete frees every claim owned by an account whose row
// is about to disappear completely.
//
// A soft delete (User.Delete) deliberately keeps the claims: the fork's
// CheckUserExistOrDeleted and GetMaxUserId both use Unscoped(), so a
// soft-deleted account keeps its username and email reserved. A hard delete
// leaves no row to reserve the value, so keeping the claim would block an
// address that no longer belongs to anybody.
func ReleaseIdentitiesForHardDelete(tx *gorm.DB, userID int) error {
	return ReleaseAllIdentityClaimsTx(tx, userID)
}
