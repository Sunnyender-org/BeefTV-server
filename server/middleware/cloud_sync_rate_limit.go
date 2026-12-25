package middleware

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const (
	defaultCloudSyncIngressRateLimit = 600
	// defaultCloudSyncTrustedIngressRateLimit is a coarse pre-auth flood safety
	// valve shared across /v1/beeftv/sync/* and /v1/beeftv/media/* for allowlisted
	// Web BFF egress IPs (400 req/s, ~28x the combined 840/min per-user budget).
	// Strict per-user read (600/min) and write (240/min) limits still run after
	// TokenAuth().
	defaultCloudSyncTrustedIngressRateLimit = 24000
	defaultCloudSyncReadRateLimit           = 600
	defaultCloudSyncWriteRateLimit          = 240
)

type trustedSyncIPAllowlist struct {
	addrs    map[netip.Addr]struct{}
	prefixes []netip.Prefix
}

func parsePositiveEnvInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		common.SysLog(fmt.Sprintf("cloud sync rate limit env %s=%q invalid, falling back to %d", key, raw, fallback))
		return fallback
	}
	return n
}

func parseTrustedSyncIPAllowlist(raw string) trustedSyncIPAllowlist {
	out := trustedSyncIPAllowlist{
		addrs: map[netip.Addr]struct{}{},
	}
	for _, part := range strings.Split(raw, ",") {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			p, err := netip.ParsePrefix(entry)
			if err != nil {
				common.SysLog(fmt.Sprintf("cloud sync trusted ingress ignoring invalid CIDR %q: %v", entry, err))
				continue
			}
			if p.Bits() == 0 {
				common.SysLog(fmt.Sprintf("cloud sync trusted ingress rejecting overly broad CIDR %q", entry))
				continue
			}
			if p.Addr().Is4In6() {
				if p.Bits() <= 96 {
					common.SysLog(fmt.Sprintf("cloud sync trusted ingress rejecting broad IPv4-mapped CIDR %q", entry))
					continue
				}
				p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			}
			out.prefixes = append(out.prefixes, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(entry)
		if err != nil {
			common.SysLog(fmt.Sprintf("cloud sync trusted ingress ignoring invalid IP %q: %v", entry, err))
			continue
		}
		out.addrs[addr.Unmap()] = struct{}{}
	}
	return out
}

func (a trustedSyncIPAllowlist) containsAddr(addr netip.Addr) bool {
	if len(a.addrs) == 0 && len(a.prefixes) == 0 {
		return false
	}
	addr = addr.Unmap()
	if _, ok := a.addrs[addr]; ok {
		return true
	}
	for _, p := range a.prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func (a trustedSyncIPAllowlist) contains(rawIP string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return false
	}
	return a.containsAddr(addr)
}

func (a trustedSyncIPAllowlist) len() int {
	return len(a.addrs) + len(a.prefixes)
}

func canonicalClientIP(c *gin.Context) (string, netip.Addr, bool) {
	raw := strings.TrimSpace(requestClientIP(c))
	if addr, err := netip.ParseAddr(raw); err == nil {
		unmapped := addr.Unmap()
		return unmapped.String(), unmapped, true
	}
	return raw, netip.Addr{}, false
}

// newCloudSyncIngressLimiter protects both /v1/beeftv/sync/* and
// /v1/beeftv/media/* with a shared pre-auth per-IP bucket. Untrusted IPs stay
// on the tighter untrustedBudget; allowlisted Web BFF egress IPs/CIDRs use
// trustedBudget so multi-user traffic behind one egress IP does not trip the
// untrusted floor while per-user limits remain enforced after TokenAuth().
func newCloudSyncIngressLimiter(untrustedBudget, trustedBudget int, duration int64, trustedRaw string) gin.HandlerFunc {
	allowlist := parseTrustedSyncIPAllowlist(trustedRaw)
	if allowlist.len() > 0 {
		common.SysLog(fmt.Sprintf("cloud sync ingress limiter configured: trusted_entries=%d untrusted_budget=%d/%ds trusted_budget=%d/%ds", allowlist.len(), untrustedBudget, duration, trustedBudget, duration))
	}
	untrustedLimiter := keyedRateLimitFactoryWithPolicy(untrustedBudget, duration, "beeftv-cloud-sync-ingress", func(c *gin.Context) string {
		ip, _, _ := canonicalClientIP(c)
		return "BTSI" + ip
	})
	trustedLimiter := keyedRateLimitFactoryWithPolicy(trustedBudget, duration, "beeftv-cloud-sync-ingress", func(c *gin.Context) string {
		ip, _, _ := canonicalClientIP(c)
		return "BTSIT" + ip
	})
	return func(c *gin.Context) {
		if _, addr, ok := canonicalClientIP(c); ok && allowlist.containsAddr(addr) {
			trustedLimiter(c)
			return
		}
		untrustedLimiter(c)
	}
}
