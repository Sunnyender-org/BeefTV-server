package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestVideoContentSavedURLSurvivesQueryOutage(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprint(legacy), func(t *testing.T) {
			setupVideoContentDB(t)
			mediaCalls, queries := 0, 0
			cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mediaCalls++
				require.Empty(t, r.Header.Get("Authorization"))
				require.Empty(t, r.Header.Get("x-goog-api-key"))
				w.Header().Set("Content-Type", "video/mp4")
				_, _ = io.WriteString(w, "video-bytes")
			}))
			defer cdn.Close()
			allowVideoContentServers(t, cdn)
			task := seedVideoContentTask(t, constant.ChannelTypeDoubaoVideo, "https://provider.example")
			if legacy {
				task.FailReason = cdn.URL + "/result.mp4"
			} else {
				task.PrivateData.ResultURL = cdn.URL + "/result.mp4"
			}
			GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
				return &videoContentAdaptor{fetch: func(context.Context, string, string, map[string]any, string) (*http.Response, error) {
					queries++
					return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader("temporary outage"))}, nil
				}}
			}
			response, err := OpenVideoTaskContent(context.Background(), task)
			require.NoError(t, err)
			require.Equal(t, "video-bytes", readVideoContent(t, response))
			require.Equal(t, 1, mediaCalls)
			require.Zero(t, queries, "a saved successful result must not depend on the status API")
		})
	}
}

func TestVideoContentExpiredSavedURLRefreshesOriginalTaskWithRange(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		t.Run(fmt.Sprint(mismatch), func(t *testing.T) {
			setupVideoContentDB(t)
			oldHits, freshHits, queries := 0, 0, 0
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				oldHits++
				require.Equal(t, "Bearer pinned-key", r.Header.Get("Authorization"))
				require.Equal(t, "bytes=2-5", r.Header.Get("Range"))
				w.WriteHeader(http.StatusForbidden)
			}))
			defer provider.Close()
			cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				freshHits++
				require.Empty(t, r.Header.Get("Authorization"))
				require.Empty(t, r.Header.Get("x-goog-api-key"))
				require.Equal(t, "bytes=2-5", r.Header.Get("Range"))
				w.Header().Set("Content-Type", "video/mp4")
				w.Header().Set("Content-Range", "bytes 2-5/11")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = io.WriteString(w, "deo-")
			}))
			defer cdn.Close()
			allowVideoContentServers(t, provider, cdn)
			task := seedVideoContentTask(t, constant.ChannelTypeDoubaoVideo, provider.URL)
			task.PrivateData.ResultURL = provider.URL + "/expired.mp4"
			before := task.PrivateData
			GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
				id := "original-id"
				if mismatch {
					id = "another-task"
				}
				return &videoContentAdaptor{fetch: func(_ context.Context, base, key string, body map[string]any, _ string) (*http.Response, error) {
					queries++
					require.Equal(t, "original-id", body["task_id"])
					require.Equal(t, "pinned-key", key)
					require.Equal(t, provider.URL, base)
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
				}, result: &relaycommon.TaskInfo{TaskID: id, Status: model.TaskStatusSuccess, Url: cdn.URL + "/refreshed.mp4"}}
			}
			response, err := OpenVideoTaskContentRange(context.Background(), task, "bytes=2-5")
			if mismatch {
				require.Error(t, err)
				require.Zero(t, freshHits, "another task's media must never be downloaded")
			} else {
				require.NoError(t, err)
				require.Equal(t, http.StatusPartialContent, response.StatusCode)
				require.Equal(t, "bytes 2-5/11", response.Header.Get("Content-Range"))
				require.Equal(t, "deo-", readVideoContent(t, response))
				require.Equal(t, 1, freshHits)
			}
			require.Equal(t, 1, oldHits)
			require.Equal(t, 1, queries)
			require.Equal(t, before, task.PrivateData, "content reads must not change task identity or billing")
		})
	}
}

func TestVideoContentSavedURLStillRejectsPrivateDestinationAndCredentialLeak(t *testing.T) {
	for _, private := range []bool{true, false} {
		t.Run(fmt.Sprint(private), func(t *testing.T) {
			setupVideoContentDB(t)
			hits := 0
			cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits++ }))
			defer cdn.Close()
			allowVideoContentServers(t, cdn)
			if private {
				settings := setupProtectedDownloadTest(t)
				settings.AllowPrivateIp = false
				settings.AllowedPorts = nil
			}
			task := seedVideoContentTask(t, constant.ChannelTypeDoubaoVideo, "https://provider.example")
			task.PrivateData.ResultURL = cdn.URL + "/result.mp4"
			if !private {
				task.PrivateData.ResultURL += "?key=pinned-key"
			}
			_, err := OpenVideoTaskContent(context.Background(), task)
			require.Error(t, err)
			require.Zero(t, hits)
		})
	}
}
