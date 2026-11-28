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
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The upstream wire body is where recovery is won or lost: without a callback
// URL a lost create response strands the reservation, because the provider
// cannot be enumerated or replayed (verified 2026-09-20).
func TestManagedVideoSubmissionCarriesSignedCallbackURL(t *testing.T) {
	service.InitHttpClient()
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	restoreKey := service.SetVideoCallbackSigningKeyForTest("unit-test-callback-key")
	t.Cleanup(restoreKey)
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://callback.example.test")

	signed := "https://callback.example.test" + service.VideoCallbackPath + "task_wire_1?sig=" + service.SignVideoCallbackTaskID("task_wire_1")
	require.NotEmpty(t, service.SignVideoCallbackTaskID("task_wire_1"))

	tests := []struct {
		name   string
		fields string
		taskID string
		want   string
	}{
		{"managed submission", `"duration":4`, "task_wire_1", signed},
		{"caller keeps its own callback", `"duration":4,"callback_url":"https://client.example/cb"`, "task_wire_1", "https://client.example/cb"},
		{"empty callback is not a choice", `"duration":4,"callback_url":""`, "task_wire_1", signed},
		{"whitespace callback is not a choice", `"duration":4,"callback_url":"   "`, "task_wire_1", signed},
		{"no public task id, no callback", `"duration":4`, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"seedance-2.0-mini","prompt":"callback recovery",`+tt.fields+`}`))
			c.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{
				OriginModelName: "seedance-2.0-mini",
				UsingGroup:      "workbuddy",
				ChannelMeta:     &relaycommon.ChannelMeta{},
				TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: tt.taskID},
			}
			a := &TaskAdaptor{}
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			body, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			var got requestPayload
			require.NoError(t, common.Unmarshal(raw, &got))
			require.Equal(t, tt.want, got.CallbackURL)
		})
	}
}

// Estimation paths can reach the payload builder without a task relay context;
// reading the embedded pointer blindly would panic inside the relay.
func TestVideoCallbackFallbackToleratesMissingRelayInfo(t *testing.T) {
	restoreKey := service.SetVideoCallbackSigningKeyForTest("unit-test-callback-key")
	t.Cleanup(restoreKey)
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://callback.example.test")

	payload := &requestPayload{}
	applyVideoCallbackFallback(payload, relaycommon.SeedanceEffective{}, nil)
	require.Empty(t, payload.CallbackURL)
	applyVideoCallbackFallback(payload, relaycommon.SeedanceEffective{}, &relaycommon.RelayInfo{})
	require.Empty(t, payload.CallbackURL)

	own := "https://client.example/cb"
	applyVideoCallbackFallback(payload, relaycommon.SeedanceEffective{CallbackURL: &own}, &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_owned"}})
	require.Empty(t, payload.CallbackURL, "a caller-provided callback is never replaced")
}
