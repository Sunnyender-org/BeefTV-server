package common

import (
	"testing"

	commonpkg "github.com/QuantumNous/new-api/common"
)

func TestSanitizeUnsupportedModelParamsDropsGPT5SamplingFields(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5.5",
		"messages":[{"role":"user","content":"hi"}],
		"temperature":0.7,
		"top_p":0.9,
		"logprobs":true,
		"top_logprobs":3
	}`)

	out, err := SanitizeUnsupportedModelParams(input, nil)
	if err != nil {
		t.Fatalf("SanitizeUnsupportedModelParams returned error: %v", err)
	}

	var payload map[string]any
	if err := commonpkg.Unmarshal(out, &payload); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	for _, key := range []string{"temperature", "top_p", "logprobs", "top_logprobs"} {
		if _, ok := payload[key]; ok {
			t.Fatalf("expected %s to be removed, got %s", key, string(out))
		}
	}
	if got := payload["model"]; got != "gpt-5.5" {
		t.Fatalf("model changed unexpectedly: %#v", got)
	}
}

func TestSanitizeUnsupportedModelParamsUsesRelayInfoModel(t *testing.T) {
	input := []byte(`{"model":"upstream-alias","top_p":0.9}`)
	info := &RelayInfo{OriginModelName: "gpt-5.5-openai-compact"}

	out, err := SanitizeUnsupportedModelParams(input, info)
	if err != nil {
		t.Fatalf("SanitizeUnsupportedModelParams returned error: %v", err)
	}

	var payload map[string]any
	if err := commonpkg.Unmarshal(out, &payload); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if _, ok := payload["top_p"]; ok {
		t.Fatalf("expected top_p to be removed by relay info model, got %s", string(out))
	}
}

func TestSanitizeUnsupportedModelParamsUsesRelayInfoUpstreamModel(t *testing.T) {
	input := []byte(`{"model":"upstream-alias","top_p":0.9}`)
	info := &RelayInfo{ChannelMeta: &ChannelMeta{UpstreamModelName: "gpt-5.5"}}

	out, err := SanitizeUnsupportedModelParams(input, info)
	if err != nil {
		t.Fatalf("SanitizeUnsupportedModelParams returned error: %v", err)
	}

	var payload map[string]any
	if err := commonpkg.Unmarshal(out, &payload); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if _, ok := payload["top_p"]; ok {
		t.Fatalf("expected top_p to be removed by upstream model, got %s", string(out))
	}
}

func TestSanitizeUnsupportedModelParamsKeepsNonGPT5SamplingFields(t *testing.T) {
	input := []byte(`{"model":"gpt-4.1","temperature":0.7,"top_p":0.9}`)

	out, err := SanitizeUnsupportedModelParams(input, nil)
	if err != nil {
		t.Fatalf("SanitizeUnsupportedModelParams returned error: %v", err)
	}

	assertJSONEqual(t, string(input), string(out))
}

func TestSanitizeUnsupportedModelParamsHandlesRelayInfoWithoutChannelMeta(t *testing.T) {
	input := []byte(`{"model":"alias","top_p":0.9}`)
	info := &RelayInfo{OriginModelName: "gpt-4.1"}

	out, err := SanitizeUnsupportedModelParams(input, info)
	if err != nil {
		t.Fatalf("SanitizeUnsupportedModelParams returned error: %v", err)
	}

	assertJSONEqual(t, string(input), string(out))
}
