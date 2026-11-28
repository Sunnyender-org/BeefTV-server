package openai

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
	lo "github.com/samber/lo"
	"github.com/stretchr/testify/require"
)

const (
	variantTestModel       = "gemini-3.7-flash"
	variantTestDefaultWire = "gemini-3.7-flash-medium"
)

func variantTestRelayInfo(variants map[string]map[string]string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		OriginModelName: variantTestModel,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: variantTestDefaultWire,
			ChannelSetting:    dto.ChannelSettings{ReasoningEffortModelVariants: variants},
		},
	}
}

// reasoningEffortOf reads the effort off a possibly absent reasoning object.
func reasoningEffortOf(reasoning *dto.Reasoning) string {
	if reasoning == nil {
		return ""
	}
	return reasoning.Effort
}

func geminiFlashVariants() map[string]map[string]string {
	return map[string]map[string]string{
		variantTestModel: {
			"low":    "gemini-3.7-flash-low",
			"medium": "gemini-3.7-flash-medium",
			"high":   "gemini-3.7-flash-high",
		},
	}
}

func geminiFlashVariantsWithDefault() map[string]map[string]string {
	return map[string]map[string]string{
		variantTestModel: {
			"default": "gemini-3.7-flash-medium",
			"low":     "gemini-3.7-flash-low",
			"high":    "gemini-3.7-flash-high",
		},
	}
}

func TestReasoningEffortModelVariantRewritesUpstreamModel(t *testing.T) {
	info := variantTestRelayInfo(geminiFlashVariants())
	request := &dto.GeneralOpenAIRequest{Model: variantTestDefaultWire, ReasoningEffort: "high"}

	require.True(t, applyReasoningEffortModelVariant(info, request))
	require.Equal(t, "gemini-3.7-flash-high", request.Model)
	require.Equal(t, "gemini-3.7-flash-high", info.UpstreamModelName)
	require.Equal(t, "high", info.ReasoningEffort)
	// Billing keeps the user-facing id, so the variant needs no price entry.
	require.Equal(t, variantTestModel, info.OriginModelName)
	// The provider ignores the parameter and would let it fight the variant.
	require.Empty(t, request.ReasoningEffort)
}

func TestReasoningEffortModelVariantStripsNestedEffort(t *testing.T) {
	info := variantTestRelayInfo(geminiFlashVariants())
	request := &dto.GeneralOpenAIRequest{
		Model:     variantTestDefaultWire,
		Reasoning: []byte(`{"effort":"high","summary":"auto"}`),
	}

	require.True(t, applyReasoningEffortModelVariant(info, request))
	require.Equal(t, "gemini-3.7-flash-high", request.Model)
	require.NotContains(t, string(request.Reasoning), "effort")
	require.Contains(t, string(request.Reasoning), "auto")
}

func TestReasoningEffortModelVariantReplacesDefaultVariant(t *testing.T) {
	info := variantTestRelayInfo(geminiFlashVariants())
	request := &dto.GeneralOpenAIRequest{Model: variantTestDefaultWire, ReasoningEffort: "low"}

	require.True(t, applyReasoningEffortModelVariant(info, request))
	require.Equal(t, "gemini-3.7-flash-low", request.Model)
}

func TestReasoningEffortModelVariantIgnoresUnlistedModels(t *testing.T) {
	info := variantTestRelayInfo(geminiFlashVariants())
	info.OriginModelName = "gemini-3-flash"
	request := &dto.GeneralOpenAIRequest{Model: "gemini-3-flash", ReasoningEffort: "high"}

	require.False(t, applyReasoningEffortModelVariant(info, request))
	require.Equal(t, "gemini-3-flash", request.Model)
	require.Equal(t, "high", request.ReasoningEffort)
}

// A public model whose own name ends with an effort suffix must not inherit the
// parent model's variant map.
func TestReasoningEffortVariantsRequireExactUserFacingOptIn(t *testing.T) {
	info := variantTestRelayInfo(geminiFlashVariants())
	info.OriginModelName = "gemini-3.7-flash-high"
	info.UpstreamModelName = "gemini-3.7-flash-high"

	_, ok := reasoningEffortVariantsForModel(info, "gemini-3.7-flash-high")
	require.False(t, ok)

	request := &dto.GeneralOpenAIRequest{Model: "gemini-3.7-flash-high"}
	require.False(t, applyReasoningEffortModelVariant(info, request))
	require.Equal(t, "gemini-3.7-flash-high", request.Model)
}

// The mapped default (model_mapping appends it to the wire id) still belongs to
// the configured user-facing model.
func TestReasoningEffortVariantsAcceptMappedDefaultWireId(t *testing.T) {
	info := variantTestRelayInfo(geminiFlashVariants())

	_, ok := reasoningEffortVariantsForModel(info, variantTestDefaultWire)
	require.True(t, ok)
}

func TestReasoningEffortModelVariantIsOptIn(t *testing.T) {
	for name, info := range map[string]*relaycommon.RelayInfo{
		"unconfigured": variantTestRelayInfo(nil),
		"nil info":     nil,
	} {
		t.Run(name, func(t *testing.T) {
			request := &dto.GeneralOpenAIRequest{Model: variantTestDefaultWire, ReasoningEffort: "high"}
			require.False(t, applyReasoningEffortModelVariant(info, request))
			require.Equal(t, variantTestDefaultWire, request.Model)
			require.Equal(t, "high", request.ReasoningEffort)
		})
	}

	// Without a "default" entry an unset effort has nothing to select.
	info := variantTestRelayInfo(geminiFlashVariants())
	for _, effort := range []string{"", "none", "minimal"} {
		request := &dto.GeneralOpenAIRequest{Model: variantTestDefaultWire, ReasoningEffort: effort}
		require.False(t, applyReasoningEffortModelVariant(info, request), "effort %q must stay unmapped", effort)
		require.Equal(t, variantTestDefaultWire, request.Model)
	}
}

// A channel can own its default upstream variant through the map's "default"
// entry instead of duplicating it in model_mapping.
func TestReasoningEffortDefaultVariantKeyOwnsTheUpstreamId(t *testing.T) {
	info := variantTestRelayInfo(geminiFlashVariantsWithDefault())
	info.UpstreamModelName = variantTestModel

	for _, tc := range []struct {
		effort string
		want   string
	}{
		{"", variantTestDefaultWire},
		{"none", variantTestDefaultWire},
		{"high", "gemini-3.7-flash-high"},
	} {
		request := &dto.GeneralOpenAIRequest{Model: variantTestModel, ReasoningEffort: tc.effort}
		require.True(t, applyReasoningEffortModelVariant(info, request), "effort %q should select a variant", tc.effort)
		require.Equal(t, tc.want, request.Model)
		require.Empty(t, request.ReasoningEffort)
	}
}

func TestReasoningEffortVariantForEffortIgnoresKeyCasing(t *testing.T) {
	require.Equal(t, "gemini-3.7-flash-high", reasoningEffortVariantForEffort(map[string]string{"High": "gemini-3.7-flash-high"}, "high"))
	require.Equal(t, "gemini-3.7-flash-low", reasoningEffortVariantForEffort(map[string]string{" low ": "gemini-3.7-flash-low"}, "low"))
	require.Empty(t, reasoningEffortVariantForEffort(map[string]string{"low": "x"}, "high"))
	require.Equal(t, "fallback", reasoningEffortVariantForEffort(map[string]string{"Default": "fallback"}, "high"))
}

func TestReasoningEffortFromChatRequestPrefersTopLevelField(t *testing.T) {
	require.Equal(t, "high", reasoningEffortFromChatRequest(&dto.GeneralOpenAIRequest{ReasoningEffort: "high"}))
	require.Equal(t, "low", reasoningEffortFromChatRequest(&dto.GeneralOpenAIRequest{
		Reasoning: []byte(`{"effort":"low"}`),
	}))
	require.Equal(t, "max", reasoningEffortFromChatRequest(&dto.GeneralOpenAIRequest{
		ReasoningEffort: "max",
		Reasoning:       []byte(`{"effort":"low"}`),
	}))
	require.Empty(t, reasoningEffortFromChatRequest(nil))
	require.Empty(t, reasoningEffortFromChatRequest(&dto.GeneralOpenAIRequest{Reasoning: []byte(`{`)}))
}

func TestReasoningEffortFromResponsesRequest(t *testing.T) {
	require.Equal(t, "medium", reasoningEffortFromResponsesRequest(&dto.OpenAIResponsesRequest{
		Reasoning: &dto.Reasoning{Effort: "medium"},
	}))
	require.Empty(t, reasoningEffortFromResponsesRequest(&dto.OpenAIResponsesRequest{}))
	require.Empty(t, reasoningEffortFromResponsesRequest(nil))
}

// The adaptor entry points are the contract the relay actually calls.
func TestConvertOpenAIRequestAppliesClientEffort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(geminiFlashVariants())

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(c, info, &dto.GeneralOpenAIRequest{
		Model:           variantTestDefaultWire,
		ReasoningEffort: "high",
	})
	require.NoError(t, err)
	request, ok := converted.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.Equal(t, "gemini-3.7-flash-high", request.Model)
	require.Equal(t, "gemini-3.7-flash-high", info.UpstreamModelName)
	require.Equal(t, variantTestModel, info.OriginModelName)
	require.Empty(t, request.ReasoningEffort)
}

// A channel default variant (model_mapping) must never win over the effort the
// client set explicitly on the Responses wire, and the parameter must not be
// forwarded once the model id carries the depth.
func TestConvertOpenAIResponsesRequestKeepsExplicitEffortOverMappedVariant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(geminiFlashVariants())

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model:     variantTestDefaultWire,
		Reasoning: &dto.Reasoning{Effort: "high"},
	})
	require.NoError(t, err)
	request := converted.(dto.OpenAIResponsesRequest)
	require.Equal(t, "gemini-3.7-flash-high", request.Model)
	require.Equal(t, "high", info.ReasoningEffort)
	require.Empty(t, reasoningEffortOf(request.Reasoning))
	require.Equal(t, "gemini-3.7-flash-high", info.UpstreamModelName)
}

func TestConvertOpenAIResponsesRequestUsesSuffixWhenClientSendsNoEffort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(geminiFlashVariants())

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model: "gemini-3.7-flash-low",
	})
	require.NoError(t, err)
	request := converted.(dto.OpenAIResponsesRequest)
	require.Equal(t, "gemini-3.7-flash-low", request.Model)
	require.Empty(t, reasoningEffortOf(request.Reasoning))
}

// An effort the variant map does not cover (or "none") must leave the channel's
// mapped default on the wire, without forwarding the parameter.
func TestConvertOpenAIResponsesRequestKeepsMappedDefaultForUnmappedEffort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, effort := range []string{"none", "minimal", "xhigh", "max"} {
		t.Run(effort, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := variantTestRelayInfo(geminiFlashVariants())

			converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
				Model:     variantTestDefaultWire,
				Reasoning: &dto.Reasoning{Effort: effort},
			})
			require.NoError(t, err)
			request := converted.(dto.OpenAIResponsesRequest)
			require.Equal(t, variantTestDefaultWire, request.Model)
			require.Equal(t, variantTestDefaultWire, info.UpstreamModelName)
			require.Empty(t, reasoningEffortOf(request.Reasoning))
		})
	}
}

// Channels that do not configure the variant map keep the previous suffix-wins
// behaviour, parameter included.
func TestConvertOpenAIResponsesRequestKeepsLegacySuffixPrecedence(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(nil)

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model:     "gpt-5-high",
		Reasoning: &dto.Reasoning{Effort: "low"},
	})
	require.NoError(t, err)
	request := converted.(dto.OpenAIResponsesRequest)
	require.Equal(t, "gpt-5", request.Model)
	require.Equal(t, "high", request.Reasoning.Effort)
}

func TestConvertClaudeRequestCarriesEffortIntoVariantRewrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(geminiFlashVariants())
	maxTokens := uint(64)

	converted, err := (&Adaptor{}).ConvertClaudeRequest(c, info, &dto.ClaudeRequest{
		Model:        variantTestModel,
		MaxTokens:    &maxTokens,
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		OutputConfig: []byte(`{"effort":"high"}`),
	})
	require.NoError(t, err)
	request, ok := converted.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.Equal(t, "gemini-3.7-flash-high", request.Model)
	require.Equal(t, "gemini-3.7-flash-high", info.UpstreamModelName)
	require.Empty(t, request.ReasoningEffort)
}

// A mixed channel must not gain reasoning_effort for models outside the map.
func TestConvertClaudeRequestLeavesOtherModelsUntouched(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(geminiFlashVariants())
	info.OriginModelName = "gemini-3-flash"
	info.UpstreamModelName = "gemini-3-flash"
	maxTokens := uint(64)

	converted, err := (&Adaptor{}).ConvertClaudeRequest(c, info, &dto.ClaudeRequest{
		Model:        "gemini-3-flash",
		MaxTokens:    &maxTokens,
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		OutputConfig: []byte(`{"effort":"high"}`),
	})
	require.NoError(t, err)
	request := converted.(*dto.GeneralOpenAIRequest)
	require.Equal(t, "gemini-3-flash", request.Model)
	require.Empty(t, request.ReasoningEffort)
}

// A Gemini-protocol client states depth in generationConfig.thinkingLevel.
func TestConvertGeminiRequestCarriesThinkingLevelIntoVariantRewrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(geminiFlashVariants())

	converted, err := (&Adaptor{}).ConvertGeminiRequest(c, info, &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hi"}}}},
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ThinkingConfig: &dto.GeminiThinkingConfig{ThinkingLevel: "high"},
		},
	})
	require.NoError(t, err)
	request, ok := converted.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.Equal(t, "gemini-3.7-flash-high", request.Model)
	require.Equal(t, "gemini-3.7-flash-high", info.UpstreamModelName)
}

func TestResolveResponsesReasoningEffortOwnsDefaultWithoutModelMapping(t *testing.T) {
	info := variantTestRelayInfo(geminiFlashVariantsWithDefault())
	info.UpstreamModelName = variantTestModel

	resolution := resolveResponsesReasoningEffort(info, variantTestModel, "")
	require.Equal(t, variantTestDefaultWire, resolution.wireModel)
	require.True(t, resolution.variantOwned)

	resolution = resolveResponsesReasoningEffort(info, variantTestModel, "high")
	require.Equal(t, "gemini-3.7-flash-high", resolution.wireModel)
	require.Equal(t, "high", resolution.effort)
	require.True(t, resolution.variantOwned)
}

// The parameter must not reach upstream even when the selected variant is
// already the one on the wire, or when no variant matches at all.
func TestConvertOpenAIRequestStripsEffortWithoutChangingTheModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, effort := range []string{"medium", "none", "minimal"} {
		t.Run(effort, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := variantTestRelayInfo(geminiFlashVariants())

			converted, err := (&Adaptor{}).ConvertOpenAIRequest(c, info, &dto.GeneralOpenAIRequest{
				Model:     variantTestDefaultWire,
				Reasoning: []byte(`{"effort":"` + effort + `"}`),
			})
			require.NoError(t, err)
			request := converted.(*dto.GeneralOpenAIRequest)
			require.Equal(t, variantTestDefaultWire, request.Model)
			require.Empty(t, request.ReasoningEffort)
			require.NotContains(t, string(request.Reasoning), "effort")
		})
	}
}

// A Messages client's effort must also be stripped once the id carries it.
func TestConvertClaudeRequestStripsEffortAfterRewrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(geminiFlashVariants())
	maxTokens := uint(64)

	converted, err := (&Adaptor{}).ConvertClaudeRequest(c, info, &dto.ClaudeRequest{
		Model:        variantTestModel,
		MaxTokens:    &maxTokens,
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		OutputConfig: []byte(`{"effort":"medium"}`),
	})
	require.NoError(t, err)
	request := converted.(*dto.GeneralOpenAIRequest)
	require.Equal(t, variantTestDefaultWire, request.Model)
	require.Empty(t, request.ReasoningEffort)
}

// A reasoning object that only carried the effort must not survive as "{}".
func TestConvertOpenAIResponsesRequestDropsEmptyReasoningObject(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(geminiFlashVariants())

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model:     variantTestDefaultWire,
		Reasoning: &dto.Reasoning{Effort: "high"},
	})
	require.NoError(t, err)
	request := converted.(dto.OpenAIResponsesRequest)
	require.Equal(t, "gemini-3.7-flash-high", request.Model)
	require.Nil(t, request.Reasoning)
}

// A sibling field keeps the object, without the effort.
func TestConvertOpenAIResponsesRequestKeepsReasoningSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(geminiFlashVariants())

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model:     variantTestDefaultWire,
		Reasoning: &dto.Reasoning{Effort: "high", Summary: "auto"},
	})
	require.NoError(t, err)
	request := converted.(dto.OpenAIResponsesRequest)
	require.NotNil(t, request.Reasoning)
	require.Empty(t, request.Reasoning.Effort)
	require.Equal(t, "auto", request.Reasoning.Summary)
}

// After mapping, a suffix-named public model must still not inherit the parent
// map: the stripped wire id has to lead back to the user-facing id.
func TestReasoningEffortVariantsRejectForeignMappedWireId(t *testing.T) {
	info := variantTestRelayInfo(geminiFlashVariants())
	info.OriginModelName = "gemini-3.7-flash-high"

	_, ok := reasoningEffortVariantsForModel(info, variantTestDefaultWire)
	require.False(t, ok)

	request := &dto.GeneralOpenAIRequest{Model: variantTestDefaultWire, ReasoningEffort: "high"}
	require.False(t, applyReasoningEffortModelVariant(info, request))
	require.Equal(t, variantTestDefaultWire, request.Model)
	require.Equal(t, "high", request.ReasoningEffort)
}

// Both wires must resolve the same request to the same upstream id when a
// channel configures both a suffixed mapping and a "default" entry.
func TestBothWiresAgreeOnTheDefaultVariant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	variants := map[string]map[string]string{
		variantTestModel: {
			"default": "gemini-3.7-flash-low",
			"medium":  "gemini-3.7-flash-medium-x",
			"high":    "gemini-3.7-flash-high",
		},
	}

	info := variantTestRelayInfo(variants)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	chatConverted, err := (&Adaptor{}).ConvertOpenAIRequest(c, info, &dto.GeneralOpenAIRequest{Model: variantTestDefaultWire})
	require.NoError(t, err)
	chatRequest := chatConverted.(*dto.GeneralOpenAIRequest)

	info2 := variantTestRelayInfo(variants)
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	responsesConverted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c2, info2, dto.OpenAIResponsesRequest{Model: variantTestDefaultWire})
	require.NoError(t, err)
	responsesRequest := responsesConverted.(dto.OpenAIResponsesRequest)

	require.Equal(t, "gemini-3.7-flash-low", chatRequest.Model)
	require.Equal(t, chatRequest.Model, responsesRequest.Model)
}

// A variant id that happens to start with "o" or "gpt-5" must survive the
// o-series/gpt-5 normalization further down ConvertOpenAIRequest.
func TestVariantRewriteSurvivesOSeriesNormalization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	info := variantTestRelayInfo(map[string]map[string]string{
		variantTestModel: {"high": "openai/gemini-3.7-flash-high"},
	})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(c, info, &dto.GeneralOpenAIRequest{
		Model:           variantTestModel,
		ReasoningEffort: "high",
	})
	require.NoError(t, err)
	request := converted.(*dto.GeneralOpenAIRequest)
	require.Equal(t, "openai/gemini-3.7-flash-high", request.Model)
	require.Equal(t, "openai/gemini-3.7-flash-high", info.UpstreamModelName)
	require.Empty(t, request.ReasoningEffort)
}

// The o-series/gpt-5 family adaptations follow the model the client asked for,
// not the rewritten variant id, so a variant of a gpt-5 model keeps them.
func TestFamilyAdaptationsFollowTheUserFacingModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := variantTestRelayInfo(map[string]map[string]string{
		"openai/o3-mini": {"high": "openai/o3-mini-high"},
	})
	info.OriginModelName = "openai/o3-mini"
	info.UpstreamModelName = "openai/o3-mini"
	maxTokens := uint(128)

	converted, err := (&Adaptor{}).ConvertOpenAIRequest(c, info, &dto.GeneralOpenAIRequest{
		Model:           "openai/o3-mini",
		ReasoningEffort: "high",
		MaxTokens:       &maxTokens,
		Temperature:     lo.ToPtr(0.7),
	})
	require.NoError(t, err)
	request := converted.(*dto.GeneralOpenAIRequest)
	require.Equal(t, "openai/o3-mini-high", request.Model)
	// o-series keeps max_completion_tokens and drops temperature.
	require.Nil(t, request.MaxTokens)
	require.Equal(t, maxTokens, *request.MaxCompletionTokens)
	require.Nil(t, request.Temperature)
}

// Documents the existing suffix vocabulary: "-xhigh" wins over "-high" because
// the former does not end with a hyphen-prefixed "high".
func TestParseReasoningEffortFromModelSuffixOrdering(t *testing.T) {
	effort, origin := parseReasoningEffortFromModelSuffix("gemini-3.7-flash-xhigh")
	require.Equal(t, "xhigh", effort)
	require.Equal(t, "gemini-3.7-flash", origin)
}
