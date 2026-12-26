package model

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Ability struct {
	Group     string  `json:"group" gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	Model     string  `json:"model" gorm:"type:varchar(255);primaryKey;autoIncrement:false"`
	ChannelId int     `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Enabled   bool    `json:"enabled"`
	Priority  *int64  `json:"priority" gorm:"bigint;default:0;index"`
	Weight    uint    `json:"weight" gorm:"default:0;index"`
	Tag       *string `json:"tag" gorm:"index"`
}

type AbilityWithChannel struct {
	Ability
	ChannelType    int    `json:"channel_type"`
	ChannelBaseURL string `json:"channel_base_url"`
}

// IsBeefTVCatalogChannel reports whether a channel belongs to the approved
// upstream supplier families exposed on BeefTV (Tencent, official Volcengine/BytePlus,
// official Alibaba Cloud Model Studio, fal, Higgsfield, official Sand AI).
func IsBeefTVCatalogChannel(channelType int, baseURL string) bool {
	return IsBeefTVCatalogChannelWithSetting(channelType, baseURL, "")
}

// IsBeefTVCatalogChannelWithSetting extends IsBeefTVCatalogChannel by allowing
// operator-approved first-party/self-hosted OpenAI-compatible channels to opt
// into the BeefTV catalog via ChannelSettings.BeefTVCatalogEnabled.
func IsBeefTVCatalogChannelWithSetting(channelType int, baseURL, settingRaw string) bool {
	switch channelType {
	case constant.ChannelTypeTencent, constant.ChannelTypeFal, constant.ChannelTypeHiggsfield, constant.ChannelTypeSandAI, constant.ChannelTypeKlingV4:
		return true
	case constant.ChannelTypeVolcEngine, constant.ChannelTypeDoubaoVideo:
		return isOfficialVolcengineOrBytePlusBaseURL(baseURL)
	case constant.ChannelTypeAli:
		return isOfficialAliyunModelStudioBaseURL(baseURL) || isBeefTVCatalogOptInSetting(settingRaw)
	case constant.ChannelTypeOpenAI:
		return isBeefTVCatalogOptInSetting(settingRaw)
	default:
		return false
	}
}

func isBeefTVCatalogOptInSetting(settingRaw string) bool {
	raw := strings.TrimSpace(settingRaw)
	if raw == "" {
		return false
	}
	var settings dto.ChannelSettings
	if err := common.UnmarshalJsonStr(raw, &settings); err != nil {
		return false
	}
	return settings.BeefTVCatalogEnabled
}

// GetOpenAIChannelSettings returns the raw channels.setting JSON for each
// distinct OpenAI channel ID so callers can evaluate IsBeefTVCatalogChannelWithSetting
// as a single policy source without attaching raw settings JSON to AbilityWithChannel.
func GetOpenAIChannelSettings(channelIDs []int) (map[int]string, error) {
	return getCatalogChannelSettingsByTypes(channelIDs, constant.ChannelTypeOpenAI)
}

// GetCatalogOptInChannelSettings returns raw channels.setting JSON for channel types
// that support operator opt-in via ChannelSettings.BeefTVCatalogEnabled (OpenAI-compatible
// self-hosted channels and custom Alibaba Cloud gateway endpoints).
func GetCatalogOptInChannelSettings(channelIDs []int) (map[int]string, error) {
	return getCatalogChannelSettingsByTypes(channelIDs, constant.ChannelTypeOpenAI, constant.ChannelTypeAli)
}

func getCatalogChannelSettingsByTypes(channelIDs []int, channelTypes ...int) (map[int]string, error) {
	settingsByID := make(map[int]string)
	if len(channelIDs) == 0 || len(channelTypes) == 0 || DB == nil {
		return settingsByID, nil
	}
	var rows []struct {
		Id      int    `gorm:"column:id"`
		Setting string `gorm:"column:setting"`
	}
	err := DB.Table("channels").
		Select("id, COALESCE(setting, '') as setting").
		Where("id IN ? AND type IN ?", channelIDs, channelTypes).
		Scan(&rows).Error
	if err != nil {
		return settingsByID, err
	}
	for _, row := range rows {
		settingsByID[row.Id] = row.Setting
	}
	return settingsByID, nil
}

func IsOfficialVolcengineOrBytePlusBaseURL(baseURL string) bool {
	return isOfficialVolcengineOrBytePlusBaseURL(baseURL)
}

func isOfficialVolcengineOrBytePlusBaseURL(baseURL string) bool {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return true
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" {
		return false
	}
	for _, domain := range []string{"bytepluses.com", "byteplusapi.com", "volces.com", "volcengineapi.com"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

// IsOfficialAliyunModelStudioBaseURL reports whether baseURL is empty or points to
// an official Aliyun DashScope / Model Studio host (rejecting userinfo tricks).
func IsOfficialAliyunModelStudioBaseURL(baseURL string) bool {
	return isOfficialAliyunModelStudioBaseURL(baseURL)
}

func isOfficialAliyunModelStudioBaseURL(baseURL string) bool {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return true
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" {
		return false
	}
	switch host {
	case "dashscope.aliyuncs.com", "dashscope-intl.aliyuncs.com", "dashscope-us.aliyuncs.com":
		return true
	}
	return strings.HasSuffix(host, ".dashscope.aliyuncs.com") || strings.HasSuffix(host, ".maas.aliyuncs.com")
}

func appendManagedHiddenAbilities(channel *Channel, abilities []Ability, abilitySet map[string]struct{}) []Ability {
	if channel == nil || channel.Type != constant.ChannelTypeGrokBuild {
		return abilities
	}
	models := strings.Split(channel.Models, ",")
	if !common.StringsContains(models, ratio_setting.GrokVideo15Model) {
		return abilities
	}
	channelGroups := make([]string, 0)
	for _, group := range strings.Split(channel.Group, ",") {
		if group = strings.TrimSpace(group); group != "" {
			channelGroups = append(channelGroups, group)
		}
	}
	// One hidden edit-route ability per CNY pricebook group the channel belongs to; during a group rename that is both names.
	for _, group := range ratio_setting.CNYPricebookGroups() {
		if !common.StringsContains(channelGroups, group) {
			continue
		}
		key := group + "|" + ratio_setting.GrokVideoModel
		if _, exists := abilitySet[key]; exists {
			continue
		}
		abilitySet[key] = struct{}{}
		abilities = append(abilities, Ability{
			Group: group, Model: ratio_setting.GrokVideoModel,
			ChannelId: channel.Id, Enabled: channel.Status == common.ChannelStatusEnabled,
			Priority: channel.Priority, Weight: uint(channel.GetWeight()), Tag: channel.Tag,
		})
	}
	return abilities
}

func GetAllEnableAbilityWithChannels() ([]AbilityWithChannel, error) {
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type, COALESCE(channels.base_url, '') as channel_base_url").
		Joins("left join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ?", true).
		Scan(&abilities).Error
	return abilities, err
}

// GetEnabledAbilitiesWithChannels lists the enabled abilities for one group
// and model with the channel type joined, for callers that need the transport
// behind a model without scanning every ability.
func GetEnabledAbilitiesWithChannels(group, modelName string) ([]AbilityWithChannel, error) {
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type, COALESCE(channels.base_url, '') as channel_base_url").
		Joins("left join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ? and abilities."+quotedGroupColumn()+" = ? and abilities.model = ?", true, group, modelName).
		Scan(&abilities).Error
	return abilities, err
}

// GetActiveAbilitiesWithChannels lists enabled abilities whose channel is also
// enabled and not currently cooling down, with channel type and base URL joined.
func GetActiveAbilitiesWithChannels(group, modelName string) ([]AbilityWithChannel, error) {
	if DB == nil {
		return nil, nil
	}
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type, COALESCE(channels.base_url, '') as channel_base_url").
		Joins("join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ? and channels.status = ? and (channels.cooldown_until IS NULL or channels.cooldown_until <= ?) and abilities."+quotedGroupColumn()+" = ? and abilities.model = ?", true, common.ChannelStatusEnabled, common.GetTimestamp(), group, modelName).
		Scan(&abilities).Error
	return abilities, err
}

// GetGroupsSupportEndpointTypes returns supported endpoint types derived strictly
// from enabled abilities and active, non-cooldown channels within the specified
// groups, plus configured Model.Endpoints overrides for those active models.
// The boolean result is false when DB or the channels table is unavailable.
func GetGroupsSupportEndpointTypes(groups []string) (map[string][]constant.EndpointType, bool) {
	out := make(map[string][]constant.EndpointType)
	if DB == nil || !DB.Migrator().HasTable(&Channel{}) {
		return out, false
	}
	trimmed := make([]string, 0, len(groups))
	for _, g := range groups {
		if s := strings.TrimSpace(g); s != "" && !common.StringsContains(trimmed, s) {
			trimmed = append(trimmed, s)
		}
	}
	if len(trimmed) == 0 {
		return out, true
	}
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type, COALESCE(channels.base_url, '') as channel_base_url").
		Joins("join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ? and channels.status = ? and channels.cooldown_until <= ? and abilities."+quotedGroupColumn()+" IN ?", true, common.ChannelStatusEnabled, common.GetTimestamp(), trimmed).
		Order("abilities.model, abilities.channel_id").
		Scan(&abilities).Error
	if err != nil {
		return out, false
	}
	endpointsStr := make(map[string][]string)
	for _, ability := range abilities {
		existing := endpointsStr[ability.Model]
		for _, et := range common.GetEndpointTypesByChannelType(ability.ChannelType, ability.Model) {
			if !common.StringsContains(existing, string(et)) {
				existing = append(existing, string(et))
			}
		}
		endpointsStr[ability.Model] = existing
	}
	applyModelMetaEndpointOverrides(endpointsStr)
	for modelName, eps := range endpointsStr {
		typed := make([]constant.EndpointType, 0, len(eps))
		for _, ep := range eps {
			typed = append(typed, constant.EndpointType(ep))
		}
		out[modelName] = typed
	}
	return out, true
}

func applyModelMetaEndpointOverrides(endpointsStr map[string][]string) {
	if len(endpointsStr) == 0 || DB == nil || !DB.Migrator().HasTable(&Model{}) {
		return
	}
	var allMeta []Model
	if DB.Find(&allMeta).Error != nil || len(allMeta) == 0 {
		return
	}
	metaMap := make(map[string]*Model)
	prefixList := make([]*Model, 0)
	suffixList := make([]*Model, 0)
	containsList := make([]*Model, 0)
	for i := range allMeta {
		m := &allMeta[i]
		if m.Status != 1 {
			continue
		}
		if m.NameRule == NameRuleExact {
			if _, active := endpointsStr[m.ModelName]; active {
				metaMap[m.ModelName] = m
			}
		} else {
			switch m.NameRule {
			case NameRulePrefix:
				prefixList = append(prefixList, m)
			case NameRuleSuffix:
				suffixList = append(suffixList, m)
			case NameRuleContains:
				containsList = append(containsList, m)
			}
		}
	}
	activeModels := make([]string, 0, len(endpointsStr))
	for modelName := range endpointsStr {
		activeModels = append(activeModels, modelName)
	}
	sort.Strings(activeModels)
	for _, m := range prefixList {
		for _, modelName := range activeModels {
			if strings.HasPrefix(modelName, m.ModelName) {
				if _, exists := metaMap[modelName]; !exists {
					metaMap[modelName] = m
				}
			}
		}
	}
	for _, m := range suffixList {
		for _, modelName := range activeModels {
			if strings.HasSuffix(modelName, m.ModelName) {
				if _, exists := metaMap[modelName]; !exists {
					metaMap[modelName] = m
				}
			}
		}
	}
	for _, m := range containsList {
		for _, modelName := range activeModels {
			if strings.Contains(modelName, m.ModelName) {
				if _, exists := metaMap[modelName]; !exists {
					metaMap[modelName] = m
				}
			}
		}
	}
	for modelName, meta := range metaMap {
		if strings.TrimSpace(meta.Endpoints) == "" {
			continue
		}
		var raw map[string]interface{}
		if common.Unmarshal([]byte(meta.Endpoints), &raw) != nil {
			continue
		}
		custom := make([]string, 0, len(raw))
		for k, v := range raw {
			switch v.(type) {
			case string, map[string]interface{}:
				if !common.StringsContains(custom, k) {
					custom = append(custom, k)
				}
			}
		}
		if len(custom) > 1 {
			sort.Strings(custom)
		}
		if len(custom) > 0 {
			endpointsStr[modelName] = custom
		}
	}
}

// ResolveSupportEndpointTypesForGroups builds a per-request model endpoint lookup
// scoped to groups, always returning a non-nil slice so JSON responses emit []
// rather than null when a model has no active channels in the group.
func ResolveSupportEndpointTypesForGroups(groups []string) func(string) []constant.EndpointType {
	groupMap, ok := GetGroupsSupportEndpointTypes(groups)
	if !ok {
		return GetModelSupportEndpointTypes
	}
	return func(modelName string) []constant.EndpointType {
		if eps, exists := groupMap[modelName]; exists && len(eps) > 0 {
			return eps
		}
		return make([]constant.EndpointType, 0)
	}
}

func GetGroupSupportEndpointTypes(group string) map[string][]constant.EndpointType {
	out, _ := GetGroupsSupportEndpointTypes([]string{group})
	return out
}

// HasEnabledChannelAbility reports whether group has at least one enabled,
// non-cooling-down ability backed by an enabled channel of channelType across SQLite/MySQL/PG.
func HasEnabledChannelAbility(group, modelName string, channelType int) bool {
	return len(GetEnabledChannelIDsForAbility(group, modelName, channelType)) > 0
}

// GetEnabledChannelIDsForAbility returns the distinct enabled, non-cooling-down
// channel IDs serving modelName in group for channelType.
func GetEnabledChannelIDsForAbility(group, modelName string, channelType int) []int {
	if DB == nil || group == "" || modelName == "" {
		return nil
	}
	var ids []int
	err := DB.Table("abilities").
		Distinct("abilities.channel_id").
		Joins("JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities.enabled = ? AND abilities."+quotedGroupColumn()+" = ? AND abilities.model = ? AND channels.status = ? AND channels.type = ? AND (channels.cooldown_until = 0 OR channels.cooldown_until IS NULL OR channels.cooldown_until <= ?)",
			true, group, modelName, common.ChannelStatusEnabled, channelType, common.GetTimestamp()).
		Pluck("abilities.channel_id", &ids).Error
	if err != nil {
		return nil
	}
	return ids
}

// GetEnabledChannelIDsForAbilityIgnoringCooldown returns the distinct enabled
// channel IDs serving modelName in group for channelType regardless of transient
// cooldown windows. Use only for display/pricing lookups — never for routing.
func GetEnabledChannelIDsForAbilityIgnoringCooldown(group, modelName string, channelType int) []int {
	if DB == nil || group == "" || modelName == "" {
		return nil
	}
	var ids []int
	err := DB.Table("abilities").
		Distinct("abilities.channel_id").
		Joins("JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities.enabled = ? AND abilities."+quotedGroupColumn()+" = ? AND abilities.model = ? AND channels.status = ? AND channels.type = ?",
			true, group, modelName, common.ChannelStatusEnabled, channelType).
		Pluck("abilities.channel_id", &ids).Error
	if err != nil {
		return nil
	}
	return ids
}

func GetGroupEnabledModels(group string) []string {
	models, _ := GetGroupEnabledModelsWithError(group)
	return models
}

// GetGroupEnabledModelsWithError reads current membership without the pricing
// cache and distinguishes an unavailable database from an empty group.
func GetGroupEnabledModelsWithError(group string) ([]string, error) {
	var models []string
	err := DB.Table("abilities").Where(quotedGroupColumn()+" = ? and enabled = ?", group, true).Distinct("model").Order("model").Pluck("model", &models).Error
	return models, err
}

// HasConfiguredAbility reports whether a group has an exact ability row for
// model. Disabled rows intentionally count as configured: falling through to
// a different model pool would otherwise bypass an administrator's explicit
// compact-model routing decision when that route is disabled or cooling down.
func HasConfiguredAbility(group string, model string) (bool, error) {
	if common.MemoryCacheEnabled {
		return hasConfiguredAbilityInCache(group, model), nil
	}

	var count int64
	err := DB.Model(&Ability{}).
		Where(quotedGroupColumn()+" = ? and model = ?", group, model).
		Count(&count).Error
	return count > 0, err
}

func GetEnabledModels() []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where("enabled = ?", true).Distinct("model").Pluck("model", &models)
	return models
}

func GetAllEnableAbilities() []Ability {
	var abilities []Ability
	DB.Find(&abilities, "enabled = ?", true)
	return abilities
}

func getPriority(group string, model string, retry int) (int, error) {

	var priorities []int
	err := DB.Model(&Ability{}).
		Select("DISTINCT(priority)").
		Where(quotedGroupColumn()+" = ? and model = ? and enabled = ?", group, model, true).
		Order("priority DESC").              // 按优先级降序排序
		Pluck("priority", &priorities).Error // Pluck用于将查询的结果直接扫描到一个切片中

	if err != nil {
		// 处理错误
		return 0, err
	}

	if len(priorities) == 0 {
		// 如果没有查询到优先级，则返回错误
		return 0, errors.New("数据库一致性被破坏")
	}

	// 确定要使用的优先级
	var priorityToUse int
	if retry >= len(priorities) {
		// 如果重试次数大于优先级数，则使用最小的优先级
		priorityToUse = priorities[len(priorities)-1]
	} else {
		priorityToUse = priorities[retry]
	}
	return priorityToUse, nil
}

func getChannelQuery(group string, model string, retry int, excludeIds []int) (*gorm.DB, error) {
	unsupportedTypes := constant.UnsupportedChannelTypes()
	unsupportedSubQuery := DB.Model(&Channel{}).Select("id").Where("type IN ?", unsupportedTypes)
	maxPrioritySubQuery := DB.Model(&Ability{}).
		Select("MAX(priority)").
		Where(quotedGroupColumn()+" = ? and model = ? and enabled = ?", group, model, true).
		Where("channel_id NOT IN (?)", unsupportedSubQuery)
	channelQuery := DB.Where(quotedGroupColumn()+" = ? and model = ? and enabled = ?", group, model, true).
		Where("channel_id NOT IN (?)", unsupportedSubQuery)
	if len(excludeIds) > 0 {
		// Compute the maximum priority after exclusions. Otherwise an exhausted
		// top tier would keep winning the subquery and prevent lower tiers from
		// ever becoming eligible.
		maxPrioritySubQuery = maxPrioritySubQuery.Where("channel_id NOT IN ?", excludeIds)
		channelQuery = channelQuery.Where("channel_id NOT IN ?", excludeIds)
		retry = 0
	}
	channelQuery = channelQuery.Where("priority = (?)", maxPrioritySubQuery)
	if retry != 0 {
		priority, err := getPriority(group, model, retry)
		if err != nil {
			return nil, err
		} else {
			channelQuery = DB.Where(quotedGroupColumn()+" = ? and model = ? and enabled = ? and priority = ?", group, model, true, priority).
				Where("channel_id NOT IN (?)", unsupportedSubQuery)
		}
	}

	return channelQuery, nil
}

func quotedGroupColumn() string {
	if commonGroupCol != "" {
		return commonGroupCol
	}
	if common.UsingPostgreSQL {
		return `"group"`
	}
	return "`group`"
}

// GetChannel selects a channel from the DB ability table (used when the
// in-memory cache is disabled). excludeIds matches the cache-path semantics
// in GetRandomSatisfiedChannel — channel IDs in this list are filtered out
// of the candidate pool so the retry loop never re-picks a channel that
// just failed in the same request.
func GetChannel(group string, model string, retry int, excludeIds ...int) (*Channel, error) {
	var abilities []Ability

	var err error = nil
	channelQuery, err := getChannelQuery(group, model, retry, excludeIds)
	if err != nil {
		return nil, err
	}
	if common.UsingSQLite || common.UsingPostgreSQL {
		err = channelQuery.Order("weight DESC").Find(&abilities).Error
	} else {
		err = channelQuery.Order("weight DESC").Find(&abilities).Error
	}
	if err != nil {
		return nil, err
	}
	channel := Channel{}
	if len(abilities) > 0 {
		// Randomly choose one
		weightSum := uint(0)
		for _, ability_ := range abilities {
			weightSum += ability_.Weight + 10
		}
		// Randomly choose one
		weight := common.GetRandomInt(int(weightSum))
		for _, ability_ := range abilities {
			weight -= int(ability_.Weight) + 10
			//log.Printf("weight: %d, ability weight: %d", weight, *ability_.Weight)
			if weight <= 0 {
				channel.Id = ability_.ChannelId
				break
			}
		}
	} else {
		return nil, nil
	}
	err = DB.First(&channel, "id = ?", channel.Id).Error
	return &channel, err
}

func (channel *Channel) AddAbilities(tx *gorm.DB) error {
	if !constant.IsSupportedChannelType(channel.Type) {
		return nil
	}
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		for _, group := range groups_ {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}
	abilities = appendManagedHiddenAbilities(channel, abilities, abilitySet)
	if len(abilities) == 0 {
		return nil
	}
	// choose DB or provided tx
	useDB := DB
	if tx != nil {
		useDB = tx
	}
	for _, chunk := range lo.Chunk(abilities, 50) {
		err := useDB.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
		if err != nil {
			return err
		}
	}
	return nil
}

func (channel *Channel) DeleteAbilities() error {
	return DB.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
}

// UpdateAbilities updates abilities of this channel.
// Make sure the channel is completed before calling this function.
func (channel *Channel) UpdateAbilities(tx *gorm.DB) error {
	if !constant.IsSupportedChannelType(channel.Type) {
		if tx == nil {
			tx = DB
		}
		return tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
	}
	isNewTx := false
	// 如果没有传入事务，创建新的事务
	if tx == nil {
		tx = DB.Begin()
		if tx.Error != nil {
			return tx.Error
		}
		isNewTx = true
		defer func() {
			if r := recover(); r != nil {
				tx.Rollback()
			}
		}()
	}

	// First delete all abilities of this channel
	err := tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
	if err != nil {
		if isNewTx {
			tx.Rollback()
		}
		return err
	}

	// Then add new abilities
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		for _, group := range groups_ {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}
	abilities = appendManagedHiddenAbilities(channel, abilities, abilitySet)

	if len(abilities) > 0 {
		for _, chunk := range lo.Chunk(abilities, 50) {
			err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
			if err != nil {
				if isNewTx {
					tx.Rollback()
				}
				return err
			}
		}
	}

	// 如果是新创建的事务，需要提交
	if isNewTx {
		return tx.Commit().Error
	}

	return nil
}

func UpdateAbilityStatus(channelId int, status bool) error {
	return DB.Model(&Ability{}).Where("channel_id = ?", channelId).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityStatusByTag(tag string, status bool) error {
	return DB.Model(&Ability{}).Where("tag = ?", tag).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityByTag(tag string, newTag *string, priority *int64, weight *uint) error {
	ability := Ability{}
	if newTag != nil {
		ability.Tag = newTag
	}
	if priority != nil {
		ability.Priority = priority
	}
	if weight != nil {
		ability.Weight = *weight
	}
	return DB.Model(&Ability{}).Where("tag = ?", tag).Updates(ability).Error
}

var fixLock = sync.Mutex{}

func FixAbility() (int, int, error) {
	lock := fixLock.TryLock()
	if !lock {
		return 0, 0, errors.New("已经有一个修复任务在运行中，请稍后再试")
	}
	defer fixLock.Unlock()

	// truncate abilities table
	if common.UsingSQLite {
		err := DB.Exec("DELETE FROM abilities").Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Delete abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	} else {
		err := DB.Exec("TRUNCATE TABLE abilities").Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Truncate abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	}
	var channels []*Channel
	// Find all channels
	err := DB.Model(&Channel{}).Find(&channels).Error
	if err != nil {
		return 0, 0, err
	}
	if len(channels) == 0 {
		return 0, 0, nil
	}
	successCount := 0
	failCount := 0
	for _, chunk := range lo.Chunk(channels, 50) {
		ids := lo.Map(chunk, func(c *Channel, _ int) int { return c.Id })
		// Delete all abilities of this channel
		err = DB.Where("channel_id IN ?", ids).Delete(&Ability{}).Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Delete abilities failed: %s", err.Error()))
			failCount += len(chunk)
			continue
		}
		// Then add new abilities
		for _, channel := range chunk {
			err = channel.AddAbilities(nil)
			if err != nil {
				common.SysLog(fmt.Sprintf("Add abilities for channel %d failed: %s", channel.Id, err.Error()))
				failCount++
			} else {
				successCount++
			}
		}
	}
	InitChannelCache()
	return successCount, failCount, nil
}
