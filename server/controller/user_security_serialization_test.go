package controller

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// setupUserSecurityControllerTestDB builds on the shared user-management fixture
// and adds the tables the admin serialisation surfaces read.
func setupUserSecurityControllerTestDB(t *testing.T) *model.User {
	t.Helper()
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AffiliateRateOverride{},
		&model.AffiliateWallet{},
		&model.PasskeyCredential{},
	))

	root := &model.User{
		Username: "security-root",
		Email:    "security-root@example.com",
		AffCode:  "security-root-code",
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
		Quota:    4242,
	}
	root.SetAccessToken("root-access-token-0123456789abc")
	require.NoError(t, db.Create(root).Error)

	member := &model.User{
		Username: "security-member",
		Email:    "security-member@example.com",
		AffCode:  "security-member-code",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Quota:    17,
	}
	member.SetAccessToken("member-access-token-9876543210zyx")
	require.NoError(t, db.Create(member).Error)
	return root
}

func assertNoAccessTokenLeak(t *testing.T, body string, tokens ...string) {
	t.Helper()
	require.NotContains(t, body, "access_token", "serialized response must not carry the access_token field")
	for _, token := range tokens {
		require.NotContains(t, body, token, "serialized response must not carry the token value")
	}
}

// TestAdminUserListSurfacesNeverSerializeAccessToken is the regression for
// GHSA-6x2c-phff-wx57: the user list / search / detail surfaces embed model.User,
// so the access token used to travel with every admin page load.
func TestAdminUserListSurfacesNeverSerializeAccessToken(t *testing.T) {
	root := setupUserSecurityControllerTestDB(t)
	tokens := []string{"root-access-token-0123456789abc", "member-access-token-9876543210zyx"}

	t.Run("GET /api/user (list)", func(t *testing.T) {
		ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/?p=1&page_size=10", nil, root.Id)
		ctx.Set("role", common.RoleRootUser)
		GetAllUsers(ctx)

		require.Equal(t, http.StatusOK, recorder.Code)
		body := recorder.Body.String()
		assertNoAccessTokenLeak(t, body, tokens...)
		// The endpoint must still work: both users, their wallets and the
		// nested market view survive the scrub.
		require.Contains(t, body, "security-root")
		require.Contains(t, body, "security-member")
		require.Contains(t, body, "domestic_wallet")
		require.Contains(t, body, "\"quota\":4242")
	})

	t.Run("GET /api/user/search", func(t *testing.T) {
		ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/search?keyword=security-&p=1&page_size=10", nil, root.Id)
		ctx.Set("role", common.RoleRootUser)
		SearchUsers(ctx)

		require.Equal(t, http.StatusOK, recorder.Code)
		body := recorder.Body.String()
		assertNoAccessTokenLeak(t, body, tokens...)
		require.Contains(t, body, "security-member")
	})

	t.Run("GET /api/user/:id (detail)", func(t *testing.T) {
		ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/2", nil, root.Id)
		ctx.Params = gin.Params{{Key: "id", Value: "2"}}
		ctx.Set("role", common.RoleRootUser)
		GetUser(ctx)

		require.Equal(t, http.StatusOK, recorder.Code)
		body := recorder.Body.String()
		assertNoAccessTokenLeak(t, body, tokens...)
		require.Contains(t, body, "security-member")
		require.Contains(t, body, "affiliate_balances")
	})
}

// TestAdminUserViewSerializationDropsTokenEvenWithoutTheStructTag pins the
// model-level defence: BuildAdminUserViews must scrub the token from the
// embedded User, so a bespoke serializer cannot reintroduce the leak.
func TestAdminUserViewSerializationDropsTokenEvenWithoutTheStructTag(t *testing.T) {
	setupUserSecurityControllerTestDB(t)

	users, _, err := model.GetAllUsers(&common.PageInfo{Page: 1, PageSize: 10}, "")
	require.NoError(t, err)
	views, err := model.BuildAdminUserViews(users)
	require.NoError(t, err)
	require.NotEmpty(t, views)

	for _, view := range views {
		require.Nil(t, view.AccessToken, "admin view must not carry the access token pointer")
		require.Empty(t, view.Password, "admin view must not carry the password hash")
	}

	payload, err := common.Marshal(views)
	require.NoError(t, err)
	assertNoAccessTokenLeak(t, string(payload), "root-access-token-0123456789abc")
	require.NotContains(t, string(payload), "$2a$", "password hashes must not be serialized")
	require.Contains(t, string(payload), "\"password\":\"\"")
}

// TestAccessTokenAuthenticationStillWorks guards the other half of the fix:
// hiding the field from JSON must not break the token authentication path that
// reads the column.
func TestAccessTokenAuthenticationStillWorks(t *testing.T) {
	root := setupUserSecurityControllerTestDB(t)

	user, err := model.ValidateAccessToken("root-access-token-0123456789abc")
	require.NoError(t, err)
	require.NotNil(t, user)
	require.Equal(t, root.Id, user.Id)
	require.Equal(t, common.RoleRootUser, user.Role)

	unknown, err := model.ValidateAccessToken("not-a-real-token")
	require.NoError(t, err)
	require.Nil(t, unknown, "an unknown token must not resolve to a user")
}

// TestGenerateAccessTokenStillReturnsTokenToOwner proves the owner-scoped mint
// path is intact after AccessToken stopped being JSON-serializable.
func TestGenerateAccessTokenStillReturnsTokenToOwner(t *testing.T) {
	root := setupUserSecurityControllerTestDB(t)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/token", nil, root.Id)
	ctx.Set("role", common.RoleRootUser)
	GenerateAccessToken(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)

	var minted string
	require.NoError(t, common.Unmarshal(response.Data, &minted))
	require.NotEmpty(t, minted)

	user, err := model.ValidateAccessToken(minted)
	require.NoError(t, err)
	require.Equal(t, root.Id, user.Id)
}

// TestAdminResetPasskeyRequiresHigherRole is the regression for the passkey
// half of 0936e250: a credential reset is an account-takeover primitive, so a
// peer admin must not be able to strip a same-level or root operator's passkey.
func TestAdminResetPasskeyRequiresHigherRole(t *testing.T) {
	root := setupUserSecurityControllerTestDB(t)

	peerAdmin := &model.User{
		Username: "security-peer-admin",
		Email:    "security-peer-admin@example.com",
		AffCode:  "security-peer-admin-code",
		Role:     common.RoleAdminUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, model.DB.Create(peerAdmin).Error)

	member := &model.User{
		Username: "security-passkey-member",
		Email:    "security-passkey-member@example.com",
		AffCode:  "security-passkey-member-code",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, model.DB.Create(member).Error)

	seedPasskey := func(userId int, credentialID string) {
		t.Helper()
		require.NoError(t, model.UpsertPasskeyCredential(&model.PasskeyCredential{
			UserID:       userId,
			CredentialID: credentialID,
			PublicKey:    "cHVibGljLWtleQ==",
		}))
	}

	resetPasskey := func(actorRole int, targetId int, actorId int) tokenAPIResponse {
		ctx, recorder := newAuthenticatedContext(t, http.MethodDelete, "/api/user/"+strconv.Itoa(targetId)+"/reset_passkey", nil, actorId)
		ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(targetId)}}
		ctx.Set("role", actorRole)
		AdminResetPasskey(ctx)
		return decodeAPIResponse(t, recorder)
	}

	t.Run("peer admin cannot reset a peer admin passkey", func(t *testing.T) {
		seedPasskey(peerAdmin.Id, "cred-peer-admin")
		response := resetPasskey(common.RoleAdminUser, peerAdmin.Id, root.Id)
		require.False(t, response.Success)
		_, err := model.GetPasskeyByUserID(peerAdmin.Id)
		require.NoError(t, err, "passkey must still exist after the rejected reset")
	})

	t.Run("admin cannot reset the root passkey", func(t *testing.T) {
		seedPasskey(root.Id, "cred-root")
		response := resetPasskey(common.RoleAdminUser, root.Id, peerAdmin.Id)
		require.False(t, response.Success)
		_, err := model.GetPasskeyByUserID(root.Id)
		require.NoError(t, err, "root passkey must survive a lower-role reset attempt")
	})

	t.Run("root can reset a lower-role passkey", func(t *testing.T) {
		seedPasskey(member.Id, "cred-member")
		response := resetPasskey(common.RoleRootUser, member.Id, root.Id)
		require.True(t, response.Success, "response message: %s", response.Message)
		_, err := model.GetPasskeyByUserID(member.Id)
		require.Error(t, err, "root reset must delete the target passkey")
	})

	t.Run("admin can reset a lower-role passkey", func(t *testing.T) {
		seedPasskey(member.Id, "cred-member-2")
		response := resetPasskey(common.RoleAdminUser, member.Id, peerAdmin.Id)
		require.True(t, response.Success, "response message: %s", response.Message)
		_, err := model.GetPasskeyByUserID(member.Id)
		require.Error(t, err)
	})

	t.Run("reset without a passkey keeps the existing contract", func(t *testing.T) {
		response := resetPasskey(common.RoleRootUser, member.Id, root.Id)
		require.False(t, response.Success)
		require.True(t, strings.Contains(response.Message, "Passkey") || strings.Contains(response.Message, "passkey"),
			"unexpected message: %s", response.Message)
	})
}

// TestCanManageTargetRoleMatchesExistingSemantics locks the shared helper to
// the rule the rest of the user-management surface already used.
func TestCanManageTargetRoleMatchesExistingSemantics(t *testing.T) {
	require.True(t, canManageTargetRole(common.RoleRootUser, common.RoleRootUser))
	require.True(t, canManageTargetRole(common.RoleRootUser, common.RoleAdminUser))
	require.True(t, canManageTargetRole(common.RoleAdminUser, common.RoleCommonUser))
	require.False(t, canManageTargetRole(common.RoleAdminUser, common.RoleAdminUser))
	require.False(t, canManageTargetRole(common.RoleAdminUser, common.RoleRootUser))
	require.False(t, canManageTargetRole(common.RoleCommonUser, common.RoleCommonUser))
}
