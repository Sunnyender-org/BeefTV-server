package vidu

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestClientEnvelopeKeepsProviderOptions(t *testing.T) {
	raw, err := rc.NormalizeVideoRequest(map[string]any{"model": "viduq2", "input": map[string]any{"prompt": "cat"}, "parameters": map[string]any{"duration": 5, "aspect_ratio": "16:9", "resolution": "720P"}})
	require.NoError(t, err)
	data, err := common.Marshal(raw)
	require.NoError(t, err)
	var req rc.TaskSubmitReq
	require.NoError(t, common.Unmarshal(data, &req))
	payload, err := (&TaskAdaptor{}).convertToRequestPayload(&req, &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "viduq2"}})
	require.NoError(t, err)
	require.Equal(t, "720p", payload.Resolution)
}

func TestViduAspectRatioMapsOnTextAndReferenceAndOmitsOnImage(t *testing.T) {
	for _, tc := range []struct {
		name           string
		body           string
		action         string
		wantRatio      string
		wantResolution string
	}{
		{"text2video aspect_ratio", `{"model":"viduq2","prompt":"cat","aspect_ratio":"9:16","resolution":"720p"}`, constant.TaskActionTextGenerate, "9:16", "720p"},
		{"text2video ratio", `{"model":"viduq2","prompt":"cat","ratio":"9:16","resolution":"720p"}`, constant.TaskActionTextGenerate, "9:16", "720p"},
		{"text2video size ratio literal", `{"model":"viduq2","prompt":"cat","size":"9:16"}`, constant.TaskActionTextGenerate, "9:16", "1080p"},
		{"text2video size pixel portrait", `{"model":"viduq2","prompt":"cat","size":"720x1280"}`, constant.TaskActionTextGenerate, "9:16", "720p"},
		{"text2video non-standard pixel size 720x900 derives 720p", `{"model":"viduq2","prompt":"cat","size":"720x900"}`, constant.TaskActionTextGenerate, "", "720p"},
		{"text2video non-standard pixel size 720x900 honors explicit resolution", `{"model":"viduq2","prompt":"cat","size":"720x900","resolution":"1080p"}`, constant.TaskActionTextGenerate, "", "1080p"},
		{"text2video non-standard pixel size 1280x800 defaults 1080p", `{"model":"viduq2","prompt":"cat","size":"1280x800"}`, constant.TaskActionTextGenerate, "", "1080p"},
		{"text2video non-standard pixel size 1280x800 honors explicit resolution", `{"model":"viduq2","prompt":"cat","size":"1280x800","resolution":"720p"}`, constant.TaskActionTextGenerate, "", "720p"},
		{"reference2video aspect_ratio", `{"model":"viduq2","prompt":"cat","aspect_ratio":"9:16","images":["https://a","https://b","https://c"]}`, constant.TaskActionReferenceGenerate, "9:16", "1080p"},
		{"img2video omits aspect_ratio", `{"model":"viduq2","prompt":"cat","aspect_ratio":"9:16","images":["https://a"]}`, constant.TaskActionGenerate, "", "1080p"},
		{"start-end2video omits aspect_ratio", `{"model":"viduq2","prompt":"cat","aspect_ratio":"9:16","images":["https://a","https://b"]}`, constant.TaskActionFirstTailGenerate, "", "1080p"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req rc.TaskSubmitReq
			require.NoError(t, common.UnmarshalJsonStr(tc.body, &req))
			info := &rc.RelayInfo{
				TaskRelayInfo: &rc.TaskRelayInfo{Action: tc.action},
				ChannelMeta:   &rc.ChannelMeta{UpstreamModelName: "viduq2"},
			}
			payload, err := (&TaskAdaptor{}).convertToRequestPayload(&req, info)
			require.NoError(t, err)
			encoded, err := common.Marshal(payload)
			require.NoError(t, err)
			var wire map[string]any
			require.NoError(t, common.Unmarshal(encoded, &wire))
			if tc.wantRatio == "" {
				require.NotContains(t, wire, "aspect_ratio")
			} else {
				require.Equal(t, tc.wantRatio, wire["aspect_ratio"])
			}
			require.Equal(t, tc.wantResolution, wire["resolution"])
		})
	}
}

func TestViduParseTaskResultClassifiesMissingURLOnSuccess(t *testing.T) {
	a := &TaskAdaptor{}
	for _, body := range []string{
		`{"state":"success","creations":[]}`,
		`{"state":"success","creations":[{"url":""}]}`,
		`{"state":"success","creations":[{"url":"http://example.invalid/out.mp4"}]}`,
	} {
		res, err := a.ParseTaskResult([]byte(body))
		require.Nil(t, res, body)
		require.ErrorIs(t, err, rc.ErrTerminalSuccessMissingOutput, body)
	}
}
