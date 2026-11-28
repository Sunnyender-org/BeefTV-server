package openai

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWandCacheAndVideoUsageAreNotDoubleCounted(t *testing.T) {
	for _, tc := range []struct {
		name, details string
		cached        int
	}{
		{"read alias", `"cache_read_tokens":40,"video_tokens":80`, 40},
		{"both counters", `"cached_tokens":40,"cache_read_tokens":40,"video_tokens":80`, 40},
		{"explicit zero", `"cached_tokens":0,"cache_read_tokens":40`, 0},
		{"invalid counter", `"cache_read_tokens":101`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"video_tokens":80,"prompt_tokens_details":{` + tc.details + `}}}`)
			var parsed struct {
				Usage dto.Usage `json:"usage"`
			}
			require.NoError(t, common.Unmarshal(body, &parsed))
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "wand-vega-vl-1.0-flash"}}
			applyUsagePostProcessing(info, &parsed.Usage, body)
			require.Equal(t, tc.cached, parsed.Usage.PromptTokensDetails.CachedTokens)
			require.Equal(t, 100, parsed.Usage.PromptTokens)
			require.Equal(t, 120, parsed.Usage.TotalTokens)
		})
	}
}

func TestWandJSONAndSSEUsageThroughHandlers(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "sse"}[stream], func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions, StartTime: time.Now(), ShouldIncludeUsage: true, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "wand-vega-vl-1.0-flash"}}
			usageJSON := `{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cache_read_tokens":40,"video_tokens":80}}`
			var usage *dto.Usage
			var apiErr *types.NewAPIError
			if stream {
				body := "data: {\"id\":\"wand\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"observed video\"}}]}\n\n" + "data: {\"id\":\"wand\",\"choices\":[],\"usage\":" + usageJSON + "}\n\ndata: [DONE]\n\n"
				usage, apiErr = OaiStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
			} else {
				body := `{"id":"wand","choices":[{"message":{"role":"assistant","content":"observed video"},"finish_reason":"stop"}],"usage":` + usageJSON + `}`
				usage, apiErr = OpenaiHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}})
			}
			require.Nil(t, apiErr)
			require.Equal(t, 100, usage.PromptTokens)
			require.Equal(t, 20, usage.CompletionTokens)
			require.Equal(t, 40, usage.PromptTokensDetails.CachedTokens)
			require.Contains(t, recorder.Body.String(), "observed video")
		})
	}
}
