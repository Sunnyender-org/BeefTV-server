package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestSendPaymentRiskFeishuNoticeClientValidationAndPayload(t *testing.T) {
	err := sendPaymentRiskFeishuNoticeWithClient(context.Background(), "https://evil.example/hook/123", "title", "body", "", http.DefaultClient)
	require.Error(t, err)

	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var readErr error
		gotBody, readErr = io.ReadAll(r.Body)
		require.NoError(t, readErr)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
	}))
	defer srv.Close()

	// Point client transport to httptest server while keeping canonical Feishu URL validation intact.
	client := srv.Client()
	origTransport := client.Transport
	client.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		cloned := req.Clone(req.Context())
		cloned.URL.Scheme = "http"
		cloned.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return origTransport.RoundTrip(cloned)
	})

	err = sendPaymentRiskFeishuNoticeWithClient(
		context.Background(),
		"https://open.feishu.cn/open-apis/bot/v2/hook/test-hook-id",
		"BeefTV 风控测试",
		"订单详情",
		"PaymentRiskKey",
		client,
	)
	require.NoError(t, err)

	var decoded struct {
		MsgType string            `json:"msg_type"`
		Content map[string]string `json:"content"`
	}
	require.NoError(t, common.Unmarshal(gotBody, &decoded))
	require.Equal(t, "text", decoded.MsgType)
	require.Contains(t, decoded.Content["text"], "BeefTV 风控测试")
	require.Contains(t, decoded.Content["text"], "订单详情")
	require.Contains(t, decoded.Content["text"], "PaymentRiskKey")
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
