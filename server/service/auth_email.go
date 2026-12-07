package service

import (
	"fmt"
	"html"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/constant"
)

func useGlobalEmailVariant(site SiteContext) bool {
	return site.SiteVariant == "global" || site.Market == SiteMarketGlobal
}

func globalPublicOrigin(site SiteContext) string {
	for _, candidate := range []string{site.AppOrigin, site.PublicOrigin} {
		if origin := strings.TrimRight(strings.TrimSpace(candidate), "/"); origin != "" {
			return origin
		}
	}
	return globalSiteURL
}

func BuildEmailBindVerificationMail(site SiteContext, systemName, code string, validMinutes int, oldAddress bool) (string, string) {
	if site.Market == SiteMarketEnterprise || site.Brand == "beeftv" {
		message := "你正在将此邮箱绑定到 BeefTV 账号。"
		if oldAddress {
			message = "你正在更换 BeefTV 账号的邮箱。请使用此验证码确认原邮箱的所有权。"
		}
		return beefTVAuthMail("确认账号邮箱", message, code, validMinutes)
	}

	return BuildEmailVerificationMail(site, systemName, code, validMinutes)
}

func BuildEmailVerificationMail(site SiteContext, systemName, code string, validMinutes int) (subject string, content string) {
	if site.Market == SiteMarketEnterprise || site.Brand == "beeftv" {
		return beefTVAuthMail("邮箱验证", "你正在验证 BeefTV 账号邮箱。", code, validMinutes)
	}
	if !useGlobalEmailVariant(site) {
		return fmt.Sprintf("%s邮箱验证邮件", systemName),
			fmt.Sprintf("<p>您好，你正在进行%s邮箱验证。</p>"+
				"<p>您的验证码为: <strong>%s</strong></p>"+
				"<p>验证码 %d 分钟内有效，如果不是本人操作，请忽略。</p>", systemName, code, validMinutes)
	}
	safeCode := html.EscapeString(code)
	body := globalEmailParagraph("Use this code to verify your email for BeefAPI.") +
		fmt.Sprintf(
			`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%%" style="margin:8px 0 18px;"><tr><td align="left" style="font-family:%s;font-size:28px;font-weight:600;letter-spacing:4px;line-height:1.3;color:%s;">%s</td></tr></table>`,
			globalEmailMono, globalEmailInk, safeCode,
		) +
		globalEmailParagraph(fmt.Sprintf("This code expires in %d minutes. If you did not request it, you can ignore this email.", validMinutes))
	subject = "Your BeefAPI verification code"
	return subject, renderGlobalEmail("Your verification code", body, "", "")
}

func BuildPasswordResetLink(site SiteContext, serverAddress, email, token string) string {
	origin := serverAddress
	if useGlobalEmailVariant(site) {
		origin = globalPublicOrigin(site)
	}
	if site.Market == SiteMarketEnterprise {
		origin = constant.BeefTVCNOrigin
	}
	return fmt.Sprintf("%s/user/reset?email=%s&token=%s", origin, url.QueryEscape(email), url.QueryEscape(token))
}

func BuildPasswordResetMail(site SiteContext, systemName, resetLink string, validMinutes int) (subject string, content string) {
	if site.Market == SiteMarketEnterprise || site.Brand == "beeftv" {
		return beefTVResetMail(resetLink, validMinutes)
	}
	if !useGlobalEmailVariant(site) {
		return fmt.Sprintf("%s密码重置", systemName),
			fmt.Sprintf("<p>您好，你正在进行%s密码重置。</p>"+
				"<p>点击 <a href='%s'>此处</a> 进行密码重置。</p>"+
				"<p>如果链接无法点击，请尝试点击下面的链接或将其复制到浏览器中打开：<br> %s </p>"+
				"<p>重置链接 %d 分钟内有效，如果不是本人操作，请忽略。</p>", systemName, resetLink, resetLink, validMinutes)
	}
	escapedLink := html.EscapeString(resetLink)
	body := globalEmailParagraph("Use this link to reset your BeefAPI password.") +
		globalEmailParagraph(fmt.Sprintf("This link expires in %d minutes. If you did not request it, you can ignore this email.", validMinutes)) +
		fmt.Sprintf(`<p style="margin:18px 0 0;font-family:%s;font-size:13px;line-height:1.6;color:%s;word-break:break-all;">%s</p>`, globalEmailFont, globalEmailSoft, escapedLink)
	subject = "Your BeefAPI password reset"
	return subject, renderGlobalEmail("Reset your password", body, "Reset password", resetLink)
}
