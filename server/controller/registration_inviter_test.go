package controller

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestResolveRegistrationInviterID(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	inviter := model.User{Username: "resolve-inviter", AffCode: "RSV1", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&inviter).Error)

	id, err := resolveRegistrationInviterID("  RSV1  ")
	require.NoError(t, err)
	require.Equal(t, inviter.Id, id)

	id, err = resolveRegistrationInviterID("")
	require.NoError(t, err)
	require.Zero(t, id)

	id, err = resolveRegistrationInviterID("   ")
	require.NoError(t, err)
	require.Zero(t, id)

	id, err = resolveRegistrationInviterID("UNKNOWN")
	require.NoError(t, err)
	require.Zero(t, id, "unknown codes stay unbound")
}

func TestResolveRegistrationInviterIDReturnsLookupFailure(t *testing.T) {
	_ = setupUserManageControllerTestDB(t)
	previous := lookupUserIdByAffCode
	lookupUserIdByAffCode = func(string) (int, error) {
		return 0, errors.New("sqlite busy")
	}
	t.Cleanup(func() { lookupUserIdByAffCode = previous })

	id, err := resolveRegistrationInviterID("RSV1")
	require.Error(t, err)
	require.Zero(t, id)
	require.False(t, errors.Is(err, gorm.ErrRecordNotFound))
}

func TestSessionAffCodeIgnoresMismatchedState(t *testing.T) {
	session := keyedOAuthSession{
		values: map[interface{}]interface{}{
			"oauth_state":     "state-b",
			"aff":             "INV1",
			"oauth_aff_state": "state-a",
		},
	}
	require.Empty(t, sessionAffCode(session))

	session.values["oauth_aff_state"] = "state-b"
	require.Equal(t, "INV1", sessionAffCode(session))
}

func TestSessionStringDoesNotPanicOnUnexpectedTypes(t *testing.T) {
	session := keyedOAuthSession{
		values: map[interface{}]interface{}{
			"oauth_state": 12345,
			"aff":         []byte(" INV1 "),
		},
	}
	require.Empty(t, sessionString(session, "oauth_state"))
	require.Equal(t, " INV1 ", sessionString(session, "aff"))
	require.Equal(t, "INV1", sessionAffCode(session))
	require.Empty(t, sessionString(nil, "aff"))
}

type keyedOAuthSession struct {
	fakeOAuthSession
	values map[interface{}]interface{}
}

func (s keyedOAuthSession) Get(key interface{}) interface{} {
	if s.values == nil {
		return nil
	}
	return s.values[key]
}
