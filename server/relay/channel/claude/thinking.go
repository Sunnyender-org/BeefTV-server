package claude

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/reasoning"
)

// Capability boundaries follow QuantumNous/new-api's relaykit reasoning renderer.
// Keep older manual-thinking models and unknown provider aliases unchanged.
func claudeRequiresAdaptiveThinking(model string) bool {
	model = strings.ToLower(model)
	for _, prefix := range []string{"claude-opus-4-7", "claude-opus-4-8", "claude-opus-5", "claude-sonnet-5"} {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}

func claudeSupportsAdaptiveThinking(model string) bool {
	model = strings.ToLower(model)
	return claudeRequiresAdaptiveThinking(model) || strings.HasPrefix(model, "claude-opus-4-6") || strings.HasPrefix(model, "claude-sonnet-4-6")
}

func setClaudeAdaptiveEffort(request *dto.ClaudeRequest, effort string) error {
	switch effort {
	case "none":
		request.Thinking = &dto.Thinking{Type: "disabled"}
		return setClaudeOutputEffort(request, "")
	case "minimal":
		effort = "low"
	case "xhigh":
		if !claudeRequiresAdaptiveThinking(request.Model) {
			effort = "max"
		}
	case "low", "medium", "high", "max":
	default:
		return fmt.Errorf("unsupported Claude reasoning effort %q", effort)
	}
	request.Thinking = &dto.Thinking{Type: "adaptive"}
	request.TopP = nil
	request.Temperature = common.GetPointer(1.0)
	return setClaudeOutputEffort(request, effort)
}

func setClaudeOutputEffort(request *dto.ClaudeRequest, effort string) error {
	config := map[string]any{}
	if len(request.OutputConfig) > 0 {
		if err := common.Unmarshal(request.OutputConfig, &config); err != nil {
			return err
		}
	}
	if config == nil {
		config = map[string]any{}
	}
	if effort == "" {
		delete(config, "effort")
	} else {
		config["effort"] = effort
	}
	if len(config) == 0 {
		request.OutputConfig = nil
		return nil
	}
	data, err := common.Marshal(config)
	if err != nil {
		return err
	}
	request.OutputConfig = data
	return nil
}

// New Claude models reject legacy manual budgets. Convert only that obsolete
// mode, preserving explicit native adaptive/disabled settings and output config.
// Numeric budgets are approximate effort mappings, not exact token guarantees.
func normalizeClaudeThinking(request *dto.ClaudeRequest) error {
	if request == nil || !claudeRequiresAdaptiveThinking(request.Model) {
		return nil
	}
	request.Temperature, request.TopP, request.TopK = nil, nil, nil
	if request.Thinking == nil || request.Thinking.Type != "enabled" {
		return nil
	}
	if budget := request.Thinking.BudgetTokens; budget != nil && *budget <= 0 {
		return fmt.Errorf("Claude enabled thinking requires a positive budget_tokens; use adaptive thinking or explicit disabled instead")
	}
	effort := request.GetEfforts()
	if effort == "" {
		effort = "high"
		if budget := request.Thinking.BudgetTokens; budget != nil && *budget > 0 {
			switch {
			case *budget <= 1024:
				effort = "low"
			case *budget <= 8192:
				effort = "medium"
			}
		}
	}
	if err := setClaudeOutputEffort(request, effort); err != nil {
		return err
	}
	thinking := *request.Thinking
	thinking.Type, thinking.BudgetTokens = "adaptive", nil
	request.Thinking = &thinking
	return nil
}

func trimClaudeEffortSuffix(model string) (string, string, bool) {
	if base, ok := strings.CutSuffix(model, "-xhigh"); ok && claudeSupportsAdaptiveThinking(base) {
		return base, "xhigh", true
	}
	return reasoning.TrimEffortSuffix(model)
}
