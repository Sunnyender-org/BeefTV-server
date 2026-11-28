package common

import "github.com/QuantumNous/new-api/constant"

const defaultAnonymousRequestBodyLimitKB = 512

// GetAnonymousRequestBodyLimitBytes returns the body cap for endpoints that are
// reachable without authentication — payment provider callbacks, register,
// login, the email/OAuth bind handshakes and setup.
//
// Those handlers read the request body before any credential exists, so before
// this cap they were an unauthenticated memory/disk amplification primitive
// (GHSA-v828-m3pf-vq9q). A negative ANONYMOUS_REQUEST_BODY_LIMIT_KB disables
// the cap, matching the upstream escape hatch; 0 keeps the default so a
// zero-valued config can never silently widen the surface.
func GetAnonymousRequestBodyLimitBytes() int64 {
	limitKB := constant.AnonymousRequestBodyLimitKB
	if limitKB < 0 {
		return 0
	}
	if limitKB == 0 {
		limitKB = defaultAnonymousRequestBodyLimitKB
	}
	return int64(limitKB) << 10
}
