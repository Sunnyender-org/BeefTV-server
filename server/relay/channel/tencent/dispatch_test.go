package tencent

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDispatchAdaptorInit(t *testing.T) {
	tests := []struct {
		name        string
		apiKey      string
		baseURL     string
		wantTC3     bool
		wantBaseURL string
	}{
		{
			name:        "legacy three segment key selects TC3 adaptor",
			apiKey:      "1300000000|AKIDxxxxxxxx|secretxxxxxxxx",
			baseURL:     constant.ChannelBaseURLs[constant.ChannelTypeTencent],
			wantTC3:     true,
			wantBaseURL: constant.ChannelBaseURLs[constant.ChannelTypeTencent],
		},
		{
			name:        "TokenHub key rewrites the legacy default base URL",
			apiKey:      "sk-xxxxxxxxxxxxxxxx",
			baseURL:     constant.ChannelBaseURLs[constant.ChannelTypeTencent],
			wantBaseURL: TokenHubBaseURL,
		},
		{
			name:        "TokenHub key fills an empty base URL",
			apiKey:      "sk-xxxxxxxxxxxxxxxx",
			wantBaseURL: TokenHubBaseURL,
		},
		{
			name:        "TokenHub key preserves a custom base URL",
			apiKey:      "sk-xxxxxxxxxxxxxxxx",
			baseURL:     "https://proxy.example.com",
			wantBaseURL: "https://proxy.example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:    constant.ChannelTypeTencent,
				ApiKey:         tt.apiKey,
				ChannelBaseUrl: tt.baseURL,
			}}

			dispatch := &DispatchAdaptor{}
			dispatch.Init(info)

			require.NotNil(t, dispatch.Adaptor)
			if tt.wantTC3 {
				assert.IsType(t, &Adaptor{}, dispatch.Adaptor)
			} else {
				assert.IsType(t, &TokenHubAdaptor{}, dispatch.Adaptor)
			}
			assert.Equal(t, tt.wantBaseURL, info.ChannelBaseUrl)
		})
	}
}

func TestIsTokenHubAPIKey(t *testing.T) {
	require.True(t, IsTokenHubAPIKey("sk-tokenhub"))
	require.False(t, IsTokenHubAPIKey("app|secret-id|secret-key"))
}

func TestResolveBaseURL(t *testing.T) {
	require.Equal(t, TokenHubBaseURL, ResolveBaseURL("sk-tokenhub", ""))
	require.Equal(t, TokenHubBaseURL, ResolveBaseURL("sk-tokenhub", constant.ChannelBaseURLs[constant.ChannelTypeTencent]))
	require.Equal(t, "https://proxy.example.com", ResolveBaseURL("sk-tokenhub", "https://proxy.example.com"))
	require.Equal(t, constant.ChannelBaseURLs[constant.ChannelTypeTencent], ResolveBaseURL("app|secret-id|secret-key", constant.ChannelBaseURLs[constant.ChannelTypeTencent]))
}
