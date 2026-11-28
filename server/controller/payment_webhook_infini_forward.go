package controller

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/setting"
)

// Infini 给一个商户号只登记了一个通知地址，而这个商户号同时给 BeefAPI 和 BFShop
// 收款：BFShop 的订单回调也会落到 /api/infini/webhook。那种回调在充值表和订阅表
// 里都查不到，以前只能记一行日志然后丢掉。
//
// 配置了转发地址后，这里把整份回调原样交给 BFShop：同一个 body、同一组签名头。
// BeefAPI 只负责搬运 —— 不解析金额、不看支付状态、不改 body —— 由 BFShop 自己验签、
// 自己从它的订单里判断这笔单付没付。两边谁都不认识的 reference 才会走到这里，所以
// 不需要按前缀区分订单归属（BFShop 的 client_reference 是它对网关上单号，没有本
// 仓库能依赖的固定前缀）。
//
// 三种结果对应三种应答，Infini 的重发语义靠这个区分：
//   - BFShop 认领（2xx）：记去重、回 200，Infini 不必再发。
//   - BFShop 也不认识（4xx）：保持原来的 404，不记去重（和改造前一样）。
//   - 没送到（连不上、超时、5xx 等）：回 502 且不记去重，让 Infini 重发时再转一次。

const (
	infiniBFShopForwardTimeout = 8 * time.Second
	// BFShop 的回包只是 {"success":false} 这类短 JSON；为日志留一点上下文就够。
	infiniBFShopForwardBodyLogLimit = 256
	// 本仓库自己的 Infini 回调路径（router/api-router.go）。转发目标落在这条路径上
	// 就是转给了自己，会一直自己调自己。
	infiniWebhookPath = "/api/infini/webhook"
)

// infiniBFShopForwardHeaders 是 Infini 回调的签名三件套，也是 BFShop 重新计算
// HMAC 需要的全部头部。只转这几个，不把来源请求的其余头部（含任何客户端自带的
// Authorization）带给另一个服务。
var infiniBFShopForwardHeaders = []string{
	"X-Webhook-Timestamp",
	"X-Webhook-Event-Id",
	"X-Webhook-Signature",
}

// infiniBFShopForwardClient 独立于 relay 客户端：回调是服务间调用，必须有硬超时，
// 不能占着 Infini 的回调连接等一个可能挂住的下游。
//
// 不跟随重定向：301/302/303 会让这个"把 body 原样送给 BFShop"的请求变成没有 body 的
// GET，落到的页面回个 200 就会被当成转发成功、写进去重，而 BFShop 其实一次也没收到
// 这条回调；307/308 更会让请求跑到别的地址上，绕过上面只看配置地址的防自环判断。
// 3xx 现在按"没送到"处理（回 502 让 Infini 重发）。
var infiniBFShopForwardClient = &http.Client{
	Timeout: infiniBFShopForwardTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type infiniForwardOutcome int

const (
	infiniForwardDelivered infiniForwardOutcome = iota
	infiniForwardRejected
	infiniForwardFailed
)

// forwardUnknownInfiniOrder hands an unclaimed Infini callback to BFShop and
// reports how the caller should answer Infini.
func forwardUnknownInfiniOrder(header http.Header, rawBody []byte) infiniForwardOutcome {
	target, ok := infiniBFShopForwardTarget()
	if !ok {
		return infiniForwardRejected
	}

	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(rawBody))
	if err != nil {
		log.Printf("infini webhook forward: build request failed: %v", err)
		return infiniForwardFailed
	}
	req.Header.Set("Content-Type", "application/json")
	for _, name := range infiniBFShopForwardHeaders {
		if value := strings.TrimSpace(header.Get(name)); value != "" {
			req.Header.Set(name, value)
		}
	}

	resp, err := infiniBFShopForwardClient.Do(req)
	if err != nil {
		log.Printf("infini webhook forward failed: target=%s err=%v", target, err)
		return infiniForwardFailed
	}
	defer resp.Body.Close()
	bodyPrefix, _ := io.ReadAll(io.LimitReader(resp.Body, infiniBFShopForwardBodyLogLimit))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return infiniForwardDelivered
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		// 重定向没被跟随（见 infiniBFShopForwardClient）。回调没落到 BFShop 手上，
		// 不能当成成功。
		log.Printf("infini webhook forward failed: target=%s redirected with status=%d location=%s",
			target, resp.StatusCode, resp.Header.Get("Location"))
		return infiniForwardFailed
	case resp.StatusCode == http.StatusBadRequest, resp.StatusCode == http.StatusNotFound:
		// BFShop 明确表示这不是它的单（或它拒收了这个包）。两边都不认识，保持原行为。
		log.Printf("infini webhook forward: BFShop does not own the order: status=%d body=%s",
			resp.StatusCode, strings.TrimSpace(string(bodyPrefix)))
		return infiniForwardRejected
	default:
		log.Printf("infini webhook forward failed: target=%s status=%d body=%s",
			target, resp.StatusCode, strings.TrimSpace(string(bodyPrefix)))
		return infiniForwardFailed
	}
}

// infiniBFShopForwardTarget reads the configured forward target. An empty setting
// disables forwarding (the pre-existing "drop unknown order" behaviour).
func infiniBFShopForwardTarget() (string, bool) {
	raw := strings.TrimSpace(setting.InfiniBFShopWebhookURL)
	if raw == "" {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		log.Printf("infini webhook forward skipped: InfiniBFShopWebhookURL is not an http(s) URL")
		return "", false
	}
	if strings.EqualFold(strings.TrimRight(parsed.Path, "/"), infiniWebhookPath) {
		log.Printf("infini webhook forward skipped: InfiniBFShopWebhookURL points at this service's own callback")
		return "", false
	}
	return raw, true
}
