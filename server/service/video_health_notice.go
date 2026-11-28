package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Reuse the operator's existing Feishu bot URL via a read-only secret file.
// Never include the URL or transport error (which may contain it) in logs.
func SendVideoHealthNotice(ctx context.Context, title, body string) error {
	destination, err := common.ReadRestrictedSingleLineSecretFile("VIDEO_HEALTH_FEISHU_WEBHOOK", "VIDEO_HEALTH_FEISHU_WEBHOOK_FILE")
	if err != nil {
		return errors.New("video notice destination is unavailable")
	}

	return sendVideoFeishuNotice(ctx, destination, title, body, &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }})
}
func sendVideoFeishuNotice(ctx context.Context, destination, title, body string, client *http.Client) error {
	u, err := url.Parse(destination)
	if err != nil || u.Scheme != "https" || u.Host != "open.feishu.cn" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/open-apis/bot/v2/hook/") || len(u.Path) <= len("/open-apis/bot/v2/hook/") {
		return errors.New("invalid video notice destination")
	}
	// Existing bots may require a configured keyword, such as UptimeKuma.
	// Keep that integration setting separate from the user-facing alert title.
	text := title + "\n" + body
	if keyword := strings.TrimSpace(os.Getenv("VIDEO_HEALTH_FEISHU_KEYWORD")); keyword != "" {
		text += "\n" + keyword
	}
	payload, err := common.Marshal(map[string]any{"msg_type": "text", "content": map[string]string{"text": text}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, destination, bytes.NewReader(payload))
	if err != nil {
		return errors.New("cannot construct video notice")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("video notice transport failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("video notice returned non-success HTTP status")
	}
	var ack struct {
		Code *int `json:"code"`
	}
	if err := common.DecodeJson(io.LimitReader(resp.Body, 4096), &ack); err != nil || ack.Code == nil || *ack.Code != 0 {
		return errors.New("Feishu did not accept video notice")
	}
	return nil
}
