package service

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"strings"
	"testing"
)

type videoNoticeTransport func(*http.Request) (*http.Response, error)

func (f videoNoticeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestVideoFeishuNoticeChecksProviderAcknowledgment(t *testing.T) {
	t.Setenv("VIDEO_HEALTH_FEISHU_KEYWORD", " UptimeKuma ")
	calls := 0
	code := 0
	client := &http.Client{Transport: videoNoticeTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var payload map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &payload))
		require.Equal(t, "text", payload["msg_type"])
		require.Equal(t, "视频测试\n模拟通知\nUptimeKuma", payload["content"].(map[string]any)["text"])
		b, _ := common.Marshal(map[string]int{"code": code})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	})}
	target := "https://open.feishu.cn/open-apis/bot/v2/hook/synthetic-test"
	require.NoError(t, sendVideoFeishuNotice(context.Background(), target, "视频测试", "模拟通知", client))
	code = 19024
	require.Error(t, sendVideoFeishuNotice(context.Background(), target, "视频测试", "模拟通知", client))
	require.Error(t, sendVideoFeishuNotice(context.Background(), "https://evil.example/hook/key", "x", "y", client))
	require.Equal(t, 2, calls)
}
