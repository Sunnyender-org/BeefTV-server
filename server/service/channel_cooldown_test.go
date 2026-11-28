package service

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

func TestShouldCooldownChannel(t *testing.T) {
	tests := []struct {
		name       string
		err        *types.NewAPIError
		wantCool   bool
		wantApprox time.Duration
	}{
		{name: "nil", err: nil, wantCool: false},
		{
			name:       "reached your limit message",
			err:        types.NewError(errors.New("You have reached your usage limit, try again later"), types.ErrorCodeDoRequestFailed),
			wantCool:   true,
			wantApprox: DefaultChannelCooldownDuration,
		},
		{
			name:       "rate_limit_exceeded code phrase",
			err:        types.NewError(errors.New("rate_limit_exceeded: Please retry"), types.ErrorCodeDoRequestFailed),
			wantCool:   true,
			wantApprox: DefaultChannelCooldownDuration,
		},
		{
			name:       "429 status code without keyword",
			err:        types.WithOpenAIError(types.OpenAIError{Message: "request blocked", Type: "request_error"}, 429),
			wantCool:   true,
			wantApprox: DefaultChannelCooldownDuration,
		},
		{
			name:     "permanent disable signal — invalid_api_key — not a cooldown",
			err:      types.WithOpenAIError(types.OpenAIError{Message: "Invalid api key", Code: "invalid_api_key"}, 401),
			wantCool: false,
		},
		{
			name:     "generic 500 — not a cooldown",
			err:      types.NewError(errors.New("internal server error"), types.ErrorCodeDoRequestFailed),
			wantCool: false,
		},
		{
			// Real-world death-spiral trigger: Go HTTP client emits "context
			// canceled" when CF closes the downstream side while the upstream
			// dial is still in-flight. Without a cooldown, the same dead
			// xueding-style upstream gets re-picked 5× in 125s and triggers
			// Cloudflare 524 for the user.
			name: "context canceled — transport cooldown (2m)",
			err: types.NewError(
				errors.New(`Post "https://xuedingtoken.com/v1/messages": context canceled`),
				types.ErrorCodeDoRequestFailed,
			),
			wantCool:   true,
			wantApprox: TransportErrorCooldownDuration,
		},
		{
			name: "i/o timeout — transport cooldown (2m)",
			err: types.NewError(
				errors.New(`dial tcp: i/o timeout`),
				types.ErrorCodeDoRequestFailed,
			),
			wantCool:   true,
			wantApprox: TransportErrorCooldownDuration,
		},
		{
			name: "connection refused — transport cooldown (2m)",
			err: types.NewError(
				errors.New(`dial tcp 1.2.3.4:443: connect: connection refused`),
				types.ErrorCodeDoRequestFailed,
			),
			wantCool:   true,
			wantApprox: TransportErrorCooldownDuration,
		},
		{
			// Same text but NOT carrying ErrorCodeDoRequestFailed must NOT
			// trigger the transport branch — e.g. an upstream 500 body that
			// happens to contain "i/o timeout" in its message field.
			name: "i/o timeout in response body — not transport cooldown",
			err: types.WithOpenAIError(
				types.OpenAIError{Message: "backend i/o timeout", Type: "server_error"},
				500,
			),
			wantCool: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, dur := ShouldCooldownChannel(tc.err)
			if got != tc.wantCool {
				t.Fatalf("ShouldCooldownChannel returned cool=%v, want %v (err=%v)", got, tc.wantCool, tc.err)
			}
			if got && dur != tc.wantApprox {
				t.Fatalf("ShouldCooldownChannel duration=%v, want %v", dur, tc.wantApprox)
			}
		})
	}
}

func TestShouldCooldownChannelForChannelCodexUsesRetryAfter(t *testing.T) {
	metadata, err := common.Marshal(map[string]int64{
		"codex_retry_after_seconds": int64((37 * time.Minute).Seconds()),
	})
	if err != nil {
		t.Fatal(err)
	}
	apiErr := types.NewError(
		errors.New("codex account rate-limited (429)"),
		types.ErrorCodeDoRequestFailed,
		types.ErrOptionWithStatusCode(429),
		types.ErrOptionWithMetadata(metadata),
	)

	got, dur := ShouldCooldownChannelForChannel(constant.ChannelTypeCodex, apiErr)
	if !got {
		t.Fatal("expected codex rate limit to trigger cooldown")
	}
	if dur != 37*time.Minute {
		t.Fatalf("codex cooldown duration=%v, want %v", dur, 37*time.Minute)
	}
	if !ShouldPreferCooldownOverDisable(constant.ChannelTypeCodex, apiErr) {
		t.Fatal("expected codex rate limit cooldown to take precedence over auto-disable")
	}
}

func TestShouldPreferCooldownOverDisableForKiroQuota(t *testing.T) {
	err := types.NewErrorWithStatusCode(
		errors.New("kiro endpoint AmazonQ quota exhausted"),
		types.ErrorCodeDoRequestFailed,
		http.StatusTooManyRequests,
	)

	got, dur := ShouldCooldownChannelForChannel(constant.ChannelTypeKiro, err)
	if !got {
		t.Fatal("expected kiro quota exhaustion to trigger cooldown")
	}
	if dur != DefaultChannelCooldownDuration {
		t.Fatalf("kiro cooldown duration=%v, want %v", dur, DefaultChannelCooldownDuration)
	}
	if !ShouldPreferCooldownOverDisable(constant.ChannelTypeKiro, err) {
		t.Fatal("expected kiro quota cooldown to take precedence over auto-disable")
	}
}

func TestShouldPreferCooldownOverDisableForCursorAgentV1(t *testing.T) {
	err := types.NewErrorWithStatusCode(
		errors.New("cursor Agent v1 Connect error resource_exhausted: Error"),
		types.ErrorCodeDoRequestFailed,
		http.StatusTooManyRequests,
	)

	got, dur := ShouldCooldownChannelForChannel(constant.ChannelTypeCursorAgentV1, err)
	if !got {
		t.Fatal("expected cursor agent v1 resource_exhausted to trigger cooldown")
	}
	if dur != DefaultChannelCooldownDuration {
		t.Fatalf("cursor agent v1 cooldown duration=%v, want %v", dur, DefaultChannelCooldownDuration)
	}
	if !ShouldPreferCooldownOverDisable(constant.ChannelTypeCursorAgentV1, err) {
		t.Fatal("expected cursor agent v1 cooldown to take precedence over auto-disable")
	}
	if !ShouldPreferCooldownOverDisable(constant.ChannelTypeCursorAgent, err) {
		t.Fatal("expected cursor sdk legacy cooldown to take precedence over auto-disable")
	}
}

func TestShouldCooldownChannelForChannelCodexUsesUsageResetWhenLonger(t *testing.T) {
	metadata, err := common.Marshal(map[string]int64{
		"codex_retry_after_seconds":       60,
		"codex_usage_reset_after_seconds": int64((2 * time.Hour).Seconds()),
	})
	if err != nil {
		t.Fatal(err)
	}
	apiErr := types.NewError(
		errors.New("codex account rate-limited (429)"),
		types.ErrorCodeDoRequestFailed,
		types.ErrOptionWithStatusCode(429),
		types.ErrOptionWithMetadata(metadata),
	)

	got, dur := ShouldCooldownChannelForChannel(constant.ChannelTypeCodex, apiErr)
	if !got {
		t.Fatal("expected codex rate limit to trigger cooldown")
	}
	if dur != 2*time.Hour {
		t.Fatalf("codex cooldown duration=%v, want %v", dur, 2*time.Hour)
	}
}

func TestShouldCooldownChannelForChannelCodexFallsBackWhenRetryAfterMissing(t *testing.T) {
	err := types.NewError(
		errors.New("codex account rate-limited (429)"),
		types.ErrorCodeDoRequestFailed,
		types.ErrOptionWithStatusCode(429),
	)

	got, dur := ShouldCooldownChannelForChannel(constant.ChannelTypeCodex, err)
	if !got {
		t.Fatal("expected codex rate limit to trigger cooldown")
	}
	if dur != DefaultChannelCooldownDuration {
		t.Fatalf("codex fallback cooldown duration=%v, want %v", dur, DefaultChannelCooldownDuration)
	}
}

func TestShouldCooldownChannelForChannelCodexTransportStaysShort(t *testing.T) {
	err := types.NewError(
		errors.New(`Post "https://chatgpt.com/backend-api/codex/responses": context deadline exceeded`),
		types.ErrorCodeDoRequestFailed,
	)

	got, dur := ShouldCooldownChannelForChannel(constant.ChannelTypeCodex, err)
	if !got {
		t.Fatal("expected codex transport error to trigger cooldown")
	}
	if dur != TransportErrorCooldownDuration {
		t.Fatalf("codex transport cooldown duration=%v, want %v", dur, TransportErrorCooldownDuration)
	}
	if ShouldPreferCooldownOverDisable(constant.ChannelTypeCodex, err) {
		t.Fatal("transport cooldown must not take precedence as codex rolling-window quota exhaustion")
	}
}

func TestShouldCheckCodexUsageLimitAlertForErrorAllowsOAuthAccountChannels(t *testing.T) {
	err := types.NewError(
		errors.New("5-hour limit reached"),
		types.ErrorCodeDoRequestFailed,
		types.ErrOptionWithStatusCode(429),
	)

	for _, channelType := range []int{
		constant.ChannelTypeCodex,
		constant.ChannelTypeChatGPTWeb,
		constant.ChannelTypeGptImage,
	} {
		if !ShouldCheckCodexUsageLimitAlertForError(channelType, err) {
			t.Fatalf("expected channel type %d to trigger codex usage alert check", channelType)
		}
	}
	if ShouldCheckCodexUsageLimitAlertForError(constant.ChannelTypeOpenAI, err) {
		t.Fatal("plain OpenAI channel must not trigger codex usage alert check")
	}
}

func TestShouldCheckCodexUsageLimitAlertForErrorIgnoresTransportErrors(t *testing.T) {
	err := types.NewError(
		errors.New(`Post "https://chatgpt.com/backend-api/codex/responses": i/o timeout`),
		types.ErrorCodeDoRequestFailed,
	)

	if ShouldCheckCodexUsageLimitAlertForError(constant.ChannelTypeCodex, err) {
		t.Fatal("transport error must not trigger codex usage alert check")
	}
}
