package service

import (
	"bytes"
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestImageRouteMultipartCountsURLAliasesAndMask(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range map[string]string{"model": "gpt-image-2", "size": "1024x1024", "image": "https://example.com/a.png", "reference_images[]": "https://example.com/b.png", "mask_image_url": "https://example.com/mask.png"} {
		require.NoError(t, writer.WriteField(key, value))
	}
	file, err := writer.CreateFormFile("images[]", "reference.png")
	require.NoError(t, err)
	_, err = file.Write([]byte("reference"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	c := newTestGinContext()
	c.Request = httptest.NewRequest("POST", "/v1/images/edits", &body)
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	require.NoError(t, CaptureImageRouteInput(c))
	value, exists := c.Get(imageRouteInputKey)
	require.True(t, exists)
	input := value.(dto.ImageRouteInput)
	require.Equal(t, 3, input.References)
	require.True(t, input.Mask)
	require.Equal(t, "low", input.Quality)
	settings := dto.ChannelSettings{ImageRoutes: map[string][]dto.ImageRoute{"gpt-image-2": {{UpstreamModel: "cheap", Qualities: []string{"low"}, Sizes: []string{"1024x1024"}, Operations: []string{"edit"}, MaxReferences: 3, MaxOutputs: 1}}}}
	_, _, err = settings.ResolveImageRoute("gpt-image-2", input)
	require.Error(t, err, "a URL mask must skip a channel without verified mask support")
}

func TestImageParameterRoutesSkipBeforeDispatchInSyncAndDurableSelectors(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(map[bool]string{false: "database", true: "cache"}[cached], func(t *testing.T) {
			db := setupOnlineExperienceWorkerDB(t)
			previous := common.MemoryCacheEnabled
			common.MemoryCacheEnabled = cached
			t.Cleanup(func() {
				common.MemoryCacheEnabled = previous
				if previous {
					model.InitChannelCache()
				}
			})
			settings := dto.ChannelSettings{ImageRoutes: map[string][]dto.ImageRoute{"gpt-image-2": {{UpstreamModel: "gpt-image-2-all", Qualities: []string{"low"}, Sizes: []string{"1024x1024"}, Operations: []string{"generate"}, MaxOutputs: 1}}}}
			raw, err := common.Marshal(settings)
			require.NoError(t, err)
			seedOnlineExperienceWorkerChannel(t, db, 188, constant.ChannelTypeOpenAI, 5, raw, 0)
			seedOnlineExperienceWorkerChannel(t, db, 451, constant.ChannelTypeOpenAI, 4, raw, 0)
			seedOnlineExperienceWorkerChannel(t, db, 455, constant.ChannelTypeTencent, 3, nil, 0)
			require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 455).Update("model_mapping", `{"gpt-image-2":"vod/OG/image2"}`).Error)
			if cached {
				model.InitChannelCache()
			}
			for _, q := range []string{"auto", "high"} {
				c := newTestGinContext()
				c.Request = httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","quality":"`+q+`","size":"1024x1024"}`))
				c.Request.Header.Set("Content-Type", "application/json")
				require.NoError(t, CaptureImageRouteInput(c))
				selected, _, err := CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: c, TokenGroup: "member", ModelName: "gpt-image-2"})
				require.NoError(t, err)
				want := 188
				if q == "high" {
					want = 455
				}
				require.Equal(t, want, selected.Id)
				op := &model.OnlineTaskOperation{Model: "gpt-image-2", RoutingGroup: "member", Operation: "generate"}
				effective := dto.DefaultImageQuality("gpt-image-2", q)
				request := dto.OnlineExperienceTaskSubmitRequest{Quality: &effective, Size: common.GetPointer("1024x1024")}
				selected, err = SelectOnlineExperienceImageChannel(context.Background(), op, nil, 0, request)
				require.NoError(t, err)
				require.Equal(t, want, selected.Id)
				withLineage, err := SelectOnlineExperienceImageChannel(context.Background(), op, nil, 2, request)
				require.NoError(t, err)
				require.Equal(t, want, withLineage.Id, "generation lineage must not exclude a reference-free route")
				if q == "auto" {
					old := request
					old.Quality = &q
					oldChannel, err := SelectOnlineExperienceImageChannel(context.Background(), op, nil, 0, old)
					require.NoError(t, err)
					require.Equal(t, 455, oldChannel.Id)
					ExcludeChannelForRequest(c, 188)
					selected, _, err = CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: c, TokenGroup: "member", ModelName: "gpt-image-2", Retry: common.GetPointer(1)})
					require.NoError(t, err)
					require.Equal(t, 451, selected.Id)
				}
			}
		})
	}
}
