package common

import (
	"net/url"
	"testing"

	"github.com/pquerna/otp/totp"
	"time"
)

func TestBeefTVTOTPBrandPreservesVerification(t *testing.T) {
	key, err := GenerateTOTPSecretWithIssuer("creator@example.invalid", "BeefTV")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(key.URL())
	if err != nil || u.Query().Get("issuer") != "BeefTV" {
		t.Fatalf("wrong issuer: %v", err)
	}
	code, err := totp.GenerateCode(key.Secret(), time.Now())
	if err != nil || !ValidateTOTPCode(key.Secret(), code) {
		t.Fatal("branded issuer changed TOTP verification")
	}
}
