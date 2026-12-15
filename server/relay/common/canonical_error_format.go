package common

import (
	"github.com/QuantumNous/new-api/types"
)

// FormatCanonicalError renders a deterministic localized message and stable public
// code for any CanonicalError without re-running raw-string regex classifiers.
func FormatCanonicalError(c *types.CanonicalError, zh bool) (message string, publicCode string, isGeneric bool, ok bool) {
	if c == nil {
		return "", "", false, false
	}
	msg := c.PublicMessageZH
	if !zh {
		msg = c.PublicMessageEN
	}
	code := c.PublicCode
	if msg == "" && c.Policy != nil {
		k := mediaPolicyKey{direction: c.Policy.Direction, media: c.Policy.Media, cause: c.Policy.Cause}
		msg = formatMediaPolicyMessage(k, zh)
		if code == "" {
			code = canonicalMediaPolicyCode(k)
		}
	}
	if msg == "" {
		return "", code, c.IsGenericTemplate, false
	}
	return msg, code, c.IsGenericTemplate, true
}
