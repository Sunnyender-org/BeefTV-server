package controller

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/boombuler/barcode/qr"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	enterpriseTopUpLaunchStatusPath   = "/api/payments/enterprise/topup-launch/status"
	enterpriseWeChatLaunchCSP         = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'"
	enterpriseWeChatLaunchDomain      = "beeftv-enterprise-wechat-launch-v1"
	enterpriseWeChatLaunchStatusScope = "beeftv-enterprise-wechat-launch-status-v1"
)

var enterpriseWeChatLaunchBeijingZone = time.FixedZone("CST", 8*3600)

type enterpriseWeChatLaunchView struct {
	State      string
	BrandTitle string
	AmountCNY  string
	TradeNo    string
	ExpiresAt  string
	QRSVG      template.HTML
	StatusURL  string
}

var enterpriseWeChatLaunchTemplate = template.Must(template.New("wechat-launch").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>{{.BrandTitle}} · 微信扫码支付</title>
<style>
:root{color-scheme:light dark;--bg:#f5f5f7;--card:#ffffff;--border:rgba(15,23,42,.08);--text:#111827;--muted:#6b7280;--sub:#9ca3af;--pill-bg:#ecfdf5;--pill-text:#047857;--ok:#07c160;--warn-bg:#fef3c7;--warn-text:#b45309;--shadow:0 18px 42px rgba(15,23,42,.08)}
@media (prefers-color-scheme:dark){:root{--bg:#0c0d10;--card:#15171c;--border:rgba(255,255,255,.09);--text:#f3f4f6;--muted:#9ca3af;--sub:#6b7280;--pill-bg:rgba(7,193,96,.14);--pill-text:#4ade80;--warn-bg:rgba(245,158,11,.16);--warn-text:#fbbf24;--shadow:0 20px 48px rgba(0,0,0,.45)}}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px 16px;background:var(--bg);color:var(--text);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Helvetica Neue",sans-serif;-webkit-font-smoothing:antialiased}
.card{width:100%;max-width:400px;background:var(--card);border:1px solid var(--border);border-radius:20px;padding:28px 24px 24px;box-shadow:var(--shadow);text-align:center}
.brand{display:inline-flex;align-items:center;gap:8px;font-size:13px;font-weight:600;color:var(--muted);letter-spacing:.01em}
.dot{width:8px;height:8px;border-radius:999px;background:var(--ok);display:inline-block}
h1{margin:10px 0 4px;font-size:20px;font-weight:600;letter-spacing:-.02em}
.amount{margin:6px 0 18px;font-size:34px;font-weight:700;letter-spacing:-.03em;font-variant-numeric:tabular-nums}
.qr-wrap{display:inline-flex;align-items:center;justify-content:center;padding:14px;border-radius:16px;background:#ffffff;border:1px solid rgba(15,23,42,.08);margin-bottom:16px}
.qr-wrap svg{display:block;width:212px;height:212px}
.hint{margin:0 auto 14px;max-width:290px;font-size:13.5px;line-height:1.55;color:var(--muted)}
.status{display:inline-flex;align-items:center;gap:8px;padding:7px 14px;border-radius:999px;background:var(--pill-bg);color:var(--pill-text);font-size:13px;font-weight:500}
.status.warn{background:var(--warn-bg);color:var(--warn-text)}
.meta{margin-top:18px;padding-top:14px;border-top:1px solid var(--border);display:flex;flex-direction:column;gap:6px;font-size:12px;color:var(--sub)}
.meta-row{display:flex;justify-content:space-between;gap:12px}
.mono{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;color:var(--muted)}
.state-icon{width:52px;height:52px;margin:10px auto 14px;border-radius:999px;display:flex;align-items:center;justify-content:center;font-size:24px;font-weight:700}
.state-icon.ok{background:var(--pill-bg);color:var(--ok)}
.state-icon.warn{background:var(--warn-bg);color:var(--warn-text)}
.hidden{display:none}
</style>
</head>
<body>
<main class="card">
  <div class="brand"><span class="dot"></span><span>{{.BrandTitle}} · 微信支付</span></div>
  <div id="view-pending" class="{{if ne .State "pending"}}hidden{{end}}">
    <h1>微信扫码付款</h1>
    <div class="amount">¥{{.AmountCNY}}</div>
    <div class="qr-wrap">{{.QRSVG}}</div>
    <p class="hint">请打开手机微信「扫一扫」完成付款，付款后 BeefTV 桌面端余额将自动更新。</p>
    <div id="status-pill" class="status">等待微信扫码付款…</div>
  </div>
  <div id="view-success" class="{{if ne .State "success"}}hidden{{end}}">
    <div class="state-icon ok" aria-hidden="true">✓</div>
    <h1>支付成功，余额已到账</h1>
    <div class="amount">¥{{.AmountCNY}}</div>
    <p class="hint">现在可以关闭此页面，返回 BeefTV 桌面端查看最新余额。</p>
  </div>
  <div id="view-expired" class="{{if ne .State "expired"}}hidden{{end}}">
    <div class="state-icon warn" aria-hidden="true">!</div>
    <h1>二维码已过期或订单已关闭</h1>
    <p class="hint">请关闭此页面，返回 BeefTV 桌面端重新发起充值；如已扣款请勿重复支付，可在桌面端点击「我已完成支付」刷新。</p>
  </div>
  <div class="meta">
    <div class="meta-row"><span>订单号</span><span class="mono">{{.TradeNo}}</span></div>
    {{- if .ExpiresAt}}
    <div class="meta-row"><span>有效期至</span><span class="mono">{{.ExpiresAt}}</span></div>
    {{- end}}
  </div>
</main>
{{- if eq .State "pending"}}
<script>
(function(){
  var statusURL = {{.StatusURL}};
  var pendingEl = document.getElementById("view-pending");
  var successEl = document.getElementById("view-success");
  var expiredEl = document.getElementById("view-expired");
  var pillEl = document.getElementById("status-pill");
  var stopped = false;
  var inFlight = false;
  var timer = null;
  var backoffMs = 3000;
  function show(view){
    stopped = true;
    if(timer){clearTimeout(timer);timer=null;}
    pendingEl.classList.add("hidden");
    successEl.classList.add("hidden");
    expiredEl.classList.add("hidden");
    if(view==="success"){successEl.classList.remove("hidden");}
    else{expiredEl.classList.remove("hidden");}
  }
  function schedule(delayMs){
    if(timer){clearTimeout(timer);timer=null;}
    if(stopped||document.hidden){return;}
    timer = setTimeout(poll, delayMs);
  }
  function parseRetryDelay(res){
    var raw = res.headers && res.headers.get("Retry-After");
    var sec = raw ? parseInt(raw, 10) : NaN;
    if(isFinite(sec) && sec > 0){return Math.min(sec * 1000, 30000);}
    backoffMs = Math.min(Math.max(backoffMs * 2, 10000), 30000);
    return backoffMs;
  }
  function poll(){
    if(stopped||inFlight){return;}
    inFlight = true;
    var nextDelay = 3000;
    fetch(statusURL, {credentials:"omit", cache:"no-store"})
      .then(function(res){
        if(res.status===400||res.status===403){
          stopped = true;
          pillEl.className = "status warn";
          pillEl.textContent = "二维码已过期或链接失效，请返回 BeefTV 查看余额或重新发起";
          return null;
        }
        if(!res.ok){
          nextDelay = parseRetryDelay(res);
          return null;
        }
        backoffMs = 3000;
        return res.json();
      })
      .then(function(body){
        if(!body||stopped){return;}
        var status = body.data && body.data.status;
        if(status==="success"){show("success");return;}
        if(status==="expired"||status==="failed"){show("expired");return;}
      })
      .catch(function(){
        nextDelay = Math.min(Math.max(backoffMs * 2, 10000), 30000);
        backoffMs = nextDelay;
      })
      .finally(function(){
        inFlight = false;
        if(!stopped){schedule(nextDelay);}
      });
  }
  document.addEventListener("visibilitychange", function(){
    if(!document.hidden && !stopped && !inFlight){
      schedule(0);
    }
  });
  schedule(3000);
})();
</script>
{{- end}}
</body>
</html>`))

func enterpriseWeChatOrderExpiry(order *model.TopUp) time.Time {
	if order == nil {
		return time.Time{}
	}
	if order.PaymentCodeExpiresAt > 0 {
		return time.Unix(order.PaymentCodeExpiresAt, 0)
	}
	if order.CreateTime > 0 {
		return time.Unix(order.CreateTime, 0).Add(service.WeChatPayDefaultOrderExpiry)
	}
	return time.Time{}
}

// enterpriseWeChatLaunchExp aligns signed launch and status URL lifetimes
// strictly with the WeChat Pay Native order's real time_expire, bounded by
// enterpriseTopUpLaunchMaxSkew (30 minutes).
func enterpriseWeChatLaunchExp(order *model.TopUp, now int64) (int64, error) {
	expiry := enterpriseWeChatOrderExpiry(order)
	if expiry.IsZero() {
		return 0, errors.New("wechat order expiry missing")
	}
	exp := expiry.Unix()
	if maxExp := now + enterpriseTopUpLaunchMaxSkew; exp > maxExp {
		exp = maxExp
	}
	if exp <= now {
		return 0, errors.New("wechat order already expired")
	}
	return exp, nil
}

func signEnterpriseWeChatToken(domain string, order *model.TopUp, exp int64) (string, error) {
	if order == nil || !operation_setting.IsWeChatNativeTradeNo(order.TradeNo) {
		return "", errors.New("invalid wechat native order")
	}
	cfg := operation_setting.GetWeChatPayNativeConfig()
	if len(cfg.APIV3Key) != operation_setting.WeChatPayNativeAPIV3KeyLength {
		return "", errors.New("wechat pay launch secret not configured")
	}
	key, err := deriveLaunchKey(domain, hex.EncodeToString(cfg.APIV3Key))
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%s|%d|%d|%d|%s|%.2f", order.TradeNo, order.UserId, order.CreateTime, exp, order.PaymentMethod, order.Money)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func signEnterpriseWeChatLaunch(order *model.TopUp, exp int64) (string, error) {
	return signEnterpriseWeChatToken(enterpriseWeChatLaunchDomain, order, exp)
}

func signEnterpriseWeChatLaunchStatus(order *model.TopUp, exp int64) (string, error) {
	return signEnterpriseWeChatToken(enterpriseWeChatLaunchStatusScope, order, exp)
}

func buildEnterpriseWeChatLaunchURL(origin string, order *model.TopUp, now int64) (string, error) {
	exp, err := enterpriseWeChatLaunchExp(order, now)
	if err != nil {
		return "", err
	}
	sig, err := signEnterpriseWeChatLaunch(order, exp)
	if err != nil {
		return "", err
	}
	return formatEnterpriseTopUpLaunchURL(origin, order.TradeNo, exp, sig), nil
}

func buildEnterpriseWeChatLaunchStatusPath(order *model.TopUp, now int64) (string, error) {
	exp, err := enterpriseWeChatLaunchExp(order, now)
	if err != nil {
		return "", err
	}
	sig, err := signEnterpriseWeChatLaunchStatus(order, exp)
	if err != nil {
		return "", err
	}
	query := url.Values{
		"trade_no": {order.TradeNo},
		"exp":      {strconv.FormatInt(exp, 10)},
		"sig":      {sig},
	}
	return enterpriseTopUpLaunchStatusPath + "?" + query.Encode(), nil
}

// renderWeChatQRSVG builds a self-contained SVG from boolean QR modules via the
// already-vendored boombuler/barcode/qr encoder, emitting only integer path
// coordinates so zero untrusted text can ever enter the SVG markup.
func renderWeChatQRSVG(codeURL string) (template.HTML, error) {
	trimmed := strings.TrimSpace(codeURL)
	if !strings.HasPrefix(trimmed, "weixin://wxpay/") {
		return "", errors.New("invalid wechat code_url")
	}
	code, err := qr.Encode(trimmed, qr.M, qr.Auto)
	if err != nil {
		return "", err
	}
	bounds := code.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()
	if width <= 0 || height <= 0 {
		return "", errors.New("empty qr bitmap")
	}
	const quiet = 2
	viewW := width + quiet*2
	viewH := height + quiet*2
	var b strings.Builder
	b.Grow(width * height * 8)
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 `)
	b.WriteString(strconv.Itoa(viewW))
	b.WriteByte(' ')
	b.WriteString(strconv.Itoa(viewH))
	b.WriteString(`" width="212" height="212" shape-rendering="crispEdges" role="img" aria-label="微信支付二维码">`)
	b.WriteString(`<rect width="100%" height="100%" fill="#ffffff"/>`)
	b.WriteString(`<path fill="#111111" d="`)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, bl, _ := code.At(x, y).RGBA()
			if r != 0 || g != 0 || bl != 0 {
				continue
			}
			b.WriteByte('M')
			b.WriteString(strconv.Itoa(x - bounds.Min.X + quiet))
			b.WriteByte(' ')
			b.WriteString(strconv.Itoa(y - bounds.Min.Y + quiet))
			b.WriteString("h1v1h-1z")
		}
	}
	b.WriteString(`"/></svg>`)
	return template.HTML(b.String()), nil
}

func renderEnterpriseWeChatLaunchPage(c *gin.Context, view enterpriseWeChatLaunchView) {
	var buf bytes.Buffer
	if err := enterpriseWeChatLaunchTemplate.Execute(&buf, view); err != nil {
		c.String(http.StatusInternalServerError, "渲染支付页面失败。")
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", buf.Bytes())
}

func handleEnterpriseWeChatLaunch(c *gin.Context, site, orderSite service.SiteContext, order *model.TopUp, exp int64, suppliedBytes []byte) {
	if !operation_setting.IsWeChatNativeTradeNo(order.TradeNo) {
		rejectInvalidTopUpLaunch(c, "invalid_wechat_trade_no")
		return
	}
	expectedHex, signErr := signEnterpriseWeChatLaunch(order, exp)
	if signErr != nil {
		c.String(http.StatusServiceUnavailable, "支付渠道暂不可用，请稍后重试。")
		return
	}
	expectedBytes, _ := hex.DecodeString(expectedHex)
	if !hmac.Equal(suppliedBytes, expectedBytes) {
		rejectInvalidTopUpLaunch(c, "wechat_sig_mismatch")
		return
	}
	c.Header("Content-Security-Policy", enterpriseWeChatLaunchCSP)

	brand := orderSite.Brand
	if brand == "" {
		brand = site.Brand
	}
	brandTitle := "BeefAPI"
	if brand == "beeftv" {
		brandTitle = "BeefTV"
	}
	amountCNY := fmt.Sprintf("%.2f", order.Money)

	if order.Status == common.TopUpStatusSuccess {
		renderEnterpriseWeChatLaunchPage(c, enterpriseWeChatLaunchView{
			State:      "success",
			BrandTitle: brandTitle,
			AmountCNY:  amountCNY,
			TradeNo:    order.TradeNo,
		})
		return
	}
	if order.Status != common.TopUpStatusPending {
		renderEnterpriseWeChatLaunchPage(c, enterpriseWeChatLaunchView{
			State:      "expired",
			BrandTitle: brandTitle,
			AmountCNY:  amountCNY,
			TradeNo:    order.TradeNo,
		})
		return
	}
	cfg := operation_setting.GetWeChatPayNativeConfig()
	if !cfg.Configured() || !cfg.AllowsUser(order.UserId) {
		c.String(http.StatusBadRequest, "当前支付方式暂不可用，请返回应用重新选择。")
		return
	}
	now := time.Now().Unix()
	expiresAt := enterpriseWeChatOrderExpiry(order)
	codeURL := strings.TrimSpace(order.PaymentCodeURL)
	if !strings.HasPrefix(codeURL, "weixin://wxpay/") || expiresAt.IsZero() || expiresAt.Unix() <= now {
		renderEnterpriseWeChatLaunchPage(c, enterpriseWeChatLaunchView{
			State:      "expired",
			BrandTitle: brandTitle,
			AmountCNY:  amountCNY,
			TradeNo:    order.TradeNo,
		})
		return
	}
	qrSVG, svgErr := renderWeChatQRSVG(codeURL)
	if svgErr != nil {
		log.Printf("beeftv wechat launch 渲染二维码失败: trade_no=%s err=%v", order.TradeNo, svgErr)
		c.String(http.StatusInternalServerError, "渲染微信支付二维码失败，请返回应用重试。")
		return
	}
	statusPath, statusErr := buildEnterpriseWeChatLaunchStatusPath(order, now)
	if statusErr != nil {
		renderEnterpriseWeChatLaunchPage(c, enterpriseWeChatLaunchView{
			State:      "expired",
			BrandTitle: brandTitle,
			AmountCNY:  amountCNY,
			TradeNo:    order.TradeNo,
		})
		return
	}
	renderEnterpriseWeChatLaunchPage(c, enterpriseWeChatLaunchView{
		State:      "pending",
		BrandTitle: brandTitle,
		AmountCNY:  amountCNY,
		TradeNo:    order.TradeNo,
		ExpiresAt:  expiresAt.In(enterpriseWeChatLaunchBeijingZone).Format("15:04"),
		QRSVG:      qrSVG,
		StatusURL:  statusPath,
	})
}

func rejectInvalidTopUpLaunchStatus(c *gin.Context, alertReason string) {
	if alertReason != "" {
		common.SecurityAlert("beeftv_topup_launch_status_invalid", fmt.Sprintf("ip=%s reason=%s", c.ClientIP(), alertReason))
	}
	c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "支付链接无效，请返回应用重新发起充值。"})
}

// GetEnterpriseTopUpLaunchStatus serves lightweight read-only order status
// polling for the signed standalone WeChat QR launch page without requiring
// browser login or leaking account PII. Uses a domain-separated HMAC scope so
// polling URLs cannot be replayed against the launch page endpoint.
// Route: GET /api/payments/enterprise/topup-launch/status (EnterpriseTopUpLaunchStatusRateLimit)
func GetEnterpriseTopUpLaunchStatus(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")

	site := middleware.GetSiteContext(c)
	if site.Market != service.SiteMarketEnterprise {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "页面不存在"})
		return
	}
	tradeNo := strings.TrimSpace(c.Query("trade_no"))
	expRaw := strings.TrimSpace(c.Query("exp"))
	sigHex := strings.TrimSpace(c.Query("sig"))
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	now := time.Now().Unix()
	if tradeNo == "" || sigHex == "" || err != nil || exp < now || exp > now+enterpriseTopUpLaunchMaxSkew {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "支付链接已过期，请返回应用重新发起充值。"})
		return
	}
	suppliedBytes, hexErr := hex.DecodeString(sigHex)
	if hexErr != nil || len(suppliedBytes) != sha256.Size {
		rejectInvalidTopUpLaunchStatus(c, "malformed_sig")
		return
	}
	var order model.TopUp
	dbErr := model.DB.Where("trade_no = ?", tradeNo).First(&order).Error
	if dbErr != nil {
		if errors.Is(dbErr, gorm.ErrRecordNotFound) {
			rejectInvalidTopUpLaunchStatus(c, "unknown_order")
			return
		}
		log.Printf("beeftv wechat launch status 查询订单失败: trade_no=%s err=%v", tradeNo, dbErr)
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "查询订单状态暂不可用，请稍后重试。"})
		return
	}
	if order.WalletMarket() != model.WalletMarketEnterprise ||
		order.PaymentMethod != PaymentMethodWeChatNative ||
		!operation_setting.IsWeChatNativeTradeNo(order.TradeNo) {
		rejectInvalidTopUpLaunchStatus(c, "invalid_order_channel")
		return
	}
	expectedHex, signErr := signEnterpriseWeChatLaunchStatus(&order, exp)
	if signErr != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "支付渠道暂不可用，请稍后重试。"})
		return
	}
	expectedBytes, _ := hex.DecodeString(expectedHex)
	if !hmac.Equal(suppliedBytes, expectedBytes) {
		rejectInvalidTopUpLaunchStatus(c, "sig_mismatch")
		return
	}
	common.ApiSuccess(c, gin.H{
		"status":  order.Status,
		"settled": order.Status == common.TopUpStatusSuccess,
	})
}
