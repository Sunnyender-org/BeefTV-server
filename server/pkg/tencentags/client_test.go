package tencentags

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func writeConnectFrame(buf *bytes.Buffer, flags byte, payload []byte) {
	buf.WriteByte(flags)
	_ = binary.Write(buf, binary.BigEndian, uint32(len(payload)))
	buf.Write(payload)
}

func TestStartUploadRunDownloadAndStop(t *testing.T) {
	var stopped bool
	files := map[string][]byte{}

	dataSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Access-Token") != "tok-abc" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/files" && r.Method == http.MethodPost:
			f, _, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			defer f.Close()
			var b bytes.Buffer
			_, _ = b.ReadFrom(f)
			files[r.URL.Query().Get("path")] = b.Bytes()
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/files" && r.Method == http.MethodGet:
			data, ok := files[r.URL.Query().Get("path")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
		case r.URL.Path == "/process.Process/Start" && r.Method == http.MethodPost:
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
				http.Error(w, "missing basic auth", http.StatusUnauthorized)
				return
			}
			var out bytes.Buffer
			ev1, _ := json.Marshal(map[string]any{"event": map[string]any{"data": map[string]any{"stdout": base64.StdEncoding.EncodeToString([]byte("hi-out"))}}})
			ev2, _ := json.Marshal(map[string]any{"event": map[string]any{"data": map[string]any{"stderr": base64.StdEncoding.EncodeToString([]byte("hi-err"))}}})
			ev3, _ := json.Marshal(map[string]any{"event": map[string]any{"end": map[string]any{"status": "exit status 0"}}})
			writeConnectFrame(&out, 0, ev1)
			writeConnectFrame(&out, 0, ev2)
			writeConnectFrame(&out, 0, ev3)
			writeConnectFrame(&out, 2, []byte(`{}`))
			w.Header().Set("Content-Type", "application/connect+json")
			_, _ = w.Write(out.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer dataSrv.Close()

	ctrlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-TC-Action") {
		case "StartSandboxInstance":
			_, _ = w.Write([]byte(`{"Response":{"Instance":{"InstanceId":"inst-1","Status":"RUNNING"}}}`))
		case "AcquireSandboxInstanceToken":
			_, _ = w.Write([]byte(`{"Response":{"Token":"tok-abc"}}`))
		case "StopSandboxInstance":
			stopped = true
			_, _ = w.Write([]byte(`{"Response":{"RequestId":"r1"}}`))
		default:
			http.Error(w, "bad action", http.StatusBadRequest)
		}
	}))
	defer ctrlSrv.Close()

	inst, err := StartInstance(context.Background(), Config{
		Endpoint:      ctrlSrv.URL,
		ToolName:      "beeftv-skill-sandbox",
		SecretID:      "sid",
		SecretKey:     "skey",
		DataPlaneBase: func(string) string { return dataSrv.URL },
		Now:           func() time.Time { return time.Unix(1700000000, 0) },
	}, 300)
	if err != nil {
		t.Fatalf("StartInstance: %v", err)
	}
	if err := inst.UploadFile(context.Background(), "/tmp/beeftv-skill/a.txt", []byte("payload")); err != nil {
		t.Fatalf("UploadFile: %v", err)
	}
	got, err := inst.DownloadFile(context.Background(), "/tmp/beeftv-skill/a.txt", 1024)
	if err != nil || string(got) != "payload" {
		t.Fatalf("DownloadFile: got=%q err=%v", string(got), err)
	}
	res, err := inst.RunCommand(context.Background(), "python3", []string{"-c", "print(1)"}, "/tmp", nil, 5*time.Second, 1024)
	if err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	if res.ExitCode != 0 || res.Stdout != "hi-out" || res.Stderr != "hi-err" {
		t.Fatalf("unexpected CommandResult: %+v", res)
	}
	if err := inst.Stop(context.Background()); err != nil || !stopped {
		t.Fatalf("Stop failed: stopped=%v err=%v", stopped, err)
	}
}

func TestRunCommandStreamEdgeCases(t *testing.T) {
	newInst := func(h http.HandlerFunc) (*Instance, func()) {
		srv := httptest.NewServer(h)
		inst := &Instance{
			InstanceID: "inst-edge",
			Token:      "tok",
			baseURL:    srv.URL,
			cfg:        Config{HTTPClient: srv.Client()},
		}
		return inst, srv.Close
	}

	// 1. Missing event.end must error instead of silently returning ExitCode 0.
	inst1, close1 := newInst(func(w http.ResponseWriter, _ *http.Request) {
		var out bytes.Buffer
		ev, _ := json.Marshal(map[string]any{"event": map[string]any{"data": map[string]any{"stdout": base64.StdEncoding.EncodeToString([]byte("partial"))}}})
		writeConnectFrame(&out, 0, ev)
		writeConnectFrame(&out, 2, []byte(`{}`))
		w.Header().Set("Content-Type", "application/connect+json")
		_, _ = w.Write(out.Bytes())
	})
	defer close1()
	if _, err := inst1.RunCommand(context.Background(), "python3", nil, "/tmp", nil, 2*time.Second, 1024); err == nil {
		t.Fatal("expected error when stream ends without event.end")
	}

	// 2. Non-numeric status ("signal: killed") must map to ExitCode -1.
	inst2, close2 := newInst(func(w http.ResponseWriter, _ *http.Request) {
		var out bytes.Buffer
		ev, _ := json.Marshal(map[string]any{"event": map[string]any{"end": map[string]any{"status": "signal: killed"}}})
		writeConnectFrame(&out, 0, ev)
		writeConnectFrame(&out, 2, []byte(`{}`))
		w.Header().Set("Content-Type", "application/connect+json")
		_, _ = w.Write(out.Bytes())
	})
	defer close2()
	res2, err := inst2.RunCommand(context.Background(), "python3", nil, "/tmp", nil, 2*time.Second, 1024)
	if err != nil || res2.ExitCode != -1 {
		t.Fatalf("expected ExitCode -1 for signal: killed, got res=%+v err=%v", res2, err)
	}

	// 3. event.end.error must return an error.
	inst3, close3 := newInst(func(w http.ResponseWriter, _ *http.Request) {
		var out bytes.Buffer
		ev, _ := json.Marshal(map[string]any{"event": map[string]any{"end": map[string]any{"error": "exec failed"}}})
		writeConnectFrame(&out, 0, ev)
		writeConnectFrame(&out, 2, []byte(`{}`))
		w.Header().Set("Content-Type", "application/connect+json")
		_, _ = w.Write(out.Bytes())
	})
	defer close3()
	if _, err := inst3.RunCommand(context.Background(), "python3", nil, "/tmp", nil, 2*time.Second, 1024); err == nil {
		t.Fatal("expected error when event.end.error is set")
	}

	// 4. Timeout arriving as EOF must still set TimedOut=true.
	inst4, close4 := newInst(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(400 * time.Millisecond):
		}
	})
	defer close4()
	res4, err := inst4.RunCommand(context.Background(), "python3", nil, "/tmp", nil, 100*time.Millisecond, 1024)
	if err != nil || !res4.TimedOut || res4.ExitCode != -1 {
		t.Fatalf("expected TimedOut=true ExitCode=-1, got res=%+v err=%v", res4, err)
	}
}
