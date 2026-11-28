package openai

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// applyReasoningEffortModelVariant rewrites the upstream model id for providers
// that encode thinking depth in the model id instead of honoring
// `reasoning_effort` (Gemini 3.7/3.8 Flash upstream ids are -low/-medium/-high).
//
// The channel opts in through `reasoning_effort_model_variants`, keyed by the
// user-facing model id, so a model without variants is never rewritten. The
// channel's static `model_mapping` stays the default variant; an explicit effort
// from the client wins. Pricing keeps using the user-facing model id
// (info.OriginModelName), so variants need no separate price entry.
func applyReasoningEffortModelVariant(info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) bool {
	if info == nil || request == nil {
		return false
	}
	variants := info.ChannelSetting.ReasoningEffortModelVariants
	if len(variants) == 0 {
		return false
	}
	model := &request.Model
	effort := strings.ToLower(strings.TrimSpace(reasoningEffortFromChatRequest(request)))
	if effort == "none" {
		// The provider cannot express "no thinking"; the configured default stands.
		effort = ""
	}

	byEffort, ok := reasoningEffortVariantsForModel(info, *model)
	if !ok {
		return false
	}
	if effort != "" && info.ReasoningEffort != effort {
		info.ReasoningEffort = effort
	}
	// This provider encodes thinking depth in the model id and does not honor the
	// parameter, so it must never reach the upstream body — including when the
	// selected variant is already the one on the wire.
	stripReasoningEffort(request)

	variant := reasoningEffortVariantForEffort(byEffort, effort)
	if variant == "" || variant == strings.TrimSpace(*model) {
		return false
	}
	*model = variant
	if info.UpstreamModelName != "" {
		info.UpstreamModelName = variant
	}
	return true
}

// stripReasoningEffort removes both the top-level `reasoning_effort` and the
// nested `reasoning.effort` from a chat request.
func stripReasoningEffort(request *dto.GeneralOpenAIRequest) {
	if request == nil {
		return
	}
	request.ReasoningEffort = ""
	if len(request.Reasoning) == 0 {
		return
	}
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(request.Reasoning, &fields); err != nil {
		return
	}
	if _, ok := fields["effort"]; !ok {
		return
	}
	delete(fields, "effort")
	if len(fields) == 0 {
		request.Reasoning = nil
		return
	}
	encoded, err := common.Marshal(fields)
	if err != nil {
		return
	}
	request.Reasoning = encoded
}

// ReasoningEffortDefaultVariantKey names the entry that carries the channel's
// default upstream variant. A model configured this way does not need a
// `model_mapping` entry as well, so one place owns which upstream id is used.
const ReasoningEffortDefaultVariantKey = "default"

// reasoningEffortVariantForEffort matches the request effort against the
// configured map ignoring key casing, so operator JSON such as {"High": ...}
// keeps working, and falls back to the configured default otherwise.
func reasoningEffortVariantForEffort(byEffort map[string]string, effort string) string {
	for key, variant := range byEffort {
		if effort != "" && strings.ToLower(strings.TrimSpace(key)) == effort {
			return strings.TrimSpace(variant)
		}
	}
	for key, variant := range byEffort {
		if strings.ToLower(strings.TrimSpace(key)) == ReasoningEffortDefaultVariantKey {
			return strings.TrimSpace(variant)
		}
	}
	return ""
}

// responsesReasoningResolution is the single decision about which model id and
// which effort go upstream on the Responses wire.
type responsesReasoningResolution struct {
	wireModel string // model id for the upstream body
	effort    string // effort to send upstream; "" leaves the field untouched
	// variantOwned is true when the channel's variant map decided the wire id,
	// which is also when info.UpstreamModelName must follow it.
	variantOwned bool
}

// resolveResponsesReasoningEffort resolves the Responses wire in one place: it
// parses the legacy effort suffix, decides which effort wins, and picks the
// upstream model id from the channel's variant map. Channels that do not opt in
// keep the previous behaviour (a suffix wins and is stripped).
func resolveResponsesReasoningEffort(info *relaycommon.RelayInfo, wireModel string, requestedEffort string) responsesReasoningResolution {
	suffixEffort, originModel := parseReasoningEffortFromModelSuffix(wireModel)
	byEffort, variantChannel := reasoningEffortVariantsForModel(info, wireModel)
	if !variantChannel {
		if suffixEffort != "" {
			return responsesReasoningResolution{wireModel: originModel, effort: suffixEffort}
		}
		return responsesReasoningResolution{wireModel: wireModel, effort: strings.TrimSpace(requestedEffort)}
	}

	// Only an effort the client actually asked for selects a variant; the suffix
	// on a mapped wire id is the channel's default, exactly as on the chat wire.
	// Both wires therefore resolve the same request to the same upstream id.
	effort := strings.TrimSpace(requestedEffort)
	if strings.EqualFold(effort, "none") {
		effort = ""
	}
	if variant := reasoningEffortVariantForEffort(byEffort, strings.ToLower(effort)); variant != "" {
		return responsesReasoningResolution{wireModel: variant, effort: effort, variantOwned: true}
	}
	return responsesReasoningResolution{wireModel: wireModel, effort: effort, variantOwned: true}
}

// reasoningEffortVariantsForModel resolves which configured model the call
// belongs to: the user-facing id first (model_mapping may already have replaced
// the wire name), then the current wire name, then that name without an effort
// suffix. ok is false when the channel does not opt in for this model, which is
// what keeps every other channel and model on its existing request shape.
func reasoningEffortVariantsForModel(info *relaycommon.RelayInfo, model string) (map[string]string, bool) {
	if info == nil {
		return nil, false
	}
	variants := info.ChannelSetting.ReasoningEffortModelVariants
	if len(variants) == 0 {
		return nil, false
	}
	// The user-facing id opts in exactly: a public model whose own name ends with
	// an effort suffix must not inherit its parent model's map.
	origin := strings.TrimSpace(info.OriginModelName)
	if byEffort, ok := variants[origin]; ok && len(byEffort) > 0 {
		return byEffort, true
	}
	wire := strings.TrimSpace(model)
	if wire == "" || wire == origin {
		return nil, false
	}
	if byEffort, ok := variants[wire]; ok && len(byEffort) > 0 {
		return byEffort, true
	}
	// model_mapping may have appended the channel's default variant suffix. That
	// suffixed wire id belongs to the configured model only when stripping the
	// suffix leads back to the user-facing id; otherwise a public model whose own
	// name ends with a suffix would inherit its parent's map.
	if stripped, suffixed := stripEffortSuffix(wire); suffixed && (origin == "" || stripped == origin) {
		if byEffort, ok := variants[stripped]; ok && len(byEffort) > 0 {
			return byEffort, true
		}
	}
	return nil, false
}

// stripEffortSuffix reports the model id without a trailing effort suffix.
func stripEffortSuffix(model string) (string, bool) {
	_, origin := parseReasoningEffortFromModelSuffix(model)
	return origin, origin != model
}

// channelOwnsVariant reports whether the channel opts in for this model, so a
// caller can keep legacy behaviour everywhere else.
func channelOwnsVariant(info *relaycommon.RelayInfo, model string) bool {
	_, ok := reasoningEffortVariantsForModel(info, model)
	return ok
}

// reasoningEffortFromChatRequest reads the effort a client asked for on the chat
// wire, accepting either the top-level `reasoning_effort` field or the nested
// `reasoning.effort` object.
func reasoningEffortFromChatRequest(request *dto.GeneralOpenAIRequest) string {
	if request == nil {
		return ""
	}
	if effort := strings.TrimSpace(request.ReasoningEffort); effort != "" {
		return effort
	}
	if len(request.Reasoning) == 0 {
		return ""
	}
	var reasoning struct {
		Effort string `json:"effort"`
	}
	if err := common.Unmarshal(request.Reasoning, &reasoning); err != nil {
		return ""
	}
	return strings.TrimSpace(reasoning.Effort)
}

// reasoningEffortFromResponsesRequest reads the same intent from the Responses
// wire, where the effort travels inside the `reasoning` object.
func reasoningEffortFromResponsesRequest(request *dto.OpenAIResponsesRequest) string {
	if request == nil || request.Reasoning == nil {
		return ""
	}
	return strings.TrimSpace(request.Reasoning.Effort)
}
