package service

import (
	"strings"
	"testing"
	"unicode"
)

func TestUseGlobalEmailVariant(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		site SiteContext
		want bool
	}{
		{name: "empty site stays domestic", site: SiteContext{}, want: false},
		{name: "domestic host stays domestic", site: ResolveSiteContext("beefapi.com"), want: false},
		{name: "global host uses english", site: ResolveSiteContext("global.beefapi.com"), want: true},
		{name: "global localhost uses english", site: ResolveSiteContext("global.localhost"), want: true},
		{name: "market-only global uses english", site: SiteContext{Market: SiteMarketGlobal}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := useGlobalEmailVariant(tc.site); got != tc.want {
				t.Fatalf("useGlobalEmailVariant(%+v) = %v, want %v", tc.site, got, tc.want)
			}
		})
	}
}

func TestBuildEmailVerificationMail(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		site        SiteContext
		systemName  string
		code        string
		minutes     int
		wantSubject string
		wantContent string
	}{
		{
			name:        "domestic keeps existing chinese copy",
			site:        ResolveSiteContext("beefapi.com"),
			systemName:  "BeefAPI",
			code:        "123456",
			minutes:     10,
			wantSubject: "BeefAPI邮箱验证邮件",
			wantContent: "<p>您好，你正在进行BeefAPI邮箱验证。</p>" +
				"<p>您的验证码为: <strong>123456</strong></p>" +
				"<p>验证码 10 分钟内有效，如果不是本人操作，请忽略。</p>",
		},
		{
			name:        "custom system name stays on domestic subject",
			site:        SiteContext{},
			systemName:  "CustomGate",
			code:        "654321",
			minutes:     15,
			wantSubject: "CustomGate邮箱验证邮件",
			wantContent: "<p>您好，你正在进行CustomGate邮箱验证。</p>" +
				"<p>您的验证码为: <strong>654321</strong></p>" +
				"<p>验证码 15 分钟内有效，如果不是本人操作，请忽略。</p>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			subject, content := BuildEmailVerificationMail(tc.site, tc.systemName, tc.code, tc.minutes)
			if subject != tc.wantSubject {
				t.Fatalf("subject = %q, want %q", subject, tc.wantSubject)
			}
			if content != tc.wantContent {
				t.Fatalf("content = %q, want %q", content, tc.wantContent)
			}
		})
	}
}

func TestBuildEmailVerificationMailGlobalEnglish(t *testing.T) {
	t.Parallel()
	subject, content := BuildEmailVerificationMail(ResolveSiteContext("global.beefapi.com"), "IgnoredName", "ABC123", 10)
	if subject != "Your BeefAPI verification code" {
		t.Fatalf("subject = %q", subject)
	}
	assertGlobalTransactionalEmail(t, subject, content)
	for _, want := range []string{"ABC123", "10 minutes", "verify your email", globalEmailMarkURL} {
		if !strings.Contains(content, want) {
			t.Fatalf("expected content to contain %q, got %q", want, content)
		}
	}
}

func TestBuildPasswordResetLink(t *testing.T) {
	t.Parallel()
	email := "user@example.com"
	token := "reset-token"
	domestic := BuildPasswordResetLink(ResolveSiteContext("beefapi.com"), "https://beefapi.com", email, token)
	if domestic != "https://beefapi.com/user/reset?email=user%40example.com&token=reset-token" {
		t.Fatalf("domestic link = %q", domestic)
	}
	// Domestic must keep ServerAddress as-is, including a trailing slash.
	slashed := BuildPasswordResetLink(SiteContext{}, "https://beefapi.com/", email, token)
	if slashed != "https://beefapi.com//user/reset?email=user%40example.com&token=reset-token" {
		t.Fatalf("domestic trailing-slash link = %q", slashed)
	}
	global := BuildPasswordResetLink(ResolveSiteContext("global.beefapi.com"), "https://beefapi.com", email, token)
	if global != "https://global.beefapi.com/user/reset?email=user%40example.com&token=reset-token" {
		t.Fatalf("global link = %q", global)
	}
	beeftv := BuildPasswordResetLink(ResolveSiteContext("beeftv.cn"), "https://beefapi.com", email, token)
	if beeftv != "https://beeftv.cn/user/reset?email=user%40example.com&token=reset-token" {
		t.Fatalf("beeftv link = %q", beeftv)
	}
	plusEmail := BuildPasswordResetLink(ResolveSiteContext("beeftv.cn"), "https://beefapi.com", "alice+tag@example.com", "tok+1")
	if plusEmail != "https://beeftv.cn/user/reset?email=alice%2Btag%40example.com&token=tok%2B1" {
		t.Fatalf("plus-escaped link = %q", plusEmail)
	}
}

func TestBuildPasswordResetMail(t *testing.T) {
	t.Parallel()
	link := "https://beefapi.com/user/reset?email=a@b.com&token=tok"
	subject, content := BuildPasswordResetMail(ResolveSiteContext("beefapi.com"), "BeefAPI", link, 10)
	wantSubject := "BeefAPI密码重置"
	wantContent := "<p>您好，你正在进行BeefAPI密码重置。</p>" +
		"<p>点击 <a href='" + link + "'>此处</a> 进行密码重置。</p>" +
		"<p>如果链接无法点击，请尝试点击下面的链接或将其复制到浏览器中打开：<br> " + link + " </p>" +
		"<p>重置链接 10 分钟内有效，如果不是本人操作，请忽略。</p>"
	if subject != wantSubject {
		t.Fatalf("subject = %q, want %q", subject, wantSubject)
	}
	if content != wantContent {
		t.Fatalf("content = %q, want %q", content, wantContent)
	}
}

func TestBuildPasswordResetMailGlobalEnglish(t *testing.T) {
	t.Parallel()
	link := "https://global.beefapi.com/user/reset?email=a@b.com&token=tok"
	subject, content := BuildPasswordResetMail(ResolveSiteContext("global.beefapi.com"), "IgnoredName", link, 10)
	if subject != "Your BeefAPI password reset" {
		t.Fatalf("subject = %q", subject)
	}
	assertGlobalTransactionalEmail(t, subject, content)
	for _, want := range []string{
		"reset your BeefAPI password",
		"https://global.beefapi.com/user/reset?email=a@b.com&amp;token=tok",
		"10 minutes",
		"Reset password",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("expected content to contain %q, got %q", want, content)
		}
	}
}

func TestBuildWelcomeEmailVariants(t *testing.T) {
	t.Parallel()
	email := "user@example.com"

	domesticSubject, domesticHTML := buildWelcomeEmail(ResolveSiteContext("beefapi.com"), email)
	if domesticSubject != "欢迎加入 BeefAPI 🥩" {
		t.Fatalf("domestic subject = %q", domesticSubject)
	}
	for _, want := range []string{"欢迎来到 BeefAPI", email, "立即体验", qqGroup, logoURL} {
		if !strings.Contains(domesticHTML, want) {
			t.Fatalf("expected domestic welcome to contain %q", want)
		}
	}

	globalSubject, globalHTML := buildWelcomeEmail(ResolveSiteContext("global.beefapi.com"), email)
	if globalSubject != "Your BeefAPI account is ready" {
		t.Fatalf("global subject = %q", globalSubject)
	}
	assertGlobalTransactionalEmail(t, globalSubject, globalHTML)
	for _, want := range []string{"https://global.beefapi.com", "API key", "Sign in"} {
		if !strings.Contains(globalHTML, want) {
			t.Fatalf("expected global welcome to contain %q, got %q", want, globalHTML)
		}
	}
	for _, forbidden := range []string{qqGroup, "立即体验", "牛肉粉", logoURL} {
		if strings.Contains(globalHTML, forbidden) {
			t.Fatalf("global welcome leaked domestic copy %q", forbidden)
		}
	}
}

func assertGlobalTransactionalEmail(t *testing.T, subject, content string) {
	t.Helper()
	visible := stripEmailStyleBlocks(content)
	visible = strings.ReplaceAll(visible, "<!DOCTYPE html>", "")
	if strings.Contains(subject, "!") || strings.Contains(visible, "!") {
		t.Fatalf("global email must not use exclamation marks: subject=%q content=%q", subject, content)
	}
	if containsHan(subject) || containsHan(content) {
		t.Fatalf("global email must be English: subject=%q content=%q", subject, content)
	}
	for _, emoji := range []string{"🥩", "🎉"} {
		if strings.Contains(subject, emoji) || strings.Contains(content, emoji) {
			t.Fatalf("global email must not include %q", emoji)
		}
	}
	if !strings.Contains(content, "<!DOCTYPE html>") {
		t.Fatal("expected HTML wrapper")
	}
	if !strings.Contains(content, globalEmailFont) {
		t.Fatal("expected system font stack")
	}
}

func stripEmailStyleBlocks(content string) string {
	for {
		start := strings.Index(content, "<style")
		if start < 0 {
			return content
		}
		end := strings.Index(content[start:], "</style>")
		if end < 0 {
			return content[:start]
		}
		content = content[:start] + content[start+end+len("</style>"):]
	}
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
