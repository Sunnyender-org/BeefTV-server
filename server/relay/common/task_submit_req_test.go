package common

import (
	"testing"

	core "github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestTaskSubmitReqAcceptsClientMediaShapes(t *testing.T) {
	t.Parallel()

	t.Run("string image still works", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","image":"https://example.invalid/a.png"}`), &req))
		require.Equal(t, "https://example.invalid/a.png", req.Image)
		require.Equal(t, []string{"https://example.invalid/a.png"}, req.Images)
	})

	t.Run("image url object", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","image":{"url":"https://example.invalid/a.png"}}`), &req))
		require.Equal(t, "https://example.invalid/a.png", req.Image)
		require.Equal(t, []string{"https://example.invalid/a.png"}, req.Images)
	})

	t.Run("nested image_url object", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","image":{"type":"image_url","image_url":{"url":"https://example.invalid/a.png"}}}`), &req))
		require.Equal(t, "https://example.invalid/a.png", req.Image)
	})

	t.Run("canvas src", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","image":{"src":"https://example.invalid/a.png"}}`), &req))
		require.Equal(t, "https://example.invalid/a.png", req.Image)
	})

	t.Run("input_reference object", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","input_reference":{"image_url":"https://example.invalid/a.png"}}`), &req))
		require.Equal(t, "https://example.invalid/a.png", req.Image)
		require.Equal(t, "https://example.invalid/a.png", req.InputReference)
	})

	t.Run("images array of objects", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","images":[{"url":"https://example.invalid/a.png"},{"url":"https://example.invalid/b.png"}]}`), &req))
		require.Equal(t, []string{"https://example.invalid/a.png", "https://example.invalid/b.png"}, req.Images)
		require.Equal(t, "https://example.invalid/a.png", req.Image)
	})

	t.Run("seconds number", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","seconds":10}`), &req))
		require.Equal(t, "10", req.Seconds)
	})

	t.Run("size object", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","size":{"width":1280,"height":720}}`), &req))
		require.Equal(t, "1280x720", req.Size)
	})

	t.Run("first and last frames become content", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","first_frame":{"url":"https://example.invalid/first.png"},"last_frame":{"url":"https://example.invalid/last.png"}}`), &req))
		require.Equal(t, "https://example.invalid/first.png", req.Image)
		require.Equal(t, []string{"https://example.invalid/first.png", "https://example.invalid/last.png"}, req.Images)
		require.Equal(t, "https://example.invalid/last.png", req.Metadata["image_tail"])
		require.Equal(t, "https://example.invalid/first.png", req.Metadata["first_frame_image"])
		require.Equal(t, "https://example.invalid/last.png", req.Metadata["last_frame_image"])
		var content []map[string]any
		require.NoError(t, core.Unmarshal(req.Content, &content))
		require.Equal(t, "first_frame", content[0]["role"])
		require.Equal(t, "last_frame", content[1]["role"])
	})

	t.Run("reference images become content", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","reference_images":[{"url":"https://example.invalid/a.png"},{"url":"https://example.invalid/b.png"}]}`), &req))
		require.Equal(t, []string{"https://example.invalid/a.png", "https://example.invalid/b.png"}, req.Images)
		var content []map[string]any
		require.NoError(t, core.Unmarshal(req.Content, &content))
		require.Equal(t, "reference_image", content[0]["role"])
		require.Len(t, content, 2)
	})

	t.Run("explicit content is not replaced", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","content":[],"image":{"url":"https://example.invalid/a.png"}}`), &req))
		require.Equal(t, "[]", string(req.Content))
		require.Equal(t, "https://example.invalid/a.png", req.Image)
	})

	t.Run("file_id is rejected clearly", func(t *testing.T) {
		var req TaskSubmitReq
		err := core.Unmarshal([]byte(`{"prompt":"p","image":{"file_id":"file_123"}}`), &req)
		require.Error(t, err)
		require.Contains(t, err.Error(), "file_id")
	})

	t.Run("input_reference string", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","input_reference":"https://example.invalid/a.png"}`), &req))
		require.Equal(t, "https://example.invalid/a.png", req.Image)
		require.Equal(t, "https://example.invalid/a.png", req.InputReference)
	})

	t.Run("camelCase first and last frames", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","firstFrameUrl":"https://example.invalid/first.png","lastFrameUrl":"https://example.invalid/last.png"}`), &req))
		require.Equal(t, "https://example.invalid/first.png", req.Image)
		require.Equal(t, []string{"https://example.invalid/first.png", "https://example.invalid/last.png"}, req.Images)
		require.Equal(t, "https://example.invalid/last.png", req.Metadata["image_tail"])
		var content []map[string]any
		require.NoError(t, core.Unmarshal(req.Content, &content))
		require.Equal(t, "first_frame", content[0]["role"])
		require.Equal(t, "last_frame", content[1]["role"])
	})

	t.Run("openrouter frame_images", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","frame_images":[{"type":"image_url","image_url":{"url":"https://example.invalid/first.png"},"frame_type":"first_frame"},{"type":"image_url","image_url":{"url":"https://example.invalid/last.png"},"frame_type":"last_frame"}]}`), &req))
		require.Equal(t, "https://example.invalid/first.png", req.Image)
		require.Equal(t, "https://example.invalid/last.png", req.Metadata["image_tail"])
	})

	t.Run("kling image_list", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","image_list":[{"image_url":"https://example.invalid/first.png","type":"first_frame"},{"image_url":"https://example.invalid/last.png","type":"end_frame"}]}`), &req))
		require.Equal(t, "https://example.invalid/first.png", req.Image)
		require.Equal(t, "https://example.invalid/last.png", req.Metadata["image_tail"])
	})

	t.Run("runway prompt_image", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","prompt_image":[{"uri":"https://example.invalid/first.png","position":"first"},{"uri":"https://example.invalid/last.png","position":"last"}]}`), &req))
		require.Equal(t, "https://example.invalid/first.png", req.Image)
		require.Equal(t, "https://example.invalid/last.png", req.Metadata["image_tail"])
	})

	t.Run("blob url is rejected", func(t *testing.T) {
		var req TaskSubmitReq
		err := core.Unmarshal([]byte(`{"prompt":"p","image":"blob:https://example.invalid/1"}`), &req)
		require.Error(t, err)
		require.Contains(t, err.Error(), "blob")
	})

	t.Run("asset url is rejected", func(t *testing.T) {
		var req TaskSubmitReq
		err := core.Unmarshal([]byte(`{"prompt":"p","image":"asset://abc"}`), &req)
		require.Error(t, err)
		require.Contains(t, err.Error(), "asset")
	})

	t.Run("nested file_id is rejected even with url", func(t *testing.T) {
		var req TaskSubmitReq
		err := core.Unmarshal([]byte(`{"prompt":"p","image":{"url":"https://example.invalid/a.png","file_id":"file_123"}}`), &req)
		require.Error(t, err)
		require.Contains(t, err.Error(), "file_id")
	})

	t.Run("empty image object is rejected", func(t *testing.T) {
		var req TaskSubmitReq
		err := core.Unmarshal([]byte(`{"prompt":"p","image":{}}`), &req)
		require.Error(t, err)
		require.Contains(t, err.Error(), "no URL")
	})

	t.Run("empty image string falls through to first_frame", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","image":"","first_frame":{"url":"https://example.invalid/a.png"}}`), &req))
		require.Equal(t, "https://example.invalid/a.png", req.Image)
	})

	t.Run("explicit empty content keeps image fields", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","content":[],"first_frame":{"url":"https://example.invalid/first.png"},"last_frame":{"url":"https://example.invalid/last.png"}}`), &req))
		require.Equal(t, "[]", string(req.Content))
		require.Equal(t, "https://example.invalid/first.png", req.Image)
		require.Equal(t, []string{"https://example.invalid/first.png", "https://example.invalid/last.png"}, req.Images)
	})

	t.Run("string metadata still works with object image", func(t *testing.T) {
		var req TaskSubmitReq
		require.NoError(t, core.Unmarshal([]byte(`{"prompt":"p","image":{"url":"https://example.invalid/a.png"},"metadata":"{\"resolution\":\"720p\"}"}`), &req))
		require.Equal(t, "https://example.invalid/a.png", req.Image)
		require.Equal(t, "720p", req.Metadata["resolution"])
	})
}

func TestParseSeedanceEffectiveAcceptsObjectImage(t *testing.T) {
	t.Parallel()
	eff, err := ParseSeedanceEffective(map[string]any{
		"image": map[string]any{"url": "https://example.invalid/a.png"},
	})
	require.NoError(t, err)
	require.Equal(t, 1, len(eff.Items))
	images, _, _, _, _ := eff.MediaCounts()
	require.Equal(t, 1, images)

	eff, err = ParseSeedanceEffective(map[string]any{
		"first_frame": map[string]any{"url": "https://example.invalid/first.png"},
		"last_frame":  map[string]any{"url": "https://example.invalid/last.png"},
	})
	require.NoError(t, err)
	images, _, _, first, last := eff.MediaCounts()
	require.Equal(t, 2, images)
	require.True(t, first)
	require.True(t, last)

	eff, err = ParseSeedanceEffective(map[string]any{
		"first_frame":      map[string]any{"url": "https://example.invalid/first.png"},
		"last_frame":       map[string]any{"url": "https://example.invalid/last.png"},
		"reference_images": []any{"https://example.invalid/ref.png"},
	})
	require.NoError(t, err)
	images, _, _, first, last = eff.MediaCounts()
	require.Equal(t, 3, images)
	require.True(t, first)
	require.True(t, last)
}
