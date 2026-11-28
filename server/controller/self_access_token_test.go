package controller

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/stretchr/testify/require"
)

// The owner needs to read back a system-management token they already hold.
//
// Minting one on every read rotates the credential and silently invalidates any
// client already configured with it, so the read path must be separate from the
// mint path — while the admin list/search/detail surfaces must still never
// expose the token (model.User.AccessToken is json:"-").

type selfTokenPayload struct {
	AccessToken string `json:"access_token"`
}

func selfTokenResponse(t *testing.T, body []byte) selfTokenPayload {
	t.Helper()
	var envelope struct {
		Success bool             `json:"success"`
		Data    selfTokenPayload `json:"data"`
	}
	require.NoError(t, common.Unmarshal(body, &envelope))
	require.True(t, envelope.Success)
	return envelope.Data
}

func TestSelfTokenReadDoesNotRotate(t *testing.T) {
	setupUserSecurityControllerTestDB(t)

	owner, err := model.GetUserById(1, true)
	require.NoError(t, err)
	require.NotEmpty(t, owner.GetAccessToken(), "precondition: the owner already holds a token")
	before := owner.GetAccessToken()

	for i := 0; i < 3; i++ {
		ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/token/self", nil, owner.Id)
		ctx.Set("role", common.RoleRootUser)
		GetSelfAccessToken(ctx)

		require.Equal(t, http.StatusOK, recorder.Code)
		require.Equal(t, before, selfTokenResponse(t, recorder.Body.Bytes()).AccessToken,
			"repeated reads must return the same token (open #%d)", i+1)
	}

	persisted, err := model.GetUserById(owner.Id, true)
	require.NoError(t, err)
	require.Equal(t, before, persisted.GetAccessToken(), "the stored token must be unchanged")
}

func TestSelfTokenReadReturnsEmptyForTokenlessAccount(t *testing.T) {
	root := setupUserSecurityControllerTestDB(t)
	tokenless := &model.User{
		Username: "tokenless",
		Email:    "tokenless@example.com",
		AffCode:  "tokenless-code",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, model.DB.Create(tokenless).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/token/self", nil, tokenless.Id)
	GetSelfAccessToken(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Empty(t, selfTokenResponse(t, recorder.Body.Bytes()).AccessToken,
		"a tokenless account must get an empty read, not a freshly minted token")

	// The explicit mint path still works, and the next read returns it.
	ctx, recorder = newAuthenticatedContext(t, http.MethodGet, "/api/user/token", nil, tokenless.Id)
	ctx.Set("role", common.RoleCommonUser)
	GenerateAccessToken(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	minted := decodeAPIResponse(t, recorder)
	require.True(t, minted.Success)
	var mintedToken string
	require.NoError(t, common.Unmarshal(minted.Data, &mintedToken))
	require.NotEmpty(t, mintedToken)

	ctx, recorder = newAuthenticatedContext(t, http.MethodGet, "/api/user/token/self", nil, tokenless.Id)
	GetSelfAccessToken(ctx)
	require.Equal(t, mintedToken, selfTokenResponse(t, recorder.Body.Bytes()).AccessToken)

	require.NotEmpty(t, root.GetAccessToken())
}

func TestSelfTokenReadOnlyReturnsTheCallersOwnToken(t *testing.T) {
	root := setupUserSecurityControllerTestDB(t)

	other := &model.User{
		Username: "other-token-holder",
		Email:    "other-token@example.com",
		AffCode:  "other-token-code",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	other.SetAccessToken("other-access-token-value")
	require.NoError(t, model.DB.Create(other).Error)

	// An administrator reading "their" token gets their own, never the target's.
	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/token/self?id="+strconv.Itoa(other.Id), nil, root.Id)
	ctx.Set("role", common.RoleRootUser)
	GetSelfAccessToken(ctx)
	require.Equal(t, root.GetAccessToken(), selfTokenResponse(t, recorder.Body.Bytes()).AccessToken,
		"the endpoint takes no target and must ignore any id parameter")

	// The target reads their own.
	ctx, recorder = newAuthenticatedContext(t, http.MethodGet, "/api/user/token/self", nil, other.Id)
	ctx.Set("role", common.RoleCommonUser)
	GetSelfAccessToken(ctx)
	require.Equal(t, "other-access-token-value", selfTokenResponse(t, recorder.Body.Bytes()).AccessToken)

	// And a caller with no identity is refused.
	ctx, recorder = newAuthenticatedContext(t, http.MethodGet, "/api/user/token/self", nil, 0)
	GetSelfAccessToken(ctx)
	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}

// TestSelfTokenReadIsNotTheAdminSerialization: the read-only endpoint returns
// only the caller's own token object, while the admin list must stay clean.
func TestSelfTokenReadIsNotTheAdminSerialization(t *testing.T) {
	root := setupUserSecurityControllerTestDB(t)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/?p=1&page_size=10", nil, root.Id)
	ctx.Set("role", common.RoleRootUser)
	GetAllUsers(ctx)
	require.NotContains(t, recorder.Body.String(), root.GetAccessToken())
	require.NotContains(t, recorder.Body.String(), "access_token")
}
