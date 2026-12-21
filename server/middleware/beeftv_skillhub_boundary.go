package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/service"
)

// Admit only SkillHub's registered method/path pairs. Publishing authorization
// remains in SkillHubAuth; this does not expose neighboring API/admin families.
func enterpriseSkillHubRoute(method, path string) bool {
	prefix := service.SkillHubPrefix + "/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	p := strings.Split(strings.TrimPrefix(path, prefix), "/")
	for _, part := range p {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	read := method == http.MethodGet
	write := method == http.MethodPost
	if len(p) == 1 {
		if p[0] == "mcp" {
			return read || write || method == http.MethodDelete
		}
		return (read && (p[0] == "catalog" || p[0] == "search" || p[0] == "trust" || p[0] == "session" || p[0] == "submissions" || p[0] == "availability" || p[0] == "notifications")) || (write && (p[0] == "authorizations" || p[0] == "submissions"))
	}
	switch p[0] {
	case "notifications":
		return len(p) == 3 && p[2] == "read" && write
	case "skills":
		if len(p) == 2 {
			return read
		}
		if len(p) == 4 && p[2] == "releases" {
			return read
		}
		return len(p) == 5 && p[2] == "releases" && (p[4] == "archive" || p[4] == "file" || p[4] == "discovery") && read
	case "authorizations":
		if len(p) == 2 {
			if p[1] == "token" || p[1] == "revoke" {
				return write
			}
			return read
		}
		return len(p) == 3 && p[2] == "approve" && write
	case "submissions":
		if len(p) == 2 {
			return read || method == http.MethodPatch
		}
		if len(p) != 3 {
			return false
		}
		switch p[2] {
		case "archive", "preview":
			return read
		case "uploads", "validate", "submit", "withdraw":
			return write
		}
	case "admin":
		return len(p) == 6 && p[1] == "skills" && p[3] == "releases" && p[5] == "unlist" && write
	}
	return false
}

// enterpriseEcosystemRoute admits only the registered headless ecosystem API
// routes. Auth remains enforced by SkillHubAuth / SkillHubWriteGate.
func enterpriseEcosystemRoute(method, path string) bool {
	prefix := service.EcosystemPrefix + "/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	p := strings.Split(strings.TrimPrefix(path, prefix), "/")
	for _, part := range p {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	read := method == http.MethodGet
	write := method == http.MethodPost
	switch p[0] {
	case "plugins", "showcases":
		if len(p) == 1 {
			return read
		}
		return len(p) == 3 && p[2] == "archive" && read
	case "submissions":
		if len(p) == 1 {
			return read || write
		}
		if len(p) == 2 {
			return read
		}
		return len(p) == 3 && write && (p[2] == "upload" || p[2] == "submit" || p[2] == "withdraw")
	case "admin":
		if len(p) == 2 && p[1] == "submissions" {
			return read
		}
		if len(p) == 4 && p[1] == "submissions" {
			if p[3] == "archive" {
				return read
			}
			return write && (p[3] == "review" || p[3] == "unlist")
		}
	}
	return false
}
