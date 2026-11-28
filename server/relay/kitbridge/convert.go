// Package kitbridge connects QuantumNous/new-api RelayKit to BeefAPI's DTOs
// and request-local host policy. Transport and billing remain with the host.
package kitbridge

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	rc "github.com/QuantumNous/new-api/relay/common"
	kd "github.com/QuantumNous/new-api/relaykit/dto"
	kit "github.com/QuantumNous/new-api/relaykit/relayconvert"
	cm "github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	ku "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	kr "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	kt "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const metaKey = "beefapi_relaykit_meta"

type codec struct{}

func (codec) Marshal(v any) ([]byte, error)   { return common.Marshal(v) }
func (codec) Unmarshal(b []byte, v any) error { return common.Unmarshal(b, v) }
func (codec) Decode(r io.Reader, v any) error { return common.DecodeJson(r, v) }
func (codec) Valid(b []byte) bool             { var v any; return common.Unmarshal(b, &v) == nil }

func init() { ku.SetCodec(codec{}) }

// ConfigureMedia uses the host downloader, cache, size limits and cleanup.
// Called once from service initialization, before requests can run.
func ConfigureMedia(load func(*gin.Context, types.FileSource, ...string) (string, string, error), decode func(string) (string, string, error)) {
	kit.SetMediaResolver(kit.MediaResolver{
		GetBase64Data: func(ctx context.Context, source kt.FileSource, reason ...string) (string, string, error) {
			c, _ := ctx.(*gin.Context)
			var host types.FileSource
			if source.IsURL() {
				host = types.NewURLFileSource(source.GetRawData())
			} else {
				mimeType := ""
				if inline, ok := source.(*kt.Base64Source); ok {
					mimeType = inline.MimeType
				}
				host = types.NewBase64FileSource(source.GetRawData(), mimeType)
			}
			return load(c, host, reason...)
		},
		DecodeBase64FileData: decode,
	})
}

func Context(c *gin.Context) context.Context {
	if c != nil {
		return c
	}
	return context.Background()
}

func Meta(c *gin.Context, info *rc.RelayInfo) *cm.Values {
	if c != nil {
		if v, ok := c.Get(metaKey); ok {
			if m, ok := v.(*cm.Values); ok {
				return m
			}
		}
	}
	cs, gs := model_setting.GetClaudeSettings(), model_setting.GetGeminiSettings()
	m := &cm.Values{ChannelMetaAttached: true, Options: &cm.Options{
		Claude:                 cm.ClaudeOptions{ThinkingAdapterEnabled: cs.ThinkingAdapterEnabled, ThinkingAdapterBudgetTokensPercentage: cs.ThinkingAdapterBudgetTokensPercentage, DefaultMaxTokens: cs.GetDefaultMaxTokens},
		Gemini:                 cm.GeminiOptions{ThinkingAdapterEnabled: gs.ThinkingAdapterEnabled, ThinkingAdapterBudgetTokensPercentage: gs.ThinkingAdapterBudgetTokensPercentage, FunctionCallThoughtSignatureEnabled: gs.FunctionCallThoughtSignatureEnabled, SupportsImagine: model_setting.IsGeminiModelSupportImagine, SafetySetting: model_setting.GetGeminiSafetySetting},
		PreserveThinkingSuffix: model_setting.ShouldPreserveThinkingSuffix,
	}}
	if info != nil {
		m.IsStream = info.IsStream
		m.OriginModelName = info.OriginModelName
		if info.ChannelMeta != nil {
			m.UpstreamModelName = info.UpstreamModelName
			m.Options.OpenRouterDialect = info.ChannelType == constant.ChannelTypeOpenRouter
		}
	}
	if c != nil {
		c.Set(metaKey, m)
	}
	return m
}

func requestDTO(f kt.RelayFormat) (any, error) {
	switch f {
	case kt.RelayFormatOpenAI:
		return &kd.GeneralOpenAIRequest{}, nil
	case kt.RelayFormatOpenAIResponses:
		return &kd.OpenAIResponsesRequest{}, nil
	case kt.RelayFormatClaude:
		return &kd.ClaudeRequest{}, nil
	case kt.RelayFormatGemini:
		return &kd.GeminiChatRequest{}, nil
	default:
		return nil, fmt.Errorf("unsupported request format %q", f)
	}
}

func hostRequest(f kt.RelayFormat) any {
	switch f {
	case kt.RelayFormatOpenAI:
		return &dto.GeneralOpenAIRequest{}
	case kt.RelayFormatOpenAIResponses:
		return &dto.OpenAIResponsesRequest{}
	case kt.RelayFormatClaude:
		return &dto.ClaudeRequest{}
	case kt.RelayFormatGemini:
		return &dto.GeminiChatRequest{}
	}
	return nil
}

func Copy(src, dst any) error {
	b, err := common.Marshal(src)
	if err != nil {
		return err
	}
	return common.Unmarshal(b, dst)
}

// ConvertRequest keeps host DTOs private and carries tool identities in the
// Gin context so response conversion uses the same request-local metadata.
func ConvertRequest(c *gin.Context, info *rc.RelayInfo, to types.RelayFormat, input any) (any, error) {
	var from kt.RelayFormat
	switch input.(type) {
	case *dto.GeneralOpenAIRequest:
		from = kt.RelayFormatOpenAI
	case *dto.OpenAIResponsesRequest:
		from = kt.RelayFormatOpenAIResponses
	case *dto.ClaudeRequest:
		from = kt.RelayFormatClaude
	case *dto.GeminiChatRequest:
		from = kt.RelayFormatGemini
	default:
		return nil, fmt.Errorf("unsupported request DTO %T", input)
	}
	b, err := common.Marshal(input)
	if err != nil {
		return nil, err
	}
	if string(to) == string(from) {
		return input, nil
	}
	// A retry can select another channel on the same Gin context. Conversion
	// metadata belongs to this attempt, not to the preceding upstream.
	if c != nil {
		c.Set(metaKey, nil)
	}
	if to == types.RelayFormatClaude {
		for _, field := range []string{"max_output_tokens", "max_tokens", "max_completion_tokens", "generationConfig.maxOutputTokens"} {
			if v := gjson.GetBytes(b, field); v.Exists() && v.Int() <= 0 {
				return nil, fmt.Errorf("Claude requires a positive output token budget (%s)", field)
			}
		}
	}
	if from == kt.RelayFormatOpenAIResponses {
		var req dto.OpenAIResponsesRequest
		if err = common.Unmarshal(b, &req); err != nil {
			return nil, err
		}
		req.Input, _, err = rc.ReplayPortableResponsesInput(req.Input)
		if err != nil {
			return nil, err
		}
		// Preserve the historical plaintext summary bridge as well as the
		// versioned format normalized above; never silently discard an item.
		if gjson.ParseBytes(req.Input).IsArray() {
			var items []map[string]any
			if err = common.Unmarshal(req.Input, &items); err != nil {
				return nil, err
			}
			for i, item := range items {
				if item["type"] != "compaction" && item["type"] != "compaction_summary" && item["type"] != "context_compaction" {
					continue
				}
				summary, _ := item["summary"].(string)
				if summary == "" {
					summary, _ = item["content"].(string)
				}
				if strings.TrimSpace(summary) == "" {
					return nil, fmt.Errorf("opaque or empty compaction cannot be converted across protocols")
				}
				items[i] = map[string]any{"role": "user", "content": "Conversation summary:\n" + summary}
			}
			req.Input, err = common.Marshal(items)
			if err != nil {
				return nil, err
			}
		}
		b, err = common.Marshal(&req)
		if err != nil {
			return nil, err
		}
	}
	m := Meta(c, info)
	// Request-bearing formats have already passed the host model mapper and
	// parameter overrides. Gemini carries its model in the route instead.
	model := gjson.GetBytes(b, "model").String()
	if model == "" {
		model = m.UpstreamModelName
	}
	base, intent, parsed, err := kr.ParseKnownProviderModelSuffix(model, !model_setting.ShouldPreserveThinkingSuffix(model) && ((to == types.RelayFormatClaude && m.Options.Claude.ThinkingAdapterEnabled) || (to == types.RelayFormatGemini && m.Options.Gemini.ThinkingAdapterEnabled)))
	if err != nil {
		return nil, err
	}
	if parsed {
		m.ReasoningConversion = &kd.ReasoningConversionState{Mode: string(intent.Mode), Effort: string(intent.Effort), BudgetTokens: intent.BudgetTokens, IncludeThoughts: intent.IncludeThoughts}
		model = base
	}
	m.UpstreamModelName = model
	if from != kt.RelayFormatGemini && model != "" {
		b, err = sjson.SetBytes(b, "model", model)
		if err != nil {
			return nil, err
		}
	}
	in, err := requestDTO(from)
	if err != nil {
		return nil, err
	}
	if err = common.Unmarshal(b, in); err != nil {
		return nil, err
	}
	result, err := kit.ConvertRequest(Context(c), m, kt.RelayFormat(to), in)
	if err != nil {
		return nil, err
	}
	if c != nil {
		c.Set("relaykit_request_diagnostics", result.Diagnostics)
	}
	out := hostRequest(kt.RelayFormat(to))
	if out == nil {
		return nil, fmt.Errorf("unsupported target format %q", to)
	}
	converted, err := common.Marshal(result.Value)
	if err != nil {
		return nil, err
	}
	converted, err = restoreThoughtSignatures(b, converted, types.RelayFormat(from), to, true)
	if err != nil {
		return nil, err
	}
	if err = common.Unmarshal(converted, out); err != nil {
		return nil, err
	}
	// JSON round-tripping an interface field produces []any. Host cache policy
	// intentionally operates on typed Claude blocks; restore that boundary.
	if req, ok := out.(*dto.ClaudeRequest); ok {
		if req.System != nil && !req.IsStringSystem() {
			req.System = req.ParseSystem()
		}
		for i := range req.Messages {
			if _, ok := req.Messages[i].Content.(string); ok {
				continue
			}
			blocks, err := req.Messages[i].ParseContent()
			if err != nil {
				return nil, err
			}
			req.Messages[i].Content = blocks
		}
	}
	if info != nil && info.ChannelMeta != nil && parsed {
		info.UpstreamModelName = model
	}
	if info != nil {
		info.AppendRequestConversion(to)
	}
	return out, nil
}

func Usage(src *kd.Usage) (*dto.Usage, error) {
	if src == nil {
		return nil, nil
	}
	if src.BillingUsage != nil {
		if canonical, ok := src.BillingUsage.CanonicalUsage(); ok {
			src = canonical
		}
	}
	out := &dto.Usage{}
	if err := Copy(src, out); err != nil {
		return nil, err
	}
	return out, nil
}
