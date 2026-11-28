package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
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
