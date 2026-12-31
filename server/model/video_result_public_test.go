package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLegacyVideoResultNeverExposesServerCredential(t *testing.T) {
	for _, source := range []string{
		"https://provider.example/video?key=private%2Bserver-key",
		"https://provider.example/private%2bserver-key/video",
		"https://private%2Bserver-key@provider.example/video",
		"https://provider.example/video#private%2Bserver-key",
	} {
		for _, modern := range []bool{false, true} {
			task := &Task{TaskID: "same-original-task", Platform: constant.TaskPlatform("24"), Status: TaskStatusSuccess, PrivateData: TaskPrivateData{Key: "private+server-key"}}
			if modern {
				task.PrivateData.ResultURL = source
			} else {
				task.FailReason = source
			}
			require.True(t, strings.HasSuffix(task.GetResultURL(), "/v1/videos/same-original-task/content"))
			require.Empty(t, task.PublicFailReason())
			require.Equal(t, source, func() string {
				if modern {
					return task.PrivateData.ResultURL
				}
				return task.FailReason
			}(), "public projection retains original private evidence")
		}
	}
	task := &Task{Platform: constant.TaskPlatform("24"), FailReason: "provider request failed: private+server-key", PrivateData: TaskPrivateData{Key: "private+server-key"}}
	require.Empty(t, task.PublicFailReason())
	task.FailReason = "provider request failed"
	require.Equal(t, task.FailReason, task.PublicFailReason())
	task.FailReason = `{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: first/last frame content cannot be mixed with reference media content. Request id: 021789888353101c891133c7aa592195d19c3080f8a135d697bd9","type":"BadRequest"}}`
	require.Equal(t, "首尾帧模式不能与参考图、参考视频或参考音频同时混用，本次未扣费，请切换为纯首尾帧或纯多模态参考后重试（建议将客户端更新至最新版）", task.PublicFailReason())
	task.FailReason = `{"detail":"User \"guiruofei\" cannot access application 'fal-ai/minimax_h3'"}`
	require.Equal(t, "当前视频生成通道繁忙，本次未扣费，请稍后重试", task.PublicFailReason())
	task.FailReason = "The service encountered an unexpected internal error."
	require.Equal(t, "上游生成服务内部异常，本次未扣费，请稍后重试", task.PublicFailReason())
	task.FailReason = `{"detail":"InternalServiceError"}`
	require.Equal(t, "上游生成服务内部异常，本次未扣费，请稍后重试", task.PublicFailReason())

	byteplusRealPerson := &Task{
		Platform:   constant.TaskPlatform("54"),
		Status:     TaskStatusFailure,
		FailReason: `{"error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"The request failed because the input may contain a real person. Request id: 021796367830185f6ba3ba09f8d739ff3017972d8947b2eab4f3a","param":"content[2]","type":"BadRequest"}}`,
	}
	require.Equal(t, "参考素材疑似包含真人形象，该模型拒绝生成。请检查并更换参考素材后重新生成。", byteplusRealPerson.PublicFailReason())
	require.NotContains(t, byteplusRealPerson.PublicFailReason(), "021796367830")
	require.NotContains(t, byteplusRealPerson.PublicFailReason(), "{")

	historicalVodAudit := &Task{
		Platform:    constant.TaskPlatform("23"),
		Status:      TaskStatusFailure,
		FailReason:  "task failed with status: FAIL, message: audit block video_output: label=Porn",
		PrivateData: TaskPrivateData{FailureErrorCode: "ContentViolated"},
	}
	require.Equal(t, "生成视频未通过内容安全审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。", historicalVodAudit.PublicFailReason())

	historicalVodPolity := &Task{
		Platform:    constant.TaskPlatform("23"),
		Status:      TaskStatusFailure,
		FailReason:  "task failed with status: FAIL, message: audit block video: label=Polity",
		PrivateData: TaskPrivateData{FailureErrorCode: "ContentViolated"},
	}
	require.Equal(t, "生成视频未通过内容安全审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。", historicalVodPolity.PublicFailReason())

	historicalEmptyFail := &Task{
		Platform:   constant.TaskPlatform("23"),
		Status:     TaskStatusFailure,
		FailReason: "task failed with status: FAIL, message:",
	}
	require.Equal(t, "上游生成服务内部异常，本次未扣费，请稍后重试", historicalEmptyFail.PublicFailReason())

	historicalDraftRes := &Task{
		Platform:   constant.TaskPlatform("23"),
		Status:     TaskStatusFailure,
		FailReason: `AdditionalParameters.draft_task_id requires ExtraParameters.Resolution "1080P"`,
	}
	require.Equal(t, "基于样片精修（draft_task_id）仅支持 1080p 分辨率，本次未扣费，请调整分辨率后重试", historicalDraftRes.PublicFailReason())

	historicalTopaz := &Task{
		Platform:   constant.TaskPlatformFalUpscale,
		Status:     TaskStatusFailure,
		FailReason: "Topaz upscaling failed",
	}
	require.Equal(t, "上游服务内部异常，请稍后重试", historicalTopaz.PublicFailReason())

	// Bare url= failure rows never leave residual "url=" and output download failures stay distinct.
	for _, urlOnly := range []string{
		"https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Signature=secret",
		"url=https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Signature=secret",
	} {
		urlTask := &Task{Platform: constant.TaskPlatformSyncImage, Status: TaskStatusFailure, FailReason: urlOnly}
		require.Empty(t, urlTask.PublicFailReason(), urlOnly)
	}
	outFailTask := &Task{Platform: constant.TaskPlatform("24"), Status: TaskStatusFailure, FailReason: "failed to download media result: timeout"}
	require.Equal(t, "failed to download media result: timeout", outFailTask.PublicFailReason())

	for _, nonVideoPlatform := range []constant.TaskPlatform{
		constant.TaskPlatformFalUpscale,
		constant.TaskPlatformMPSUpscale,
		constant.TaskPlatformMPSSubtitleErase,
		constant.TaskPlatformOnlineImage,
	} {
		other := &Task{
			Platform:   nonVideoPlatform,
			FailReason: `{"detail":"User \"guiruofei\" cannot access application 'fal-ai/topaz/upscale/video'"}`,
		}
		require.Equal(t, "当前生成通道繁忙，本次未扣费，请稍后重试", other.PublicFailReason())
		other.FailReason = "当前视频生成通道繁忙，本次未扣费，请稍后重试"
		require.Equal(t, "当前生成通道繁忙，本次未扣费，请稍后重试", other.PublicFailReason())
		other.FailReason = `{"detail":"InternalServiceError (request id: 021794558290935)"}`
		require.Equal(t, "上游服务内部异常，请稍后重试", other.PublicFailReason())
	}

	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"invalid parameter with Request id: 02177618162364", "invalid parameter"},
		{"invalid parameter, RequestId: req-upstream-99", "invalid parameter"},
		{"invalid parameter [request_id: req-upstream-99]", "invalid parameter"},
		{"RequestId: req-upstream-99, invalid parameter", "invalid parameter"},
		{"RequestId: 0217 invalid parameter", "invalid parameter"},
		{"RequestId: 0217: invalid parameter", "invalid parameter"},
		{"RequestId: 0217/invalid parameter", "invalid parameter"},
		{"InvalidParameter: request_id: 0217, please retry", "InvalidParameter: please retry"},
		{"InvalidParameter: (RequestId: 0217), please retry", "InvalidParameter: please retry"},
		{"field error: request_id: must, RequestId: 02177618162364", "field error: request_id: must"},
		{"invalid parameter request_id: 0217 please retry", "invalid parameter please retry"},
		{"invalid parameter. Request id: 0217. Please retry", "invalid parameter. Please retry"},
		{"invalid parameter request_id: 0217, try again", "invalid parameter, try again"},
		{"Request id: 02177618162364", ""},
		{"request_id: must be 32 characters", "request_id: must be 32 characters"},
		{"field hint (request_id: must)", "field hint (request_id: must)"},
		{"图片生成失败 (upstream_task_id: 1250000000-AigcImageTask-abc) (upstream_request_id: req-vod-1)", "图片生成失败"},
	} {
		reqIDTask := &Task{Platform: constant.TaskPlatform("24"), FailReason: tc.raw}
		require.Equal(t, tc.want, reqIDTask.PublicFailReason(), tc.raw)
	}
}

func TestTaskQueryFiltersAlignWithUsageLogs(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := DB
	DB = db
	t.Cleanup(func() {
		DB = prevDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&User{}, &Task{}))

	u1 := &User{Id: 101, Username: "lucas_team", AffCode: "aff1"}
	u2 := &User{Id: 102, Username: "other_user", AffCode: "aff2"}
	require.NoError(t, db.Create(u1).Error)
	require.NoError(t, db.Create(u2).Error)

	t1 := &Task{
		TaskID:     "task_lucas_001",
		UserId:     101,
		Group:      "企业",
		ChannelId:  486,
		Status:     TaskStatusFailure,
		SubmitTime: 1000,
		Properties: Properties{OriginModelName: "seedance-2.5"},
		PrivateData: TaskPrivateData{
			WalletMarket:   WalletMarketEnterprise,
			UpstreamTaskID: "cgt-20261104-abc",
		},
	}
	t2 := &Task{
		TaskID:     "task_other_002",
		UserId:     102,
		Group:      "default",
		ChannelId:  426,
		Status:     TaskStatusSuccess,
		SubmitTime: 1000,
		Properties: Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: TaskPrivateData{
			WalletMarket:   WalletMarketDomestic,
			UpstreamTaskID: "cgt-20261104-xyz",
		},
	}
	require.NoError(t, db.Create(t1).Error)
	require.NoError(t, db.Create(t2).Error)

	require.Equal(t, int64(1), TaskCountAllTasks(SyncTaskQueryParams{Market: WalletMarketEnterprise}))
	require.Equal(t, int64(1), TaskCountAllTasks(SyncTaskQueryParams{Username: "lucas"}))
	require.Equal(t, int64(1), TaskCountAllTasks(SyncTaskQueryParams{ModelName: "seedance-2.5"}))
	require.Equal(t, int64(1), TaskCountAllTasks(SyncTaskQueryParams{Group: "企业"}))
	require.Equal(t, int64(1), TaskCountAllTasks(SyncTaskQueryParams{Status: string(TaskStatusFailure)}))
	require.Equal(t, int64(1), TaskCountAllTasks(SyncTaskQueryParams{TaskID: "cgt-20261104-abc"}))

	rows := TaskGetAllUserTask(101, 0, 10, SyncTaskQueryParams{
		SiteMarket: WalletMarketEnterprise,
		ModelName:  "seedance-2.5",
		Group:      "企业",
		Status:     string(TaskStatusFailure),
	})
	require.Len(t, rows, 1)
	require.Equal(t, "task_lucas_001", rows[0].TaskID)
}
