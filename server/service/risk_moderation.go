package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

const riskModerationCheckedContextKey = "risk_openai_moderation_input_checked"
const riskVisibleWarningContextKey = "risk_visible_warning"

const (
	RiskWarningHeader        = "X-BeefAPI-Risk-Warning"
	RiskSignalHeader         = "X-BeefAPI-Risk-Signal"
	RiskCategoriesHeader     = "X-BeefAPI-Risk-Categories"
	RiskCategoryLabelsHeader = "X-BeefAPI-Risk-Category-Labels"
	RiskRequestIdHeader      = "X-BeefAPI-Risk-Request-Id"
)

// openAIModerationCategories are the category keys we know how to label.
// Unknown keys fall through to the raw category name.
var openAIModerationCategories = map[string]struct{}{
	"harassment":             {},
	"harassment/threatening": {},
	"hate":                   {},
	"hate/threatening":       {},
	"illicit":                {},
	"illicit/violent":        {},
	"self-harm":              {},
	"self-harm/intent":       {},
	"self-harm/instructions": {},
	"sexual":                 {},
	"sexual/minors":          {},
	"violence":               {},
	"violence/graphic":       {},
}

var riskModerationCooldownMemory sync.Map

type openAIModerationRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type openAIModerationResponse struct {
	Id      string                    `json:"id"`
	Model   string                    `json:"model"`
	Results []openAIModerationResult  `json:"results"`
	Error   *openAIModerationAPIError `json:"error,omitempty"`
}

type openAIModerationAPIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   string `json:"param"`
	Code    any    `json:"code"`
}

type openAIModerationResult struct {
	Flagged    bool               `json:"flagged"`
	Categories map[string]bool    `json:"categories"`
	Scores     map[string]float64 `json:"category_scores"`
}

func effectiveOpenAIModerationAPIKey() string {
	if key := strings.TrimSpace(setting.RiskControlOpenAIModerationAPIKey); key != "" {
		return key
	}
	for _, env := range []string{"OPENAI_PLATFORM_API_KEY", "OpenAI_Platform_API_key", "OPENAI_API_KEY"} {
		if key := strings.TrimSpace(os.Getenv(env)); key != "" {
			return key
		}
	}
	return ""
}

func OpenAIModerationProviderConfigured() bool {
	return effectiveOpenAIModerationAPIKey() != ""
}

func TestOpenAIModerationProvider(ctx context.Context) (*openAIModerationResponse, error) {
	return callOpenAIModeration(ctx, []string{"hello from BeefAPI risk moderation provider test"})
}

func effectiveOpenAIModerationBaseURL() string {
	baseURL := strings.TrimRight(strings.TrimSpace(setting.RiskControlOpenAIModerationBaseURL), "/")
	if baseURL == "" {
		return "https://api.openai.com"
	}
	return baseURL
}

func effectiveOpenAIModerationModel() string {
	modelName := strings.TrimSpace(setting.RiskControlOpenAIModerationModel)
	if modelName == "" {
		return "omni-moderation-latest"
	}
	return modelName
}

func effectiveOpenAIModerationTimeout() time.Duration {
	timeoutMs := setting.RiskControlOpenAIModerationTimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 2000
	}
	return time.Duration(timeoutMs) * time.Millisecond
}

func effectiveOpenAIModerationUserCooldown() time.Duration {
	seconds := setting.RiskControlOpenAIModerationUserCooldownSeconds
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func openAIModerationCooldownKey(userID int) string {
	return fmt.Sprintf("risk:openai_moderation:user:%d", userID)
}

func shouldSkipOpenAIModerationForCooldown(info *relaycommon.RelayInfo) bool {
	cooldown := effectiveOpenAIModerationUserCooldown()
	if cooldown <= 0 || info == nil || info.UserId <= 0 {
		return false
	}
	key := openAIModerationCooldownKey(info.UserId)
	if common.RedisEnabled && common.RDB != nil {
		if _, err := common.RedisGet(key); err == nil {
			return true
		}
	}
	if value, ok := riskModerationCooldownMemory.Load(key); ok {
		if expiresAt, ok := value.(time.Time); ok && time.Now().Before(expiresAt) {
			return true
		}
		riskModerationCooldownMemory.Delete(key)
	}
	return false
}

func markOpenAIModerationCooldown(info *relaycommon.RelayInfo) {
	cooldown := effectiveOpenAIModerationUserCooldown()
	if cooldown <= 0 || info == nil || info.UserId <= 0 {
		return
	}
	key := openAIModerationCooldownKey(info.UserId)
	expiresAt := time.Now().Add(cooldown)
	riskModerationCooldownMemory.Store(key, expiresAt)
	if common.RedisEnabled && common.RDB != nil {
		if err := common.RedisSet(key, "1", cooldown); err != nil {
			common.SysLog(fmt.Sprintf("risk moderation cooldown redis set failed: key=%s err=%s", key, err.Error()))
		}
	}
}

func RunOpenAIInputModeration(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	mode := setting.EffectiveOpenAIModerationMode()
	if c == nil || info == nil || !setting.IsRiskModeEnabled(mode) {
		return nil
	}
	if checked, _ := c.Get(riskModerationCheckedContextKey); checked == true {
		return nil
	}
	c.Set(riskModerationCheckedContextKey, true)
	if shouldSkipOpenAIModerationForCooldown(info) {
		return nil
	}

	inputs := extractModerationInputs(info.Request)
	if len(inputs) == 0 {
		return nil
	}

	resp, err := callOpenAIModeration(c.Request.Context(), inputs)
	if err != nil {
		logger.LogError(c, fmt.Sprintf("risk openai moderation failed: %s", err.Error()))
		if setting.RiskControlFailOpen {
			return nil
		}
		return types.NewErrorWithStatusCode(
			errors.New("risk moderation unavailable"),
			types.ErrorCodeDoRequestFailed,
			http.StatusServiceUnavailable,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithNoRecordErrorLog(),
		)
	}

	flagged := flaggedModerationResults(resp.Results)
	if len(flagged) == 0 {
		markOpenAIModerationCooldown(info)
		return nil
	}

	event := buildModerationRiskEvent(info, mode, resp, flagged, len(inputs))
	metadata := map[string]any{}
	_ = common.UnmarshalJsonStr(event.MetadataJson, &metadata)
	addRiskRequestAudience(c, metadata)
	event.MetadataJson = common.MapToJsonStr(metadata)
	if err := model.RecordRiskEvent(event); err != nil {
		logger.LogError(c, fmt.Sprintf("risk moderation event write failed: %s", err.Error()))
		if !setting.RiskControlFailOpen {
			return types.NewErrorWithStatusCode(
				errors.New("risk moderation event write failed"),
				types.ErrorCodeDoRequestFailed,
				http.StatusInternalServerError,
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithNoRecordErrorLog(),
			)
		}
	}

	applyRiskEventDecision(c, event, RiskSignalClassification{
		Source:   model.RiskSourceOpenAIModeration,
		Signal:   model.RiskSignalModerationFlagged,
		Severity: model.RiskSeverityHigh,
		Action:   event.Action,
	}, mode)

	if setting.IsRiskControlWhitelistedUser(info.UserId) {
		return nil
	}
	// Enforce mode only blocks when a high-risk category crossed the action
	// score; low-confidence flags on other categories stay a visible warning.
	if mode != setting.RiskControlModeEnforce || !moderationEventActionEligible(event) {
		applyModerationWarningHeaders(c, info, flagged)
		return nil
	}
	return types.NewErrorWithStatusCode(
		errors.New(moderationFlaggedUserMessage(c, flagged)),
		types.ErrorCodeAccessDenied,
		http.StatusForbidden,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithNoRecordErrorLog(),
	)
}

func callOpenAIModeration(ctx context.Context, inputs []string) (*openAIModerationResponse, error) {
	apiKey := effectiveOpenAIModerationAPIKey()
	if apiKey == "" {
		return nil, errors.New("openai moderation api key is empty")
	}

	payload, err := common.Marshal(openAIModerationRequest{
		Model: effectiveOpenAIModerationModel(),
		Input: inputs,
	})
	if err != nil {
		return nil, err
	}

	reqCtx, cancel := context.WithTimeout(ctx, effectiveOpenAIModerationTimeout())
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, effectiveOpenAIModerationBaseURL()+"/v1/moderations", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	httpResp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer httpResp.Body.Close()

	var moderationResp openAIModerationResponse
	if err := common.DecodeJson(httpResp.Body, &moderationResp); err != nil {
		return nil, err
	}
	if httpResp.StatusCode < http.StatusOK || httpResp.StatusCode >= http.StatusMultipleChoices {
		if moderationResp.Error != nil && moderationResp.Error.Message != "" {
			return nil, fmt.Errorf("openai moderation returned %d: %s", httpResp.StatusCode, moderationResp.Error.Message)
		}
		return nil, fmt.Errorf("openai moderation returned %d", httpResp.StatusCode)
	}
	return &moderationResp, nil
}

func extractModerationInputs(request any) []string {
	switch req := request.(type) {
	case *dto.GeneralOpenAIRequest:
		return extractModerationInputsFromOpenAIRequest(req)
	case dto.GeneralOpenAIRequest:
		return extractModerationInputsFromOpenAIRequest(&req)
	case *dto.OpenAIResponsesRequest:
		return extractModerationInputsFromResponsesRequest(req)
	case dto.OpenAIResponsesRequest:
		return extractModerationInputsFromResponsesRequest(&req)
	default:
		return nil
	}
}

func extractModerationInputsFromOpenAIRequest(req *dto.GeneralOpenAIRequest) []string {
	if req == nil {
		return nil
	}
	inputs := make([]string, 0)
	for i := range req.Messages {
		msg := &req.Messages[i]
		if msg.Role != "" && msg.Role != "user" {
			continue
		}
		for _, item := range msg.ParseContent() {
			if item.Type == dto.ContentTypeText {
				inputs = appendModerationInput(inputs, item.Text)
			}
		}
	}
	if req.Prompt != nil {
		inputs = appendModerationInput(inputs, common.Interface2String(req.Prompt))
	}
	if req.Input != nil {
		inputs = appendModerationInput(inputs, common.Interface2String(req.Input))
	}
	return inputs
}

func extractModerationInputsFromResponsesRequest(req *dto.OpenAIResponsesRequest) []string {
	if req == nil || len(req.Input) == 0 {
		return nil
	}
	var raw any
	if err := common.Unmarshal(req.Input, &raw); err != nil {
		return appendModerationInput(nil, string(req.Input))
	}
	inputs := make([]string, 0)
	collectModerationText(raw, &inputs)
	return inputs
}

func collectModerationText(value any, inputs *[]string) {
	switch v := value.(type) {
	case string:
		*inputs = appendModerationInput(*inputs, v)
	case []any:
		for _, item := range v {
			collectModerationText(item, inputs)
		}
	case map[string]any:
		if role := common.Interface2String(v["role"]); role != "" && role != "user" {
			return
		}
		if text := common.Interface2String(v["text"]); text != "" {
			*inputs = appendModerationInput(*inputs, text)
		}
		if content, ok := v["content"]; ok {
			collectModerationText(content, inputs)
		}
	}
}

func appendModerationInput(inputs []string, text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return inputs
	}
	const maxModerationInputs = 16
	if len(inputs) >= maxModerationInputs {
		return inputs
	}
	return append(inputs, text)
}

func flaggedModerationResults(results []openAIModerationResult) []openAIModerationResult {
	flagged := make([]openAIModerationResult, 0)
	for _, result := range results {
		if result.Flagged {
			flagged = append(flagged, result)
		}
	}
	return flagged
}

func moderationFlaggedUserMessage(c *gin.Context, flagged []openAIModerationResult) string {
	lang := i18n.GetLangFromContext(c)
	return i18n.TForSite(c, i18n.MsgRelayModerationBlocked, map[string]any{
		"Categories": moderationFlaggedUserCategoryText(lang, flagged),
	})
}

func moderationFlaggedShadowWarning(c *gin.Context, flagged []openAIModerationResult) string {
	lang := i18n.GetLangFromContext(c)
	return i18n.Translate(lang, i18n.MsgRelayModerationWarning, map[string]any{
		"Categories": moderationFlaggedUserCategoryText(lang, flagged),
	})
}

func moderationFlaggedVisibleWarning(c *gin.Context, info *relaycommon.RelayInfo, flagged []openAIModerationResult) string {
	lang := i18n.GetLangFromContext(c)
	requestIdHint := ""
	if info != nil && strings.TrimSpace(info.RequestId) != "" {
		requestIdHint = i18n.TForSite(c, i18n.MsgRelayModerationRequestIdHint, map[string]any{
			"RequestId": strings.TrimSpace(info.RequestId),
		})
	}
	return i18n.TForSite(c, i18n.MsgRelayModerationVisibleWarning, map[string]any{
		"Categories":    moderationFlaggedUserCategoryText(lang, flagged),
		"RequestIdHint": requestIdHint,
	})
}

func ConsumeRiskVisibleWarning(c *gin.Context) string {
	if c == nil {
		return ""
	}
	value, exists := c.Get(riskVisibleWarningContextKey)
	if !exists {
		return ""
	}
	warning, _ := value.(string)
	warning = strings.TrimSpace(warning)
	if warning == "" {
		return ""
	}
	c.Set(riskVisibleWarningContextKey, "")
	return warning
}

func applyModerationWarningHeaders(c *gin.Context, info *relaycommon.RelayInfo, flagged []openAIModerationResult) {
	if c == nil {
		return
	}
	lang := i18n.GetLangFromContext(c)
	keys := moderationFlaggedCategoryKeys(flagged)
	labels := moderationFlaggedCategoryLabels(lang, flagged)
	c.Header(RiskWarningHeader, moderationFlaggedShadowWarning(c, flagged))
	c.Header(RiskSignalHeader, model.RiskSignalModerationFlagged)
	if len(keys) > 0 {
		c.Header(RiskCategoriesHeader, strings.Join(keys, ","))
	}
	if len(labels) > 0 {
		c.Header(RiskCategoryLabelsHeader, strings.Join(labels, ","))
	}
	if info != nil && strings.TrimSpace(info.RequestId) != "" {
		c.Header(RiskRequestIdHeader, info.RequestId)
	}
	c.Set(riskVisibleWarningContextKey, moderationFlaggedVisibleWarning(c, info, flagged))
}

func moderationCategorySeparator(lang string) string {
	if strings.HasPrefix(strings.ToLower(lang), "zh") {
		return "、"
	}
	return ", "
}

func moderationFlaggedUserCategoryText(lang string, flagged []openAIModerationResult) string {
	labels := moderationFlaggedCategoryLabels(lang, flagged)
	if len(labels) == 0 {
		return i18n.Translate(lang, i18n.MsgRelayModerationCategoryFallback)
	}
	const maxUserFacingCategories = 4
	separator := moderationCategorySeparator(lang)
	if len(labels) > maxUserFacingCategories {
		return strings.Join(labels[:maxUserFacingCategories], separator) + i18n.Translate(lang, i18n.MsgRelayModerationCategoriesMore)
	}
	return strings.Join(labels, separator)
}

func moderationFlaggedCategoryLabels(lang string, flagged []openAIModerationResult) []string {
	keys := moderationFlaggedCategoryKeys(flagged)
	labels := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		label := moderationCategoryUserLabelForLang(lang, key)
		if label == "" {
			continue
		}
		if _, ok := seen[label]; ok {
			continue
		}
		seen[label] = struct{}{}
		labels = append(labels, label)
	}
	return labels
}

func moderationFlaggedCategoryKeys(flagged []openAIModerationResult) []string {
	categorySet := make(map[string]struct{})
	topCategory := ""
	topScore := 0.0
	for _, result := range flagged {
		for category, enabled := range result.Categories {
			category = strings.TrimSpace(category)
			if enabled && category != "" {
				categorySet[category] = struct{}{}
			}
		}
		for category, score := range result.Scores {
			category = strings.TrimSpace(category)
			if category != "" && score > topScore {
				topScore = score
				topCategory = category
			}
		}
	}
	keys := make([]string, 0, len(categorySet))
	for category := range categorySet {
		keys = append(keys, category)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		return keys
	}
	if topCategory != "" {
		return []string{topCategory}
	}
	return nil
}

// moderationCategoryUserLabel is the zh-CN label used by operator emails and
// review notices, which have no request language.
func moderationCategoryUserLabel(category string) string {
	return moderationCategoryUserLabelForLang(i18n.LangZhCN, category)
}

func moderationCategoryUserLabelForLang(lang string, category string) string {
	category = strings.TrimSpace(category)
	if category == "" {
		return ""
	}
	if _, ok := openAIModerationCategories[category]; ok {
		return i18n.Translate(lang, i18n.MsgRelayModerationCategoryPrefix+category)
	}
	return category
}

func buildModerationRiskEvent(info *relaycommon.RelayInfo, mode string, resp *openAIModerationResponse, flagged []openAIModerationResult, inputCount int) *model.RiskEvent {
	categories := map[string]any{}
	scores := map[string]any{}
	topCategory := ""
	topScore := 0.0
	actionCategory := ""
	actionScore := 0.0
	for _, result := range flagged {
		for category, enabled := range result.Categories {
			if enabled {
				categories[category] = true
			}
		}
		for category, score := range result.Scores {
			existingScore, _ := scores[category].(float64)
			if _, ok := scores[category]; !ok || score > existingScore {
				scores[category] = score
			}
			if score > topScore {
				topScore = score
				topCategory = category
			}
			if score > actionScore && setting.IsRiskControlModerationActionCategory(category) {
				actionScore = score
				actionCategory = category
			}
		}
	}
	action := model.RiskActionReview
	if mode == setting.RiskControlModeEnforce {
		action = model.RiskActionBlockRequest
	}
	actionMinScore := setting.EffectiveOpenAIModerationActionMinScore()
	whitelisted := setting.IsRiskControlWhitelistedUser(info.UserId)
	scoreActionEligible := actionCategory != "" && actionScore >= actionMinScore
	actionEligible := scoreActionEligible && !whitelisted
	severity := model.RiskSeverityHigh
	if !actionEligible {
		severity = model.RiskSeverityMedium
		action = model.RiskActionLog
	}
	metadata := map[string]any{
		"moderation_id":         "",
		"moderation_model":      effectiveOpenAIModerationModel(),
		"input_count":           inputCount,
		"flagged_count":         len(flagged),
		"top_category":          topCategory,
		"top_score":             topScore,
		"action_category":       actionCategory,
		"action_score":          actionScore,
		"action_min_score":      actionMinScore,
		"score_action_eligible": scoreActionEligible,
		"action_eligible":       actionEligible,
		"risk_whitelisted":      whitelisted,
		"target":                "input",
	}
	if resp != nil {
		metadata["moderation_id"] = resp.Id
		if resp.Model != "" {
			metadata["moderation_model"] = resp.Model
		}
	}
	return &model.RiskEvent{
		RequestId:      info.RequestId,
		UserId:         info.UserId,
		TokenId:        info.TokenId,
		ChannelId:      relayInfoChannelId(info),
		ModelName:      info.OriginModelName,
		Provider:       model.RiskProviderOpenAI,
		Source:         model.RiskSourceOpenAIModeration,
		Signal:         model.RiskSignalModerationFlagged,
		Severity:       severity,
		Mode:           mode,
		Action:         action,
		CategoriesJson: common.MapToJsonStr(categories),
		ScoresJson:     common.MapToJsonStr(scores),
		MetadataJson:   common.MapToJsonStr(metadata),
	}
}

func moderationEventActionEligible(event *model.RiskEvent) bool {
	if event == nil {
		return false
	}
	metadata := map[string]any{}
	if err := common.UnmarshalJsonStr(event.MetadataJson, &metadata); err != nil {
		return false
	}
	eligible, _ := metadata["action_eligible"].(bool)
	return eligible
}

func relayInfoChannelId(info *relaycommon.RelayInfo) int {
	if info == nil || info.ChannelMeta == nil {
		return 0
	}
	return info.ChannelMeta.ChannelId
}
