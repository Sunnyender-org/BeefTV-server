package channel

import (
	"fmt"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/kitbridge"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// RelayKitResponse converts standard generation responses. The host scanner
// still owns timeouts, cancellation, draining and transport completion.
// prepare is a provider's existing semantic-output/usage hook, when required.
func RelayKitResponse(c *gin.Context, resp *http.Response, info *rc.RelayInfo, from types.RelayFormat, prepare func(string) *types.NewAPIError) (*dto.Usage, *types.NewAPIError) {
	return RelayKitResponseWithTransform(c, resp, info, from, prepare, nil)
}

func RelayKitResponseWithTransform(c *gin.Context, resp *http.Response, info *rc.RelayInfo, from types.RelayFormat, prepare func(string) *types.NewAPIError, transform func([]byte) ([]byte, error)) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, kitResponseError(fmt.Errorf("missing upstream response"))
	}
	defer service.CloseResponseBodyGracefully(resp)
	to := info.RelayFormat
	if !info.IsStream {
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, kitResponseError(err)
		}
		if apiErr := kitUpstreamError(c, info, raw); apiErr != nil {
			return nil, apiErr
		}
		if prepare != nil {
			if apiErr := prepare(string(raw)); apiErr != nil {
				return nil, apiErr
			}
		}
		helper.ObserveAnalyticsTerminal(c, string(raw))
		out, usage, err := kitbridge.ConvertResponse(c, info, from, to, raw)
		if err != nil {
			return nil, kitResponseError(err)
		}
		if from == types.RelayFormatOpenAI && to == types.RelayFormatOpenAIResponses {
			out, err = kitbridge.WithID(out, helper.GetResponseID(c))
			if err != nil {
				return nil, kitResponseError(err)
			}
		}
		out, err = kitbridge.PatchWarning(out, to, service.ConsumeRiskVisibleWarning(c), false)
		if err != nil {
			return nil, kitResponseError(err)
		}
		if usage == nil || usage.TotalTokens == 0 {
			usage = service.ResponseText2Usage(c, kitbridge.OutputText(out, to), info.UpstreamModelName, info.GetEstimatePromptTokens())
			out, err = kitbridge.PatchUsage(out, to, usage)
			if err != nil {
				return nil, kitResponseError(err)
			}
		}
		if transform != nil {
			out.Data, err = transform(out.Data)
			if err != nil {
				return nil, kitResponseError(err)
			}
		}
		if err := service.IOCopyBytes(c, resp, out.Data); err != nil {
			return nil, kitResponseError(err)
		}
		return usage, nil
	}

	state, err := kitbridge.NewStream(c, info, from, to, helper.GetResponseID(c))
	if err != nil {
		return nil, kitResponseError(err)
	}
	var apiErr *types.NewAPIError
	warning := service.ConsumeRiskVisibleWarning(c)
	warningSent := false
	var terminal []kitbridge.Output
	send := func(out kitbridge.Output) error {
		// Usage-only Chat chunks are opt-in in the public Chat protocol.
		if to == types.RelayFormatOpenAI && !info.ShouldIncludeUsage && gjson.GetBytes(out.Data, "choices").IsArray() && len(gjson.GetBytes(out.Data, "choices").Array()) == 0 {
			return nil
		}
		var err error
		if transform != nil {
			out.Data, err = transform(out.Data)
			if err != nil {
				return err
			}
		}
		if warning != "" {
			before := string(out.Data)
			out, err = kitbridge.PatchWarning(out, to, warning, warningSent)
			if err != nil {
				return err
			}
			if string(out.Data) != before && !kitbridge.IsTerminal(out, to) {
				warningSent = true
			}
		}
		if to == types.RelayFormatOpenAIResponses || to == types.RelayFormatClaude {
			return helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: out.Event}, string(out.Data))
		}
		return helper.StringData(c, string(out.Data))
	}
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if apiErr != nil {
			sr.Stop(apiErr)
			return
		}
		if apiErr = kitUpstreamError(c, info, []byte(data)); apiErr != nil {
			sr.Stop(apiErr)
			return
		}
		if prepare != nil {
			if apiErr = prepare(data); apiErr != nil {
				sr.Stop(apiErr)
				return
			}
		}
		outputs, err := state.Consume(c, []byte(data))
		if err != nil {
			apiErr = kitResponseError(err)
			sr.Stop(apiErr)
			return
		}
		for _, out := range outputs {
			// Do not commit a successful terminal until the scanner has also
			// confirmed transport completion. Later malformed/error frames fail.
			if len(terminal) > 0 || kitbridge.IsTerminal(out, to) {
				terminal = append(terminal, out)
				continue
			}
			if err := send(out); err != nil {
				if info.ContinueUpstreamAfterClientDisconnect && info.HasUpstreamSemanticOutput() {
					continue
				}
				apiErr = kitResponseError(err)
				sr.Stop(apiErr)
				return
			}
		}
	})
	valid := apiErr == nil && info.StreamStatus != nil && info.StreamStatus.IsNormalEnd() && !info.StreamStatus.HasErrors() && info.StreamStatus.ReceivedChunks > 0
	if valid {
		usage, err := state.Usage()
		if err != nil {
			apiErr = kitResponseError(err)
			valid = false
		} else if usage == nil || usage.TotalTokens == 0 {
			fallback := service.ResponseText2Usage(c, state.Text.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
			if err := state.SetUsage(fallback); err != nil {
				apiErr = kitResponseError(err)
				valid = false
			}
		}
	}
	last, err := state.Finalize(c, valid)
	if err != nil && apiErr == nil {
		apiErr = kitResponseError(err)
	}
	if apiErr != nil {
		if c.Writer.Written() {
			if len(last) > 0 {
				for _, out := range last {
					_ = send(out)
				}
			} else {
				helper.WriteStreamError(c, to, apiErr)
			}
		}
		return nil, apiErr
	}
	usage, err := state.Usage()
	if err != nil {
		return nil, kitResponseError(err)
	}
	if usage == nil || usage.TotalTokens == 0 {
		usage = service.ResponseText2Usage(c, state.Text.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
	}
	for _, out := range append(terminal, last...) {
		out, err = kitbridge.PatchObservedUsage(out, to, usage)
		if err != nil {
			return nil, kitResponseError(err)
		}
		if err := send(out); err != nil && !info.ContinueUpstreamAfterClientDisconnect {
			return nil, kitResponseError(err)
		}
	}
	if to == types.RelayFormatOpenAI {
		helper.Done(c)
	}
	return usage, nil
}

func kitResponseError(err error) *types.NewAPIError {
	return types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

func kitUpstreamError(c *gin.Context, info *rc.RelayInfo, raw []byte) *types.NewAPIError {
	r := gjson.ParseBytes(raw)
	e := r.Get("error")
	if !e.Exists() || e.Type == gjson.Null {
		e = r.Get("response.error")
	}
	if e.Exists() && e.Type != gjson.Null {
		var oai types.OpenAIError
		if common.Unmarshal([]byte(e.Raw), &oai) != nil {
			return kitResponseError(fmt.Errorf("invalid upstream error"))
		}
		if oai.Type == "" {
			oai.Type = "upstream_error"
		}
		return types.WithOpenAIError(oai, http.StatusBadGateway)
	}
	if r.Get("type").String() == "response.failed" || r.Get("status").String() == "failed" {
		return kitResponseError(fmt.Errorf("upstream response failed"))
	}
	return nil
}
