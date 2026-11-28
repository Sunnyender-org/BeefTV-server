package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestVideoDeliveryProjectionOverridesEveryProviderConverter(t *testing.T) {
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{203, 0, 113, 8} })
	source := "https://cdn.provider.example/original.mp4"
	for _, platform := range []constant.TaskPlatform{"1", "24", "45", "48", "50", "53", "54", "55", "56", "58", "72", "future-video-provider"} {
		task := directDeliveryTask(t, source)
		task.Platform = platform
		task.PrivateData.ResultURL = source
		original := *task
		// Some adaptors embed a provider URL; others have no URL at all.
		for _, input := range []string{`{"status":"completed","metadata":{"url":"old-url"}}`, `{"status":"completed"}`} {
			for _, optIn := range []bool{false, true} {
				body, err := ApplyVideoDeliveryResponse(context.Background(), []byte(input), task, optIn, "https://enterprise.beefapi.com/v1")
				require.NoError(t, err)
				var out dto.OpenAIVideo
				require.NoError(t, common.Unmarshal(body, &out))
				if optIn {
					require.Equal(t, dto.VideoStatusCompleted, out.Status)
					require.Equal(t, source, out.Metadata["url"])
					require.Equal(t, "pending", out.Metadata["delivery_status"], "archive state remains visible independently of direct playback")
				} else {
					require.Equal(t, dto.VideoStatusInProgress, out.Status)
					require.Equal(t, "https://enterprise.beefapi.com/v1/videos/original-paid-task/content", out.Metadata["url"])
				}
			}
		}
		require.Equal(t, original, *task, "status projection must not change generation or billing")
	}
}

func TestProtectedVideoResultIsHiddenUntilOriginalArchiveIsReady(t *testing.T) {
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	task := directDeliveryTask(t, "")
	task.PrivateData.Key = "private+server-key"
	task.PrivateData.ResultURL = "https://provider.example/video?key=private%2Bserver-key"
	body, err := ApplyVideoDeliveryResponse(context.Background(), []byte(`{"status":"completed","metadata":{"url":"https://provider.example/video?key=private%2Bserver-key"}}`), task, true, "https://global.beefapi.com/v1")
	require.NoError(t, err)
	require.NotContains(t, string(body), "server-key")
	var out dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusInProgress, out.Status)
	require.Equal(t, "https://global.beefapi.com/v1/videos/original-paid-task/content", out.Metadata["url"])
	task.PrivateData.ResultObjectKey = "original-object"
	task.PrivateData.VideoDeliveryState = "ready"
	body, err = ApplyVideoDeliveryResponse(context.Background(), body, task, true, "https://global.beefapi.com/v1")
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(body, &out))
	require.Equal(t, dto.VideoStatusCompleted, out.Status)
}

func TestPublicVideoPayloadRedactsNestedEncodedCredential(t *testing.T) {
	task := directDeliveryTask(t, "")
	task.PrivateData.Key = "private+server-key"
	body := []byte(`{"response":{"samples":[{"video":{"uri":"https://provider.example/file?key=private%2bserver-key"}}]},"publicField":"keep"}`)
	task.Data = body
	public := PublicVideoTaskData(body, task)
	require.NotContains(t, string(public), "server-key")
	require.Contains(t, string(public), `"publicField":"keep"`)
	require.Equal(t, string(body), string(task.Data), "public redaction must not change persisted provider evidence")
}
