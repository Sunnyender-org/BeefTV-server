package doubao

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

// Sanitized frozen outbound plans for production tasks 2269, 2270 and 2271.
// Names, durations, resolution, audio and role placement match the failures;
// customer prompts and media are deliberately replaced with inert fixtures.
func TestSeedanceNamedImageRoleRecordedFailures(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	for _, tc := range []struct {
		name     string
		role     string
		duration int
	}{
		{"task2269", "悟空", 8},
		{"task2270", "唐僧", 8},
		{"task2271", "悟空", 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{
				"model": "seedance-2.0-mini", "ratio": "16:9", "duration": tc.duration,
				"resolution": "480p", "generate_audio": true,
				"content": []any{
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/character.png"}, "role": tc.role},
					map[string]any{"type": "text", "text": "角色缓缓向前走。"},
				},
			}
			got, _ := seedanceRecordedSubmit(t, body, &relaycommon.RelayInfo{OriginModelName: "seedance-2.0-mini", UsingGroup: "seedance"})
			require.Len(t, got.Content, 2)
			require.Equal(t, "reference_image", got.Content[0].Role)
			require.Equal(t, "https://example.invalid/character.png", got.Content[0].ImageURL.URL)
			require.Equal(t, "角色缓缓向前走。\n参考图1对应：\""+tc.role+"\"。", got.Content[1].Text)
			require.Equal(t, tc.duration, int(*got.Duration))
			require.Equal(t, "480p", got.Resolution)
			require.Equal(t, "16:9", got.Ratio)
			require.True(t, bool(*got.GenerateAudio))
		})
	}
}

func TestSeedanceImageRolesKeepFramesAndReferenceBindings(t *testing.T) {
	for _, source := range []string{"content", "metadata"} {
		t.Run(source, func(t *testing.T) {
			items := []any{}
			for _, role := range []string{"first_frame", "last_frame", "reference_image", "", "悟空", "Alice"} {
				items = append(items, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/" + role + ".png"}, "role": role})
			}
			items = append(items,
				map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.invalid/v.mp4"}, "role": "reference_video"},
				map[string]any{"type": "audio_url", "audio_url": map[string]any{"url": "https://example.invalid/a.mp3"}, "role": "reference_audio"})
			body := map[string]any{"model": "seedance-2.0-mini", "prompt": "Keep the original prompt."}
			if source == "metadata" {
				body["metadata"] = map[string]any{"content": items}
			} else {
				body["content"] = items
			}
			c, info, a := seedanceClient(t, body, &relaycommon.RelayInfo{OriginModelName: "seedance-2.0-mini"})
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			// Validation, estimation and repeat builds must not accumulate annotations.
			a.EstimateBilling(c, info)
			var previous string
			for pass := 0; pass < 2; pass++ {
				reader, err := a.BuildRequestBody(c, info)
				require.NoError(t, err)
				wire, err := io.ReadAll(reader)
				require.NoError(t, err)
				var got requestPayload
				require.NoError(t, common.Unmarshal(wire, &got))
				require.Len(t, got.Content, 9)
				for i, role := range []string{"first_frame", "last_frame", "reference_image", "", "reference_image", "reference_image", "reference_video", "reference_audio"} {
					require.Equal(t, role, got.Content[i].Role)
				}
				require.Equal(t, "Keep the original prompt.\n参考图5对应：\"悟空\"。\n参考图6对应：\"Alice\"。", got.Content[8].Text)
				if pass > 0 {
					require.Equal(t, previous, string(wire))
				}
				previous = string(wire)
			}
		})
	}
}

func TestSeedanceRejectsMalformedImageRoleBeforeSend(t *testing.T) {
	for _, role := range []any{3, map[string]any{"name": "悟空"}, "reference_video", "reference_audio", " first_frame ", " last_frame ", " "} {
		body := map[string]any{"model": "seedance-2.0-mini", "prompt": "A cube", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/a.png"}, "role": role},
		}}
		c, info, a := seedanceClient(t, body, &relaycommon.RelayInfo{OriginModelName: "seedance-2.0-mini"})
		taskErr := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, taskErr)
		require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		_, err := a.BuildRequestBody(c, info)
		require.Error(t, err)
	}
}

func TestSeedanceNamedRoleDoesNotRetryContentRejection(t *testing.T) {
	service.InitHttpClient()
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var got requestPayload
		require.NoError(t, common.DecodeJson(r.Body, &got))
		require.Equal(t, "reference_image", got.Content[0].Role)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":"ContentPolicyViolation","message":"Rejected by content policy"}}`)
	}))
	defer upstream.Close()
	body := map[string]any{"model": "seedance-2.0-mini", "prompt": "A cube", "content": []any{
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/a.png"}, "role": "悟空"},
	}}
	c, info, a := seedanceClient(t, body, &relaycommon.RelayInfo{OriginModelName: "seedance-2.0-mini"})
	info.ChannelBaseUrl = upstream.URL
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	resp, err := a.DoRequest(c, info, reader)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.True(t, strings.Contains(string(raw), "ContentPolicyViolation"))
	require.Equal(t, 1, calls)
}
