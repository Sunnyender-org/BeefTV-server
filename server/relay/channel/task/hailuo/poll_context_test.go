package hailuo

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestSuccessFileRetrieveHonorsPollCancellation(t *testing.T) {
	service.InitHttpClient()
	cancelled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/files/retrieve" {
			<-r.Context().Done()
			close(cancelled)
			return
		}
		io.WriteString(w, `{"task_id":"t","status":"Success","file_id":"f","base_resp":{"status_code":0}}`)
	}))
	defer server.Close()
	a := &TaskAdaptor{}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	resp, err := a.FetchTaskWithContext(ctx, server.URL, "test-key", map[string]any{"task_id": "t"}, "")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	result, err := a.ParseTaskResultWithContext(ctx, body)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, result, "retrieve timeout is not a task failure or success")
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("file retrieve leaked beyond poll deadline")
	}
}
