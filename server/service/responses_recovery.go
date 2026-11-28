package service

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/samber/hot"
)

const (
	responsesFreshSessionRetryContextKey          = "responses_fresh_session_retry"
	responsesFreshSessionRetryAttemptedContextKey = "responses_fresh_session_retry_attempted"
	responsesEncryptedContinuityCacheNamespace    = "responses_encrypted_continuity:v2"
	responsesEncryptedContinuityTTL               = time.Hour
)

type ResponsesEncryptedContinuityBinding struct {
	ChannelID int    `json:"channel_id"`
	AccountID string `json:"account_id"`
	ItemID    string `json:"item_id"`
}

var (
	responsesEncryptedContinuityOnce  sync.Once
	responsesEncryptedContinuityCache *cachex.HybridCache[ResponsesEncryptedContinuityBinding]
)

func ShouldForceResponsesFreshSession(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(responsesFreshSessionRetryContextKey)
	if !ok {
		return false
	}
	enabled, ok := v.(bool)
	return ok && enabled
}

func EnableResponsesFreshSessionRetry(c *gin.Context) {
	if c == nil {
		return
	}
	c.Set(responsesFreshSessionRetryContextKey, true)
}

func TryStartResponsesEncryptedContextFreshRetry(c *gin.Context, err *types.NewAPIError, request dto.Request) bool {
	if c == nil || err == nil {
		return false
	}
	if err.GetErrorCode() != types.ErrorCodeResponsesEncryptedContextMismatch {
		return false
	}
	if c.Writer != nil && c.Writer.Written() {
		return false
	}
	// Only replay self-contained visible history. Compaction and stored-response
	// handles may be the only copy of prior context; removing them would silently
	// start a different conversation. Legacy compact requests are not replays.
	responses, ok := request.(*dto.OpenAIResponsesRequest)
	if !ok || !canReplayResponsesWithoutReasoning(responses) {
		return false
	}
	if attempted, _ := c.Get(responsesFreshSessionRetryAttemptedContextKey); attempted == true {
		return false
	}
	c.Set(responsesFreshSessionRetryAttemptedContextKey, true)
	EnableResponsesFreshSessionRetry(c)
	return true
}

func canReplayResponsesWithoutReasoning(request *dto.OpenAIResponsesRequest) bool {
	if request == nil || request.PreviousResponseID != "" {
		return false
	}
	if conversation := strings.TrimSpace(string(request.Conversation)); conversation != "" && conversation != "null" {
		return false
	}
	var items []map[string]any
	if err := common.Unmarshal(request.Input, &items); err != nil || len(items) == 0 {
		return false
	}
	hasReasoning, hasUser := false, false
	for _, item := range items {
		if item == nil {
			return false
		}
		kind, _ := item["type"].(string)
		if kind == "reasoning" {
			hasReasoning = true
			continue
		}
		if strings.Contains(kind, "compaction") || kind == "item_reference" || hasResponsesEncryptedState(item) {
			return false
		}
		if item["role"] == "user" {
			hasUser = true
		}
	}
	return hasReasoning && hasUser
}

func hasResponsesEncryptedState(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if key == "encrypted_content" && child != nil && child != "" {
				return true
			}
			if hasResponsesEncryptedState(child) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if hasResponsesEncryptedState(child) {
				return true
			}
		}
	}
	return false
}

func SanitizeOpenAIResponsesFreshSessionPayload(jsonData []byte) ([]byte, error) {
	var payload map[string]any
	if err := common.Unmarshal(jsonData, &payload); err != nil {
		return nil, err
	}
	sanitizeOpenAIResponsesFreshSessionMap(payload)
	return common.Marshal(payload)
}

func SanitizeOpenAIResponsesContinuityPayload(c *gin.Context, jsonData []byte) ([]byte, error) {
	var payload map[string]any
	if err := common.Unmarshal(jsonData, &payload); err != nil {
		return nil, err
	}
	sanitizeOpenAIResponsesContinuityMap(c, payload)
	return common.Marshal(payload)
}

func RecordResponsesEncryptedContinuity(c *gin.Context, itemID string, encryptedContent string) {
	itemID = strings.TrimSpace(itemID)
	encryptedContent = strings.TrimSpace(encryptedContent)
	if itemID == "" || encryptedContent == "" {
		return
	}
	channelID, accountID := responsesContinuityContext(c)
	if channelID <= 0 || accountID == "" {
		return
	}
	key := responsesContinuityCacheKey(channelID, accountID, itemID, encryptedContent)
	if key == "" {
		return
	}
	binding := ResponsesEncryptedContinuityBinding{
		ChannelID: channelID,
		AccountID: accountID,
		ItemID:    itemID,
	}
	if err := getResponsesEncryptedContinuityCache().SetWithTTL(key, binding, responsesEncryptedContinuityTTL); err != nil {
		common.SysError("responses encrypted continuity cache set failed: " + err.Error())
	}
}

func sanitizeOpenAIResponsesFreshSessionMap(payload map[string]any) {
	for _, key := range []string{
		"previous_response_id",
		"prompt_cache_retention",
		"safety_identifier",
		"stream_options",
	} {
		delete(payload, key)
	}
	inputItems, ok := payload["input"].([]any)
	if !ok {
		return
	}
	filtered := inputItems[:0]
	for _, item := range inputItems {
		itemMap, ok := item.(map[string]any)
		if !ok || itemMap["type"] != "reasoning" {
			filtered = append(filtered, item)
			continue
		}
	}
	payload["input"] = filtered
}

func sanitizeOpenAIResponsesContinuityMap(c *gin.Context, payload map[string]any) {
	for _, key := range []string{
		"previous_response_id",
		"prompt_cache_retention",
		"safety_identifier",
		"stream_options",
	} {
		delete(payload, key)
	}
	inputItems, ok := payload["input"].([]any)
	if !ok {
		return
	}
	filtered := inputItems[:0]
	for _, item := range inputItems {
		itemMap, ok := item.(map[string]any)
		if !ok || itemMap["type"] != "reasoning" {
			filtered = append(filtered, item)
			continue
		}
		encryptedContent, _ := itemMap["encrypted_content"].(string)
		if strings.TrimSpace(encryptedContent) == "" {
			continue
		}
		itemID := responsesReasoningItemID(itemMap)
		if !isResponsesEncryptedContinuityAllowed(c, itemID, encryptedContent) {
			continue
		}
		filtered = append(filtered, item)
	}
	payload["input"] = filtered
}

func isResponsesEncryptedContinuityAllowed(c *gin.Context, itemID string, encryptedContent string) bool {
	itemID = strings.TrimSpace(itemID)
	encryptedContent = strings.TrimSpace(encryptedContent)
	if itemID == "" || encryptedContent == "" {
		return false
	}
	channelID, accountID := responsesContinuityContext(c)
	if channelID <= 0 || accountID == "" {
		return false
	}
	key := responsesContinuityCacheKey(channelID, accountID, itemID, encryptedContent)
	if key == "" {
		return false
	}
	binding, found, err := getResponsesEncryptedContinuityCache().Get(key)
	if err != nil {
		common.SysError("responses encrypted continuity cache get failed: " + err.Error())
		return false
	}
	return found &&
		binding.ChannelID == channelID &&
		binding.AccountID == accountID &&
		binding.ItemID == itemID
}

func responsesReasoningItemID(itemMap map[string]any) string {
	for _, key := range []string{"id", "item_id"} {
		if value, ok := itemMap[key].(string); ok {
			if value = strings.TrimSpace(value); value != "" {
				return value
			}
		}
	}
	return ""
}

func responsesContinuityContext(c *gin.Context) (int, string) {
	if c == nil {
		return 0, ""
	}
	channelID := common.GetContextKeyInt(c, constant.ContextKeyChannelId)
	accountID := strings.TrimSpace(c.GetString("codex_account_id"))
	return channelID, accountID
}

func responsesContinuityCacheKey(channelID int, accountID string, itemID string, encryptedContent string) string {
	accountID = strings.TrimSpace(accountID)
	itemID = strings.TrimSpace(itemID)
	encryptedContent = strings.TrimSpace(encryptedContent)
	if channelID <= 0 || accountID == "" || itemID == "" || encryptedContent == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(encryptedContent))
	return strconv.Itoa(channelID) + ":" + accountID + ":" + itemID + ":" + hex.EncodeToString(sum[:])
}

func getResponsesEncryptedContinuityCache() *cachex.HybridCache[ResponsesEncryptedContinuityBinding] {
	responsesEncryptedContinuityOnce.Do(func() {
		responsesEncryptedContinuityCache = cachex.NewHybridCache[ResponsesEncryptedContinuityBinding](cachex.HybridCacheConfig[ResponsesEncryptedContinuityBinding]{
			Namespace: cachex.Namespace(responsesEncryptedContinuityCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.JSONCodec[ResponsesEncryptedContinuityBinding]{},
			Memory: func() *hot.HotCache[string, ResponsesEncryptedContinuityBinding] {
				return hot.NewHotCache[string, ResponsesEncryptedContinuityBinding](hot.LRU, 10_000).
					WithTTL(responsesEncryptedContinuityTTL).
					WithJanitor().
					Build()
			},
		})
	})
	return responsesEncryptedContinuityCache
}

func ResponsesEncryptedContextMismatchStatusCode(statusCode int) int {
	if statusCode <= 0 || statusCode == http.StatusOK {
		return http.StatusBadRequest
	}
	return statusCode
}
