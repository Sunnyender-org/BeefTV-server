package common

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// One-time proofs for binding an identity onto a signed-in account.
//
// Every proof here is:
//
//   - account-scoped and purpose-scoped (see BindVerificationKey), so a code
//     minted for one account or for registration can never be redeemed here;
//   - single-use by an ATOMIC compare-and-delete, so two concurrent requests
//     cannot both redeem the same code;
//   - time-bounded, with an explicit "expired" answer;
//   - attempt-bounded, so a token cannot be brute-forced inside its lifetime;
//   - stored in Redis when it is enabled, so a code minted by one replica can be
//     redeemed on another. Without Redis the store falls back to this process's
//     memory, which is single-replica only — the same limitation the whole
//     verification map already had.
//
// The proof value is never part of a key: keys carry a SHA-256 of the scoping
// material, so an address cannot be read out of the key space.
const (
	// BindProofValidMinutes is the binding-proof lifetime. It is deliberately
	// shorter than the registration/password-reset window: a bind changes which
	// account owns an address, so it needs a tighter replay window.
	BindProofValidMinutes = 5
	// BindProofResendIntervalSeconds throttles re-issuing a proof for the same
	// account+address.
	BindProofResendIntervalSeconds = 60
	// BindProofMaxAttempts bounds wrong-code attempts per proof.
	BindProofMaxAttempts = 5
)

// BindProofStatus is the outcome of consuming a proof.
type BindProofStatus string

const (
	BindProofStatusOK      BindProofStatus = "ok"
	BindProofStatusInvalid BindProofStatus = "invalid"
	BindProofStatusExpired BindProofStatus = "expired"
	BindProofStatusLocked  BindProofStatus = "locked"
)

// ProofKind distinguishes the one-time proofs this file stores.
const (
	proofKindBindFlow = "flow"
	// proofKindBindFlowOld is the second code of a flow that REPLACES an existing
	// address. It is mailed to the address being replaced, so completing the
	// change proves control of both mailboxes — the same requirement the upstream
	// flow expresses as `old_code`.
	proofKindBindFlowOld = "flowold"
	proofKindBindLegacy  = "legacy"
)

var ErrBindProofThrottled = errors.New("请求过于频繁，请稍后再试")
var ErrBindProofNotFound = errors.New("绑定请求不存在或已过期")

type bindProofRecord struct {
	code     string
	attempts int
	expires  time.Time
}

var (
	bindProofMutex sync.Mutex
	bindProofMap   = map[string]bindProofRecord{}
	bindProofNow   = time.Now
)

func bindProofCodeKey(kind, scope string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + scope))
	return "bindproof:" + kind + ":" + hex.EncodeToString(sum[:])
}

func bindProofAttemptsKey(kind, scope string) string {
	return bindProofCodeKey(kind, scope) + ":attempts"
}

func bindProofResendKey(scope string) string {
	sum := sha256.Sum256([]byte("resend\x00" + scope))
	return "bindproof:resend:" + hex.EncodeToString(sum[:])
}

// bindFlowScope is the scoping material of a flow token proof.
func bindFlowScope(token string) string {
	return "token:" + strings.TrimSpace(token)
}

// BindLegacyProofScope scopes the compatibility {email, code} proof to the
// account and the normalised address, exactly like BindVerificationKey does for
// the in-memory registration flow.
func BindLegacyProofScope(userID int, email string) string {
	return fmt.Sprintf("%d:%s", userID, strings.ToLower(strings.TrimSpace(email)))
}

// registerBindProof stores a one-time proof, replacing any previous one.
func registerBindProof(kind, scope, code string, ttl time.Duration) error {
	if strings.TrimSpace(code) == "" {
		return errors.New("bind proof: empty code")
	}
	if RedisEnabled && RDB != nil {
		ctx := context.Background()
		if err := RDB.Set(ctx, bindProofCodeKey(kind, scope), code, ttl).Err(); err != nil {
			return err
		}
		// Attempts are per proof, so they reset with it.
		_ = RDB.Del(ctx, bindProofAttemptsKey(kind, scope)).Err()
		return nil
	}

	bindProofMutex.Lock()
	defer bindProofMutex.Unlock()
	bindProofMap[bindProofCodeKey(kind, scope)] = bindProofRecord{
		code:    code,
		expires: bindProofNow().Add(ttl),
	}
	delete(bindProofMap, bindProofAttemptsKey(kind, scope))
	return nil
}

// consumeBindProof verifies and deletes a proof in one atomic step.
func consumeBindProof(kind, scope, code string) BindProofStatus {
	code = strings.TrimSpace(code)
	if code == "" {
		return BindProofStatusInvalid
	}
	if RedisEnabled && RDB != nil {
		ctx := context.Background()
		codeKey := bindProofCodeKey(kind, scope)
		attemptsKey := bindProofAttemptsKey(kind, scope)

		// Compare-and-delete in one script: a GET followed by a DEL would let two
		// concurrent requests both observe the code and both delete it.
		const script = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  redis.call('DEL', KEYS[1])
  redis.call('DEL', KEYS[2])
  return 1
end
local seen = redis.call('EXISTS', KEYS[1])
if seen == 0 then
  return -2
end
local attempts = redis.call('INCR', KEYS[2])
local ttl = redis.call('TTL', KEYS[1])
if ttl < 1 then ttl = 1 end
redis.call('EXPIRE', KEYS[2], ttl)
if attempts >= tonumber(ARGV[2]) then
  redis.call('DEL', KEYS[1])
  return -3
end
return 0
`
		result, err := RDB.Eval(ctx, script, []string{codeKey, attemptsKey}, code, BindProofMaxAttempts).Int()
		if err != nil {
			// Fail closed: an unreadable proof store must not read as "valid".
			SysLog("bind proof consume failed: " + err.Error())
			return BindProofStatusInvalid
		}
		switch result {
		case 1:
			return BindProofStatusOK
		case -2:
			return BindProofStatusExpired
		case -3:
			return BindProofStatusLocked
		default:
			return BindProofStatusInvalid
		}
	}

	bindProofMutex.Lock()
	defer bindProofMutex.Unlock()
	codeKey := bindProofCodeKey(kind, scope)
	attemptsKey := bindProofAttemptsKey(kind, scope)
	record, ok := bindProofMap[codeKey]
	if !ok || bindProofNow().After(record.expires) {
		delete(bindProofMap, codeKey)
		delete(bindProofMap, attemptsKey)
		return BindProofStatusExpired
	}
	if record.code != code {
		record.attempts++
		if record.attempts >= BindProofMaxAttempts {
			delete(bindProofMap, codeKey)
			delete(bindProofMap, attemptsKey)
			return BindProofStatusLocked
		}
		bindProofMap[codeKey] = record
		return BindProofStatusInvalid
	}
	delete(bindProofMap, codeKey)
	delete(bindProofMap, attemptsKey)
	return BindProofStatusOK
}

func deleteBindProof(kind, scope string) {
	if RedisEnabled && RDB != nil {
		ctx := context.Background()
		_ = RDB.Del(ctx, bindProofCodeKey(kind, scope), bindProofAttemptsKey(kind, scope)).Err()
		return
	}
	bindProofMutex.Lock()
	defer bindProofMutex.Unlock()
	delete(bindProofMap, bindProofCodeKey(kind, scope))
	delete(bindProofMap, bindProofAttemptsKey(kind, scope))
}

// BindProofResendAllowed reports whether a new proof may be issued for this
// account+address right now, and records the attempt when it is.
func BindProofResendAllowed(scope string) bool {
	if RedisEnabled && RDB != nil {
		ctx := context.Background()
		ok, err := RDB.SetNX(ctx, bindProofResendKey(scope), "1", time.Duration(BindProofResendIntervalSeconds)*time.Second).Result()
		if err != nil {
			// A throttling store that cannot be read must not silently disable the
			// throttle for everyone; fail closed on the *sender* only, which the
			// caller answers as "try again shortly".
			SysLog("bind proof throttle check failed: " + err.Error())
			return false
		}
		return ok
	}
	bindProofMutex.Lock()
	defer bindProofMutex.Unlock()
	key := bindProofResendKey(scope)
	record, ok := bindProofMap[key]
	if ok && bindProofNow().Before(record.expires) {
		return false
	}
	bindProofMap[key] = bindProofRecord{
		expires: bindProofNow().Add(time.Duration(BindProofResendIntervalSeconds) * time.Second),
	}
	return true
}

// --- shared store for the flow token -----------------------------------------

// StoreBindFlowProof records the one-time code for an emailed bind flow, keyed by
// its token.
func StoreBindFlowProof(token string, code string) error {
	return registerBindProof(proofKindBindFlow, bindFlowScope(token), code, time.Duration(BindProofValidMinutes)*time.Minute)
}

// ConsumeBindFlowProof redeems the flow token's code exactly once.
func ConsumeBindFlowProof(token string, code string) BindProofStatus {
	return consumeBindProof(proofKindBindFlow, bindFlowScope(token), code)
}

// DeleteBindFlowProof drops a flow's proofs (after a successful bind, when the
// flow is superseded, or when delivery of the pair failed — a partially
// delivered pair must not leave a usable change request).
func DeleteBindFlowProof(token string) {
	deleteBindProof(proofKindBindFlow, bindFlowScope(token))
	deleteBindProof(proofKindBindFlowOld, bindFlowScope(token))
}

// StoreBindFlowOldProof records the code mailed to the address being replaced.
func StoreBindFlowOldProof(token string, code string) error {
	return registerBindProof(proofKindBindFlowOld, bindFlowScope(token), code, time.Duration(BindProofValidMinutes)*time.Minute)
}

// ConsumeBindFlowOldProof redeems the replacement code exactly once.
func ConsumeBindFlowOldProof(token string, code string) BindProofStatus {
	return consumeBindProof(proofKindBindFlowOld, bindFlowScope(token), code)
}

// StoreLegacyBindProof records the proof for the compatibility {email, code}
// request, scoped to the account and the address.
func StoreLegacyBindProof(userID int, email string, code string) error {
	return registerBindProof(proofKindBindLegacy, BindLegacyProofScope(userID, email), code, time.Duration(BindProofValidMinutes)*time.Minute)
}

// ConsumeLegacyBindProof redeems the compatibility proof exactly once.
func ConsumeLegacyBindProof(userID int, email string, code string) BindProofStatus {
	return consumeBindProof(proofKindBindLegacy, BindLegacyProofScope(userID, email), code)
}

// DeleteLegacyBindProof drops the compatibility proof for an account+address.
func DeleteLegacyBindProof(userID int, email string) {
	deleteBindProof(proofKindBindLegacy, BindLegacyProofScope(userID, email))
}

// --- flow metadata -----------------------------------------------------------

// bindFlowMeta is what a flow token resolves to. It is deliberately server-side
// only: the confirm request carries the token, never the address, so a caller
// cannot point a proof it holds at a different address.
type bindFlowMeta struct {
	UserId int    `json:"user_id"`
	Email  string `json:"email"`
	// CurrentEmail is the address the account held when the flow started, or ""
	// when it held none. It is what makes the replacement proof requirement
	// server-side: the client never gets to say which address is "old".
	CurrentEmail string `json:"current_email"`
	IssuedAt     int64  `json:"issued_at"`
}

// OldEmailRequired reports whether completing this flow needs a proof for the
// address it replaces.
func (m bindFlowMeta) OldEmailRequired() bool {
	return strings.TrimSpace(m.CurrentEmail) != "" &&
		NormalizeBindEmail(m.CurrentEmail) != NormalizeBindEmail(m.Email)
}

// NormalizeBindEmail is the single normalisation used for bind scoping.
func NormalizeBindEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

var (
	bindFlowMetaMutex sync.Mutex
	bindFlowMetaMap   = map[string]bindFlowMeta{}
	bindFlowMetaExp   = map[string]time.Time{}
)

func bindFlowMetaKey(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return "bindflow:meta:" + hex.EncodeToString(sum[:])
}

// StoreBindFlowMeta records (or refreshes) the account+address a flow token
// stands for.
func StoreBindFlowMeta(token string, userID int, email string, currentEmail string) error {
	if userID <= 0 || strings.TrimSpace(email) == "" {
		return errors.New("bind flow: invalid scope")
	}
	meta := bindFlowMeta{
		UserId:       userID,
		Email:        NormalizeBindEmail(email),
		CurrentEmail: NormalizeBindEmail(currentEmail),
		IssuedAt:     time.Now().Unix(),
	}
	if RedisEnabled && RDB != nil {
		payload, err := Marshal(meta)
		if err != nil {
			return err
		}
		return RDB.Set(context.Background(), bindFlowMetaKey(token), string(payload),
			time.Duration(BindProofValidMinutes)*time.Minute).Err()
	}
	bindFlowMetaMutex.Lock()
	defer bindFlowMetaMutex.Unlock()
	key := bindFlowMetaKey(token)
	bindFlowMetaMap[key] = meta
	bindFlowMetaExp[key] = time.Now().Add(time.Duration(BindProofValidMinutes) * time.Minute)
	return nil
}

// LoadBindFlowMeta resolves a live flow token, or reports that it is gone.
func LoadBindFlowMeta(token string) (bindFlowMeta, bool) {
	if strings.TrimSpace(token) == "" {
		return bindFlowMeta{}, false
	}
	if RedisEnabled && RDB != nil {
		payload, err := RDB.Get(context.Background(), bindFlowMetaKey(token)).Result()
		if err != nil {
			return bindFlowMeta{}, false
		}
		var meta bindFlowMeta
		if err := Unmarshal([]byte(payload), &meta); err != nil {
			return bindFlowMeta{}, false
		}
		return meta, meta.UserId > 0
	}
	bindFlowMetaMutex.Lock()
	defer bindFlowMetaMutex.Unlock()
	key := bindFlowMetaKey(token)
	meta, ok := bindFlowMetaMap[key]
	expiry, hasExpiry := bindFlowMetaExp[key]
	if !ok || !hasExpiry || time.Now().After(expiry) {
		delete(bindFlowMetaMap, key)
		delete(bindFlowMetaExp, key)
		return bindFlowMeta{}, false
	}
	return meta, true
}

// DeleteBindFlowMeta clears a flow token.
func DeleteBindFlowMeta(token string) {
	if strings.TrimSpace(token) == "" {
		return
	}
	if RedisEnabled && RDB != nil {
		_ = RDB.Del(context.Background(), bindFlowMetaKey(token)).Err()
		return
	}
	bindFlowMetaMutex.Lock()
	defer bindFlowMetaMutex.Unlock()
	key := bindFlowMetaKey(token)
	delete(bindFlowMetaMap, key)
	delete(bindFlowMetaExp, key)
}
