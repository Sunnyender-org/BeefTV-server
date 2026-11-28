package gpt_image

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/tidwall/gjson"
)

// image.go — bounded image SSE and response body parsing helpers.

const (
	// MaxImageResultBytes matches the durable online Artifact limit. The wire
	// envelope is larger because a 20 MiB image expands under base64 and still
	// needs bounded JSON/SSE metadata overhead.
	MaxImageResultBytes   = 20 << 20
	MaxImageResponseBytes = ((MaxImageResultBytes + 2) / 3 * 4) + (1 << 20)
)

var ErrImageResponseTooLarge = errors.New("gpt_image:response exceeds maximum allowed size")

type imageOutput struct {
	B64      string
	MimeType string
}

func ParseImageSSE(ctx context.Context, resp *http.Response, responseFormat string) ([]byte, error) {
	return parseImageSSE(ctx, resp, responseFormat, false)
}

// ParseImageSSEBounded is the durable online worker seam. Unlike the legacy
// synchronous parser, it caps both the upstream wire envelope and decoded
// image bytes before returning an OpenAI-compatible response.
func ParseImageSSEBounded(ctx context.Context, resp *http.Response, responseFormat string) ([]byte, error) {
	return parseImageSSE(ctx, resp, responseFormat, true)
}

func parseImageSSE(ctx context.Context, resp *http.Response, responseFormat string, bounded bool) ([]byte, error) {
	outs, err := collectImageSSE(ctx, resp, bounded)
	if err != nil {
		return nil, err
	}
	if bounded {
		return buildOpenAIImageJSONBounded(outs, responseFormat)
	}
	return buildOpenAIImageJSON(outs, responseFormat)
}

// collectImageSSE drains one upstream SSE stream and returns the images it
// carried. It is the shared primitive behind the synchronous parser and the
// n>1 fan-out, which merges several streams into one response.
func collectImageSSE(ctx context.Context, resp *http.Response, bounded bool) ([]imageOutput, error) {
	if resp == nil || resp.Body == nil {
		return nil, errors.New("gpt_image:nil response body")
	}

	// Watchdog: closes resp.Body on ctx cancel so scanner.Scan() returns
	// promptly. Goroutine captures only stdlib types (context.Context +
	// *http.Response.Body), neither of which is pooled/reused — safe to
	// share across goroutines for the duration of this function. The
	// `done` channel is closed via defer when ParseImageSSE returns so the
	// goroutine exits cleanly even on the success path.
	watchdogDone := make(chan struct{})
	defer close(watchdogDone)
	go func() {
		select {
		case <-ctx.Done():
			_ = resp.Body.Close()
		case <-watchdogDone:
		}
	}()

	pending := []imageOutput{}
	imageActivity := false
	// bufio.Scanner has a hard token-size cap that we'd have to set to an
	// arbitrary large value (and 4096x4096 PNG base64 can blow past 16MB,
	// triggering "token too long" misreporting). Use bufio.Reader.ReadString
	// instead — it has no per-line cap, just grows the internal buffer.
	var limitedBody *io.LimitedReader
	var bodyReader io.Reader = resp.Body
	if bounded {
		limitedBody = &io.LimitedReader{R: resp.Body, N: int64(MaxImageResponseBytes) + 1}
		bodyReader = limitedBody
	}
	reader := bufio.NewReaderSize(bodyReader, 64*1024)

	for {
		// Cheap belt-and-braces. The watchdog will also close resp.Body
		// on ctx.Done() so the next ReadString returns; this just lets us
		// short-circuit between buffered events.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		raw, readErr := reader.ReadString('\n')
		if limitedBody != nil {
			if consumed := int64(MaxImageResponseBytes+1) - limitedBody.N; consumed > int64(MaxImageResponseBytes) {
				return nil, ErrImageResponseTooLarge
			}
		}
		// Process whatever we got even on EOF — the last event may not
		// have had a trailing newline.
		line := strings.TrimRight(raw, "\r\n")
		// SSE permits both "data: value" (one space) and "data:value" per spec.
		var data []byte
		if strings.HasPrefix(line, "data: ") {
			data = []byte(line[len("data: "):])
		} else if strings.HasPrefix(line, "data:") {
			data = []byte(line[len("data:"):])
		}

		// Process the event (if any) before handling readErr, so a final
		// response.completed delivered without a trailing newline still wins.
		if len(data) > 0 && string(data) != "[DONE]" {
			eventType := gjson.GetBytes(data, "type").String()
			if strings.HasPrefix(eventType, "response.image_generation_call.") ||
				(strings.HasPrefix(eventType, "response.output_item.") && gjson.GetBytes(data, "item.type").String() == "image_generation_call") {
				imageActivity = true
			}
			switch eventType {
			case "response.image_generation_call.partial_image":
				// Skip partial frames — clients are waiting for the synchronous
				// /v1/images/generations response, not an SSE stream.

			case "response.output_item.done":
				if out, ok := extractImageFromOutputItemDone(data); ok {
					pending = append(pending, out)
				}

			case "response.completed":
				results := extractImagesFromResponseCompleted(data)
				if len(results) == 0 {
					results = pending // fallback when canonical output is missing
				}
				if len(results) == 0 {
					return nil, errors.New("gpt_image:response.completed contained no image output")
				}
				return results, nil

			case "error", "response.failed":
				if bounded {
					return nil, parseOnlineWorkerProviderError(data)
				}
				cause := parseUpstreamError(data)
				code := gjson.GetBytes(data, "error.code").String()
				if eventType == "response.failed" {
					code = gjson.GetBytes(data, "response.error.code").String()
				}
				// A terminal payload can also carry image output without earlier
				// output-item events. Such a stream is not a pre-generation rejection.
				gjson.GetBytes(data, "response.output").ForEach(func(_, item gjson.Result) bool {
					if item.Get("type").String() == "image_generation_call" {
						imageActivity = true
					}
					return true
				})
				status := gjson.GetBytes(data, "response.status").String()
				if gjson.ValidBytes(data) && !imageActivity && (status == "" || status == "failed") && code == "server_is_overloaded" {
					return nil, &types.ImageSubmissionRejection{Cause: cause, Reason: types.ImageRejectionCapacity}
				}
				return nil, cause
			}
		}

		if readErr == nil {
			continue
		}
		// We hit a read terminator. Decide whether it's a clean EOF (where
		// the pending fallback is reasonable) or a real transport error
		// (where pending could mask data corruption — surface the error).
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			if len(pending) > 0 {
				return pending, nil
			}
			return nil, errors.New("gpt_image:stream disconnected before completion")
		}
		// Other errors (network read failure, partial body): don't fall back
		// to pending — that risks emitting a corrupted image as if it were
		// the final result. Bubble the error up instead.
		return nil, fmt.Errorf("gpt_image:stream read error: %w", readErr)
	}
}

type onlineWorkerProviderError struct {
	statusCode int
	rateLimit  bool
	permanent  bool
}

func (e *onlineWorkerProviderError) Error() string {
	return "gpt_image online provider reported failure"
}

func (e *onlineWorkerProviderError) OnlineExperienceStatusCode() int {
	if e == nil {
		return 0
	}
	return e.statusCode
}

func (e *onlineWorkerProviderError) OnlineExperienceSafeToRetry() bool {
	return false
}

func (e *onlineWorkerProviderError) OnlineExperienceRateLimited() bool {
	return e != nil && e.rateLimit
}

func (e *onlineWorkerProviderError) OnlineExperiencePermanentChannelFailure() bool {
	return e != nil && e.permanent
}

func parseOnlineWorkerProviderError(eventData []byte) error {
	code := gjson.GetBytes(eventData, "error.code").String()
	errType := gjson.GetBytes(eventData, "error.type").String()
	message := gjson.GetBytes(eventData, "error.message").String()
	if code == "" {
		code = gjson.GetBytes(eventData, "response.error.code").String()
	}
	if errType == "" {
		errType = gjson.GetBytes(eventData, "response.error.type").String()
	}
	if message == "" {
		message = gjson.GetBytes(eventData, "response.error.message").String()
	}
	lower := strings.ToLower(code + " " + errType + " " + message)
	providerErr := &onlineWorkerProviderError{statusCode: http.StatusBadGateway}
	switch {
	case strings.Contains(lower, "rate_limit"), strings.Contains(lower, "rate limit"),
		strings.Contains(lower, "too many requests"), strings.Contains(lower, "usage limit"):
		providerErr.statusCode = http.StatusTooManyRequests
		providerErr.rateLimit = true
	case strings.Contains(lower, "invalid_api_key"), strings.Contains(lower, "unauthorized"),
		strings.Contains(lower, "authentication"), strings.Contains(lower, "account_deactivated"):
		providerErr.statusCode = http.StatusUnauthorized
		providerErr.permanent = true
	case strings.Contains(lower, "permission_denied"), strings.Contains(lower, "permission denied"),
		strings.Contains(lower, "model_not_found"), strings.Contains(lower, "model not found"),
		strings.Contains(lower, "access denied"):
		providerErr.statusCode = http.StatusForbidden
		providerErr.permanent = true
	}
	return providerErr
}

// ReadImageResponseBody applies the same hard wire limit to non-SSE JSON
// responses. It intentionally returns a stable error without body content.
func ReadImageResponseBody(reader io.Reader) ([]byte, error) {
	if reader == nil {
		return nil, errors.New("gpt_image:nil response body")
	}
	body, err := io.ReadAll(io.LimitReader(reader, int64(MaxImageResponseBytes)+1))
	if err != nil {
		return nil, errors.New("gpt_image:response read failed")
	}
	if len(body) > MaxImageResponseBytes {
		return nil, ErrImageResponseTooLarge
	}
	return body, nil
}

func extractImageFromOutputItemDone(eventData []byte) (imageOutput, bool) {
	item := gjson.GetBytes(eventData, "item")
	if !item.Exists() {
		return imageOutput{}, false
	}
	if item.Get("type").String() != "image_generation_call" {
		return imageOutput{}, false
	}
	result := strings.TrimSpace(item.Get("result").String())
	if result == "" {
		return imageOutput{}, false
	}
	return imageOutput{
		B64:      result,
		MimeType: mimeFromOutputFormat(item.Get("output_format").String()),
	}, true
}

func extractImagesFromResponseCompleted(eventData []byte) []imageOutput {
	output := gjson.GetBytes(eventData, "response.output")
	if !output.IsArray() {
		return nil
	}
	var outs []imageOutput
	output.ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() != "image_generation_call" {
			return true
		}
		result := strings.TrimSpace(item.Get("result").String())
		if result == "" {
			return true
		}
		outs = append(outs, imageOutput{
			B64:      result,
			MimeType: mimeFromOutputFormat(item.Get("output_format").String()),
		})
		return true
	})
	return outs
}

func mimeFromOutputFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "jpeg", "jpg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	case "", "png":
		return "image/png"
	default:
		return "image/png"
	}
}

// parseUpstreamError extracts a useful error from an upstream `error` or
// `response.failed` SSE event. When the error indicates the main model is
// unavailable, we wrap it with a hint pointing at the channel setting that
// admins can use to override — saves a round of 1st-line debugging.
func parseUpstreamError(eventData []byte) error {
	msg := gjson.GetBytes(eventData, "error.message").String()
	code := gjson.GetBytes(eventData, "error.code").String()
	errType := gjson.GetBytes(eventData, "error.type").String()
	if msg == "" {
		msg = gjson.GetBytes(eventData, "response.error.message").String()
	}
	if code == "" {
		code = gjson.GetBytes(eventData, "response.error.code").String()
	}
	if msg == "" {
		msg = "upstream error (no message)"
	}

	lower := strings.ToLower(msg + " " + code + " " + errType)
	if strings.Contains(lower, "model_not_found") || strings.Contains(lower, "model not found") {
		return fmt.Errorf("gpt_image:%s. Admin can override the driving model via channel setting `gpt_image_main_model`", msg)
	}
	if strings.Contains(lower, "permission_denied") || strings.Contains(lower, "permission denied") {
		return fmt.Errorf("gpt_image:%s. The ChatGPT account may lack access to the configured gpt_image_main_model; admin can override via channel setting", msg)
	}
	if code != "" {
		return fmt.Errorf("gpt_image upstream error (%s): %s", code, msg)
	}
	return fmt.Errorf("gpt_image upstream error: %s", msg)
}

// ─── OpenAI-compatible response building ───────────────────────────────────

// buildOpenAIImageJSON formats the parsed images into the same shape the
// chatgpt_web channel returns, so image_handler.go's downstream logic
// (counting, billing, usage construction) doesn't notice the swap.
func buildOpenAIImageJSON(outs []imageOutput, responseFormat string) ([]byte, error) {
	return buildOpenAIImageJSONWithLimit(outs, responseFormat, 0)
}

func buildOpenAIImageJSONBounded(outs []imageOutput, responseFormat string) ([]byte, error) {
	return buildOpenAIImageJSONWithLimit(outs, responseFormat, MaxImageResultBytes)
}

func buildOpenAIImageJSONWithLimit(outs []imageOutput, responseFormat string, maxResultBytes int) ([]byte, error) {
	rf := strings.ToLower(strings.TrimSpace(responseFormat))
	if rf == "" {
		rf = "url"
	}
	created := time.Now().Unix()
	publicBase := strings.TrimRight(system_setting.ServerAddress, "/")

	data := make([]map[string]any, 0, len(outs))
	for _, o := range outs {
		entry := map[string]any{}
		raw, err := decodeImageOutput(o.B64, maxResultBytes)
		if err != nil {
			return nil, err
		}
		switch rf {
		case "b64_json":
			entry["b64_json"] = o.B64
		default: // "url"
			token, cerr := CacheImage(raw, o.MimeType)
			if cerr != nil {
				// Fall back to inline data URI rather than failing the whole
				// request — same approach chatgpt_web takes when its cache
				// store rejects the write.
				entry["url"] = "data:" + o.MimeType + ";base64," + o.B64
			} else {
				proxyURL := "/v1/images/proxy?t=" + token
				if publicBase != "" {
					proxyURL = publicBase + proxyURL
				}
				entry["url"] = proxyURL
			}
		}
		data = append(data, entry)
	}

	payload := map[string]any{
		"created": created,
		"data":    data,
	}
	out, err := common.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("gpt_image:marshal response: %w", err)
	}
	return out, nil
}

func decodeImageOutput(encoded string, maxResultBytes int) ([]byte, error) {
	if maxResultBytes > 0 && len(encoded) > base64.StdEncoding.EncodedLen(maxResultBytes) {
		return nil, ErrImageResponseTooLarge
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("gpt_image:upstream returned non-base64 result: %w", err)
	}
	if maxResultBytes > 0 && len(raw) > maxResultBytes {
		return nil, ErrImageResponseTooLarge
	}
	return raw, nil
}

// ─── adaptor-side helpers exposed for tests ────────────────────────────────

// ReadResponseBodyForTest is a test seam (not used in production) that lets
// adaptor_test.go drive ParseImageSSE against a fixture *http.Response built
// from a string. Kept in image.go (not _test.go) to avoid Go's "_test files
// can't expose helpers to another package" trap.
func ReadResponseBodyForTest(body io.Reader) *http.Response {
	return &http.Response{
		Body:       io.NopCloser(body),
		StatusCode: 200,
		Header:     http.Header{},
	}
}
