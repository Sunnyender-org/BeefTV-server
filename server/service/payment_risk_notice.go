package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// SendPaymentRiskFeishuNotice sends an operator alert to the configured payment
// risk Feishu webhook, falling back to the existing operator Feishu bot webhook
// when no dedicated payment webhook is configured.
func SendPaymentRiskFeishuNotice(ctx context.Context, title, body string) error {
	keyword := os.Getenv("PAYMENT_RISK_FEISHU_KEYWORD")
	destination, err := common.ReadRestrictedSingleLineSecretFile("PAYMENT_RISK_FEISHU_WEBHOOK", "PAYMENT_RISK_FEISHU_WEBHOOK_FILE")
	if err != nil {
		destination, err = common.ReadRestrictedSingleLineSecretFile("VIDEO_HEALTH_FEISHU_WEBHOOK", "VIDEO_HEALTH_FEISHU_WEBHOOK_FILE")
		if err != nil {
			return errors.New("payment risk notice destination is unavailable")
		}
		keyword = os.Getenv("VIDEO_HEALTH_FEISHU_KEYWORD")
	}

	return sendPaymentRiskFeishuNoticeWithClient(ctx, destination, title, body, keyword, &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	})
}

func sendPaymentRiskFeishuNoticeWithClient(ctx context.Context, destination, title, body, rawKeyword string, client *http.Client) error {
	u, err := url.Parse(destination)
	if err != nil || u.Scheme != "https" || u.Host != "open.feishu.cn" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/open-apis/bot/v2/hook/") || len(u.Path) <= len("/open-apis/bot/v2/hook/") {
		return errors.New("invalid payment risk notice destination")
	}
	text := title + "\n" + body
	if keyword := strings.TrimSpace(rawKeyword); keyword != "" {
		text += "\n" + keyword
	}
	payload, err := common.Marshal(map[string]any{
		"msg_type": "text",
		"content":  map[string]string{"text": text},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("feishu notice failed with status %d", resp.StatusCode)
	}
	var result struct {
		Code       *int `json:"code"`
		StatusCode *int `json:"StatusCode"`
	}
	if err := common.Unmarshal(rawResp, &result); err == nil {
		if result.Code != nil && *result.Code != 0 {
			return fmt.Errorf("feishu notice failed with code %d", *result.Code)
		}
		if result.StatusCode != nil && *result.StatusCode != 0 {
			return fmt.Errorf("feishu notice failed with status_code %d", *result.StatusCode)
		}
	}
	return nil
}
