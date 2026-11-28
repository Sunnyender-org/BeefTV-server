package common

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// SSRFProtection SSRF防护配置
type SSRFProtection struct {
	AllowPrivateIp         bool
	DomainFilterMode       bool     // true: 白名单, false: 黑名单
	DomainList             []string // domain format, e.g. example.com, *.example.com
	IpFilterMode           bool     // true: 白名单, false: 黑名单
	IpList                 []string // CIDR or single IP
	AllowedPorts           []int    // 允许的端口范围
	ApplyIPFilterForDomain bool     // 对域名启用IP过滤
}

// DefaultSSRFProtection 默认SSRF防护配置
var DefaultSSRFProtection = &SSRFProtection{
	AllowPrivateIp:   false,
	DomainFilterMode: true,
	DomainList:       []string{},
	IpFilterMode:     true,
	IpList:           []string{},
	AllowedPorts:     []int{},
}

var ssrfNonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),      // "This" network (RFC 1122)
	netip.MustParsePrefix("100.64.0.0/10"),  // CGNAT (RFC 6598)
	netip.MustParsePrefix("169.254.0.0/16"), // Link-local / Cloud metadata (IMDS)
	netip.MustParsePrefix("192.0.0.0/24"),   // IETF Protocol Assignments
	netip.MustParsePrefix("192.88.99.0/24"), // 6to4 relay (RFC 3068)
	netip.MustParsePrefix("198.18.0.0/15"),  // Benchmarking (RFC 2544)
	netip.MustParsePrefix("240.0.0.0/4"),    // Reserved (RFC 1112)
	netip.MustParsePrefix("100::/64"),       // IPv6 Discard-Only (RFC 6666)
	netip.MustParsePrefix("64:ff9b::/96"),   // NAT64 well-known (RFC 6052)
	netip.MustParsePrefix("64:ff9b:1::/48"), // NAT64 local-use (RFC 8215)
	netip.MustParsePrefix("2001::/23"),      // IPv6 IETF Protocol Assignments (RFC 2928)
	netip.MustParsePrefix("2001::/32"),      // Teredo (RFC 4380)
	netip.MustParsePrefix("2002::/16"),      // 6to4 (RFC 3056)
}

var ssrfDocumentationPrefixes = []netip.Prefix{
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1 (RFC 5737)
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2 (RFC 5737)
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3 (RFC 5737)
	netip.MustParsePrefix("2001:db8::/32"),   // IPv6 documentation (RFC 3849)
	netip.MustParsePrefix("3fff::/20"),       // IPv6 documentation (RFC 9637)
}

func isNonPublicIP(ip net.IP, blockDocumentation bool) bool {
	if ip == nil {
		return true
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	for _, prefix := range ssrfNonPublicPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	if blockDocumentation {
		for _, prefix := range ssrfDocumentationPrefixes {
			if prefix.Contains(addr) {
				return true
			}
		}
	}
	return false
}

// IsSSRFBlockedIP reports whether ip belongs to loopback, private, link-local,
// CGNAT, cloud metadata, unspecified, multicast, reserved, or documentation address space.
func IsSSRFBlockedIP(ip net.IP) bool {
	return isNonPublicIP(ip, true)
}

// isPrivateIP 检查IP是否为非公网/私有地址，共享单源 IP 分类逻辑。
// 保留 RFC 5737/3849 文档测试网段给 SSRFProtection 策略层以兼容既有配置与测试夹具。
func isPrivateIP(ip net.IP) bool {
	return isNonPublicIP(ip, false)
}

// SSRFDialOptions configures IP-pinned SSRF-safe outbound dialing.
type SSRFDialOptions struct {
	Dialer      *net.Dialer
	LookupIP    func(ctx context.Context, host string) ([]net.IPAddr, error)
	AllowHost   func(host string) bool
	AllowHostIP func(host string, ip net.IP) bool
	PreferIPv4  func(host string) bool
}

// NewSSRFSafeDialContext resolves host at dial time, rejects any private,
// loopback, link-local, CGNAT, or cloud-metadata IP, and dials the validated IP
// literal directly so DNS rebinding (TOCTOU) cannot pivot to an internal address.
func NewSSRFSafeDialContext(opts SSRFDialOptions) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := opts.Dialer
	if dialer == nil {
		dialer = &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	}
	lookup := opts.LookupIP
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("ssrf: invalid dial address %q: %w", addr, err)
		}
		normalizedHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if normalizedHost == "" {
			return nil, fmt.Errorf("ssrf: empty dial host")
		}
		if opts.AllowHost != nil && opts.AllowHost(normalizedHost) {
			return dialer.DialContext(ctx, network, addr)
		}
		if literal := net.ParseIP(normalizedHost); literal != nil {
			if IsSSRFBlockedIP(literal) {
				return nil, fmt.Errorf("ssrf: blocked private/reserved IP %s", literal.String())
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(literal.String(), port))
		}
		lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ips, err := lookup(lookupCtx, normalizedHost)
		if err != nil {
			return nil, fmt.Errorf("ssrf: dns lookup failed for %s: %w", normalizedHost, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("ssrf: no IP addresses resolved for %s", normalizedHost)
		}
		var v4s, v6s []net.IP
		for _, entry := range ips {
			if IsSSRFBlockedIP(entry.IP) && (opts.AllowHostIP == nil || !opts.AllowHostIP(normalizedHost, entry.IP)) {
				return nil, fmt.Errorf("ssrf: host %s resolved to blocked IP %s", normalizedHost, entry.IP.String())
			}
			if v4 := entry.IP.To4(); v4 != nil {
				v4s = append(v4s, v4)
			} else {
				v6s = append(v6s, entry.IP)
			}
		}
		ordered := make([]net.IP, 0, len(v4s)+len(v6s))
		if opts.PreferIPv4 != nil && opts.PreferIPv4(normalizedHost) {
			ordered = append(ordered, v4s...)
			ordered = append(ordered, v6s...)
		} else {
			for _, entry := range ips {
				ordered = append(ordered, entry.IP)
			}
		}
		var lastErr error
		for _, ip := range ordered {
			dialNet := network
			if ip.To4() != nil && (network == "tcp" || network == "tcp4") {
				dialNet = "tcp4"
			} else if ip.To4() == nil && (network == "tcp" || network == "tcp6") {
				dialNet = "tcp6"
			}
			conn, dialErr := dialer.DialContext(ctx, dialNet, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("ssrf: no dialable IP for %s", normalizedHost)
		}
		return nil, lastErr
	}
}

// parsePortRanges 解析端口范围配置
// 支持格式: "80", "443", "8000-9000"
func parsePortRanges(portConfigs []string) ([]int, error) {
	var ports []int

	for _, config := range portConfigs {
		config = strings.TrimSpace(config)
		if config == "" {
			continue
		}

		if strings.Contains(config, "-") {
			// 处理端口范围 "8000-9000"
			parts := strings.Split(config, "-")
			if len(parts) != 2 {
				return nil, fmt.Errorf("invalid port range format: %s", config)
			}

			startPort, err := strconv.Atoi(strings.TrimSpace(parts[0]))
			if err != nil {
				return nil, fmt.Errorf("invalid start port in range %s: %v", config, err)
			}

			endPort, err := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err != nil {
				return nil, fmt.Errorf("invalid end port in range %s: %v", config, err)
			}

			if startPort > endPort {
				return nil, fmt.Errorf("invalid port range %s: start port cannot be greater than end port", config)
			}

			if startPort < 1 || startPort > 65535 || endPort < 1 || endPort > 65535 {
				return nil, fmt.Errorf("port range %s contains invalid port numbers (must be 1-65535)", config)
			}

			// 添加范围内的所有端口
			for port := startPort; port <= endPort; port++ {
				ports = append(ports, port)
			}
		} else {
			// 处理单个端口 "80"
			port, err := strconv.Atoi(config)
			if err != nil {
				return nil, fmt.Errorf("invalid port number: %s", config)
			}

			if port < 1 || port > 65535 {
				return nil, fmt.Errorf("invalid port number %d (must be 1-65535)", port)
			}

			ports = append(ports, port)
		}
	}

	return ports, nil
}

// isAllowedPort 检查端口是否被允许
func (p *SSRFProtection) isAllowedPort(port int) bool {
	if len(p.AllowedPorts) == 0 {
		return true // 如果没有配置端口限制，则允许所有端口
	}

	for _, allowedPort := range p.AllowedPorts {
		if port == allowedPort {
			return true
		}
	}
	return false
}

// isDomainWhitelisted 检查域名是否在白名单中
func isDomainListed(domain string, list []string) bool {
	if len(list) == 0 {
		return false
	}

	domain = strings.ToLower(domain)
	for _, item := range list {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		// 精确匹配
		if domain == item {
			return true
		}
		// 通配符匹配 (*.example.com)
		if strings.HasPrefix(item, "*.") {
			suffix := strings.TrimPrefix(item, "*.")
			if strings.HasSuffix(domain, "."+suffix) || domain == suffix {
				return true
			}
		}
	}
	return false
}

func (p *SSRFProtection) isDomainAllowed(domain string) bool {
	listed := isDomainListed(domain, p.DomainList)
	if p.DomainFilterMode { // 白名单
		return listed
	}
	// 黑名单
	return !listed
}

// isIPWhitelisted 检查IP是否在白名单中

func isIPListed(ip net.IP, list []string) bool {
	if len(list) == 0 {
		return false
	}

	return IsIpInCIDRList(ip, list)
}

// IsIPAccessAllowed 检查IP是否允许访问
func (p *SSRFProtection) IsIPAccessAllowed(ip net.IP) bool {
	if ip == nil {
		return false
	}
	// 私有IP限制
	if isPrivateIP(ip) && !p.AllowPrivateIp {
		return false
	}

	listed := isIPListed(ip, p.IpList)
	if p.IpFilterMode { // 白名单
		return listed
	}
	// 黑名单
	return !listed
}

var guangzhouInternalCOSIP = net.ParseIP("169.254.0.47")

// IsAllowedGuangzhouInternalCOS reports whether host+ip matches Tencent Cloud's
// Guangzhou intra-region COS endpoint resolving to its fixed internal VIP
// 169.254.0.47. Raw IP literals, non-COS hostnames, bare suffix domains, and
// any other link-local address (including IMDS 169.254.169.254) are rejected.
func IsAllowedGuangzhouInternalCOS(host string, ip net.IP) bool {
	if ip == nil || !ip.Equal(guangzhouInternalCOSIP) {
		return false
	}
	normalized := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if normalized == "" || net.ParseIP(normalized) != nil {
		return false
	}
	for _, suffix := range []string{".cos.ap-guangzhou.myqcloud.com", ".cos.ap-guangzhou.tencentcos.cn"} {
		if strings.HasSuffix(normalized, suffix) && len(normalized) > len(suffix) {
			return true
		}
	}
	return false
}

// IsHostIPAllowed unconditionally evaluates explicit IP allow/deny lists and
// private-IP restrictions for (host, ip), ignoring ApplyIPFilterForDomain, while
// admitting Tencent Cloud Guangzhou internal COS (169.254.0.47) unless excluded
// by an explicit IP allowlist/blacklist.
func (p *SSRFProtection) IsHostIPAllowed(host string, ip net.IP) bool {
	if ip == nil {
		return false
	}
	if p.IsIPAccessAllowed(ip) {
		return true
	}
	if IsAllowedGuangzhouInternalCOS(host, ip) {
		listed := isIPListed(ip, p.IpList)
		if p.IpFilterMode {
			return listed
		}
		return !listed
	}
	return false
}

// ValidateDialIP applies the URL policy to the address a connection will
// actually use. The caller must dial this IP directly after validation.
func (p *SSRFProtection) ValidateDialIP(host string, ip net.IP) error {
	if ip == nil {
		return fmt.Errorf("missing resolved IP address")
	}
	if net.ParseIP(host) == nil && !p.ApplyIPFilterForDomain {
		return nil
	}
	if !p.IsHostIPAllowed(host, ip) {
		return fmt.Errorf("resolved IP address is not allowed: %s", ip.String())
	}
	return nil
}

// ValidateURL 验证URL是否安全
func (p *SSRFProtection) ValidateURL(urlStr string) error {
	// 解析URL
	u, err := url.Parse(urlStr)
	if err != nil {
		return fmt.Errorf("invalid URL format: %v", err)
	}

	// 只允许HTTP/HTTPS协议
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported protocol: %s (only http/https allowed)", u.Scheme)
	}

	// 解析主机和端口
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		// 没有端口，使用默认端口
		host = u.Hostname()
		if u.Scheme == "https" {
			portStr = "443"
		} else {
			portStr = "80"
		}
	}

	// 验证端口
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return fmt.Errorf("invalid port: %s", portStr)
	}

	if !p.isAllowedPort(port) {
		return fmt.Errorf("port %d is not allowed", port)
	}

	// 如果 host 是 IP，则跳过域名检查
	if ip := net.ParseIP(host); ip != nil {
		if !p.IsIPAccessAllowed(ip) {
			if isPrivateIP(ip) {
				return fmt.Errorf("private IP address not allowed: %s", ip.String())
			}
			if p.IpFilterMode {
				return fmt.Errorf("ip not in whitelist: %s", ip.String())
			}
			return fmt.Errorf("ip in blacklist: %s", ip.String())
		}
		return nil
	}

	// 先进行域名过滤
	if !p.isDomainAllowed(host) {
		if p.DomainFilterMode {
			return fmt.Errorf("domain not in whitelist: %s", host)
		}
		return fmt.Errorf("domain in blacklist: %s", host)
	}

	// 若未启用对域名应用IP过滤，则到此通过
	if !p.ApplyIPFilterForDomain {
		return nil
	}

	// 解析域名对应IP并检查
	ips, err := net.LookupIP(host)
	if err != nil {
		return fmt.Errorf("DNS resolution failed for %s: %v", host, err)
	}
	for _, ip := range ips {
		if !p.IsHostIPAllowed(host, ip) {
			if isPrivateIP(ip) && !p.AllowPrivateIp {
				return fmt.Errorf("private IP address not allowed: %s resolves to %s", host, ip.String())
			}
			if p.IpFilterMode {
				return fmt.Errorf("ip not in whitelist: %s resolves to %s", host, ip.String())
			}
			return fmt.Errorf("ip in blacklist: %s resolves to %s", host, ip.String())
		}
	}
	return nil
}

// ValidateURLWithFetchSetting 使用FetchSetting配置验证URL
func ValidateURLWithFetchSetting(urlStr string, enableSSRFProtection, allowPrivateIp bool, domainFilterMode bool, ipFilterMode bool, domainList, ipList, allowedPorts []string, applyIPFilterForDomain bool) error {
	// 如果SSRF防护被禁用，直接返回成功
	if !enableSSRFProtection {
		return nil
	}

	protection, err := NewSSRFProtection(allowPrivateIp, domainFilterMode, ipFilterMode, domainList, ipList, allowedPorts, applyIPFilterForDomain)
	if err != nil {
		return err
	}
	return protection.ValidateURL(urlStr)
}

// NewSSRFProtection snapshots one request's policy, including redirects and
// connection establishment, so they cannot observe different list contents.
func NewSSRFProtection(allowPrivateIp, domainFilterMode, ipFilterMode bool, domainList, ipList, allowedPorts []string, applyIPFilterForDomain bool) (*SSRFProtection, error) {
	allowedPortInts, err := parsePortRanges(allowedPorts)
	if err != nil {
		return nil, fmt.Errorf("request reject - invalid port configuration: %v", err)
	}

	return &SSRFProtection{
		AllowPrivateIp:         allowPrivateIp,
		DomainFilterMode:       domainFilterMode,
		DomainList:             append([]string(nil), domainList...),
		IpFilterMode:           ipFilterMode,
		IpList:                 append([]string(nil), ipList...),
		AllowedPorts:           allowedPortInts,
		ApplyIPFilterForDomain: applyIPFilterForDomain,
	}, nil
}
