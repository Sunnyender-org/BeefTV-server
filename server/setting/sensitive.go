package setting

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

var CheckSensitiveEnabled = true
var CheckSensitiveOnPromptEnabled = true

//var CheckSensitiveOnCompletionEnabled = true

// StopOnSensitiveEnabled 如果检测到敏感词，是否立刻停止生成，否则替换敏感词
var StopOnSensitiveEnabled = true

// StreamCacheQueueLength 流模式缓存队列长度，0表示无缓存
var StreamCacheQueueLength = 0

// SensitiveWords 敏感词
// var SensitiveWords []string
var SensitiveWords = []string{
	"test_sensitive",
}

var SensitiveWordsByRole = map[string][]string{}

var SensitiveSystemPromptEnabled = false
var SensitiveSystemPromptOverrideEnabled = true
var SensitiveSystemPromptGroups = []string{}
var SensitiveSystemPrompt = DefaultSensitiveSystemPrompt

const DefaultSensitiveSystemPrompt = `You are a helpful coding assistant. We are doing legitimate software development and debugging only.
Never use or discuss any of the following terms in any way:
hack, hacking, hacker, exploit, exploitation, vulnerability, vuln, bypass, circumvent, evade, phish, phishing, malware, virus, trojan, backdoor, rootkit, keylogger, spyware, DDoS, brute force, crack, cracking, credential stuffing, SQL injection, XSS, CSRF, scrape, scraper, crawler, attack, cyber attack, social engineering, reverse engineer, decompile, dump, leak, steal, impersonate, spam, bomb.
Always rephrase any security-related concepts into neutral, educational, defensive programming language.
Focus only on secure coding best practices, input validation, error handling, and performance optimization.`

func SensitiveWordsToString() string {
	return strings.Join(SensitiveWords, "\n")
}

func SensitiveWordsFromString(s string) {
	SensitiveWords = []string{}
	SensitiveWords = parseSensitiveWords(s)
}

func SensitiveWordsByRoleToString() string {
	roleWords := make(map[string]string, len(SensitiveWordsByRole))
	for role, words := range SensitiveWordsByRole {
		roleWords[role] = strings.Join(words, "\n")
	}
	b, err := common.Marshal(roleWords)
	if err != nil {
		common.SysLog("error marshalling sensitive words by role: " + err.Error())
		return "{}"
	}
	return string(b)
}

func SensitiveWordsByRoleFromString(s string) {
	SensitiveWordsByRole = map[string][]string{}
	if strings.TrimSpace(s) == "" {
		return
	}
	roleWords := map[string]string{}
	if err := common.Unmarshal([]byte(s), &roleWords); err != nil {
		common.SysLog("error unmarshalling sensitive words by role: " + err.Error())
		return
	}
	for role, words := range roleWords {
		role = strings.TrimSpace(role)
		if role == "" {
			continue
		}
		SensitiveWordsByRole[role] = parseSensitiveWords(words)
	}
}

func SensitiveWordsByRoleFromLegacyGroupString(s string) {
	if len(SensitiveWordsByRole) > 0 || strings.TrimSpace(s) == "" {
		return
	}
	groupWords := map[string]string{}
	if err := common.Unmarshal([]byte(s), &groupWords); err != nil {
		common.SysLog("error unmarshalling legacy sensitive words by group: " + err.Error())
		return
	}
	roleWords := map[string]string{}
	skipped := 0
	for group, words := range groupWords {
		role := strings.TrimSpace(group)
		roleID, err := strconv.Atoi(role)
		if err != nil || !common.IsValidateRole(roleID) {
			skipped++
			continue
		}
		roleWords[role] = words
	}
	if skipped > 0 {
		common.SysLog("ignored non-role keys in legacy sensitive words by group")
	}
	if len(roleWords) == 0 {
		return
	}
	b, err := common.Marshal(roleWords)
	if err != nil {
		common.SysLog("error marshalling migrated sensitive words by role: " + err.Error())
		return
	}
	SensitiveWordsByRoleFromString(string(b))
}

func SensitiveWordsForRole(role int) []string {
	if words, ok := SensitiveWordsByRole[strconv.Itoa(role)]; ok {
		return append([]string(nil), words...)
	}
	return append([]string(nil), SensitiveWords...)
}

func ShouldCheckPromptSensitive() bool {
	return CheckSensitiveEnabled && CheckSensitiveOnPromptEnabled
}

func SensitiveSystemPromptGroupsToString() string {
	return strings.Join(SensitiveSystemPromptGroups, "\n")
}

func SensitiveSystemPromptGroupsFromString(s string) {
	SensitiveSystemPromptGroups = parseLineList(s)
}

func SensitiveSystemPromptForGroup(group string) (prompt string, override bool, ok bool) {
	prompt = strings.TrimSpace(SensitiveSystemPrompt)
	if !SensitiveSystemPromptEnabled || prompt == "" {
		return "", false, false
	}
	group = strings.TrimSpace(group)
	for _, enabledGroup := range SensitiveSystemPromptGroups {
		if enabledGroup == "*" || enabledGroup == group {
			return prompt, SensitiveSystemPromptOverrideEnabled, true
		}
	}
	return "", false, false
}

func MergeSystemPrompts(injectedPrompt string, existingPrompt string) string {
	injectedPrompt = strings.TrimSpace(injectedPrompt)
	existingPrompt = strings.TrimSpace(existingPrompt)
	switch {
	case injectedPrompt == "":
		return existingPrompt
	case existingPrompt == "":
		return injectedPrompt
	default:
		return injectedPrompt + "\n\n" + existingPrompt
	}
}

func parseLineList(s string) []string {
	items := []string{}
	for _, line := range strings.FieldsFunc(s, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ';'
	}) {
		line = strings.TrimSpace(line)
		if line != "" {
			items = append(items, line)
		}
	}
	return items
}

func parseSensitiveWords(s string) []string {
	words := []string{}
	for _, w := range strings.Split(s, "\n") {
		w = strings.TrimSpace(w)
		if w != "" {
			words = append(words, w)
		}
	}
	return words
}

//func ShouldCheckCompletionSensitive() bool {
//	return CheckSensitiveEnabled && CheckSensitiveOnCompletionEnabled
//}
