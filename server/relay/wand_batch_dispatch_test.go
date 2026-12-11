package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestWandBatchKeepsEachFrozenMappingAndMaterialOwner(t *testing.T) {
	setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	batch, _, tasks := acceptedVideoBatch(t, upstream, 2, 100)
	var owners, groups []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch r.Header.Get("X-TC-Action") {
		case "CreateAigcMaterial":
			groups = append(groups, body["GroupId"].(string))
			io.WriteString(w, `{"Response":{"TaskId":"material-original"}}`)
		case "DescribeTaskDetail":
			io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"material-original","Status":"FINISH","Output":{"AssetId":"asset-ready"}}}}`)
		case "CreateAigcVideoTask":
			owner := body["SessionId"].(string)
			owners = append(owners, owner)
			require.NotContains(t, body, "callback_url")
			require.Equal(t, "asset://asset-ready", body["FileInfos"].([]any)[0].(map[string]any)["Url"])
			data, _ := common.Marshal(map[string]any{"Response": map[string]string{"TaskId": "provider-" + owner}})
			w.Write(data)
		default:
			t.Errorf("unexpected action %s", r.Header.Get("X-TC-Action"))
		}
	}))
	defer server.Close()
	key := "vod|123|synthetic-id|synthetic-secret"
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 343).Updates(map[string]any{"type": 23, "base_url": server.URL, "key": key, "models": "seedance-2.0"}).Error)
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Where("id = ?", batch.SubmissionID).Update("market", "enterprise").Error)
	batch.ModelName, batch.Platform = "seedance-2.0", "23"
	batch.Market = "enterprise"
	batch.Payload = []byte(`{"SubAppId":123,"ModelName":"wand-vega-video","ModelVersion":"1.0-pro","SessionId":"task-primary","FileInfos":[{"Type":"Url","Category":"Image","Usage":"FirstFrame","Url":"https://example.com/portrait.jpg"}]}`)
	require.NoError(t, model.DB.Save(batch).Error)
	for i := range tasks {
		task := &tasks[i]
		task.Platform = "23"
		task.Properties.OriginModelName, task.Properties.UpstreamModelName = "seedance-2.0", rc.WandVideoMapping("seedance-2.0")
		task.PrivateData.Key, task.PrivateData.WalletMarket = key, "enterprise"
		require.NoError(t, model.DB.Save(task).Error)
	}
	DispatchVideoBatch(context.Background(), batch.ID)
	require.ElementsMatch(t, []string{tasks[0].TaskID, tasks[1].TaskID}, owners)
	require.Len(t, groups, 2)
	require.NotEqual(t, groups[0], groups[1])
	DispatchVideoBatch(context.Background(), batch.ID)
	require.Len(t, owners, 2, "recovery must not replay paid creates")
}

func TestVODMagi2BatchRefreshesSessionIdPerItemWithoutMaterialUpload(t *testing.T) {
	setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	batch, _, tasks := acceptedVideoBatch(t, upstream, 2, 100)
	var sessionIDs []string
	var materialCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch r.Header.Get("X-TC-Action") {
		case "CreateAigcMaterial":
			materialCalls++
			t.Errorf("VOD MAGI-2 batch must not call CreateAigcMaterial")
		case "CreateAigcVideoTask":
			sid := body["SessionId"].(string)
			sessionIDs = append(sessionIDs, sid)
			require.Equal(t, "MAGI", body["ModelName"])
			require.Equal(t, "2.0", body["ModelVersion"])
			require.NotContains(t, body, "callback_url")
			data, _ := common.Marshal(map[string]any{"Response": map[string]string{"TaskId": "1234567890-AigcVideoTask-" + sid}})
			_, _ = w.Write(data)
		default:
			t.Errorf("unexpected action %s", r.Header.Get("X-TC-Action"))
		}
	}))
	defer server.Close()

	key := "vod|1234567890|synthetic-id|synthetic-secret"
	mapping := `{"magi-2":"vod/MAGI/2.0"}`
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 343).Updates(map[string]any{
		"type":          23,
		"base_url":      server.URL,
		"key":           key,
		"models":        "magi-2",
		"model_mapping": mapping,
	}).Error)
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Where("id = ?", batch.SubmissionID).Update("market", "enterprise").Error)
	batch.ModelName, batch.Platform = "magi-2", "23"
	batch.Market = "enterprise"
	batch.Payload = []byte(`{"SubAppId":1234567890,"ModelName":"MAGI","ModelVersion":"2.0","Prompt":"sunlit coffee","SessionId":"task-primary","callback_url":"https://internal.example/cb","OutputConfig":{"StorageMode":"Temporary","Duration":4,"Resolution":"1080P","AspectRatio":"16:9","AudioGeneration":"Enabled"}}`)
	require.NoError(t, model.DB.Save(batch).Error)
	for i := range tasks {
		task := &tasks[i]
		task.Platform = "23"
		task.Properties.OriginModelName, task.Properties.UpstreamModelName = "magi-2", common.VODMagi2UpstreamModel
		task.PrivateData.Key, task.PrivateData.WalletMarket = key, "enterprise"
		require.NoError(t, model.DB.Save(task).Error)
	}
	DispatchVideoBatch(context.Background(), batch.ID)
	require.ElementsMatch(t, []string{tasks[0].TaskID, tasks[1].TaskID}, sessionIDs)
	require.Equal(t, 0, materialCalls)
	DispatchVideoBatch(context.Background(), batch.ID)
	require.Len(t, sessionIDs, 2, "recovery must not replay paid creates")
}

func TestVODMagi2AsyncConcurrencyFailurePollingRefundsFullQuotaOnce(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}))
	prevAdaptorFn := service.GetTaskAdaptorFunc
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		return GetTaskAdaptor(platform)
	}
	t.Cleanup(func() { service.GetTaskAdaptorFunc = prevAdaptorFn })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
		_, _ = io.WriteString(w, `{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1234567890-AigcVideoTask-limit",
					"Status": "FINISH",
					"ErrCode": 70000,
					"ErrCodeExt": "RequestLimitExceeded",
					"Message": "GenerateVideo task reached the maximum concurrency.",
					"Progress": 100,
					"Input": {"ModelName": "MAGI", "ModelVersion": "2.0"}
				}
			}
		}`)
	}))
	defer server.Close()

	key := "vod|1234567890|synthetic-id|synthetic-secret"
	mapping := `{"magi-2":"vod/MAGI/2.0"}`
	ch := &model.Channel{
		Id:           542,
		Type:         23,
		Name:         "synthetic-vod-magi2",
		Status:       common.ChannelStatusEnabled,
		Key:          key,
		BaseURL:      &server.URL,
		Models:       "magi-2",
		ModelMapping: &mapping,
	}
	require.NoError(t, db.Create(ch).Error)
	require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 2).Updates(map[string]any{
		"site_scope":   model.WalletMarketEnterprise,
		"remain_quota": 9000000,
		"used_quota":   1000000,
	}).Error)
	wallet := &model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: 9000000}
	require.NoError(t, db.Create(wallet).Error)

	task := &model.Task{
		TaskID:    "task_vod_magi_async_limit",
		Platform:  "23",
		UserId:    1,
		ChannelId: ch.Id,
		Quota:     1000000,
		Status:    model.TaskStatusInProgress,
		Progress:  "0%",
		Properties: model.Properties{
			OriginModelName:   "magi-2",
			UpstreamModelName: common.VODMagi2UpstreamModel,
		},
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID:    "1234567890-AigcVideoTask-limit",
			Key:               key,
			TokenId:           2,
			WalletMarket:      model.WalletMarketEnterprise,
			BillingSource:     service.BillingSourceWallet,
			WalletPreConsumed: 1000000,
		},
	}
	require.NoError(t, db.Create(task).Error)

	require.NoError(t, service.UpdateVideoTasks(context.Background(), task.Platform,
		map[int][]string{ch.Id: {"1234567890-AigcVideoTask-limit"}},
		map[string]*model.Task{"1234567890-AigcVideoTask-limit": task}))

	var persisted model.Task
	require.NoError(t, db.First(&persisted, task.ID).Error)
	require.EqualValues(t, model.TaskStatusFailure, persisted.Status)
	require.Equal(t, model.TaskBillingRefunded, persisted.PrivateData.BillingState)
	require.Zero(t, persisted.Quota)
	require.NoError(t, db.First(wallet, wallet.Id).Error)
	require.Equal(t, 10000000, wallet.Quota)

	// Re-polling settled failure must not double-refund.
	require.NoError(t, service.UpdateVideoTasks(context.Background(), persisted.Platform,
		map[int][]string{ch.Id: {"1234567890-AigcVideoTask-limit"}},
		map[string]*model.Task{"1234567890-AigcVideoTask-limit": &persisted}))
	require.NoError(t, db.First(wallet, wallet.Id).Error)
	require.Equal(t, 10000000, wallet.Quota)
}
