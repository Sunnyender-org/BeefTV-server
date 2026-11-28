package common

import (
	"errors"
	"strings"
	"testing"
)

func TestMaskEmailRecipientsMasksEachRecipient(t *testing.T) {
	input := "alice@example.com;bob@corp.test"

	masked := maskEmailRecipients(input)
	if strings.Contains(masked, "alice@example.com") || strings.Contains(masked, "bob@corp.test") {
		t.Fatalf("masked recipients leaked raw address: %q", masked)
	}
	if masked != "***@example.com;***@corp.test" {
		t.Fatalf("unexpected masked recipients: %q", masked)
	}
}

func TestMaskEmailRecipientsMasksErrorDetails(t *testing.T) {
	input := "smtp rejected RCPT TO:<Alice@Example.COM>, fallback bob@corp.test"

	masked := maskEmailRecipients(input)
	if strings.Contains(masked, "Alice@Example.COM") || strings.Contains(masked, "bob@corp.test") {
		t.Fatalf("masked error leaked raw address: %q", masked)
	}
	if !strings.Contains(masked, "***@Example.COM") || !strings.Contains(masked, "***@corp.test") {
		t.Fatalf("expected masked addresses in error, got %q", masked)
	}
}

func TestValidateSMTPAccountPoolRequiresToken(t *testing.T) {
	input := `[{"server":"smtp.feishu.cn","port":465,"account":"support@example.com","from":"support@example.com"}]`

	err := ValidateSMTPAccountPoolJSON(input)
	if err == nil {
		t.Fatal("expected missing token to fail validation")
	}
	if !strings.Contains(err.Error(), "缺少 token") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func withSMTPAccountPoolTestState(t *testing.T, pool string) {
	t.Helper()

	oldPool := SMTPAccountPool
	oldBeefTVPool := BeefTVSMTPAccountPool
	oldServer := SMTPServer
	oldPort := SMTPPort
	oldSSLEnabled := SMTPSSLEnabled
	oldForceAuthLogin := SMTPForceAuthLogin
	smtpSenderStatsMu.Lock()
	oldStats := smtpSenderStats
	smtpSenderStats = map[string]*smtpSenderRuntimeStat{}
	smtpSenderStatsMu.Unlock()
	t.Cleanup(func() {
		SMTPAccountPool = oldPool
		BeefTVSMTPAccountPool = oldBeefTVPool
		SMTPServer = oldServer
		SMTPPort = oldPort
		SMTPSSLEnabled = oldSSLEnabled
		SMTPForceAuthLogin = oldForceAuthLogin
		smtpSenderStatsMu.Lock()
		smtpSenderStats = oldStats
		smtpSenderStatsMu.Unlock()
	})

	SMTPServer = "smtp.feishu.cn"
	SMTPPort = 465
	SMTPSSLEnabled = true
	SMTPForceAuthLogin = true
	SMTPAccountPool = pool
	BeefTVSMTPAccountPool = ""
}

func TestReserveSMTPSenderSkipsDailyLimit(t *testing.T) {
	withSMTPAccountPoolTestState(t, `[
		{"account":"a@example.com","from":"a@example.com","token":"token-a","daily_limit":1},
		{"account":"b@example.com","from":"b@example.com","token":"token-b","daily_limit":10}
	]`)

	first, err := reserveSMTPSender(map[string]bool{})
	if err != nil {
		t.Fatalf("reserve first sender: %v", err)
	}
	if first.Config.Account != "a@example.com" {
		t.Fatalf("first sender = %q, want a@example.com", first.Config.Account)
	}
	finishSMTPSenderReservation(first, nil)

	second, err := reserveSMTPSender(map[string]bool{})
	if err != nil {
		t.Fatalf("reserve second sender: %v", err)
	}
	if second.Config.Account != "b@example.com" {
		t.Fatalf("second sender = %q, want b@example.com", second.Config.Account)
	}
}

func TestSendEmailWithPoolRetriesNextSender(t *testing.T) {
	withSMTPAccountPoolTestState(t, `[
		{"account":"a@example.com","from":"a@example.com","token":"token-a","daily_limit":10},
		{"account":"b@example.com","from":"b@example.com","token":"token-b","daily_limit":10}
	]`)

	var attempts []string
	fakeSend := func(sender SMTPSenderConfig, subject string, receiver string, content string) error {
		attempts = append(attempts, sender.Account)
		if sender.Account == "a@example.com" {
			return errors.New("temporary smtp failure")
		}
		return nil
	}

	if err := sendEmailWithPoolUsing("subject", "user@example.com", "content", fakeSend); err != nil {
		t.Fatalf("sendEmailWithPool returned error: %v", err)
	}
	if len(attempts) != 2 {
		t.Fatalf("attempt count = %d, want 2 (%v)", len(attempts), attempts)
	}
	if attempts[0] != "a@example.com" || attempts[1] != "b@example.com" {
		t.Fatalf("attempts = %v, want [a@example.com b@example.com]", attempts)
	}
}

func TestReserveSMTPSenderReturnsErrorWhenPoolExhausted(t *testing.T) {
	withSMTPAccountPoolTestState(t, `[
		{"account":"a@example.com","from":"a@example.com","token":"token-a","daily_limit":1}
	]`)

	first, err := reserveSMTPSender(map[string]bool{})
	if err != nil {
		t.Fatalf("reserve first sender: %v", err)
	}
	finishSMTPSenderReservation(first, nil)

	_, err = reserveSMTPSender(map[string]bool{})
	if err == nil {
		t.Fatal("expected exhausted pool error")
	}
	if !strings.Contains(err.Error(), "暂无可用发件邮箱") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateBeefTVSMTPAccountPool(t *testing.T) {
	withSMTPAccountPoolTestState(t, "")
	for _, tc := range []struct {
		name, pool string
		valid      bool
	}{
		{"unset", "", true},
		{"verified domain", `[{"account":"auth@beefapi.com","from":"notifications@beeftv.app","token":"fixture"}]`, true},
		{"default from account", `[{"account":"notifications@beeftv.app","token":"fixture"}]`, true},
		{"other brand", `[{"account":"auth@beefapi.com","token":"fixture"}]`, false},
		{"subdomain", `[{"account":"notifications@mail.beeftv.app","token":"fixture"}]`, false},
		{"lookalike", `[{"account":"notifications@beeftv.app.invalid","token":"fixture"}]`, false},
		{"empty pool", `[]`, false},
		{"disabled only", `[{"disabled":true}]`, false},
		{"missing credential", `[{"account":"notifications@beeftv.app"}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateBeefTVSMTPAccountPoolJSON(tc.pool); (err == nil) != tc.valid {
				t.Fatalf("validation = %v, want valid = %v", err, tc.valid)
			}
		})
	}
}

func TestBeefTVSMTPDoesNotFallbackWhenConfigured(t *testing.T) {
	withSMTPAccountPoolTestState(t, `[{"account":"legacy@beefapi.com","token":"fixture"}]`)
	BeefTVSMTPAccountPool = `[{"account":"notifications@beeftv.app","token":"fixture","daily_limit":1}]`
	senders, err := normalizeBeefTVSMTPAccountPool(BeefTVSMTPAccountPool)
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := reserveSMTPSenderFrom(senders, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	finishSMTPSenderReservation(reservation, nil)
	err = SendEmailWithDisplayName("BeefTV", "test", "recipient@example.invalid", "test")
	if err == nil || !strings.Contains(err.Error(), "暂无可用发件邮箱") {
		t.Fatalf("expected exhausted BeefTV pool error, got %v", err)
	}
	// Invalid persisted config also fails before any legacy SMTP attempt.
	BeefTVSMTPAccountPool = SMTPAccountPool
	if err := SendEmailWithDisplayName("BeefTV", "test", "recipient@example.invalid", "test"); err == nil || !strings.Contains(err.Error(), "beeftv.app") {
		t.Fatalf("expected domain validation error, got %v", err)
	}
}
