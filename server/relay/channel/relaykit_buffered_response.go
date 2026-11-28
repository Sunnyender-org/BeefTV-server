package channel

import (
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/kitbridge"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func RelayKitBufferedResponses(c *gin.Context, resp *http.Response, info *rc.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	// The scanner prepares SSE headers even though this client expects JSON.
	// Restore them on failures so the controller's error body is also JSON.
	defer func() {
		if !c.Writer.Written() {
			c.Header("Content-Type", "application/json")
			for _, header := range []string{"Transfer-Encoding", "Connection", "X-Accel-Buffering"} {
				c.Writer.Header().Del(header)
			}
		}
	}()
	if resp == nil || resp.Body == nil {
		return nil, kitResponseError(http.ErrBodyNotAllowed)
	}
	defer service.CloseResponseBodyGracefully(resp)
	buffer, err := kitbridge.NewResponsesBuffer(c, info, helper.GetResponseID(c))
	if err != nil {
		return nil, kitResponseError(err)
	}
	var apiErr *types.NewAPIError
	disablePing := info.DisablePing
	info.DisablePing = true // The downstream response is JSON; SSE pings cannot be written.
	defer func() { info.DisablePing = disablePing }()
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if apiErr = kitUpstreamError(c, info, []byte(data)); apiErr != nil {
			sr.Stop(apiErr)
			return
		}
		if err := buffer.Consume(c, []byte(data)); err != nil {
			apiErr = kitResponseError(err)
			sr.Stop(apiErr)
		}
	})
	if apiErr != nil {
		return nil, apiErr
	}
	valid := info.StreamStatus != nil && info.StreamStatus.IsNormalEnd() && !info.StreamStatus.HasErrors() && info.StreamStatus.ReceivedChunks > 0
	out, usage, err := buffer.Finish(c, valid)
	if err != nil {
		return nil, kitResponseError(err)
	}
	if usage == nil || usage.TotalTokens == 0 {
		usage = service.ResponseText2Usage(c, buffer.UsageText(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		out, err = kitbridge.PatchUsage(out, info.RelayFormat, usage)
		if err != nil {
			return nil, kitResponseError(err)
		}
	}
	out, err = kitbridge.PatchWarning(out, info.RelayFormat, service.ConsumeRiskVisibleWarning(c), false)
	if err != nil {
		return nil, kitResponseError(err)
	}
	resp.Header = resp.Header.Clone()
	if resp.Header == nil {
		resp.Header = make(http.Header)
	}
	resp.Header.Set("Content-Type", "application/json")
	c.Header("Content-Type", "application/json")
	// Stream scanner prepared SSE headers, but no downstream bytes were sent.
	for _, header := range []string{"Transfer-Encoding", "Connection", "X-Accel-Buffering"} {
		resp.Header.Del(header)
		c.Writer.Header().Del(header)
	}
	if err := service.IOCopyBytes(c, resp, out.Data); err != nil {
		return nil, kitResponseError(err)
	}
	return usage, nil
}
