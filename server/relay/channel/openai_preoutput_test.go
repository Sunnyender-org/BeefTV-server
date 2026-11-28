package channel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIPreOutputReadsOriginalPassThroughSafetyFields(t *testing.T) {
	for _, raw := range []string{
		"{\"model\":\"gpt-6-astra\",\"background\":true}",
		"{\"model\":\"gpt-6-astra\",\"conversation\":\"conv_opaque\"}",
		"{\"model\":\"gpt-4o-search-preview\",\"web_search_options\":{}}",
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(raw))
		info := &relaycommon.RelayInfo{IsStream: true, Request: &dto.OpenAIResponsesRequest{}, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-6-astra"}}
		wire, err := http.NewRequest("POST", "https://example.com/v1/responses", strings.NewReader("{}"))
		require.NoError(t, err)
		require.False(t, CanProbeOpenAIPreOutput(c, info, wire))
		_, release := armOpenAIPreOutput(c, wire, info)
		require.Nil(t, release)
	}
}

func TestOpenAIPreOutputAlsoChecksFinalWireOverrides(t *testing.T) {
	for _, tc := range []struct {
		wire    string
		allowed bool
	}{
		{"{}", true},
		{"{\"background\":true}", false},
		{"{\"conversation\":\"conv_opaque\"}", false},
		{"{\"web_search_options\":{}}", false},
		{"{\"tools\":[{\"type\":\"web_search\"}]}", false},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader("{}"))
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-6-astra"}}
		wire, err := http.NewRequest("POST", "https://example.com/v1/responses", strings.NewReader(tc.wire))
		require.NoError(t, err)
		require.Equal(t, tc.allowed, CanProbeOpenAIPreOutput(c, info, wire), tc.wire)
	}
}

func TestOpenAIPreOutputExcludesHostedToolsAndOpaqueHistory(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-6-astra"}}
	info.Request = &dto.OpenAIResponsesRequest{Tools: []byte("[{\"type\":\"web_search\"}]")}
	require.False(t, CanProbeOpenAIPreOutput(nil, info, nil))
	info.Request = &dto.OpenAIResponsesRequest{PreviousResponseID: "opaque"}
	require.False(t, CanProbeOpenAIPreOutput(nil, info, nil))
	info.Request = &dto.OpenAIResponsesRequest{Tools: []byte("[{\"type\":\"function\",\"name\":\"local_tool\"}]")}
	require.True(t, CanProbeOpenAIPreOutput(nil, info, nil))
}

func TestOpenAIPreOutputWaitUsesExistingAttemptLifecycle(t *testing.T) {
	for _, semantic := range []bool{false, true} {
		t.Run(map[bool]string{false: "silent", true: "output"}[semantic], func(t *testing.T) {
			info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-6-astra"}}
			req, release := armOpenAIPreOutputWithTimeout(nil, httptest.NewRequest("POST", "https://example.com/v1/responses", nil), info, 20*time.Millisecond)
			defer release()
			if semantic {
				require.True(t, info.TryMarkUpstreamSemanticOutput())
			}
			select {
			case <-req.Context().Done():
				require.False(t, semantic)
				require.ErrorIs(t, context.Cause(req.Context()), ErrOpenAIPreOutputTimeout)
				require.False(t, info.TryMarkUpstreamSemanticOutput())
			case <-time.After(60 * time.Millisecond):
				require.True(t, semantic, "silent request must be cancelled")
			}
		})
	}
}

func TestOpenAIPreOutputLeavesUnaryAndStatefulChannelsAlone(t *testing.T) {
	for _, typ := range []int{constant.ChannelTypeCodex, constant.ChannelTypeCursorAgentV1} {
		info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: typ, UpstreamModelName: "gpt-6-astra"}}
		_, release := armOpenAIPreOutput(nil, httptest.NewRequest("POST", "https://example.com/v1/responses", nil), info)
		require.Nil(t, release)
	}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-6-astra"}}
	_, release := armOpenAIPreOutput(nil, httptest.NewRequest("POST", "https://example.com/v1/chat/completions", nil), info)
	require.Nil(t, release)
}
