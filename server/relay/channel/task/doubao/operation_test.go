package doubao

import (
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestCanonicalSeedanceOperationsKeepRolesAndBusinessControlsOnWire(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	two, twoFive := seedance20Spec(), seedance25Spec()
	saveSeedanceCatalog(t, two, twoFive)
	image := func(role, name string) any {
		return map[string]any{"type": "image_url", "role": role, "image_url": map[string]any{"url": "https://example.invalid/" + name + ".png"}}
	}
	audio := map[string]any{"type": "audio_url", "role": "reference_audio", "audio_url": map[string]any{"url": "https://example.invalid/a.wav"}}
	got, _ := seedanceRecordedSubmit(t, map[string]any{"model": two.ID, "prompt": "reference", "seconds": "5", "aspect_ratio": "9:16", "metadata": map[string]any{"operation": "image_to_video", "generate_audio": false, "watermark": false}, "content": []any{image("reference_image", "ref")}}, &rc.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"})
	require.Equal(t, "reference_image", got.Content[0].Role)
	require.Equal(t, "9:16", got.Ratio)
	require.EqualValues(t, 5, *got.Duration)
	require.False(t, bool(*got.GenerateAudio))
	require.False(t, bool(*got.Watermark))
	got, _ = seedanceRecordedSubmit(t, map[string]any{"model": twoFive.ID, "prompt": "frames with voice", "seconds": "5", "aspect_ratio": "9:16", "metadata": map[string]any{"operation": "image_to_video", "generate_audio": false, "watermark": false}, "content": []any{image("first_frame", "start"), image("last_frame", "end"), audio}}, &rc.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
	require.Equal(t, "first_frame", got.Content[0].Role)
	require.Equal(t, "last_frame", got.Content[1].Role)
	require.Equal(t, "reference_audio", got.Content[2].Role)
	require.Equal(t, "adaptive", got.Ratio)
	require.EqualValues(t, 5, *got.Duration)
	got, _ = seedanceRecordedSubmit(t, map[string]any{"model": twoFive.ID, "prompt": "edit", "seconds": "-1", "metadata": map[string]any{"operation": "inpaint"}, "content": []any{map[string]any{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": "https://example.invalid/v.mp4"}}}}, &rc.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
	require.Equal(t, "edit", got.OmniReferenceTaskType)
	require.Equal(t, "adaptive", got.Ratio)
	require.EqualValues(t, -1, *got.Duration)
	for _, body := range []map[string]any{
		{"metadata": map[string]any{"operation": "text_to_video"}, "content": []any{image("reference_image", "ref")}},
		{"metadata": map[string]any{"operation": "image_to_video"}, "content": []any{image("first_frame", "a"), image("first_frame", "b")}},
		{"operation": "image_to_video", "metadata": map[string]any{"operation": "reference_to_video"}, "content": []any{image("reference_image", "ref")}},
	} {
		body["model"] = twoFive.ID
		body["prompt"] = "reject"
		body["seconds"] = "5"
		c, info, a := seedanceClient(t, body, &rc.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
		_, err := a.BuildRequestBody(c, info)
		require.Error(t, err)
	}
}
