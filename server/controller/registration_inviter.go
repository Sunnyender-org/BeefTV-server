package controller

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"gorm.io/gorm"
)

var lookupUserIdByAffCode = model.GetUserIdByAffCode

func normalizeAffCode(affCode string) string {
	return strings.TrimSpace(affCode)
}

func sessionString(session sessions.Session, key string) string {
	if session == nil {
		return ""
	}
	switch value := session.Get(key).(type) {
	case string:
		return value
	case []byte:
		return string(value)
	default:
		return ""
	}
}

func sessionAffCode(session sessions.Session) string {
	affCode := normalizeAffCode(sessionString(session, "aff"))
	if affCode == "" {
		return ""
	}
	state := sessionString(session, "oauth_state")
	affState := sessionString(session, "oauth_aff_state")
	if affState != "" && state != "" && affState != state {
		return ""
	}
	return affCode
}

func resolveRegistrationInviterID(affCode string) (int, error) {
	affCode = normalizeAffCode(affCode)
	if affCode == "" {
		return 0, nil
	}
	id, err := lookupUserIdByAffCode(affCode)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	return id, nil
}
