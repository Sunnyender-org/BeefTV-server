package gemini

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGeminiConvertImageRequestHonorsExtraAspectRatioAndModernSizes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("gemini native honors Extra aspect_ratio", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat: types.RelayFormatOpenAIImage,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeGemini,
				ChannelBaseUrl:    "https://generativelanguage.googleapis.com",
				UpstreamModelName: "gemini-2.5-flash-image",
			},
		}
		req := dto.ImageRequest{
			Model:  "gemini-2.5-flash-image",
			Prompt: "portrait cat",
			Extra: map[string]json.RawMessage{
				"aspect_ratio": json.RawMessage(`"9:16"`),
			},
		}
		out, err := (&Adaptor{}).ConvertImageRequest(c, info, req)
		require.NoError(t, err)
		gemReq, ok := out.(*dto.GeminiChatRequest)
		require.True(t, ok)
		var cfg map[string]any
		require.NoError(t, common.Unmarshal(gemReq.GenerationConfig.ImageConfig, &cfg))
		require.Equal(t, "9:16", cfg["aspectRatio"])
	})

	t.Run("gemini async image task API promotes Extra aspect_ratio into Size without overriding explicit Size", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat: types.RelayFormatOpenAIImage,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeGemini,
				ChannelBaseUrl:    "https://relay.example.com",
				UpstreamModelName: "gemini-3.1-flash-image-preview",
			},
		}
		req := dto.ImageRequest{
			Model:  "gemini-3.1-flash-image-preview",
			Prompt: "portrait cat",
			Extra: map[string]json.RawMessage{
				"aspect_ratio": json.RawMessage(`"9:16"`),
			},
		}
		out, err := (&Adaptor{}).ConvertImageRequest(c, info, req)
		require.NoError(t, err)
		imgReq, ok := out.(dto.ImageRequest)
		require.True(t, ok)
		require.Equal(t, "9:16", imgReq.Size)
		wire, err := common.Marshal(imgReq)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, common.Unmarshal(wire, &decoded))
		require.Equal(t, "9:16", decoded["size"])

		// Explicit Size must not be overridden by Extra["aspect_ratio"].
		reqWithSize := req
		reqWithSize.Size = "1536x2752"
		out2, err := (&Adaptor{}).ConvertImageRequest(c, info, reqWithSize)
		require.NoError(t, err)
		imgReq2, ok := out2.(dto.ImageRequest)
		require.True(t, ok)
		require.Equal(t, "1536x2752", imgReq2.Size)
	})

	t.Run("imagen honors Extra aspect_ratio", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat: types.RelayFormatOpenAIImage,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeGemini,
				ChannelBaseUrl:    "https://generativelanguage.googleapis.com",
				UpstreamModelName: "imagen-3.0-generate-002",
			},
		}
		req := dto.ImageRequest{
			Model:  "imagen-3.0-generate-002",
			Prompt: "portrait cat",
			Extra: map[string]json.RawMessage{
				"aspect_ratio": json.RawMessage(`"9:16"`),
			},
		}
		out, err := (&Adaptor{}).ConvertImageRequest(c, info, req)
		require.NoError(t, err)
		imgReq, ok := out.(dto.GeminiImageRequest)
		require.True(t, ok)
		require.Equal(t, "9:16", imgReq.Parameters.AspectRatio)
	})

	t.Run("modern 1K 2K 4K portrait and landscape WxH sizes map cleanly", func(t *testing.T) {
		cases := map[string]string{
			"720x1280":  "9:16",
			"1080x1920": "9:16",
			"1440x2560": "9:16",
			"2160x3840": "9:16",
			"768x1376":  "9:16",
			"1536x2752": "9:16",
			"3072x5504": "9:16",
			"896x1200":  "3:4",
			"1792x2400": "3:4",
			"848x1264":  "2:3",
			"896x1152":  "4:5",
			"1280x720":  "16:9",
			"1920x1080": "16:9",
			"3840x2160": "16:9",
			"1376x768":  "16:9",
			"2048x2048": "1:1",
			"4096x4096": "1:1",
			"1584x672":  "21:9",
		}
		for size, want := range cases {
			require.Equal(t, want, imageRequestSizeToGeminiAspectRatio(size), size)
		}
	})
}
