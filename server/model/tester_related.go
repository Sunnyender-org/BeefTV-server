package model

import (
	"sort"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
)

const relatedTesterAccountCap = 20
const minRelatedNameKeyLen = 7
const minRelatedNameSearchLen = 6

// RelatedTesterAccount is an admin-only hint shown before granting tester credit.
// It does not block enrollment; the operator must confirm.
type RelatedTesterAccount struct {
	UserID      int    `json:"user_id"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	Status      int    `json:"status"`
	Enrolled    bool   `json:"enrolled"`
	Granted     int    `json:"granted"`
	SameNetwork bool   `json:"same_network"`
	SameName    bool   `json:"same_name"`
}

var genericNameKeys = map[string]struct{}{
	"admin": {}, "credit": {}, "discorduser": {}, "gmail": {}, "githubuser": {},
	"google": {}, "googleuser": {}, "linuxdouser": {}, "official": {},
	"telegramuser": {}, "test": {}, "tester": {}, "trial": {}, "user": {},
	"wechatuser": {},
}

func accountNameKeys(user User) []string {
	raw := []string{user.Email}
	if !isProviderFallbackName(user.DisplayName) {
		raw = append(raw, user.DisplayName)
	}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(user.Username)), "google_") {
		raw = append(raw, user.Username)
	}
	seen := map[string]struct{}{}
	keys := make([]string, 0, len(raw))
	for _, value := range raw {
		key := normalizeNameKey(value)
		if len(key) < minRelatedNameKeyLen {
			continue
		}
		if _, skip := genericNameKeys[key]; skip {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	return keys
}

func isProviderFallbackName(displayName string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(displayName))
	if !strings.HasSuffix(trimmed, " user") {
		return false
	}
	_, skip := genericNameKeys[normalizeNameKey(trimmed)]
	return skip
}

func normalizeNameKey(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.IndexByte(value, '@'); i >= 0 {
		value = value[:i]
	}
	var b strings.Builder
	for _, r := range value {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		} else if unicode.IsLetter(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

func namesRelated(left, right []string) bool {
	for _, a := range left {
		for _, b := range right {
			if nameKeysRelated(a, b) {
				return true
			}
		}
	}
	return false
}

func nameKeysRelated(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		_, skip := genericNameKeys[a]
		return !skip && len(a) >= minRelatedNameKeyLen
	}
	if len(a) < minRelatedNameKeyLen || len(b) < minRelatedNameKeyLen {
		return false
	}
	if strings.Contains(a, b) || strings.Contains(b, a) {
		return true
	}
	prefix := 0
	limit := len(a)
	if len(b) < limit {
		limit = len(b)
	}
	for prefix < limit && a[prefix] == b[prefix] {
		prefix++
	}
	if prefix >= 10 {
		return true
	}
	n, sub := longestCommonSubstring(a, b)
	if _, skip := genericNameKeys[sub]; skip {
		return false
	}
	if n >= 10 {
		return true
	}
	if n < 7 || !strings.HasSuffix(a, sub) || !strings.HasSuffix(b, sub) {
		return false
	}
	shorter := len(a)
	if len(b) < shorter {
		shorter = len(b)
	}
	return n*2 >= shorter
}

func longestCommonSubstring(a, b string) (int, string) {
	if a == "" || b == "" {
		return 0, ""
	}
	best, end := 0, 0
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				curr[j] = prev[j-1] + 1
				if curr[j] > best {
					best = curr[j]
					end = i
				}
			} else {
				curr[j] = 0
			}
		}
		prev, curr = curr, prev
		for j := range curr {
			curr[j] = 0
		}
	}
	return best, a[end-best : end]
}

func usersSharingRegisterNetwork(userID int, registerIP string) ([]User, error) {
	registerIP = strings.TrimSpace(registerIP)
	if registerIP == "" {
		return nil, nil
	}
	key := common.NormalizeRegisterIPKey(registerIP)
	query := DB.Unscoped().Select("id", "username", "email", "display_name", "status", "register_ip").Where("id <> ?", userID)
	if strings.HasSuffix(key, "/64") {
		prefix := strings.TrimSuffix(strings.TrimSuffix(key, "/64"), "::")
		query = query.Where(
			"register_ip = ? OR register_ip = ? OR register_ip LIKE ?",
			registerIP,
			key,
			prefix+":%",
		)
	} else {
		query = query.Where("register_ip = ? OR register_ip = ?", registerIP, key)
	}
	var users []User
	if err := query.Find(&users).Error; err != nil {
		return nil, err
	}
	matched := users[:0]
	for _, user := range users {
		if common.NormalizeRegisterIPKey(strings.TrimSpace(user.RegisterIp)) == key {
			matched = append(matched, user)
		}
	}
	return matched, nil
}

func usersSharingNameNeedles(userID int, needles []string) ([]User, error) {
	if len(needles) == 0 {
		return nil, nil
	}
	parts := make([]string, 0, len(needles))
	args := make([]any, 0, len(needles)*3)
	for _, needle := range needles {
		parts = append(parts, "(LOWER(email) LIKE ? OR LOWER(username) LIKE ? OR LOWER(display_name) LIKE ?)")
		pattern := "%" + strings.ToLower(needle) + "%"
		args = append(args, pattern, pattern, pattern)
	}
	query := DB.Unscoped().Select("id", "username", "email", "display_name", "status", "register_ip").
		Where("id <> ?", userID).
		Where(strings.Join(parts, " OR "), args...)
	var users []User
	err := query.Limit(200).Find(&users).Error
	return users, err
}

func nameSearchNeedles(keys []string) []string {
	seen := map[string]struct{}{}
	needles := make([]string, 0, len(keys)*3)
	add := func(needle string) {
		if len(needle) < minRelatedNameSearchLen {
			return
		}
		if _, skip := genericNameKeys[needle]; skip {
			return
		}
		if _, ok := seen[needle]; ok {
			return
		}
		seen[needle] = struct{}{}
		needles = append(needles, needle)
	}
	for _, key := range keys {
		add(key)
		for n := minRelatedNameSearchLen; n <= minRelatedNameKeyLen && n <= len(key); n++ {
			for i := 0; i+n <= len(key); i++ {
				add(key[i : i+n])
			}
		}
	}
	return needles
}

// FindRelatedAccountsForTester lists other accounts that share this user's
// registration network or a close email/name. Soft-deleted rows stay visible
// so a banned alt still warns the next grant. Empty IPs never match.
func FindRelatedAccountsForTester(userID int) ([]RelatedTesterAccount, error) {
	var target User
	if err := DB.Unscoped().Select("id", "username", "email", "display_name", "register_ip").First(&target, userID).Error; err != nil {
		return nil, err
	}
	targetIP := common.NormalizeRegisterIPKey(strings.TrimSpace(target.RegisterIp))
	targetNames := accountNameKeys(target)

	byID := map[int]User{}
	networkUsers, err := usersSharingRegisterNetwork(userID, target.RegisterIp)
	if err != nil {
		return nil, err
	}
	for _, user := range networkUsers {
		byID[user.Id] = user
	}
	nameUsers, err := usersSharingNameNeedles(userID, nameSearchNeedles(targetNames))
	if err != nil {
		return nil, err
	}
	for _, user := range nameUsers {
		byID[user.Id] = user
	}

	type flags struct {
		sameNetwork bool
		sameName    bool
		user        User
	}
	hits := make(map[int]flags, len(byID))
	for _, user := range byID {
		sameNetwork := targetIP != "" && common.NormalizeRegisterIPKey(strings.TrimSpace(user.RegisterIp)) == targetIP
		sameName := namesRelated(targetNames, accountNameKeys(user))
		if !sameNetwork && !sameName {
			continue
		}
		hits[user.Id] = flags{sameNetwork: sameNetwork, sameName: sameName, user: user}
	}
	if len(hits) == 0 {
		return []RelatedTesterAccount{}, nil
	}

	ids := make([]int, 0, len(hits))
	for id := range hits {
		ids = append(ids, id)
	}
	var claims []GlobalTesterClaim
	if err := DB.Where("user_id IN ?", ids).Find(&claims).Error; err != nil {
		return nil, err
	}
	granted := make(map[int]int, len(claims))
	for _, claim := range claims {
		granted[claim.UserID] = claim.Granted / TesterUnit
	}

	related := make([]RelatedTesterAccount, 0, len(hits))
	for id, hit := range hits {
		dollars, enrolled := granted[id]
		related = append(related, RelatedTesterAccount{
			UserID:      id,
			Username:    hit.user.Username,
			Email:       hit.user.Email,
			Status:      hit.user.Status,
			Enrolled:    enrolled,
			Granted:     dollars,
			SameNetwork: hit.sameNetwork,
			SameName:    hit.sameName,
		})
	}
	sort.Slice(related, func(i, j int) bool {
		if related[i].Enrolled != related[j].Enrolled {
			return related[i].Enrolled
		}
		if related[i].SameNetwork != related[j].SameNetwork {
			return related[i].SameNetwork
		}
		return related[i].UserID < related[j].UserID
	})
	if len(related) > relatedTesterAccountCap {
		related = related[:relatedTesterAccountCap]
	}
	return related, nil
}
