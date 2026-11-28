package doubao

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"testing"

	"github.com/stretchr/testify/require"
)

func frameData(t *testing.T, w, h int) string {
	t.Helper()
	var out bytes.Buffer
	require.NoError(t, png.Encode(&out, image.NewRGBA(image.Rect(0, 0, w, h))))
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
}

func TestWhatsTokenFirstFrameRatio(t *testing.T) {
	for _, tc := range []struct {
		w, h  int
		ratio string
	}{{640, 640, "1:1"}, {1280, 720, "16:9"}, {720, 1280, "9:16"}, {800, 600, "4:3"}, {600, 800, "3:4"}, {1400, 600, "21:9"}} {
		t.Run(tc.ratio, func(t *testing.T) {
			body := &requestPayload{Model: "seedance-2.5-official", Ratio: "adaptive", Content: []ContentItem{{Type: "image_url", Role: "first_frame", ImageURL: &MediaURL{URL: frameData(t, tc.w, tc.h)}}}}
			a := &TaskAdaptor{baseURL: "https://www.whatstoken.ai"}
			require.NoError(t, a.adaptWhatsTokenRatio(nil, body))
			require.Equal(t, tc.ratio, body.Ratio)
		})
	}
}

func TestWhatsTokenRatioScopeAndNoSilentCrop(t *testing.T) {
	frame := frameData(t, 640, 640)
	for _, tc := range []struct {
		base, model, role string
		untouched         bool
	}{{"https://ark.cn-beijing.volces.com", "seedance-2.5-official", "first_frame", true}, {"https://whatstoken.ai.evil.invalid", "seedance-2.5-official", "first_frame", true}, {"https://whatstoken.ai", "seedance-2.0-official2", "first_frame", true}, {"https://whatstoken.ai", "seedance-2.5-self-developed", "first_frame", true}, {"https://whatstoken.ai", "seedance-2.5-official", "reference_image", true}} {
		body := &requestPayload{Model: tc.model, Ratio: "adaptive", Content: []ContentItem{{Type: "image_url", Role: tc.role, ImageURL: &MediaURL{URL: frame}}}}
		require.NoError(t, (&TaskAdaptor{baseURL: tc.base}).adaptWhatsTokenRatio(nil, body))
		require.Equal(t, "adaptive", body.Ratio)
	}
	a := &TaskAdaptor{baseURL: "https://whatstoken.ai"}
	body := &requestPayload{Model: "seedance-2.5-official", Ratio: "16:9", Content: []ContentItem{{Type: "image_url", Role: "first_frame", ImageURL: &MediaURL{URL: frame}}}}
	require.ErrorContains(t, a.adaptWhatsTokenRatio(nil, body), "video_first_frame_ratio_mismatch")
	require.Equal(t, "16:9", body.Ratio)
	body.Ratio = "adaptive"
	body.Content[0].ImageURL.URL = frameData(t, 700, 600)
	require.ErrorContains(t, a.adaptWhatsTokenRatio(nil, body), "video_first_frame_ratio_unsupported")
	body.Content[0].ImageURL.URL = "data:image/png;base64,invalid"
	require.ErrorContains(t, a.adaptWhatsTokenRatio(nil, body), "video_first_frame_ratio_unreadable")
}

func TestWhatsTokenFrameFetchBlocksPrivateURLs(t *testing.T) {
	for _, u := range []string{"http://example.com/a.png", "https://127.0.0.1/a.png", "https://169.254.169.254/latest/meta-data", "https://user:pass@example.com/a.png"} {
		_, err := whatsTokenFrameConfig(context.Background(), u)
		require.Error(t, err)
	}
}
