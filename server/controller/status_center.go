package controller

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

const (
	statusCenterLookbackSeconds      int64 = 15 * 60
	statusCenterHistoryBarHours            = 1
	statusCenterHistoryTotalHours          = 96
	statusCenterHistoryBucketSeconds       = statusCenterHistoryBarHours * 60 * 60
	statusCenterHistoryBarCount            = statusCenterHistoryTotalHours / statusCenterHistoryBarHours
)

type statusCenterSummary struct {
	OverallStatus      string `json:"overall_status"`
	OverallLabel       string `json:"overall_label"`
	OperationalCount   int    `json:"operational_count"`
	DegradedCount      int    `json:"degraded_count"`
	OutageCount        int    `json:"outage_count"`
	UnknownCount       int    `json:"unknown_count"`
	TotalServices      int    `json:"total_services"`
	LastUpdatedAt      int64  `json:"last_updated_at"`
	IncidentCount24h   int    `json:"incident_count_24h"`
	AnnouncementCount  int    `json:"announcement_count"`
	HasPartialFailures bool   `json:"has_partial_failures"`
}

// statusCenterServiceItem is the INTERNAL projection: it carries the channel
// inventory (how many channels are enabled, auto-disabled, stale, ...) and the
// raw log lines behind recent failures. It is only ever served on an
// authenticated administrator path — see GetStatusCenterInternal.
type statusCenterServiceItem struct {
	Key                    string   `json:"key"`
	Name                   string   `json:"name"`
	Category               string   `json:"category"`
	Status                 string   `json:"status"`
	StatusLabel            string   `json:"status_label"`
	StatusSource           string   `json:"status_source"`
	EnabledChannels        int      `json:"enabled_channels"`
	TotalChannels          int      `json:"total_channels"`
	AutoDisabled           int      `json:"auto_disabled"`
	ManualDisabled         int      `json:"manual_disabled"`
	HealthyChannels        int      `json:"healthy_channels"`
	FailedChannels         int      `json:"failed_channels"`
	StaleChannels          int      `json:"stale_channels"`
	ManualDisabledChannels int      `json:"manual_disabled_channels"`
	RecentSuccess          int      `json:"recent_success"`
	RecentErrors           int      `json:"recent_errors"`
	RecentTotal            int      `json:"recent_total"`
	SuccessRate            float64  `json:"success_rate"`
	Models                 []string `json:"models,omitempty"`
	RecentErrorSamples     []string `json:"recent_error_samples,omitempty"`
	LastCheckedAt          int64    `json:"last_checked_at"`
	HistoryBars            []string `json:"history_bars,omitempty"`
	HistoryGeneratedAt     int64    `json:"history_generated_at,omitempty"`
	HistoryBarHours        int      `json:"history_bar_hours,omitempty"`
	HistoryTotalHours      int      `json:"history_total_hours,omitempty"`
}

// statusCenterPublicServiceItem is the PUBLIC projection served by
// /api/status-center.
//
// It deliberately omits the internal channel inventory (enabled/total/
// auto-disabled/manual-disabled/healthy/failed/stale counts) and the raw
// recent_error_samples log lines: those describe our fleet and can carry
// upstream host names, channel ids and provider error bodies. The operator view
// lives on the authenticated route instead, so nothing is lost for admins.
//
// The aggregate service health (status, history bars, success rate, model list,
// recent traffic totals) stays public because that is what the status page and
// the public uptime panel exist to show.
type statusCenterPublicServiceItem struct {
	Key                string   `json:"key"`
	Name               string   `json:"name"`
	Category           string   `json:"category"`
	Status             string   `json:"status"`
	StatusLabel        string   `json:"status_label"`
	StatusSource       string   `json:"status_source"`
	RecentSuccess      int      `json:"recent_success"`
	RecentErrors       int      `json:"recent_errors"`
	RecentTotal        int      `json:"recent_total"`
	SuccessRate        float64  `json:"success_rate"`
	Models             []string `json:"models,omitempty"`
	LastCheckedAt      int64    `json:"last_checked_at"`
	HistoryBars        []string `json:"history_bars,omitempty"`
	HistoryGeneratedAt int64    `json:"history_generated_at,omitempty"`
	HistoryBarHours    int      `json:"history_bar_hours,omitempty"`
	HistoryTotalHours  int      `json:"history_total_hours,omitempty"`
}

func (item statusCenterServiceItem) toPublic() statusCenterPublicServiceItem {
	return statusCenterPublicServiceItem{
		Key:                item.Key,
		Name:               item.Name,
		Category:           item.Category,
		Status:             item.Status,
		StatusLabel:        item.StatusLabel,
		StatusSource:       item.StatusSource,
		RecentSuccess:      item.RecentSuccess,
		RecentErrors:       item.RecentErrors,
		RecentTotal:        item.RecentTotal,
		SuccessRate:        item.SuccessRate,
		Models:             item.Models,
		LastCheckedAt:      item.LastCheckedAt,
		HistoryBars:        item.HistoryBars,
		HistoryGeneratedAt: item.HistoryGeneratedAt,
		HistoryBarHours:    item.HistoryBarHours,
		HistoryTotalHours:  item.HistoryTotalHours,
	}
}

func toPublicStatusCenterServices(items []statusCenterServiceItem) []statusCenterPublicServiceItem {
	public := make([]statusCenterPublicServiceItem, 0, len(items))
	for _, item := range items {
		public = append(public, item.toPublic())
	}
	return public
}

type statusCenterResponse struct {
	Summary       statusCenterSummary       `json:"summary"`
	Services      []statusCenterServiceItem `json:"services"`
	Uptime        []UptimeGroupResult       `json:"uptime"`
	Announcements []map[string]interface{}  `json:"announcements"`
	FAQ           []map[string]interface{}  `json:"faq"`
	APIInfo       []map[string]interface{}  `json:"api_info"`
}

type statusCenterPublicResponse struct {
	Summary       statusCenterSummary             `json:"summary"`
	Services      []statusCenterPublicServiceItem `json:"services"`
	Uptime        []UptimeGroupResult             `json:"uptime"`
	Announcements []map[string]interface{}        `json:"announcements"`
	FAQ           []map[string]interface{}        `json:"faq"`
	APIInfo       []map[string]interface{}        `json:"api_info"`
}

type statusCenterAggregation struct {
	Key             string
	Name            string
	Category        string
	EnabledChannels int
	TotalChannels   int
	AutoDisabled    int
	ManualDisabled  int
	HealthyChannels int
	FailedChannels  int
	StaleChannels   int
	RecentSuccess   int
	RecentErrors    int
	LastCheckedAt   int64
	ModelSet        map[string]struct{}
	ErrorSamples    []string
	HistoryBuckets  []statusCenterHistoryBucket
}

type statusCenterHistoryBucket struct {
	Success int
	Errors  int
}

type statusCenterHistoryLog struct {
	CreatedAt int64  `gorm:"column:created_at"`
	Type      int    `gorm:"column:type"`
	ChannelId int    `gorm:"column:channel_id"`
	ModelName string `gorm:"column:model_name"`
}

// GetStatusCenter serves the PUBLIC status payload.
//
// It is reachable without authentication, so it returns only the public
// projection of each service: aggregate health plus history. The internal
// channel inventory and raw failure log lines are not part of this response —
// they are served by GetStatusCenterInternal on an administrator-only route.
//
// Announcement, FAQ, API-info and uptime switches keep their existing meaning:
// a disabled section stays empty rather than being reinterpreted.
func GetStatusCenter(c *gin.Context) {
	cs := console_setting.GetConsoleSetting()

	uptimeData := []UptimeGroupResult{}
	if cs.UptimeKumaEnabled {
		uptimeData = getStatusCenterUptimeData()
	}

	serviceItems := buildStatusCenterServices()
	summary := buildStatusCenterSummary(serviceItems, uptimeData, cs)

	apiInfo := []map[string]interface{}{}
	if cs.ApiInfoEnabled {
		apiInfo = console_setting.GetApiInfo()
	}

	announcements := []map[string]interface{}{}
	if cs.AnnouncementsEnabled {
		announcements = console_setting.GetAnnouncements()
	}

	faq := []map[string]interface{}{}
	if cs.FAQEnabled {
		faq = console_setting.GetFAQ()
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": statusCenterPublicResponse{
			Summary:       summary,
			Services:      toPublicStatusCenterServices(serviceItems),
			Uptime:        uptimeData,
			Announcements: announcements,
			FAQ:           faq,
			APIInfo:       apiInfo,
		},
	})
}

// GetStatusCenterInternal serves the operator projection of the same payload,
// including the per-service channel inventory and recent error samples. It is
// registered behind AdminAuth, which is the only way to obtain those fields.
func GetStatusCenterInternal(c *gin.Context) {
	cs := console_setting.GetConsoleSetting()

	uptimeData := []UptimeGroupResult{}
	if cs.UptimeKumaEnabled {
		uptimeData = getStatusCenterUptimeData()
	}

	serviceItems := buildStatusCenterServices()
	summary := buildStatusCenterSummary(serviceItems, uptimeData, cs)

	apiInfo := []map[string]interface{}{}
	if cs.ApiInfoEnabled {
		apiInfo = console_setting.GetApiInfo()
	}

	announcements := []map[string]interface{}{}
	if cs.AnnouncementsEnabled {
		announcements = console_setting.GetAnnouncements()
	}

	faq := []map[string]interface{}{}
	if cs.FAQEnabled {
		faq = console_setting.GetFAQ()
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": statusCenterResponse{
			Summary:       summary,
			Services:      serviceItems,
			Uptime:        uptimeData,
			Announcements: announcements,
			FAQ:           faq,
			APIInfo:       apiInfo,
		},
	})
}

func getStatusCenterUptimeData() []UptimeGroupResult {
	groups := console_setting.GetUptimeKumaGroups()
	if len(groups) == 0 {
		return []UptimeGroupResult{}
	}

	client := newSafeHTTPClient()
	timeoutCtx, timeoutCancel := context.WithTimeout(context.Background(), requestTimeout)
	defer timeoutCancel()

	results := make([]UptimeGroupResult, len(groups))
	for i, group := range groups {
		results[i] = fetchGroupData(timeoutCtx, client, group)
	}
	return results
}

func buildStatusCenterServices() []statusCenterServiceItem {
	channels, err := model.GetAllChannels(0, 0, true, false)
	if err != nil {
		common.SysError("status center: failed to load channels: " + err.Error())
		return []statusCenterServiceItem{}
	}

	now := time.Now().Unix()
	freshnessWindowSeconds := statusCenterFreshnessWindowSeconds()
	recentLogStart := now - statusCenterLookbackSeconds
	historyLogStart := now - int64(statusCenterHistoryBarCount*statusCenterHistoryBucketSeconds)
	recentLogs, _, err := model.GetAllLogs(
		model.LogTypeUnknown,
		recentLogStart,
		now,
		"",
		"",
		"",
		0,
		2000,
		0,
		"",
		"",
		false,
	)
	if err != nil {
		common.SysError("status center: failed to load recent logs: " + err.Error())
		recentLogs = []*model.Log{}
	}

	historyLogs := make([]statusCenterHistoryLog, 0)
	err = model.LOG_DB.Model(&model.Log{}).
		Select("created_at", "type", "channel_id", "model_name").
		Where("created_at >= ? AND created_at <= ?", historyLogStart, now).
		Where("type IN ?", []int{model.LogTypeConsume, model.LogTypeError}).
		Find(&historyLogs).Error
	if err != nil {
		common.SysError("status center: failed to load history logs: " + err.Error())
		historyLogs = []statusCenterHistoryLog{}
	}

	aggregations := make(map[string]*statusCenterAggregation)
	for _, channel := range channels {
		key, name, category := classifyChannelService(channel)
		if key == "" {
			continue
		}
		agg := getOrCreateStatusCenterAggregation(aggregations, key, name, category)

		agg.TotalChannels++
		switch channel.Status {
		case common.ChannelStatusEnabled:
			agg.EnabledChannels++
			if isFreshChannelProbe(channel.TestTime, now, freshnessWindowSeconds) &&
				isHealthyChannelProbe(channel) {
				agg.HealthyChannels++
			} else if isFreshChannelProbe(channel.TestTime, now, freshnessWindowSeconds) {
				agg.FailedChannels++
			} else {
				agg.StaleChannels++
			}
		case common.ChannelStatusAutoDisabled:
			agg.AutoDisabled++
			agg.FailedChannels++
		case common.ChannelStatusManuallyDisabled:
			agg.ManualDisabled++
		}

		agg.LastCheckedAt = maxInt64(agg.LastCheckedAt, channel.TestTime)
		for _, modelName := range channel.GetModels() {
			modelName = strings.TrimSpace(modelName)
			if modelName == "" {
				continue
			}
			agg.ModelSet[modelName] = struct{}{}
		}
	}

	channelToService := make(map[int]string, len(channels))
	for _, channel := range channels {
		key, _, _ := classifyChannelService(channel)
		channelToService[channel.Id] = key
	}

	for _, logItem := range recentLogs {
		key := channelToService[logItem.ChannelId]
		if key == "" {
			key = classifyModelService(logItem.ModelName)
		}
		if key == "" {
			continue
		}
		agg := getOrCreateStatusCenterAggregation(
			aggregations,
			key,
			serviceNameFromKey(key),
			classifyCategoryFromKey(key),
		)

		agg.LastCheckedAt = maxInt64(agg.LastCheckedAt, logItem.CreatedAt)
		if logItem.ModelName != "" {
			agg.ModelSet[logItem.ModelName] = struct{}{}
		}
		switch logItem.Type {
		case model.LogTypeConsume:
			agg.RecentSuccess++
		case model.LogTypeError:
			agg.RecentErrors++
			if len(agg.ErrorSamples) < 3 && strings.TrimSpace(logItem.Content) != "" {
				agg.ErrorSamples = append(agg.ErrorSamples, strings.TrimSpace(logItem.Content))
			}
		}
	}

	for _, logItem := range historyLogs {
		key := channelToService[logItem.ChannelId]
		if key == "" {
			key = classifyModelService(logItem.ModelName)
		}
		if key == "" {
			continue
		}
		agg := getOrCreateStatusCenterAggregation(
			aggregations,
			key,
			serviceNameFromKey(key),
			classifyCategoryFromKey(key),
		)
		agg.LastCheckedAt = maxInt64(agg.LastCheckedAt, logItem.CreatedAt)

		bucketIndex := int((logItem.CreatedAt - historyLogStart) / int64(statusCenterHistoryBucketSeconds))
		if bucketIndex < 0 || bucketIndex >= len(agg.HistoryBuckets) {
			continue
		}
		switch logItem.Type {
		case model.LogTypeConsume:
			agg.HistoryBuckets[bucketIndex].Success++
		case model.LogTypeError:
			agg.HistoryBuckets[bucketIndex].Errors++
		}
	}

	items := make([]statusCenterServiceItem, 0, len(aggregations))
	for _, agg := range aggregations {
		models := make([]string, 0, len(agg.ModelSet))
		for modelName := range agg.ModelSet {
			models = append(models, modelName)
		}
		sort.Strings(models)
		displayModels := models
		if len(displayModels) > 6 {
			displayModels = displayModels[:6]
		}

		recentTotal := agg.RecentSuccess + agg.RecentErrors
		successRate := 0.0
		if recentTotal > 0 {
			successRate = float64(agg.RecentSuccess) / float64(recentTotal)
		}

		status := deriveServiceStatus(
			agg.TotalChannels,
			agg.EnabledChannels,
			agg.HealthyChannels,
			agg.FailedChannels,
			agg.StaleChannels,
			agg.AutoDisabled,
		)
		items = append(items, statusCenterServiceItem{
			Key:                    agg.Key,
			Name:                   agg.Name,
			Category:               agg.Category,
			Status:                 status,
			StatusLabel:            statusCenterLabel(status),
			StatusSource:           "active_probe",
			EnabledChannels:        agg.EnabledChannels,
			TotalChannels:          agg.TotalChannels,
			AutoDisabled:           agg.AutoDisabled,
			ManualDisabled:         agg.ManualDisabled,
			HealthyChannels:        agg.HealthyChannels,
			FailedChannels:         agg.FailedChannels,
			StaleChannels:          agg.StaleChannels,
			ManualDisabledChannels: agg.ManualDisabled,
			RecentSuccess:          agg.RecentSuccess,
			RecentErrors:           agg.RecentErrors,
			RecentTotal:            recentTotal,
			SuccessRate:            successRate,
			Models:                 displayModels,
			RecentErrorSamples:     agg.ErrorSamples,
			LastCheckedAt:          agg.LastCheckedAt,
			HistoryBars:            buildStatusCenterHistoryBars(agg.HistoryBuckets),
			HistoryGeneratedAt:     now,
			HistoryBarHours:        statusCenterHistoryBarHours,
			HistoryTotalHours:      statusCenterHistoryTotalHours,
		})
	}

	sort.SliceStable(items, func(i, j int) bool {
		if serviceStatusWeight(items[i].Status) != serviceStatusWeight(items[j].Status) {
			return serviceStatusWeight(items[i].Status) > serviceStatusWeight(items[j].Status)
		}
		if items[i].FailedChannels != items[j].FailedChannels {
			return items[i].FailedChannels > items[j].FailedChannels
		}
		if items[i].StaleChannels != items[j].StaleChannels {
			return items[i].StaleChannels > items[j].StaleChannels
		}
		return items[i].Name < items[j].Name
	})

	return items
}

func getOrCreateStatusCenterAggregation(
	aggregations map[string]*statusCenterAggregation,
	key string,
	name string,
	category string,
) *statusCenterAggregation {
	if agg := aggregations[key]; agg != nil {
		if agg.Name == "" {
			agg.Name = name
		}
		if agg.Category == "" {
			agg.Category = category
		}
		if agg.HistoryBuckets == nil {
			agg.HistoryBuckets = make([]statusCenterHistoryBucket, statusCenterHistoryBarCount)
		}
		return agg
	}

	agg := &statusCenterAggregation{
		Key:            key,
		Name:           name,
		Category:       category,
		ModelSet:       map[string]struct{}{},
		ErrorSamples:   make([]string, 0, 3),
		HistoryBuckets: make([]statusCenterHistoryBucket, statusCenterHistoryBarCount),
	}
	aggregations[key] = agg
	return agg
}

func buildStatusCenterHistoryBars(historyBuckets []statusCenterHistoryBucket) []string {
	if len(historyBuckets) == 0 {
		return []string{}
	}

	bars := make([]string, len(historyBuckets))
	for i, bucket := range historyBuckets {
		bars[i] = deriveHistoryBucketStatus(bucket.Success, bucket.Errors)
	}
	return bars
}

func deriveHistoryBucketStatus(success int, errors int) string {
	total := success + errors
	if total == 0 {
		return "unknown"
	}

	successRate := float64(success) / float64(total)
	switch {
	case successRate >= 0.98:
		return "operational"
	case successRate >= 0.80:
		return "degraded"
	default:
		return "outage"
	}
}

func buildStatusCenterSummary(services []statusCenterServiceItem, uptime []UptimeGroupResult, cs *console_setting.ConsoleSetting) statusCenterSummary {
	now := time.Now().Unix()
	summary := statusCenterSummary{
		OverallStatus:     "unknown",
		OverallLabel:      statusCenterLabel("unknown"),
		LastUpdatedAt:     now,
		AnnouncementCount: 0,
	}

	if cs != nil && cs.AnnouncementsEnabled {
		announcements := console_setting.GetAnnouncements()
		summary.AnnouncementCount = len(announcements)
		last24h := now - 24*60*60
		for _, item := range announcements {
			publishDate, _ := item["publishDate"].(string)
			if publishDate == "" {
				continue
			}
			parsed, err := time.Parse(time.RFC3339, publishDate)
			if err != nil {
				continue
			}
			if parsed.Unix() >= last24h {
				summary.IncidentCount24h++
			}
		}
	}

	for _, service := range services {
		summary.TotalServices++
		switch service.Status {
		case "operational":
			summary.OperationalCount++
		case "degraded":
			summary.DegradedCount++
			summary.HasPartialFailures = true
		case "outage":
			summary.OutageCount++
			summary.HasPartialFailures = true
		default:
			summary.UnknownCount++
		}
		summary.LastUpdatedAt = maxInt64(summary.LastUpdatedAt, service.LastCheckedAt)
	}

	for _, group := range uptime {
		for _, monitor := range group.Monitors {
			if monitor.Status == nil {
				continue
			}
			switch *monitor.Status {
			case 0:
				summary.OutageCount++
				summary.TotalServices++
			case 2, 3:
				summary.DegradedCount++
				summary.TotalServices++
			case 1:
				summary.OperationalCount++
				summary.TotalServices++
			}
		}
	}

	switch {
	case summary.OutageCount > 0:
		summary.OverallStatus = "outage"
	case summary.DegradedCount > 0:
		summary.OverallStatus = "degraded"
	case summary.OperationalCount > 0:
		summary.OverallStatus = "operational"
	default:
		summary.OverallStatus = "unknown"
	}
	summary.OverallLabel = statusCenterLabel(summary.OverallStatus)
	return summary
}

func classifyChannelService(channel *model.Channel) (string, string, string) {
	if channel == nil {
		return "", "", ""
	}

	switch channel.Type {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeOpenAIMax, constant.ChannelTypeAzure,
		constant.ChannelTypeSora, constant.ChannelTypeCodex, constant.ChannelTypeChatGPTWeb,
		constant.ChannelTypeGptImage:
		return "openai", "GPT", "llm"
	case constant.ChannelTypeAnthropic, constant.ChannelTypeClaudeWeb:
		return "claude", "Claude", "llm"
	case constant.ChannelTypeXai, constant.ChannelTypeGrokBuild:
		return "xai", "Grok", "llm"
	case constant.ChannelTypeDeepSeek:
		return "deepseek", "DeepSeek", "llm"
	case constant.ChannelTypeZhipu, constant.ChannelTypeZhipu_v4:
		return "zhipu", "GLM", "llm"
	default:
		return "", "", ""
	}
}

func classifyModelService(modelName string) string {
	name := strings.ToLower(strings.TrimSpace(modelName))
	switch {
	case strings.Contains(name, "claude"):
		return "claude"
	case strings.Contains(name, "grok"):
		return "xai"
	case strings.Contains(name, "deepseek"):
		return "deepseek"
	case strings.Contains(name, "glm"), strings.Contains(name, "chatglm"):
		return "zhipu"
	case strings.Contains(name, "gpt"), strings.Contains(name, "o1"), strings.Contains(name, "o3"), strings.Contains(name, "o4"), strings.Contains(name, "codex"), strings.Contains(name, "dall-e"), strings.Contains(name, "chatgpt"):
		return "openai"
	default:
		return ""
	}
}

func serviceNameFromKey(key string) string {
	switch key {
	case "claude":
		return "Claude"
	case "deepseek":
		return "DeepSeek"
	case "gemini":
		return "Gemini"
	case "openai":
		return "GPT"
	case "xai":
		return "Grok"
	case "zhipu":
		return "GLM"
	default:
		return titleizeStatusKey(key)
	}
}

func classifyCategoryFromKey(key string) string {
	switch key {
	case "openai", "claude", "gemini", "xai", "deepseek", "zhipu":
		return "llm"
	default:
		return "other"
	}
}

func statusCenterFreshnessWindowSeconds() int64 {
	monitorSetting := operation_setting.GetMonitorSetting()
	intervalSeconds := int64(monitorSetting.AutoTestChannelMinutes * 60)
	if intervalSeconds <= 0 {
		intervalSeconds = 10 * 60
	}

	freshnessWindow := intervalSeconds * 3
	if freshnessWindow < 30*60 {
		freshnessWindow = 30 * 60
	}

	return freshnessWindow
}

func isFreshChannelProbe(testTime int64, now int64, freshnessWindowSeconds int64) bool {
	if testTime <= 0 {
		return false
	}
	return now-testTime <= freshnessWindowSeconds
}

func isHealthyChannelProbe(channel *model.Channel) bool {
	if channel == nil {
		return false
	}

	otherInfo := channel.GetOtherInfo()
	lastTestSuccess, ok := otherInfo["last_test_success"]
	if !ok {
		return true
	}

	success, ok := lastTestSuccess.(bool)
	if !ok {
		return true
	}

	return success
}

func deriveServiceStatus(
	totalChannels int,
	enabledChannels int,
	healthyChannels int,
	failedChannels int,
	staleChannels int,
	autoDisabledChannels int,
) string {
	if totalChannels == 0 {
		return "unknown"
	}

	// FailedChannels includes auto-disabled channels, but those channels are no
	// longer part of the currently enabled serving pool. Do not let an old
	// auto-disabled channel turn a service red when the enabled channels merely
	// have stale/disabled probes. A red outage requires every enabled channel to
	// have a fresh failed probe, or no enabled channel at all.
	freshFailedEnabledChannels := failedChannels - autoDisabledChannels
	if freshFailedEnabledChannels < 0 {
		freshFailedEnabledChannels = 0
	}

	if healthyChannels == enabledChannels && enabledChannels > 0 && freshFailedEnabledChannels == 0 && staleChannels == 0 {
		return "operational"
	}

	if healthyChannels > 0 {
		return "degraded"
	}

	if enabledChannels > 0 {
		if freshFailedEnabledChannels >= enabledChannels && staleChannels == 0 {
			return "outage"
		}
		return "unknown"
	}

	return "outage"
}

func statusCenterLabel(status string) string {
	switch status {
	case "operational":
		return "正常"
	case "degraded":
		return "部分降级"
	case "outage":
		return "服务异常"
	case "unknown":
		return "暂无数据"
	default:
		return "未知"
	}
}

func serviceStatusWeight(status string) int {
	switch status {
	case "outage":
		return 3
	case "degraded":
		return 2
	case "operational":
		return 0
	default:
		return -1
	}
}

func maxInt64(a int64, b int64) int64 {
	if b > a {
		return b
	}
	return a
}

func titleizeStatusKey(key string) string {
	parts := strings.Split(strings.ReplaceAll(key, "_", " "), " ")
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	return strings.Join(parts, " ")
}
