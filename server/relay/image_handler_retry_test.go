package relay

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
)

func TestMarkImageAccountSidecarNoRetry(t *testing.T) {
	tests := []struct {
		name        string
		baseURL     string
		safe        bool
		wantNoRetry bool
	}{
		{
			name:        "unsafe sidecar result",
			baseURL:     "http://image-account-sidecar:8091/providers/leonardo",
			safe:        false,
			wantNoRetry: true,
		},
		{
			name:        "safe sidecar result",
			baseURL:     "http://image-account-sidecar:8091/providers/leonardo",
			safe:        true,
			wantNoRetry: false,
		},
		{
			name:        "unsafe Adobe sidecar result",
			baseURL:     "http://image-account-sidecar:8091/providers/adobe",
			safe:        false,
			wantNoRetry: true,
		},
		{
			name:        "untrusted upstream cannot control retry",
			baseURL:     "https://api.example.com/v1",
			safe:        false,
			wantNoRetry: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"error":{"message":"generation failed","type":"server_error","code":"upstream_failed","safe_to_retry":` +
				map[bool]string{true: "true", false: "false"}[tt.safe] + `}}`
			relayErr := service.RelayErrorHandler(context.Background(), &http.Response{
				StatusCode: http.StatusBadGateway,
				Body:       io.NopCloser(strings.NewReader(body)),
			}, false)
			markImageAccountSidecarNoRetry(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelBaseUrl: tt.baseURL,
			}}, relayErr)
			if got := types.IsSkipRetryError(relayErr); got != tt.wantNoRetry {
				t.Fatalf("skip retry = %v, want %v", got, tt.wantNoRetry)
			}
		})
	}
}
