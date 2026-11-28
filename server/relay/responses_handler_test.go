package relay

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func TestOpenAIResponsesRequestFromRelayRequestPreservesCompactRoutingFields(t *testing.T) {
	globalSettings := model_setting.GetGlobalSettings()
	originalPassThrough := globalSettings.PassThroughRequestEnabled
	globalSettings.PassThroughRequestEnabled = false
	defer func() {
		globalSettings.PassThroughRequestEnabled = originalPassThrough
	}()

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", strings.NewReader(`{
		"model":"gpt-5.6-luna",
		"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"compact"}]}],
		"client_metadata":{"type":"cli_rs","version":"0.144.0"},
		"prompt_cache_key":"cache-compact-1",
		"service_tier":"priority"
	}`))
	c.Request.Header.Set("Content-Type", "application/json")
	defer common.CleanupBodyStorage(c)

	compactRequest, err := helper.GetAndValidateResponsesCompactionRequest(c)
	if err != nil {
		t.Fatalf("GetAndValidateResponsesCompactionRequest returned error: %v", err)
	}
	info := &relaycommon.RelayInfo{
		Request: compactRequest,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelSetting: dto.ChannelSettings{PassThroughBodyEnabled: false},
		},
	}
	if globalSettings.PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		t.Fatal("test must exercise the typed compact path with pass-through disabled")
	}

	responsesRequest, apiErr := openAIResponsesRequestFromRelayRequest(info.Request)
	if apiErr != nil {
		t.Fatalf("openAIResponsesRequestFromRelayRequest returned error: %v", apiErr)
	}
	payload, err := common.Marshal(responsesRequest)
	if err != nil {
		t.Fatalf("Marshal(responsesRequest) returned error: %v", err)
	}

	if got := gjson.GetBytes(payload, "client_metadata.type").String(); got != "cli_rs" {
		t.Fatalf("client_metadata.type = %q, want cli_rs; payload=%s", got, string(payload))
	}
	if got := gjson.GetBytes(payload, "prompt_cache_key").String(); got != "cache-compact-1" {
		t.Fatalf("prompt_cache_key = %q, want cache-compact-1; payload=%s", got, string(payload))
	}
	if got := gjson.GetBytes(payload, "service_tier").String(); got != "priority" {
		t.Fatalf("service_tier = %q, want priority; payload=%s", got, string(payload))
	}
}

func TestOpenAIResponsesRequestFromRelayRequestPreservesExplicitEmptyCompactServiceTier(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", strings.NewReader(`{
		"model":"gpt-5.6-luna",
		"input":[],
		"service_tier":""
	}`))
	c.Request.Header.Set("Content-Type", "application/json")
	defer common.CleanupBodyStorage(c)

	compactRequest, err := helper.GetAndValidateResponsesCompactionRequest(c)
	if err != nil {
		t.Fatalf("GetAndValidateResponsesCompactionRequest returned error: %v", err)
	}
	responsesRequest, apiErr := openAIResponsesRequestFromRelayRequest(compactRequest)
	if apiErr != nil {
		t.Fatalf("openAIResponsesRequestFromRelayRequest returned error: %v", apiErr)
	}
	payload, err := common.Marshal(responsesRequest)
	if err != nil {
		t.Fatalf("Marshal(responsesRequest) returned error: %v", err)
	}
	if !gjson.GetBytes(payload, "service_tier").Exists() {
		t.Fatalf("explicit empty service_tier was dropped: %s", string(payload))
	}
}
