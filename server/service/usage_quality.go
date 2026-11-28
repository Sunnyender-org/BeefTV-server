package service

import (
	"math"

	"github.com/gin-gonic/gin"
)

const (
	UsageQualityUnknown   = "unknown"
	UsageQualityObserved  = "observed"
	UsageQualityEstimated = "estimated"

	UsageEstimateBasisMaxRequestBoundaryOutputCharge = "max(request_boundary,observed_output_charge)"
	UsageEstimateReasonNoAuthoritativeInputReceipt   = "cursor_agent_v1_no_authoritative_input_receipt"

	usageObservedOutputKey            = "output_tokens"
	usageObservedCompletedSearchKey   = "completed_searches"
	usageObservedApprovedSearchKey    = "hosted_search_requests_approved"
	usageObservedCitationKey          = "citation_count"
	usageObservedProgressKey          = "progress_event_count"
	usageObservedLatencyKey           = "latency_seconds"
	otherHostedSearchCallCountKey     = "cursor_agent_v1_hosted_search_call_count"
	otherHostedSearchApprovedKey      = "cursor_agent_v1_hosted_search_requests_approved"
	otherUsageInputUnknownKey         = "usage_input_unknown"
	otherUsageEstimateBasisKey        = "usage_estimate_basis"
	otherUsageEstimateRequestBoundary = "usage_estimate_request_boundary"
	otherUsageEstimateOutputChargeKey = "usage_estimate_observed_output_charge"
)

type optionalInt struct {
	Value   int
	Present bool
}

type optionalBool struct {
	Value   bool
	Present bool
}

func usageQualityStatus(observed bool) string {
	if observed {
		return UsageQualityObserved
	}
	return UsageQualityUnknown
}

func coerceInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int8:
		return int(typed), true
	case int16:
		return int(typed), true
	case int32:
		return int(typed), true
	case int64:
		if typed < math.MinInt || typed > math.MaxInt {
			return 0, false
		}
		return int(typed), true
	case uint:
		if typed > math.MaxInt {
			return 0, false
		}
		return int(typed), true
	case uint8:
		return int(typed), true
	case uint16:
		return int(typed), true
	case uint32:
		return int(typed), true
	case uint64:
		if typed > math.MaxInt {
			return 0, false
		}
		return int(typed), true
	case float32:
		return int(typed), true
	case float64:
		return int(typed), true
	case bool:
		if typed {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
}

func coerceBool(value any) (bool, bool) {
	switch typed := value.(type) {
	case bool:
		return typed, true
	case string:
		if typed == "true" || typed == "1" {
			return true, true
		}
		if typed == "false" || typed == "0" || typed == "" {
			return false, true
		}
		return false, false
	default:
		n, ok := coerceInt(value)
		if !ok {
			return false, false
		}
		return n != 0, true
	}
}

func contextValue(ctx *gin.Context, key string) (any, bool) {
	if ctx == nil {
		return nil, false
	}
	value, exists := ctx.Get(key)
	if !exists || value == nil {
		return nil, false
	}
	return value, true
}

func otherValue(other map[string]interface{}, key string) (any, bool) {
	if other == nil {
		return nil, false
	}
	value, exists := other[key]
	if !exists || value == nil {
		return nil, false
	}
	return value, true
}

func lookupValue(ctx *gin.Context, other map[string]interface{}, keys ...string) (any, bool) {
	for _, key := range keys {
		if value, exists := contextValue(ctx, key); exists {
			return value, true
		}
	}
	for _, key := range keys {
		if value, exists := otherValue(other, key); exists {
			return value, true
		}
	}
	return nil, false
}

func lookupInt(ctx *gin.Context, other map[string]interface{}, keys ...string) optionalInt {
	value, exists := lookupValue(ctx, other, keys...)
	if !exists {
		return optionalInt{}
	}
	n, ok := coerceInt(value)
	if !ok {
		return optionalInt{Present: true}
	}
	return optionalInt{Value: n, Present: true}
}

func lookupBool(ctx *gin.Context, other map[string]interface{}, keys ...string) optionalBool {
	value, exists := lookupValue(ctx, other, keys...)
	if !exists {
		return optionalBool{}
	}
	flag, ok := coerceBool(value)
	if !ok {
		return optionalBool{Present: true}
	}
	return optionalBool{Value: flag, Present: true}
}

func qualityString(quality map[string]interface{}, field string) string {
	if quality == nil {
		return ""
	}
	value, _ := quality[field].(string)
	return value
}

func stripUnknownUsageTelemetry(other map[string]interface{}, quality map[string]interface{}) {
	if other == nil || quality == nil {
		return
	}
	if qualityString(quality, "input") == UsageQualityUnknown {
		delete(other, "input_tokens_total")
	}
	if qualityString(quality, "cache_read") == UsageQualityUnknown {
		delete(other, "cache_tokens")
	}
	if qualityString(quality, "cache_write") == UsageQualityUnknown {
		delete(other, "cache_creation_tokens")
		delete(other, "cache_creation_tokens_5m")
		delete(other, "cache_creation_tokens_1h")
		delete(other, "cache_write_tokens")
	}
}

func persistPresent(other map[string]interface{}, key string, present bool, value any) {
	if other == nil || !present {
		return
	}
	other[key] = value
}
