package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestApplyVideoSubmitPlanRestoresGeminiMappedModelURL(t *testing.T) {
	plan := &model.VideoSubmitPlan{
		ModelName: "gemini-origin", UpstreamModelName: "veo-3.1-generate-preview", IsModelMapped: true,
	}
	info := &relaycommon.RelayInfo{
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelBaseUrl: "https://generativelanguage.googleapis.com"},
	}
	applyVideoSubmitPlanToRelayInfo(info, plan, &model.Task{TaskID: "task_gemini"})
	require.Equal(t, "veo-3.1-generate-preview", info.UpstreamModelName)
	require.True(t, info.IsModelMapped)
	adaptor := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeGemini)))
	require.NotNil(t, adaptor)
	adaptor.Init(info)
	url, err := adaptor.BuildRequestURL(info)
	require.NoError(t, err)
	require.Contains(t, url, "veo-3.1-generate-preview")
	require.Contains(t, url, "predictLongRunning")
	require.NotContains(t, url, "gemini-origin")
}

func TestApplyVideoSubmitPlanRestoresVertexMappedModelURL(t *testing.T) {
	plan := &model.VideoSubmitPlan{
		ModelName: "vertex-origin", UpstreamModelName: "veo-3.0-generate-001", IsModelMapped: true,
	}
	info := &relaycommon.RelayInfo{
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelBaseUrl: "https://aiplatform.googleapis.com", ApiVersion: "global"},
	}
	applyVideoSubmitPlanToRelayInfo(info, plan, &model.Task{TaskID: "task_vertex"})
	info.ApiKey = `{"project_id":"beef-test"}`
	adaptor := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeVertexAi)))
	require.NotNil(t, adaptor)
	adaptor.Init(info)
	url, err := adaptor.BuildRequestURL(info)
	require.NoError(t, err)
	require.Contains(t, url, "veo-3.0-generate-001")
	require.Contains(t, url, "beef-test")
	require.NotContains(t, url, "vertex-origin")
}

func TestApplyVideoSubmitPlanRestoresSoraRemixOriginTaskURL(t *testing.T) {
	plan := &model.VideoSubmitPlan{
		ModelName: "sora-2", OriginTaskID: "task_origin_clip",
		RequestPath: "/v1/videos/task_origin_clip/remix", RequestMethod: http.MethodPost,
	}
	info := &relaycommon.RelayInfo{
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelBaseUrl: "https://api.openai.com"},
	}
	applyVideoSubmitPlanToRelayInfo(info, plan, &model.Task{TaskID: "task_remix", Action: constant.TaskActionRemix})
	require.Equal(t, "task_origin_clip", info.OriginTaskID)
	require.Equal(t, constant.TaskActionRemix, info.Action)
	adaptor := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSora)))
	require.NotNil(t, adaptor)
	adaptor.Init(info)
	url, err := adaptor.BuildRequestURL(info)
	require.NoError(t, err)
	require.Equal(t, "https://api.openai.com/v1/videos/task_origin_clip/remix", url)
}

func TestVideoSubmitRequestPathRestoresGrokEditsRoute(t *testing.T) {
	method, path := videoSubmitRequestPath(&model.VideoSubmitPlan{
		RequestMethod: http.MethodPost, RequestPath: "/v1/videos/edits",
	})
	require.Equal(t, http.MethodPost, method)
	require.Equal(t, "/v1/videos/edits", path)
}

func TestResolveVideoSubmitCredentialPrefersTaskKey(t *testing.T) {
	channel := &model.Channel{Key: "key-a\nkey-b", ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
	task := &model.Task{PrivateData: model.TaskPrivateData{Key: "pinned-from-reservation"}}
	plan := &model.VideoSubmitPlan{ChannelKeyIndex: 1}
	key, index, ok := resolveVideoSubmitCredential(channel, task, plan)
	require.True(t, ok)
	require.Equal(t, "pinned-from-reservation", key)
	require.Equal(t, 1, index)
}

func TestResolveVideoSubmitCredentialUsesFrozenMultiKeyIndex(t *testing.T) {
	channel := &model.Channel{Key: "key-a\nkey-b", ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
	key, index, ok := resolveVideoSubmitCredential(channel, &model.Task{}, &model.VideoSubmitPlan{ChannelKeyIndex: 1})
	require.True(t, ok)
	require.Equal(t, "key-b", key)
	require.Equal(t, 1, index)
	_, _, ok = resolveVideoSubmitCredential(channel, &model.Task{}, &model.VideoSubmitPlan{ChannelKeyIndex: 9})
	require.False(t, ok)
}

func TestRemixChannelSwitchPreservesActualCredentialIndex(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	previousCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })
	channel := model.Channel{Id: 343, Type: constant.ChannelTypeSora, Key: "key-a\nkey-b", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeyStatusList: map[int]int{0: 2, 1: 1}}}
	require.NoError(t, db.Create(&channel).Error)
	origin := model.Task{
		TaskID:      "remix-origin-index",
		UserId:      1,
		ChannelId:   343,
		Properties:  model.Properties{OriginModelName: "sora-2"},
		PrivateData: model.TaskPrivateData{CredentialFingerprint: model.ChannelCredentialFingerprint("key-b")},
	}
	require.NoError(t, db.Create(&origin).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "https://api.example.com/v1/videos/remix-origin-index/remix", nil)
	c.Params = gin.Params{{Key: "video_id", Value: origin.TaskID}}
	common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, 0)
	info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 100}, UserId: 1}
	require.Nil(t, ResolveOriginTask(c, info))
	index := common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
	require.Equal(t, 1, index)
	require.Equal(t, "key-b", info.ApiKey)
	key, _, ok := resolveVideoSubmitCredential(&channel, &model.Task{}, &model.VideoSubmitPlan{ChannelKeyIndex: index})
	require.True(t, ok)
	require.Equal(t, "key-b", key)
}

func TestResolveOriginTaskDraftToFinalWithNilChannelMeta(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	previousCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })

	otherBaseURL := "https://other-provider.example.invalid"
	originBaseURL := "https://origin-provider.example.invalid"
	vodBaseURL := "https://vod.tencentcloudapi.com"
	soraBaseURL := "https://api.openai.com"
	otherChannel := model.Channel{
		Id:      344,
		Type:    constant.ChannelTypeDoubaoVideo,
		BaseURL: &otherBaseURL,
		Key:     "other-key",
		Status:  common.ChannelStatusEnabled,
	}
	originChannel := model.Channel{
		Id:      345,
		Type:    constant.ChannelTypeDoubaoVideo,
		BaseURL: &originBaseURL,
		Key:     "key-acct-a\nkey-acct-b\nkey-acct-disabled",
		Status:  common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
			MultiKeyStatusList: map[int]int{
				0: common.ChannelStatusEnabled,
				1: common.ChannelStatusEnabled,
				2: common.ChannelStatusManuallyDisabled,
			},
		},
	}
	// VOD channel keys reordered after task creation: key-acct-b moved from slot 1 to slot 0.
	vodChannel := model.Channel{
		Id:      346,
		Type:    constant.ChannelTypeTencent,
		BaseURL: &vodBaseURL,
		Key:     "vod|1|acct-b|sec-b\nvod|1|acct-a|sec-a",
		Status:  common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
			MultiKeyStatusList: map[int]int{
				0: common.ChannelStatusEnabled,
				1: common.ChannelStatusEnabled,
			},
		},
	}
	soraChannel := model.Channel{
		Id:      347,
		Type:    constant.ChannelTypeSora,
		BaseURL: &soraBaseURL,
		Key:     "sora-acct-a\nsora-acct-b",
		Status:  common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
			MultiKeyStatusList: map[int]int{
				0: common.ChannelStatusEnabled,
				1: common.ChannelStatusEnabled,
			},
		},
	}
	singleEnabledMultiKeyChannel := model.Channel{
		Id:      348,
		Type:    constant.ChannelTypeSora,
		BaseURL: &soraBaseURL,
		Key:     "legacy-disabled\nlegacy-enabled",
		Status:  common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
			MultiKeyStatusList: map[int]int{
				0: common.ChannelStatusManuallyDisabled,
				1: common.ChannelStatusEnabled,
			},
		},
	}
	require.NoError(t, db.Create(&otherChannel).Error)
	require.NoError(t, db.Create(&originChannel).Error)
	require.NoError(t, db.Create(&vodChannel).Error)
	require.NoError(t, db.Create(&soraChannel).Error)
	require.NoError(t, db.Create(&singleEnabledMultiKeyChannel).Error)

	originTask := model.Task{
		TaskID:    "task_draft_origin_1",
		UserId:    7,
		ChannelId: originChannel.Id,
		Status:    model.TaskStatusSuccess,
		Properties: model.Properties{
			OriginModelName: "seedance-2.5",
		},
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "cgt-upstream-draft-1",
			Key:            "key-acct-b",
		},
	}
	disabledKeyTask := model.Task{
		TaskID:    "task_draft_origin_disabled_key",
		UserId:    7,
		ChannelId: originChannel.Id,
		Status:    model.TaskStatusSuccess,
		Properties: model.Properties{
			OriginModelName: "seedance-2.5",
		},
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "cgt-upstream-draft-disabled",
			Key:            "key-acct-disabled",
		},
	}
	legacyAmbiguousTask := model.Task{
		TaskID:    "task_draft_origin_legacy_no_key",
		UserId:    7,
		ChannelId: originChannel.Id,
		Status:    model.TaskStatusSuccess,
		Properties: model.Properties{
			OriginModelName: "seedance-2.5",
		},
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "cgt-upstream-draft-legacy",
		},
	}
	legacySingleEnabledTask := model.Task{
		TaskID:    "task_remix_origin_legacy_single_enabled",
		UserId:    7,
		ChannelId: singleEnabledMultiKeyChannel.Id,
		Status:    model.TaskStatusSuccess,
		Properties: model.Properties{
			OriginModelName: "sora-2",
		},
	}

	// Real VOD (Type 23) and official Sora (Type 55) origin rows produced by model.InitTask:
	// neither stores plaintext PrivateData.Key, only PrivateData.CredentialFingerprint.
	vodOriginTask := model.InitTask(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTencent)), &relaycommon.RelayInfo{
		UserId:          7,
		OriginModelName: "seedance-2.5",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:   vodChannel.Id,
			ChannelType: constant.ChannelTypeTencent,
			ApiKey:      "vod|1|acct-b|sec-b",
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_vod_draft_1"},
	})
	vodOriginTask.Status = model.TaskStatusSuccess
	vodOriginTask.PrivateData.UpstreamTaskID = "vod-upstream-draft-1"
	require.Empty(t, vodOriginTask.PrivateData.Key, "VOD task should not store plaintext key")
	require.NotEmpty(t, vodOriginTask.PrivateData.CredentialFingerprint)

	soraOriginTask := model.InitTask(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSora)), &relaycommon.RelayInfo{
		UserId:          7,
		OriginModelName: "sora-2",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:   soraChannel.Id,
			ChannelType: constant.ChannelTypeSora,
			ApiKey:      "sora-acct-b",
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_sora_remix_1"},
	})
	soraOriginTask.Status = model.TaskStatusSuccess
	require.Empty(t, soraOriginTask.PrivateData.Key, "official Sora task should not store plaintext key")
	require.NotEmpty(t, soraOriginTask.PrivateData.CredentialFingerprint)

	require.NoError(t, db.Create(&originTask).Error)
	require.NoError(t, db.Create(&disabledKeyTask).Error)
	require.NoError(t, db.Create(&legacyAmbiguousTask).Error)
	require.NoError(t, db.Create(&legacySingleEnabledTask).Error)
	require.NoError(t, db.Create(vodOriginTask).Error)
	require.NoError(t, db.Create(soraOriginTask).Error)

	for _, tc := range []struct {
		name            string
		mode            string
		taskID          string
		preselected     *model.Channel
		preselectedKey  string
		preselectedIdx  int
		wantChannelID   int
		wantBaseURL     string
		wantAPIKey      string
		wantKeyIdx      int
		wantErrCode     string
		wantUpstreamRef string
	}{
		{
			name:            "draft_to_final switches from different channel and pins original multi-key credential",
			mode:            "draft_to_final",
			taskID:          originTask.TaskID,
			preselected:     &otherChannel,
			wantChannelID:   originChannel.Id,
			wantBaseURL:     originBaseURL,
			wantAPIKey:      "key-acct-b",
			wantKeyIdx:      1,
			wantUpstreamRef: "cgt-upstream-draft-1",
		},
		{
			name:            "draft_to_final on same channel still pins original multi-key credential instead of slot 0",
			mode:            "draft_to_final",
			taskID:          originTask.TaskID,
			preselected:     &originChannel,
			preselectedKey:  "key-acct-a",
			preselectedIdx:  0,
			wantChannelID:   originChannel.Id,
			wantBaseURL:     originBaseURL,
			wantAPIKey:      "key-acct-b",
			wantKeyIdx:      1,
			wantUpstreamRef: "cgt-upstream-draft-1",
		},
		{
			name:            "VOD type 23 draft_to_final pins credential via InitTask fingerprint across key reordering",
			mode:            "draft_to_final",
			taskID:          vodOriginTask.TaskID,
			preselected:     &otherChannel,
			wantChannelID:   vodChannel.Id,
			wantBaseURL:     vodBaseURL,
			wantAPIKey:      "vod|1|acct-b|sec-b",
			wantKeyIdx:      0,
			wantUpstreamRef: "vod-upstream-draft-1",
		},
		{
			name:          "official Sora type 55 remix pins credential via InitTask fingerprint with nil ChannelMeta",
			mode:          "remix",
			taskID:        soraOriginTask.TaskID,
			preselected:   &otherChannel,
			wantChannelID: soraChannel.Id,
			wantBaseURL:   soraBaseURL,
			wantAPIKey:    "sora-acct-b",
			wantKeyIdx:    1,
		},
		{
			name:        "draft_to_final fails closed when original multi-key credential is disabled",
			mode:        "draft_to_final",
			taskID:      disabledKeyTask.TaskID,
			preselected: &otherChannel,
			wantErrCode: "channel_no_available_key",
		},
		{
			name:        "draft_to_final fails closed on ambiguous legacy multi-key task without saved credential identity",
			mode:        "draft_to_final",
			taskID:      legacyAmbiguousTask.TaskID,
			preselected: &otherChannel,
			wantErrCode: "channel_no_available_key",
		},
		{
			name:        "remix fails closed on legacy multi-key task without saved credential even when only one key is enabled",
			mode:        "remix",
			taskID:      legacySingleEnabledTask.TaskID,
			preselected: &otherChannel,
			wantErrCode: "channel_no_available_key",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			if tc.mode == "remix" {
				c.Request = httptest.NewRequest(http.MethodPost, "https://api.example.com/v1/videos/"+tc.taskID+"/remix", nil)
				c.Params = gin.Params{{Key: "video_id", Value: tc.taskID}}
			} else {
				body := `{"model":"seedance-2.5","resolution":"720p","operation":"draft_to_final","draft_task_id":"` + tc.taskID + `"}`
				c.Request = httptest.NewRequest(http.MethodPost, "https://api.example.com/v1/videos", strings.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
			}
			common.SetContextKey(c, constant.ContextKeyUserId, 7)
			if tc.preselectedKey != "" {
				require.Nil(t, middleware.SetupContextForPinnedChannelCredential(c, tc.preselected, "seedance-2.5", tc.preselectedKey, tc.preselectedIdx))
			} else {
				require.Nil(t, middleware.SetupContextForSelectedChannel(c, tc.preselected, "seedance-2.5"))
			}

			// Production controller.RelayTask calls GenRelayInfo(c, RelayFormatTask, nil, nil).
			info, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
			require.NoError(t, err)

			taskErr := ResolveOriginTask(c, info)
			if tc.wantErrCode != "" {
				require.NotNil(t, taskErr)
				require.Equal(t, tc.wantErrCode, taskErr.Code)
				return
			}
			require.Nil(t, taskErr)
			require.NotNil(t, info.ChannelMeta)
			require.Equal(t, tc.wantChannelID, info.ChannelId)
			require.Equal(t, tc.wantBaseURL, info.ChannelBaseUrl)
			require.Equal(t, tc.wantAPIKey, info.ApiKey)
			require.Equal(t, tc.wantKeyIdx, info.ChannelMultiKeyIndex)
			require.Equal(t, model.ChannelCredentialFingerprint(tc.wantAPIKey), info.PinnedChannelKeyFingerprint)
			require.Equal(t, tc.wantChannelID, info.LockedChannel.(*model.Channel).Id)
			if tc.wantUpstreamRef != "" {
				require.Equal(t, tc.wantUpstreamRef, c.GetString("resolved_draft_task_id"))
			}
		})
	}
}

func TestVideoSubmitCredentialIdentitySurvivesKeyReordering(t *testing.T) {
	plan := &model.VideoSubmitPlan{ChannelKeyIndex: 1, CredentialFingerprint: videoSubmitCredentialFingerprint("key-b")}
	channel := &model.Channel{Key: "key-b\nkey-a", ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
	key, index, ok := resolveVideoSubmitCredential(channel, &model.Task{}, plan)
	require.True(t, ok)
	require.Equal(t, "key-b", key)
	require.Equal(t, 0, index)
	channel.Key = "key-c\nkey-a"
	channel.Keys = nil
	_, _, ok = resolveVideoSubmitCredential(channel, &model.Task{}, plan)
	require.False(t, ok, "removal must fail closed, never switch upstream account")
}

func TestLaoliDeferredDispatchRestoresProtocolAndBillingSnapshot(t *testing.T) {
	details := map[string]any{"billing_mode": "video_seconds", "output_seconds": 4, "output_price_cny": .99}
	task := &model.Task{TaskID: "task_laoli", Properties: model.Properties{VideoProvider: "laoli"}, PrivateData: model.TaskPrivateData{VideoProviderBaseURL: "https://original.test", BillingContext: &model.TaskBillingContext{VideoSecondBilling: details, PricebookID: "laoli_video_channel"}}}
	plan := &model.VideoSubmitPlan{ModelName: "seedance-2.0", UpstreamModelName: "sd-native-full-2.0", ContentType: "application/json"}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeSora, ChannelBaseUrl: "https://changed.test"}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	applyVideoSubmitPlanToRelayInfo(info, plan, task)
	require.Equal(t, "https://original.test", info.ChannelBaseUrl)
	adaptor := GetTaskAdaptor(constant.TaskPlatform("55"))
	adaptor.Init(info)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
	req := httptest.NewRequest("POST", "https://original.test/v1/videos", nil)
	require.NoError(t, adaptor.BuildRequestHeader(c, req, info))
	require.Equal(t, "beefapi-task_laoli", req.Header.Get("Idempotency-Key"))
	relayCtx, cancel := newVideoSubmitRelayContext(c.Request.Context(), plan, &model.VideoSubmission{}, nil, task, "", 0, false)
	defer cancel()
	got, ok := relayCtx.Get("video_second_billing")
	require.True(t, ok)
	require.Equal(t, details, got)
}

// A rebuilt dispatch context has no request Host, so the site locale that picks
// the caller's copy must survive into the async send — and it must outrank the
// user's own profile language, exactly as the Host does for a live request.
// Otherwise an enterprise customer whose profile says English reads English
// failure copy and that text is stored as the task's failure reason.
func TestVideoSubmitDispatchContextKeepsSiteLanguage(t *testing.T) {
	// Same wiring as main: the loader is model.GetUserLanguage, which returns the
	// profile language. An English profile is what the review reported.
	i18n.SetUserLangLoader(func(int) string { return "en" })
	t.Cleanup(func() { i18n.SetUserLangLoader(nil) })

	// Guard: the middleware key alone is not enough — it ranks below the profile,
	// which is exactly the gap the review reported. Only the pin outranks it.
	bare, _ := gin.CreateTestContext(httptest.NewRecorder())
	bare.Set("id", 1)
	common.SetContextKey(bare, constant.ContextKeyLanguage, "zh-CN")
	require.Equal(t, "en", i18n.GetLangFromContext(bare), "middleware key alone loses to the profile language")
	i18n.PinLang(bare, "zh-CN")
	require.Equal(t, "zh-CN", i18n.GetLangFromContext(bare), "the pin outranks the profile language")

	for market, want := range map[string]string{
		model.WalletMarketEnterprise: "zh-CN",
		model.WalletMarketDomestic:   "zh-CN",
		model.WalletMarketGlobal:     "en",
	} {
		task := &model.Task{TaskID: "task_lang", UserId: 1, Platform: constant.TaskPlatform("23")}
		plan := &model.VideoSubmitPlan{ModelName: "minimax-h3", Market: market, RequestID: "req_lang", RequestPath: "/v1/videos", UserID: 1}
		relayCtx, cancel := newVideoSubmitRelayContext(context.Background(), plan, &model.VideoSubmission{}, nil, task, "", 0, false)
		require.Equal(t, want, i18n.GetLangFromContext(relayCtx), market)
		// This copy is what relay_submit_dispatch passes to
		// service.FinishFailedVideoSubmit, which stores it as task.FailReason.
		copy := i18n.T(relayCtx, i18n.MsgRelayVideoCreateRejected, map[string]any{"Code": "InvalidParameterValue"})
		require.Contains(t, copy, map[string]string{"zh-CN": "未扣费", "en": "nothing was charged"}[want], market)
		cancel()
	}
}
