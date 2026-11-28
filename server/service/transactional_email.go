package service

// Transactional email senders for user-lifecycle events:
// - Welcome on register
// - Top-up succeeded
// - Subscription (membership) succeeded
// - Subscription expiring soon (driven by a cron — implemented separately)
//
// These are deliberately NOT routed through NotifyUser because they're
// transactional (receipts, welcomes) — users cannot opt out via NotifyType.
// Each send runs in a gopool goroutine so a slow / failed SMTP send never
// blocks the originating request (payment, register, etc.).
//
// Templates and the tier-naming map were Ender-approved in
// EMAIL_TEMPLATES_DRAFT.md (2026-05). Visual layout is HTML with the BeefAPI
// brand color and logo — designed for transactional email clients
// (table-based, inline styles, mobile-tolerant max-width 600px).

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"

	"github.com/bytedance/gopkg/util/gopool"
)

// ------------------------------------------------------------------
// HTML email layout
// ------------------------------------------------------------------

const (
	brandOrange = "#F97316"
	// logoURL deliberately uses a separate path from the site's /logo.png so
	// it lives outside QQ Mail / Gmail / Outlook image-proxy caches that were
	// keyed off the older upstream-default `/logo.png` content. If the email
	// logo ever needs to change, swap the file (or rename the path here).
	logoURL    = "https://beefapi.com/email-logo.png"
	siteURL    = "https://beefapi.com"
	consoleURL = "https://beefapi.com/console"
	topupURL   = "https://beefapi.com/console/topup"
	qqGroup    = "912022855"

	// Shared font stack for HTML emails. Latin fonts listed before Chinese
	// fonts so each glyph picks its best-rendering family. Inlined on every
	// text-bearing element because email clients (esp. Outlook) reset style
	// inheritance through <table> wrappers.
	emailFontStack = `-apple-system,BlinkMacSystemFont,'Helvetica Neue',Helvetica,Arial,'PingFang SC','Microsoft YaHei',sans-serif`
)

// renderEmail wraps `bodyHTML` (a complete inner-content fragment composed by
// the caller) in the shared BeefAPI HTML email layout: header (logo + brand),
// body, footer (team signature + QQ group). The caller is responsible for
// HTML-escaping any untrusted text it composes into bodyHTML.
//
// title is rendered as the <h1> at the top of the body. ctaText/ctaURL, when
// both non-empty, render as an orange call-to-action button under the body.
func renderEmail(title, bodyHTML, ctaText, ctaURL string) string {
	ctaHTML := ""
	if ctaText != "" && ctaURL != "" {
		// Outlook-bulletproof button pattern: padding declared on the <td>
		// (Outlook respects td padding but mangles anchor padding), with
		// mso-padding-alt as a belt-and-suspenders hint for older Outlook.
		// font-family + color declared on td AND on the inner <a> + <span>
		// because Outlook resets style inheritance through nested table cells.
		ctaHTML = fmt.Sprintf(
			`<table cellpadding="0" cellspacing="0" border="0" style="margin:28px 0 8px;"><tr><td align="center" bgcolor="%s" style="background:%s;border-radius:8px;padding:13px 28px;mso-padding-alt:13px 28px;font-family:%s;font-size:15px;font-weight:500;line-height:1.4;"><a href="%s" style="color:#ffffff;text-decoration:none;font-family:%s;font-weight:500;font-size:15px;line-height:1.4;"><span style="color:#ffffff;font-family:%s;">%s</span></a></td></tr></table>`,
			brandOrange, brandOrange, emailFontStack,
			html.EscapeString(ctaURL),
			emailFontStack, emailFontStack,
			html.EscapeString(ctaText),
		)
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width,initial-scale=1.0"><title>%s</title></head>
<body style="margin:0;padding:0;background:#f5f5f5;font-family:%s;color:#1a1a1a;-webkit-font-smoothing:antialiased;">
<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%%" style="background:#f5f5f5;padding:40px 16px;font-family:%s;">
<tr><td align="center">
  <table role="presentation" cellpadding="0" cellspacing="0" border="0" width="600" style="max-width:600px;width:100%%;background:#ffffff;border-radius:14px;overflow:hidden;box-shadow:0 2px 10px rgba(0,0,0,0.04);font-family:%s;">
    <tr><td style="padding:28px 40px 22px;border-bottom:1px solid #f0f0f0;font-family:%s;">
      <img src="%s" alt="BeefAPI" width="36" height="36" style="vertical-align:middle;border-radius:8px;border:0;display:inline-block;">
      <span style="font-size:19px;font-weight:600;color:#1a1a1a;margin-left:12px;vertical-align:middle;letter-spacing:-0.2px;font-family:%s;">BeefAPI</span>
    </td></tr>
    <tr><td style="padding:32px 40px 36px;font-family:%s;">
      <h1 style="margin:0 0 18px;font-size:22px;font-weight:600;color:#1a1a1a;line-height:1.4;font-family:%s;">%s</h1>
      <div style="font-size:15px;line-height:1.7;color:#444;font-family:%s;">%s</div>
      %s
    </td></tr>
    <tr><td style="padding:22px 40px;border-top:1px solid #f0f0f0;background:#fafafa;font-size:13px;color:#888;line-height:1.6;font-family:%s;">
      <div style="margin-bottom:6px;color:#666;">—— BeefAPI 团队</div>
      <div>有问题加 QQ 群 <strong style="color:#1a1a1a;">%s</strong> 交流</div>
    </td></tr>
  </table>
</td></tr>
</table>
</body></html>`,
		html.EscapeString(title),
		emailFontStack, emailFontStack, emailFontStack, emailFontStack,
		logoURL,
		emailFontStack, emailFontStack, emailFontStack,
		html.EscapeString(title),
		emailFontStack, bodyHTML,
		ctaHTML,
		emailFontStack,
		qqGroup,
	)
}

// paragraph renders one user-text paragraph with consistent margins. Text is
// HTML-escaped — pass plain text only. font-family is declared inline because
// Outlook resets style inheritance through nested table cells.
func paragraph(text string) string {
	return fmt.Sprintf(`<p style="margin:0 0 14px;font-family:%s;font-size:15px;line-height:1.7;color:#444;">%s</p>`, emailFontStack, html.EscapeString(text))
}

// infoRow renders one label/value row inside a card as a nested presentation
// table (NOT flex — Outlook desktop ignores display:flex). Label is muted
// left-aligned; value is emphasized right-aligned. font-family declared on
// each <td>.
func infoRow(label, value string) string {
	return fmt.Sprintf(
		`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%%" style="border-bottom:1px solid #f0f0f0;"><tr><td align="left" style="padding:10px 0;font-family:%s;font-size:14px;color:#888;">%s</td><td align="right" style="padding:10px 0;font-family:%s;font-size:14px;color:#1a1a1a;font-weight:500;">%s</td></tr></table>`,
		emailFontStack, html.EscapeString(label),
		emailFontStack, html.EscapeString(value),
	)
}

// infoCard wraps a sequence of infoRows in a subtle gray panel.
func infoCard(rows ...string) string {
	return fmt.Sprintf(
		`<table role="presentation" cellpadding="0" cellspacing="0" border="0" width="100%%" style="background:#fafafa;border-radius:10px;margin:18px 0;font-family:%s;"><tr><td style="padding:6px 18px;">%s</td></tr></table>`,
		emailFontStack, strings.Join(rows, ""),
	)
}

// bulletList renders <ul> with bullets. Each entry is HTML-escaped. Outlook
// strips style inheritance through table cells so font-family is declared on
// both the <ul> and each <li>.
func bulletList(items ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<ul style="margin:0 0 14px;padding-left:20px;color:#444;line-height:1.8;font-family:%s;font-size:15px;">`, emailFontStack)
	for _, it := range items {
		fmt.Fprintf(&b, `<li style="font-family:%s;color:#444;">%s</li>`, emailFontStack, html.EscapeString(it))
	}
	b.WriteString(`</ul>`)
	return b.String()
}

// ------------------------------------------------------------------
// Async dispatch
// ------------------------------------------------------------------

// asyncSend dispatches a transactional email in a goroutine. Failures are
// logged but do NOT bubble up — the caller's request must not fail because
// of a downstream email error.
//
// content is expected to be valid HTML (the renderEmail helper output);
// common.SendEmail emits Content-Type: text/html so we send it as-is.
//
// The recipient address is intentionally omitted from this log path because
// common.SendEmail already logs the receiver on failure; emitting it here
// would duplicate PII.
func transactionalEmailHash(email string) string {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])[:16]
}

func auditTransactionalEmail(tag string, userId int, to string, event string, err error) {
	msg := fmt.Sprintf(
		"transactional email audit tag=%s user_id=%d email_hash=%s event=%s",
		tag,
		userId,
		transactionalEmailHash(to),
		event,
	)
	if err != nil {
		msg += fmt.Sprintf(" error_type=%T error=%q", err, sanitizeTransactionalEmailError(err, to))
	}
	common.SysLog(msg)
}

func sanitizeTransactionalEmailError(err error, email string) string {
	if err == nil {
		return ""
	}
	detail := err.Error()
	normalized := strings.ToLower(strings.TrimSpace(email))
	for _, candidate := range []string{email, strings.TrimSpace(email), normalized} {
		if candidate != "" {
			detail = strings.ReplaceAll(detail, candidate, "[email]")
		}
	}
	return detail
}

func asyncSend(subject, to, htmlContent, tag string) {
	asyncSendForUser(0, subject, to, htmlContent, tag)
}

func asyncSendForUser(userId int, subject, to, htmlContent, tag string, audiences ...string) {
	asyncSendForUserWithResult(userId, subject, to, htmlContent, tag, nil, nil, audiences...)
}

var sendTransactionalEmail = common.SendEmail
var sendBeefTVTransactionalEmail = func(subject, to, content string) error {
	return common.SendEmailWithDisplayName("BeefTV", subject, to, content)
}

func asyncSendForUserWithResult(userId int, subject, to, htmlContent, tag string, onSuccess func(), onFailure func(error), audiences ...string) {
	if to == "" {
		auditTransactionalEmail(tag, userId, to, "skipped_empty_recipient", nil)
		return
	}
	auditTransactionalEmail(tag, userId, to, "triggered", nil)
	send := sendTransactionalEmail
	if emailBrandName(audiences...) == "BeefTV" {
		send = sendBeefTVTransactionalEmail
	}
	gopool.Go(func() {
		if err := send(subject, to, htmlContent); err != nil {
			if onFailure != nil {
				onFailure(err)
			}
			auditTransactionalEmail(tag, userId, to, "smtp_error", err)
			common.SysError(fmt.Sprintf("transactional email send failed [%s]: %s", tag, sanitizeTransactionalEmailError(err, to)))
			return
		}
		if onSuccess != nil {
			onSuccess()
		}
		auditTransactionalEmail(tag, userId, to, "smtp_ok", nil)
	})
}

// ------------------------------------------------------------------
// Tier branding (per EMAIL_TEMPLATES_DRAFT.md — 牛肉分级方向)
// ------------------------------------------------------------------

var tierPerkLine = map[string]string{
	"精选会员": "精选级,日常尝鲜刚刚好。",
	"特选会员": "特选级,日常主力,大多数场景撑得住。",
	"极佳会员": "Prime 级,重度使用毫不手软。",
	"和牛会员": "顶级和牛 A5 —— 最高规格、最豪场景。",
}

func perkLineFor(tierName string) string {
	if line, ok := tierPerkLine[tierName]; ok {
		return line
	}
	return "每天 0 点自动刷新额度,可以放心用。"
}

// ------------------------------------------------------------------
// ① 注册成功 —— 欢迎邮件
// ------------------------------------------------------------------

// SendWelcomeEmail fires the welcome email after a successful registration.
// Safe to call inline — does not block.
func SendWelcomeEmail(userEmail string) {
	SendWelcomeEmailForUser(0, userEmail)
}

func SendWelcomeEmailForUser(userId int, userEmail string) {
	SendWelcomeEmailForUserOnSite(userId, userEmail, SiteContext{})
}

func SendWelcomeEmailForUserOnSite(userId int, userEmail string, site SiteContext) {
	if userEmail == "" {
		auditTransactionalEmail("welcome", userId, userEmail, "skipped_empty_recipient", nil)
		return
	}
	// Callers without a request-scoped site context pass an empty SiteContext;
	// fall back to the durable per-user signal so global accounts still get
	// English mail.
	if site.Market == "" && site.SiteVariant == "" {
		site = SiteContextForMarket(accountEmailMarket(userId))
		if accountEmailAudience(userId) == "beeftv" {
			site = ResolveSiteContext("beeftv.app")
		}
	}
	subject, htmlContent := buildWelcomeEmail(site, userEmail)
	asyncSendForUser(userId, subject, userEmail, htmlContent, "welcome", site.Market)
}

func SendGlobalTesterIdleEmail(userId int, email, name string) {
	if email == "" {
		auditTransactionalEmail("tester_idle", userId, email, "skipped_empty_recipient", nil)
		return
	}
	subject, htmlContent := buildGlobalTesterIdleEmail(name)
	asyncSendForUser(userId, subject, email, htmlContent, "tester_idle")
}

func SendGlobalTesterSurveyEmail(userId int, email, name string) {
	if email == "" {
		auditTransactionalEmail("tester_survey", userId, email, "skipped_empty_recipient", nil)
		return
	}
	subject, htmlContent := buildGlobalTesterSurveyEmail(name)
	asyncSendForUser(userId, subject, email, htmlContent, "tester_survey")
}

func buildWelcomeEmail(site SiteContext, userEmail string) (string, string) {
	if site.Market == SiteMarketEnterprise || site.Brand == "beeftv" {
		return buildBeefTVWelcomeEmail(userEmail)
	}
	if useGlobalEmailVariant(site) {
		return buildGlobalWelcomeEmail(globalPublicOrigin(site), userEmail)
	}
	body := paragraph(fmt.Sprintf("Hi %s,", userEmail)) +
		paragraph("欢迎来到 BeefAPI —— 用顶级 AI,像点一碗牛肉粉一样简单。") +
		paragraph("账号已开通,你现在可以:") +
		bulletList(
			"在控制台领取每日免费额度",
			"Claude / GPT / Codex 全家桶,一个 Key 全搞定",
			"升级会员,每天稳定额度,价格 5 折起",
		)
	htmlContent := renderEmail("欢迎来到 BeefAPI 🥩", body, "立即体验", consoleURL)
	return "欢迎加入 BeefAPI 🥩", htmlContent
}

// ------------------------------------------------------------------
// ② 充值到账 —— 钱包到账邮件
// ------------------------------------------------------------------

// SendTopUpReceiptForOrder is the convenience entry point for payment-callback
// callsites that have (userId, moneyRMB, usdAmount, orderId) in scope but not
// the user's email or post-credit wallet balance. It does the email + balance
// lookups itself and dispatches the receipt.
//
//   - userId:    the user receiving the top-up
//   - moneyRMB:  RMB the user paid (float — formatted to two decimals)
//   - usdAmount: USD credited to the wallet (int64 — as stored on
//     topUp.Amount; formatted as an integer in the receipt)
//   - orderId:   the merchant trade / order number
//
// Failures (user not found, quota lookup error) are silent — the payment must
// not be reported failed because we couldn't email the receipt. The actual
// SMTP send is dispatched async inside SendTopUpSuccessEmail.
func SendTopUpReceiptForOrder(userId int, moneyRMB float64, usdAmount int64, orderId string) {
	// The persisted order owns the receipt's market, not the account's signup
	// site or mutable resource group. Do not send a misleading fallback receipt.
	order := model.GetTopUpByTradeNo(orderId)
	if order == nil || order.UserId != userId || order.Status != "success" {
		auditTransactionalEmail("topup", userId, "", "skipped_unverified_order", nil)
		return
	}
	moneyRMB, usdAmount = order.Money, order.Amount
	email, err := model.GetUserEmail(userId)
	if err != nil {
		auditTransactionalEmail("topup", userId, email, "recipient_lookup_error", err)
		return
	}
	if email == "" {
		auditTransactionalEmail("topup", userId, email, "skipped_empty_recipient", nil)
		return
	}
	// Fresh DB read so the receipt reflects post-credit balance (including any
	// promo bonus applied after the base credit) rather than a stale cache.
	if order.WalletMarket() == SiteMarketEnterprise {
		quotaNow, err := model.GetUserQuotaForMarket(userId, model.WalletMarketEnterprise, true)
		if err != nil {
			auditTransactionalEmail("topup", userId, email, "wallet_lookup_error", err)
			return
		}
		subject, content := buildBeefTVTopUpEmail(email, fmt.Sprintf("%.2f", order.Money), fmt.Sprintf("%.2f", float64(order.Amount)), order.TradeNo, fmt.Sprintf("%.2f", float64(quotaNow)/common.QuotaPerUnit))
		if order.PaymentMethod == "anyway" && order.ProductKey == model.EnterpriseCardCreditProductID {
			subject, content = buildBeefTVCardTopUpEmail(email, fmt.Sprintf("%.2f", order.Money), model.EnterpriseCardCreditValue(order.Amount), order.TradeNo, fmt.Sprintf("%.2f", float64(quotaNow)/common.QuotaPerUnit))
		}
		asyncSendForUser(userId, subject, email, content, "topup", SiteMarketEnterprise)
		return
	}
	if order.WalletMarket() == SiteMarketGlobal {
		quotaNow, _ := model.GetUserQuotaForMarket(userId, model.WalletMarketGlobal, true)
		subject, content := buildGlobalTopUpSuccessEmail(
			email,
			fmt.Sprintf("%.2f", moneyRMB),
			formatGlobalTopUpCreditUSD(usdAmount),
			orderId,
			fmt.Sprintf("%.2f", float64(quotaNow)/common.QuotaPerUnit),
		)
		asyncSendForUser(userId, subject, email, content, "topup")
		return
	}
	quotaNow, _ := model.GetUserQuota(userId, true)
	sendDomesticTopUpEmail(
		userId,
		email,
		fmt.Sprintf("%.2f", moneyRMB),
		strconv.FormatInt(usdAmount, 10),
		orderId,
		fmt.Sprintf("%.2f", float64(quotaNow)/common.QuotaPerUnit),
	)
}

// SendTopUpSuccessEmail fires after a successful wallet top-up.
//   - amountRMB:  the RMB amount the user paid (string, formatted)
//   - usdAmount:  USD equivalent credited to wallet (string, formatted)
//   - orderId:    the trade / order number
//   - balanceUSD: current wallet balance AFTER credit (string, formatted)
func SendTopUpSuccessEmail(userEmail, amountRMB, usdAmount, orderId, balanceUSD string) {
	SendTopUpSuccessEmailForUser(0, userEmail, amountRMB, usdAmount, orderId, balanceUSD)
}

func SendTopUpSuccessEmailForUser(userId int, userEmail, amountRMB, usdAmount, orderId, balanceUSD string) {
	if userEmail == "" {
		auditTransactionalEmail("topup", userId, userEmail, "skipped_empty_recipient", nil)
		return
	}
	if IsGlobalSiteUser(userId) {
		subject, htmlContent := buildGlobalTopUpSuccessEmail(userEmail, amountRMB, usdAmount, orderId, balanceUSD)
		asyncSendForUser(userId, subject, userEmail, htmlContent, "topup")
		return
	}
	sendDomesticTopUpEmail(userId, userEmail, amountRMB, usdAmount, orderId, balanceUSD)
}

func sendDomesticTopUpEmail(userId int, userEmail, amountRMB, usdAmount, orderId, balanceUSD string) {
	body := paragraph(fmt.Sprintf("Hi %s,", userEmail)) +
		paragraph(fmt.Sprintf("充值已到账:¥%s(钱包 +$%s)。", amountRMB, usdAmount)) +
		infoCard(
			infoRow("订单号", "#"+orderId),
			infoRow("钱包余额", "$"+balanceUSD),
		)
	htmlContent := renderEmail("充值已到账", body, "查看账单", topupURL)
	asyncSendForUser(userId, fmt.Sprintf("充值到账 · ¥%s —— BeefAPI", amountRMB), userEmail, htmlContent, "topup")
}

// ------------------------------------------------------------------
// ③ 会员订阅成功 —— 订阅生效邮件
// ------------------------------------------------------------------

// SendSubscriptionSuccessEmail fires after a successful subscription purchase.
//   - tierName:           the plan title (e.g. 精选会员 / 特选会员 / ...)
//   - dailyQuotaDisplay:  the per-day quota shown verbatim (caller formats it
//     — e.g. "$5.00" or "无限"); kept as a free-form
//     string so the template can show non-currency values
//     like "无限" without breaking the "$" prefix.
func SendSubscriptionSuccessEmail(userEmail, tierName, dailyQuotaDisplay string, durationDisplays ...string) {
	SendSubscriptionSuccessEmailForUser(0, userEmail, tierName, dailyQuotaDisplay, durationDisplays...)
}

func SendSubscriptionSuccessEmailForUser(userId int, userEmail, tierName, dailyQuotaDisplay string, durationDisplays ...string) {
	if userEmail == "" {
		auditTransactionalEmail("subscription", userId, userEmail, "skipped_empty_recipient", nil)
		return
	}
	if IsGlobalSiteUser(userId) {
		subject, htmlContent := buildGlobalSubscriptionSuccessEmail(userEmail, tierName, dailyQuotaDisplay, durationDisplays...)
		asyncSendForUser(userId, subject, userEmail, htmlContent, "subscription")
		return
	}
	subject, htmlContent := buildSubscriptionSuccessEmail(userEmail, tierName, dailyQuotaDisplay, durationDisplays...)
	asyncSendForUser(userId, subject, userEmail, htmlContent, "subscription")
}

func buildSubscriptionSuccessEmail(userEmail, tierName, dailyQuotaDisplay string, durationDisplays ...string) (string, string) {
	durationDisplay := "1 个月"
	if len(durationDisplays) > 0 && strings.TrimSpace(durationDisplays[0]) != "" {
		durationDisplay = strings.TrimSpace(durationDisplays[0])
	}
	body := paragraph(fmt.Sprintf("Hi %s,", userEmail)) +
		paragraph(fmt.Sprintf("恭喜你成为 BeefAPI %s 🎉", tierName)) +
		infoCard(
			infoRow("每日额度", dailyQuotaDisplay),
			infoRow("有效期", durationDisplay),
			infoRow("刷新时间", "每天 0 点"),
		) +
		paragraph(perkLineFor(tierName))
	htmlContent := renderEmail("恭喜成为 "+tierName, body, "开始享用", consoleURL)
	return fmt.Sprintf("🥩 恭喜成为 BeefAPI %s", tierName), htmlContent
}

// subscriptionResetPeriodDaily is the QuotaResetPeriod value that signals
// daily-resetting plans. The current activation-email template is locked to
// the daily/monthly tier shape (精选/特选/极佳/和牛); plans that don't reset
// daily skip the email rather than display a misleading "每日额度" line.
const subscriptionResetPeriodDaily = "daily"

func subscriptionDurationDisplay(plan *model.SubscriptionPlan, durationMultiplier int) string {
	if plan == nil {
		return ""
	}
	durationMultiplier = model.NormalizeSubscriptionDurationMultiplier(durationMultiplier)
	durationValue := plan.DurationValue * durationMultiplier
	switch plan.DurationUnit {
	case model.SubscriptionDurationYear:
		return fmt.Sprintf("%d 年", durationValue)
	case model.SubscriptionDurationMonth:
		return fmt.Sprintf("%d 个月", durationValue)
	case model.SubscriptionDurationDay:
		return fmt.Sprintf("%d 天", durationValue)
	case model.SubscriptionDurationHour:
		return fmt.Sprintf("%d 小时", durationValue)
	case model.SubscriptionDurationCustom:
		seconds := plan.CustomSeconds * int64(durationMultiplier)
		switch {
		case seconds > 0 && seconds%(24*60*60) == 0:
			return fmt.Sprintf("%d 天", seconds/(24*60*60))
		case seconds > 0 && seconds%(60*60) == 0:
			return fmt.Sprintf("%d 小时", seconds/(60*60))
		case seconds > 0 && seconds%60 == 0:
			return fmt.Sprintf("%d 分钟", seconds/60)
		case seconds > 0:
			return fmt.Sprintf("%d 秒", seconds)
		}
	}
	return ""
}

// init registers the subscription-activation hook on the model package so a
// pending→success transition in CompleteSubscriptionOrder dispatches the
// activation email. The actual work runs inside gopool.Go so the
// subscription-payment webhook ACK isn't delayed by SMTP latency.
func init() {
	model.SubscriptionActivatedHook = func(userId int, plan *model.SubscriptionPlan, durationMultiplier int) {
		if plan == nil {
			return
		}
		// Capture the fields we need now; the goroutine reads no shared mutable
		// state (plan is freshly loaded inside the activating transaction).
		title := plan.Title
		totalAmount := plan.TotalAmount
		resetPeriod := plan.QuotaResetPeriod
		durationDisplay := subscriptionDurationDisplay(plan, durationMultiplier)
		gopool.Go(func() {
			// Template is daily-reset specific; for other reset periods the
			// "每日额度 / 每天 0 点 刷新" copy would mislead. Skip silently.
			if !strings.EqualFold(resetPeriod, subscriptionResetPeriodDaily) || totalAmount <= 0 {
				return
			}
			email, err := model.GetUserEmail(userId)
			if err != nil {
				auditTransactionalEmail("subscription", userId, email, "recipient_lookup_error", err)
				return
			}
			if email == "" {
				auditTransactionalEmail("subscription", userId, email, "skipped_empty_recipient", nil)
				return
			}
			dq := fmt.Sprintf("$%.2f", float64(totalAmount)/common.QuotaPerUnit)
			SendSubscriptionSuccessEmailForUser(userId, email, title, dq, durationDisplay)
		})
	}
	model.SubscriptionRenewedHook = func(userId int, plan *model.SubscriptionPlan, durationMultiplier int, subscriptionId int, endTime int64) {
		if plan == nil {
			return
		}
		title := plan.Title
		durationDisplay := subscriptionDurationDisplay(plan, durationMultiplier)
		gopool.Go(func() {
			email, err := model.GetUserEmail(userId)
			if err != nil {
				auditTransactionalEmail("subscription_renewal", userId, email, "recipient_lookup_error", err)
				return
			}
			if email == "" {
				auditTransactionalEmail("subscription_renewal", userId, email, "skipped_empty_recipient", nil)
				return
			}
			endDate := time.Unix(endTime, 0).Format("2006-01-02")
			if IsGlobalSiteUser(userId) {
				subject, htmlContent := buildGlobalSubscriptionRenewedEmail(email, title, durationDisplay, endDate, subscriptionId)
				asyncSendForUser(userId, subject, email, htmlContent, "subscription_renewal")
				return
			}
			body := paragraph(fmt.Sprintf("Hi %s,", email)) + paragraph(fmt.Sprintf("你的 BeefAPI %s 已续购成功。", title)) +
				infoCard(infoRow("续购时长", durationDisplay), infoRow("新的到期日", endDate)) + paragraph("会员权益已连续生效，无需再次操作。")
			url := fmt.Sprintf("%s?renewal_subscription_id=%d", topupURL, subscriptionId)
			htmlContent := renderEmail("会员续购成功", body, "查看会员", url)
			asyncSendForUser(userId, fmt.Sprintf("BeefAPI %s 续购成功", title), email, htmlContent, "subscription_renewal")
		})
	}
}

// ------------------------------------------------------------------
// ④ 会员即将到期 —— 到期提醒邮件
// ------------------------------------------------------------------
// Note: the cron task that scans subscriptions and calls this sender is
// deferred to a follow-up commit (Slice D in the email-templates plan).

// SendExpiryReminderEmail fires for a subscription that's expiring soon.
//   - tierName:  the plan title
//   - expiresAt: formatted expiry date (e.g. "2026-06-22")
//   - daysLeft:  used in the subject line, e.g. "3"
func SendExpiryReminderEmail(userEmail, tierName, expiresAt, daysLeft string) {
	SendExpiryReminderEmailForUser(0, userEmail, tierName, expiresAt, daysLeft)
}

func SendExpiryReminderEmailForUser(userId int, userEmail, tierName, expiresAt, daysLeft string) {
	SendExpiryReminderEmailForSubscription(userId, userEmail, tierName, expiresAt, daysLeft, 0)
}

func SendExpiryReminderEmailForSubscription(userId int, userEmail, tierName, expiresAt, daysLeft string, subscriptionId int) {
	SendExpiryReminderEmailForAction(userId, userEmail, tierName, expiresAt, daysLeft, subscriptionId, 0)
}

func SendExpiryReminderEmailForAction(userId int, userEmail, tierName, expiresAt, daysLeft string, subscriptionId int, actionId int) {
	if userEmail == "" {
		auditTransactionalEmail("expiry", userId, userEmail, "skipped_empty_recipient", nil)
		return
	}
	if IsGlobalSiteUser(userId) {
		subject, htmlContent := buildGlobalExpiryReminderEmail(userEmail, tierName, expiresAt, daysLeft, subscriptionId)
		asyncSendForUserWithResult(userId, subject, userEmail, htmlContent, "expiry", func() {
			if actionId > 0 {
				_ = model.MarkSubscriptionRenewalActionSent(actionId)
			}
		}, func(err error) {
			if actionId > 0 {
				_ = model.MarkSubscriptionRenewalActionFailed(actionId, fmt.Sprintf("%T", err))
			}
		})
		return
	}
	body := paragraph(fmt.Sprintf("Hi %s,", userEmail)) +
		paragraph(fmt.Sprintf("你的 BeefAPI %s 将在 %s 到期,还剩 %s 天。", tierName, expiresAt, daysLeft)) +
		paragraph("到期后:") +
		bulletList(
			"当日会员额度停止刷新",
			"钱包余额仍可继续使用",
			"随时续订即可恢复每日额度",
		)
	renewURL := topupURL
	if subscriptionId > 0 {
		renewURL = fmt.Sprintf("%s?renewal_subscription_id=%d", topupURL, subscriptionId)
	}
	htmlContent := renderEmail("会员即将到期", body, "立即续订", renewURL)
	asyncSendForUserWithResult(userId, fmt.Sprintf("你的 BeefAPI %s 还剩 %s 天", tierName, daysLeft), userEmail, htmlContent, "expiry", func() {
		if actionId > 0 {
			_ = model.MarkSubscriptionRenewalActionSent(actionId)
		}
	}, func(err error) {
		if actionId > 0 {
			_ = model.MarkSubscriptionRenewalActionFailed(actionId, fmt.Sprintf("%T", err))
		}
	})
}

// ------------------------------------------------------------------
// ⑤ 风控审核提醒 —— 请求触发上游安全策略
// ------------------------------------------------------------------

func riskReviewSignalLabel(signal string) string {
	switch signal {
	case model.RiskSignalIdentifierBlocked:
		return "OpenAI 安全标识异常"
	case model.RiskSignalPolicyViolation:
		return "上游安全策略拦截"
	case model.RiskSignalModerationFlagged:
		return "内容安全检测提醒"
	case model.RiskSignalManualTempDisableUser:
		return "账号临时停用"
	case model.RiskSignalManualTempRestoreUser:
		return "账号自动恢复"
	case model.RiskSignalAutoTempDisableUser:
		return "账号自动临时停用"
	case model.RiskSignalAutoDisableUser:
		return "账号自动停用"
	default:
		return "安全策略提醒"
	}
}

func riskReviewDetectedAtText(detectedAt time.Time) string {
	if detectedAt.IsZero() {
		return "-"
	}
	return detectedAt.Local().Format("2006-01-02 15:04:05")
}

func buildRiskCyberWarningNoticeEmail(userEmail string, detectedAt time.Time, requestID string, modelName string, markets ...string) (string, string) {
	brand := emailBrandName(markets...)
	infoRows := []string{
		infoRow("触发类型", "OpenAI Cyber Policy"),
		infoRow("触发时间", riskReviewDetectedAtText(detectedAt)),
	}
	if strings.TrimSpace(modelName) != "" {
		infoRows = append(infoRows, infoRow("模型", strings.TrimSpace(modelName)))
	}
	if strings.TrimSpace(requestID) != "" {
		infoRows = append(infoRows, infoRow("Request ID", strings.TrimSpace(requestID)))
	}
	infoRows = append(infoRows, infoRow("当前状态", "本次预警不会停用你的账号。"))

	body := paragraph(fmt.Sprintf("Hi %s,", userEmail)) +
		paragraph("这是一次 Cyber Policy 首次安全预警：你的请求触发了上游 OpenAI 的网络安全策略。") +
		paragraph(brand+" 不会在邮件中展示你的具体请求内容。请检查近期调用，停止继续提交可能违反上游安全政策的请求。") +
		infoCard(infoRows...) +
		paragraph("24 小时内再次触发可能导致账号临时停用；账号从自动临时停用中恢复后，再次出现真实 Cyber Policy 事件将导致账号永久停用。") +
		paragraph("如果你认为这是误判，可以在控制台联系我们，并提供上方 Request ID。")
	return brand + " Cyber 首次安全预警", renderAccountEmail("Cyber 首次安全预警", body, "查看控制台", markets...)
}

func SendRiskCyberWarningNoticeForUser(userId int, detectedAt time.Time, requestID string, modelName string, audiences ...string) {
	email, err := model.GetUserEmail(userId)
	if err != nil {
		auditTransactionalEmail("risk_cyber_warning", userId, email, "recipient_lookup_error", err)
		return
	}
	SendRiskCyberWarningNoticeEmailForUser(userId, email, detectedAt, requestID, modelName, audiences...)
}

func SendRiskCyberWarningNoticeEmailForUser(userId int, userEmail string, detectedAt time.Time, requestID string, modelName string, audiences ...string) {
	if userEmail == "" {
		auditTransactionalEmail("risk_cyber_warning", userId, userEmail, "skipped_empty_recipient", nil)
		return
	}
	audience := riskEmailAudience(userId, audiences...)
	if audience == SiteMarketGlobal {
		subject, htmlContent := buildGlobalRiskCyberWarningNoticeEmail(userEmail, riskReviewDetectedAtText(detectedAt), requestID, modelName)
		asyncSendForUser(userId, subject, userEmail, htmlContent, "risk_cyber_warning", audience)
		return
	}
	subject, htmlContent := buildRiskCyberWarningNoticeEmail(userEmail, detectedAt, requestID, modelName, audience)
	asyncSendForUser(userId, subject, userEmail, htmlContent, "risk_cyber_warning", audience)
}

func buildRiskReviewNoticeEmail(userEmail, signal string, detectedAt time.Time, effectLine string, categoryLine string, markets ...string) (string, string) {
	brand := emailBrandName(markets...)
	if strings.TrimSpace(effectLine) == "" {
		effectLine = "当前已进入人工审核，暂未影响账号使用。"
	}
	infoRows := []string{
		infoRow("触发类型", riskReviewSignalLabel(signal)),
	}
	if strings.TrimSpace(categoryLine) != "" {
		infoRows = append(infoRows, infoRow("检测类别", categoryLine))
	}
	infoRows = append(infoRows,
		infoRow("触发时间", riskReviewDetectedAtText(detectedAt)),
		infoRow("当前状态", effectLine),
	)
	body := paragraph(fmt.Sprintf("Hi %s,", userEmail)) +
		paragraph("我们检测到你的账号近期有请求触发了上游模型服务的安全策略，因此系统已记录一次安全提醒。") +
		paragraph("这通常发生在请求内容涉及上游服务不允许处理的场景，例如敏感图片编辑、违规内容生成，或其他被模型服务拒绝的请求。"+brand+" 不会在邮件中展示你的具体请求内容。") +
		infoCard(infoRows...) +
		paragraph("请你检查近期的调用内容，避免继续提交可能违反上游服务政策的请求。重复触发可能会导致相关模型或 OpenAI 能力被临时限制。") +
		paragraph("如果你认为这是误判，可以在控制台联系我们处理。")
	return brand + " 安全提醒：近期请求触发上游安全策略", renderAccountEmail("近期请求触发上游安全策略", body, "查看控制台", markets...)
}

func SendRiskReviewNoticeForUser(userId int, signal string, detectedAt time.Time, effectLine string, categoryLine string, audiences ...string) {
	email, err := model.GetUserEmail(userId)
	if err != nil {
		auditTransactionalEmail("risk_review", userId, email, "recipient_lookup_error", err)
		return
	}
	SendRiskReviewNoticeEmailForUser(userId, email, signal, detectedAt, effectLine, categoryLine, audiences...)
}

func SendRiskReviewNoticeEmailForUser(userId int, userEmail, signal string, detectedAt time.Time, effectLine string, categoryLine string, audiences ...string) {
	if userEmail == "" {
		auditTransactionalEmail("risk_review", userId, userEmail, "skipped_empty_recipient", nil)
		return
	}
	audience := riskEmailAudience(userId, audiences...)
	if audience == SiteMarketGlobal {
		subject, htmlContent := buildGlobalRiskReviewNoticeEmail(
			userEmail,
			englishRiskSignalLabel(signal),
			riskReviewDetectedAtText(detectedAt),
			englishRiskEffectLine(effectLine),
			categoryLine,
		)
		asyncSendForUser(userId, subject, userEmail, htmlContent, "risk_review", audience)
		return
	}
	subject, htmlContent := buildRiskReviewNoticeEmail(userEmail, signal, detectedAt, effectLine, categoryLine, audience)
	asyncSendForUser(userId, subject, userEmail, htmlContent, "risk_review", audience)
}

func buildRiskAccountDisabledNoticeEmail(userEmail string, signal string, categoryLine string, markets ...string) (string, string) {
	brand := emailBrandName(markets...)
	contactLine := "如果你对风控系统的判定有异议，请联系管理员反馈。"
	if contactQQ := strings.TrimSpace(setting.RiskControlContactQQ); contactQQ != "" {
		contactLine = fmt.Sprintf("如果你对风控系统的判定有异议，可以在 QQ 搜索添加 %s 进行反馈。", contactQQ)
	}
	infoRows := []string{
		infoRow("触发类型", riskReviewSignalLabel(signal)),
	}
	if strings.TrimSpace(categoryLine) != "" {
		infoRows = append(infoRows, infoRow("主要类别", categoryLine))
	}
	infoRows = append(infoRows, infoRow("当前状态", "账号已暂时停用，等待进一步核查。"))
	body := paragraph(fmt.Sprintf("Hi %s,", userEmail)) +
		paragraph("我们的风控系统发现你在使用过程中多次触发平台或上游模型服务的安全策略。") +
		paragraph(brand+" 不会在邮件中展示你的具体请求内容，但会展示本次风控判定所依据的安全类别。") +
		infoCard(infoRows...) +
		paragraph(contactLine)
	return brand + " 账号临时停用通知", renderAccountEmail("账号临时停用通知", body, "查看控制台", markets...)
}

func buildRiskAccountTemporaryDisabledNoticeEmail(userEmail string, signal string, categoryLine string, restoreAt time.Time, markets ...string) (string, string) {
	brand := emailBrandName(markets...)
	contactLine := "如果你对风控系统的判定有异议，请联系管理员反馈。"
	if contactQQ := strings.TrimSpace(setting.RiskControlContactQQ); contactQQ != "" {
		contactLine = fmt.Sprintf("如果你对风控系统的判定有异议，可以在 QQ 搜索添加 %s 进行反馈。", contactQQ)
	}
	infoRows := []string{
		infoRow("触发类型", riskReviewSignalLabel(signal)),
	}
	if strings.TrimSpace(categoryLine) != "" {
		infoRows = append(infoRows, infoRow("主要类别", categoryLine))
	}
	infoRows = append(infoRows,
		infoRow("当前状态", "账号已临时停用 6 小时。"),
		infoRow("预计恢复时间", riskReviewDetectedAtText(restoreAt)),
	)
	body := paragraph(fmt.Sprintf("Hi %s,", userEmail)) +
		paragraph("我们的风控系统发现你在使用过程中触发了平台或上游模型服务的安全策略。为保护平台和上游账号安全，你的 "+brand+" 账号已临时停用 6 小时。") +
		paragraph(brand+" 不会在邮件中展示你的具体请求内容，但会展示本次风控判定所依据的安全类别。") +
		infoCard(infoRows...) +
		paragraph("到达预计恢复时间后，系统会自动恢复账号使用权限，并通过邮件告知你。") +
		paragraph(contactLine)
	return brand + " 账号临时停用 6 小时通知", renderAccountEmail("账号临时停用 6 小时", body, "查看控制台", markets...)
}

func buildRiskAccountRestoredNoticeEmail(userEmail string, markets ...string) (string, string) {
	brand := emailBrandName(markets...)
	body := paragraph(fmt.Sprintf("Hi %s,", userEmail)) +
		paragraph("你的 "+brand+" 账号临时风控停用已到期，系统已自动恢复账号使用权限。") +
		paragraph("后续请继续避免提交可能触发平台或上游模型服务安全策略的请求。重复触发仍可能再次进入人工复核或临时限制。")
	return brand + " 账号已恢复使用", renderAccountEmail("账号已恢复使用", body, "查看控制台", markets...)
}

func SendRiskAccountDisabledNoticeForUser(userId int, signal string, categoryLine string, audiences ...string) {
	email, err := model.GetUserEmail(userId)
	if err != nil {
		auditTransactionalEmail("risk_account_disabled", userId, email, "recipient_lookup_error", err)
		return
	}
	SendRiskAccountDisabledNoticeEmailForUser(userId, email, signal, categoryLine, audiences...)
}

func SendRiskAccountDisabledNoticeEmailForUser(userId int, userEmail string, signal string, categoryLine string, audiences ...string) {
	if userEmail == "" {
		auditTransactionalEmail("risk_account_disabled", userId, userEmail, "skipped_empty_recipient", nil)
		return
	}
	audience := riskEmailAudience(userId, audiences...)
	if audience == SiteMarketGlobal {
		subject, htmlContent := buildGlobalRiskAccountDisabledNoticeEmail(userEmail, englishRiskSignalLabel(signal), categoryLine)
		asyncSendForUser(userId, subject, userEmail, htmlContent, "risk_account_disabled", audience)
		return
	}
	subject, htmlContent := buildRiskAccountDisabledNoticeEmail(userEmail, signal, categoryLine, audience)
	asyncSendForUser(userId, subject, userEmail, htmlContent, "risk_account_disabled", audience)
}

func SendRiskAccountTemporaryDisabledNoticeForUser(userId int, signal string, categoryLine string, restoreAt time.Time, audiences ...string) {
	email, err := model.GetUserEmail(userId)
	if err != nil {
		auditTransactionalEmail("risk_account_temp_disabled", userId, email, "recipient_lookup_error", err)
		return
	}
	SendRiskAccountTemporaryDisabledNoticeEmailForUser(userId, email, signal, categoryLine, restoreAt, audiences...)
}

func SendRiskAccountTemporaryDisabledNoticeEmailForUser(userId int, userEmail string, signal string, categoryLine string, restoreAt time.Time, audiences ...string) {
	if userEmail == "" {
		auditTransactionalEmail("risk_account_temp_disabled", userId, userEmail, "skipped_empty_recipient", nil)
		return
	}
	audience := riskEmailAudience(userId, audiences...)
	if audience == SiteMarketGlobal {
		subject, htmlContent := buildGlobalRiskAccountTemporaryDisabledNoticeEmail(
			userEmail,
			englishRiskSignalLabel(signal),
			categoryLine,
			riskReviewDetectedAtText(restoreAt),
		)
		asyncSendForUser(userId, subject, userEmail, htmlContent, "risk_account_temp_disabled", audience)
		return
	}
	subject, htmlContent := buildRiskAccountTemporaryDisabledNoticeEmail(userEmail, signal, categoryLine, restoreAt, audience)
	asyncSendForUser(userId, subject, userEmail, htmlContent, "risk_account_temp_disabled", audience)
}

func SendRiskAccountRestoredNoticeForUser(userId int, audiences ...string) {
	email, err := model.GetUserEmail(userId)
	if err != nil {
		auditTransactionalEmail("risk_account_restored", userId, email, "recipient_lookup_error", err)
		return
	}
	SendRiskAccountRestoredNoticeEmailForUser(userId, email, audiences...)
}

func SendRiskAccountRestoredNoticeEmailForUser(userId int, userEmail string, audiences ...string) {
	if userEmail == "" {
		auditTransactionalEmail("risk_account_restored", userId, userEmail, "skipped_empty_recipient", nil)
		return
	}
	audience := riskEmailAudience(userId, audiences...)
	if audience == SiteMarketGlobal {
		subject, htmlContent := buildGlobalRiskAccountRestoredNoticeEmail(userEmail)
		asyncSendForUser(userId, subject, userEmail, htmlContent, "risk_account_restored", audience)
		return
	}
	subject, htmlContent := buildRiskAccountRestoredNoticeEmail(userEmail, audience)
	asyncSendForUser(userId, subject, userEmail, htmlContent, "risk_account_restored", audience)
}
