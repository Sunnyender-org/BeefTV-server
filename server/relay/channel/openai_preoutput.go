package channel

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

var ErrOpenAIPreOutputTimeout = errors.New("upstream did not produce a usable stream event within 40 seconds")

const OpenAIPreOutputTimeout = 40 * time.Second

// Hosted tools may already have executed externally before emitting a frame;
// opaque prior response IDs cannot be reconstructed on a different provider.
func CanProbeOpenAIPreOutput(c *gin.Context, info *relaycommon.RelayInfo, wireRequest *http.Request) bool {
	if info == nil || info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeOpenAI ||
		!strings.HasPrefix(info.UpstreamModelName, "gpt-") || strings.Contains(info.UpstreamModelName, "image") || strings.Contains(info.UpstreamModelName, "-search-preview") {
		return false
	}
	if c != nil {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return false
		}
		raw, err := storage.Bytes()
		if err != nil || !safeOpenAIPreOutputPayload(raw) {
			return false
		}
		// Channel overrides may add hosted work after DTO conversion. Inspect
		// the replayable final wire payload too, without consuming its reader.
		if wireRequest == nil || wireRequest.GetBody == nil {
			return false
		}
		body, err := wireRequest.GetBody()
		if err != nil {
			return false
		}
		wire, err := io.ReadAll(body)
		_ = body.Close()
		return err == nil && safeOpenAIPreOutputPayload(wire)
	}
	if info.Request == nil {
		return true
	}
	raw, err := common.Marshal(info.Request)
	if err != nil {
		return false
	}
	return safeOpenAIPreOutputPayload(raw)
}

func safeOpenAIPreOutputPayload(raw []byte) bool {
	if !gjson.ValidBytes(raw) {
		return false
	}
	if gjson.GetBytes(raw, "previous_response_id").String() != "" || gjson.GetBytes(raw, "background").Bool() {
		return false
	}
	for _, field := range []string{"conversation", "web_search_options"} {
		v := gjson.GetBytes(raw, field)
		if v.Exists() && v.Type != gjson.Null && v.Raw != "\"\"" {
			return false
		}
	}
	for _, tool := range gjson.GetBytes(raw, "tools").Array() {
		if tool.Get("type").String() != "function" {
			return false
		}
	}
	return true
}

// Only ordinary GPT SSE uses this gate. Unary generation, images, and the
// stateful CPA runtimes retain their own execution/cancellation contracts.
func armOpenAIPreOutput(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) (*http.Request, func()) {
	return armOpenAIPreOutputWithTimeout(c, req, info, OpenAIPreOutputTimeout)
}

func armOpenAIPreOutputWithTimeout(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo, timeout time.Duration) (*http.Request, func()) {
	if !CanProbeOpenAIPreOutput(c, info, req) || !info.IsStream ||
		!(strings.HasSuffix(req.URL.Path, "/responses") || strings.HasSuffix(req.URL.Path, "/chat/completions")) {
		return req, nil
	}
	info.OpenAIPreOutputProbe = true
	info.EnableUpstreamOutputTracking()
	ctx, cancel := context.WithCancelCause(req.Context())
	cancelBeforeOutput := info.CaptureUpstreamCancelGuard()
	timer := time.AfterFunc(timeout, func() {
		cancelBeforeOutput(func() { cancel(ErrOpenAIPreOutputTimeout) })
	})
	return req.WithContext(ctx), func() { timer.Stop(); cancel(nil) }
}
