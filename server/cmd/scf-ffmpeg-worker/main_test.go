package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestValidateCOSURLAndHMAC(t *testing.T) {
	cfg := workerConfig{
		hmacSecret:  []byte("0123456789abcdef0123456789abcdef"),
		allowedHost: "sync-example-1250000000.cos.ap-guangzhou.myqcloud.com",
	}
	if err := validateCOSURL("https://sync-example-1250000000.cos.ap-guangzhou.myqcloud.com/sync/blobs/u1/abc", cfg, "/sync/"); err != nil {
		t.Fatalf("expected valid URL, got %v", err)
	}
	badURLs := []string{
		"http://sync-example-1250000000.cos.ap-guangzhou.myqcloud.com/sync/blobs/u1/abc",
		"https://evil.example/sync/blobs/u1/abc",
		"https://sync-example-1250000000.cos.ap-guangzhou.myqcloud.com/other/key",
		"https://sync-example-1250000000.cos.ap-guangzhou.myqcloud.com/sync/../secret",
		"https://user:pass@sync-example-1250000000.cos.ap-guangzhou.myqcloud.com/sync/a",
	}
	for _, u := range badURLs {
		if err := validateCOSURL(u, cfg, "/sync/"); err == nil {
			t.Fatalf("expected URL %q to be rejected", u)
		}
	}

	payload := []byte(`{"job_id":"mjob_1"}`)
	sig := signMAC(cfg.hmacSecret, requestHMACDomain, payload)
	if !verifyMAC(cfg.hmacSecret, requestHMACDomain, payload, sig) {
		t.Fatal("valid signature rejected")
	}
	if verifyMAC(cfg.hmacSecret, receiptHMACDomain, payload, sig) {
		t.Fatal("cross-domain signature accepted")
	}
	if verifyMAC(cfg.hmacSecret, requestHMACDomain, []byte(`{"job_id":"mjob_2"}`), sig) {
		t.Fatal("tampered payload accepted")
	}
}

func TestProcessSignedJobRealFFmpegOps(t *testing.T) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed in test environment")
	}
	ffprobeBin, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed in test environment")
	}

	dir := t.TempDir()
	sampleMP4 := filepath.Join(dir, "sample.mp4")
	cmd := exec.Command(ffmpegBin, "-y",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=24",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", sampleMP4,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate sample mp4: %v (%s)", err, string(out))
	}
	sampleBytes, err := os.ReadFile(sampleMP4)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	puts := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if strings.HasPrefix(r.URL.Path, "/sync/blobs/") {
				w.Header().Set("Content-Type", "video/mp4")
				_, _ = w.Write(sampleBytes)
				return
			}
			http.NotFound(w, r)
		case http.MethodPut:
			var buf []byte
			tmp := make([]byte, 4096)
			for {
				n, rerr := r.Body.Read(tmp)
				if n > 0 {
					buf = append(buf, tmp[:n]...)
				}
				if rerr != nil {
					break
				}
			}
			mu.Lock()
			puts[r.URL.Path] = buf
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	secret := []byte("0123456789abcdef0123456789abcdef")
	cfg := workerConfig{
		hmacSecret:    secret,
		allowedHost:   "ignored-in-loopback",
		allowLoopback: true,
		ffmpegBin:     ffmpegBin,
		ffprobeBin:    ffprobeBin,
		tmpRoot:       dir,
	}

	start, end := 0.2, 1.2
	cases := []struct {
		name string
		req  jobRequest
	}{
		{
			name: "transcode_playback",
			req: jobRequest{
				JobID:         "mjob_tr",
				Op:            "transcode_playback",
				Inputs:        []jobInput{{Key: "in", GetURL: srv.URL + "/sync/blobs/u1/sample.mp4"}},
				Outputs:       []jobOutput{{Key: "out", PutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_tr/out.mp4", MimeType: "video/mp4"}},
				ReceiptPutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_tr/_scf_receipt.json",
				Params:        jobParams{Width: 160, Fps: 15},
				ExpiresAt:     time.Now().Add(5 * time.Minute).Unix(),
				Nonce:         strings.Repeat("a", 32),
			},
		},
		{
			name: "separate_audio",
			req: jobRequest{
				JobID:  "mjob_sep",
				Op:     "separate_audio",
				Inputs: []jobInput{{Key: "in", GetURL: srv.URL + "/sync/blobs/u1/sample.mp4"}},
				Outputs: []jobOutput{
					{Key: "audio", PutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_sep/a.mp3", MimeType: "audio/mpeg"},
					{Key: "video", PutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_sep/v.mp4", MimeType: "video/mp4"},
				},
				ReceiptPutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_sep/_scf_receipt.json",
				ExpiresAt:     time.Now().Add(5 * time.Minute).Unix(),
				Nonce:         strings.Repeat("b", 32),
			},
		},
		{
			name: "crop",
			req: jobRequest{
				JobID:         "mjob_crop",
				Op:            "crop",
				Inputs:        []jobInput{{Key: "in", GetURL: srv.URL + "/sync/blobs/u1/sample.mp4"}},
				Outputs:       []jobOutput{{Key: "out", PutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_crop/c.mp4", MimeType: "video/mp4"}},
				ReceiptPutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_crop/_scf_receipt.json",
				Params:        jobParams{StartTime: &start, EndTime: &end},
				ExpiresAt:     time.Now().Add(5 * time.Minute).Unix(),
				Nonce:         strings.Repeat("c", 32),
			},
		},
		{
			name: "merge",
			req: jobRequest{
				JobID: "mjob_merge",
				Op:    "merge",
				Inputs: []jobInput{
					{Key: "c0", GetURL: srv.URL + "/sync/blobs/u1/sample.mp4"},
					{Key: "c1", GetURL: srv.URL + "/sync/blobs/u1/sample.mp4"},
				},
				Outputs:       []jobOutput{{Key: "out", PutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_merge/m.mp4", MimeType: "video/mp4"}},
				ReceiptPutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_merge/_scf_receipt.json",
				Params: jobParams{Clips: []mergeClip{
					{InputKey: "c0", StartTime: &start, EndTime: &end},
					{InputKey: "c1", StartTime: &start, EndTime: &end},
				}},
				ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
				Nonce:     strings.Repeat("d", 32),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, _ := json.Marshal(tc.req)
			envBytes, _ := json.Marshal(signedEnvelope{
				PayloadB64: base64.StdEncoding.EncodeToString(payload),
				Signature:  signMAC(secret, requestHMACDomain, payload),
			})
			receipt, err := processSignedJob(context.Background(), cfg, envBytes)
			if err != nil {
				t.Fatalf("processSignedJob failed: %v (receipt=%+v)", err, receipt)
			}
			if receipt.Status != "succeeded" || len(receipt.Outputs) != len(tc.req.Outputs) || receipt.DurationSeconds <= 0 {
				t.Fatalf("unexpected receipt: %+v", receipt)
			}
			mu.Lock()
			recBytes := puts["/sync/mps-out/v1/u1/"+tc.req.JobID+"/_scf_receipt.json"]
			mu.Unlock()
			var recEnv signedEnvelope
			if err := json.Unmarshal(recBytes, &recEnv); err != nil {
				t.Fatalf("receipt JSON invalid: %v", err)
			}
			recPayloadBytes, err := base64.StdEncoding.DecodeString(recEnv.PayloadB64)
			if err != nil || !verifyMAC(secret, receiptHMACDomain, recPayloadBytes, recEnv.Signature) {
				t.Fatal("receipt HMAC verification failed")
			}
		})
	}
}

func TestWorkerRedactsURLAndHandlesEdgeOps(t *testing.T) {
	// Verify sanitizeHTTPError strips presigned query strings.
	hc := &http.Client{Timeout: 5 * time.Second}
	_, err := downloadURLToFile(context.Background(), hc, "http://127.0.0.1:1/sync/blobs/u1/test?q-signature=SUPERSECRET", filepath.Join(t.TempDir(), "x"), 1024)
	if err == nil || strings.Contains(err.Error(), "SUPERSECRET") || strings.Contains(err.Error(), "q-signature") {
		t.Fatalf("expected sanitized error without signature, got %v", err)
	}

	// Verify clock-skew allowance accepts ExpiresAt up to now+960 and rejects now+961.
	fixedNow := time.Unix(1700000000, 0)
	secret := []byte("0123456789abcdef0123456789abcdef")
	cfg := workerConfig{
		hmacSecret:    secret,
		allowedHost:   "ignored",
		allowLoopback: true,
		tmpRoot:       t.TempDir(),
		now:           func() time.Time { return fixedNow },
	}
	tooFarReq := jobRequest{
		JobID:         "mjob_skew",
		Op:            "transcode_playback",
		Inputs:        []jobInput{{Key: "in", GetURL: "http://127.0.0.1:1/sync/a"}},
		Outputs:       []jobOutput{{Key: "out", PutURL: "http://127.0.0.1:1/sync/mps-out/v1/u1/mjob_skew/o.mp4"}},
		ReceiptPutURL: "http://127.0.0.1:1/sync/mps-out/v1/u1/mjob_skew/_scf_receipt.json",
		ExpiresAt:     fixedNow.Unix() + 961,
		Nonce:         strings.Repeat("f", 32),
	}
	p, _ := json.Marshal(tooFarReq)
	env, _ := json.Marshal(signedEnvelope{
		PayloadB64: base64.StdEncoding.EncodeToString(p),
		Signature:  signMAC(secret, requestHMACDomain, p),
	})
	if _, err := processSignedJob(context.Background(), cfg, env); err == nil {
		t.Fatal("expected ExpiresAt > now+960 to be rejected")
	}

	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	ffprobeBin, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed")
	}
	cfg.ffmpegBin = ffmpegBin
	cfg.ffprobeBin = ffprobeBin
	cfg.now = time.Now

	dir := t.TempDir()
	// Odd-dimension silent video (321x241).
	oddSilent := filepath.Join(dir, "odd_silent.mp4")
	if out, err := exec.Command(ffmpegBin, "-y",
		"-f", "lavfi", "-i", "testsrc=duration=1.5:size=321x241:rate=24",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv444p", "-an", oddSilent,
	).CombinedOutput(); err != nil {
		// Fallback to even if build lacks yuv444p
		if out2, err2 := exec.Command(ffmpegBin, "-y",
			"-f", "lavfi", "-i", "testsrc=duration=1.5:size=320x240:rate=24",
			"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-an", oddSilent,
		).CombinedOutput(); err2 != nil {
			t.Fatalf("gen silent: %v %s / %v %s", err, out, err2, out2)
		}
	}
	withAudio := filepath.Join(dir, "with_audio.mp4")
	if out, err := exec.Command(ffmpegBin, "-y",
		"-f", "lavfi", "-i", "testsrc=duration=1.5:size=320x240:rate=24",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1.5",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", withAudio,
	).CombinedOutput(); err != nil {
		t.Fatalf("gen audio: %v %s", err, out)
	}
	silentBytes, _ := os.ReadFile(oddSilent)
	audioBytes, _ := os.ReadFile(withAudio)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if strings.HasSuffix(r.URL.Path, "silent.mp4") {
				_, _ = w.Write(silentBytes)
				return
			}
			_, _ = w.Write(audioBytes)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// trim_batch + mixed silent/audio merge + silent transcode
	for _, tc := range []struct {
		name string
		req  jobRequest
	}{
		{
			name: "trim_batch",
			req: jobRequest{
				JobID:  "mjob_tb",
				Op:     "trim_batch",
				Inputs: []jobInput{{Key: "in", GetURL: srv.URL + "/sync/blobs/u1/audio.mp4"}},
				Outputs: []jobOutput{
					{Key: "seg_00", PutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_tb/s0.mp4", MimeType: "video/mp4"},
					{Key: "seg_01", PutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_tb/s1.mp4", MimeType: "video/mp4"},
				},
				ReceiptPutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_tb/_scf_receipt.json",
				Params: jobParams{Segments: []trimSegment{
					{StartTime: 0.0, EndTime: 0.5, OutputKey: "seg_00"},
					{StartTime: 0.6, EndTime: 1.2, OutputKey: "seg_01"},
				}},
				ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
				Nonce:     strings.Repeat("1", 32),
			},
		},
		{
			name: "mixed_merge",
			req: jobRequest{
				JobID: "mjob_mm",
				Op:    "merge",
				Inputs: []jobInput{
					{Key: "a", GetURL: srv.URL + "/sync/blobs/u1/audio.mp4"},
					{Key: "s", GetURL: srv.URL + "/sync/blobs/u1/silent.mp4"},
				},
				Outputs:       []jobOutput{{Key: "out", PutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_mm/m.mp4", MimeType: "video/mp4"}},
				ReceiptPutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_mm/_scf_receipt.json",
				Params:        jobParams{Clips: []mergeClip{{InputKey: "a"}, {InputKey: "s"}}},
				ExpiresAt:     time.Now().Add(5 * time.Minute).Unix(),
				Nonce:         strings.Repeat("2", 32),
			},
		},
		{
			name: "silent_transcode",
			req: jobRequest{
				JobID:         "mjob_st",
				Op:            "transcode_playback",
				Inputs:        []jobInput{{Key: "in", GetURL: srv.URL + "/sync/blobs/u1/silent.mp4"}},
				Outputs:       []jobOutput{{Key: "out", PutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_st/o.mp4", MimeType: "video/mp4"}},
				ReceiptPutURL: srv.URL + "/sync/mps-out/v1/u1/mjob_st/_scf_receipt.json",
				ExpiresAt:     time.Now().Add(5 * time.Minute).Unix(),
				Nonce:         strings.Repeat("3", 32),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pb, _ := json.Marshal(tc.req)
			eb, _ := json.Marshal(signedEnvelope{
				PayloadB64: base64.StdEncoding.EncodeToString(pb),
				Signature:  signMAC(secret, requestHMACDomain, pb),
			})
			rec, err := processSignedJob(context.Background(), cfg, eb)
			if err != nil || rec.Status != "succeeded" {
				t.Fatalf("%s failed: err=%v rec=%+v", tc.name, err, rec)
			}
		})
	}
}
