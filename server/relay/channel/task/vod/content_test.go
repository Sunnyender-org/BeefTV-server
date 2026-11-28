package vod

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestCanonicalWanVODRetainsSharedFramesAndMetadata(t *testing.T) {
	c, info := wanContext(t, `{"model":"wan3.0-video","prompt":"frames","seconds":"5","resolution":"720p","aspect_ratio":"9:16","metadata":{"operation":"image_to_video","generate_audio":false,"watermark":false},"content":[{"type":"image_url","role":"first_frame","url":"https://example.invalid/start.png"},{"type":"image_url","role":"last_frame","url":"https://example.invalid/end.png"}]}`)
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, common.DecodeJson(reader, &got))
	files := got["FileInfos"].([]any)
	require.Len(t, files, 2)
	require.Equal(t, "FirstFrame", files[0].(map[string]any)["Usage"])
	require.Equal(t, "LastFrame", files[1].(map[string]any)["Usage"])
	out := got["OutputConfig"].(map[string]any)
	require.Equal(t, "Disabled", out["AudioGeneration"])
	require.Equal(t, "720P", out["Resolution"])
}

func TestCanonicalVODSeedancePreservesReferenceIntentAndControls(t *testing.T) {
	vegaCatalog(t)
	c, info, a := vegaContext(t, "seedance-2.0", `"seconds":"5","resolution":"720p","aspect_ratio":"9:16","metadata":{"operation":"image_to_video","generate_audio":false,"watermark":false},"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.invalid/ref.png"}}]`)
	require.NoError(t, helper.ModelMappedHelper(c, info, nil))
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, common.DecodeJson(reader, &got))
	files := got["FileInfos"].([]any)
	require.Equal(t, "Reference", files[0].(map[string]any)["Usage"])
	out := got["OutputConfig"].(map[string]any)
	require.Equal(t, "9:16", out["AspectRatio"])
	require.Equal(t, "Disabled", out["AudioGeneration"])
	require.Equal(t, "Disabled", out["LogoAdd"])
}
