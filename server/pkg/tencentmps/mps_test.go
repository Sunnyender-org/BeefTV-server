package tencentmps

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestStagingPathAndPresign(t *testing.T) {
	hexID := StagingObjectHex("task_abc123")
	if len(hexID) != 32 {
		t.Fatalf("expected 32 hex chars, got %d (%s)", len(hexID), hexID)
	}
	validPath := "/mps-transient/v1/" + hexID + ".mp4"
	clean, ok := ValidStagingOutputPath(validPath, "task_abc123")
	if !ok || clean != "mps-transient/v1/"+hexID+".mp4" {
		t.Fatalf("expected valid staging path, got ok=%v clean=%q", ok, clean)
	}
	if _, ok := ValidStagingOutputPath("/mps-transient/v1/other.mp4", "task_abc123"); ok {
		t.Fatalf("expected mismatch task staging path to fail")
	}
	inKey := StagingInputObjectKey("task_abc123", "mov")
	if inKey != "mps-transient/v1/"+hexID+"-in.mov" {
		t.Fatalf("unexpected staged input key: %q", inKey)
	}

	req, _ := http.NewRequest(http.MethodPost, DefaultEndpoint, nil)
	if err := SignRequest(req, "mps|ap-guangzhou|example-media-1250000000|AKID1|SK1", "ProcessMedia", "ap-guangzhou", []byte(`{}`), 1700000000); err != nil {
		t.Fatalf("SignRequest error: %v", err)
	}
	const wantTC3Auth = "TC3-HMAC-SHA256 Credential=AKID1/2023-11-14/mps/tc3_request, SignedHeaders=content-type;host;x-tc-action, Signature=bdedc4795b9759425eaedd6f0156ce73a2d6db28d062afcd9490d9718e2ea21d"
	if got := req.Header.Get("Authorization"); got != wantTC3Auth {
		t.Fatalf("unexpected Authorization header:\ngot:  %s\nwant: %s", got, wantTC3Auth)
	}
	// Deterministic repeatability check on identical inputs
	req2, _ := http.NewRequest(http.MethodPost, DefaultEndpoint, nil)
	_ = SignRequest(req2, "mps|ap-guangzhou|example-media-1250000000|AKID1|SK1", "ProcessMedia", "ap-guangzhou", []byte(`{}`), 1700000000)
	if req.Header.Get("Authorization") != req2.Header.Get("Authorization") {
		t.Fatalf("TC3 signature is not deterministic")
	}

	httpRemoteReq, _ := http.NewRequest(http.MethodPost, "http://mps.tencentcloudapi.com", nil)
	if err := SignRequest(httpRemoteReq, "mps|ap-guangzhou|example-media-1250000000|AKID1|SK1", "ProcessMedia", "ap-guangzhou", []byte(`{}`), 1700000000); err == nil {
		t.Fatalf("expected non-HTTPS remote MPS endpoint to be rejected")
	}
	loopbackReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:18080", nil)
	if err := SignRequest(loopbackReq, "mps|ap-guangzhou|example-media-1250000000|AKID1|SK1", "ProcessMedia", "ap-guangzhou", []byte(`{}`), 1700000000); err != nil {
		t.Fatalf("expected loopback httptest endpoint to be allowed, got %v", err)
	}

	urlStr, err := PresignCOSGetURL("ap-guangzhou", "example-media-1250000000", clean, "AKID1", "SK1", time.Unix(1700000000, 0), 5*time.Minute)
	const wantPresignedURL = "https://example-media-1250000000.cos.ap-guangzhou.myqcloud.com/mps-transient/v1/245504585f0b26f623b26122373733d0.mp4?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKID1%2F20231114%2Fap-guangzhou%2Fs3%2Faws4_request&X-Amz-Date=20231114T221320Z&X-Amz-Expires=300&X-Amz-SignedHeaders=host&X-Amz-Signature=2d9fac4aa1b7ad9abbc6ce207cc21749a397d7fd6e216caa682954395d9c7e3e"
	if err != nil || urlStr != wantPresignedURL {
		t.Fatalf("unexpected presigned URL:\ngot:  %q\nwant: %q\nerr:  %v", urlStr, wantPresignedURL, err)
	}
	urlStr2, _ := PresignCOSGetURL("ap-guangzhou", "example-media-1250000000", clean, "AKID1", "SK1", time.Unix(1700000000, 0), 5*time.Minute)
	if urlStr != urlStr2 {
		t.Fatalf("COS SigV4 presigned URL is not deterministic")
	}
	if got := ResolveEndpoint(""); got != DefaultEndpoint {
		t.Fatalf("expected empty BaseURL to resolve to %q, got %q", DefaultEndpoint, got)
	}
	if got := ResolveEndpoint("https://hunyuan.tencentcloudapi.com/"); got != DefaultEndpoint {
		t.Fatalf("expected Hunyuan BaseURL to resolve to %q, got %q", DefaultEndpoint, got)
	}
	if got := ResolveEndpoint("https://mps.internal.example.com/"); got != "https://mps.internal.example.com" {
		t.Fatalf("expected custom BaseURL to be preserved, got %q", got)
	}

	putURL, putErr := PresignCOSPutStagingURL("ap-guangzhou", "example-media-1250000000", inKey, "AKID1", "SK1", time.Unix(1700000000, 0), 10*time.Minute)
	const wantPresignedPutURL = "https://example-media-1250000000.cos.ap-guangzhou.myqcloud.com/mps-transient/v1/245504585f0b26f623b26122373733d0-in.mov?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKID1%2F20231114%2Fap-guangzhou%2Fs3%2Faws4_request&X-Amz-Date=20231114T221320Z&X-Amz-Expires=600&X-Amz-SignedHeaders=host%3Bx-cos-forbid-overwrite&X-Amz-Signature=ba62673a39f4029dfa58d37504889c6245bba28c91a4ccf698ddfad3d046935a"
	if putErr != nil || putURL != wantPresignedPutURL {
		t.Fatalf("unexpected presigned PUT URL:\ngot:  %q\nwant: %q\nerr:  %v", putURL, wantPresignedPutURL, putErr)
	}
	putURL2, _ := PresignCOSPutStagingURL("ap-guangzhou", "example-media-1250000000", inKey, "AKID1", "SK1", time.Unix(1700000000, 0), 10*time.Minute)
	if putURL != putURL2 {
		t.Fatalf("PresignCOSPutStagingURL is not deterministic")
	}
	if _, badErr := PresignCOSPutStagingURL("ap-guangzhou", "example-media-1250000000", clean, "AKID1", "SK1", time.Unix(1700000000, 0), 10*time.Minute); badErr == nil {
		t.Fatalf("expected output key without -in suffix to be rejected by PresignCOSPutStagingURL")
	}
	putURL900, putErr900 := PresignCOSPutStagingURL("ap-guangzhou", "example-media-1250000000", inKey, "AKID1", "SK1", time.Unix(1700000000, 0), 15*time.Minute)
	if putErr900 != nil || !strings.Contains(putURL900, "X-Amz-Expires=900") {
		t.Fatalf("expected 15m presigned PUT to preserve X-Amz-Expires=900, got url=%q err=%v", putURL900, putErr900)
	}
	putURLClamped, putErrClamped := PresignCOSPutStagingURL("ap-guangzhou", "example-media-1250000000", inKey, "AKID1", "SK1", time.Unix(1700000000, 0), 30*time.Minute)
	if putErrClamped != nil || !strings.Contains(putURLClamped, "X-Amz-Expires=1200") {
		t.Fatalf("expected >20m presigned PUT to clamp to X-Amz-Expires=1200, got url=%q err=%v", putURLClamped, putErrClamped)
	}
}

type mockRoundTripper func(*http.Request) (*http.Response, error)

func (f mockRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestValidStagingSubtitlePathAndBoundedRead(t *testing.T) {
	cleanSRT, fmtSRT, ok := ValidStagingSubtitlePath("/mps-transient/v1/sub_origin.srt")
	if !ok || cleanSRT != "mps-transient/v1/sub_origin.srt" || fmtSRT != "srt" {
		t.Fatalf("expected valid srt subtitle path, got ok=%v clean=%q fmt=%q", ok, cleanSRT, fmtSRT)
	}
	cleanVTT, fmtVTT, ok := ValidStagingSubtitlePath("mps-transient/v1/sub_trans.VTT")
	if !ok || cleanVTT != "mps-transient/v1/sub_trans.VTT" || fmtVTT != "vtt" {
		t.Fatalf("expected valid vtt subtitle path, got ok=%v clean=%q fmt=%q", ok, cleanVTT, fmtVTT)
	}
	for _, bad := range []string{
		"",
		"/other-prefix/sub.srt",
		"/mps-transient/v1/../secret.srt",
		"/mps-transient/v1/video.mp4",
	} {
		if _, _, ok := ValidStagingSubtitlePath(bad); ok {
			t.Fatalf("expected %q to be rejected by ValidStagingSubtitlePath", bad)
		}
	}

	okClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("1\n00:00:00,000 --> 00:00:02,000\nHello World\n")),
			}, nil
		}),
	}
	txt, ext, err := ReadCOSStagingSubtitle(context.Background(), okClient, "ap-guangzhou", "example-media-1250000000", "/mps-transient/v1/out.srt", "AKID1", "SK1", time.Unix(1700000000, 0))
	if err != nil || ext != "srt" || !strings.Contains(txt, "Hello World") {
		t.Fatalf("unexpected ReadCOSStagingSubtitle result: ext=%q txt=%q err=%v", ext, txt, err)
	}

	oversizeClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(strings.Repeat("x", MaxStagingSubtitleBytes+10))),
			}, nil
		}),
	}
	if _, _, err := ReadCOSStagingSubtitle(context.Background(), oversizeClient, "ap-guangzhou", "example-media-1250000000", "/mps-transient/v1/out.srt", "AKID1", "SK1", time.Unix(1700000000, 0)); err == nil {
		t.Fatalf("expected oversized subtitle file (>512KiB) to be rejected")
	}
}
