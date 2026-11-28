package service_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	fal "github.com/QuantumNous/new-api/relay/channel/task/fal"
	gemini "github.com/QuantumNous/new-api/relay/channel/task/gemini"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	vertex "github.com/QuantumNous/new-api/relay/channel/task/vertex"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Keep the actual provider parser while replacing only its read-only query
// transport. No credential acquisition or external provider request is needed.
type parserVideoContentAdaptor struct {
	service.TaskPollingAdaptor
	payload string
}

func (a *parserVideoContentAdaptor) FetchTaskWithContext(context.Context, string, string, map[string]any, string) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(a.payload))}, nil
}

func setupVideoContentParserTest(t *testing.T, channelType int, base string) *model.Task {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	oldDB, oldCache, oldAdaptor := model.DB, common.MemoryCacheEnabled, service.GetTaskAdaptorFunc
	model.DB, common.MemoryCacheEnabled = db, false
	t.Cleanup(func() {
		model.DB, common.MemoryCacheEnabled, service.GetTaskAdaptorFunc = oldDB, oldCache, oldAdaptor
		sql.Close()
	})
	require.NoError(t, db.Create(&model.Channel{Id: 97, Type: channelType, BaseURL: &base, Key: "rotated-key"}).Error)
	return &model.Task{TaskID: "task_actual_parser", ChannelId: 97, Platform: constant.TaskPlatform("parser-test"), Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{Key: "pinned-key", UpstreamTaskID: taskcommon.EncodeLocalTaskID("models/video/operations/owned")}}
}

func TestVideoContentActualFalInlineAndIdentity(t *testing.T) {
	task := setupVideoContentParserTest(t, constant.ChannelTypeFal, "https://queue.fal.run")
	task.PrivateData.UpstreamTaskID = "original-fal-request"
	for _, requestID := range []string{"original-fal-request", "another-fal-request"} {
		service.GetTaskAdaptorFunc = func(constant.TaskPlatform) service.TaskPollingAdaptor {
			return &parserVideoContentAdaptor{TaskPollingAdaptor: &fal.TaskAdaptor{}, payload: `{"request_id":"` + requestID + `","status":"COMPLETED","video":{"url":"data:video/mp4;base64,bXA0IQ==","content_type":"video/mp4"}}`}
		}
		response, err := service.OpenVideoTaskContent(context.Background(), task)
		if requestID != task.GetUpstreamTaskID() {
			require.Error(t, err, "another Fal request's inline video must not reach this task")
			continue
		}
		require.NoError(t, err)
		body, err := io.ReadAll(response.Body)
		require.NoError(t, response.Body.Close())
		require.NoError(t, err)
		require.Equal(t, "mp4!", string(body))
		require.Equal(t, "video/mp4", response.Header.Get("Content-Type"))
		require.EqualValues(t, 4, response.ContentLength)
	}
}

func TestVideoContentActualVertexInlineVariants(t *testing.T) {
	task := setupVideoContentParserTest(t, constant.ChannelTypeVertexAi, "https://vertex.example")
	for _, payload := range []string{
		`{"name":"models/video/operations/owned","done":true,"response":{"videos":[{"mimeType":"video/mp4","bytesBase64Encoded":"bXA0IQ=="}]}}`,
		`{"name":"models/video/operations/owned","done":true,"response":{"encoding":"mp4","bytesBase64Encoded":"bXA0IQ=="}}`,
		`{"name":"models/video/operations/owned","done":true,"response":{"encoding":"video/mp4","video":"bXA0IQ=="}}`,
	} {
		service.GetTaskAdaptorFunc = func(constant.TaskPlatform) service.TaskPollingAdaptor {
			return &parserVideoContentAdaptor{TaskPollingAdaptor: &vertex.TaskAdaptor{}, payload: payload}
		}
		response, err := service.OpenVideoTaskContent(context.Background(), task)
		require.NoError(t, err)
		body, err := io.ReadAll(response.Body)
		require.NoError(t, response.Body.Close())
		require.NoError(t, err)
		require.Equal(t, "mp4!", string(body))
		require.Equal(t, "video/mp4", response.Header.Get("Content-Type"))
		require.EqualValues(t, 4, response.ContentLength)
		service.GetTaskAdaptorFunc = func(constant.TaskPlatform) service.TaskPollingAdaptor {
			return &parserVideoContentAdaptor{TaskPollingAdaptor: &vertex.TaskAdaptor{}, payload: strings.ReplaceAll(payload, "operations/owned", "operations/other")}
		}
		_, err = service.OpenVideoTaskContent(context.Background(), task)
		require.Error(t, err, "another operation's inline video must not reach the owned task")
	}
	for _, payload := range []string{`{`, `null`, `{"done":true,"response":{"video":"@@@="}}`} {
		service.GetTaskAdaptorFunc = func(constant.TaskPlatform) service.TaskPollingAdaptor {
			return &parserVideoContentAdaptor{TaskPollingAdaptor: &vertex.TaskAdaptor{}, payload: payload}
		}
		response, err := service.OpenVideoTaskContent(context.Background(), task)
		if err == nil {
			_, err = io.ReadAll(response.Body)
			require.NoError(t, response.Body.Close())
		}
		require.Error(t, err)
	}
}

func TestVideoContentActualGeminiRemoteURIAndIdentity(t *testing.T) {
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		require.Equal(t, "pinned-key", r.Header.Get("x-goog-api-key"))
		w.Header().Set("Content-Type", "video/mp4")
		fmt.Fprint(w, "mp4!")
	}))
	defer server.Close()
	task := setupVideoContentParserTest(t, constant.ChannelTypeGemini, server.URL)
	settings := system_setting.GetFetchSetting()
	oldSettings := *settings
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	settings.AllowPrivateIp, settings.AllowedPorts = true, []string{u.Port()}
	t.Cleanup(func() { *settings = oldSettings })
	service.InitHttpClient()
	service.GetHttpClient().Transport.(*http.Transport).Proxy = nil
	payload := `{"name":"models/video/operations/owned","done":true,"response":{"generateVideoResponse":{"generatedVideos":[{"video":{"uri":"` + server.URL + `/video"}}]}}}`
	service.GetTaskAdaptorFunc = func(constant.TaskPlatform) service.TaskPollingAdaptor {
		return &parserVideoContentAdaptor{TaskPollingAdaptor: &gemini.TaskAdaptor{}, payload: payload}
	}
	response, err := service.OpenVideoTaskContent(context.Background(), task)
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, response.Body.Close())
	require.NoError(t, err)
	require.Equal(t, "mp4!", string(body))
	require.Equal(t, 1, hits)
	payload = strings.ReplaceAll(payload, "operations/owned", "operations/other")
	_, err = service.OpenVideoTaskContent(context.Background(), task)
	require.Error(t, err)
	require.Equal(t, 1, hits)
}
