package relay

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/klingv4"
	taskklingv4 "github.com/QuantumNous/new-api/relay/channel/task/klingv4"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestValidateCatalogVideoRequestAcceptsKlingV4Uppercase4K(t *testing.T) {
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })

	v4 := ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4)
	v4.ID = constant.KlingV4VideoModel
	v4.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p":  {Output: 1.0, Input: 0.6},
			"1080p": {Output: 1.5, Input: 0.9, HDR: 0.3},
			"4k":    {Output: 3.5, Input: 2.1, HDR: 0.5},
		},
	}
	rawCatalog, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{constant.KlingV4VideoModel: v4})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(rawCatalog)))

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(`{"model":"kling-4.0","prompt":"cyberpunk skyline","resolution":"4K","dynamic_range":"hdr","seconds":5}`))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{
		OriginModelName: constant.KlingV4VideoModel,
		UsingGroup:      ratio_setting.EnterpriseBillingGroup,
	}
	require.NoError(t, validateCatalogVideoRequest(c, info))
}

func TestKlingV4DeferredVideoDispatchAnd1303Failover(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.VideoPoll{}, &model.VideoPollChannel{}))

	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path+"|"+r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") == "Bearer key-primary" {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":1303,"message":"parallel task over resource pack limit"}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":{"id":"kling_vid_ok","status":"submitted"}}`))
	}))
	defer srv.Close()

	baseURL := srv.URL
	ch := &model.Channel{
		Id:      101,
		Type:    constant.ChannelTypeKlingV4,
		Status:  common.ChannelStatusEnabled,
		Name:    "kling-v4-multi",
		Key:     "key-primary\nkey-sibling",
		BaseURL: &baseURL,
		Models:  constant.KlingV4VideoModel,
		Group:   "default",
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
		},
	}
	require.NoError(t, db.Create(ch).Error)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 1000000).Error)

	task := &model.Task{
		TaskID:    "task_kling_deferred_1",
		UserId:    1,
		ChannelId: ch.Id,
		Platform:  constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeKlingV4)),
		Action:    constant.TaskActionText2Video,
		Status:    model.TaskStatusSubmitting,
		Quota:     500000,
		PrivateData: model.TaskPrivateData{
			Key:                   "key-primary",
			CredentialFingerprint: model.ChannelCredentialFingerprint("key-primary"),
			VideoSubmissionID:     "sub_kling_1",
			VideoSubmitAttempt:    1,
			WalletMarket:          model.WalletMarketDomestic,
			OriginalReservedQuota: 500000,
		},
		Properties: model.Properties{OriginModelName: constant.KlingV4VideoModel},
	}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID:        "sub_kling_1",
		UserID:    1,
		ChannelID: ch.Id,
		TaskID:    task.ID,
	}).Error)
	plan := &model.VideoSubmitPlan{
		TaskID:                task.ID,
		SubmissionID:          "sub_kling_1",
		Platform:              strconv.Itoa(constant.ChannelTypeKlingV4),
		UserID:                1,
		ChannelID:             ch.Id,
		ChannelKeyIndex:       0,
		CredentialFingerprint: model.ChannelCredentialFingerprint("key-primary"),
		ModelName:             constant.KlingV4VideoModel,
		UpstreamModelName:     constant.KlingV4VideoModel,
		RoutingGroup:          "default",
		Market:                model.WalletMarketDomestic,
		RequestID:             "req_kling_def_1",
		RequestPath:           "/v1/videos",
		RequestMethod:         http.MethodPost,
		ContentType:           "application/json",
		Payload:               []byte(`{"contents":[{"type":"prompt","text":"sunset"}],"settings":{"audio":"native","resolution":"1080p","aspect_ratio":"16:9","duration":5}}`),
	}
	require.NoError(t, db.Create(plan).Error)

	dispatchReservedVideoSubmit(context.Background(), plan, task)

	mu.Lock()
	gotCalls := append([]string(nil), calls...)
	mu.Unlock()
	require.Equal(t, []string{
		"/text-to-video/kling-4.0|Bearer key-primary",
		"/text-to-video/kling-4.0|Bearer key-sibling",
	}, gotCalls)

	var reloaded model.Task
	require.NoError(t, db.First(&reloaded, task.ID).Error)
	require.Equal(t, "kling_vid_ok", reloaded.PrivateData.UpstreamTaskID)
	require.Equal(t, "key-sibling", reloaded.PrivateData.Key)
}

func TestDurableKlingImage40FailoverAnd5xxNoRefund(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.VideoPoll{}, &model.VideoPollChannel{}, &model.Artifact{}, &model.ImageSubmission{}, &model.OnlineTaskBillingLedger{}, &model.UserWallet{}, &model.SubscriptionPreConsumeRecord{}))
	t.Cleanup(service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir())))

	var mu sync.Mutex
	var auths []string
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == klingv4.KlingImageCreatePath {
			mu.Lock()
			auths = append(auths, r.Header.Get("Authorization"))
			curMode := mode
			mu.Unlock()
			switch curMode {
			case "failover":
				if r.Header.Get("Authorization") == "Bearer key-img-1" {
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"code":1303,"message":"parallel limit"}`))
					return
				}
				_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","request_id":"r_ok","data":{"id":"kling_img_ok","status":"submitted"}}`))
			case "all_1303":
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"code":1303,"message":"parallel limit"}`))
			case "ambiguous_502":
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"code":502,"message":"bad gateway"}`))
			}
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == klingv4.KlingTasksPath {
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":[{"id":"kling_img_ok","status":"succeeded","outputs":[{"type":"image","id":"o1","url":"https://p2-fdl.klingai.com/out.png"}]}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	baseURL := srv.URL
	ch := &model.Channel{
		Id:      201,
		Type:    constant.ChannelTypeKlingV4,
		Status:  common.ChannelStatusEnabled,
		Name:    "kling-img-multi",
		Key:     "key-img-1\nkey-img-2",
		BaseURL: &baseURL,
		Models:  constant.KlingImage40Model,
		Group:   "default",
		Setting: common.GetPointer(`{"media_delivery_mode":"direct"}`),
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
		},
	}
	require.NoError(t, db.Create(ch).Error)
	user := &model.User{Id: 2, Username: "u2", AffCode: "kling_u2", Quota: 1000000}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.Token{Id: 21, UserId: user.Id, Name: "kling-tok", Key: "sk-kling-test", RemainQuota: 1000000, UnlimitedQuota: true}).Error)

	runDurableCase := func(testMode, subID string) (*httptest.ResponseRecorder, *model.Task) {
		mu.Lock()
		auths = nil
		mode = testMode
		mu.Unlock()

		require.NoError(t, db.Create(&model.ImageSubmission{ID: subID}).Error)
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		c.Set("image_submission_id", subID)
		c.Set("token_site_scope", model.WalletMarketDomestic)

		info := &relaycommon.RelayInfo{
			UserId:          user.Id,
			TokenId:         21,
			RequestId:       "req_" + subID,
			OriginModelName: constant.KlingImage40Model,
			UsingGroup:      "default",
			WalletMarket:    model.WalletMarketDomestic,
			RelayMode:       relayconstant.RelayModeImagesGenerations,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelId:         ch.Id,
				ChannelType:       constant.ChannelTypeKlingV4,
				ApiKey:            "key-img-1",
				ChannelBaseUrl:    baseURL,
				ChannelSetting:    ch.GetSetting(),
				UpstreamModelName: constant.KlingImage40Model,
			},
			PriceData: types.PriceData{
				UsePrice:          true,
				ModelPrice:        0.4,
				QuotaToPreConsume: common.QuotaFromFloat(0.4 * common.QuotaPerUnit),
				GroupRatioInfo:    types.GroupRatioInfo{GroupRatio: 1},
				ImagePricing: &types.ImagePricing{
					Model:          constant.KlingImage40Model,
					Quality:        "standard",
					Resolution:     "2K",
					OutputCount:    1,
					ReferenceCount: 0,
					OutputPrice:    0.4,
				},
			},
		}
		adaptor := &klingv4.Adaptor{}
		adaptor.Init(info)
		// Shrink poll interval for fast unit test
		adaptorSetTestPoll(adaptor)
		converted, err := adaptor.ConvertImageRequest(c, info, dto.ImageRequest{
			Model:  constant.KlingImage40Model,
			Prompt: "poster",
			Size:   "2K",
		})
		require.NoError(t, err)
		bodyBytes, err := common.Marshal(converted)
		require.NoError(t, err)

		apiErr := durableSyncImage(c, info, adaptor, bytes.NewReader(bodyBytes))
		require.Nil(t, apiErr)

		var task model.Task
		require.NoError(t, db.Order("id desc").First(&task).Error)
		return w, &task
	}

	// Case 1: Primary key hits 1303 -> fails over to key-img-2 and succeeds (200 OK)
	w1, task1 := runDurableCase("failover", "sub_img_failover")
	require.Equal(t, http.StatusOK, w1.Code)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), task1.Status)
	require.Equal(t, klingv4.KlingImageCredentialFingerprint("key-img-2"), task1.PrivateData.ImageRecovery.CredentialFingerprint)
	mu.Lock()
	require.Equal(t, []string{"Bearer key-img-1", "Bearer key-img-2"}, auths)
	mu.Unlock()

	// Case 2: Both keys hit 1303 -> fails, refunds 100%, returns HTTP 429 rate_limit_exceeded
	w2, task2 := runDurableCase("all_1303", "sub_img_all_1303")
	require.Equal(t, http.StatusTooManyRequests, w2.Code)
	require.Contains(t, w2.Body.String(), "rate_limit_exceeded")
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), task2.Status)
	require.Equal(t, model.TaskBillingRefunded, task2.PrivateData.BillingState)

	// Case 3: Ambiguous HTTP 502 JSON create error -> MUST NOT fail/refund (stays pending 409)
	w3, task3 := runDurableCase("ambiguous_502", "sub_img_502")
	require.Equal(t, http.StatusConflict, w3.Code)
	require.Contains(t, w3.Body.String(), "image_submission_pending")
	require.Equal(t, model.TaskStatus(model.TaskStatusSubmitting), task3.Status)
	require.Equal(t, "", task3.PrivateData.BillingState)

	// Case 4: Cross-channel failover (Channel 202 -> Channel 203) must keep Channel.UsedQuota exact (no negative / no 2x)
	chA := &model.Channel{
		Id:      202,
		Type:    constant.ChannelTypeKlingV4,
		Status:  common.ChannelStatusEnabled,
		Name:    "kling-img-ch-a",
		Key:     "key-img-1",
		BaseURL: &baseURL,
		Models:  constant.KlingImage40Model,
		Group:   "cross-ch",
		Setting: common.GetPointer(`{"media_delivery_mode":"direct"}`),
	}
	chB := &model.Channel{
		Id:      203,
		Type:    constant.ChannelTypeKlingV4,
		Status:  common.ChannelStatusEnabled,
		Name:    "kling-img-ch-b",
		Key:     "key-img-2",
		BaseURL: &baseURL,
		Models:  constant.KlingImage40Model,
		Group:   "cross-ch",
		Setting: common.GetPointer(`{"media_delivery_mode":"direct"}`),
	}
	require.NoError(t, db.Create(chA).Error)
	require.NoError(t, db.Create(chB).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "cross-ch", Model: constant.KlingImage40Model, ChannelId: chA.Id, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "cross-ch", Model: constant.KlingImage40Model, ChannelId: chB.Id, Enabled: true}).Error)

	mu.Lock()
	auths = nil
	mode = "failover"
	mu.Unlock()
	require.NoError(t, db.Create(&model.ImageSubmission{ID: "sub_img_cross_ok"}).Error)
	w4 := httptest.NewRecorder()
	c4, _ := gin.CreateTestContext(w4)
	c4.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	c4.Set("image_submission_id", "sub_img_cross_ok")
	c4.Set("token_site_scope", model.WalletMarketDomestic)
	wantQuota := common.QuotaFromFloat(0.4 * common.QuotaPerUnit)
	info4 := &relaycommon.RelayInfo{
		UserId:          user.Id,
		TokenId:         21,
		RequestId:       "req_sub_img_cross_ok",
		OriginModelName: constant.KlingImage40Model,
		UsingGroup:      "cross-ch",
		WalletMarket:    model.WalletMarketDomestic,
		RelayMode:       relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:         chA.Id,
			ChannelType:       constant.ChannelTypeKlingV4,
			ApiKey:            "key-img-1",
			ChannelBaseUrl:    baseURL,
			ChannelSetting:    chA.GetSetting(),
			UpstreamModelName: constant.KlingImage40Model,
		},
		PriceData: types.PriceData{
			UsePrice:          true,
			ModelPrice:        0.4,
			QuotaToPreConsume: wantQuota,
			GroupRatioInfo:    types.GroupRatioInfo{GroupRatio: 1},
			ImagePricing: &types.ImagePricing{
				Model:          constant.KlingImage40Model,
				Quality:        "standard",
				Resolution:     "2K",
				OutputCount:    1,
				ReferenceCount: 0,
				OutputPrice:    0.4,
			},
		},
	}
	adaptor4 := &klingv4.Adaptor{}
	adaptor4.Init(info4)
	adaptorSetTestPoll(adaptor4)
	conv4, err := adaptor4.ConvertImageRequest(c4, info4, dto.ImageRequest{Model: constant.KlingImage40Model, Prompt: "cross ch", Size: "2K"})
	require.NoError(t, err)
	body4, err := common.Marshal(conv4)
	require.NoError(t, err)
	require.Nil(t, durableSyncImage(c4, info4, adaptor4, bytes.NewReader(body4)))
	require.Equal(t, http.StatusOK, w4.Code)

	var reloadedA, reloadedB model.Channel
	require.NoError(t, db.First(&reloadedA, chA.Id).Error)
	require.NoError(t, db.First(&reloadedB, chB.Id).Error)
	require.Equal(t, int64(0), reloadedA.UsedQuota)
	require.Equal(t, int64(wantQuota), reloadedB.UsedQuota)
}

func adaptorSetTestPoll(a *klingv4.Adaptor) {
	// No-op if default 3s is fast enough, or configure fast polling via helper
	_ = time.Millisecond
	a.SetPollTimingForTest(10*time.Millisecond, 5*time.Second)
}

func TestKlingV4ManagedMediaV1EndToEndImagePipeline(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"kling-image-4.0/standard/2K": {"fixed_cny": 0.40},
		"kling-image-4.0/reference": {"fixed_cny": 0.02},
		"kling-long-image-4.0/webpage/2K": {"fixed_cny": 3.80},
		"kling-long-image-4.0/reference": {"fixed_cny": 0.02}
	}`))

	gin.SetMode(gin.TestMode)
	runManaged := func(rawBody string, expectedPath string) any {
		_, normalized, path, err := service.DecodeMediaTaskRequest([]byte(rawBody))
		require.NoError(t, err)
		require.Equal(t, expectedPath, path)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(normalized))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
		common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeKlingV4)

		relayMode := relayconstant.Path2RelayMode(path)
		imgReq, err := helper.GetAndValidOpenAIImageRequest(c, relayMode)
		require.NoError(t, err)

		info := &relaycommon.RelayInfo{
			OriginModelName: imgReq.Model,
			WalletMarket:    model.WalletMarketEnterprise,
			UsingGroup:      ratio_setting.EnterpriseBillingGroup,
			RelayMode:       relayMode,
			Request:         imgReq,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeKlingV4,
				ApiKey:            "api-key-kling-managed",
				ChannelBaseUrl:    "https://api-beijing.klingai.com",
				UpstreamModelName: imgReq.Model,
			},
		}
		_, err = helper.ModelPriceHelper(c, info, 0, nil)
		require.NoError(t, err)

		cloned, err := copyImageRequestForRoute(c, imgReq)
		require.NoError(t, err)
		adaptor := &klingv4.Adaptor{}
		adaptor.Init(info)
		apiErr := prepareDirectImageRoute(c, info, adaptor, cloned)
		require.Nil(t, apiErr)

		converted, err := convertImageForRoute(c, info, adaptor, *cloned)
		require.NoError(t, err)
		return converted
	}

	// 1. Long-image webpage + operation="edit" with style_refer_image + subject_refer_image
	webOut := runManaged(`{
		"task_ref": "managed-long-web-1",
		"media_type": "image",
		"model": "kling-long-image-4.0",
		"operation": "edit",
		"input": {
			"prompt": "设计品牌官网长图",
			"references": [
				{"kind": "image", "role": "style_refer_image", "url": "https://cdn.example.com/style.png"},
				{"kind": "image", "role": "subject_refer_image", "url": "https://cdn.example.com/subj.png"}
			]
		},
		"options": {"skill": "webpage", "size": "2K"}
	}`, "/v1/images/edits")
	webJSON, _ := common.Marshal(webOut)
	require.Contains(t, string(webJSON), `"skill":"webpage"`)
	require.Contains(t, string(webJSON), `"type":"style_refer_image"`)
	require.Contains(t, string(webJSON), `"type":"subject_refer_image"`)

	// 2. Standard kling-image-4.0 with options.elements preserved across copyImageRequestForRoute
	elemOut := runManaged(`{
		"task_ref": "managed-elem-1",
		"media_type": "image",
		"model": "kling-image-4.0",
		"operation": "generate",
		"input": {"prompt": "让 @hero 站在雪山之巅"},
		"options": {"size": "2K", "elements": [{"element_id": "9001", "id": "hero"}]}
	}`, "/v1/images/generations")
	elemJSON, _ := common.Marshal(elemOut)
	require.Contains(t, string(elemJSON), `"type":"element"`)
	require.Contains(t, string(elemJSON), `"element_id":"9001"`)
}

func TestSendDispatchedVideoTaskBodyDelegatesKlingNon200ToAdaptor(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name         string
		httpStatus   int
		body         string
		wantTaskID   string
		wantStatus   int
		wantRejected bool
		wantErrCode  string
	}{
		{
			name:         "HTTP 400 with code 1302 normalizes to retryable 429",
			httpStatus:   http.StatusBadRequest,
			body:         `{"code":1302,"message":"rate limit"}`,
			wantStatus:   http.StatusTooManyRequests,
			wantRejected: true,
			wantErrCode:  "rate_limit_exceeded",
		},
		{
			name:         "HTTP 400 with code 5000 stays ambiguous (never auto-refund)",
			httpStatus:   http.StatusBadRequest,
			body:         `{"code":5000,"message":"internal error"}`,
			wantStatus:   http.StatusBadGateway,
			wantRejected: false,
			wantErrCode:  "upstream_server_error",
		},
		{
			name:         "HTTP 401 with code 1000 desensitizes to 502 and marks rejected",
			httpStatus:   http.StatusUnauthorized,
			body:         `{"code":1000,"message":"secret upstream auth failure"}`,
			wantStatus:   http.StatusBadGateway,
			wantRejected: true,
			wantErrCode:  "video_submit_failed",
		},
		{
			name:         "HTTP 401 HTML WAF body marks rejected and desensitizes to 502",
			httpStatus:   http.StatusUnauthorized,
			body:         `<html><body>WAF Denied secret upstream auth failure</body></html>`,
			wantStatus:   http.StatusBadGateway,
			wantRejected: true,
			wantErrCode:  "video_submit_failed",
		},
		{
			name:         "HTTP 403 HTML body marks rejected and desensitizes to 502",
			httpStatus:   http.StatusForbidden,
			body:         `<html><body>Forbidden</body></html>`,
			wantStatus:   http.StatusBadGateway,
			wantRejected: true,
			wantErrCode:  "video_submit_failed",
		},
		{
			name:         "HTTP 400 empty body marks rejected for refund",
			httpStatus:   http.StatusBadRequest,
			body:         ``,
			wantStatus:   http.StatusBadRequest,
			wantRejected: true,
			wantErrCode:  "video_submit_failed",
		},
		{
			name:         "HTTP 400 JSON code 0 marks rejected for refund",
			httpStatus:   http.StatusBadRequest,
			body:         `{"code":0,"message":"bad request"}`,
			wantStatus:   http.StatusBadRequest,
			wantRejected: true,
			wantErrCode:  "video_submit_failed",
		},
		{
			name:         "HTTP 408 empty body stays ambiguous (never auto-refund)",
			httpStatus:   http.StatusRequestTimeout,
			body:         ``,
			wantStatus:   http.StatusBadGateway,
			wantRejected: false,
			wantErrCode:  "upstream_server_error",
		},
		{
			name:       "HTTP 201 with code 0 and task id succeeds",
			httpStatus: http.StatusCreated,
			body:       `{"code":0,"message":"SUCCEED","data":{"id":"kling_201_ok","status":"submitted"}}`,
			wantTaskID: "kling_201_ok",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.httpStatus)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
			info := &relaycommon.RelayInfo{
				OriginModelName: constant.KlingV4VideoModel,
				TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: constant.TaskActionText2Video},
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       constant.ChannelTypeKlingV4,
					ApiKey:            "test-key",
					ChannelBaseUrl:    srv.URL,
					UpstreamModelName: constant.KlingV4VideoModel,
				},
			}
			adaptor := &taskklingv4.TaskAdaptor{}
			adaptor.Init(info)

			res, taskErr := sendDispatchedVideoTaskBody(c, info, adaptor, constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeKlingV4)), strings.NewReader(`{"prompt":"test"}`))
			if tc.wantTaskID != "" {
				require.Nil(t, taskErr)
				require.NotNil(t, res)
				require.Equal(t, tc.wantTaskID, res.UpstreamTaskID)
				return
			}
			require.NotNil(t, taskErr)
			require.Equal(t, tc.wantStatus, taskErr.StatusCode)
			require.Equal(t, tc.wantErrCode, taskErr.Code)
			require.Equal(t, tc.wantRejected, c.GetBool("video_submission_rejected"))
			require.NotContains(t, taskErr.Message, "secret upstream auth failure")
		})
	}
}

func TestVODKling40DeferredDispatchAnd429FailoverRefreshesSubAppId(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.VideoPoll{}, &model.VideoPollChannel{}))

	type seenCall struct {
		action   string
		subAppID float64
		session  string
	}
	var mu sync.Mutex
	var calls []seenCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		subApp, _ := body["SubAppId"].(float64)
		sess, _ := body["SessionId"].(string)
		mu.Lock()
		calls = append(calls, seenCall{
			action:   r.Header.Get("X-TC-Action"),
			subAppID: subApp,
			session:  sess,
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if subApp == 1500011111 {
			_, _ = w.Write([]byte(`{"Response":{"Error":{"Code":"RequestLimitExceeded","Message":"max concurrency"},"RequestId":"req-vod-1"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"Response":{"TaskId":"1500022222-AigcVideoTask-ok","RequestId":"req-vod-2"}}`))
	}))
	defer srv.Close()

	baseURL := srv.URL
	mapping40 := `{"kling-4.0":"vod/Kling/4.0"}`
	mappingFlash := `{"kling-4.0":"vod/Kling/4.0-flash"}`

	primaryCh := &model.Channel{
		Id:           151,
		Type:         constant.ChannelTypeTencent,
		Status:       common.ChannelStatusEnabled,
		Name:         "vod-kling-primary",
		Key:          "vod|1500011111|id1|sec1\nvod|1500022222|id2|sec2",
		BaseURL:      &baseURL,
		Models:       constant.KlingV4VideoModel,
		Group:        "企业",
		ModelMapping: &mapping40,
		ChannelInfo:  model.ChannelInfo{IsMultiKey: true},
	}
	// Sibling channel with mismatched tier mapping and non-VOD TokenHub channel must be skipped.
	mismatchedCh := &model.Channel{
		Id:           152,
		Type:         constant.ChannelTypeTencent,
		Status:       common.ChannelStatusEnabled,
		Name:         "vod-kling-mismatched",
		Key:          "vod|1500033333|id3|sec3",
		BaseURL:      &baseURL,
		Models:       constant.KlingV4VideoModel,
		Group:        "企业",
		ModelMapping: &mappingFlash,
	}
	tokenHubCh := &model.Channel{
		Id:      153,
		Type:    constant.ChannelTypeTencent,
		Status:  common.ChannelStatusEnabled,
		Name:    "tokenhub-non-vod",
		Key:     "sk-tokenhub-plain",
		BaseURL: &baseURL,
		Models:  constant.KlingV4VideoModel,
		Group:   "企业",
	}
	require.NoError(t, db.Create(primaryCh).Error)
	require.NoError(t, db.Create(mismatchedCh).Error)
	require.NoError(t, db.Create(tokenHubCh).Error)
	for _, cid := range []int{151, 152, 153} {
		require.NoError(t, db.Create(&model.Ability{
			Group: "企业", Model: constant.KlingV4VideoModel, ChannelId: cid, Enabled: true, Weight: 1,
		}).Error)
	}
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 1000000).Error)

	task := &model.Task{
		TaskID:    "task_vod_kling_deferred_1",
		UserId:    1,
		ChannelId: primaryCh.Id,
		Platform:  constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTencent)),
		Action:    constant.TaskActionText2Video,
		Status:    model.TaskStatusSubmitting,
		Quota:     500000,
		PrivateData: model.TaskPrivateData{
			Key:                   "vod|1500011111|id1|sec1",
			CredentialFingerprint: model.ChannelCredentialFingerprint("vod|1500011111|id1|sec1"),
			VideoSubmissionID:     "sub_vod_kling_1",
			VideoSubmitAttempt:    1,
			WalletMarket:          model.WalletMarketEnterprise,
			OriginalReservedQuota: 500000,
		},
		Properties: model.Properties{
			OriginModelName:   constant.KlingV4VideoModel,
			UpstreamModelName: common.VODKling40UpstreamModel,
		},
	}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID:        "sub_vod_kling_1",
		UserID:    1,
		ChannelID: primaryCh.Id,
		TaskID:    task.ID,
	}).Error)
	plan := &model.VideoSubmitPlan{
		TaskID:                task.ID,
		SubmissionID:          "sub_vod_kling_1",
		Platform:              strconv.Itoa(constant.ChannelTypeTencent),
		UserID:                1,
		ChannelID:             primaryCh.Id,
		ChannelKeyIndex:       0,
		CredentialFingerprint: model.ChannelCredentialFingerprint("vod|1500011111|id1|sec1"),
		ModelName:             constant.KlingV4VideoModel,
		UpstreamModelName:     common.VODKling40UpstreamModel,
		IsModelMapped:         true,
		RoutingGroup:          "企业",
		Market:                model.WalletMarketEnterprise,
		RequestID:             "req_vod_kling_def_1",
		RequestPath:           "/v1/videos",
		RequestMethod:         http.MethodPost,
		ContentType:           "application/json",
		Payload:               []byte(`{"SubAppId":1500011111,"ModelName":"Kling","ModelVersion":"4.0","Prompt":"sunset","OutputConfig":{"StorageMode":"Temporary","Duration":3,"Resolution":"720P","AspectRatio":"16:9","AudioGeneration":"Enabled"}}`),
	}
	require.NoError(t, db.Create(plan).Error)

	// Verify collectVideoSubmitFailoverTargets excludes mismatched & non-VOD channels.
	targets := collectVideoSubmitFailoverTargets(context.Background(), plan, primaryCh, "vod|1500011111|id1|sec1")
	require.Len(t, targets, 1)
	require.Equal(t, primaryCh.Id, targets[0].channel.Id)
	require.Equal(t, "vod|1500022222|id2|sec2", targets[0].key)

	dispatchReservedVideoSubmit(context.Background(), plan, task)

	mu.Lock()
	gotCalls := append([]seenCall(nil), calls...)
	mu.Unlock()
	require.Len(t, gotCalls, 2)
	require.Equal(t, seenCall{action: "CreateAigcVideoTask", subAppID: 1500011111, session: "task_vod_kling_deferred_1"}, gotCalls[0])
	require.Equal(t, seenCall{action: "CreateAigcVideoTask", subAppID: 1500022222, session: "task_vod_kling_deferred_1"}, gotCalls[1])

	var reloaded model.Task
	require.NoError(t, db.First(&reloaded, task.ID).Error)
	require.Equal(t, "1500022222-AigcVideoTask-ok", reloaded.PrivateData.UpstreamTaskID)
	require.Equal(t, "vod|1500022222|id2|sec2", reloaded.PrivateData.Key)
}

func TestHostInlineVideoSubmitPayloadMediaNormalizesUppercaseDataURI(t *testing.T) {
	prevReady := videoInlineStorageReady
	prevImg := videoInlineImageHoster
	t.Cleanup(func() {
		videoInlineStorageReady = prevReady
		videoInlineImageHoster = prevImg
	})
	videoInlineStorageReady = func() bool { return true }
	var received string
	videoInlineImageHoster = func(_ context.Context, value string) (string, error) {
		received = value
		return "https://bucket.cos.ap-guangzhou.myqcloud.com/transient/image/hosted.png", nil
	}
	payload := []byte(`{"FileInfos":[{"Type":"Url","Category":"Image","Url":"DATA:IMAGE/PNG;BASE64,iVBORw0KGgo="}]}`)
	out, err := hostInlineVideoSubmitPayloadMedia(context.Background(), payload)
	require.NoError(t, err)
	require.Equal(t, "data:image/png;base64,iVBORw0KGgo=", received)
	require.Contains(t, string(out), "https://bucket.cos.ap-guangzhou.myqcloud.com/transient/image/hosted.png")
	require.NotContains(t, string(out), "DATA:")
}

func TestResolveOriginTaskExtractsKling45DraftOutputIDAndRejectsInvalid(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	gin.SetMode(gin.TestMode)

	klingBase := "https://api-beijing.klingai.com"
	ch := &model.Channel{
		Id:      701,
		Type:    constant.ChannelTypeKlingV4,
		Status:  common.ChannelStatusEnabled,
		Key:     "test-kling-45-key",
		BaseURL: &klingBase,
		Group:   "default",
		Models:  constant.KlingV45PreviewVideoModel,
	}
	require.NoError(t, db.Create(ch).Error)

	futureExpiry := time.Now().Add(7 * 24 * time.Hour).UnixMilli()
	pastExpiry := time.Now().Add(-time.Hour).UnixMilli()
	makeDraftTask := func(taskID, res string, expiresAt int64, dur string) *model.Task {
		tObj := &model.Task{
			TaskID:    taskID,
			UserId:    42,
			ChannelId: ch.Id,
			Status:    model.TaskStatusSuccess,
			Properties: model.Properties{
				OriginModelName:   constant.KlingV45PreviewVideoModel,
				UpstreamModelName: constant.KlingV45PreviewVideoModel,
			},
			PrivateData: model.TaskPrivateData{
				UpstreamTaskID: "upstream_task_" + taskID,
				BillingContext: &model.TaskBillingContext{
					OriginModelName:    constant.KlingV45PreviewVideoModel,
					VideoSecondBilling: map[string]any{"resolution": res},
				},
			},
			Data: []byte(`{"code":0,"data":[{"id":"upstream_task_` + taskID + `","status":"succeeded","outputs":[{"type":"video","id":"draft_out_` + taskID + `","url":"https://v4-fdl.kechuangai.com/v.mp4","duration":"` + dur + `","expires_at":` + strconv.FormatInt(expiresAt, 10) + `}],"usage":{"output_duration":"` + dur + `"}}]}`),
		}
		require.NoError(t, db.Create(tObj).Error)
		return tObj
	}

	makeDraftTask("task_k45_valid_480", "480p", futureExpiry, "38")
	makeDraftTask("task_k45_expired", "480p", pastExpiry, "10")
	makeDraftTask("task_k45_1080p", "1080p", 0, "10")

	// 1. Valid 480p 38s draft resolves to outputs[0].id and duration 38
	c1, _ := gin.CreateTestContext(httptest.NewRecorder())
	c1.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"task_k45_valid_480","resolution":"1080p"}`))
	c1.Request.Header.Set("Content-Type", "application/json")
	info1 := &relaycommon.RelayInfo{UserId: 42, OriginModelName: constant.KlingV45PreviewVideoModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	require.Nil(t, ResolveOriginTask(c1, info1))
	require.Equal(t, "draft_out_task_k45_valid_480", c1.GetString("resolved_draft_task_id"))
	require.Equal(t, 38, c1.GetInt("draft_origin_duration_seconds"))
	lockedCh, ok := info1.LockedChannel.(*model.Channel)
	require.True(t, ok)
	require.Equal(t, ch.Id, lockedCh.Id)

	// 2. Expired 480p draft is rejected pre-charge
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"task_k45_expired","resolution":"1080p"}`))
	c2.Request.Header.Set("Content-Type", "application/json")
	info2 := &relaycommon.RelayInfo{UserId: 42, OriginModelName: constant.KlingV45PreviewVideoModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	err2 := ResolveOriginTask(c2, info2)
	require.NotNil(t, err2)
	require.Equal(t, http.StatusBadRequest, err2.StatusCode)
	require.Contains(t, err2.Message, "14 天")

	// 3. Non-480p (1080p) origin task is rejected pre-charge
	c3, _ := gin.CreateTestContext(httptest.NewRecorder())
	c3.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"task_k45_1080p","resolution":"1080p"}`))
	c3.Request.Header.Set("Content-Type", "application/json")
	info3 := &relaycommon.RelayInfo{UserId: 42, OriginModelName: constant.KlingV45PreviewVideoModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	err3 := ResolveOriginTask(c3, info3)
	require.NotNil(t, err3)
	require.Equal(t, http.StatusBadRequest, err3.StatusCode)
	require.Contains(t, err3.Message, "480p")

	// 4. Unowned raw upstream draft_id is rejected (prevents cross-tenant draft hijacking)
	c4, _ := gin.CreateTestContext(httptest.NewRecorder())
	c4.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"959936926239691806","resolution":"1080p"}`))
	c4.Request.Header.Set("Content-Type", "application/json")
	info4 := &relaycommon.RelayInfo{UserId: 99, OriginModelName: constant.KlingV45PreviewVideoModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	err4 := ResolveOriginTask(c4, info4)
	require.NotNil(t, err4)
	require.Equal(t, http.StatusBadRequest, err4.StatusCode)
	require.Equal(t, "task_not_exist", err4.Code)

	// 5. Invalid unrelated Seedance field ("seed":"x") MUST NOT bypass draft_task_id ownership check
	c5, _ := gin.CreateTestContext(httptest.NewRecorder())
	c5.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"draft_out_task_k45_valid_480","seed":"x","resolution":"1080p"}`))
	c5.Request.Header.Set("Content-Type", "application/json")
	info5 := &relaycommon.RelayInfo{UserId: 99, OriginModelName: constant.KlingV45PreviewVideoModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	err5 := ResolveOriginTask(c5, info5)
	require.NotNil(t, err5)
	require.Equal(t, http.StatusBadRequest, err5.StatusCode)
	require.Equal(t, "task_not_exist", err5.Code)
	require.Empty(t, c5.GetString("resolved_draft_task_id"))
}

func TestKlingV45PinnedDraftSkips1303CredentialFailover(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.VideoPoll{}, &model.VideoPollChannel{}))

	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path+"|"+r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":1303,"message":"parallel task over resource pack limit"}`))
	}))
	defer srv.Close()

	baseURL := srv.URL
	ch := &model.Channel{
		Id:      202,
		Type:    constant.ChannelTypeKlingV4,
		Status:  common.ChannelStatusEnabled,
		Name:    "kling-v45-multi",
		Key:     "key-primary\nkey-sibling",
		BaseURL: &baseURL,
		Models:  constant.KlingV45PreviewVideoModel,
		Group:   "default",
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
		},
	}
	require.NoError(t, db.Create(ch).Error)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 1000000).Error)

	task := &model.Task{
		TaskID:    "task_kling45_draft_pinned",
		UserId:    1,
		ChannelId: ch.Id,
		Platform:  constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeKlingV4)),
		Action:    constant.TaskActionGenerate,
		Status:    model.TaskStatusSubmitting,
		Quota:     500000,
		PrivateData: model.TaskPrivateData{
			Key:                   "key-primary",
			CredentialFingerprint: model.ChannelCredentialFingerprint("key-primary"),
			VideoSubmissionID:     "sub_kling45_1",
			VideoSubmitAttempt:    1,
			WalletMarket:          model.WalletMarketDomestic,
			OriginalReservedQuota: 500000,
		},
		Properties: model.Properties{OriginModelName: constant.KlingV45PreviewVideoModel},
	}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID:        "sub_kling45_1",
		UserID:    1,
		ChannelID: ch.Id,
		TaskID:    task.ID,
	}).Error)
	plan := &model.VideoSubmitPlan{
		TaskID:                task.ID,
		SubmissionID:          "sub_kling45_1",
		Platform:              strconv.Itoa(constant.ChannelTypeKlingV4),
		UserID:                1,
		ChannelID:             ch.Id,
		ChannelKeyIndex:       0,
		CredentialFingerprint: model.ChannelCredentialFingerprint("key-primary"),
		ModelName:             constant.KlingV45PreviewVideoModel,
		UpstreamModelName:     constant.KlingV45PreviewVideoModel,
		OriginTaskID:          "task_origin_480p_draft",
		RoutingGroup:          "default",
		Market:                model.WalletMarketDomestic,
		RequestID:             "req_kling45_pin_1",
		RequestPath:           "/v1/videos",
		RequestMethod:         http.MethodPost,
		ContentType:           "application/json",
		Payload:               []byte(`{"draft_id":"959936926239691806","settings":{"resolution":"1080p"}}`),
	}
	require.NoError(t, db.Create(plan).Error)

	dispatchReservedVideoSubmit(context.Background(), plan, task)

	mu.Lock()
	gotCalls := append([]string(nil), calls...)
	mu.Unlock()
	require.Equal(t, []string{
		"/draft-to-video/kling-4.5-preview|Bearer key-primary",
	}, gotCalls, "pinned draft_to_final must never rotate to sibling credential on 429")
}

func TestVODKling45PreviewDraftResolutionAndDurationExtraction(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	vodBase := "https://vod.tencentcloudapi.com"
	vodMap := `{"kling-4.5-preview":"vod/Kling/4.5-preview"}`
	ch := &model.Channel{
		Id:           203,
		Type:         constant.ChannelTypeTencent,
		Status:       common.ChannelStatusEnabled,
		Key:          "vod|1500044236|sid|skey",
		BaseURL:      &vodBase,
		Group:        "default",
		Models:       constant.KlingV45PreviewVideoModel,
		ModelMapping: &vodMap,
	}
	require.NoError(t, db.Create(ch).Error)

	nowSec := time.Now().Unix()
	makeVODDraftTask := func(taskID, upstreamID, res string, finishTime int64, data string) {
		tObj := &model.Task{
			TaskID:     taskID,
			UserId:     42,
			ChannelId:  ch.Id,
			Platform:   constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTencent)),
			Status:     model.TaskStatusSuccess,
			FinishTime: finishTime,
			CreatedAt:  finishTime,
			Properties: model.Properties{
				OriginModelName:   constant.KlingV45PreviewVideoModel,
				UpstreamModelName: common.VODKling45PreviewUpstreamModel,
			},
			PrivateData: model.TaskPrivateData{
				UpstreamTaskID: upstreamID,
				BillingContext: &model.TaskBillingContext{
					OriginModelName:    constant.KlingV45PreviewVideoModel,
					VideoSecondBilling: map[string]any{"resolution": res},
				},
			},
			Data: []byte(data),
		}
		require.NoError(t, db.Create(tObj).Error)
	}

	makeVODDraftTask("task_vod45_valid_40s", "1500044236-AigcVideoTask-valid40", "480p", nowSec-3600,
		`{"Response":{"AigcVideoTask":{"TaskId":"1500044236-AigcVideoTask-valid40","Status":"FINISH","Input":{"ModelName":"Kling","ModelVersion":"4.5-preview","OutputConfig":{"Resolution":"480P"}},"Output":{"FileInfos":[{"FileUrl":"https://store.vod-qcloud.com/d.mp4","MetaData":{"VideoDuration":40.04}}],"Usage":{"TotalSeconds":40,"OutputSeconds":40}}}}}`)
	makeVODDraftTask("task_vod45_meta_dur", "1500044236-AigcVideoTask-metadur", "480p", nowSec-3600,
		`{"Response":{"AigcVideoTask":{"TaskId":"1500044236-AigcVideoTask-metadur","Status":"FINISH","Input":{"ModelName":"Kling","ModelVersion":"4.5-preview","OutputConfig":{"Resolution":"480P"}},"Output":{"FileInfos":[{"FileUrl":"https://store.vod-qcloud.com/m.mp4","MetaData":{"VideoDuration":41.04}}]}}}}`)
	makeVODDraftTask("task_vod45_input_dur", "1500044236-AigcVideoTask-inputdur", "480p", nowSec-3600,
		`{"Response":{"AigcVideoTask":{"TaskId":"1500044236-AigcVideoTask-inputdur","Status":"FINISH","Input":{"ModelName":"Kling","ModelVersion":"4.5-preview","OutputConfig":{"Resolution":"480P","Duration":18}}}}}`)
	makeVODDraftTask("task_vod45_1080p", "1500044236-AigcVideoTask-1080p", "1080p", nowSec-3600,
		`{"Response":{"AigcVideoTask":{"TaskId":"1500044236-AigcVideoTask-1080p","Status":"FINISH"}}}`)
	makeVODDraftTask("task_vod45_expired", "1500044236-AigcVideoTask-exp", "480p", nowSec-(15*24*3600),
		`{"Response":{"AigcVideoTask":{"TaskId":"1500044236-AigcVideoTask-exp","Status":"FINISH"}}}`)
	makeVODDraftTask("task_vod45_no_upstream", "", "480p", nowSec-3600,
		`{"Response":{"AigcVideoTask":{"TaskId":"missing","Status":"FINISH"}}}`)

	// 1. Valid VOD 480p 40s draft resolves UpstreamTaskID, duration 40, and locks VOD channel
	c1, _ := gin.CreateTestContext(httptest.NewRecorder())
	c1.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"task_vod45_valid_40s","resolution":"1080p"}`))
	c1.Request.Header.Set("Content-Type", "application/json")
	info1 := &relaycommon.RelayInfo{UserId: 42, OriginModelName: constant.KlingV45PreviewVideoModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	require.Nil(t, ResolveOriginTask(c1, info1))
	require.Equal(t, "1500044236-AigcVideoTask-valid40", c1.GetString("resolved_draft_task_id"))
	require.Equal(t, 40, c1.GetInt("draft_origin_duration_seconds"))
	lockedCh, ok := info1.LockedChannel.(*model.Channel)
	require.True(t, ok)
	require.Equal(t, ch.Id, lockedCh.Id)

	// 1b. MetaData.VideoDuration fallback rounds cleanly (41.04 -> 41)
	cMeta, _ := gin.CreateTestContext(httptest.NewRecorder())
	cMeta.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"task_vod45_meta_dur","resolution":"1080p"}`))
	cMeta.Request.Header.Set("Content-Type", "application/json")
	infoMeta := &relaycommon.RelayInfo{UserId: 42, OriginModelName: constant.KlingV45PreviewVideoModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	require.Nil(t, ResolveOriginTask(cMeta, infoMeta))
	require.Equal(t, 41, cMeta.GetInt("draft_origin_duration_seconds"))

	// 1c. Input.OutputConfig.Duration fallback resolves configured duration (18s) when Usage/MetaData are absent
	cInputDur, _ := gin.CreateTestContext(httptest.NewRecorder())
	cInputDur.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"task_vod45_input_dur","resolution":"1080p"}`))
	cInputDur.Request.Header.Set("Content-Type", "application/json")
	infoInputDur := &relaycommon.RelayInfo{UserId: 42, OriginModelName: constant.KlingV45PreviewVideoModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	require.Nil(t, ResolveOriginTask(cInputDur, infoInputDur))
	require.Equal(t, 18, cInputDur.GetInt("draft_origin_duration_seconds"))

	// 2. Reject 1080p non-draft, expired >14d, and missing UpstreamTaskID
	for _, tc := range []struct {
		id   string
		want string
	}{
		{"task_vod45_1080p", "480p"},
		{"task_vod45_expired", "14 天"},
		{"task_vod45_no_upstream", "draft_id"},
	} {
		cBad, _ := gin.CreateTestContext(httptest.NewRecorder())
		cBad.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"`+tc.id+`","resolution":"1080p"}`))
		cBad.Request.Header.Set("Content-Type", "application/json")
		infoBad := &relaycommon.RelayInfo{UserId: 42, OriginModelName: constant.KlingV45PreviewVideoModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
		errBad := ResolveOriginTask(cBad, infoBad)
		require.NotNil(t, errBad, tc.id)
		require.Equal(t, http.StatusBadRequest, errBad.StatusCode)
		require.Contains(t, errBad.Message, tc.want)
	}
}
