package fal

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestFalH3BeefTVScenePresetValidationAndPassthrough(t *testing.T) {
	previous := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(previous)) })
	catalog := `{
		"minimax-h3-beeftv": {
			"id": "minimax-h3-beeftv",
			"label": "MiniMax H3 BeefTV",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 9, "min": 0, "maxBytes": 31457280},
			"videos": {"max": 3, "min": 0, "maxBytes": 52428800, "maxTotalSeconds": 15},
			"audios": {"max": 3, "min": 0, "maxBytes": 15000000, "maxTotalSeconds": 15},
			"seconds": {"min": 5, "max": 15, "fallback": 5},
			"resolutions": ["768p", "480p", "1080p"],
			"ratios": ["16:9", "9:16", "1:1", "21:9", "4:3", "3:4", "adaptive"],
			"sizes": [],
			"audio": true,
			"pricing": {
				"mode": "seconds",
				"rates": {
					"1080p": {"output": 0.30, "reference_video": 0},
					"768p": {"output": 0.15, "reference_video": 0},
					"480p": {"output": 0.10, "reference_video": 0}
				},
				"reference_image": 0,
				"free_reference_images": 9,
				"min_reference_seconds": 0
			}
		},
		"minimax-h3": {
			"id": "minimax-h3",
			"label": "MiniMax H3",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 9, "min": 0, "maxBytes": 31457280},
			"videos": {"max": 3, "min": 0, "maxBytes": 52428800, "maxTotalSeconds": 15},
			"audios": {"max": 3, "min": 0, "maxBytes": 15000000, "maxTotalSeconds": 15},
			"seconds": {"min": 5, "max": 15, "fallback": 5},
			"resolutions": ["768p", "480p"],
			"ratios": ["16:9"],
			"sizes": [],
			"audio": true,
			"pricing": {
				"mode": "seconds",
				"rates": {"768p": {"output": 0.61, "reference_video": 0}, "480p": {"output": 0.50, "reference_video": 0}},
				"reference_image": 0.81,
				"free_reference_images": 5,
				"min_reference_seconds": 0
			}
		},
		"minimax-h3-max-style-hand-drawn": {
			"id": "minimax-h3-max-style-hand-drawn",
			"label": "H3 手绘",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 1, "min": 0, "maxBytes": 31457280},
			"videos": {"max": 0, "min": 0, "maxBytes": 0},
			"audios": {"max": 0, "min": 0, "maxBytes": 0},
			"seconds": {"min": 5, "max": 10, "fallback": 5},
			"resolutions": ["768p"],
			"ratios": ["16:9"],
			"sizes": [],
			"audio": true,
			"pricing": {
				"mode": "seconds",
				"rates": {"768p": {"output": 0.50, "reference_video": 0}},
				"reference_image": 0,
				"free_reference_images": 0,
				"min_reference_seconds": 0
			}
		}
	}`
	require.NoError(t, ratio_setting.UpdateVideoCatalog(catalog))

	for _, preset := range []string{"auto", "combat", "weapon", "gunfu", "realism", "camera", "anime2d"} {
		t.Run("accepts "+preset, func(t *testing.T) {
			c, info := requestContext(`{"prompt":"test","seconds":"5","resolution":"768p","scene_preset":"` + preset + `"}`)
			info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BeefTVModel, ratio_setting.FalH3BeefTVModel
			info.ChannelBaseUrl = "https://h3-gateway.example.test"
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			body, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			var sent map[string]any
			require.NoError(t, json.Unmarshal(raw, &sent))
			require.Equal(t, preset, sent["scene_preset"])
		})
	}

	t.Run("none omits scene_preset on wire", func(t *testing.T) {
		c, info := requestContext(`{"prompt":"test","seconds":"5","resolution":"768p","scene_preset":"none"}`)
		info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BeefTVModel, ratio_setting.FalH3BeefTVModel
		info.ChannelBaseUrl = "https://h3-gateway.example.test"
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		body, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		raw, err := io.ReadAll(body)
		require.NoError(t, err)
		var sent map[string]any
		require.NoError(t, json.Unmarshal(raw, &sent))
		require.NotContains(t, sent, "scene_preset")
	})

	t.Run("preserves scene_preset in reference-to-video", func(t *testing.T) {
		c, info := requestContext(`{"prompt":"test","seconds":"5","resolution":"768p","scene_preset":"weapon","reference_image_urls":["https://8.8.8.8/1.png"]}`)
		info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BeefTVModel, ratio_setting.FalH3BeefTVModel
		info.ChannelBaseUrl = "https://h3-gateway.example.test"
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		body, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		raw, err := io.ReadAll(body)
		require.NoError(t, err)
		var sent map[string]any
		require.NoError(t, json.Unmarshal(raw, &sent))
		require.Equal(t, "weapon", sent["scene_preset"])
	})

	t.Run("rejects unsupported preset value", func(t *testing.T) {
		c, info := requestContext(`{"prompt":"test","seconds":"5","resolution":"768p","scene_preset":"invalid_lora"}`)
		info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BeefTVModel, ratio_setting.FalH3BeefTVModel
		info.ChannelBaseUrl = "https://h3-gateway.example.test"
		a := &TaskAdaptor{}
		a.Init(info)
		taskErr := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, taskErr)
		require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	})

	t.Run("rejects non-string scene_preset", func(t *testing.T) {
		c, info := requestContext(`{"prompt":"test","seconds":"5","resolution":"768p","scene_preset":123}`)
		info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BeefTVModel, ratio_setting.FalH3BeefTVModel
		info.ChannelBaseUrl = "https://h3-gateway.example.test"
		a := &TaskAdaptor{}
		a.Init(info)
		taskErr := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, taskErr)
		require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	})

	t.Run("rejects scene_preset on official minimax-h3", func(t *testing.T) {
		c, info := requestContext(`{"prompt":"test","seconds":"5","resolution":"768p","scene_preset":"combat"}`)
		info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BaseModel, ratio_setting.FalH3BaseModel
		info.ChannelBaseUrl = "https://queue.fal.run"
		a := &TaskAdaptor{}
		a.Init(info)
		taskErr := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, taskErr)
		require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	})

	t.Run("H3 Styles rejects non-default scene_preset and accepts implicit none", func(t *testing.T) {
		cReject, infoReject := requestContext(`{"prompt":"test","seconds":"5","resolution":"768p","scene_preset":"combat"}`)
		infoReject.OriginModelName, infoReject.UpstreamModelName = "minimax-h3-max-style-hand-drawn", "minimax-h3-max-style-hand-drawn"
		infoReject.ChannelBaseUrl = "https://queue.fal.run"
		aReject := &TaskAdaptor{}
		aReject.Init(infoReject)
		taskErr := aReject.ValidateRequestAndSetAction(cReject, infoReject)
		require.NotNil(t, taskErr)
		require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)

		cNone, infoNone := requestContext(`{"prompt":"test","seconds":"5","resolution":"768p","scene_preset":"none"}`)
		infoNone.OriginModelName, infoNone.UpstreamModelName = "minimax-h3-max-style-hand-drawn", "minimax-h3-max-style-hand-drawn"
		infoNone.ChannelBaseUrl = "https://queue.fal.run"
		aNone := &TaskAdaptor{}
		aNone.Init(infoNone)
		require.Nil(t, aNone.ValidateRequestAndSetAction(cNone, infoNone))
	})

	t.Run("managed media envelope hands off scene_preset to fal H3 plan", func(t *testing.T) {
		_, decodedRaw, path, err := service.DecodeMediaTaskRequest([]byte(`{"task_ref":"scene-handoff","media_type":"video","model":"minimax-h3-beeftv","operation":"text_to_video","input":{"prompt":"wuxia duel"},"options":{"seconds":5,"resolution":"768p","scene_preset":"weapon"}}`))
		require.NoError(t, err)
		require.Equal(t, "/v1/videos", path)

		c, info := requestContext(string(decodedRaw))
		info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BeefTVModel, ratio_setting.FalH3BeefTVModel
		info.ChannelBaseUrl = "https://h3-gateway.example.test"
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		body, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		raw, err := io.ReadAll(body)
		require.NoError(t, err)
		var sent map[string]any
		require.NoError(t, json.Unmarshal(raw, &sent))
		require.Equal(t, "weapon", sent["scene_preset"])
	})

	t.Run("forwards scene_preset_applied in OpenAIVideo metadata", func(t *testing.T) {
		service.InitHttpClient()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/minimax/h3/requests/req_scene_1/status" {
				io.WriteString(w, `{"request_id":"req_scene_1","status":"COMPLETED"}`)
				return
			}
			io.WriteString(w, `{"request_id":"req_scene_1","status":"COMPLETED","scene_preset_applied":"weapon","video":{"url":"https://h3-gateway.example.test/ok.mp4"}}`)
		}))
		defer srv.Close()

		a := &TaskAdaptor{}
		resp, err := a.FetchTaskWithContext(context.Background(), srv.URL, "k", map[string]any{
			"task_id":      "req_scene_1",
			"model":        ratio_setting.FalH3BeefTVModel,
			"origin_model": ratio_setting.FalH3BeefTVModel,
		}, "")
		require.NoError(t, err)
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err)

		rawOut, err := a.ConvertToOpenAIVideo(&model.Task{
			TaskID: "task_1",
			Status: model.TaskStatusSuccess,
			Data:   data,
			Properties: model.Properties{
				OriginModelName: ratio_setting.FalH3BeefTVModel,
			},
		})
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(rawOut, &out))
		meta, _ := out["metadata"].(map[string]any)
		require.Equal(t, "weapon", meta["scene_preset_applied"])
	})
}
