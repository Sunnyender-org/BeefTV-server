package service

import (
	"fmt"
	"html"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// Brand changes presentation only. The persisted order still owns its wallet.
func SiteContextForTopUp(order *model.TopUp) SiteContext {
	if order != nil {
		host := canonicalHost(order.EntryHost)
		if order.WalletMarket() == SiteMarketEnterprise && isBeefTVHost(host) {
			return ResolveSiteContext(host)
		}
		if order.WalletMarket() == SiteMarketGlobal && isBeefTVGlobalHost(host) {
			return ResolveSiteContext(host)
		}
	}
	return SiteContextForMarket(order.WalletMarket())
}

func accountEmailAudience(userID int) string {
	market := accountEmailMarket(userID)
	if market == SiteMarketEnterprise {
		return "beeftv"
	}
	return market
}

func emailBrandName(audiences ...string) string {
	if len(audiences) > 0 && (audiences[0] == "beeftv" || audiences[0] == SiteMarketEnterprise) {
		return "BeefTV"
	}
	return "BeefAPI"
}

func SendSiteEmail(site SiteContext, subject, receiver, content string) error {
	if site.Market == SiteMarketEnterprise || site.Brand == "beeftv" {
		return common.SendEmailWithDisplayName("BeefTV", subject, receiver, content)
	}
	return common.SendEmail(subject, receiver, content)
}

func renderBeefTVEmail(title, body, cta, target string) string {
	button := ""
	if cta != "" && target != "" {
		button = fmt.Sprintf(`<table role="presentation" cellpadding="0" cellspacing="0"><tr><td bgcolor="#17191c" style="padding:14px 22px;border-radius:8px"><a href="%s" style="color:#fff;text-decoration:none;font-weight:600">%s</a></td></tr></table>`, html.EscapeString(target), html.EscapeString(cta))
	}
	return fmt.Sprintf(`<!DOCTYPE html><html lang="zh-CN"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title></head><body style="margin:0;background:#f4f5f7;color:#17191c;font-family:%s"><table role="presentation" width="100%%" cellpadding="0" cellspacing="0"><tr><td align="center" style="padding:28px 12px"><table role="presentation" width="600" cellpadding="0" cellspacing="0" style="width:100%%;max-width:600px;background:#fff;border:1px solid #e3e5e8;border-radius:12px"><tr><td style="padding:24px;border-bottom:1px solid #e3e5e8"><a href="%s" style="font-size:24px;font-weight:700;color:#17191c;text-decoration:none">BeefTV</a></td></tr><tr><td style="padding:28px 24px;word-break:break-word"><h1 style="font-size:23px;line-height:1.4;margin:0 0 20px">%s</h1>%s%s</td></tr><tr><td style="padding:22px 24px;border-top:1px solid #e3e5e8;font-size:13px;line-height:1.9;color:#606671">BeefTV · 让想法成为作品<br><a href="%s/console" style="color:#606671">账户中心</a> · <a href="%s/help" style="color:#606671">使用帮助与联系支持</a></td></tr></table></td></tr></table></body></html>`, html.EscapeString(title), emailFontStack, constant.BeefTVCNOrigin, html.EscapeString(title), body, button, constant.BeefTVCNOrigin, constant.BeefTVCNOrigin)
}

func buildBeefTVWelcomeEmail(email string) (string, string) {
	body := paragraph("你好，"+email) + paragraph("你的 BeefTV 账号已准备就绪。") + paragraph("打开 BeefTV，点击「连接 BeefTV」，用这个账号确认连接后即可开始创作。") + paragraph("你可以在账户中心充值、查看余额和创作记录。")
	return "欢迎使用 BeefTV", renderBeefTVEmail("开始你的创作", body, "打开账户中心", constant.BeefTVCNOrigin+"/console")
}

func buildBeefTVTopUpEmail(email, paid, credit, orderID, balance string) (string, string) {
	body := paragraph("你好，"+email) + paragraph("本次充值已到账，可在 BeefTV 中继续创作。") + infoCard(infoRow("实付金额", "¥"+paid), infoRow("到账额度", "¥"+credit), infoRow("当前余额", "¥"+balance), infoRow("订单号", orderID))
	return "BeefTV 充值到账 · ¥" + paid, renderBeefTVEmail("充值已到账", body, "查看账单", constant.BeefTVCNOrigin+"/console/topup")
}

func buildBeefTVCardTopUpEmail(email, paidUSD, creditCNY, orderID, balanceCNY string) (string, string) {
	body := paragraph("你好，"+email) + paragraph("本次充值已到账，可在 BeefTV 中继续创作。") + infoCard(infoRow("实付金额", "USD "+paidUSD), infoRow("到账额度", "¥"+creditCNY), infoRow("当前余额", "¥"+balanceCNY), infoRow("订单号", orderID))
	return "BeefTV 充值到账 · ¥" + creditCNY, renderBeefTVEmail("充值已到账", body, "查看账单", constant.BeefTVCNOrigin+"/console/topup")
}

func renderBeefTVEmailNotify(data dto.Notify) (string, string) {
	if data.Type == dto.NotifyTypeQuotaExceed {
		body := paragraph("你的余额即将用尽，请及时充值，以免影响创作。")
		if len(data.Values) > 1 {
			body += infoCard(infoRow("当前余额", fmt.Sprint(data.Values[1])))
		}
		return "BeefTV 余额提醒", renderBeefTVEmail("余额提醒", body, "充值", constant.BeefTVCNOrigin+"/console/topup")
	}
	body := substituteNotifyValues(data.Content, data.Values)
	if data.Type == dto.NotifyTypeActivityReward {
		body = paragraph(body)
	}
	return "BeefTV · " + data.Title, renderBeefTVEmail(data.Title, body, "打开账户中心", constant.BeefTVCNOrigin+"/console")
}

func beefTVAuthMail(title, message, code string, minutes int) (string, string) {
	body := paragraph(message) + infoCard(infoRow("验证码", code)) + paragraph(fmt.Sprintf("验证码 %d 分钟内有效。请勿向他人透露；如果不是你本人操作，请忽略此邮件。", minutes))
	return "BeefTV · " + title, renderBeefTVEmail(title, body, "", "")
}

func beefTVResetMail(link string, minutes int) (string, string) {
	body := paragraph("我们收到了你的密码重置请求。请点击下方按钮设置新密码。") + paragraph(fmt.Sprintf("链接 %d 分钟内有效。如果不是你本人操作，请忽略此邮件。", minutes))
	return "BeefTV · 重置密码", renderBeefTVEmail("重置密码", body, "设置新密码", strings.TrimSpace(link))
}
