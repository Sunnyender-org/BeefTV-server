package common

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSSRFProtectionRejectsNonPublicLiteralAndDialAddresses(t *testing.T) {
	protection, err := NewSSRFProtection(false, false, false, nil, nil, []string{"80", "443"}, true)
	require.NoError(t, err)
	for _, ip := range []string{
		"0.0.0.0", "0.1.2.3", "::", "127.0.0.1", "::1", "10.1.2.3",
		"100.64.0.1", "169.254.169.254", "198.18.0.1", "240.0.0.1",
		"fd00::1", "fe80::1", "224.0.0.1", "ff02::1",
		"::ffff:100.64.0.1", "::ffff:169.254.169.254",
	} {
		t.Run(ip, func(t *testing.T) {
			require.Error(t, protection.ValidateURL("http://"+net.JoinHostPort(ip, "80")))
			require.Error(t, protection.ValidateDialIP("download.example", net.ParseIP(ip)))
		})
	}
	require.NoError(t, protection.ValidateURL("https://203.0.113.1"))
	require.NoError(t, protection.ValidateDialIP("download.example", net.ParseIP("203.0.113.1")))
	require.Error(t, protection.ValidateDialIP("download.example", nil))
}

func TestSSRFProtectionPreservesExplicitIPPolicies(t *testing.T) {
	protection, err := NewSSRFProtection(true, false, true, nil, []string{"127.0.0.1/32"}, []string{"80"}, true)
	require.NoError(t, err)
	require.NoError(t, protection.ValidateDialIP("download.example", net.ParseIP("127.0.0.1")))
	require.Error(t, protection.ValidateDialIP("download.example", net.ParseIP("127.0.0.2")))
	protection.ApplyIPFilterForDomain = false
	require.NoError(t, protection.ValidateDialIP("operator-trusted.example", net.ParseIP("127.0.0.2")))
	require.Error(t, protection.ValidateDialIP("127.0.0.2", net.ParseIP("127.0.0.2")))
}

func TestSSRFProtectionSnapshotsListsAndRejectsInvalidPorts(t *testing.T) {
	domains, ips := []string{"allowed.example"}, []string{"203.0.113.1"}
	protection, err := NewSSRFProtection(false, true, true, domains, ips, []string{"80-81"}, true)
	require.NoError(t, err)
	domains[0], ips[0] = "changed.example", "127.0.0.1"
	require.True(t, protection.isDomainAllowed("allowed.example"))
	require.NoError(t, protection.ValidateDialIP("allowed.example", net.ParseIP("203.0.113.1")))
	require.Error(t, protection.ValidateURL("http://203.0.113.1:82"))
	_, err = NewSSRFProtection(false, false, false, nil, nil, []string{"65536"}, true)
	require.Error(t, err)
}

func TestSSRFProtectionAllowsGuangzhouInternalCOSOnly(t *testing.T) {
	protection, err := NewSSRFProtection(false, false, false, nil, nil, []string{"80", "443"}, true)
	require.NoError(t, err)
	gzCOSIP := net.ParseIP("169.254.0.47")
	imdsIP := net.ParseIP("169.254.169.254")

	require.NoError(t, protection.ValidateDialIP("beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com", gzCOSIP))
	require.NoError(t, protection.ValidateDialIP("beeftv-prod-1234567890.cos.ap-guangzhou.tencentcos.cn.", gzCOSIP))

	require.Error(t, protection.ValidateDialIP("beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com", imdsIP))
	require.Error(t, protection.ValidateDialIP("beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com", net.ParseIP("127.0.0.1")))
	require.Error(t, protection.ValidateDialIP("169.254.0.47", gzCOSIP))
	require.Error(t, protection.ValidateDialIP("evil.example", gzCOSIP))
	require.Error(t, protection.ValidateDialIP(".cos.ap-guangzhou.myqcloud.com", gzCOSIP))
	require.Error(t, protection.ValidateDialIP("cos.ap-guangzhou.myqcloud.com", gzCOSIP))

	// Explicit IP whitelist or blacklist remains enforced.
	blacklist, err := NewSSRFProtection(false, false, false, nil, []string{"169.254.0.47/32"}, []string{"443"}, true)
	require.NoError(t, err)
	require.Error(t, blacklist.ValidateDialIP("beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com", gzCOSIP))

	whitelist, err := NewSSRFProtection(false, false, true, nil, []string{"203.0.113.1/32"}, []string{"443"}, true)
	require.NoError(t, err)
	require.Error(t, whitelist.ValidateDialIP("beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com", gzCOSIP))

	// IsHostIPAllowed enforces explicit IP lists even when ApplyIPFilterForDomain is false
	// (the configuration used by reference image probes).
	probeBlacklist, err := NewSSRFProtection(false, false, false, nil, []string{"203.0.113.9/32", "169.254.0.47/32"}, []string{"443"}, false)
	require.NoError(t, err)
	require.False(t, probeBlacklist.IsHostIPAllowed("media.example.com", net.ParseIP("203.0.113.9")))
	require.False(t, probeBlacklist.IsHostIPAllowed("beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com", gzCOSIP))
	require.True(t, probeBlacklist.IsHostIPAllowed("media.example.com", net.ParseIP("203.0.113.10")))

	probeDefault, err := NewSSRFProtection(false, false, false, nil, nil, []string{"443"}, false)
	require.NoError(t, err)
	require.True(t, probeDefault.IsHostIPAllowed("beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com", gzCOSIP))
	require.False(t, probeDefault.IsHostIPAllowed("beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com", imdsIP))
}

func TestIsSSRFBlockedIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.5",
		"192.168.1.1",
		"169.254.169.254",
		"169.254.0.47",
		"100.64.0.1",
		"0.0.0.0",
		"0.1.2.3",
		"203.0.113.1",
		"240.0.0.1",
		"::1",
		"fe80::1",
		"fc00::1",
		"100::1",
		"64:ff9b::1",
		"2001:db8::1",
		"2002:7f00:1::1",
		"3fff::1",
		"::ffff:100.64.0.1",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		require.NotNil(t, ip, raw)
		require.True(t, IsSSRFBlockedIP(ip), "expected blocked: %s", raw)
	}
	require.True(t, IsSSRFBlockedIP(nil))

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"2606:2800:220:1:248:1893:25c8:1946",
	}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		require.NotNil(t, ip, raw)
		require.False(t, IsSSRFBlockedIP(ip), "expected allowed: %s", raw)
	}
}

func TestSSRFSafeDialContextRejectsPrivateAndReboundTargets(t *testing.T) {
	dialFn := NewSSRFSafeDialContext(SSRFDialOptions{
		LookupIP: func(_ context.Context, host string) ([]net.IPAddr, error) {
			switch host {
			case "rebind.example":
				return []net.IPAddr{
					{IP: net.ParseIP("93.184.216.34")},
					{IP: net.ParseIP("169.254.169.254")},
				}, nil
			case "local.example":
				return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
			default:
				return nil, &net.DNSError{Err: "no such host", Name: host}
			}
		},
	})

	for _, addr := range []string{
		"127.0.0.1:80",
		"169.254.169.254:80",
		"10.1.0.13:5432",
		"rebind.example:443",
		"local.example:80",
	} {
		conn, err := dialFn(context.Background(), "tcp", addr)
		require.Error(t, err, "expected SSRF rejection for %s", addr)
		require.Nil(t, conn)
	}
}

func TestSSRFSafeDialContextAllowHostBypassForConfiguredInternalCOS(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	_, port, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)

	dialFn := NewSSRFSafeDialContext(SSRFDialOptions{
		AllowHost: func(host string) bool {
			return host == "127.0.0.1"
		},
	})
	conn, err := dialFn(context.Background(), "tcp", net.JoinHostPort("127.0.0.1", port))
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}

func TestSSRFSafeDialContextAllowHostIPForGuangzhouCOSOnly(t *testing.T) {
	dialFn := NewSSRFSafeDialContext(SSRFDialOptions{
		AllowHostIP: IsAllowedGuangzhouInternalCOS,
		LookupIP: func(_ context.Context, host string) ([]net.IPAddr, error) {
			switch host {
			case "bucket-1234567890.cos.ap-guangzhou.myqcloud.com":
				return []net.IPAddr{{IP: net.ParseIP("169.254.0.47")}}, nil
			case "imds.cos.ap-guangzhou.myqcloud.com":
				return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
			case "evil.example":
				return []net.IPAddr{{IP: net.ParseIP("169.254.0.47")}}, nil
			default:
				return nil, &net.DNSError{Err: "no such host", Name: host}
			}
		},
	})
	for _, blocked := range []string{
		"imds.cos.ap-guangzhou.myqcloud.com:443",
		"evil.example:443",
		"169.254.0.47:443",
	} {
		conn, err := dialFn(context.Background(), "tcp", blocked)
		require.Error(t, err, blocked)
		require.Contains(t, err.Error(), "blocked")
		require.Nil(t, conn)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)
	allowedDial := NewSSRFSafeDialContext(SSRFDialOptions{
		AllowHostIP: func(host string, ip net.IP) bool {
			return host == "bucket-1234567890.cos.ap-guangzhou.myqcloud.com" && ip.Equal(net.ParseIP("127.0.0.1"))
		},
		LookupIP: func(_ context.Context, host string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		},
	})
	conn, err := allowedDial(context.Background(), "tcp", "bucket-1234567890.cos.ap-guangzhou.myqcloud.com:"+port)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}
