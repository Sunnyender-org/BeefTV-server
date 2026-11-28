package doubao

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReferenceTransportPolicies(t *testing.T) {
	for _, tc := range []struct {
		host, model, want string
		policy            map[string]string
	}{
		{"https://www.whatstoken.ai", "seedance-2.0-fast", "https", nil},
		{"https://www.whatstoken.ai", "seedance-2.0-mini", "https", nil},
		{"https://www.whatstoken.ai", "seedance-2-0-mini-NSFW", "https", nil},
		{"https://www.whatstoken.ai", "seedance-2.0-self-developed", "https", nil},
		{"https://www.whatstoken.ai", "seedance-2.5", "https", nil},
		{"https://www.whatstoken.ai", "seedance-2-5-NSFW", "https", nil},
		{"https://whatstoken.ai.evil.example", "seedance-2-5-NSFW", "preserve", nil},
		{"https://whatstoken.ai", "seedance-2.0-proxy", "https", nil},
		{"https://www.whatstoken.ai", "seedance-2.0-official", "https", nil},
		{"https://www.whatstoken.ai", "seedance-2.0-official2", "https", nil},
		{"https://www.whatstoken.ai", "seedance-2.5-official", "https", nil},
		{"https://www.whatstoken.ai", "seedance-2.5-official-relay", "https", nil},
		{"https://whatstoken.ai.evil.example", "seedance-2.0-proxy", "preserve", nil},
		{"https://ark.cn-beijing.volces.com", "doubao-seedance-2-0", "video_https", nil},
		{"https://ark.ap-southeast.bytepluses.com", "dreamina-seedance-2-0-fast-260128", "video_https", nil},
		{"https://ark.ap-southeast.bytepluses.com.attacker.test", "dreamina-seedance-2-0-fast-260128", "preserve", nil},
		{"https://ark.ap-southeast.bytepluses.com", "dreamina-seedance-2-5-260628", "preserve", map[string]string{"default": "preserve"}},
		{"https://custom.example", "custom", "https", map[string]string{"default": "https"}},
		{"https://whatstoken.ai", "seedance-2.0-proxy", "preserve", map[string]string{"default": "https", "seedance-2.0-proxy": "preserve"}},
	} {
		a := &TaskAdaptor{baseURL: tc.host, referenceTransport: tc.policy}
		got, err := a.resolveReferenceTransport(tc.model)
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "host=%s model=%s", tc.host, tc.model)
	}
	_, err := (&TaskAdaptor{referenceTransport: map[string]string{"default": "typo"}}).resolveReferenceTransport("model")
	require.Error(t, err)
}

func TestNativeTransportPreservesSupportedInputs(t *testing.T) {
	// Invalid data would fail hosting: native image/audio must remain untouched.
	body := &requestPayload{Model: "doubao-seedance-2-0", Content: []ContentItem{
		{Type: "image_url", ImageURL: &MediaURL{URL: "data:image/png;base64,a"}},
		{Type: "audio_url", AudioURL: &MediaURL{URL: "data:audio/wav;base64,a"}},
		{Type: "video_url", VideoURL: &MediaURL{URL: "https://example.com/public.mp4"}},
		{Type: "image_url", ImageURL: &MediaURL{URL: "asset://account-scoped-id"}},
	}}
	a := &TaskAdaptor{baseURL: "https://ark.cn-beijing.volces.com"}
	require.NoError(t, a.hostOfficialReferenceImages(context.Background(), body))
	require.Equal(t, "data:image/png;base64,a", body.Content[0].ImageURL.URL)
	require.Equal(t, "data:audio/wav;base64,a", body.Content[1].AudioURL.URL)
	require.Equal(t, "https://example.com/public.mp4", body.Content[2].VideoURL.URL)
	require.Equal(t, "asset://account-scoped-id", body.Content[3].ImageURL.URL)
}
