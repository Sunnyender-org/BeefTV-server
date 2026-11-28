package common

import (
	"net"
	"strings"
)

var defaultTrustedProxyCIDRs = []string{
	"127.0.0.1/32",
	"::1/128",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"100.64.0.0/10",
	"fc00::/7",
	// Cloudflare published proxy ranges so ClientIP can resolve the real visitor IP
	// when the app is directly behind Cloudflare or behind a local reverse proxy
	// that preserves the original remote address chain.
	"173.245.48.0/20",
	"103.21.244.0/22",
	"103.22.200.0/22",
	"103.31.4.0/22",
	"141.101.64.0/18",
	"108.162.192.0/18",
	"190.93.240.0/20",
	"188.114.96.0/20",
	"197.234.240.0/22",
	"198.41.128.0/17",
	"162.158.0.0/15",
	"104.16.0.0/13",
	"104.24.0.0/14",
	"172.64.0.0/13",
	"131.0.72.0/22",
	"2400:cb00::/32",
	"2606:4700::/32",
	"2803:f800::/32",
	"2405:b500::/32",
	"2405:8100::/32",
	"2a06:98c0::/29",
	"2c0f:f248::/32",
}

func DefaultTrustedProxyCIDRs() []string {
	result := make([]string, len(defaultTrustedProxyCIDRs))
	copy(result, defaultTrustedProxyCIDRs)
	return result
}

func ParseTrustedProxyCIDRs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultTrustedProxyCIDRs()
	}
	if strings.EqualFold(raw, "none") {
		return []string{}
	}

	seen := make(map[string]struct{})
	result := make([]string, 0)
	for _, item := range strings.Split(raw, ",") {
		candidate := strings.TrimSpace(item)
		if candidate == "" {
			continue
		}
		if _, network, err := net.ParseCIDR(candidate); err == nil && network != nil {
			candidate = network.String()
		} else if ip := net.ParseIP(candidate); ip != nil {
			if ip.To4() != nil {
				candidate = ip.String() + "/32"
			} else {
				candidate = ip.String() + "/128"
			}
		} else {
			continue
		}
		if _, ok := seen[candidate]; ok {
			continue
		}
		seen[candidate] = struct{}{}
		result = append(result, candidate)
	}

	return result
}

func IsIP(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil
}

func ParseIP(s string) net.IP {
	return net.ParseIP(s)
}

// NormalizeRegisterIPKey collapses an IPv6 address to its /64 prefix (the
// allocation unit ISPs hand to a single subscriber) so the "one account per
// IP" check can't be trivially bypassed by hopping inside the customer's
// own /64. IPv4 and unparseable inputs pass through verbatim.
func NormalizeRegisterIPKey(raw string) string {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return ""
	}

	ip := net.ParseIP(candidate)
	if ip == nil {
		return candidate
	}

	if ipv4 := ip.To4(); ipv4 != nil {
		return ipv4.String()
	}

	ipv6 := ip.To16()
	if ipv6 == nil {
		return candidate
	}
	masked := make(net.IP, len(ipv6))
	copy(masked, ipv6)
	for i := 8; i < len(masked); i++ {
		masked[i] = 0
	}
	return masked.String() + "/64"
}

func IsPrivateIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}

	private := []net.IPNet{
		{IP: net.IPv4(10, 0, 0, 0), Mask: net.CIDRMask(8, 32)},
		{IP: net.IPv4(172, 16, 0, 0), Mask: net.CIDRMask(12, 32)},
		{IP: net.IPv4(192, 168, 0, 0), Mask: net.CIDRMask(16, 32)},
	}

	for _, privateNet := range private {
		if privateNet.Contains(ip) {
			return true
		}
	}
	return false
}

func IsIpInCIDRList(ip net.IP, cidrList []string) bool {
	for _, cidr := range cidrList {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			// 尝试作为单个IP处理
			if whitelistIP := net.ParseIP(cidr); whitelistIP != nil {
				if ip.Equal(whitelistIP) {
					return true
				}
			}
			continue
		}

		if network.Contains(ip) {
			return true
		}
	}
	return false
}
