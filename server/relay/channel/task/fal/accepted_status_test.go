package fal

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestFalAcceptedQueueProgressKeepsOriginalTask(t *testing.T) {
	service.InitHttpClient()
	polls, results := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "Key test", r.Header.Get("Authorization"))
		if strings.HasSuffix(r.URL.Path, "/status") {
			polls++
			if polls < 3 {
				w.WriteHeader(http.StatusAccepted)
				state := "IN_QUEUE"
				if polls == 2 {
					state = "IN_PROGRESS"
				}
				_, _ = io.WriteString(w, `{"request_id":"original","status":"`+state+`"}`)
				return
			}
			_, _ = io.WriteString(w, `{"request_id":"original","status":"COMPLETED"}`)
			return
		}
		results++
		_, _ = io.WriteString(w, `{"video":{"url":"https://v3.fal.media/original.mp4","content_type":"video/mp4"}}`)
	}))
	defer server.Close()
	adaptor := &TaskAdaptor{}
	for _, want := range []model.TaskStatus{model.TaskStatusSubmitted, model.TaskStatusInProgress, model.TaskStatusSuccess} {
		response, err := adaptor.FetchTaskWithContext(context.Background(), server.URL, "test", map[string]any{"task_id": "original"}, "")
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, response.StatusCode, "shared poller must see verified progress as a successful query")
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		info, err := adaptor.ParseTaskResult(body)
		require.NoError(t, err)
		require.Equal(t, "original", info.TaskID)
		require.EqualValues(t, want, info.Status)
		if want != model.TaskStatusSuccess {
			require.Empty(t, info.Url)
			require.Nil(t, info.SupplierInvoiceNanoUSD)
		} else {
			require.Equal(t, "https://v3.fal.media/original.mp4", info.Url)
		}
	}
	require.Equal(t, 3, polls)
	require.Equal(t, 1, results)
}

func TestFalAcceptedResultWaitsWithoutCompletingOrBilling(t *testing.T) {
	service.InitHttpClient()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		requests++
		if strings.HasSuffix(r.URL.Path, "/status") {
			_, _ = io.WriteString(w, `{"request_id":"original","status":"COMPLETED"}`)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"request_id":"original","status":"IN_PROGRESS"}`)
	}))
	defer server.Close()
	adaptor := &TaskAdaptor{}
	response, err := adaptor.FetchTaskWithContext(context.Background(), server.URL, "test", map[string]any{
		"task_id": "original", "fal_billing": map[string]any{"billing_mode": "fal_invoice"},
	}, "")
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	info, err := adaptor.ParseTaskResult(body)
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusInProgress, info.Status)
	require.Equal(t, "original", info.TaskID)
	require.Empty(t, info.Url)
	require.Nil(t, info.SupplierInvoiceNanoUSD)
	require.Equal(t, 2, requests, "pending result must not request invoice or new generation")
}

func TestFalAcceptedRequiresKnownStatusAndMatchingIdentity(t *testing.T) {
	service.InitHttpClient()
	for name, payload := range map[string]string{
		"missing id":   `{"status":"IN_PROGRESS"}`,
		"wrong id":     `{"request_id":"other","status":"IN_PROGRESS"}`,
		"unknown":      `{"request_id":"original","status":"UNKNOWN"}`,
		"completed":    `{"request_id":"original","status":"COMPLETED"}`,
		"failed":       `{"request_id":"original","status":"ERROR","error":"failed"}`,
		"error-only":   `{"error":"service unavailable"}`,
		"queued error": `{"request_id":"original","status":"IN_QUEUE","error":"service unavailable"}`,
		"malformed":    `{`,
		"too large":    `{"request_id":"original","status":"IN_QUEUE"}` + strings.Repeat(" ", 1<<20),
	} {
		for _, resultEndpoint := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "/status", true: "/result"}[resultEndpoint], func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					require.Equal(t, http.MethodGet, r.Method)
					if resultEndpoint && strings.HasSuffix(r.URL.Path, "/status") {
						_, _ = io.WriteString(w, `{"request_id":"original","status":"COMPLETED"}`)
						return
					}
					w.WriteHeader(http.StatusAccepted)
					_, _ = io.WriteString(w, payload)
				}))
				defer server.Close()
				response, err := (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), server.URL, "test", map[string]any{"task_id": "original"}, "")
				require.Error(t, err)
				require.Nil(t, response)
			})
		}
	}
}
