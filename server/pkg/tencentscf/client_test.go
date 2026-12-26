package tencentscf

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestInvokeAsyncAndGetStatus(t *testing.T) {
	var gotAction string
	var gotAuth string
	var gotRegion string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAction = r.Header.Get("X-TC-Action")
		gotAuth = r.Header.Get("Authorization")
		gotRegion = r.Header.Get("X-TC-Region")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		switch gotAction {
		case "Invoke":
			_, _ = w.Write([]byte(`{"Response":{"Result":{"FunctionRequestId":"req-123","InvokeResult":0,"ErrMsg":""},"RequestId":"r1"}}`))
		case "GetAsyncEventStatus":
			_, _ = w.Write([]byte(`{"Response":{"Result":{"Status":"FINISHED","StatusCode":200,"InvokeRequestId":"req-123","StartTime":100,"EndTime":120},"RequestId":"r2"}}`))
		default:
			http.Error(w, "unexpected", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	cfg := Config{
		Endpoint:     srv.URL,
		Region:       "ap-guangzhou",
		Namespace:    "default",
		FunctionName: "beeftv-ffmpeg-worker",
		SecretID:     "test-id",
		SecretKey:    "test-key",
		Now:          func() time.Time { return time.Unix(1700000000, 0) },
	}

	reqID, err := InvokeAsync(context.Background(), cfg, []byte(`{"job_id":"mjob_1"}`))
	if err != nil {
		t.Fatalf("InvokeAsync error: %v", err)
	}
	if reqID != "req-123" {
		t.Fatalf("got reqID=%q want req-123", reqID)
	}
	if gotAction != "Invoke" || gotRegion != "ap-guangzhou" || !strings.HasPrefix(gotAuth, "TC3-HMAC-SHA256 Credential=test-id/") {
		t.Fatalf("unexpected headers: action=%q region=%q auth=%q", gotAction, gotRegion, gotAuth)
	}
	if gotBody["InvocationType"] != "Event" || gotBody["FunctionName"] != "beeftv-ffmpeg-worker" {
		t.Fatalf("unexpected body: %#v", gotBody)
	}

	st, err := GetAsyncEventStatus(context.Background(), cfg, "req-123")
	if err != nil {
		t.Fatalf("GetAsyncEventStatus error: %v", err)
	}
	if st.Status != "FINISHED" || st.StatusCode != 200 || st.InvokeRequestID != "req-123" {
		t.Fatalf("unexpected status: %#v", st)
	}
}

func TestConfigRejectsNonHTTPSNonLoopback(t *testing.T) {
	_, err := InvokeAsync(context.Background(), Config{
		Endpoint:     "http://example.com",
		FunctionName: "fn",
		SecretID:     "id",
		SecretKey:    "key",
	}, []byte(`{}`))
	if err == nil {
		t.Fatal("expected error for non-HTTPS non-loopback endpoint")
	}
}

func TestInvokeAsyncNegativeCases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "https://evil.example", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "application/json")
			if r.Header.Get("X-TC-Action") == "Invoke" {
				_, _ = w.Write([]byte(`{"Response":{"Result":{"InvokeResult":1,"ErrMsg":"boom"},"RequestId":"r1"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"Response":{"Error":{"Code":"ResourceNotFound.AsyncEvent","Message":"missing"},"RequestId":"r2"}}`))
		}
	}))
	defer srv.Close()

	cfg := Config{
		Endpoint:     srv.URL,
		FunctionName: "fn",
		SecretID:     "id",
		SecretKey:    "key",
	}
	if _, err := InvokeAsync(context.Background(), cfg, []byte(`{}`)); err == nil || !strings.Contains(err.Error(), "code=1") {
		t.Fatalf("expected InvokeResult!=0 error, got %v", err)
	}
	if _, err := GetAsyncEventStatus(context.Background(), cfg, "req-1"); err == nil || !strings.Contains(err.Error(), "ResourceNotFound.AsyncEvent") {
		t.Fatalf("expected ResourceNotFound.AsyncEvent error, got %v", err)
	}
}
