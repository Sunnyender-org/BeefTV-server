package service

import (
	"fmt"
	"html"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

const (
	globalEmailPaper  = "#F7F8F9"
	globalEmailCanvas = "#F4F5F7"
	globalEmailInk    = "#14171F"
	globalEmailSoft   = "#5A6270"
	globalEmailLine   = "#E2E4E8"
	globalEmailWhite  = "#FFFFFF"

	globalSiteURL       = "https://global.beefapi.com"
	globalConsoleURL    = "https://global.beefapi.com/console"
	globalDocsURL       = "https://global.beefapi.com/docs"
	globalPricingURL    = "https://global.beefapi.com/pricing"
	globalStatusURL     = "https://global.beefapi.com/status"
	globalTopupURL      = "https://global.beefapi.com/console/topup"
	globalSurveyFormURL = "https://forms.gle/7oL8omxgbH4vafFC9"
	// Hosted raster of the public-header monogram. Do not reuse
	// /logo.png or /email-logo.png: those are the domestic mark.
	globalEmailMarkURL = "https://global.beefapi.com/global/email-brand-mark.png"

	globalEmailFont = `'Schibsted Grotesk','Helvetica Neue',Arial,sans-serif`
	globalEmailMono = `'Geist Mono','SFMono-Regular',Menlo,Consolas,monospace`
)

// IsGlobalSiteUser reports whether transactional mail for this account should
// use the English global-site variant. Global registrations land in
// GlobalUserGroup; a later subscription can replace that group, so signup
// market is the durable fallback. userId <= 0 stays domestic.
func IsGlobalSiteUser(userId int) bool {
	if userId <= 0 {
		return false
	}
	group, err := model.GetUserGroup(userId, true)
	if err == nil && strings.EqualFold(strings.TrimSpace(group), GlobalUserGroup) {
		return true
	}
	if model.DB == nil {
		return false
	}
	var market string
	if err := model.DB.Model(&model.AnalyticsUserAttribution{}).
		Select("signup_market").
		Where("user_id = ?", userId).
		Limit(1).
		Scan(&market).Error; err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(market), SiteMarketGlobal)
}

func testerGreetingName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "there"
	}
	return name
}

func buildGlobalTesterIdleEmail(name string) (string, string) {
	console := html.EscapeString(globalConsoleURL)
	docs := html.EscapeString(globalDocsURL)
	body := globalEmailParagraph("Hi "+testerGreetingName(name)+",") +
		globalEmailParagraph("You registered for BeefAPI and we put test credit on the account. We haven't seen a request yet.") +
		globalEmailParagraph("No rush and no obligation to post anything. We invited you because you already work in Claude Code, Codex, or the OpenAI SDK — the useful part for us is you running it on something real and telling us if the docs, routing, or the receipt don't match.") +
		globalEmailParagraph("If you want to try it this week:") +
		fmt.Sprintf(
			`<p style="margin:0 0 14px;font-family:%s;font-size:15px;line-height:1.7;color:%s;">Console: <a href="%s" style="color:%s;text-decoration:underline;">%s</a><br>Docs: <a href="%s" style="color:%s;text-decoration:underline;">%s</a></p>`,
			globalEmailFont, globalEmailSoft, console, globalEmailInk, console, docs, globalEmailInk, docs,
		) +
		globalEmailParagraph("Create a key, send one call you'd send anyway, then open Usage. If something is unclear or wrong, reply to this email. That's enough.") +
		globalEmailParagraph("If this landed at a bad time, ignore it. The credit stays until we close the tester round.") +
		globalEmailParagraph("Thanks,") +
		globalEmailParagraph("BeefAPI Team")
	return "Your BeefAPI credit is sitting unused", renderGlobalEmail("Your credit is sitting unused", body, "Open console", globalConsoleURL)
}

func buildGlobalTesterSurveyEmail(name string) (string, string) {
	form := html.EscapeString(globalSurveyFormURL)
	body := globalEmailParagraph("Hi "+testerGreetingName(name)+",") +
		globalEmailParagraph("You've used about half of the tester credit on BeefAPI. That's the useful moment to ask how it actually feels — not at signup, and not after the credit is gone.") +
		globalEmailParagraph("This form is only for people who have already sent traffic. Who you are, what you ran, what was fine, what we should change first.") +
		fmt.Sprintf(
			`<p style="margin:0 0 14px;font-family:%s;font-size:15px;line-height:1.7;color:%s;"><a href="%s" style="color:%s;text-decoration:underline;">%s</a></p>`,
			globalEmailFont, globalEmailSoft, form, globalEmailInk, form,
		) +
		globalEmailParagraph("It should take a few minutes. A public post is not the ask.") +
		globalEmailParagraph("Thanks,") +
		globalEmailParagraph("BeefAPI Team")
	return "5 minutes on how BeefAPI is going", renderGlobalEmail("How BeefAPI is going", body, "Open the form", globalSurveyFormURL)
}

func buildGlobalWelcomeEmail(origin, userEmail string) (string, string) {
	escapedOrigin := html.EscapeString(origin)
	body := globalEmailParagraph(fmt.Sprintf("Hi %s,", userEmail)) +
		globalEmailParagraph("Your BeefAPI account is ready.") +
		fmt.Sprintf(`<p style="margin:0 0 14px;font-family:%s;font-size:15px;line-height:1.7;color:%s;">Sign in at <a href="%s" style="color:%s;text-decoration:underline;">%s</a> to create an API key and start sending requests.</p>`,
			globalEmailFont, globalEmailSoft, escapedOrigin, globalEmailInk, escapedOrigin) +
		globalEmailParagraph("If you did not create this account, you can ignore this email.")
	return "Your BeefAPI account is ready", renderGlobalEmail("Your account is ready", body, "Open console", globalConsoleURL)
}

func buildGlobalTopUpSuccessEmail(userEmail, paidUSD, creditedUSD, orderId, balanceUSD string) (string, string) {
	body := globalEmailParagraph(fmt.Sprintf("Hi %s,", userEmail)) +
		globalEmailParagraph(fmt.Sprintf("$%s was added to your account.", creditedUSD)) +
		globalEmailInfoCard(
			globalEmailInfoRow("Order", "#"+orderId),
			globalEmailInfoRow("Paid", "$"+paidUSD),
			globalEmailInfoRow("Balance", "$"+balanceUSD),
		)
	return "Your BeefAPI credit is ready", renderGlobalEmail("Your credit is ready", body, "View billing", globalTopupURL)
}

func buildGlobalSubscriptionSuccessEmail(userEmail, tierName, dailyQuotaDisplay string, durationDisplays ...string) (string, string) {
	durationDisplay := "1 month"
	if len(durationDisplays) > 0 && strings.TrimSpace(durationDisplays[0]) != "" {
		durationDisplay = englishDurationLabel(strings.TrimSpace(durationDisplays[0]))
	}
	tier := englishTierLabel(tierName)
	body := globalEmailParagraph(fmt.Sprintf("Hi %s,", userEmail)) +
		globalEmailParagraph(fmt.Sprintf("Your %s plan is now active.", tier)) +
		globalEmailInfoCard(
			globalEmailInfoRow("Daily credit", dailyQuotaDisplay),
			globalEmailInfoRow("Term", durationDisplay),
			globalEmailInfoRow("Refresh", "Every day at 00:00"),
		)
	return "Your BeefAPI plan is active", renderGlobalEmail("Your plan is active", body, "Open console", globalConsoleURL)
}

func buildGlobalSubscriptionRenewedEmail(userEmail, tierName, durationDisplay, endDate string, subscriptionId int) (string, string) {
	tier := englishTierLabel(tierName)
	renewURL := globalTopupURL
	if subscriptionId > 0 {
		renewURL = fmt.Sprintf("%s?renewal_subscription_id=%d", globalTopupURL, subscriptionId)
	}
	body := globalEmailParagraph(fmt.Sprintf("Hi %s,", userEmail)) +
		globalEmailParagraph(fmt.Sprintf("Your %s plan was renewed.", tier)) +
		globalEmailInfoCard(
			globalEmailInfoRow("Term", englishDurationLabel(durationDisplay)),
			globalEmailInfoRow("New end date", endDate),
		)
	return "Your BeefAPI plan was renewed", renderGlobalEmail("Your plan was renewed", body, "View plan", renewURL)
}

func buildGlobalExpiryReminderEmail(userEmail, tierName, expiresAt, daysLeft string, subscriptionId int) (string, string) {
	tier := englishTierLabel(tierName)
	renewURL := globalTopupURL
	if subscriptionId > 0 {
		renewURL = fmt.Sprintf("%s?renewal_subscription_id=%d", globalTopupURL, subscriptionId)
	}
	body := globalEmailParagraph(fmt.Sprintf("Hi %s,", userEmail)) +
		globalEmailParagraph(fmt.Sprintf("Your %s plan expires on %s (%s days left).", tier, expiresAt, daysLeft)) +
		globalEmailParagraph("After that, daily credit stops refreshing. Wallet credit still works.")
	return fmt.Sprintf("Your BeefAPI plan expires in %s days", daysLeft), renderGlobalEmail("Your plan is expiring", body, "Renew plan", renewURL)
}

func buildGlobalRiskCyberWarningNoticeEmail(userEmail string, detectedAt string, requestID string, modelName string) (string, string) {
	rows := []string{
		globalEmailInfoRow("When", detectedAt),
	}
	if strings.TrimSpace(modelName) != "" {
		rows = append(rows, globalEmailInfoRow("Model", strings.TrimSpace(modelName)))
	}
	if strings.TrimSpace(requestID) != "" {
		rows = append(rows, globalEmailInfoRow("Request ID", strings.TrimSpace(requestID)))
	}
	rows = append(rows, globalEmailInfoRow("Status", "This is a warning. Your account stays active."))
	body := globalEmailParagraph(fmt.Sprintf("Hi %s,", userEmail)) +
		globalEmailParagraph("A recent request was blocked by a safety check.") +
		globalEmailInfoCard(rows...) +
		globalEmailParagraph("If this happens again within 24 hours, your account may be paused. If you think this is a mistake, contact us from the console and include the request ID.")
	return "Safety warning from BeefAPI", renderGlobalEmail("Safety warning", body, "Open console", globalConsoleURL)
}

func buildGlobalRiskReviewNoticeEmail(userEmail, signalLabel, detectedAt, effectLine, categoryLine string) (string, string) {
	if strings.TrimSpace(effectLine) == "" {
		effectLine = "Your account is still active while we review this."
	}
	rows := []string{globalEmailInfoRow("Type", signalLabel)}
	if safeCategory := globalSafeCategoryLine(categoryLine); safeCategory != "" {
		rows = append(rows, globalEmailInfoRow("Category", safeCategory))
	}
	rows = append(rows,
		globalEmailInfoRow("When", detectedAt),
		globalEmailInfoRow("Status", effectLine),
	)
	body := globalEmailParagraph(fmt.Sprintf("Hi %s,", userEmail)) +
		globalEmailParagraph("A recent request was flagged by a safety check.") +
		globalEmailParagraph("We do not include the request content in this email.") +
		globalEmailInfoCard(rows...) +
		globalEmailParagraph("Please avoid sending requests that violate the provider's usage policies. If you think this is a mistake, contact us from the console.")
	return "Safety notice from BeefAPI", renderGlobalEmail("Safety notice", body, "Open console", globalConsoleURL)
}

func buildGlobalRiskAccountDisabledNoticeEmail(userEmail, signalLabel, categoryLine string) (string, string) {
	rows := []string{globalEmailInfoRow("Type", signalLabel)}
	if safeCategory := globalSafeCategoryLine(categoryLine); safeCategory != "" {
		rows = append(rows, globalEmailInfoRow("Category", safeCategory))
	}
	rows = append(rows, globalEmailInfoRow("Status", "Your account is paused."))
	body := globalEmailParagraph(fmt.Sprintf("Hi %s,", userEmail)) +
		globalEmailParagraph("Your account is paused after repeated safety-policy triggers.") +
		globalEmailParagraph("We do not include the request content in this email.") +
		globalEmailInfoCard(rows...) +
		globalEmailParagraph("If you think this is a mistake, contact us from the console.")
	return "Your BeefAPI account is paused", renderGlobalEmail("Account paused", body, "Open console", globalConsoleURL)
}

func buildGlobalRiskAccountTemporaryDisabledNoticeEmail(userEmail, signalLabel, categoryLine, restoreAt string) (string, string) {
	rows := []string{globalEmailInfoRow("Type", signalLabel)}
	if safeCategory := globalSafeCategoryLine(categoryLine); safeCategory != "" {
		rows = append(rows, globalEmailInfoRow("Category", safeCategory))
	}
	rows = append(rows,
		globalEmailInfoRow("Status", "Your account is paused for 6 hours."),
		globalEmailInfoRow("Turns back on", restoreAt),
	)
	body := globalEmailParagraph(fmt.Sprintf("Hi %s,", userEmail)) +
		globalEmailParagraph("Your account is paused for 6 hours after a safety-policy trigger.") +
		globalEmailParagraph("We do not include the request content in this email.") +
		globalEmailInfoCard(rows...) +
		globalEmailParagraph("It will turn back on automatically. We will email you when that happens.")
	return "Your BeefAPI account is paused for 6 hours", renderGlobalEmail("Account paused for 6 hours", body, "Open console", globalConsoleURL)
}

func buildGlobalRiskAccountRestoredNoticeEmail(userEmail string) (string, string) {
	body := globalEmailParagraph(fmt.Sprintf("Hi %s,", userEmail)) +
		globalEmailParagraph("Your account is active again.") +
		globalEmailParagraph("Please follow the usage policies so this does not happen again.")
	return "Your BeefAPI account is active again", renderGlobalEmail("Account active again", body, "Open console", globalConsoleURL)
}

func englishRiskEffectLine(effectLine string) string {
	switch strings.TrimSpace(effectLine) {
	case "", "当前已进入人工审核，暂未影响账号使用。":
		return "Your account is still active while we review this."
	default:
		if containsCJK(effectLine) {
			return "Your account is still active while we review this."
		}
		return strings.TrimSpace(effectLine)
	}
}

func globalSafeCategoryLine(categoryLine string) string {
	if containsCJK(categoryLine) {
		return ""
	}
	return strings.TrimSpace(categoryLine)
}

func containsCJK(text string) bool {
	for _, r := range text {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func englishRiskSignalLabel(signal string) string {
	switch signal {
	case model.RiskSignalIdentifierBlocked:
		return "Safety identifier block"
	case model.RiskSignalPolicyViolation:
		return "Provider safety block"
	case model.RiskSignalModerationFlagged:
		return "Content safety notice"
	case model.RiskSignalManualTempDisableUser:
		return "Account paused"
	case model.RiskSignalManualTempRestoreUser:
		return "Account restored"
	case model.RiskSignalAutoTempDisableUser:
		return "Account paused automatically"
	case model.RiskSignalAutoDisableUser:
		return "Account paused automatically"
	default:
		return "Safety notice"
	}
}

func englishTierLabel(tierName string) string {
	switch strings.TrimSpace(tierName) {
	case "精选会员":
		return "Select"
	case "特选会员":
		return "Choice"
	case "极佳会员":
		return "Prime"
	case "和牛会员":
		return "Wagyu"
	default:
		if strings.TrimSpace(tierName) == "" {
			return "plan"
		}
		return strings.TrimSpace(tierName)
	}
}

func englishDurationLabel(display string) string {
	display = strings.TrimSpace(display)
	var n int
	var unit string
	if _, err := fmt.Sscanf(display, "%d %s", &n, &unit); err != nil {
		return display
	}
	switch unit {
	case "个月":
		return fmt.Sprintf("%d %s", n, pluralEnglish(n, "month", "months"))
	case "年":
		return fmt.Sprintf("%d %s", n, pluralEnglish(n, "year", "years"))
	case "天":
		return fmt.Sprintf("%d %s", n, pluralEnglish(n, "day", "days"))
	case "小时":
		return fmt.Sprintf("%d %s", n, pluralEnglish(n, "hour", "hours"))
	case "分钟":
		return fmt.Sprintf("%d %s", n, pluralEnglish(n, "minute", "minutes"))
	case "秒":
		return fmt.Sprintf("%d %s", n, pluralEnglish(n, "second", "seconds"))
	default:
		return display
	}
}

func pluralEnglish(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func formatGlobalTopUpCreditUSD(amount int64) string {
	if common.QuotaPerUnit > 0 && float64(amount) >= common.QuotaPerUnit {
		return fmt.Sprintf("%.2f", float64(amount)/common.QuotaPerUnit)
	}
	return fmt.Sprintf("%d", amount)
}

func substituteNotifyValues(content string, values []interface{}) string {
	for _, value := range values {
		content = strings.Replace(content, dto.ContentValueParam, fmt.Sprintf("%v", value), 1)
	}
	return content
}

func renderGlobalEmailNotify(data dto.Notify) (string, string) {
	switch data.Type {
	case dto.NotifyTypeQuotaExceed:
		remaining := ""
		if len(data.Values) > 1 {
			remaining = fmt.Sprintf("%v", data.Values[1])
		}
		body := globalEmailParagraph("Your remaining credit is running low.")
		if remaining != "" {
			body += globalEmailParagraph("Current balance: " + remaining + ".")
		}
		body += globalEmailParagraph("Top up to keep using the API.")
		return "Your BeefAPI credit is running low", renderGlobalEmail("Credit running low", body, "Top up", globalTopupURL)
	case dto.NotifyTypeActivityReward:
		body := globalEmailParagraph(substituteNotifyValues(data.Content, data.Values))
		body += globalEmailParagraph("Open the console to see the details.")
		return "A credit was added to your account", renderGlobalEmail("Credit added", body, "Open console", globalConsoleURL)
	default:
		content := substituteNotifyValues(data.Content, data.Values)
		title := strings.TrimSpace(data.Title)
		if title == "" {
			title = "BeefAPI notice"
		}
		return title, renderGlobalEmail(title, content, "", "")
	}
}

func renderGlobalEmail(title, bodyHTML, ctaText, ctaURL string) string {
	ctaHTML := ""
	if ctaText != "" && ctaURL != "" {
		ctaHTML = fmt.Sprintf(
			`<table cellpadding="0" cellspacing="0" border="0" style="margin:28px 0 4px;"><tr><td align="center" bgcolor="%s" style="background:%s;border-radius:999px;padding:14px 22px;mso-padding-alt:14px 22px;font-family:%s;font-size:15px;font-weight:700;line-height:1.2;"><a href="%s" style="color:%s;text-decoration:none;font-family:%s;font-weight:700;font-size:15px;line-height:1.2;"><span style="color:%s;font-family:%s;">%s</span></a></td></tr></table>`,
			globalEmailInk, globalEmailInk, globalEmailFont,
			html.EscapeString(ctaURL),
			globalEmailWhite, globalEmailFont, globalEmailWhite, globalEmailFont,
			html.EscapeString(ctaText),
		)
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width,initial-scale=1.0"><title>%s</title>
<style type="text/css">@media only screen and (max-width:480px){.g-pad{padding-left:24px !important;padding-right:24px !important;}.g-title{font-size:22px !important;}}</style>
</head>
<body style="margin:0;padding:0;background:%s;font-family:%s;color:%s;-webkit-font-smoothing:antialiased;">
<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%%" style="background:%s;padding:40px 16px;font-family:%s;">
<tr><td align="center">
  <table role="presentation" cellpadding="0" cellspacing="0" border="0" width="600" style="max-width:600px;width:100%%;background:%s;border:1px solid %s;border-radius:8px;overflow:hidden;font-family:%s;">
    <tr><td class="g-pad" style="padding:24px 40px 20px;font-family:%s;">
      <table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>
        <td valign="middle" style="padding-right:11px;line-height:0;"><img src="%s" width="36" height="21" alt="" style="display:block;border:0;width:36px;height:21px;"></td>
        <td valign="middle" style="font-family:%s;font-size:20px;font-weight:700;color:%s;letter-spacing:-0.02em;line-height:1;"><a href="%s" style="color:%s;text-decoration:none;font-family:%s;font-weight:700;font-size:20px;letter-spacing:-0.02em;">BeefAPI</a></td>
      </tr></table>
    </td></tr>
    <tr><td class="g-pad" style="padding:8px 40px 36px;font-family:%s;">
      <h1 class="g-title" style="margin:0 0 16px;font-size:26px;font-weight:500;color:%s;line-height:1.15;letter-spacing:-0.03em;font-family:%s;">%s</h1>
      <div style="font-size:16px;line-height:1.58;color:%s;font-family:%s;">%s</div>
      %s
    </td></tr>
    <tr><td class="g-pad" style="padding:20px 40px 24px;border-top:1px solid %s;font-family:%s;font-size:13px;font-weight:600;color:%s;line-height:1.4;">
      <a href="%s" style="color:%s;text-decoration:none;">Pricing</a>
      &nbsp;&nbsp;<a href="%s" style="color:%s;text-decoration:none;">Docs</a>
      &nbsp;&nbsp;<a href="%s" style="color:%s;text-decoration:none;">Status</a>
    </td></tr>
  </table>
</td></tr>
</table>
</body></html>`,
		html.EscapeString(title),
		globalEmailCanvas, globalEmailFont, globalEmailInk,
		globalEmailCanvas, globalEmailFont,
		globalEmailWhite, globalEmailLine, globalEmailFont,
		globalEmailFont,
		html.EscapeString(globalEmailMarkURL),
		globalEmailFont, globalEmailInk, html.EscapeString(globalSiteURL), globalEmailInk, globalEmailFont,
		globalEmailFont,
		globalEmailInk, globalEmailFont, html.EscapeString(title),
		globalEmailSoft, globalEmailFont, bodyHTML,
		ctaHTML,
		globalEmailLine, globalEmailFont, globalEmailSoft,
		globalPricingURL, globalEmailSoft,
		globalDocsURL, globalEmailSoft,
		globalStatusURL, globalEmailSoft,
	)
}

func globalEmailParagraph(text string) string {
	return fmt.Sprintf(`<p style="margin:0 0 14px;font-family:%s;font-size:15px;line-height:1.7;color:%s;">%s</p>`, globalEmailFont, globalEmailSoft, html.EscapeString(text))
}

func globalEmailInfoRow(label, value string) string {
	return fmt.Sprintf(
		`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%%" style="border-bottom:1px solid %s;"><tr><td align="left" style="padding:10px 0;font-family:%s;font-size:14px;color:%s;">%s</td><td align="right" style="padding:10px 0;font-family:%s;font-size:14px;color:%s;font-weight:500;">%s</td></tr></table>`,
		globalEmailLine,
		globalEmailFont, globalEmailSoft, html.EscapeString(label),
		globalEmailFont, globalEmailInk, html.EscapeString(value),
	)
}

func globalEmailInfoCard(rows ...string) string {
	return fmt.Sprintf(
		`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%%" style="background:%s;border:1px solid %s;border-radius:8px;margin:18px 0;font-family:%s;"><tr><td style="padding:6px 18px;">%s</td></tr></table>`,
		globalEmailPaper, globalEmailLine, globalEmailFont, strings.Join(rows, ""),
	)
}
