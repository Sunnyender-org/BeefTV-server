package service

import (
	"regexp"
	"strings"
)

// Conservative recognizable credential literals. This check does not prove that
// a package contains no secrets; the author preview and human review still apply.
var skillHubCredentialPattern = regexp.MustCompile(`(?:sk-(?:proj-|ant-)?[A-Za-z0-9_-]{24,}|gh[pousr]_[A-Za-z0-9]{30,}|AKIA[A-Z0-9]{16}|github_pat_[A-Za-z0-9_]{40,})`)

func skillHubCredentialLiteral(s string) bool {
	return strings.Contains(s, "PRIVATE KEY-----") || skillHubCredentialPattern.MatchString(s)
}
