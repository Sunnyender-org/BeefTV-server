package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOnlineExperienceImageExecutorSupportsType1GenerateAndEdit(t *testing.T) {
	service.InitHttpClient()
	promptSecret := "PRIVATE_EXECUTOR_PROMPT_98fda3"
	providerSecret := "ONLINE_EXECUTOR_PROVIDER_SECRET_64ac21"
	var captured bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultWriter
	previousErrorWriter := gin.DefaultErrorWriter
	gin.DefaultWriter = io.MultiWriter(previousWriter, &captured)
	gin.DefaultErrorWriter = io.MultiWriter(previousErrorWriter, &captured)
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = previousWriter
		gin.DefaultErrorWriter = previousErrorWriter
		common.LogWriterMu.Unlock()
	})
	imageBytes := onlineImageExecutorPNG(t)
	one := uint(1)
	tests := []struct {
		name        string
		channelType int
		operation   string
	}{
		{name: "type 1 generate", channelType: constant.ChannelTypeOpenAI, operation: constant.GptImageActionGenerate},
		{name: "type 1 edit", channelType: constant.ChannelTypeOpenAI, operation: constant.GptImageActionEdit},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var expectedType1GenerateFields map[string]string
			if test.operation == constant.GptImageActionGenerate {
				expectedType1GenerateFields = map[string]string{
					"size":          "1024x1024",
					"quality":       "low",
					"output_format": "png",
				}
			}
			server, generationCalls := newOnlineImageExecutorUpstream(
				t, test.channelType, test.operation, imageBytes, expectedType1GenerateFields,
			)
			baseURL := server.URL
			key := "sk-online-executor-test-" + providerSecret
			channel := &model.Channel{
				Id:      8800 + test.channelType,
				Type:    test.channelType,
				Name:    test.name,
				Key:     key,
				Models:  "gpt-image-2",
				Group:   "member",
				Status:  common.ChannelStatusEnabled,
				BaseURL: &baseURL,
			}
			request := dto.OnlineExperienceTaskSubmitRequest{
				Operation: test.operation,
				Model:     "gpt-image-2",
				Prompt:    promptSecret,
				N:         &one,
			}
			if test.operation == constant.GptImageActionGenerate {
				size := "1024x1024"
				quality := "low"
				outputFormat := "png"
				request.Size = &size
				request.Quality = &quality
				request.OutputFormat = &outputFormat
			}
			if test.operation == constant.GptImageActionEdit {
				background := "transparent"
				outputFormat := "png"
				outputCompression := 0
				inputFidelity := "high"
				watermark := false
				request.Background = &background
				request.OutputFormat = &outputFormat
				request.OutputCompression = &outputCompression
				request.InputFidelity = &inputFidelity
				request.Watermark = &watermark
			}
			input := service.OnlineExperienceImageExecutionInput{
				TaskID:       "task_executor_" + strings.ReplaceAll(test.name, " ", "_"),
				UserID:       71,
				Operation:    test.operation,
				Model:        "gpt-image-2",
				RoutingGroup: "member",
				Request:      request,
				Channel:      channel,
			}
			if test.operation == constant.GptImageActionEdit {
				input.Source = &service.OnlineExperienceImageSource{
					Bytes:    imageBytes,
					MimeType: "image/png",
					Filename: "source.png",
				}
			}

			result, apiErr := ExecuteOnlineExperienceImage(context.Background(), input)
			require.Nil(t, apiErr)
			require.Equal(t, imageBytes, result.Bytes)
			require.Equal(t, "image/png", result.MimeType)
			require.Equal(t, 7, result.Usage.PromptTokens)
			require.Equal(t, 3, result.Usage.CompletionTokens)
			require.Equal(t, 2, result.Usage.PromptTokensDetails.ImageTokens)
			require.Equal(t, 5, result.Usage.PromptTokensDetails.TextTokens)
			require.Equal(t, int64(1), generationCalls.Load(), "an executing task may send one generation request only")
		})
	}
	require.NotContains(t, captured.String(), promptSecret)
	require.NotContains(t, captured.String(), providerSecret)
}

func TestOnlineExperienceImageExecutorForwardsTwoReferenceImages(t *testing.T) {
	service.InitHttpClient()
	first := onlineImageExecutorPNG(t)
	second := append([]byte(nil), first...)
	second[len(second)-1] ^= 0xff
	one := uint(1)
	background := "transparent"
	outputFormat := "png"
	outputCompression := 0
	inputFidelity := "high"
	watermark := false
	request := dto.OnlineExperienceTaskSubmitRequest{
		Operation:         constant.GptImageActionEdit,
		Model:             "gpt-image-2",
		Prompt:            "two refs",
		N:                 &one,
		Background:        &background,
		OutputFormat:      &outputFormat,
		OutputCompression: &outputCompression,
		InputFidelity:     &inputFidelity,
		Watermark:         &watermark,
	}
	sources := []service.OnlineExperienceImageSource{
		{Bytes: first, MimeType: "image/png", Filename: "one.png"},
		{Bytes: second, MimeType: "image/png", Filename: "two.png"},
	}

	t.Run("type1 multipart image array", func(t *testing.T) {
		var fileCount int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "/v1/images/edits", r.URL.Path)
			require.NoError(t, r.ParseMultipartForm(4<<20))
			files := r.MultipartForm.File["image[]"]
			if len(files) == 0 {
				files = r.MultipartForm.File["image"]
			}
			fileCount = len(files)
			encoded := base64.StdEncoding.EncodeToString(first)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"created":1,"data":[{"b64_json":"` + encoded + `"}],"usage":{"input_tokens":7,"output_tokens":3,"input_tokens_details":{"image_tokens":2,"text_tokens":5}}}`))
		}))
		t.Cleanup(server.Close)
		baseURL := server.URL
		result, apiErr := ExecuteOnlineExperienceImage(context.Background(), service.OnlineExperienceImageExecutionInput{
			TaskID: "task_two_refs_type1", UserID: 71, Operation: constant.GptImageActionEdit,
			Model: "gpt-image-2", RoutingGroup: "member", Request: request, Sources: sources,
			Channel: &model.Channel{Id: 9101, Type: constant.ChannelTypeOpenAI, Name: "two-refs", Key: "sk-online-executor-test-two", Models: "gpt-image-2", Group: "member", Status: common.ChannelStatusEnabled, BaseURL: &baseURL},
		})
		require.Nil(t, apiErr)
		require.Equal(t, first, result.Bytes)
		require.Equal(t, 2, fileCount)
	})
}

func TestOnlineExperienceImageExecutorDoesNotExposeRawUpstreamBody(t *testing.T) {
	service.InitHttpClient()
	secret := "UPSTREAM_BODY_SECRET_39f801"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>" + secret + "</html>"))
	}))
	t.Cleanup(server.Close)
	baseURL := server.URL
	one := uint(1)
	result, apiErr := ExecuteOnlineExperienceImage(context.Background(), service.OnlineExperienceImageExecutionInput{
		TaskID:       "task_executor_redaction",
		UserID:       71,
		Operation:    constant.GptImageActionGenerate,
		Model:        "gpt-image-2",
		RoutingGroup: "member",
		Request: dto.OnlineExperienceTaskSubmitRequest{
			Operation: constant.GptImageActionGenerate,
			Model:     "gpt-image-2",
			Prompt:    "private prompt",
			N:         &one,
		},
		Channel: &model.Channel{
			Id:      8899,
			Type:    constant.ChannelTypeOpenAI,
			Name:    "redaction",
			Key:     "sk-redaction",
			Models:  "gpt-image-2",
			Group:   "member",
			Status:  common.ChannelStatusEnabled,
			BaseURL: &baseURL,
		},
	})
	require.Empty(t, result.Bytes)
	require.NotNil(t, apiErr)
	require.NotContains(t, apiErr.Error(), secret)
	require.NotContains(t, apiErr.Error(), "<html>")
}

func TestOnlineExperienceImageExecutorCarriesMultiKeyAttemptMetadataBeforeSend(t *testing.T) {
	one := uint(1)
	invalidMapping := "{not-json"
	_, apiErr := ExecuteOnlineExperienceImage(context.Background(), service.OnlineExperienceImageExecutionInput{
		TaskID:       "task_executor_multikey_metadata",
		UserID:       71,
		Operation:    constant.GptImageActionGenerate,
		Model:        "gpt-image-2",
		RoutingGroup: "member",
		Request: dto.OnlineExperienceTaskSubmitRequest{
			Operation: constant.GptImageActionGenerate,
			Model:     "gpt-image-2",
			Prompt:    "private prompt",
			N:         &one,
		},
		Channel: &model.Channel{
			Id:           8897,
			Type:         constant.ChannelTypeOpenAI,
			Name:         "type1-multikey-config",
			Key:          "sk-key-0\nsk-key-1",
			Models:       "gpt-image-2",
			Group:        "member",
			Status:       common.ChannelStatusEnabled,
			ModelMapping: &invalidMapping,
			ChannelInfo: model.ChannelInfo{
				IsMultiKey:         true,
				MultiKeySize:       2,
				MultiKeyStatusList: map[int]int{0: common.ChannelStatusAutoDisabled},
			},
		},
	})
	require.NotNil(t, apiErr)
	var attempt *service.OnlineExperienceChannelAttemptError
	require.ErrorAs(t, apiErr, &attempt)
	require.True(t, attempt.HasChannelKeyIndex)
	require.Equal(t, 1, attempt.ChannelKeyIndex)
	var safeRetry *service.OnlineExperienceSafeChannelRetryError
	require.ErrorAs(t, apiErr, &safeRetry)
	require.Equal(t, 1, safeRetry.ChannelKeyIndex)
}

func TestOnlineExperienceType1InvalidProxyIsSafePreSendFallback(t *testing.T) {
	service.InitHttpClient()
	imageBytes := onlineImageExecutorPNG(t)
	healthyServer, healthyCalls := newOnlineImageExecutorUpstream(t, constant.ChannelTypeOpenAI, constant.GptImageActionGenerate, imageBytes)
	var badUpstreamCalls atomic.Int64
	badServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		badUpstreamCalls.Add(1)
		http.Error(w, "must not be reached", http.StatusInternalServerError)
	}))
	t.Cleanup(badServer.Close)
	db := setupOnlineImageRelayWorkerDB(t)
	const userID = 74
	require.NoError(t, db.Create(&model.User{Id: userID, Username: "type1-proxy-user", Password: "password", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "member", Quota: 1000}).Error)
	autoBan := 1
	badURL := badServer.URL
	healthyURL := healthyServer.URL
	badChannel := model.Channel{Id: 8961, Type: constant.ChannelTypeOpenAI, Name: "type1-invalid-proxy", Key: "sk-bad-proxy", Models: "gpt-image-2", Group: "member", Status: common.ChannelStatusEnabled, BaseURL: &badURL, AutoBan: &autoBan}
	badChannel.SetSetting(dto.ChannelSettings{Proxy: "invalid://proxy", OnlineImageOperations: []string{constant.GptImageActionGenerate}})
	healthyChannel := model.Channel{Id: 8962, Type: constant.ChannelTypeOpenAI, Name: "type1-proxy-fallback", Key: "sk-online-executor-test-proxy-fallback", Models: "gpt-image-2", Group: "member", Status: common.ChannelStatusEnabled, BaseURL: &healthyURL, AutoBan: &autoBan}
	healthyChannel.SetSetting(dto.ChannelSettings{OnlineImageOperations: []string{constant.GptImageActionGenerate}})
	seedOnlineImageRelayChannel(t, db, &badChannel, 100)
	seedOnlineImageRelayChannel(t, db, &healthyChannel, 90)
	seedOnlineImageRelayTask(t, db, userID, "task_type1_invalid_proxy")
	worker := &service.OnlineExperienceTaskWorker{WorkerID: "type1-invalid-proxy-worker", LeaseDuration: time.Minute, ObjectStore: service.NewLocalObjectStore(t.TempDir()), Executor: ExecuteOnlineExperienceImage}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Zero(t, badUpstreamCalls.Load())
	require.Zero(t, healthyCalls.Load())
	var waiting model.OnlineTaskOperation
	require.NoError(t, db.Where("task_id = ?", "task_type1_invalid_proxy").First(&waiting).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseReady, waiting.DispatchPhase)
	require.Contains(t, waiting.ChannelExclusionsJSON, "8961")

	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.EqualValues(t, 1, healthyCalls.Load())
	var task model.Task
	require.NoError(t, db.Where("task_id = ?", "task_type1_invalid_proxy").First(&task).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), task.Status)
}

func TestOnlineExperienceType1AmbiguousTransportFailsTaskButCoolsChannelForNextTask(t *testing.T) {
	service.InitHttpClient()
	imageBytes := onlineImageExecutorPNG(t)
	healthyServer, healthyCalls := newOnlineImageExecutorUpstream(t, constant.ChannelTypeOpenAI, constant.GptImageActionGenerate, imageBytes)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	refusedURL := "http://" + listener.Addr().String()
	require.NoError(t, listener.Close())
	db := setupOnlineImageRelayWorkerDB(t)
	const userID = 75
	require.NoError(t, db.Create(&model.User{Id: userID, Username: "type1-transport-user", Password: "password", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "member", Quota: 1000}).Error)
	autoBan := 1
	healthyURL := healthyServer.URL
	badChannel := model.Channel{Id: 8971, Type: constant.ChannelTypeOpenAI, Name: "type1-refused", Key: "sk-refused", Models: "gpt-image-2", Group: "member", Status: common.ChannelStatusEnabled, BaseURL: &refusedURL, AutoBan: &autoBan}
	badChannel.SetSetting(dto.ChannelSettings{OnlineImageOperations: []string{constant.GptImageActionGenerate}})
	healthyChannel := model.Channel{Id: 8972, Type: constant.ChannelTypeOpenAI, Name: "type1-transport-fallback", Key: "sk-online-executor-test-transport-fallback", Models: "gpt-image-2", Group: "member", Status: common.ChannelStatusEnabled, BaseURL: &healthyURL, AutoBan: &autoBan}
	healthyChannel.SetSetting(dto.ChannelSettings{OnlineImageOperations: []string{constant.GptImageActionGenerate}})
	seedOnlineImageRelayChannel(t, db, &badChannel, 100)
	seedOnlineImageRelayChannel(t, db, &healthyChannel, 90)
	seedOnlineImageRelayTask(t, db, userID, "task_type1_transport_first")
	store := service.NewLocalObjectStore(t.TempDir())
	worker := &service.OnlineExperienceTaskWorker{WorkerID: "type1-transport-worker", LeaseDuration: time.Minute, ObjectStore: store, Executor: ExecuteOnlineExperienceImage}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Zero(t, healthyCalls.Load(), "ambiguous transport outcome must never replay the same task")
	var firstTask model.Task
	require.NoError(t, db.Where("task_id = ?", "task_type1_transport_first").First(&firstTask).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), firstTask.Status)
	require.NotContains(t, firstTask.FailReason, refusedURL)
	var firstOperation model.OnlineTaskOperation
	require.NoError(t, db.Where("task_id = ?", "task_type1_transport_first").First(&firstOperation).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, firstOperation.DispatchPhase)
	var cooled model.Channel
	require.NoError(t, db.First(&cooled, 8971).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, cooled.Status)
	require.Greater(t, cooled.CooldownUntil, common.GetTimestamp())
	var cooledAbility model.Ability
	require.NoError(t, db.Where("channel_id = ?", 8971).First(&cooledAbility).Error)
	require.False(t, cooledAbility.Enabled)

	seedOnlineImageRelayTask(t, db, userID, "task_type1_transport_next")
	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.EqualValues(t, 1, healthyCalls.Load())
	var nextTask model.Task
	require.NoError(t, db.Where("task_id = ?", "task_type1_transport_next").First(&nextTask).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), nextTask.Status)
}

func seedOnlineImageRelayChannel(t *testing.T, db *gorm.DB, channel *model.Channel, priority int64) {
	t.Helper()
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "member", Model: "gpt-image-2", ChannelId: channel.Id, Enabled: true, Priority: &priority}).Error)
}

func seedOnlineImageRelayTask(t *testing.T, db *gorm.DB, userID int, taskID string) string {
	t.Helper()
	now := common.GetTimestamp()
	artifactID := "art_" + taskID
	storageKey, err := service.BuildArtifactStorageKey(userID, artifactID, "result")
	require.NoError(t, err)
	group := "member"
	one := uint(1)
	request := dto.OnlineExperienceTaskSubmitRequest{Operation: constant.GptImageActionGenerate, Model: "gpt-image-2", Group: &group, Prompt: "private prompt", N: &one}
	payload, err := common.Marshal(request)
	require.NoError(t, err)
	pricing, err := common.Marshal(service.OnlineExperienceTaskPricingSnapshot{})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.OnlineTaskOperation{
		UserId: userID, TaskID: taskID, ArtifactPublicID: artifactID,
		IdempotencyKeyHash: common.Sha256([]byte("idem:" + taskID)), RequestHash: common.Sha256([]byte("request:" + taskID)),
		Operation: constant.GptImageActionGenerate, Model: "gpt-image-2", RoutingGroup: "member",
		DispatchPhase: model.OnlineTaskDispatchPhaseReady, AvailableAt: now - 1, MaxClaims: 3,
	}).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: taskID, Platform: constant.TaskPlatformOnlineImage, UserId: userID, Group: "member", Action: constant.GptImageActionGenerate, Status: model.TaskStatusQueued, SubmitTime: now, Progress: "0%"}).Error)
	require.NoError(t, db.Create(&model.Artifact{PublicID: artifactID, UserId: userID, TaskID: taskID, Type: model.ArtifactTypeImage, MimeType: "image/png", Filename: artifactID + ".png", StorageKey: storageKey, Status: model.ArtifactStatusUploading}).Error)
	require.NoError(t, db.Create(&model.OnlineTaskPayload{TaskID: taskID, UserId: userID, SchemaVersion: 1, PayloadJSON: string(payload)}).Error)
	require.NoError(t, db.Create(&model.OnlineTaskBillingLedger{TaskID: taskID, UserId: userID, State: model.OnlineTaskBillingStateReserved, FundingSource: model.OnlineTaskFundingSourceFree, PricingSnapshotJSON: string(pricing)}).Error)
	return artifactID
}

func setupOnlineImageRelayWorkerDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousMemoryCacheEnabled := common.MemoryCacheEnabled
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.AutomaticDisableChannelEnabled = true
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.VideoPoll{}, &model.VideoPollChannel{},
		&model.User{}, &model.Task{}, &model.Artifact{},
		&model.OnlineTaskOperation{}, &model.OnlineTaskPayload{}, &model.OnlineTaskBillingLedger{},
		&model.Channel{}, &model.Ability{}, &model.Log{}, &model.Option{},
	))
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.MemoryCacheEnabled = previousMemoryCacheEnabled
		common.AutomaticDisableChannelEnabled = previousAutoDisable
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestOnlineExperienceImageExecutorAcceptsHTTPSURLResult(t *testing.T) {
	service.InitHttpClient()
	imageBytes := onlineImageExecutorPNG(t)
	signedURL := "https://images.example.test/result.png?sig=SIGNED_URL_SECRET_1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"created":1,"data":[{"url":"` + signedURL + `"}]}`))
	}))
	t.Cleanup(server.Close)
	baseURL := server.URL
	one := uint(1)
	for _, operation := range []string{constant.GptImageActionGenerate, constant.GptImageActionEdit} {
		t.Run(operation, func(t *testing.T) {
			downloaderCalls := atomic.Int32{}
			input := service.OnlineExperienceImageExecutionInput{
				TaskID:       "task_executor_https_url_" + operation,
				UserID:       71,
				Operation:    operation,
				Model:        "gpt-image-1",
				RoutingGroup: "member",
				Request: dto.OnlineExperienceTaskSubmitRequest{
					Operation: operation,
					Model:     "gpt-image-1",
					Prompt:    "safe url result",
					N:         &one,
				},
				Channel: &model.Channel{Id: 8910, Type: constant.ChannelTypeOpenAI, Key: "sk-test", Models: "gpt-image-1", Group: "member", Status: common.ChannelStatusEnabled, BaseURL: &baseURL},
			}
			if operation == constant.GptImageActionEdit {
				input.Source = &service.OnlineExperienceImageSource{Bytes: imageBytes, MimeType: "image/png", Filename: "source.png"}
			}

			result, apiErr := executeOnlineExperienceImage(context.Background(), input, func(_ context.Context, rawURL string) ([]byte, string, error) {
				downloaderCalls.Add(1)
				require.Equal(t, signedURL, rawURL)
				return imageBytes, "image/png", nil
			})
			require.Nil(t, apiErr)
			require.Equal(t, imageBytes, result.Bytes)
			require.Equal(t, "image/png", result.MimeType)
			require.EqualValues(t, 1, downloaderCalls.Load())
		})
	}
}

func TestOnlineExperienceImageHTTPSDownloaderRevalidatesSSRFRedirectAndBoundsResult(t *testing.T) {
	imageBytes := onlineImageExecutorPNG(t)
	signedSecret := "SIGNED_URL_SECRET_download_44"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/image":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(imageBytes)
		case "/redirect":
			http.Redirect(w, r, "https://127.0.0.1/private?sig="+signedSecret, http.StatusFound)
		case "/large":
			w.Header().Set("Content-Type", "image/png")
			_, _ = io.CopyN(w, zeroOnlineImageReader{}, service.MaxArtifactUploadFileSize+1)
		case "/text":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("not an image"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	serverTransport := server.Client().Transport.(*http.Transport)
	tlsConfig := serverTransport.TLSClientConfig.Clone()
	tlsConfig.InsecureSkipVerify = true // test-only dial remaps a public hostname to httptest TLS
	network := onlineImageResultNetwork{
		LookupIPAddr: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		DialContext: func(ctx context.Context, networkName string, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, networkName, server.Listener.Addr().String())
		},
		TLSClientConfig: tlsConfig,
	}

	data, mimeType, err := downloadOnlineImageResultURLWithNetwork(context.Background(), "https://images.example.test/image?sig="+signedSecret, network)
	require.NoError(t, err)
	require.Equal(t, imageBytes, data)
	require.Equal(t, "image/png", mimeType)

	for _, rawURL := range []string{
		"http://images.example.test/image?sig=" + signedSecret,
		"https://127.0.0.1/private?sig=" + signedSecret,
		"https://images.example.test/redirect?sig=" + signedSecret,
	} {
		_, _, err = downloadOnlineImageResultURLWithNetwork(context.Background(), rawURL, network)
		require.Error(t, err)
		require.NotContains(t, err.Error(), signedSecret)
		require.NotContains(t, err.Error(), rawURL)
	}

	_, _, err = downloadOnlineImageResultURLWithNetwork(context.Background(), "https://images.example.test/large?sig="+signedSecret, network)
	require.ErrorIs(t, err, errOnlineImageResultTooLarge)
	require.NotContains(t, err.Error(), signedSecret)

	_, _, err = downloadOnlineImageResultURLWithNetwork(context.Background(), "https://images.example.test/text?sig="+signedSecret, network)
	require.ErrorIs(t, err, errOnlineImageResultNotImage)
	require.NotContains(t, err.Error(), signedSecret)
}

type zeroOnlineImageReader struct{}

func (zeroOnlineImageReader) Read(buffer []byte) (int, error) {
	for index := range buffer {
		buffer[index] = 0
	}
	return len(buffer), nil
}

func newOnlineImageExecutorUpstream(
	t *testing.T,
	channelType int,
	operation string,
	imageBytes []byte,
	expectedType1GenerateFields ...map[string]string,
) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	encodedImage := base64.StdEncoding.EncodeToString(imageBytes)
	var generationCalls atomic.Int64
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if channelType != constant.ChannelTypeOpenAI {
			http.NotFound(w, r)
			return
		}
		wantPath := "/v1/images/generations"
		if operation == constant.GptImageActionEdit {
			wantPath = "/v1/images/edits"
			if err := r.ParseMultipartForm(4 << 20); err != nil || len(r.MultipartForm.File["image"]) != 1 {
				http.Error(w, "missing image", http.StatusBadRequest)
				return
			}
			if _, exists := r.MultipartForm.Value["response_format"]; exists {
				http.Error(w, "gpt image edit must omit response_format", http.StatusBadRequest)
				return
			}
			for field, want := range map[string]string{
				"n":                  "1",
				"background":         "transparent",
				"output_format":      "png",
				"output_compression": "0",
				"input_fidelity":     "high",
				"watermark":          "false",
			} {
				if got := r.FormValue(field); got != want {
					http.Error(w, "wrong edit field "+field, http.StatusBadRequest)
					return
				}
			}
		} else if contentType := r.Header.Get("Content-Type"); contentType != "application/json" {
			http.Error(w, "generation request must be JSON", http.StatusUnsupportedMediaType)
			return
		} else {
			var payload map[string]any
			if err := common.DecodeJson(r.Body, &payload); err != nil {
				http.Error(w, "invalid generation JSON", http.StatusBadRequest)
				return
			}
			if _, exists := payload["response_format"]; exists {
				http.Error(w, "gpt image generation must omit response_format", http.StatusBadRequest)
				return
			}
			if len(expectedType1GenerateFields) > 0 && expectedType1GenerateFields[0] != nil {
				if _, exists := payload["stream"]; exists {
					http.Error(w, "image generation must omit stream", http.StatusBadRequest)
					return
				}
				if got, _ := payload["n"].(float64); got != 1 {
					http.Error(w, "wrong generation field n", http.StatusBadRequest)
					return
				}
				for field, want := range expectedType1GenerateFields[0] {
					if got, _ := payload[field].(string); got != want {
						http.Error(w, "wrong generation field "+field, http.StatusBadRequest)
						return
					}
				}
			}
		}
		if r.URL.Path != wantPath || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer sk-online-executor-test-") {
			http.Error(w, "bad openai execution request", http.StatusBadRequest)
			return
		}
		generationCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"created":1,"data":[{"b64_json":"` + encodedImage + `"}],"usage":{"input_tokens":7,"output_tokens":3,"input_tokens_details":{"image_tokens":2,"text_tokens":5}}}`))
	})

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server, &generationCalls
}

func onlineImageExecutorPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	img.Set(1, 0, color.RGBA{G: 255, A: 255})
	img.Set(0, 1, color.RGBA{B: 255, A: 255})
	img.Set(1, 1, color.RGBA{R: 255, G: 255, A: 255})
	var buffer bytes.Buffer
	require.NoError(t, png.Encode(&buffer, img))
	return buffer.Bytes()
}

func TestOnlineExperienceTencentCapacityRetriesHealthyChannelAndSettlesOnce(t *testing.T) {
	oldDisable := operation_setting.AutomaticDisableStatusCodesToString()
	require.NoError(t, operation_setting.AutomaticDisableStatusCodesFromString("401,503"))
	t.Cleanup(func() { require.NoError(t, operation_setting.AutomaticDisableStatusCodesFromString(oldDisable)) })

	service.InitHttpClient()
	imageBytes := onlineImageExecutorPNG(t)
	healthyServer, healthyCalls := newOnlineImageExecutorUpstream(t, constant.ChannelTypeOpenAI, constant.GptImageActionGenerate, imageBytes)
	submits, polls := 0, 0
	failingServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-TC-Action") == "CreateAigcImageTask" {
			submits++
			_, _ = w.Write([]byte(`{"Response":{"TaskId":"capacity-task","RequestId":"create-id"}}`))
		} else {
			polls++
			_, _ = w.Write([]byte(`{"Response":{"RequestId":"poll-id","AigcImageTask":{"Status":"FINISH","ErrCode":70000,"ErrCodeExt":"RequestLimitExceeded","Message":"GenerateImage task reached the maximum concurrency."}}}`))
		}
	}))
	t.Cleanup(failingServer.Close)

	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousAutoDisable := common.AutomaticDisableChannelEnabled
	common.RedisEnabled = false
	common.AutomaticDisableChannelEnabled = true
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.VideoPoll{},
		&model.User{},
		&model.Task{},
		&model.Artifact{},
		&model.OnlineTaskOperation{},
		&model.OnlineTaskPayload{},
		&model.OnlineTaskBillingLedger{},
		&model.Channel{},
		&model.Ability{},
		&model.Log{},
		&model.Option{},
	))
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.AutomaticDisableChannelEnabled = previousAutoDisable
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	now := common.GetTimestamp()
	require.NoError(t, db.Create(&model.User{
		Id:       71,
		Username: "vodcapacity-worker-user",
		Password: "password",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		Group:    "member",
		Quota:    900,
	}).Error)
	autoBan := 1
	channels := []model.Channel{
		{Id: 8921, Type: constant.ChannelTypeTencent, Name: "vod-capacity", Key: "vod|123|fixture-id|fixture-secret", ModelMapping: common.GetPointer(`{"gpt-image-2":"vod/OG/image2"}`), Models: "gpt-image-2", Group: "member", Status: common.ChannelStatusEnabled, BaseURL: func() *string { value := failingServer.URL; return &value }(), AutoBan: &autoBan},
		{Id: 8922, Type: constant.ChannelTypeOpenAI, Name: "vodcapacity-healthy", Key: "sk-online-executor-test-healthy", Models: "gpt-image-2", Group: "member", Status: common.ChannelStatusEnabled, BaseURL: func() *string { value := healthyServer.URL; return &value }(), AutoBan: &autoBan},
	}
	channels[1].SetSetting(dto.ChannelSettings{OnlineImageOperations: []string{constant.GptImageActionGenerate}})
	for index := range channels {
		require.NoError(t, db.Create(&channels[index]).Error)
		priority := int64(100 - index*10)
		require.NoError(t, db.Create(&model.Ability{Group: "member", Model: "gpt-image-2", ChannelId: channels[index].Id, Enabled: true, Priority: &priority}).Error)
	}
	taskID := "task_vodcapacity_real_retry"
	artifactID := "art_vodcapacity_real_retry"
	storageKey, err := service.BuildArtifactStorageKey(71, artifactID, "result")
	require.NoError(t, err)
	requestGroup := "member"
	one := uint(1)
	request := dto.OnlineExperienceTaskSubmitRequest{Operation: constant.GptImageActionGenerate, Model: "gpt-image-2", Group: &requestGroup, Prompt: "private prompt", N: &one}
	payload, err := common.Marshal(request)
	require.NoError(t, err)
	pricing, err := common.Marshal(service.OnlineExperienceTaskPricingSnapshot{UsePrice: true, ModelPrice: 100, GroupRatio: 1, QuotaPerUnit: 1})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.OnlineTaskOperation{
		UserId: 71, TaskID: taskID, ArtifactPublicID: artifactID,
		IdempotencyKeyHash: strings.Repeat("a", 64), RequestHash: strings.Repeat("b", 64),
		Operation: constant.GptImageActionGenerate, Model: "gpt-image-2", RoutingGroup: "member",
		DispatchPhase: model.OnlineTaskDispatchPhaseReady, AvailableAt: now - 1, MaxClaims: 3,
	}).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: taskID, Platform: constant.TaskPlatformOnlineImage, UserId: 71, Group: "member", Quota: 100, Action: constant.GptImageActionGenerate, Status: model.TaskStatusQueued, SubmitTime: now, Progress: "0%"}).Error)
	require.NoError(t, db.Create(&model.Artifact{PublicID: artifactID, UserId: 71, TaskID: taskID, Type: model.ArtifactTypeImage, MimeType: "image/png", Filename: artifactID + ".png", StorageKey: storageKey, Status: model.ArtifactStatusUploading}).Error)
	require.NoError(t, db.Create(&model.OnlineTaskPayload{TaskID: taskID, UserId: 71, SchemaVersion: 1, PayloadJSON: string(payload)}).Error)
	require.NoError(t, db.Create(&model.OnlineTaskBillingLedger{TaskID: taskID, UserId: 71, State: model.OnlineTaskBillingStateReserved, FundingSource: model.OnlineTaskFundingSourceWallet, EstimatedQuota: 100, ReservedQuota: 100, WalletReserved: 100, PricingSnapshotJSON: string(pricing)}).Error)

	worker := &service.OnlineExperienceTaskWorker{
		WorkerID:      "vodcapacity-real-retry-worker",
		LeaseDuration: time.Minute,
		ObjectStore:   service.NewLocalObjectStore(t.TempDir()),
		Executor:      ExecuteOnlineExperienceImage,
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	var failedChannel model.Channel
	require.NoError(t, db.First(&failedChannel, 8921).Error)
	require.Equal(t, common.ChannelStatusEnabled, failedChannel.Status)
	require.Zero(t, failedChannel.CooldownUntil)
	var intermediate model.OnlineTaskOperation
	require.NoError(t, db.Where("task_id = ?", taskID).First(&intermediate).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseReady, intermediate.DispatchPhase)
	require.Contains(t, intermediate.ChannelExclusionsJSON, "8921")

	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.EqualValues(t, 1, healthyCalls.Load())
	var ledger model.OnlineTaskBillingLedger
	require.NoError(t, db.Where("task_id = ?", taskID).First(&ledger).Error)
	require.Equal(t, model.OnlineTaskBillingStateSettled, ledger.State)
	require.EqualValues(t, 100, ledger.ActualQuota)
	var artifact model.Artifact
	require.NoError(t, db.Where("public_id = ?", artifactID).First(&artifact).Error)
	require.Equal(t, model.ArtifactStatusReady, artifact.Status)
	require.Equal(t, 1, submits)
	require.Equal(t, 1, polls)
	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.False(t, worked)
	require.EqualValues(t, 1, healthyCalls.Load())
	var consumes int64
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&consumes).Error)
	require.EqualValues(t, 1, consumes)
}

func TestOnlineExperienceImageExecutorAdmissionStatusesSafeRetry(t *testing.T) {
	service.InitHttpClient()
	one := uint(1)
	for _, tc := range []struct {
		status    int
		safeRetry bool
	}{
		{http.StatusUnauthorized, true},
		{http.StatusPaymentRequired, true},
		{http.StatusForbidden, true},
		{http.StatusTooManyRequests, true},
		{http.StatusBadRequest, false},
		{http.StatusInternalServerError, false},
	} {
		t.Run(fmt.Sprintf("status_%d", tc.status), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"error":{"message":"upstream admission test"}}`)
			}))
			defer upstream.Close()
			baseURL := upstream.URL
			_, apiErr := ExecuteOnlineExperienceImage(context.Background(), service.OnlineExperienceImageExecutionInput{
				TaskID:       fmt.Sprintf("task_admission_%d", tc.status),
				UserID:       71,
				Operation:    constant.GptImageActionGenerate,
				Model:        "gpt-image-2",
				RoutingGroup: "member",
				Request: dto.OnlineExperienceTaskSubmitRequest{
					Operation: constant.GptImageActionGenerate,
					Model:     "gpt-image-2",
					Prompt:    "admission status check",
					N:         &one,
				},
				Channel: &model.Channel{
					Id:      8930 + tc.status,
					Type:    constant.ChannelTypeOpenAI,
					Name:    "admission-check",
					Key:     "sk-test",
					Models:  "gpt-image-2",
					Group:   "member",
					Status:  common.ChannelStatusEnabled,
					BaseURL: &baseURL,
				},
			})
			require.NotNil(t, apiErr)
			var safe *service.OnlineExperienceSafeChannelRetryError
			if tc.safeRetry {
				require.ErrorAs(t, apiErr, &safe)
			} else {
				require.False(t, errors.As(apiErr, &safe))
			}
		})
	}
}
