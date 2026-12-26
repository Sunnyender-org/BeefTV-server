package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Log struct {
	Id               int     `json:"id" gorm:"index:idx_created_at_id,priority:1;index:idx_user_id_id,priority:2"`
	UserId           int     `json:"user_id" gorm:"index;index:idx_user_id_id,priority:1;index:idx_uid_type_cat,priority:1"`
	TeamId           int     `json:"team_id,omitempty" gorm:"default:0;index:idx_logs_team_created,priority:1"`
	CreatedAt        int64   `json:"created_at" gorm:"bigint;index:idx_created_at_id,priority:2;index:idx_created_at_type;index:idx_uid_type_cat,priority:3;index:idx_logs_team_created,priority:2"`
	Type             int     `json:"type" gorm:"index:idx_created_at_type;index:idx_uid_type_cat,priority:2"`
	Content          string  `json:"content"`
	Username         string  `json:"username" gorm:"index;index:index_username_model_name,priority:2;default:''"`
	TokenName        string  `json:"token_name" gorm:"index;default:''"`
	ModelName        string  `json:"model_name" gorm:"index;index:index_username_model_name,priority:1;default:''"`
	Quota            int     `json:"quota" gorm:"default:0"`
	PromptTokens     int     `json:"prompt_tokens" gorm:"default:0"`
	CompletionTokens int     `json:"completion_tokens" gorm:"default:0"`
	UseTime          int     `json:"use_time" gorm:"default:0"`
	IsStream         bool    `json:"is_stream"`
	ChannelId        int     `json:"channel" gorm:"index"`
	ChannelName      string  `json:"channel_name" gorm:"->"`
	TokenId          int     `json:"token_id" gorm:"default:0;index"`
	Group            string  `json:"group" gorm:"index"`
	Ip               string  `json:"ip" gorm:"index;default:''"`
	RequestId        string  `json:"request_id,omitempty" gorm:"type:varchar(64);index:idx_logs_request_id;default:''"`
	Market           string  `json:"market" gorm:"type:varchar(16);index;default:'domestic'"`
	SiteVariant      string  `json:"site_variant" gorm:"type:varchar(16);index;default:'cn'"`
	EntryHost        string  `json:"entry_host" gorm:"type:varchar(255);index;default:''"`
	TokenSiteScope   string  `json:"token_site_scope" gorm:"type:varchar(16);index;default:'domestic'"`
	PricebookID      string  `json:"pricebook_id" gorm:"type:varchar(64);index;default:''"`
	PricingVersion   string  `json:"pricing_version" gorm:"type:varchar(128);index;default:''"`
	BillingCurrency  string  `json:"billing_currency" gorm:"type:varchar(16);index;default:''"`
	BillingKey       *string `json:"-" gorm:"type:varchar(96);uniqueIndex:ux_logs_billing_key"`
	Other            string  `json:"other"`
}

// don't use iota, avoid change log type value
const (
	LogTypeUnknown = 0
	LogTypeTopup   = 1
	LogTypeConsume = 2
	LogTypeManage  = 3
	LogTypeSystem  = 4
	LogTypeError   = 5
	LogTypeRefund  = 6
)

const (
	errorLogAggregationWindowSeconds = 10 * 60
	errorLogAggregationMaxRequestIds = 50
)

// Keys in Log.Other written by the relay error path so the user-facing log
// view can show exactly what the API response showed.
const (
	LogOtherUserMessage    = "user_message"
	LogOtherUserErrorCode  = "user_error_code"
	LogOtherUserStatusCode = "user_status_code"
)

// userVisibleErrorLogContent returns the text a non-admin may see for an
// error log. Raw `content` holds the upstream error (masked URLs only) and is
// admin-only; the console mirrors the API response instead. Legacy rows that
// predate user_message fall back to a neutral sentence in the site language.
func userVisibleErrorLogContent(log *Log, other map[string]interface{}) string {
	if other != nil {
		if msg, ok := other[LogOtherUserMessage].(string); ok && strings.TrimSpace(msg) != "" {
			return msg
		}
	}
	lang := i18n.LangZhCN
	if log.Market == WalletMarketGlobal {
		lang = i18n.LangEn
	}
	msg := i18n.Translate(lang, i18n.MsgRelayErrorLogRedacted)
	if log.RequestId != "" {
		msg = common.MessageWithRequestId(msg, log.RequestId)
	}
	return msg
}

func escapeLikeLiteral(input string) string {
	input = strings.ReplaceAll(input, "!", "!!")
	input = strings.ReplaceAll(input, "%", "!%")
	input = strings.ReplaceAll(input, "_", "!_")
	return input
}

func quotedLogGroupCol() string {
	if logGroupCol != "" {
		return logGroupCol
	}
	if common.UsingPostgreSQL {
		return `"group"`
	}
	return "`group`"
}

func queryRequestId(tx *gorm.DB, requestId string) *gorm.DB {
	if requestId == "" {
		return tx
	}
	pattern := "%" + escapeLikeLiteral(requestId) + "%"
	return tx.Where("(logs.request_id = ? OR logs.other LIKE ? ESCAPE '!')", requestId, pattern)
}

func intFromInterface(value interface{}, fallback int) int {
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case float32:
		return int(v)
	default:
		return fallback
	}
}

func int64FromInterface(value interface{}, fallback int64) int64 {
	switch v := value.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case float32:
		return int64(v)
	default:
		return fallback
	}
}

func stringSliceFromInterface(value interface{}) []string {
	values, ok := value.([]interface{})
	if !ok {
		return nil
	}
	result := make([]string, 0, len(values))
	for _, item := range values {
		if str, ok := item.(string); ok && str != "" {
			result = append(result, str)
		}
	}
	return result
}

func appendBoundedUniqueString(values []string, value string, limit int) []string {
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	values = append(values, value)
	if limit > 0 && len(values) > limit {
		return values[len(values)-limit:]
	}
	return values
}

// scrubUpstreamErrorFieldsForUser replaces upstream-chosen error codes and
// statuses in `other` with the values the caller actually received, so the
// console cannot be used to read the provider's raw error taxonomy.
func scrubUpstreamErrorFieldsForUser(other map[string]interface{}) {
	if other == nil {
		return
	}
	userCode, hasCode := other[LogOtherUserErrorCode].(string)
	userStatus, hasStatus := other[LogOtherUserStatusCode]
	if !hasCode {
		userCode = string(types.ErrorCodeUpstreamError)
	}
	if !hasStatus {
		userStatus = nil
	}
	other["error_code"] = userCode
	delete(other, "error_type")
	if userStatus != nil {
		other["status_code"] = userStatus
	} else {
		delete(other, "status_code")
	}
	// Operator-only retry forensics carry the upstream's own codes.
	delete(other, "retry_diagnostics")
	if attempt, ok := other["request_error_attempt"].(map[string]interface{}); ok {
		attempt["last_error_code"] = userCode
		delete(attempt, "last_error_type")
		if userStatus != nil {
			attempt["last_status_code"] = userStatus
		} else {
			delete(attempt, "last_status_code")
		}
	}
}

func formatUserLogs(logs []*Log, startIdx int) {
	for i := range logs {
		logs[i].ChannelName = ""
		var otherMap map[string]interface{}
		otherMap, _ = common.StrToMap(logs[i].Other)
		if logs[i].Type == LogTypeError {
			logs[i].Content = userVisibleErrorLogContent(logs[i], otherMap)
			scrubUpstreamErrorFieldsForUser(otherMap)
		}
		if otherMap != nil {
			// Remove admin-only debug fields.
			delete(otherMap, "admin_info")
			// Enterprise customers request the public model; supplier mappings
			// belong to the unmodified operator log, not the customer response.
			if logs[i].Market == WalletMarketEnterprise {
				delete(otherMap, "is_model_mapped")
				delete(otherMap, "upstream_model_name")
			}
			// delete(otherMap, "reject_reason")
			delete(otherMap, "stream_status")
			// Channel identity is operator information.
			delete(otherMap, "channel_name")
			delete(otherMap, "channel_type")
			// Never expose supplier names or procurement pricing stored in internal
			// video_second_billing snapshots through customer log endpoints.
			sanitizeOtherVideoSecondBilling(otherMap)
		}
		logs[i].Other = common.MapToJsonStr(otherMap)
		logs[i].Id = startIdx + i + 1
	}
}

func GetLogByTokenId(tokenId int) (logs []*Log, err error) {
	err = LOG_DB.Model(&Log{}).Where("token_id = ?", tokenId).Order("id desc").Limit(common.MaxRecentItems).Find(&logs).Error
	formatUserLogs(logs, 0)
	return logs, err
}

func RecordLog(userId int, logType int, content string) {
	RecordLogForMarket(userId, logType, content, WalletMarketDomestic)
}

func RecordLogForMarket(userId int, logType int, content, market string) {
	RecordLogForMarketWithOther(userId, logType, content, market, nil)
}

func resolveLogTeamID(explicit int, other map[string]interface{}, c *gin.Context) int {
	if explicit > 0 {
		return explicit
	}
	if other != nil {
		if raw, ok := other["team_id"]; ok && raw != nil {
			if id := int(int64FromInterface(raw, 0)); id > 0 {
				return id
			}
		}
	}
	if c != nil {
		if id := c.GetInt("beeftv_team_id"); id > 0 {
			return id
		}
	}
	return 0
}

func RecordLogForMarketWithOther(userId int, logType int, content, market string, other map[string]interface{}) {
	if logType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	username, _ := GetUsernameById(userId, false)
	otherStr := ""
	if len(other) > 0 {
		otherStr = common.MapToJsonStr(other)
	}
	log := &Log{
		Market:    normalizeWalletMarket(market),
		UserId:    userId,
		TeamId:    resolveLogTeamID(0, other, nil),
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      logType,
		Content:   content,
		Other:     otherStr,
	}
	err := LOG_DB.Create(log).Error
	if err != nil {
		common.SysLog("failed to record log: " + err.Error())
	}
}

func RecordErrorLog(c *gin.Context, userId int, channelId int, modelName string, tokenName string, content string, tokenId int, useTimeSeconds int,
	isStream bool, group string, other map[string]interface{}) {
	logger.LogInfo(c, fmt.Sprintf("record error log: userId=%d, channelId=%d, modelName=%s, tokenName=%s, content=%s", userId, channelId, modelName, tokenName, content))
	username := c.GetString("username")
	requestId := c.GetString(common.RequestIdKey)
	otherStr := common.MapToJsonStr(other)
	now := common.GetTimestamp()
	// 判断是否需要记录 IP
	needRecordIp := false
	if settingMap, err := GetUserSetting(userId, false); err == nil {
		if settingMap.RecordIpLog {
			needRecordIp = true
		}
	}
	ip := ""
	// Background channel tests can carry context metadata without an HTTP request.
	if needRecordIp && c.Request != nil {
		ip = c.ClientIP()
	}
	market := c.GetString("market")
	if aggregateDuplicateErrorLog(userId, channelId, modelName, tokenName, content, tokenId, useTimeSeconds, isStream, group, requestId, now, otherStr, ip, market) {
		return
	}
	log := &Log{
		UserId:           userId,
		TeamId:           resolveLogTeamID(0, other, c),
		Username:         username,
		CreatedAt:        now,
		Type:             LogTypeError,
		Content:          content,
		PromptTokens:     0,
		CompletionTokens: 0,
		TokenName:        tokenName,
		ModelName:        modelName,
		Quota:            0,
		ChannelId:        channelId,
		TokenId:          tokenId,
		UseTime:          useTimeSeconds,
		IsStream:         isStream,
		Group:            group,
		Ip:               ip,
		RequestId:        requestId,
		Market:           market,
		SiteVariant:      c.GetString("site_variant"),
		EntryHost:        c.GetString("entry_host"),
		TokenSiteScope:   c.GetString("token_site_scope"),
		PricebookID:      c.GetString("pricebook_id"),
		PricingVersion:   c.GetString("pricing_version"),
		BillingCurrency:  c.GetString("billing_currency"),
		Other:            otherStr,
	}
	err := LOG_DB.Create(log).Error
	if err != nil {
		logger.LogError(c, "failed to record log: "+err.Error())
	}
}

func aggregateDuplicateErrorLog(userId int, channelId int, modelName string, tokenName string, content string, tokenId int, useTimeSeconds int,
	isStream bool, group string, requestId string, now int64, otherStr string, ip string, market string) bool {
	if userId == 0 || content == "" {
		return false
	}
	var existing Log
	err := LOG_DB.Where(
		"user_id = ? AND type = ? AND channel_id = ? AND token_id = ? AND model_name = ? AND token_name = ? AND content = ? AND "+quotedLogGroupCol()+" = ? AND is_stream = ? AND market = ? AND created_at >= ?",
		userId,
		LogTypeError,
		channelId,
		tokenId,
		modelName,
		tokenName,
		content,
		group,
		isStream,
		market,
		now-errorLogAggregationWindowSeconds,
	).Order("id desc").First(&existing).Error
	if err != nil {
		return false
	}

	otherMap, err := common.StrToMap(existing.Other)
	if err != nil || otherMap == nil {
		otherMap = map[string]interface{}{}
	}
	incomingOther, err := common.StrToMap(otherStr)
	if err == nil {
		for key, value := range incomingOther {
			if _, exists := otherMap[key]; !exists {
				otherMap[key] = value
			}
		}
	}

	aggregation := map[string]interface{}{}
	if raw, ok := otherMap["error_aggregation"].(map[string]interface{}); ok {
		aggregation = raw
	}
	count := intFromInterface(aggregation["count"], 1) + 1
	firstAt := int64FromInterface(aggregation["first_at"], existing.CreatedAt)
	firstRequestId, _ := aggregation["first_request_id"].(string)
	if firstRequestId == "" {
		firstRequestId = existing.RequestId
	}
	requestIds := stringSliceFromInterface(aggregation["request_ids"])
	requestIds = appendBoundedUniqueString(requestIds, existing.RequestId, errorLogAggregationMaxRequestIds)
	requestIds = appendBoundedUniqueString(requestIds, requestId, errorLogAggregationMaxRequestIds)

	aggregation["count"] = count
	aggregation["first_at"] = firstAt
	aggregation["last_at"] = now
	aggregation["first_request_id"] = firstRequestId
	aggregation["last_request_id"] = requestId
	aggregation["request_ids"] = requestIds
	otherMap["error_aggregation"] = aggregation

	updates := map[string]interface{}{
		"created_at": now,
		"use_time":   useTimeSeconds,
		"request_id": requestId,
		"other":      common.MapToJsonStr(otherMap),
	}
	if ip != "" {
		updates["ip"] = ip
	}
	return LOG_DB.Model(&Log{}).Where("id = ?", existing.Id).Updates(updates).Error == nil
}

type RecordConsumeLogParams struct {
	ChannelId        int                    `json:"channel_id"`
	TeamId           int                    `json:"team_id,omitempty"`
	PromptTokens     int                    `json:"prompt_tokens"`
	CompletionTokens int                    `json:"completion_tokens"`
	ModelName        string                 `json:"model_name"`
	TokenName        string                 `json:"token_name"`
	Quota            int                    `json:"quota"`
	Content          string                 `json:"content"`
	TokenId          int                    `json:"token_id"`
	UseTimeSeconds   int                    `json:"use_time_seconds"`
	IsStream         bool                   `json:"is_stream"`
	Group            string                 `json:"group"`
	Other            map[string]interface{} `json:"other"`
}

var usageReceiptAdditiveOtherKeys = []string{
	"subscription_pre_consumed",
	"subscription_post_delta",
	"subscription_consumed",
	"wallet_pre_consumed",
	"wallet_post_delta",
	"wallet_quota_deducted",
	"billing_shortfall_quota",
}

// MarkUsageReceiptConsumeLogTurnAbandoned rewrites the user-visible consume
// row after a parked tool turn is closed at its provisional floor.
func MarkUsageReceiptConsumeLogTurnAbandoned(billingKey string) error {
	billingKey = strings.TrimSpace(billingKey)
	if billingKey == "" {
		return nil
	}
	var existing Log
	if err := LOG_DB.Where("billing_key = ?", billingKey).Limit(1).Find(&existing).Error; err != nil {
		return err
	}
	if existing.Id == 0 {
		return nil
	}
	other := map[string]any{}
	if existing.Other != "" {
		_ = common.UnmarshalJsonStr(existing.Other, &other)
	}
	other["usage_receipt_state"] = UsageBillingReceiptStateFinal
	other["usage_estimated"] = true
	other["usage_estimate_reason"] = "cursor_turn_abandoned"
	encoded, err := common.Marshal(other)
	if err != nil {
		return err
	}
	return LOG_DB.Model(&existing).Updates(map[string]any{
		"content": "本轮未完成，按预估结算",
		"other":   string(encoded),
	}).Error
}

// UpsertUsageReceiptConsumeLog keeps one visible consume log for one logical
// upstream Run. A provisional tool boundary creates it; terminal usage replaces
// token/quota fields while cumulative funding attribution is merged.
func UpsertUsageReceiptConsumeLog(c *gin.Context, userId int, billingKey string, params RecordConsumeLogParams) error {
	requestID := c.GetString(common.RequestIdKey)
	requestPath := ""
	if c.Request != nil && c.Request.URL != nil {
		requestPath = c.Request.URL.Path
	}
	market := c.GetString("market")
	entryHost := c.GetString("entry_host")
	RecordAnalyticsFirstSuccessfulRequestWithSite(userId, params.ModelName, requestID, requestPath, market, entryHost)
	if params.Other == nil {
		params.Other = map[string]interface{}{}
	}
	if market != "" {
		params.Other["market"] = market
	}
	if siteVariant := c.GetString("site_variant"); siteVariant != "" {
		params.Other["site_variant"] = siteVariant
	}
	if entryHost != "" {
		params.Other["entry_host"] = entryHost
	}
	if !common.LogConsumeEnabled {
		return nil
	}
	billingKey = strings.TrimSpace(billingKey)
	if billingKey == "" || len(billingKey) > 96 {
		return errors.New("invalid usage receipt billing key")
	}
	incomingState, _ := params.Other["usage_receipt_state"].(string)
	replaceProvisional := params.Other["usage_reconciliation_mode"] == "replace_provisional"
	quotaDelta := params.Quota
	wrote := false
	for attempt := 0; attempt < 4; attempt++ {
		var existing Log
		err := LOG_DB.Where("billing_key = ?", billingKey).Limit(1).Find(&existing).Error
		if err != nil {
			return err
		}
		if existing.Id == 0 {
			username := c.GetString("username")
			ip := ""
			if settingMap, settingErr := GetUserSetting(userId, false); settingErr == nil && settingMap.RecordIpLog && c.Request != nil {
				ip = c.ClientIP()
			}
			log := &Log{
				UserId: userId, TeamId: resolveLogTeamID(params.TeamId, params.Other, c), Username: username, CreatedAt: common.GetTimestamp(), Type: LogTypeConsume,
				Content: params.Content, PromptTokens: params.PromptTokens, CompletionTokens: params.CompletionTokens,
				TokenName: params.TokenName, ModelName: params.ModelName, Quota: params.Quota,
				ChannelId: params.ChannelId, TokenId: params.TokenId, UseTime: params.UseTimeSeconds,
				IsStream: params.IsStream, Group: params.Group, Ip: ip, RequestId: requestID,
				BillingKey:      &billingKey,
				Market:          market,
				SiteVariant:     c.GetString("site_variant"),
				EntryHost:       entryHost,
				TokenSiteScope:  c.GetString("token_site_scope"),
				PricebookID:     c.GetString("pricebook_id"),
				PricingVersion:  c.GetString("pricing_version"),
				BillingCurrency: c.GetString("billing_currency"),
				Other:           common.MapToJsonStr(params.Other),
			}
			result := LOG_DB.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "billing_key"}}, DoNothing: true}).Create(log)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 1 {
				wrote = true
				break
			}
			continue
		}

		var previousOther map[string]interface{}
		if existing.Other != "" {
			_ = common.UnmarshalJsonStr(existing.Other, &previousOther)
		}
		if previousOther == nil {
			previousOther = map[string]interface{}{}
		}
		existingState, _ := previousOther["usage_receipt_state"].(string)
		if existingState == UsageBillingReceiptStateFinal || incomingState == UsageBillingReceiptStateProvisional {
			return nil
		}
		if !replaceProvisional {
			for _, key := range usageReceiptAdditiveOtherKeys {
				params.Other[key] = int64FromInterface(previousOther[key], 0) + int64FromInterface(params.Other[key], 0)
			}
		}
		quotaDelta = params.Quota - existing.Quota
		updates := map[string]interface{}{
			"content": params.Content, "prompt_tokens": params.PromptTokens,
			"completion_tokens": params.CompletionTokens, "model_name": params.ModelName,
			"token_name": params.TokenName, "quota": params.Quota,
			"channel_id": params.ChannelId, "token_id": params.TokenId,
			"use_time": params.UseTimeSeconds, "is_stream": params.IsStream,
			"group": params.Group, "request_id": requestID,
			"other": common.MapToJsonStr(params.Other),
		}
		for column, value := range map[string]string{
			"market":           market,
			"site_variant":     c.GetString("site_variant"),
			"entry_host":       entryHost,
			"token_site_scope": c.GetString("token_site_scope"),
			"pricebook_id":     c.GetString("pricebook_id"),
			"pricing_version":  c.GetString("pricing_version"),
			"billing_currency": c.GetString("billing_currency"),
		} {
			if value != "" {
				updates[column] = value
			}
		}
		if tid := resolveLogTeamID(params.TeamId, params.Other, c); tid > 0 {
			updates["team_id"] = tid
		}
		if err := LOG_DB.Model(&Log{}).Where("id = ?", existing.Id).Updates(updates).Error; err != nil {
			return err
		}
		wrote = true
		break
	}
	if !wrote {
		return errors.New("usage receipt consume log contention exceeded retry limit")
	}
	if common.DataExportEnabled && quotaDelta != 0 {
		username := c.GetString("username")
		gopool.Go(func() {
			LogQuotaData(userId, username, params.ModelName, quotaDelta, common.GetTimestamp(), params.PromptTokens+params.CompletionTokens, market)
		})
	}
	return nil
}

func RecordConsumeLog(c *gin.Context, userId int, params RecordConsumeLogParams) {
	requestID := c.GetString(common.RequestIdKey)
	requestPath := ""
	if c.Request != nil && c.Request.URL != nil {
		requestPath = c.Request.URL.Path
	}
	market := c.GetString("market")
	entryHost := c.GetString("entry_host")
	RecordAnalyticsFirstSuccessfulRequestWithSite(userId, params.ModelName, requestID, requestPath, market, entryHost)
	if params.Other == nil {
		params.Other = map[string]interface{}{}
	}
	if market != "" {
		params.Other["market"] = market
	}
	if siteVariant := c.GetString("site_variant"); siteVariant != "" {
		params.Other["site_variant"] = siteVariant
	}
	if entryHost != "" {
		params.Other["entry_host"] = entryHost
	}
	if !common.LogConsumeEnabled {
		return
	}
	logger.LogInfo(c, fmt.Sprintf("record consume log: userId=%d, params=%s", userId, common.GetJsonString(params)))
	username := c.GetString("username")
	requestId := requestID
	otherStr := common.MapToJsonStr(params.Other)
	// 判断是否需要记录 IP
	needRecordIp := false
	if settingMap, err := GetUserSetting(userId, false); err == nil {
		if settingMap.RecordIpLog {
			needRecordIp = true
		}
	}
	log := &Log{
		UserId:           userId,
		TeamId:           resolveLogTeamID(params.TeamId, params.Other, c),
		Username:         username,
		CreatedAt:        common.GetTimestamp(),
		Type:             LogTypeConsume,
		Content:          params.Content,
		PromptTokens:     params.PromptTokens,
		CompletionTokens: params.CompletionTokens,
		TokenName:        params.TokenName,
		ModelName:        params.ModelName,
		Quota:            params.Quota,
		ChannelId:        params.ChannelId,
		TokenId:          params.TokenId,
		UseTime:          params.UseTimeSeconds,
		IsStream:         params.IsStream,
		Group:            params.Group,
		Ip: func() string {
			if needRecordIp && c.Request != nil {
				return c.ClientIP()
			}
			return ""
		}(),
		RequestId:       requestId,
		Market:          market,
		SiteVariant:     c.GetString("site_variant"),
		EntryHost:       entryHost,
		TokenSiteScope:  c.GetString("token_site_scope"),
		PricebookID:     c.GetString("pricebook_id"),
		PricingVersion:  c.GetString("pricing_version"),
		BillingCurrency: c.GetString("billing_currency"),
		Other:           otherStr,
	}
	err := LOG_DB.Create(log).Error
	if err != nil {
		logger.LogError(c, "failed to record log: "+err.Error())
	}
	if common.DataExportEnabled {
		gopool.Go(func() {
			LogQuotaData(userId, username, params.ModelName, params.Quota, common.GetTimestamp(), params.PromptTokens+params.CompletionTokens, market)
		})
	}
}

type RecordTaskBillingLogParams struct {
	UserId      int
	TeamId      int
	LogType     int
	Content     string
	ChannelId   int
	ModelName   string
	Quota       int
	TokenId     int
	Group       string
	Other       map[string]interface{}
	Market      string
	RequestID   string
	SubmittedAt int64
}

type RecordOnlineTaskConsumeLogParams struct {
	ImagePricing                *types.ImagePricing
	WalletMarket                string
	UserId                      int
	TaskID                      string
	ArtifactID                  string
	ChannelId                   int
	ModelName                   string
	Quota                       int
	PromptTokens                int
	CompletionTokens            int
	UseTimeSeconds              int
	Group                       string
	FundingSource               string
	BillingPreference           string
	ReservedQuota               int64
	WalletReserved              int64
	SubscriptionReserved        int64
	SubscriptionId              int
	SubscriptionPeriodEpoch     int64
	AppliedPostDelta            int64
	ShortfallQuota              int64
	BillingReservationRequestId string
	WalletSettled               int64
	SubscriptionSettled         int64
	SubscriptionAllocations     []BillingReservationAllocation
	CreatedAt                   int64
}

// RecordOnlineTaskConsumeLogOnce projects one durable online-task ledger into
// the existing user consume log. BillingKey is unique while NULL for all
// legacy rows, so a crash after insert but before outbox acknowledgement can
// safely replay without duplicating the user's bill history.
func RecordOnlineTaskConsumeLogOnce(params RecordOnlineTaskConsumeLogParams) error {
	if !common.LogConsumeEnabled {
		return nil
	}
	if LOG_DB == nil {
		return errors.New("log database is unavailable")
	}
	params.TaskID = strings.TrimSpace(params.TaskID)
	if params.UserId <= 0 || params.TaskID == "" {
		return errors.New("invalid online task consume log identity")
	}
	billingKey := "online-task:" + params.TaskID
	username, _ := GetUsernameById(params.UserId, false)
	createdAt := params.CreatedAt
	if createdAt <= 0 {
		createdAt = common.GetTimestamp()
	}
	other := map[string]interface{}{
		"online_experience":       true,
		"market":                  normalizeWalletMarket(params.WalletMarket),
		"task_id":                 params.TaskID,
		"artifact_id":             params.ArtifactID,
		"funding_source":          params.FundingSource,
		"billing_source":          params.FundingSource,
		"billing_observed":        true,
		"billing_preference":      params.BillingPreference,
		"billing_reserved_quota":  params.ReservedQuota,
		"billing_actual_quota":    params.Quota,
		"billing_shortfall_quota": params.ShortfallQuota,
	}
	if params.ImagePricing != nil {
		other["image_pricing"] = *params.ImagePricing
	}
	if strings.TrimSpace(params.BillingReservationRequestId) != "" {
		other["subscription_consumed"] = params.SubscriptionSettled
		other["wallet_quota_deducted"] = params.WalletSettled
		if len(params.SubscriptionAllocations) == 1 {
			other["subscription_id"] = params.SubscriptionAllocations[0].SubscriptionId
		}
		if len(params.SubscriptionAllocations) > 0 {
			allocations := make([]map[string]interface{}, 0, len(params.SubscriptionAllocations))
			for _, allocation := range params.SubscriptionAllocations {
				if allocation.ReservedAmount == 0 && allocation.SettledAmount == 0 && allocation.AppliedDelta == 0 {
					continue
				}
				entry := map[string]interface{}{
					"subscription_id": allocation.SubscriptionId,
					"period_epoch":    allocation.PeriodEpoch,
					"pre_consumed":    allocation.ReservedAmount,
					"settled_amount":  allocation.SettledAmount,
					"applied_delta":   allocation.AppliedDelta,
				}
				if allocation.AbsorbedAmount > 0 {
					entry["absorbed_amount"] = allocation.AbsorbedAmount
				}
				if allocation.AbsorbedReason != "" {
					entry["absorbed_reason"] = allocation.AbsorbedReason
				}
				allocations = append(allocations, entry)
			}
			if len(allocations) > 0 {
				other["subscription_allocations"] = allocations
			}
		}
	} else {
		switch params.FundingSource {
		case OnlineTaskFundingSourceSubscription:
			consumed := params.SubscriptionReserved + params.AppliedPostDelta
			if consumed < 0 {
				consumed = 0
			}
			other["subscription_id"] = params.SubscriptionId
			other["subscription_pre_consumed"] = params.SubscriptionReserved
			other["subscription_post_delta"] = params.AppliedPostDelta
			other["subscription_consumed"] = consumed
			other["subscription_period_epoch"] = params.SubscriptionPeriodEpoch
			other["wallet_quota_deducted"] = int64(0)
		case OnlineTaskFundingSourceWallet:
			walletDeducted := params.WalletReserved + params.AppliedPostDelta
			if walletDeducted < 0 {
				walletDeducted = 0
			}
			other["subscription_consumed"] = int64(0)
			other["wallet_quota_deducted"] = walletDeducted
		default:
			other["subscription_consumed"] = int64(0)
			other["wallet_quota_deducted"] = int64(0)
		}
	}
	log := &Log{
		UserId:           params.UserId,
		Market:           normalizeWalletMarket(params.WalletMarket),
		Username:         username,
		CreatedAt:        createdAt,
		Type:             LogTypeConsume,
		Content:          "在线体验图片任务",
		ModelName:        params.ModelName,
		Quota:            params.Quota,
		PromptTokens:     params.PromptTokens,
		CompletionTokens: params.CompletionTokens,
		UseTime:          params.UseTimeSeconds,
		ChannelId:        params.ChannelId,
		Group:            params.Group,
		RequestId:        params.TaskID,
		BillingKey:       &billingKey,
		Other:            common.MapToJsonStr(other),
	}
	result := LOG_DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "billing_key"}},
		DoNothing: true,
	}).Create(log)
	if result.Error != nil {
		return result.Error
	}
	return nil
}

func RecordTaskBillingLog(params RecordTaskBillingLogParams) {
	if err := recordTaskBillingLog(params, ""); err != nil {
		common.SysLog("failed to record task billing log: " + err.Error())
	}
}
func RecordTaskBillingLogOnce(params RecordTaskBillingLogParams, billingKey string) error {
	if billingKey == "" || len(billingKey) > 96 {
		return errors.New("invalid billing log key")
	}
	return recordTaskBillingLog(params, billingKey)
}

func recordTaskBillingLog(params RecordTaskBillingLogParams, billingKey string) error {
	if params.LogType == LogTypeConsume && !common.LogConsumeEnabled {
		return nil
	}
	username, _ := GetUsernameById(params.UserId, false)
	tokenName := ""
	if params.TokenId > 0 {
		if token, err := GetTokenById(params.TokenId); err == nil {
			tokenName = token.Name
		}
	}
	log := &Log{
		UserId:         params.UserId,
		TeamId:         resolveLogTeamID(params.TeamId, params.Other, nil),
		Username:       username,
		CreatedAt:      common.GetTimestamp(),
		Type:           params.LogType,
		Content:        params.Content,
		TokenName:      tokenName,
		ModelName:      params.ModelName,
		Quota:          params.Quota,
		ChannelId:      params.ChannelId,
		TokenId:        params.TokenId,
		Group:          params.Group,
		Other:          common.MapToJsonStr(params.Other),
		Market:         normalizeWalletMarket(params.Market),
		SiteVariant:    normalizeWalletMarket(params.Market),
		TokenSiteScope: normalizeWalletMarket(params.Market),
		RequestId:      params.RequestID,
	}
	log.PricebookID, _ = params.Other["pricebook_id"].(string)
	log.PricingVersion, _ = params.Other["pricing_version"].(string)
	log.BillingCurrency, _ = params.Other["billing_currency"].(string)
	if log.Market == WalletMarketGlobal && log.BillingCurrency == "" {
		log.BillingCurrency = "USD"
	}
	if LOG_DB == nil {
		return errors.New("log database unavailable")
	}
	if billingKey != "" {
		log.BillingKey = &billingKey
		result := LOG_DB.Clauses(clause.OnConflict{DoNothing: true}).Create(log)
		if result.Error != nil {
			return result.Error
		}
		return exportVideoSubmissionQuotaData(username, params, billingKey)
	}
	if err := LOG_DB.Create(log).Error; err != nil {
		return err
	}
	return exportVideoSubmissionQuotaData(username, params, "")
}

func excludeDeferredCursorHarnessUsage(tx *gorm.DB, includeDeferred bool) *gorm.DB {
	if includeDeferred {
		return tx
	}
	return tx.Where("(logs.other IS NULL OR NOT (" + deferredUsageMatchSQL + "))")
}

type logViewMode int

const (
	logViewRaw logViewMode = iota
	logViewRequests
	logViewOverview
)

func GetAllLogs(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, startIdx int, num int, channel int, group string, requestId string, includeDeferred bool, markets ...string) (logs []*Log, total int64, err error) {
	return getAllLogs(logType, startTimestamp, endTimestamp, modelName, username, tokenName, startIdx, num, channel, group, requestId, includeDeferred, logViewRaw, markets...)
}

func GetAllUsageLogs(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, startIdx int, num int, channel int, group string, requestId string, includeDeferred bool, markets ...string) (logs []*Log, total int64, err error) {
	mode := logViewRaw
	if logType == LogTypeUnknown || logType == LogTypeConsume {
		mode = logViewRequests
	}
	return getAllLogs(logType, startTimestamp, endTimestamp, modelName, username, tokenName, startIdx, num, channel, group, requestId, includeDeferred, mode, markets...)
}

// GetAllConsoleLogs returns the unified console activity feed: async task
// adjustment rows are folded just like view=requests when viewing All/Consume,
// while top-ups, membership purchases, and management/cloud-space events stay
// visible instead of being hidden behind a usage-only filter.
func GetAllConsoleLogs(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, startIdx int, num int, channel int, group string, requestId string, includeDeferred bool, markets ...string) (logs []*Log, total int64, err error) {
	mode := logViewRaw
	if logType == LogTypeUnknown || logType == LogTypeConsume {
		mode = logViewOverview
	}
	return getAllLogs(logType, startTimestamp, endTimestamp, modelName, username, tokenName, startIdx, num, channel, group, requestId, includeDeferred, mode, markets...)
}

// countAllLogsByExclusion computes the exact unfiltered admin log count using
// total - COUNT(UNION of distinct excluded ids) inside one SQL statement so
// PostgreSQL can combine idx_created_at_type (Index Only Scan) with partial
// exclusion indexes instead of scanning full heap/other text for every row.
func countAllLogsByExclusion(db *gorm.DB, logType int, startTimestamp, endTimestamp int64, includeDeferred bool, mode logViewMode) (int64, error) {
	baseConds := make([]string, 0, 4)
	baseArgs := make([]interface{}, 0, 4)
	if logType != LogTypeUnknown {
		baseConds = append(baseConds, "logs.type = ?")
		baseArgs = append(baseArgs, logType)
	}
	if mode == logViewRequests {
		baseConds = append(baseConds, "logs.type IN (2, 6, 5)")
	}
	if startTimestamp != 0 {
		baseConds = append(baseConds, "logs.created_at >= ?")
		baseArgs = append(baseArgs, startTimestamp)
	}
	if endTimestamp != 0 {
		baseConds = append(baseConds, "logs.created_at <= ?")
		baseArgs = append(baseArgs, endTimestamp)
	}
	baseWhere := ""
	if len(baseConds) > 0 {
		baseWhere = " WHERE " + strings.Join(baseConds, " AND ")
	}

	excBranches := make([]string, 0, 4)
	if !includeDeferred {
		excBranches = append(excBranches, deferredUsageMatchSQL)
	}
	if mode == logViewRequests || mode == logViewOverview {
		if logType == LogTypeUnknown || logType == LogTypeConsume || logType == LogTypeRefund {
			excBranches = append(excBranches, legacyTaskAdjustmentMatchSQL)
		}
		excBranches = append(excBranches, typedVideoAdjustmentMatchSQL)
		if logType == LogTypeUnknown || logType == LogTypeError {
			excBranches = append(excBranches, pairedVideoReserveErrorExistsSQL)
		}
	}

	var total int64
	if len(excBranches) == 0 {
		query := "SELECT COUNT(*) AS total FROM logs" + baseWhere
		if err := db.Raw(query, baseArgs...).Scan(&total).Error; err != nil {
			return 0, err
		}
		return total, nil
	}

	unionParts := make([]string, 0, len(excBranches))
	args := make([]interface{}, 0, len(baseArgs)*(1+len(excBranches)))
	args = append(args, baseArgs...)
	for _, branch := range excBranches {
		where := " WHERE (" + branch + ")"
		if baseWhere != "" {
			where = baseWhere + " AND (" + branch + ")"
		}
		unionParts = append(unionParts, "SELECT logs.id FROM logs"+where)
		args = append(args, baseArgs...)
	}
	query := "SELECT (SELECT COUNT(*) FROM logs" + baseWhere + ") - (SELECT COUNT(*) FROM (" + strings.Join(unionParts, " UNION ") + ") AS excluded_logs) AS total"
	if err := db.Raw(query, args...).Scan(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

func getAllLogs(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, startIdx int, num int, channel int, group string, requestId string, includeDeferred bool, mode logViewMode, markets ...string) (logs []*Log, total int64, err error) {
	var tx *gorm.DB
	if logType == LogTypeUnknown {
		tx = LOG_DB
	} else {
		tx = LOG_DB.Where("logs.type = ?", logType)
	}

	if len(markets) > 0 && markets[0] != "" {
		tx = tx.Where("logs.market = ?", markets[0])
	}

	if modelName != "" {
		tx = tx.Where("logs.model_name like ?", modelName)
	}
	if username != "" {
		tx = tx.Where("logs.username = ?", username)
	}
	if tokenName != "" {
		tx = tx.Where("logs.token_name = ?", tokenName)
	}
	tx = queryRequestId(tx, requestId)
	if startTimestamp != 0 {
		tx = tx.Where("logs.created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("logs.created_at <= ?", endTimestamp)
	}
	if channel != 0 {
		tx = tx.Where("logs.channel_id = ?", channel)
	}
	if group != "" {
		tx = tx.Where("logs."+quotedLogGroupCol()+" = ?", group)
	}
	tx = excludeDeferredCursorHarnessUsage(tx, includeDeferred)
	switch mode {
	case logViewRequests:
		tx = excludeTaskAdjustments(tx.Where("logs.type IN ?", []int{LogTypeConsume, LogTypeRefund, LogTypeError}))
	case logViewOverview:
		tx = excludeTaskAdjustments(tx)
	}
	hasMarketFilter := len(markets) > 0 && markets[0] != ""
	isPostgres := LOG_DB != nil && LOG_DB.Dialector != nil && LOG_DB.Dialector.Name() == "postgres"
	useFastCount := isPostgres && modelName == "" && username == "" && tokenName == "" && requestId == "" && channel == 0 && group == "" && !hasMarketFilter
	if useFastCount {
		total, err = countAllLogsByExclusion(LOG_DB, logType, startTimestamp, endTimestamp, includeDeferred, mode)
	} else {
		err = tx.Model(&Log{}).Count(&total).Error
	}
	if err != nil {
		return nil, 0, err
	}
	err = tx.Order("logs.id desc").Limit(num).Offset(startIdx).Find(&logs).Error
	if err != nil {
		return nil, 0, err
	}

	if mode == logViewRequests || mode == logViewOverview {
		if err = projectTaskUsageLogsForAdmin(logs); err != nil {
			return nil, 0, err
		}
	}
	channelIds := types.NewSet[int]()
	for _, log := range logs {
		if log.ChannelId != 0 {
			channelIds.Add(log.ChannelId)
		}
	}

	if channelIds.Len() > 0 {
		var channels []struct {
			Id   int    `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		if common.MemoryCacheEnabled {
			// Cache get channel
			for _, channelId := range channelIds.Items() {
				if cacheChannel, err := CacheGetChannel(channelId); err == nil {
					channels = append(channels, struct {
						Id   int    `gorm:"column:id"`
						Name string `gorm:"column:name"`
					}{
						Id:   channelId,
						Name: cacheChannel.Name,
					})
				}
			}
		} else {
			// Bulk query channels from DB
			if err = DB.Table("channels").Select("id, name").Where("id IN ?", channelIds.Items()).Find(&channels).Error; err != nil {
				return logs, total, err
			}
		}
		channelMap := make(map[int]string, len(channels))
		for _, channel := range channels {
			channelMap[channel.Id] = channel.Name
		}
		for i := range logs {
			logs[i].ChannelName = channelMap[logs[i].ChannelId]
		}
	}

	return logs, total, err
}

const logSearchCountLimit = 10000

func GetUserLogs(userId int, logType int, startTimestamp int64, endTimestamp int64, modelName string, tokenName string, startIdx int, num int, group string, requestId string, includeDeferred bool, markets ...string) (logs []*Log, total int64, err error) {
	return getUserLogs(userId, logType, startTimestamp, endTimestamp, modelName, tokenName, startIdx, num, group, requestId, includeDeferred, logViewRaw, 0, markets...)
}

func GetUserUsageLogs(userId int, logType int, startTimestamp int64, endTimestamp int64, modelName string, tokenName string, startIdx int, num int, group string, requestId string, includeDeferred bool, markets ...string) (logs []*Log, total int64, err error) {
	mode := logViewRaw
	if logType == LogTypeUnknown || logType == LogTypeConsume {
		mode = logViewRequests
	}
	return getUserLogs(userId, logType, startTimestamp, endTimestamp, modelName, tokenName, startIdx, num, group, requestId, includeDeferred, mode, 0, markets...)
}

func GetUserConsoleLogs(userId int, logType int, startTimestamp int64, endTimestamp int64, modelName string, tokenName string, startIdx int, num int, group string, requestId string, includeDeferred bool, markets ...string) (logs []*Log, total int64, err error) {
	mode := logViewRaw
	if logType == LogTypeUnknown || logType == LogTypeConsume {
		mode = logViewOverview
	}
	return getUserLogs(userId, logType, startTimestamp, endTimestamp, modelName, tokenName, startIdx, num, group, requestId, includeDeferred, mode, 0, markets...)
}

func GetUserUsageLogsForToken(userID, tokenID, logType int, start, end int64, modelName string, offset, limit int, requestID, market string) ([]*Log, int64, error) {
	return getUserLogs(userID, logType, start, end, modelName, "", offset, limit, "", requestID, false, logViewRequests, tokenID, market)
}

func getUserLogs(userId int, logType int, startTimestamp int64, endTimestamp int64, modelName string, tokenName string, startIdx int, num int, group string, requestId string, includeDeferred bool, mode logViewMode, tokenID int, markets ...string) (logs []*Log, total int64, err error) {
	var tx *gorm.DB
	if logType == LogTypeUnknown {
		tx = LOG_DB.Where("logs.user_id = ?", userId)
	} else {
		tx = LOG_DB.Where("logs.user_id = ? and logs.type = ?", userId, logType)
	}
	if len(markets) > 0 && markets[0] != "" {
		tx = tx.Where("logs.market = ?", markets[0])
	}

	if tokenID > 0 {
		tx = tx.Where("logs.token_id = ?", tokenID)
	}
	if modelName != "" {
		modelNamePattern, err := sanitizeLikePattern(modelName)
		if err != nil {
			return nil, 0, err
		}
		tx = tx.Where("logs.model_name LIKE ? ESCAPE '!'", modelNamePattern)
	}
	if tokenName != "" {
		tx = tx.Where("logs.token_name = ?", tokenName)
	}
	tx = queryRequestId(tx, requestId)
	if startTimestamp != 0 {
		tx = tx.Where("logs.created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("logs.created_at <= ?", endTimestamp)
	}
	if group != "" {
		tx = tx.Where("logs."+quotedLogGroupCol()+" = ?", group)
	}
	tx = excludeDeferredCursorHarnessUsage(tx, includeDeferred)
	switch mode {
	case logViewRequests:
		tx = excludeTaskAdjustmentsForUser(tx.Where("logs.type IN ?", []int{LogTypeConsume, LogTypeRefund, LogTypeError}), userId)
	case logViewOverview:
		tx = excludeTaskAdjustmentsForUser(tx, userId)
	}
	err = tx.Model(&Log{}).Limit(logSearchCountLimit).Count(&total).Error
	if err != nil {
		common.SysError("failed to count user logs: " + err.Error())
		return nil, 0, errors.New("查询日志失败")
	}
	err = tx.Order("logs.id desc").Limit(num).Offset(startIdx).Find(&logs).Error
	if err != nil {
		common.SysError("failed to search user logs: " + err.Error())
		return nil, 0, errors.New("查询日志失败")
	}

	if mode == logViewRequests || mode == logViewOverview {
		if err = projectTaskUsageLogs(logs); err != nil {
			return nil, 0, err
		}
	}
	formatUserLogs(logs, startIdx)
	return logs, total, err
}

// Team usage uses the billing journal before request-level projection, so late
// settlement charges and refunds are attributed to the date they were posted.
func beefTVTeamUsageQuery(teamID int, start, end int64) *gorm.DB {
	tx := LOG_DB.Model(&Log{}).Where("logs.team_id = ? AND logs.type IN ?", teamID, []int{LogTypeConsume, LogTypeRefund})
	if start > 0 {
		tx = tx.Where("logs.created_at >= ?", start)
	}
	if end > 0 {
		tx = tx.Where("logs.created_at <= ?", end)
	}
	return excludeDeferredCursorHarnessUsage(tx, false)
}

type BeefTVTeamUsageBucket struct {
	DayStart  int64  `json:"day_start"`
	UserID    int    `json:"user_id"`
	ModelName string `json:"model_name"`
	Charged   int64  `json:"charged"`
	Refunded  int64  `json:"refunded"`
}

// SummarizeBeefTVTeamUsage requires an active team manager. Group in SQL so
// dashboard size depends on active member/model pairs, not total log count.
func SummarizeBeefTVTeamUsage(teamID int, days int, now time.Time) (int64, []BeefTVTeamUsageBucket, error) {
	if teamID <= 0 || LOG_DB == nil || (days != 7 && days != 30) {
		return 0, nil, errors.New("无法读取团队概览")
	}
	local := now.In(beefTVCSTZone)
	start := time.Date(local.Year(), local.Month(), local.Day()-days+1, 0, 0, 0, 0, beefTVCSTZone).Unix()
	rows := make([]BeefTVTeamUsageBucket, 0)
	// Modulo avoids dialect-specific date functions and database time zones.
	err := beefTVTeamUsageQuery(teamID, start, now.Unix()).
		Select(`logs.created_at - ((logs.created_at - ?) % 86400) AS day_start,
			logs.user_id, logs.model_name,
			SUM(CASE WHEN logs.type = ? THEN logs.quota ELSE 0 END) AS charged,
			SUM(CASE WHEN logs.type = ? THEN logs.quota ELSE 0 END) AS refunded`,
			start, LogTypeConsume, LogTypeRefund).
		Group("day_start, logs.user_id, logs.model_name").Scan(&rows).Error
	if err != nil {
		return 0, nil, errors.New("统计团队消耗失败")
	}
	return start, rows, nil
}

// ListBeefTVTeamUsageLogs returns paginated team-billed model usage logs (consume & refund)
// for a BeefTV team. Callers MUST enforce role scoping before calling (regular members pass
// filterUserID = callerUserID; owner/admin may pass 0 for all members or a specific member ID).
func ListBeefTVTeamUsageLogs(teamID int, filterUserID int, modelName string, startTimestamp, endTimestamp int64, page, pageSize int) ([]*Log, int64, int64, error) {
	if teamID <= 0 || LOG_DB == nil {
		return []*Log{}, 0, 0, nil
	}
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}
	baseTx := beefTVTeamUsageQuery(teamID, startTimestamp, endTimestamp)
	if filterUserID > 0 {
		baseTx = baseTx.Where("logs.user_id = ?", filterUserID)
	}
	if trimmedModel := strings.TrimSpace(modelName); trimmedModel != "" {
		escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(trimmedModel)
		baseTx = baseTx.Where("logs.model_name LIKE ? ESCAPE '!'", "%"+escaped+"%")
	}

	// Aggregate exact net quota across matching rows (including task adjustments before projection).
	var netAgg struct {
		NetQuota int64 `gorm:"column:net_quota"`
	}
	if err := baseTx.Session(&gorm.Session{}).
		Select(fmt.Sprintf("COALESCE(SUM(CASE WHEN logs.type = %d THEN logs.quota WHEN logs.type = %d THEN -logs.quota ELSE 0 END), 0) AS net_quota", LogTypeConsume, LogTypeRefund)).
		Scan(&netAgg).Error; err != nil {
		return nil, 0, 0, errors.New("统计团队消耗失败")
	}

	visibleTx := excludeTaskAdjustments(baseTx.Session(&gorm.Session{}))
	var total int64
	if err := visibleTx.Limit(logSearchCountLimit).Count(&total).Error; err != nil {
		return nil, 0, 0, errors.New("查询团队消耗日志失败")
	}
	startIdx := (page - 1) * pageSize
	var logs []*Log
	if err := visibleTx.Order("logs.created_at DESC, logs.id DESC").Limit(pageSize).Offset(startIdx).Find(&logs).Error; err != nil {
		return nil, 0, 0, errors.New("查询团队消耗日志失败")
	}
	if err := projectTaskUsageLogs(logs); err != nil {
		return nil, 0, 0, err
	}
	formatUserLogs(logs, startIdx)
	return logs, total, netAgg.NetQuota, nil
}

const beefTVLogsTeamIDBackfillOptionKey = "beeftv_logs_team_id_backfilled_v1"

// BackfillBeefTVTeamLogIDsOnce populates logs.team_id from historical other JSON
// for team-billed consume/refund rows created before logs.team_id was introduced.
// Runs strictly once (guarded by options sentinel) and scopes to created_at >=
// earliest beeftv_teams.created_at so startup stays fast even on large log tables.
func BackfillBeefTVTeamLogIDsOnce(mainDB, logDB *gorm.DB) error {
	if mainDB == nil || logDB == nil {
		return nil
	}
	if !mainDB.Migrator().HasTable(&Option{}) || !mainDB.Migrator().HasTable(&BeefTVTeam{}) || !logDB.Migrator().HasTable(&Log{}) {
		return nil
	}
	var done Option
	err := mainDB.Where(&Option{Key: beefTVLogsTeamIDBackfillOptionKey}).First(&done).Error
	if err == nil && done.Value == "true" {
		return nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	var minCreated struct {
		MinCreatedAt int64 `gorm:"column:min_created_at"`
	}
	if err := mainDB.Model(&BeefTVTeam{}).Select("COALESCE(MIN(created_at), 0) AS min_created_at").Scan(&minCreated).Error; err != nil {
		return err
	}
	if minCreated.MinCreatedAt > 0 {
		cutoff := minCreated.MinCreatedAt - 3600
		if cutoff < 0 {
			cutoff = 0
		}
		lastID := 0
		const batchSize = 500
		for {
			var rows []struct {
				Id    int    `gorm:"column:id"`
				Other string `gorm:"column:other"`
			}
			if err := logDB.Model(&Log{}).
				Select("id, other").
				Where("id > ? AND created_at >= ? AND team_id = 0 AND type IN ?", lastID, cutoff, []int{LogTypeConsume, LogTypeRefund}).
				Order("id ASC").
				Limit(batchSize).
				Scan(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				break
			}
			for _, r := range rows {
				lastID = r.Id
				if r.Other == "" || !strings.Contains(r.Other, "\"team_id\"") {
					continue
				}
				var parsed struct {
					TeamID int `json:"team_id"`
				}
				if jsonErr := json.Unmarshal([]byte(r.Other), &parsed); jsonErr == nil && parsed.TeamID > 0 {
					if uErr := logDB.Model(&Log{}).Where("id = ? AND team_id = 0", r.Id).Update("team_id", parsed.TeamID).Error; uErr != nil {
						return uErr
					}
				}
			}
			if len(rows) < batchSize {
				break
			}
		}
	}
	return mainDB.Save(&Option{
		Key:   beefTVLogsTeamIDBackfillOptionKey,
		Value: "true",
	}).Error
}

// ListAffiliateRewardLogs 返回某用户名下的返佣 / 邀请奖励日志（分页，按 id 倒序）。
//
// 数据来源是系统日志（LogTypeSystem），命中条件为 content 包含 "返佣" 或 "邀请用户"，
// 对应 RewardInviterForTopup / inviteUser 等写入的内容。LIKE 查询在单用户作用域下
// 基数很小，不会成为热点。
func ListAffiliateRewardLogs(userId, offset, limit int) (logs []Log, total int64, err error) {
	if userId <= 0 {
		return nil, 0, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	tx := LOG_DB.Model(&Log{}).
		Where("user_id = ? AND type = ?", userId, LogTypeSystem).
		Where("content LIKE ? OR content LIKE ?", "%返佣%", "%邀请用户%").
		Where("market = ? OR market = ? OR market IS NULL", WalletMarketDomestic, "")
	if err = tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err = tx.Order("id desc").Limit(limit).Offset(offset).Find(&logs).Error
	return logs, total, err
}

type Stat struct {
	Quota int `json:"quota"`
	// UsdQuota is the part of Quota spent by global-market accounts, whose
	// quota is USD-denominated rather than the site display currency.
	EnterpriseQuota int  `json:"enterprise_quota"`
	UsdQuota        int  `json:"usd_quota"`
	Rpm             int  `json:"rpm"`
	Tpm             int  `json:"tpm"`
	TpmPartial      bool `json:"tpm_partial"`
}

const (
	usageInputUnknownJSONMarker           = `"usage_input_unknown":true`
	usageQualityJSONMarker                = `"usage_quality"`
	usageQualityInputUnknownJSONMarker    = `"input":"unknown"`
	cursorAgentV1EstimateReasonJSONMarker = `"usage_estimate_reason":"cursor_agent_v1_no_authoritative_input_receipt"`
)

func SumUsedQuota(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, channel int, group string, markets ...string) (stat Stat, err error) {
	market := ""
	if len(markets) > 0 {
		market = markets[0]
	}
	return sumUsedQuota(0, logType, startTimestamp, endTimestamp, modelName, username, tokenName, 0, channel, group, "", market)
}

func SumUserUsedQuota(userID int, logType int, startTimestamp int64, endTimestamp int64, modelName string, tokenName string, tokenID int, channel int, group string, requestID string, market string) (stat Stat, err error) {
	if userID <= 0 {
		return Stat{}, nil
	}
	return sumUsedQuota(userID, logType, startTimestamp, endTimestamp, modelName, "", tokenName, tokenID, channel, group, requestID, market)
}

func sumUsedQuota(userID int, logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, tokenID int, channel int, group string, requestID string, market string) (stat Stat, err error) {
	tx := LOG_DB.Table("logs").Select("sum(case when type = 6 then -quota else quota end) quota, sum(case when market = ? then case when type = 6 then -quota else quota end else 0 end) usd_quota, sum(case when market = ? then case when type = 6 then -quota else quota end else 0 end) enterprise_quota", BusinessMarketGlobal, WalletMarketEnterprise)

	// 为rpm和tpm创建单独的查询
	rpmTpmQuery := LOG_DB.Table("logs").Select("count(*) rpm, sum(prompt_tokens) + sum(completion_tokens) tpm")
	if market != "" {
		tx = tx.Where("market = ?", market)
		rpmTpmQuery = rpmTpmQuery.Where("market = ?", market)
	}
	if userID > 0 {
		tx = tx.Where("user_id = ?", userID)
		rpmTpmQuery = rpmTpmQuery.Where("user_id = ?", userID)
	}
	if username != "" {
		tx = tx.Where("username = ?", username)
		rpmTpmQuery = rpmTpmQuery.Where("username = ?", username)
	}
	if tokenName != "" {
		tx = tx.Where("token_name = ?", tokenName)
		rpmTpmQuery = rpmTpmQuery.Where("token_name = ?", tokenName)
	}
	if tokenID > 0 {
		tx = tx.Where("token_id = ?", tokenID)
		rpmTpmQuery = rpmTpmQuery.Where("token_id = ?", tokenID)
	}
	if requestID != "" {
		tx = queryRequestId(tx, requestID)
		rpmTpmQuery = queryRequestId(rpmTpmQuery, requestID)
	}
	if startTimestamp != 0 {
		tx = tx.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("created_at <= ?", endTimestamp)
	}
	if modelName != "" {
		modelNamePattern, err := sanitizeLikePattern(modelName)
		if err != nil {
			return stat, err
		}
		tx = tx.Where("model_name LIKE ? ESCAPE '!'", modelNamePattern)
		rpmTpmQuery = rpmTpmQuery.Where("model_name LIKE ? ESCAPE '!'", modelNamePattern)
	}
	if channel != 0 {
		tx = tx.Where("channel_id = ?", channel)
		rpmTpmQuery = rpmTpmQuery.Where("channel_id = ?", channel)
	}
	if group != "" {
		tx = tx.Where(quotedLogGroupCol()+" = ?", group)
		rpmTpmQuery = rpmTpmQuery.Where(quotedLogGroupCol()+" = ?", group)
	}

	tx = tx.Where("type IN ?", []int{LogTypeConsume, LogTypeRefund})
	rpmTpmQuery = rpmTpmQuery.Where("type = ?", LogTypeConsume)
	tx = excludeDeferredCursorHarnessUsage(tx, false)
	rpmTpmQuery = excludeDeferredCursorHarnessUsage(rpmTpmQuery, false)

	// 只统计最近60秒的rpm和tpm
	rpmTpmQuery = rpmTpmQuery.Where("created_at >= ?", time.Now().Add(-60*time.Second).Unix())
	unknownInputQuery := rpmTpmQuery.Session(&gorm.Session{})

	// 执行查询
	if err := tx.Scan(&stat).Error; err != nil {
		common.SysError("failed to query log stat: " + err.Error())
		return stat, errors.New("查询统计数据失败")
	}
	if err := rpmTpmQuery.Scan(&stat).Error; err != nil {
		common.SysError("failed to query rpm/tpm stat: " + err.Error())
		return stat, errors.New("查询统计数据失败")
	}

	partialCount, partialErr := countUnknownInputUsage(unknownInputQuery)
	if partialErr != nil {
		common.SysError("failed to query unknown-input tpm marker: " + partialErr.Error())
		return stat, errors.New("查询统计数据失败")
	}
	stat.TpmPartial = partialCount > 0

	return stat, nil
}

func likeJSONMarker(marker string) string {
	return "%" + escapeLikeLiteral(marker) + "%"
}

func countUnknownInputUsage(base *gorm.DB) (int64, error) {
	if base == nil {
		return 0, nil
	}
	query := base.Session(&gorm.Session{})
	query.Statement.Selects = nil
	query = query.Where(
		"(logs.other LIKE ? ESCAPE '!' OR (logs.other LIKE ? ESCAPE '!' AND logs.other LIKE ? ESCAPE '!') OR logs.other LIKE ? ESCAPE '!')",
		likeJSONMarker(usageInputUnknownJSONMarker),
		likeJSONMarker(usageQualityJSONMarker),
		likeJSONMarker(usageQualityInputUnknownJSONMarker),
		likeJSONMarker(cursorAgentV1EstimateReasonJSONMarker),
	)
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func SumUsedToken(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string) (token int) {
	tx := LOG_DB.Table("logs").Select("ifnull(sum(prompt_tokens),0) + ifnull(sum(completion_tokens),0)")
	if username != "" {
		tx = tx.Where("username = ?", username)
	}
	if tokenName != "" {
		tx = tx.Where("token_name = ?", tokenName)
	}
	if startTimestamp != 0 {
		tx = tx.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("created_at <= ?", endTimestamp)
	}
	if modelName != "" {
		tx = tx.Where("model_name = ?", modelName)
	}
	tx.Where("type = ?", LogTypeConsume).Scan(&token)
	return token
}

func DeleteOldLog(ctx context.Context, targetTimestamp int64, limit int) (int64, error) {
	var total int64 = 0

	for {
		if nil != ctx.Err() {
			return total, ctx.Err()
		}

		result := LOG_DB.Where("created_at < ?", targetTimestamp).Limit(limit).Delete(&Log{})
		if nil != result.Error {
			return total, result.Error
		}

		total += result.RowsAffected

		if result.RowsAffected < int64(limit) {
			break
		}
	}

	return total, nil
}
