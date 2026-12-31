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
	"testing"
	"time"
)

func TestInspectParsers(t *testing.T) {
	freezeLog := `
[freezedetect @ 0x1] lavfi.freezedetect.freeze_start: 0.500
[freezedetect @ 0x1] lavfi.freezedetect.freeze_duration: 1.250
[freezedetect @ 0x1] lavfi.freezedetect.freeze_end: 1.750
[freezedetect @ 0x1] lavfi.freezedetect.freeze_start: 3.100
`
	freezes := parseInspectIntervals(inspectFreezeRe, freezeLog, 1000, 5000, true)
	if len(freezes) != 2 {
		t.Fatalf("expected 2 freeze intervals, got %+v", freezes)
	}
	if freezes[0].StartMs != 1500 || freezes[0].EndMs != 2750 {
		t.Fatalf("unexpected freeze[0]: %+v", freezes[0])
	}
	if freezes[1].StartMs != 4100 || freezes[1].EndMs != 5000 {
		t.Fatalf("unexpected open-ended freeze[1]: %+v", freezes[1])
	}

	silenceLog := `
[silencedetect @ 0x2] silence_start: 0.25
[silencedetect @ 0x2] silence_end: 0.80 | silence_duration: 0.55
`
	silences := parseInspectIntervals(inspectSilenceRe, silenceLog, 0, 2000, false)
	if len(silences) != 1 || silences[0].StartMs != 250 || silences[0].EndMs != 800 {
		t.Fatalf("unexpected silence intervals: %+v", silences)
	}

	volLog := "[Parsed_volumedetect_0] mean_volume: -18.4 dB\n[Parsed_volumedetect_0] max_volume: -2.1 dB\n"
	vols := inspectVolumeRe.FindAllStringSubmatch(volLog, -1)
	if len(vols) != 2 || vols[0][1] != "mean" || vols[0][2] != "-18.4" || vols[1][1] != "max" || vols[1][2] != "-2.1" {
		t.Fatalf("unexpected volume matches: %+v", vols)
	}

	loudLog := "Summary:\n  Integrated loudness:\n    I:         -14.2 LUFS\n  True peak:\n    Peak:       -1.1 dBFS\n"
	im := inspectLoudnessIRe.FindStringSubmatch(loudLog)
	pm := inspectLoudnessPRe.FindStringSubmatch(loudLog)
	if len(im) < 2 || im[1] != "-14.2" || len(pm) < 2 || pm[1] != "-1.1" {
		t.Fatalf("unexpected loudness matches: I=%v P=%v", im, pm)
	}

	sceneLog := `
[Parsed_showinfo_3 @ 0x3] n:   0 pts:  12345 pts_time:0.420 pos:123
[Parsed_showinfo_3 @ 0x3] n:   1 pts:  24690 pts_time:1.850 pos:456
[other_filter] pts_time:9.999
`
	cuts := parseInspectSceneCuts(sceneLog, 500, 3000, 10)
	if len(cuts) != 2 || cuts[0] != 920 || cuts[1] != 2350 {
		t.Fatalf("unexpected scene cuts: %+v", cuts)
	}
}

func TestProcessSignedJobInspectValidation(t *testing.T) {
	dir := t.TempDir()
	secret := []byte("0123456789abcdef0123456789abcdef")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not-a-video"))
	}))
	defer srv.Close()

	cfg := workerConfig{
		hmacSecret:    secret,
		allowedHost:   "ignored-in-loopback",
		allowLoopback: true,
		tmpRoot:       dir,
	}

	signEnv := func(req jobRequest) []byte {
		rawPayload, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		env := signedEnvelope{
			PayloadB64: base64.StdEncoding.EncodeToString(rawPayload),
			Signature:  signMAC(secret, requestHMACDomain, rawPayload),
		}
		rawEnv, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		return rawEnv
	}

	baseReq := func(params jobParams) jobRequest {
		return jobRequest{
			JobID:     "ins_test_1",
			Nonce:     "0123456789abcdef0123456789abcdef",
			Op:        "media_inspect",
			ExpiresAt: time.Now().Add(2 * time.Minute).Unix(),
			Inputs:    []jobInput{{Key: "source", GetURL: srv.URL + "/sync/blobs/u1/abc"}},
			Params:    params,
		}
	}

	cases := []struct {
		name   string
		params jobParams
	}{
		{
			name:   "missing params.inspect",
			params: jobParams{},
		},
		{
			name:   "invalid operation",
			params: jobParams{Inspect: &inspectParams{Operation: "media.delete"}},
		},
		{
			name: "evidence interval over 15s",
			params: jobParams{Inspect: &inspectParams{
				Operation: "media.overview",
				Evidence:  &inspectEvidenceParams{StartMs: 0, EndMs: 16000, Modes: []string{"frames"}},
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, err := processSignedJob(context.Background(), cfg, signEnv(baseReq(tc.params)))
			if err != nil {
				t.Fatalf("expected failed receipt without transport error, got %v", err)
			}
			if rec.Status != "failed" || rec.ErrorCode != "scf_inspect_error" {
				t.Fatalf("expected scf_inspect_error receipt, got %+v", rec)
			}
		})
	}
}

func TestProcessSignedJobInspectRealFFmpeg(t *testing.T) {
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
		"-f", "lavfi", "-i", "testsrc=duration=1:size=320x240:rate=24",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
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

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/sync/blobs/") && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(sampleBytes)
			return
		}
		http.NotFound(w, r)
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

	req := jobRequest{
		JobID:     "ins_real_1",
		Nonce:     "abcdef0123456789abcdef0123456789",
		Op:        "media_inspect",
		ExpiresAt: time.Now().Add(2 * time.Minute).Unix(),
		Inputs:    []jobInput{{Key: "source", GetURL: srv.URL + "/sync/blobs/u1/sample"}},
		Params: jobParams{Inspect: &inspectParams{
			Operation: "media.overview",
			Evidence:  &inspectEvidenceParams{StartMs: 0, EndMs: 1000, Modes: []string{"frames"}, Checks: true},
		}},
	}
	rawPayload, _ := json.Marshal(req)
	env := signedEnvelope{
		PayloadB64: base64.StdEncoding.EncodeToString(rawPayload),
		Signature:  signMAC(secret, requestHMACDomain, rawPayload),
	}
	rawEnv, _ := json.Marshal(env)

	rec, err := processSignedJob(context.Background(), cfg, rawEnv)
	if err != nil {
		t.Fatalf("processSignedJob failed: %v", err)
	}
	if rec.Status != "succeeded" || rec.Inspect == nil {
		t.Fatalf("expected succeeded inspect receipt, got %+v", rec)
	}
	if !rec.Inspect.HasVideo || !rec.Inspect.HasAudio || rec.Inspect.DurationMs < 800 {
		t.Fatalf("unexpected inspect metadata: %+v", rec.Inspect)
	}
	if len(rec.Inspect.Content) == 0 || rec.Inspect.Content[0].MimeType != "image/jpeg" {
		t.Fatalf("expected extracted JPEG frames, got %d parts", len(rec.Inspect.Content))
	}
	if rec.Inspect.MeanDB == nil || rec.Inspect.LoudnessLUFS == nil {
		t.Fatalf("expected volume and loudness measurements, got %+v", rec.Inspect)
	}
	if maxInspectRawPartBytes > 3<<20 {
		t.Fatalf("maxInspectRawPartBytes=%d exceeds safe double-base64 headroom (3 MiB)", maxInspectRawPartBytes)
	}
}
