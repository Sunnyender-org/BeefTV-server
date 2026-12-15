package vod

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

const materialWire = `{"SubAppId":123,"ModelName":"wand-vega-video","ModelVersion":"1.0-pro","SessionId":"task_public","FileInfos":[{"Type":"Url","Category":"Image","Usage":"FirstFrame","Url":"https://example.com/face.jpg"},{"Type":"Url","Category":"Image","Usage":"LastFrame","Url":"https://example.com/face.jpg"},{"Type":"Url","Category":"Audio","Usage":"Reference","Url":"https://example.com/audio.wav"}]}`

func TestMaterialsFrozenBodyRegistersOncePreservesRolesAndSubmitsOnce(t *testing.T) {
	service.InitHttpClient()
	var actions []string
	materialQueries := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.Header.Get("X-TC-Action")
		actions = append(actions, action)
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		require.EqualValues(t, 123, body["SubAppId"])
		require.Contains(t, r.Header.Get("Authorization"), "synthetic-id")
		switch action {
		case "CreateAigcMaterial":
			require.Equal(t, materialGroup("task_public"), body["GroupId"])
			require.Equal(t, "False", body["IsRealPerson"])
			require.Equal(t, "https://example.com/face.jpg", body["FileInfo"].(map[string]any)["Url"])
			_, _ = io.WriteString(w, `{"Response":{"TaskId":"material-original"}}`)
		case "DescribeTaskDetail":
			require.Equal(t, "material-original", body["TaskId"])
			materialQueries++
			if materialQueries == 1 {
				_, _ = io.WriteString(w, `{"Response":{"Status":"WAITING","CreateAigcMaterialTask":null}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"material-original","Status":"FINISH","Output":{"AssetId":"asset-test"}}}}`)
		case "CreateAigcVideoTask":
			files := body["FileInfos"].([]any)
			for i, role := range []string{"FirstFrame", "LastFrame"} {
				file := files[i].(map[string]any)
				require.Equal(t, "asset://asset-test", file["Url"])
				require.Equal(t, role, file["Usage"])
			}
			require.Equal(t, "https://example.com/audio.wav", files[2].(map[string]any)["Url"])
			require.Equal(t, "task_public", body["SessionId"])
			_, _ = io.WriteString(w, `{"Response":{"TaskId":"video-original"}}`)
		default:
			t.Errorf("unexpected action %s", action)
		}
	}))
	defer server.Close()
	c, info, a := vegaContext(t, "seedance-2.0", `"duration":4`)
	info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
	a.baseURL, info.ChannelBaseUrl = server.URL, server.URL
	// Deferred dispatch only has its frozen body, not the request-time plan.
	require.Nil(t, a.vega)
	resp, err := a.DoRequest(c, info, strings.NewReader(materialWire))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, []string{"CreateAigcMaterial", "DescribeTaskDetail", "DescribeTaskDetail", "CreateAigcVideoTask"}, actions)
	require.NotEqual(t, materialGroup("task_public"), materialGroup("task_other"))
}

func TestMaterialsRetriesTerminalFailureOnceBeforePaidCreate(t *testing.T) {
	service.InitHttpClient()
	var actions, sessions []string
	creates := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.Header.Get("X-TC-Action")
		actions = append(actions, action)
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch action {
		case "CreateAigcMaterial":
			creates++
			sessions = append(sessions, body["SessionId"].(string))
			require.Equal(t, materialGroup("task_public"), body["GroupId"])
			if creates == 1 {
				_, _ = io.WriteString(w, `{"Response":{"TaskId":"material-attempt-1"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Response":{"TaskId":"material-attempt-2"}}`)
		case "DescribeTaskDetail":
			if body["TaskId"] == "material-attempt-1" {
				_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"material-attempt-1","Status":"FINISH","ErrCode":70000,"ErrCodeExt":"InvalidParameterValue"}}}`)
				return
			}
			require.Equal(t, "material-attempt-2", body["TaskId"])
			_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"material-attempt-2","Status":"FINISH","Output":{"AssetId":"asset-retried"}}}}`)
		case "CreateAigcVideoTask":
			files := body["FileInfos"].([]any)
			require.Equal(t, "asset://asset-retried", files[0].(map[string]any)["Url"])
			require.Equal(t, "asset://asset-retried", files[1].(map[string]any)["Url"])
			_, _ = io.WriteString(w, `{"Response":{"TaskId":"video-original"}}`)
		default:
			t.Errorf("unexpected action %s", action)
		}
	}))
	defer server.Close()
	c, info, a := vegaContext(t, "seedance-2.0", `"duration":4`)
	info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
	a.baseURL, info.ChannelBaseUrl = server.URL, server.URL
	resp, err := a.DoRequest(c, info, strings.NewReader(materialWire))
	require.NoError(t, err)
	defer resp.Body.Close()
	group := materialGroup("task_public")
	require.Equal(t, []string{group + "-0", group + "-0-1"}, sessions)
	require.Equal(t, []string{"CreateAigcMaterial", "DescribeTaskDetail", "CreateAigcMaterial", "DescribeTaskDetail", "CreateAigcVideoTask"}, actions)
}

func TestMaterialsCreateErrorDoesNotRetryOrSendPaidCreate(t *testing.T) {
	service.InitHttpClient()
	var actions []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.Header.Get("X-TC-Action")
		actions = append(actions, action)
		switch action {
		case "CreateAigcMaterial":
			w.WriteHeader(http.StatusBadGateway)
		case "DeleteAigcMaterial":
			_, _ = io.WriteString(w, `{"Response":{}}`)
		default:
			t.Errorf("unexpected action %s", action)
		}
	}))
	defer server.Close()
	c, info, a := vegaContext(t, "seedance-2.0", `"duration":4`)
	info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
	a.baseURL = server.URL
	resp, err := a.DoRequest(c, info, strings.NewReader(materialWire))
	require.Nil(t, resp)
	var preSend *service.VideoSubmitPreSendError
	require.ErrorAs(t, err, &preSend)
	require.Equal(t, []string{"CreateAigcMaterial", "DeleteAigcMaterial"}, actions)
}

func TestMaterialsFailureNeverSendsPaidCreate(t *testing.T) {
	service.InitHttpClient()
	for _, response := range []string{
		`{"Response":{"Error":{"Code":"UnauthorizedOperation"}}}`,
		`{"Response":{}}`,
		`{"Response":{"TaskId":"material-original"}}`,
	} {
		t.Run(response, func(t *testing.T) {
			var actions []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				action := r.Header.Get("X-TC-Action")
				actions = append(actions, action)
				switch action {
				case "CreateAigcMaterial":
					_, _ = io.WriteString(w, response)
				case "DescribeTaskDetail":
					_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"material-original","Status":"FINISH","ErrCode":1,"ErrCodeExt":"ContentModerationFailed"}}}`)
				case "DeleteAigcMaterial":
					_, _ = io.WriteString(w, `{"Response":{}}`)
				default:
					t.Errorf("unexpected paid action %s", action)
				}
			}))
			defer server.Close()
			c, info, a := vegaContext(t, "seedance-2.0", `"duration":4`)
			info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
			a.baseURL = server.URL
			resp, err := a.DoRequest(c, info, strings.NewReader(materialWire))
			require.Nil(t, resp)
			var preSend *service.VideoSubmitPreSendError
			require.ErrorAs(t, err, &preSend)
			if strings.Contains(response, "TaskId") {
				require.Equal(t, "第 1 张参考图（@图片1）未通过上游安全或人脸合规校验，本次未扣费，请更换该素材后重试", err.Error())
			} else {
				require.Equal(t, "reference image could not be prepared; no video generation was submitted", err.Error())
			}
			require.NotContains(t, err.Error(), "Unauthorized")
			require.NotContains(t, err.Error(), "ContentModerationFailed")
			require.NotContains(t, actions, "CreateAigcVideoTask")
			require.Equal(t, "DeleteAigcMaterial", actions[len(actions)-1])
		})
	}
}

func TestMaterialsCopyrightRestrictionPinpointsImageSlot(t *testing.T) {
	service.InitHttpClient()
	wire := `{"SubAppId":123,"ModelName":"wand-vega-video","ModelVersion":"1.5-pro","SessionId":"task_public","FileInfos":[` +
		`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/1.png"},` +
		`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/2.png"},` +
		`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/3.png"},` +
		`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/4.png"},` +
		`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/5.png"}` +
		`]}`
	created := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-TC-Action") {
		case "CreateAigcMaterial":
			created++
			_, _ = io.WriteString(w, `{"Response":{"TaskId":"mat-`+string(rune('0'+created))+`"}}`)
		case "DescribeTaskDetail":
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			taskID, _ := body["TaskId"].(string)
			if taskID == "mat-5" {
				_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"mat-5","Status":"FINISH","ErrCode":70000,"ErrCodeExt":"InvalidParameterValue","Message":"The request failed because the input image may be related to copyright restrictions"}}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"`+taskID+`","Status":"FINISH","Output":{"AssetId":"asset-ok-`+taskID+`"}}}}`)
		case "DeleteAigcMaterial":
			_, _ = io.WriteString(w, `{"Response":{}}`)
		default:
			t.Errorf("unexpected action %s", r.Header.Get("X-TC-Action"))
		}
	}))
	defer server.Close()
	c, info, a := vegaContext(t, "seedance-2.5", `"duration":5`)
	info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
	a.baseURL = server.URL
	resp, err := a.DoRequest(c, info, strings.NewReader(wire))
	require.Nil(t, resp)
	var preSend *service.VideoSubmitPreSendError
	require.ErrorAs(t, err, &preSend)
	require.Equal(t, "第 5 张参考图（@图片5）触发版权或肖像限制，本次未扣费，请更换该素材后重试", err.Error())
}

func TestMaterialsRejectPublicAssetAndCrossMarketBeforeNetworking(t *testing.T) {
	for _, variant := range []string{"asset", "market", "owner"} {
		t.Run(variant, func(t *testing.T) {
			c, info, a := vegaContext(t, "seedance-2.0", `"duration":4`)
			info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
			wire := materialWire
			switch variant {
			case "asset":
				wire = strings.ReplaceAll(wire, "https://example.com/face.jpg", "asset://other-customer")
			case "market":
				info.WalletMarket = "domestic"
			case "owner":
				info.PublicTaskID = ""
			}
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; t.Error("validation must not call supplier") }))
			defer server.Close()
			a.baseURL = server.URL
			_, err := a.DoRequest(c, info, strings.NewReader(wire))
			var preSend *service.VideoSubmitPreSendError
			require.ErrorAs(t, err, &preSend)
			require.Zero(t, calls)
		})
	}
}

func TestMaterialsCleanupRunsOnlyAfterTerminalSettlement(t *testing.T) {
	service.InitHttpClient()
	for _, status := range []string{"PROCESSING", "FINISH"} {
		for _, upstream := range []string{"video-original", "video-other"} {
			t.Run(status+upstream, func(t *testing.T) {
				deleted := false
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var body map[string]any
					require.NoError(t, common.DecodeJson(r.Body, &body))
					switch r.Header.Get("X-TC-Action") {
					case "DescribeTaskDetail":
						_, _ = io.WriteString(w, `{"Response":{"AigcVideoTask":{"TaskId":"video-original","Status":"`+status+`"}}}`)
					case "DeleteAigcMaterial":
						deleted = true
						require.Equal(t, materialGroup("task_public"), body["GroupId"])
						_, _ = io.WriteString(w, `{"Response":{}}`)
					default:
						t.Error("unexpected action")
					}
				}))
				defer server.Close()
				a := &TaskAdaptor{}
				resp, err := a.FetchTaskWithContext(context.Background(), server.URL, "vod|123|synthetic-id|synthetic-secret", map[string]any{"task_id": "video-original", "model": rc.WandVideoPrefix + "1.0-pro"}, "")
				require.NoError(t, err)
				defer resp.Body.Close()
				payload, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.False(t, deleted, "polling must not remove materials before persistence")
				task := &model.Task{TaskID: "task_public", Status: model.TaskStatusInProgress, Data: payload,
					Properties:  model.Properties{OriginModelName: "seedance-2.0", UpstreamModelName: rc.WandVideoPrefix + "1.0-pro"},
					PrivateData: model.TaskPrivateData{UpstreamTaskID: upstream}}
				a.AfterTaskSettled(task)
				require.False(t, deleted)
				task.Status = model.TaskStatusSuccess
				a.AfterTaskSettled(task)
				require.Equal(t, status == "FINISH" && upstream == "video-original", deleted)
			})
		}
	}
}

func TestMaterialReadRetriesOriginalTaskWithoutCreating(t *testing.T) {
	service.InitHttpClient()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		require.Equal(t, "material-original", body["TaskId"])
		calls++
		if calls == 1 {
			w.WriteHeader(503)
			return
		}
		_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"material-original","Status":"FINISH","Output":{"AssetId":"asset-recovered"}}}}`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	asset, err := awaitMaterial(ctx, server.URL, "vod|123|synthetic-id|synthetic-secret", "", "material-original")
	require.NoError(t, err)
	require.Equal(t, "asset-recovered", asset)
	require.Equal(t, 2, calls)
}

func TestMaterialMissingDetailRemainsBoundedAndChecksIdentity(t *testing.T) {
	service.InitHttpClient()
	for name, response := range map[string]string{
		"pending-timeout":         `{"Response":{"Status":"PROCESSING","CreateAigcMaterialTask":null}}`,
		"terminal-missing-detail": `{"Response":{"Status":"FINISH","CreateAigcMaterialTask":null}}`,
		"different-task":          `{"Response":{"CreateAigcMaterialTask":{"TaskId":"material-other","Status":"FINISH","Output":{"AssetId":"asset-other"}}}}`,
		"failed-task":             `{"Response":{"CreateAigcMaterialTask":{"TaskId":"material-original","Status":"FINISH","ErrCode":70000,"ErrCodeExt":"InvalidParameterValue","Message":"Create asset failed: [FailedOperation.InvalidMediaURL https://secret.example.com/private.png]"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
				var body map[string]any
				require.NoError(t, common.DecodeJson(r.Body, &body))
				require.Equal(t, "material-original", body["TaskId"])
				_, _ = io.WriteString(w, response)
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			asset, err := awaitMaterial(ctx, server.URL, "vod|123|synthetic-id|synthetic-secret", "", "material-original")
			require.Error(t, err)
			if name == "failed-task" {
				require.EqualError(t, err, "reference image registration failed (code=70000 ext=InvalidParameterValue)")
			}
			require.Empty(t, asset)
			require.Equal(t, 1, calls)
		})
	}
}

func TestMaterialsConcurrentPollingSpeedupAndDeterministicLowestSlotError(t *testing.T) {
	service.InitHttpClient()

	t.Run("concurrent_4_way_speedup", func(t *testing.T) {
		wire := `{"SubAppId":123,"ModelName":"wand-vega-video","ModelVersion":"1.5-pro","SessionId":"task_public","FileInfos":[` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/1.png"},` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/2.png"},` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/3.png"},` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/4.png"}` +
			`]}`
		var created atomic.Int32
		var inFlight, maxInFlight atomic.Int32
		var submittedAssets []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.Header.Get("X-TC-Action") {
			case "CreateAigcMaterial":
				n := created.Add(1)
				_, _ = io.WriteString(w, fmt.Sprintf(`{"Response":{"TaskId":"mat-%d"}}`, n))
			case "DescribeTaskDetail":
				cur := inFlight.Add(1)
				for {
					prev := maxInFlight.Load()
					if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				time.Sleep(80 * time.Millisecond)
				inFlight.Add(-1)
				taskID := body["TaskId"].(string)
				_, _ = io.WriteString(w, fmt.Sprintf(`{"Response":{"CreateAigcMaterialTask":{"TaskId":%q,"Status":"FINISH","Output":{"AssetId":"asset-ok-%s"}}}}`, taskID, taskID))
			case "CreateAigcVideoTask":
				for _, raw := range body["FileInfos"].([]any) {
					submittedAssets = append(submittedAssets, raw.(map[string]any)["Url"].(string))
				}
				_, _ = io.WriteString(w, `{"Response":{"TaskId":"video-ok"}}`)
			default:
				t.Errorf("unexpected action %s", r.Header.Get("X-TC-Action"))
			}
		}))
		defer server.Close()

		c, info, a := vegaContext(t, "seedance-2.5", `"duration":5`)
		info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
		a.baseURL = server.URL
		start := time.Now()
		resp, err := a.DoRequest(c, info, strings.NewReader(wire))
		elapsed := time.Since(start)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Less(t, elapsed, 220*time.Millisecond, "4 concurrent 80ms material polls must complete well below 320ms serial time")
		require.GreaterOrEqual(t, maxInFlight.Load(), int32(2))
		require.Equal(t, []string{
			"asset://asset-ok-mat-1",
			"asset://asset-ok-mat-2",
			"asset://asset-ok-mat-3",
			"asset://asset-ok-mat-4",
		}, submittedAssets)
	})

	t.Run("deterministic_lowest_slot_attribution", func(t *testing.T) {
		wire := `{"SubAppId":123,"ModelName":"wand-vega-video","ModelVersion":"1.5-pro","SessionId":"task_public","FileInfos":[` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/1.png"},` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/2.png"},` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/3.png"},` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/4.png"}` +
			`]}`
		var created atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.Header.Get("X-TC-Action") {
			case "CreateAigcMaterial":
				n := created.Add(1)
				_, _ = io.WriteString(w, fmt.Sprintf(`{"Response":{"TaskId":"mat-%d"}}`, n))
			case "DescribeTaskDetail":
				taskID := body["TaskId"].(string)
				switch taskID {
				case "mat-4":
					// Higher slot (#4) fails first at 10ms with moderation error.
					time.Sleep(10 * time.Millisecond)
					_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"mat-4","Status":"FINISH","ErrCode":1,"ErrCodeExt":"ContentModerationFailed"}}}`)
				case "mat-2":
					// Lower slot (#2) fails later at 45ms with copyright restriction.
					time.Sleep(45 * time.Millisecond)
					_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"mat-2","Status":"FINISH","ErrCode":70000,"ErrCodeExt":"InvalidParameterValue","Message":"The request failed because the input image may be related to copyright restrictions"}}}`)
				case "mat-1":
					time.Sleep(55 * time.Millisecond)
					_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"mat-1","Status":"FINISH","Output":{"AssetId":"asset-ok-1"}}}}`)
				default:
					time.Sleep(80 * time.Millisecond)
					_, _ = io.WriteString(w, fmt.Sprintf(`{"Response":{"CreateAigcMaterialTask":{"TaskId":%q,"Status":"FINISH","Output":{"AssetId":"asset-ok-3"}}}}`, taskID))
				}
			case "DeleteAigcMaterial":
				_, _ = io.WriteString(w, `{"Response":{}}`)
			default:
				t.Errorf("unexpected action %s", r.Header.Get("X-TC-Action"))
			}
		}))
		defer server.Close()

		c, info, a := vegaContext(t, "seedance-2.5", `"duration":5`)
		info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
		a.baseURL = server.URL
		resp, err := a.DoRequest(c, info, strings.NewReader(wire))
		require.Nil(t, resp)
		var preSend *service.VideoSubmitPreSendError
		require.ErrorAs(t, err, &preSend)
		require.Equal(t, "第 2 张参考图（@图片2）触发版权或肖像限制，本次未扣费，请更换该素材后重试", err.Error())
	})
}

func TestMaterialsManagedCOSUserScopedCacheSingleflightSettlementAndEviction(t *testing.T) {
	service.InitHttpClient()
	resetVODMaterialRegistryForTest()
	t.Setenv("COS_OBJECT_BUCKET", "example-objects-prod-1250000002")
	t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")
	oldCap := vodMaterialCacheCapacity
	oldNow := vodMaterialNow
	vodMaterialCacheCapacity = 3
	var nowMu sync.Mutex
	curTime := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	vodMaterialNow = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curTime
	}
	advanceTime := func(d time.Duration) {
		nowMu.Lock()
		curTime = curTime.Add(d)
		nowMu.Unlock()
	}
	t.Cleanup(func() {
		vodMaterialNow = oldNow
		vodMaterialCacheCapacity = oldCap
		resetVODMaterialRegistryForTest()
	})

	const (
		cosHost = "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com"
		obj1    = "/transient/image/v1/cos-object/11111111111111111111111111111111"
		obj2    = "/transient/image/v1/cos-object/22222222222222222222222222222222"
		obj3    = "/transient/image/v1/cos-object/33333333333333333333333333333333"
		obj4    = "/transient/image/v1/cos-object/44444444444444444444444444444444"
	)

	var mu sync.Mutex
	var createdGroups []string
	var createdSessions []string
	var deletedGroups []string
	var createCount atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		switch r.Header.Get("X-TC-Action") {
		case "CreateAigcMaterial":
			n := createCount.Add(1)
			group := body["GroupId"].(string)
			sess, _ := body["SessionId"].(string)
			mu.Lock()
			createdGroups = append(createdGroups, group)
			createdSessions = append(createdSessions, sess)
			mu.Unlock()
			_, _ = io.WriteString(w, fmt.Sprintf(`{"Response":{"TaskId":"cmat-task-%d"}}`, n))
		case "DescribeTaskDetail":
			taskID := body["TaskId"].(string)
			if strings.HasPrefix(taskID, "cmat-task-") {
				time.Sleep(25 * time.Millisecond)
				_, _ = io.WriteString(w, fmt.Sprintf(`{"Response":{"CreateAigcMaterialTask":{"TaskId":%q,"Status":"FINISH","Output":{"AssetId":"asset-%s"}}}}`, taskID, taskID))
				return
			}
			_, _ = io.WriteString(w, fmt.Sprintf(`{"Response":{"AigcVideoTask":{"TaskId":%q,"Status":"FINISH"}}}`, taskID))
		case "CreateAigcVideoTask":
			_, _ = io.WriteString(w, `{"Response":{"TaskId":"video-paid-1"}}`)
		case "DeleteAigcMaterial":
			mu.Lock()
			deletedGroups = append(deletedGroups, body["GroupId"].(string))
			mu.Unlock()
			_, _ = io.WriteString(w, `{"Response":{}}`)
		default:
			t.Errorf("unexpected action %s", r.Header.Get("X-TC-Action"))
		}
	}))
	defer func() {
		waitVODMaterialCleanupsForTest()
		server.Close()
	}()

	runShot := func(userID int, publicTaskID, mediaURL string) {
		c, info, a := vegaContext(t, "seedance-2.5", `"duration":5`)
		info.UserId = userID
		info.PublicTaskID = publicTaskID
		info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
		a.baseURL, info.ChannelBaseUrl = server.URL, server.URL
		wire := fmt.Sprintf(`{"SubAppId":123,"ModelName":"wand-vega-video","ModelVersion":"1.5-pro","SessionId":%q,"FileInfos":[{"Type":"Url","Category":"Image","Usage":"Reference","Url":%q}]}`, publicTaskID, mediaURL)
		resp, err := a.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		_ = resp.Body.Close()
	}

	// 1. First shot for User 101 registers obj1 in a globally unique beefapi-cmat-* group.
	runShot(101, "task_shot_1", cosHost+obj1+"?q-sign-algorithm=sha1&q-signature=sig1")
	require.Equal(t, int32(1), createCount.Load())
	mu.Lock()
	require.Len(t, createdGroups, 1)
	user101Obj1Group := createdGroups[0]
	user101Obj1Session := createdSessions[0]
	mu.Unlock()
	require.True(t, strings.HasPrefix(user101Obj1Group, "beefapi-cmat-"))

	// 2. Terminal settlement of task_shot_1 deletes materialGroup("task_shot_1"), NOT beefapi-cmat-*.
	poller := &TaskAdaptor{}
	fetchResp, err := poller.FetchTaskWithContext(context.Background(), server.URL, "vod|123|synthetic-id|synthetic-secret", map[string]any{
		"task_id": "video-paid-1",
		"model":   rc.WandVideoPrefix + "1.5-pro",
	}, "")
	require.NoError(t, err)
	settledPayload, err := io.ReadAll(fetchResp.Body)
	_ = fetchResp.Body.Close()
	require.NoError(t, err)
	poller.AfterTaskSettled(&model.Task{
		TaskID:      "task_shot_1",
		Status:      model.TaskStatusSuccess,
		Data:        settledPayload,
		Properties:  model.Properties{OriginModelName: "seedance-2.5", UpstreamModelName: rc.WandVideoPrefix + "1.5-pro"},
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "video-paid-1"},
	})
	mu.Lock()
	require.Equal(t, []string{materialGroup("task_shot_1")}, deletedGroups)
	deletedGroups = nil
	mu.Unlock()

	// 3. Second shot for User 101 with rotated query signature reuses cached asset (0 new CreateAigcMaterial).
	advanceTime(time.Minute)
	runShot(101, "task_shot_2", cosHost+obj1+"?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig2")
	require.Equal(t, int32(1), createCount.Load(), "rotated COS signature for same UserId must hit cache across AfterTaskSettled")

	// 4. Different UserId (User 202) with the exact same COS object MUST NOT share User 101's asset.
	advanceTime(15 * time.Minute)
	runShot(202, "task_user_202", cosHost+obj1+"?q-signature=sig2")
	require.Equal(t, int32(2), createCount.Load(), "different customer UserId must register isolated material")
	mu.Lock()
	user202Obj1Group := createdGroups[1]
	mu.Unlock()
	require.NotEqual(t, user101Obj1Group, user202Obj1Group)

	// 5. Three parallel DoRequests for User 101 on obj2 deduplicate via singleflight into 1 CreateAigcMaterial.
	advanceTime(time.Minute)
	var wg sync.WaitGroup
	wg.Add(3)
	for idx := 0; idx < 3; idx++ {
		idx := idx
		go func() {
			defer wg.Done()
			runShot(101, fmt.Sprintf("task_parallel_%d", idx), fmt.Sprintf("%s%s?q-signature=par-%d", cosHost, obj2, idx))
		}()
	}
	wg.Wait()
	require.Equal(t, int32(3), createCount.Load(), "3 parallel shots with same COS object for same user must singleflight into 1 registration")

	// 6. Capacity=3 evicts oldest u101:obj1 (LastUsedAt=t0+1m), but at t0+18m (< 30m grace) it MUST NOT delete yet.
	advanceTime(time.Minute)
	runShot(101, "task_evict", cosHost+obj3+"?q-signature=sig3")
	waitVODMaterialCleanupsForTest()
	require.Equal(t, int32(4), createCount.Load())
	mu.Lock()
	require.Empty(t, deletedGroups, "evicted group within 30m grace must stay alive for in-flight video tasks")
	mu.Unlock()

	// 7. At t0+33m, u101:obj1's 30m grace has elapsed, BUT task_shot_2 is still in flight holding a task pin!
	advanceTime(15 * time.Minute)
	runShot(101, "task_while_shot2_active", cosHost+obj4+"?q-signature=sig4")
	waitVODMaterialCleanupsForTest()
	mu.Lock()
	require.Empty(t, deletedGroups, "pinned group for in-flight task_shot_2 must not be deleted even past 30m grace")
	mu.Unlock()

	// Once task_shot_2 settles, its pin is released and the next lookup drains & deletes user101Obj1Group!
	poller.AfterTaskSettled(&model.Task{
		TaskID:      "task_shot_2",
		Status:      model.TaskStatusSuccess,
		Data:        settledPayload,
		Properties:  model.Properties{OriginModelName: "seedance-2.5", UpstreamModelName: rc.WandVideoPrefix + "1.5-pro"},
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "video-paid-1"},
	})
	mu.Lock()
	deletedGroups = nil
	mu.Unlock()
	runShot(101, "task_drain_after_shot2_settled", cosHost+obj4+"?q-signature=sig5")
	waitVODMaterialCleanupsForTest()
	mu.Lock()
	require.Equal(t, []string{user101Obj1Group}, deletedGroups, "only unpinned mature evicted beefapi-cmat-* group must be cleaned up")
	mu.Unlock()

	// 8. Simulated restart (registry Reset) re-registering u101:obj1 issues a distinct GroupId and SessionId.
	resetVODMaterialRegistryForTest()
	runShot(101, "task_after_restart", cosHost+obj1+"?q-signature=sig-restart")
	mu.Lock()
	restartGroup := createdGroups[len(createdGroups)-1]
	restartSession := createdSessions[len(createdSessions)-1]
	mu.Unlock()
	require.NotEqual(t, user101Obj1Group, restartGroup, "post-restart registration must use a fresh GroupId")
	require.NotEqual(t, user101Obj1Session, restartSession, "post-restart registration must never collide on SessionId")

	// 9. Foreign bucket and transform query URLs bypass the cross-task COS cache and use task-owned groups.
	beforeForeign := createCount.Load()
	runShot(101, "task_foreign_1", "https://attacker-9999999999.cos.ap-guangzhou.myqcloud.com"+obj1+"?q-signature=sig1")
	runShot(101, "task_foreign_2", "https://attacker-9999999999.cos.ap-guangzhou.myqcloud.com"+obj1+"?q-signature=sig2")
	runShot(101, "task_transform_1", cosHost+obj1+"?imageMogr2/crop/100x100&q-signature=sig1")
	runShot(101, "task_transform_2", cosHost+obj1+"?imageMogr2/crop/100x100&q-signature=sig2")
	require.Equal(t, beforeForeign+4, createCount.Load(), "foreign buckets and transformed URLs must never hit cross-task cache")
}

func TestMaterialsFastFailureCancelsHungSiblingAndAttributesCreateRejection(t *testing.T) {
	service.InitHttpClient()
	t.Run("fast_prefix_failure_cancels_higher_hung_sibling", func(t *testing.T) {
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.Header.Get("X-TC-Action") {
			case "CreateAigcMaterial":
				name, _ := body["AssetName"].(string)
				_, _ = io.WriteString(w, fmt.Sprintf(`{"Response":{"TaskId":%q}}`, "mat-"+name))
			case "DescribeTaskDetail":
				taskID, _ := body["TaskId"].(string)
				switch taskID {
				case "mat-reference-0":
					_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"mat-reference-0","Status":"FINISH","Output":{"AssetId":"asset-ok-0"}}}}`)
				case "mat-reference-1":
					_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"mat-reference-1","Status":"FINISH","ErrCode":70000,"ErrCodeExt":"InvalidParameterValue","Message":"The request failed because the input image may be related to copyright restrictions"}}}`)
				default:
					select {
					case <-r.Context().Done():
					case <-release:
					}
				}
			case "DeleteAigcMaterial":
				_, _ = io.WriteString(w, `{"Response":{}}`)
			}
		}))
		defer server.Close()
		defer close(release)

		wire := `{"SubAppId":123,"ModelName":"wand-vega-video","ModelVersion":"1.5-pro","SessionId":"task_fast_cancel","FileInfos":[` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/ok1.png"},` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/copyright.png"},` +
			`{"Type":"Url","Category":"Image","Usage":"Reference","Url":"https://example.com/hung3.png"}` +
			`]}`
		c, info, a := vegaContext(t, "seedance-2.5", `"duration":5`)
		info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
		a.baseURL = server.URL
		start := time.Now()
		resp, err := a.DoRequest(c, info, strings.NewReader(wire))
		require.Nil(t, resp)
		require.Less(t, time.Since(start), 800*time.Millisecond, "higher-ordinal hung sibling must be cancelled as soon as prefix failure settles")
		require.Equal(t, "第 2 张参考图（@图片2）触发版权或肖像限制，本次未扣费，请更换该素材后重试", err.Error())
	})

	t.Run("cached_cos_actionable_create_rejection_attributes_video_slot", func(t *testing.T) {
		resetVODMaterialRegistryForTest()
		t.Cleanup(resetVODMaterialRegistryForTest)
		t.Setenv("COS_OBJECT_BUCKET", "example-objects-prod-1250000002")
		t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Header.Get("X-TC-Action") {
			case "CreateAigcMaterial":
				_, _ = io.WriteString(w, `{"Response":{"Error":{"Code":"FailedOperation.InvalidMediaURL","Message":"The request failed because the input video may contain sensitive information"}}}`)
			case "DeleteAigcMaterial":
				_, _ = io.WriteString(w, `{"Response":{}}`)
			}
		}))
		defer server.Close()

		cosVideo := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/55555555555555555555555555555555?q-signature=sig"
		wire := fmt.Sprintf(`{"SubAppId":123,"ModelName":"wand-vega-video","ModelVersion":"1.5-pro","SessionId":"task_video_reject","FileInfos":[{"Type":"Url","Category":"Video","Usage":"Reference","Url":%q}]}`, cosVideo)
		c, info, a := vegaContext(t, "seedance-2.5", `"duration":5`)
		info.UserId = 101
		info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
		a.baseURL = server.URL
		resp, err := a.DoRequest(c, info, strings.NewReader(wire))
		require.Nil(t, resp)
		require.Equal(t, "第 1 个参考视频（@视频1）未通过上游安全或人脸合规校验，本次未扣费，请更换该素材后重试", err.Error())
	})

	t.Run("non_actionable_vod_api_errors_with_messages_stay_masked", func(t *testing.T) {
		for _, code := range []string{"InternalError", "LimitExceeded", "RequestLimitExceeded", "ResourceInsufficient"} {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Header.Get("X-TC-Action") {
				case "CreateAigcMaterial":
					_, _ = io.WriteString(w, fmt.Sprintf(`{"Response":{"Error":{"Code":%q,"Message":"supplier internal quota detail 10.0.0.1"}}}`, code))
				case "DeleteAigcMaterial":
					_, _ = io.WriteString(w, `{"Response":{}}`)
				}
			}))
			c, info, a := vegaContext(t, "seedance-2.0", `"duration":4`)
			info.UpstreamModelName = rc.WandVideoMapping(info.OriginModelName)
			a.baseURL = server.URL
			resp, err := a.DoRequest(c, info, strings.NewReader(materialWire))
			server.Close()
			require.Nil(t, resp)
			require.Equal(t, "reference image could not be prepared; no video generation was submitted", err.Error())
		}
	})
}

func TestMaterialRPCTimeoutRecoversHungDescribeTaskDetail(t *testing.T) {
	service.InitHttpClient()
	oldRPC := vodMaterialRPCTimeout
	oldInterval := vodMaterialPollInterval
	vodMaterialRPCTimeout = 60 * time.Millisecond
	vodMaterialPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		vodMaterialRPCTimeout = oldRPC
		vodMaterialPollInterval = oldInterval
	})

	var calls atomic.Int32
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
		if calls.Add(1) == 1 {
			select {
			case <-r.Context().Done():
			case <-done:
			}
			return
		}
		_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"material-hung-1","Status":"FINISH","Output":{"AssetId":"asset-recovered-from-hang"}}}}`)
	}))
	defer server.Close()
	defer close(done)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	asset, err := awaitMaterial(ctx, server.URL, "vod|123|synthetic-id|synthetic-secret", "", "material-hung-1")
	require.NoError(t, err)
	require.Equal(t, "asset-recovered-from-hang", asset)
	require.Equal(t, int32(2), calls.Load())
	require.Less(t, time.Since(start), 600*time.Millisecond)
}

func TestCreateAigcMaterialRetriesRequestLimitExceededAndDoesNotRetryInvalidParam(t *testing.T) {
	service.InitHttpClient()
	resetVODMaterialRegistryForTest()
	t.Cleanup(resetVODMaterialRegistryForTest)
	oldInterval := vodMaterialCreateInterval
	oldBackoff := vodMaterialRateLimitBackoff
	vodMaterialCreateInterval = time.Millisecond
	vodMaterialRateLimitBackoff = 5 * time.Millisecond
	t.Cleanup(func() {
		vodMaterialCreateInterval = oldInterval
		vodMaterialRateLimitBackoff = oldBackoff
	})

	t.Run("retries RequestLimitExceeded with same SessionId and succeeds", func(t *testing.T) {
		var calls atomic.Int32
		var sessions []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			if s, ok := body["SessionId"].(string); ok {
				sessions = append(sessions, s)
			}
			n := calls.Add(1)
			if n <= 2 {
				_, _ = io.WriteString(w, `{"Response":{"Error":{"Code":"RequestLimitExceeded","Message":"Your current request times equals to 21 in a second"}}}`)
				return
			}
			_, _ = io.WriteString(w, `{"Response":{"TaskId":"mat-after-retry"}}`)
		}))
		defer server.Close()

		res, err := callCreateAigcMaterial(context.Background(), server.URL, "vod|123|synthetic-id|synthetic-secret", "", map[string]any{
			"SessionId": "same-session-1",
		})
		require.NoError(t, err)
		require.Equal(t, "mat-after-retry", res.Response.TaskID)
		require.Equal(t, int32(3), calls.Load())
		require.Equal(t, []string{"same-session-1", "same-session-1", "same-session-1"}, sessions)
	})

	t.Run("does not retry non-rate-limit InvalidParameterValue", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			_, _ = io.WriteString(w, `{"Response":{"RequestId":"vod-req-456","Error":{"Code":"InvalidParameterValue","Message":"bad image"}}}`)
		}))
		defer server.Close()

		_, err := callCreateAigcMaterial(context.Background(), server.URL, "vod|123|synthetic-id|synthetic-secret", "", map[string]any{
			"SessionId": "same-session-2",
		})
		require.Error(t, err)
		require.Equal(t, int32(1), calls.Load())
		require.Contains(t, err.Error(), "vod-req-456")
	})

	t.Run("aborts backoff immediately when context is canceled", func(t *testing.T) {
		vodMaterialRateLimitBackoff = time.Second
		defer func() { vodMaterialRateLimitBackoff = 5 * time.Millisecond }()
		ctx, cancel := context.WithCancel(context.Background())
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cancel()
			_, _ = io.WriteString(w, `{"Response":{"Error":{"Code":"RequestLimitExceeded","Message":"rate limit"}}}`)
		}))
		defer server.Close()

		start := time.Now()
		_, err := callCreateAigcMaterial(ctx, server.URL, "vod|123|synthetic-id|synthetic-secret", "", map[string]any{
			"SessionId": "same-session-3",
		})
		require.Error(t, err)
		require.Less(t, time.Since(start), 300*time.Millisecond)
	})
}
