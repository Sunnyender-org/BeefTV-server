package gpt_image

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
)

// ─── BuildImageResponsesBody tests ─────────────────────────────────────────

// fakeBody is a minimal io.ReadCloser that yields a fixed string then EOF.
type fakeBody struct {
	*strings.Reader
}

func (fakeBody) Close() error { return nil }

func newFakeResponse(sseText string) *http.Response {
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{},
		Body:       fakeBody{Reader: strings.NewReader(sseText)},
	}
}

const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func TestParseImageSSE_HappyPath_FromCompleted(t *testing.T) {
	sse := "data: {\"type\":\"response.created\"}\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"output\":[" +
		"{\"type\":\"image_generation_call\",\"result\":\"" + tinyPNG + "\",\"output_format\":\"png\"}" +
		"]}}\n"

	body, err := ParseImageSSE(context.Background(), newFakeResponse(sse), "b64_json")
	if err != nil {
		t.Fatalf("ParseImageSSE: %v", err)
	}
	var resp struct {
		Created int64 `json:"created"`
		Data    []struct {
			B64Json string `json:"b64_json"`
			Url     string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Data) != 1 {
		t.Fatalf("expected 1 image, got %d", len(resp.Data))
	}
	if resp.Data[0].B64Json != tinyPNG {
		t.Errorf("expected b64 to be passed through verbatim")
	}
	if resp.Created == 0 {
		t.Error("expected created timestamp")
	}
}

func TestParseImageSSE_PendingFallback_OutputItemDoneWithoutCompleted(t *testing.T) {
	// Upstream emits output_item.done then EOF, never sending response.completed.
	// We must still return the buffered image (codex2api's known mitigation).
	sse := "data: {\"type\":\"response.output_item.done\"," +
		"\"item\":{\"type\":\"image_generation_call\",\"result\":\"" + tinyPNG + "\",\"output_format\":\"png\"}}\n"

	body, err := ParseImageSSE(context.Background(), newFakeResponse(sse), "b64_json")
	if err != nil {
		t.Fatalf("expected pending fallback success, got %v", err)
	}
	if !strings.Contains(string(body), tinyPNG) {
		t.Errorf("expected pending image to be returned")
	}
}

func TestParseImageSSE_NoImageInCompleted_NoFallback_Errors(t *testing.T) {
	sse := "data: {\"type\":\"response.completed\",\"response\":{\"output\":[]}}\n"
	_, err := ParseImageSSE(context.Background(), newFakeResponse(sse), "b64_json")
	if err == nil {
		t.Fatal("expected error when completed has no image and pending is empty")
	}
}

func TestParseImageSSE_UpstreamError(t *testing.T) {
	sse := "data: {\"type\":\"error\",\"error\":{\"message\":\"upstream blew up\",\"code\":\"foo\"}}\n"
	_, err := ParseImageSSE(context.Background(), newFakeResponse(sse), "b64_json")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "blew up") {
		t.Errorf("expected upstream message to bubble up, got %v", err)
	}
}

func TestOnlineExperienceParseImageSSEProviderFailureIsRedactedHealthMetadata(t *testing.T) {
	const secret = "PRIVATE_RATE_LIMIT_BODY_59"
	sse := `data: {"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded","message":"` + secret + `"}}}` + "\n\n"
	_, err := ParseImageSSEBounded(context.Background(), newFakeResponse(sse), "b64_json")
	if err == nil {
		t.Fatal("expected provider failure")
	}
	var statusErr interface {
		OnlineExperienceStatusCode() int
		OnlineExperienceSafeToRetry() bool
	}
	if !errors.As(err, &statusErr) {
		t.Fatalf("missing provider status metadata: %T %v", err, err)
	}
	if statusErr.OnlineExperienceStatusCode() != http.StatusTooManyRequests || statusErr.OnlineExperienceSafeToRetry() {
		t.Fatalf("status=%d safe=%v", statusErr.OnlineExperienceStatusCode(), statusErr.OnlineExperienceSafeToRetry())
	}
	var rateLimited interface{ OnlineExperienceRateLimited() bool }
	if !errors.As(err, &rateLimited) || !rateLimited.OnlineExperienceRateLimited() {
		t.Fatal("missing rate-limit health metadata")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("provider error leaked body: %v", err)
	}
}

func TestParseImageSSE_ModelNotFoundHint(t *testing.T) {
	sse := "data: {\"type\":\"error\",\"error\":{\"message\":\"The model 'gpt-5.4-mini' does not exist\",\"code\":\"model_not_found\"}}\n"
	_, err := ParseImageSSE(context.Background(), newFakeResponse(sse), "b64_json")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "gpt_image_main_model") {
		t.Errorf("expected hint about gpt_image_main_model, got %v", err)
	}
}

func TestParseImageSSE_ContextCanceled(t *testing.T) {
	// A reader that blocks until ctx is done. ParseImageSSE should return
	// promptly with ctx.Err() (or "use of closed network connection" if the
	// watchdog had to close the body — but in this synthetic test there's no
	// watchdog, so the cooperative select branch in ParseImageSSE handles it).
	pr, pw := io.Pipe()
	go func() {
		// Slow trickle: emit one event then block.
		_, _ = pw.Write([]byte("data: {\"type\":\"response.created\"}\n"))
		// Don't close — pipe stays open until we PipeWriter.Close() below.
		<-time.After(10 * time.Second) // simulate stalled upstream
		_ = pw.Close()
	}()
	resp := &http.Response{
		StatusCode: 200,
		Header:     http.Header{},
		Body:       pr,
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// Cancel after the first event is consumed but before any image
		// arrives. 50ms is enough for the scanner to read one line.
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err := ParseImageSSE(ctx, resp, "b64_json")
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error from cancelled ctx")
	}
	// Without the production watchdog, cancellation is detected on the
	// next scanner.Scan() boundary; bound is generous (1s) to keep the
	// test stable on slow CI without making real bugs slip through.
	if elapsed > time.Second {
		t.Errorf("ctx cancel took %v, expected < 1s", elapsed)
	}
	if !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "context canceled") {
		t.Logf("note: got error %v (acceptable if it bubbles as a read error)", err)
	}
}

// TestParseImageSSE_OversizedPayload pins the regression: the original
// implementation used bufio.Scanner with a 16MB cap, which "token too long"d
// on 4Kx4K base64 PNGs (>20MB). After switching to bufio.Reader.ReadString,
// A large but in-contract wire event must still round-trip cleanly.
func TestParseImageSSE_OversizedPayload(t *testing.T) {
	// 20MB of valid base64 — well past the old 16MB scanner cap.
	huge := strings.Repeat("A", 20*1024*1024)
	sse := "data: {\"type\":\"response.completed\",\"response\":{\"output\":[" +
		"{\"type\":\"image_generation_call\",\"result\":\"" + huge + "\",\"output_format\":\"png\"}" +
		"]}}\n"
	body, err := ParseImageSSE(context.Background(), newFakeResponse(sse), "b64_json")
	if err != nil {
		t.Fatalf("expected large legacy payload to round-trip, got error: %v", err)
	}
	if len(body) < 20*1024*1024 {
		t.Errorf("response body smaller than payload — likely truncated: got %d bytes", len(body))
	}
}

func TestOnlineExperienceImageSSEAndDirectJSONRejectHardLimit(t *testing.T) {
	oversized := strings.Repeat("A", MaxImageResponseBytes+1)
	sse := "data: " + oversized + "\n"
	_, err := ParseImageSSEBounded(context.Background(), newFakeResponse(sse), "b64_json")
	if !errors.Is(err, ErrImageResponseTooLarge) {
		t.Fatalf("expected stable SSE size error, got %v", err)
	}

	_, err = ReadImageResponseBody(strings.NewReader(oversized))
	if !errors.Is(err, ErrImageResponseTooLarge) {
		t.Fatalf("expected stable direct JSON size error, got %v", err)
	}
}

func TestOnlineExperienceImageOutputRejectsDecodedBytesOverHardLimit(t *testing.T) {
	encoded := strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxImageResultBytes+1))
	_, err := buildOpenAIImageJSONBounded([]imageOutput{{B64: encoded, MimeType: "image/png"}}, "b64_json")
	if !errors.Is(err, ErrImageResponseTooLarge) {
		t.Fatalf("expected stable decoded image size error, got %v", err)
	}
}

// TestParseImageSSE_NoSpaceAfterDataPrefix exercises the SSE-spec-permitted
// "data:value" form (no space after colon). Some upstreams omit the space;
// missing this would silently drop events and surface as "no image output".
func TestParseImageSSE_NoSpaceAfterDataPrefix(t *testing.T) {
	sse := "data:{\"type\":\"response.completed\",\"response\":{\"output\":[" +
		"{\"type\":\"image_generation_call\",\"result\":\"" + tinyPNG + "\",\"output_format\":\"png\"}" +
		"]}}\n"
	if _, err := ParseImageSSE(context.Background(), newFakeResponse(sse), "b64_json"); err != nil {
		t.Fatalf("expected no-space prefix to be accepted, got %v", err)
	}
}

// TestParseImageSSE_TransportErrorDoesNotMaskAsPending verifies that a non-
// EOF read error surfaces verbatim instead of silently emitting whatever
// pending image we'd buffered. Mid-stream corruption shouldn't be treated as
// "good enough, ship it".
func TestParseImageSSE_TransportErrorDoesNotMaskAsPending(t *testing.T) {
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("data: {\"type\":\"response.output_item.done\"," +
			"\"item\":{\"type\":\"image_generation_call\",\"result\":\"" + tinyPNG + "\",\"output_format\":\"png\"}}\n"))
		// Inject a non-EOF error mid-stream.
		_ = pw.CloseWithError(errors.New("simulated transport reset"))
	}()
	resp := &http.Response{StatusCode: 200, Header: http.Header{}, Body: pr}
	_, err := ParseImageSSE(context.Background(), resp, "b64_json")
	if err == nil {
		t.Fatal("expected transport error to be surfaced, not masked by pending fallback")
	}
	if !strings.Contains(err.Error(), "transport reset") && !strings.Contains(err.Error(), "stream read error") {
		t.Errorf("expected transport error in message, got %v", err)
	}
}

func TestParseImageSSE_EOFWithoutData(t *testing.T) {
	// Empty stream — connection closed before any event was emitted.
	_, err := ParseImageSSE(context.Background(), newFakeResponse(""), "b64_json")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "disconnected") {
		t.Errorf("expected 'disconnected' in error, got %v", err)
	}
}

// ─── buildOpenAIImageJSON tests ────────────────────────────────────────────

func TestBuildOpenAIImageJSON_B64Mode(t *testing.T) {
	out := []imageOutput{{B64: tinyPNG, MimeType: "image/png"}}
	body, err := buildOpenAIImageJSON(out, "b64_json")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !strings.Contains(string(body), tinyPNG) {
		t.Error("expected b64 inline")
	}
	if strings.Contains(string(body), "/v1/images/proxy") {
		t.Error("did not expect proxy URL in b64 mode")
	}
}

func TestBuildOpenAIImageJSON_RejectsCorruptB64(t *testing.T) {
	out := []imageOutput{{B64: "not-valid-base64!!!", MimeType: "image/png"}}
	if _, err := buildOpenAIImageJSON(out, "b64_json"); err == nil {
		t.Error("expected error for corrupt base64")
	}
}

// ─── round-trip sanity: build → SSE-mock → parse ───────────────────────────

func TestImageOverloadRejectionRequiresNoImageActivity(t *testing.T) {
	for _, event := range []string{
		`{"type":"error","error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later."}}`,
		`{"type":"response.failed","response":{"error":{"code":"server_is_overloaded","message":"overloaded"}}}`,
	} {
		for _, prefix := range []string{"", `{"type":"response.created"}`,
			`{"type":"response.image_generation_call.partial_image","partial_image_b64":"abc"}`,
			`{"type":"response.image_generation_call.in_progress"}`,
			`{"type":"response.output_item.added","item":{"type":"image_generation_call"}}`,
			`{"type":"response.output_item.done","item":{"type":"image_generation_call","result":"abc"}}`,
		} {
			for _, skip := range []bool{false, true} {
				t.Run(event+prefix+fmt.Sprint(skip), func(t *testing.T) {
					sse := "data: " + event + "\n"
					if prefix != "" {
						sse = "data: " + prefix + "\n" + sse
					}
					_, cause := ParseImageSSE(context.Background(), newFakeResponse(sse), "b64_json")
					require.Error(t, cause)
					err := types.NewError(cause, types.ErrorCodeBadResponse)
					if skip {
						types.MarkSkipRetryError(err)
					}
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
					service.ApplyImageRetryPolicy(c, err, http.StatusOK)
					safe := (prefix == "" || strings.Contains(prefix, "response.created")) && !skip
					require.Equal(t, !safe, c.GetBool(service.ImageNoRetryKey))
					require.Equal(t, !safe, c.GetBool(service.ImageResultUnknownKey))
					service.PresentRelayErrorForUser(c, err)
					if safe {
						require.Equal(t, types.ErrorCodeUpstreamCrowded, err.GetErrorCode())
					} else {
						require.Equal(t, types.ErrorCode("image_result_unknown"), err.GetErrorCode())
					}
				})
			}
		}
	}
}

func TestImageOverloadMalformedOrPendingEventRemainsUnknown(t *testing.T) {
	for _, event := range []string{
		`{"type":"error","error":{"code":"server_is_overloaded"}`,
		`{"type":"response.failed","response":{"status":"in_progress","error":{"code":"server_is_overloaded"}}}`,
		`{"type":"response.failed","response":{"error":{"code":"server_is_overloaded"},"output":[{"type":"image_generation_call","result":"abc"}]}}`,
	} {
		_, cause := ParseImageSSE(context.Background(), newFakeResponse("data: "+event+"\n"), "b64_json")
		require.Error(t, cause)
		var rejected *types.ImageSubmissionRejection
		require.False(t, errors.As(cause, &rejected))
	}
}
