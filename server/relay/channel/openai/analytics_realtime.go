package openai

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// Realtime is a long-lived connection. Record each verified completed response,
// not EOF or connection close, so usage on different days is retained correctly.
func recordRealtimeAnalyticsSuccess(c *gin.Context, info *relaycommon.RelayInfo, body []byte) {
	if c == nil || info == nil || info.IsChannelTest || info.UserId <= 0 {
		return
	}
	var frame struct {
		Type     string `json:"type"`
		Error    any    `json:"error"`
		Response *struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  any    `json:"error"`
			Usage  *struct {
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
			Output []struct {
				Type    string `json:"type"`
				Content []struct {
					Text       string `json:"text"`
					Transcript string `json:"transcript"`
				} `json:"content"`
			} `json:"output"`
		} `json:"response"`
	}
	if common.Unmarshal(body, &frame) != nil || frame.Type != "response.done" || frame.Error != nil || frame.Response == nil {
		return
	}
	r := frame.Response
	if r.Status != "completed" || r.Error != nil || strings.TrimSpace(r.ID) == "" {
		return
	}
	output := r.Usage != nil && r.Usage.OutputTokens > 0
	for _, item := range r.Output {
		if item.Type == "function_call" || item.Type == "custom_tool_call" {
			return
		}
		for _, content := range item.Content {
			if strings.TrimSpace(content.Text) != "" || strings.TrimSpace(content.Transcript) != "" {
				output = true
			}
		}
	}
	if !output {
		return
	}
	requestID := common.GetContextKeyString(c, common.RequestIdKey)
	if requestID == "" {
		requestID = info.RequestId
	}
	if requestID == "" {
		return
	}
	market := c.GetString("market")
	if market == "" {
		market = info.WalletMarket
	}
	model.RecordAnalyticsResult(model.AnalyticsEventModelSuccess, "realtime:"+requestID+":"+r.ID, model.AnalyticsRequestContext{UserID: info.UserId, Market: market, EntryHost: c.GetString("entry_host"), Path: "/v1/realtime"})
}
