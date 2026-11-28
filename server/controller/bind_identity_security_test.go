package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/stretchr/testify/require"
)

// Account-binding identity chain regression tests.
//
// The handlers used to read `sessions.Default(c).Get("id").(int)`, which panics
// when no session exists and cannot see token-authenticated callers, and they
// redeemed a registration-purpose verification code that was never consumed.
// Everything here runs against a disposable SQLite database.

func bindTestUser(t *testing.T, username string, quota int) *model.User {
	t.Helper()
	user := &model.User{
		Username: username,
		Email:    "",
		AffCode:  username,
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Quota:    quota,
	}
	require.NoError(t, model.DB.Create(user).Error)
	return user
}

func TestEmailBindRequiresAnAuthenticatedIdentity(t *testing.T) {
	setupUserManageControllerTestDB(t)
	common.RegisterVerificationCodeWithKey("bind-anon@example.com", "123456", common.EmailBindPurpose)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": "bind-anon@example.com",
		"code":  "123456",
	}, 0)
	// No session and no authenticated user id: the handler must answer 401
	// instead of panicking on an unchecked type assertion.
	EmailBind(ctx)

	require.Equal(t, http.StatusUnauthorized, recorder.Code)

	// The code must not have been burned by the rejected request.
	require.True(t, common.ConsumeVerificationCodeWithKey("bind-anon@example.com", "123456", common.EmailBindPurpose))
}

func TestEmailBindRejectsARegistrationPurposeCode(t *testing.T) {
	setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-wrong-purpose", 500)

	common.RegisterVerificationCodeWithKey("bind-wrong-purpose@example.com", "123456", common.EmailVerificationPurpose)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": "bind-wrong-purpose@example.com",
		"code":  "123456",
	}, user.Id)
	EmailBind(ctx)

	response := decodeAPIResponse(t, recorder)
	require.False(t, response.Success)

	var refreshed model.User
	require.NoError(t, model.DB.First(&refreshed, user.Id).Error)
	require.Empty(t, refreshed.Email, "a registration code must not bind an email")

	// The registration code survives for its real use.
	require.True(t, common.VerifyCodeWithKey("bind-wrong-purpose@example.com", "123456", common.EmailVerificationPurpose))
}

func TestEmailBindConsumesTheCodeOnce(t *testing.T) {
	setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-once", 900)
	require.NoError(t, common.StoreLegacyBindProof(user.Id, "bind-once@example.com", "123456"))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": "bind-once@example.com",
		"code":  "123456",
	}, user.Id)
	EmailBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	var refreshed model.User
	require.NoError(t, model.DB.First(&refreshed, user.Id).Error)
	require.Equal(t, "bind-once@example.com", refreshed.Email)
	require.Equal(t, 900, refreshed.Quota, "binding must not touch quota")

	// The same code cannot be replayed onto another account.
	other := bindTestUser(t, "bind-once-other", 100)
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": "bind-once@example.com",
		"code":  "123456",
	}, other.Id)
	EmailBind(ctx)
	require.False(t, decodeAPIResponse(t, recorder).Success)

	var otherRefreshed model.User
	require.NoError(t, model.DB.First(&otherRefreshed, other.Id).Error)
	require.Empty(t, otherRefreshed.Email)
}

func TestEmailBindRejectsAnAddressHeldByAnotherAccount(t *testing.T) {
	setupUserManageControllerTestDB(t)
	holder := bindTestUser(t, "bind-holder", 10)
	holder.Email = "taken@example.com"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", holder.Id).Update("email", holder.Email).Error)

	attacker := bindTestUser(t, "bind-attacker", 10)
	const address = "taken@example.com"
	// The attacker holds a genuine, unused, account-scoped code for the taken
	// address. The handler must still refuse on the uniqueness check.
	attackerCode := "111111"
	require.NoError(t, common.StoreLegacyBindProof(attacker.Id, address, attackerCode))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": address,
		"code":  attackerCode,
	}, attacker.Id)
	EmailBind(ctx)
	require.False(t, decodeAPIResponse(t, recorder).Success)

	var refreshed model.User
	require.NoError(t, model.DB.First(&refreshed, attacker.Id).Error)
	require.Empty(t, refreshed.Email)
}

// TestEmailBindRejectsAnotherAccountsCode is the user-binding regression: a
// code minted for account A must not be redeemable by account B, even for the
// same address.
func TestEmailBindRejectsAnotherAccountsCode(t *testing.T) {
	setupUserManageControllerTestDB(t)
	first := bindTestUser(t, "bind-code-owner", 10)
	second := bindTestUser(t, "bind-code-thief", 10)

	const address = "bind-scoped@example.com"
	const code = "abcdef"
	require.NoError(t, common.StoreLegacyBindProof(first.Id, address, code))

	// Account B presents A's code.
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": address,
		"code":  code,
	}, second.Id)
	EmailBind(ctx)
	require.False(t, decodeAPIResponse(t, recorder).Success)

	var thief model.User
	require.NoError(t, model.DB.First(&thief, second.Id).Error)
	require.Empty(t, thief.Email)

	// The rejected attempt must not have consumed the owner's code.
	require.Equal(t, common.BindProofStatusOK, common.ConsumeLegacyBindProof(first.Id, address, code),
		"another account's failed attempt must not burn the owner's code")

	// And the owner can still use it.
	require.NoError(t, common.StoreLegacyBindProof(first.Id, address, code))
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": address,
		"code":  code,
	}, first.Id)
	EmailBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)
}

func TestEmailBindConcurrentSameAddressBindsExactlyOnce(t *testing.T) {
	setupUserManageControllerTestDB(t)
	first := bindTestUser(t, "bind-race-a", 10)
	second := bindTestUser(t, "bind-race-b", 10)

	const address = "bind-race@example.com"
	// Two genuinely independent authorizations: each account holds its own
	// valid, unused code for the same address. (Registering two codes under one
	// address key would overwrite the first and prove nothing.)
	codes := []string{"aaaaaa", "bbbbbb"}
	targets := []*model.User{first, second}
	for i, code := range codes {
		require.NoError(t, common.StoreLegacyBindProof(targets[i].Id, address, code))
	}

	var wg sync.WaitGroup
	results := make([]bool, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
				"email": address,
				"code":  codes[index],
			}, targets[index].Id)
			EmailBind(ctx)
			results[index] = decodeAPIResponse(t, recorder).Success
		}(i)
	}
	wg.Wait()

	successes := 0
	for _, ok := range results {
		if ok {
			successes++
		}
	}
	require.Equal(t, 1, successes, "concurrent binds of one address must have exactly one winner")

	var holders int64
	require.NoError(t, model.DB.Model(&model.User{}).Where("email = ?", address).Count(&holders).Error)
	require.EqualValues(t, 1, holders, "the address must be bound to exactly one account")
}

func TestEmailBindRejectsAnInvalidAddress(t *testing.T) {
	setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-invalid", 10)
	require.NoError(t, common.StoreLegacyBindProof(user.Id, "not-an-email", "123456"))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": "not-an-email",
		"code":  "123456",
	}, user.Id)
	EmailBind(ctx)
	require.False(t, decodeAPIResponse(t, recorder).Success)

	var refreshed model.User
	require.NoError(t, model.DB.First(&refreshed, user.Id).Error)
	require.Empty(t, refreshed.Email)
}

// TestWeChatBindRequiresAnAuthenticatedIdentity drives the handler past the
// upstream code exchange so the identity guard is actually reached. The previous
// version stopped at the failed exchange and never exercised it.
func TestWeChatBindRequiresAnAuthenticatedIdentity(t *testing.T) {
	setupUserManageControllerTestDB(t)

	previousEnabled := common.WeChatAuthEnabled
	common.WeChatAuthEnabled = true
	previousExchange := getWeChatIdByCode
	getWeChatIdByCode = func(string) (string, error) { return "wx-fresh-open-id", nil }
	t.Cleanup(func() {
		common.WeChatAuthEnabled = previousEnabled
		getWeChatIdByCode = previousExchange
	})

	// No verified identity: the handler must refuse before touching the model.
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/wechat/bind", map[string]any{
		"code": "valid-looking-code",
	}, 0)
	WeChatBind(ctx)

	require.Equal(t, http.StatusUnauthorized, recorder.Code,
		"the identity guard must be reached and must refuse")

	var persisted int64
	require.NoError(t, model.DB.Model(&model.User{}).Where("wechat_id = ?", "wx-fresh-open-id").Count(&persisted).Error)
	require.Zero(t, persisted, "nothing may be written for an unauthenticated caller")

	// Same handler, now with a verified identity: the bind succeeds.
	member := bindTestUser(t, "wechat-bound-member", 10)
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/oauth/wechat/bind", map[string]any{
		"code": "valid-looking-code",
	}, member.Id)
	WeChatBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	var refreshed model.User
	require.NoError(t, model.DB.First(&refreshed, member.Id).Error)
	require.Equal(t, "wx-fresh-open-id", refreshed.WeChatId)
}

// TestBindVerificationKeyIsAccountScoped pins the keying rule the whole bind
// flow depends on: the same address yields different keys per account, and case
// or surrounding whitespace cannot be used to sidestep it.
func TestBindVerificationKeyIsAccountScoped(t *testing.T) {
	require.NotEqual(t,
		common.BindVerificationKey(1, "same@example.com"),
		common.BindVerificationKey(2, "same@example.com"),
		"the same address must not share a key across accounts")
	require.Equal(t,
		common.BindVerificationKey(7, "Same@Example.com"),
		common.BindVerificationKey(7, "  same@example.com  "),
		"case and surrounding whitespace are normalised")

	// A registration code and a bind code never collide.
	require.NotEqual(t,
		common.BindVerificationKey(7, "same@example.com"),
		"same@example.com",
		"the bind key must not be the bare address used by the registration flow")
}

// TestAnonymousVerificationSenderCannotMintABindCode: the public registration
// sender must keep issuing registration-purpose codes only, so a caller cannot
// obtain a bind credential (or redeem one) from the unauthenticated route.
//
// Checked at the source level because driving it end to end would send real
// mail; the property is a single, stable call site.
func TestAnonymousVerificationSenderCannotMintABindCode(t *testing.T) {
	body := readFunctionSource(t, "misc.go", "SendEmailVerification")

	require.Contains(t, body, "common.RegisterVerificationCodeWithKey(email, code, common.EmailVerificationPurpose)",
		"the anonymous sender must register registration-purpose codes only")
	require.NotContains(t, body, "EmailBindPurpose",
		"the anonymous sender must not be able to mint a bind code")
	require.NotContains(t, body, "purpose",
		"no query parameter may steer the anonymous sender's purpose")

	// The bind sender is the account-scoped one: it mints through the shared
	// proof store, which scopes every record by account + normalised address
	// (common.BindLegacyProofScope), and it is mounted behind UserAuth.
	bindBody := readFunctionSource(t, "user.go", "SendEmailBindVerification")
	require.Contains(t, bindBody, "issueEmailBindProof(c, userId, email, \"\", currentEmail)")
	require.Contains(t, bindBody, "common.BindLegacyProofScope(userId, email)")
	require.NotContains(t, bindBody, "EmailVerificationPurpose")
}

func TestBindUserEmailRejectsDuplicateEvenWithoutTheHandlerCheck(t *testing.T) {
	setupUserManageControllerTestDB(t)
	holder := bindTestUser(t, "model-bind-holder", 5)
	require.NoError(t, model.BindUserEmail(holder.Id, "model-taken@example.com"))

	other := bindTestUser(t, "model-bind-other", 5)
	err := model.BindUserEmail(other.Id, "model-taken@example.com")
	require.ErrorIs(t, err, model.ErrEmailAlreadyBound)

	var refreshed model.User
	require.NoError(t, model.DB.First(&refreshed, other.Id).Error)
	require.Empty(t, refreshed.Email)
	require.Equal(t, 5, refreshed.Quota)
}

// TestBindUserEmailDoesNotRewriteOtherColumns pins the narrow-write contract:
// the binding path must not carry unrelated columns (quota in particular) into
// the row or the cache.
func TestBindUserEmailDoesNotRewriteOtherColumns(t *testing.T) {
	setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "model-bind-narrow", 4321)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Updates(map[string]any{
		"used_quota":    77,
		"request_count": 9,
		"group":         "vip",
	}).Error)

	require.NoError(t, model.BindUserEmail(user.Id, "model-narrow@example.com"))

	var refreshed model.User
	require.NoError(t, model.DB.First(&refreshed, user.Id).Error)
	require.Equal(t, "model-narrow@example.com", refreshed.Email)
	require.Equal(t, 4321, refreshed.Quota)
	require.Equal(t, 77, refreshed.UsedQuota)
	require.Equal(t, 9, refreshed.RequestCount)
	require.Equal(t, "vip", refreshed.Group)
}

func TestBindUserWeChatIdRejectsDuplicate(t *testing.T) {
	setupUserManageControllerTestDB(t)
	holder := bindTestUser(t, "wechat-holder", 5)
	require.NoError(t, model.BindUserWeChatId(holder.Id, "wx-open-id-1"))

	other := bindTestUser(t, "wechat-other", 5)
	require.Error(t, model.BindUserWeChatId(other.Id, "wx-open-id-1"))

	var refreshed model.User
	require.NoError(t, model.DB.First(&refreshed, other.Id).Error)
	require.Empty(t, refreshed.WeChatId)
	require.Equal(t, 5, refreshed.Quota)

	// Sanity: the helper is idempotent for the same holder.
	require.NoError(t, model.BindUserWeChatId(holder.Id, "wx-open-id-1"))
	var holderRefreshed model.User
	require.NoError(t, model.DB.First(&holderRefreshed, holder.Id).Error)
	require.Equal(t, "wx-open-id-1", holderRefreshed.WeChatId)
	require.True(t, strings.HasPrefix(fmt.Sprint(holderRefreshed.Id), ""))
}

// decodeEmailBindResponse reads the raw body so the flow-control flags
// (old_email_required / expired) can be asserted, not just success/message.
func decodeEmailBindResponse(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var response map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response
}

// Replacing a bound address must prove control of the address being replaced.
// Minting a code for the new address alone is NOT sufficient, and the refusal is
// a controlled upgrade answer rather than a silent change.
func TestEmailBindChangeRequiresProofOfTheCurrentAddress(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-replace-guard", 10)
	user.Email = "current-address@example.com"
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("email", user.Email).Error)

	const next = "next-address@example.com"
	require.NoError(t, common.StoreLegacyBindProof(user.Id, next, "222222"))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": next,
		"code":  "222222",
	}, user.Id)
	EmailBind(ctx)

	body := decodeEmailBindResponse(t, recorder)
	require.Equal(t, false, body["success"], "a change without the current-address proof must be refused")
	require.Equal(t, true, body["old_email_required"], "the answer must say what is missing")

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, "current-address@example.com", refreshed.Email, "a refused change must not move the address")

	// And the refused attempt must not have reserved the new address.
	other := bindTestUser(t, "bind-replace-other", 10)
	require.NoError(t, model.BindUserEmail(other.Id, next),
		"a refused change must leave the target address free")
}

// With a proof for both addresses the change goes through, and the superseded
// address stops being reserved.
func TestEmailBindChangeSucceedsWithBothProofs(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-replace-ok", 10)
	user.Email = "old-mailbox@example.com"
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("email", user.Email).Error)
	require.NoError(t, model.BindUserEmail(user.Id, "old-mailbox@example.com"))

	const next = "new-mailbox@example.com"
	require.NoError(t, common.StoreLegacyBindProof(user.Id, next, "333333"))
	require.NoError(t, common.StoreLegacyBindProof(user.Id, "old-mailbox@example.com", "444444"))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email":    next,
		"code":     "333333",
		"old_code": "444444",
	}, user.Id)
	EmailBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, next, refreshed.Email)

	// The old address is genuinely free again; the new one is reserved.
	other := bindTestUser(t, "bind-replace-reuse", 10)
	require.NoError(t, model.BindUserEmail(other.Id, "old-mailbox@example.com"))
	third := bindTestUser(t, "bind-replace-taken", 10)
	require.ErrorIs(t, model.BindUserEmail(third.Id, next), model.ErrEmailAlreadyBound)
}

// A wrong or another account's replacement proof is refused the same way.
func TestEmailBindChangeRejectsAWrongReplacementProof(t *testing.T) {
	setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-replace-wrong", 10)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).
		Update("email", "guard-mailbox@example.com").Error)

	const next = "guard-next@example.com"
	require.NoError(t, common.StoreLegacyBindProof(user.Id, next, "555555"))
	// A genuine proof for the CURRENT address, but minted for another account.
	other := bindTestUser(t, "bind-replace-thief", 10)
	require.NoError(t, common.StoreLegacyBindProof(other.Id, "guard-mailbox@example.com", "666666"))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email":    next,
		"code":     "555555",
		"old_code": "666666",
	}, user.Id)
	EmailBind(ctx)
	body := decodeEmailBindResponse(t, recorder)
	require.Equal(t, false, body["success"])
	require.Equal(t, true, body["old_email_required"])

	var refreshed model.User
	require.NoError(t, model.DB.First(&refreshed, user.Id).Error)
	require.Equal(t, "guard-mailbox@example.com", refreshed.Email)
}

// The first bind has no address to replace, so no replacement proof is needed.
func TestEmailBindFirstBindNeedsNoOldCode(t *testing.T) {
	setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-first", 10)

	require.NoError(t, common.StoreLegacyBindProof(user.Id, "first-address@example.com", "777777"))
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": "first-address@example.com",
		"code":  "777777",
	}, user.Id)
	EmailBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)
}

// The flow token path carries the same requirement, and accepts the upstream
// field name (new_code). A flow token belonging to another account is refused.
func TestEmailBindFlowRequiresTheReplacementCode(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-flow-replace", 10)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).
		Update("email", "flow-current@example.com").Error)

	const next = "flow-next@example.com"
	const token = "flow-token-replace-1"
	require.NoError(t, common.StoreBindFlowMeta(token, user.Id, next, "flow-current@example.com"))
	require.NoError(t, common.StoreBindFlowProof(token, "888888"))

	// Missing replacement code: controlled refusal, and the new-address proof is
	// deliberately left unconsumed so the user can retry with the pair.
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"flow_token": token,
		"new_code":   "888888",
	}, user.Id)
	EmailBind(ctx)
	body := decodeEmailBindResponse(t, recorder)
	require.Equal(t, false, body["success"])
	require.Equal(t, true, body["old_email_required"])

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, "flow-current@example.com", refreshed.Email)

	// Another account cannot use this flow token, even with the right code.
	thief := bindTestUser(t, "bind-flow-thief", 10)
	require.NoError(t, common.StoreBindFlowOldProof(token, "999999"))
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"flow_token": token,
		"new_code":   "888888",
		"old_code":   "999999",
	}, thief.Id)
	EmailBind(ctx)
	require.False(t, decodeAPIResponse(t, recorder).Success)

	var thiefRow model.User
	require.NoError(t, db.First(&thiefRow, thief.Id).Error)
	require.Empty(t, thiefRow.Email)

	// The owner completes it with both codes.
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"flow_token": token,
		"new_code":   "888888",
		"old_code":   "999999",
	}, user.Id)
	EmailBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, next, refreshed.Email)
}

// A flow issues exactly one exchangeable proof, and it is the code that was
// emailed. `start` must not additionally mint a compatibility-scoped code: that
// code is never delivered, and storing it would overwrite a compatibility code the
// user is still holding (see the store-level control in common/bind_proof_test.go).
func TestStartEmailBindFlowMintsExactlyOneProof(t *testing.T) {
	body := readFunctionSource(t, "user.go", "StartEmailBindFlow")
	require.NotContains(t, body, "StoreLegacyBindProof",
		"start must not mint a second, compatibility-scoped proof")
	require.NotContains(t, body, "RegisterVerificationCodeWithKey")
	// The one proof it does mint goes through the flow scope, and the replacement
	// code is added only when an address is actually being replaced.
	require.Contains(t, body, "issueEmailBindProof(c, userId, email, flowToken, currentEmail)")
}

// seedEmailBindFlow builds the server-side state a completed `start` would leave:
// the flow's own record of the target and of the address it is replacing, plus the
// two proofs that were mailed.
func seedEmailBindFlow(t *testing.T, userID int, token, target, current, newCode, oldCode string) {
	t.Helper()
	require.NoError(t, common.StoreBindFlowMeta(token, userID, target, current))
	require.NoError(t, common.StoreBindFlowProof(token, newCode))
	if oldCode != "" {
		require.NoError(t, common.StoreBindFlowOldProof(token, oldCode))
	}
}

// The stale-flow case: two flows are started while the account holds O. The first
// completes O -> A. The second was issued against O, so the code mailed to O proves
// an address the account no longer holds and must NOT be usable to move A -> B.
func TestEmailBindRejectsAStaleFlowAfterTheAddressChanged(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-stale-flow", 10)
	const original = "stale-original@example.com"
	const first = "stale-first@example.com"
	const second = "stale-second@example.com"
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("email", original).Error)
	require.NoError(t, model.BindUserEmail(user.Id, original))

	const tokenOne = "stale-flow-one"
	const tokenTwo = "stale-flow-two"
	seedEmailBindFlow(t, user.Id, tokenOne, first, original, "111111", "222222")
	seedEmailBindFlow(t, user.Id, tokenTwo, second, original, "333333", "444444")

	// The first flow completes normally.
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"flow_token": tokenOne,
		"new_code":   "111111",
		"old_code":   "222222",
	}, user.Id)
	EmailBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success, "the first flow must complete")

	var afterFirst model.User
	require.NoError(t, db.First(&afterFirst, user.Id).Error)
	require.Equal(t, first, afterFirst.Email)

	// The second flow's replacement code was mailed to the ORIGINAL address, which
	// is no longer being replaced.
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"flow_token": tokenTwo,
		"new_code":   "333333",
		"old_code":   "444444",
	}, user.Id)
	EmailBind(ctx)
	body := decodeEmailBindResponse(t, recorder)
	require.Equal(t, false, body["success"], "a stale flow must be refused even with both of its codes")
	require.Equal(t, true, body["expired"], "the answer must tell the client to start again")

	var afterSecond model.User
	require.NoError(t, db.First(&afterSecond, user.Id).Error)
	require.Equal(t, first, afterSecond.Email, "a refused stale flow must not move the address")

	// The refused flow must not have left the second target claimed.
	other := bindTestUser(t, "bind-stale-other", 10)
	require.NoError(t, model.BindUserEmail(other.Id, second))
}

// Concurrently offering two flows that were both issued against the same previous
// address: at most one may move the account, and the loser must not orphan its
// target.
func TestEmailBindConcurrentStaleFlowsMoveAtMostOnce(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-stale-race", 10)
	const original = "race-original@example.com"
	const left = "race-left@example.com"
	const right = "race-right@example.com"
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("email", original).Error)
	require.NoError(t, model.BindUserEmail(user.Id, original))

	const tokenLeft = "race-flow-left"
	const tokenRight = "race-flow-right"
	seedEmailBindFlow(t, user.Id, tokenLeft, left, original, "555555", "666666")
	seedEmailBindFlow(t, user.Id, tokenRight, right, original, "777777", "888888")

	var wg sync.WaitGroup
	results := make([]bool, 2)
	for i, job := range []struct{ token, newCode, oldCode string }{
		{tokenLeft, "555555", "666666"},
		{tokenRight, "777777", "888888"},
	} {
		wg.Add(1)
		go func(index int, token, newCode, oldCode string) {
			defer wg.Done()
			ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
				"flow_token": token,
				"new_code":   newCode,
				"old_code":   oldCode,
			}, user.Id)
			EmailBind(ctx)
			results[index] = decodeAPIResponse(t, recorder).Success
		}(i, job.token, job.newCode, job.oldCode)
	}
	wg.Wait()

	successes := 0
	for _, ok := range results {
		if ok {
			successes++
		}
	}
	require.Equal(t, 1, successes, "only one flow may move the account; results=%v", results)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Contains(t, []string{left, right, original}, refreshed.Email)

	// The value it did NOT keep must be free for another account.
	notKept := left
	if strings.EqualFold(refreshed.Email, left) {
		notKept = right
	}
	other := bindTestUser(t, "bind-stale-race-other", 10)
	require.NoError(t, model.BindUserEmail(other.Id, notKept),
		"the flow that lost must not leave its target reserved")
}

// The compatibility path binds its proof to the address too: a code scoped to an
// address the account no longer holds does not move it.
func TestEmailBindCompatibilityProofIsBoundToTheReplacedAddress(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-legacy-scope", 10)
	const original = "legacy-scope-original@example.com"
	const moved = "legacy-scope-moved@example.com"
	const target = "legacy-scope-target@example.com"
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("email", original).Error)
	require.NoError(t, model.BindUserEmail(user.Id, original))

	// The user moves to `moved` legitimately, proving the address being replaced.
	require.NoError(t, common.StoreLegacyBindProof(user.Id, moved, "aaaaaa"))
	require.NoError(t, common.StoreLegacyBindProof(user.Id, original, "bbbbbb"))
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email":    moved,
		"code":     "aaaaaa",
		"old_code": "bbbbbb",
	}, user.Id)
	EmailBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	// Now try to move again with a fresh proof for the NEW address but the OLD
	// address's proof, which proves the wrong mailbox.
	require.NoError(t, common.StoreLegacyBindProof(user.Id, target, "cccccc"))
	require.NoError(t, common.StoreLegacyBindProof(user.Id, original, "dddddd"))
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email":    target,
		"code":     "cccccc",
		"old_code": "dddddd",
	}, user.Id)
	EmailBind(ctx)
	body := decodeEmailBindResponse(t, recorder)
	require.Equal(t, false, body["success"])
	require.Equal(t, true, body["old_email_required"])

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, moved, refreshed.Email, "the proof for the wrong mailbox must not move the address")
}

// First bind, same-address re-verification and a normal change all keep working.
func TestEmailBindNormalCasesStillWorkAfterTheCas(t *testing.T) {
	db := setupUserManageControllerTestDB(t)

	// first bind
	fresh := bindTestUser(t, "cas-first", 10)
	require.NoError(t, common.StoreLegacyBindProof(fresh.Id, "cas-first@example.com", "111111"))
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": "cas-first@example.com",
		"code":  "111111",
	}, fresh.Id)
	EmailBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success, "a first bind needs no replacement code")

	// same address again
	require.NoError(t, common.StoreLegacyBindProof(fresh.Id, "cas-first@example.com", "222222"))
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email": "cas-first@example.com",
		"code":  "222222",
	}, fresh.Id)
	EmailBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success, "re-verifying the address already held must stay possible")

	// normal change, with the proof for the address being replaced
	require.NoError(t, common.StoreLegacyBindProof(fresh.Id, "cas-second@example.com", "333333"))
	require.NoError(t, common.StoreLegacyBindProof(fresh.Id, "cas-first@example.com", "444444"))
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/oauth/email/bind", map[string]any{
		"email":    "cas-second@example.com",
		"code":     "333333",
		"old_code": "444444",
	}, fresh.Id)
	EmailBind(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success, "a normal replacement with both proofs must work")

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, fresh.Id).Error)
	require.Equal(t, "cas-second@example.com", refreshed.Email)
}

// A resend for a flow whose address has since changed must be refused rather than
// re-pointing the flow at the new address.
func TestEmailBindResendRefusesAStaleFlow(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := bindTestUser(t, "bind-resend-stale", 10)
	const original = "resend-original@example.com"
	const moved = "resend-moved@example.com"
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("email", original).Error)

	const token = "resend-stale-token"
	seedEmailBindFlow(t, user.Id, token, "resend-target@example.com", original, "121212", "131313")

	// The account moves elsewhere first.
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("email", moved).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/email/bind/resend", map[string]any{
		"flow_token": token,
	}, user.Id)
	ResendEmailBindProof(ctx)
	body := decodeEmailBindResponse(t, recorder)
	require.Equal(t, false, body["success"], "a resend must not re-point a stale flow")
	require.Equal(t, true, body["expired"])
}
