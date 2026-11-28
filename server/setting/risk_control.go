package setting

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const (
	RiskControlModeOff     = "off"
	RiskControlModeShadow  = "shadow"
	RiskControlModeEnforce = "enforce"

	DefaultRiskControlOpenAIModerationActionMinScore = 0.8

	// Only these moderation categories may drive review or account actions.
	// Coding and agent traffic routinely trips violence/harassment/illicit at
	// low confidence, so those stay log-only unless an operator opts in.
	DefaultRiskControlOpenAIModerationActionCategories = "sexual,sexual/minors,self-harm,self-harm/intent,self-harm/instructions,illicit/violent"
)

var RiskControlEnabled = false
var RiskControlMode = RiskControlModeOff
var RiskControlOpenAISafetyIdentifierMode = RiskControlModeOff
var RiskControlOpenAIModerationMode = RiskControlModeOff
var RiskControlOpenAIModerationBaseURL = "https://api.openai.com"
var RiskControlOpenAIModerationAPIKey = ""
var RiskControlOpenAIModerationModel = "omni-moderation-latest"
var RiskControlOpenAIModerationTimeoutMs = 2000
var RiskControlOpenAIModerationUserCooldownSeconds = 3600
var RiskControlOpenAIModerationActionMinScore = DefaultRiskControlOpenAIModerationActionMinScore
var RiskControlOpenAIModerationActionCategories = DefaultRiskControlOpenAIModerationActionCategories
var RiskControlAutoUserDisableMode = RiskControlModeOff
var RiskControlUserWhitelist = ""
var RiskControlSecretVersion = "v1"
var RiskControlSecret = ""
var RiskControlFailOpen = true
var RiskControlEventRetentionDays = 90
var RiskControlContactQQ = "1366283741"

func NormalizeRiskControlMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case RiskControlModeShadow:
		return RiskControlModeShadow
	case RiskControlModeEnforce:
		return RiskControlModeEnforce
	default:
		return RiskControlModeOff
	}
}

func IsRiskModeEnabled(mode string) bool {
	return NormalizeRiskControlMode(mode) != RiskControlModeOff
}

func EffectiveOpenAISafetyIdentifierMode() string {
	if !RiskControlEnabled {
		return RiskControlModeOff
	}
	if strings.TrimSpace(RiskControlOpenAISafetyIdentifierMode) == "" {
		return RiskControlModeOff
	}
	return NormalizeRiskControlMode(RiskControlOpenAISafetyIdentifierMode)
}

func EffectiveOpenAIModerationMode() string {
	if !RiskControlEnabled {
		return RiskControlModeOff
	}
	if IsRiskModeEnabled(RiskControlOpenAIModerationMode) {
		return NormalizeRiskControlMode(RiskControlOpenAIModerationMode)
	}
	return NormalizeRiskControlMode(RiskControlMode)
}

func EffectiveRiskControlAutoUserDisableMode() string {
	if !RiskControlEnabled {
		return RiskControlModeOff
	}
	return NormalizeRiskControlMode(RiskControlAutoUserDisableMode)
}

func ParseRiskControlUserWhitelist(value string) (map[int]struct{}, error) {
	result := map[int]struct{}{}
	if strings.TrimSpace(value) == "" {
		return result, nil
	}
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == '，' || r == ';' || r == '；'
	})
	for _, raw := range parts {
		token := strings.TrimSpace(strings.TrimPrefix(raw, "#"))
		if token == "" {
			continue
		}
		userID, err := strconv.Atoi(token)
		if err != nil || userID <= 0 {
			return nil, fmt.Errorf("invalid user id %q", raw)
		}
		result[userID] = struct{}{}
	}
	return result, nil
}

func FormatRiskControlUserWhitelist(users map[int]struct{}) string {
	if len(users) == 0 {
		return ""
	}
	userIDs := make([]int, 0, len(users))
	for userID := range users {
		userIDs = append(userIDs, userID)
	}
	sort.Ints(userIDs)
	parts := make([]string, 0, len(userIDs))
	for _, userID := range userIDs {
		parts = append(parts, strconv.Itoa(userID))
	}
	return strings.Join(parts, ",")
}

func SetRiskControlUserWhitelistValue(value string, userID int, whitelisted bool) (string, bool, error) {
	if userID <= 0 {
		return value, false, fmt.Errorf("invalid user id %d", userID)
	}
	users, err := ParseRiskControlUserWhitelist(value)
	if err != nil {
		return value, false, err
	}
	_, exists := users[userID]
	if whitelisted {
		users[userID] = struct{}{}
	} else {
		delete(users, userID)
	}
	return FormatRiskControlUserWhitelist(users), exists != whitelisted, nil
}

func IsRiskControlWhitelistedUser(userID int) bool {
	if userID <= 0 {
		return false
	}
	users, err := ParseRiskControlUserWhitelist(RiskControlUserWhitelist)
	if err != nil {
		return false
	}
	_, ok := users[userID]
	return ok
}

// ParseRiskControlModerationActionCategories accepts a comma/newline separated
// category list. "*" means every flagged category is action-eligible.
func ParseRiskControlModerationActionCategories(value string) map[string]struct{} {
	result := map[string]struct{}{}
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == '，' || r == ';' || r == '；'
	})
	for _, raw := range parts {
		category := strings.ToLower(strings.TrimSpace(raw))
		if category == "" {
			continue
		}
		result[category] = struct{}{}
	}
	return result
}

func IsRiskControlModerationActionCategory(category string) bool {
	category = strings.ToLower(strings.TrimSpace(category))
	if category == "" {
		return false
	}
	categories := ParseRiskControlModerationActionCategories(RiskControlOpenAIModerationActionCategories)
	if len(categories) == 0 {
		return false
	}
	if _, ok := categories["*"]; ok {
		return true
	}
	_, ok := categories[category]
	return ok
}

func EffectiveOpenAIModerationActionMinScore() float64 {
	if math.IsNaN(RiskControlOpenAIModerationActionMinScore) || math.IsInf(RiskControlOpenAIModerationActionMinScore, 0) {
		return DefaultRiskControlOpenAIModerationActionMinScore
	}
	if RiskControlOpenAIModerationActionMinScore < 0 {
		return 0
	}
	if RiskControlOpenAIModerationActionMinScore > 1 {
		return 1
	}
	return RiskControlOpenAIModerationActionMinScore
}
