package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func IsChannelEnabledForGroupModel(group string, modelName string, channelID int) bool {
	if group == "" || modelName == "" || channelID <= 0 {
		return false
	}
	if !common.MemoryCacheEnabled {
		return isChannelEnabledForGroupModelDB(group, modelName, channelID)
	}

	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	if group2model2channels == nil {
		return false
	}

	if isChannelIDInList(group2model2channels[group][modelName], channelID) {
		return true
	}
	normalized := ratio_setting.FormatMatchingModelName(modelName)
	if normalized != "" && normalized != modelName {
		return isChannelIDInList(group2model2channels[group][normalized], channelID)
	}
	return false
}

func IsChannelEnabledForAnyGroupModel(groups []string, modelName string, channelID int) bool {
	if len(groups) == 0 {
		return false
	}
	for _, g := range groups {
		if IsChannelEnabledForGroupModel(g, modelName, channelID) {
			return true
		}
	}
	return false
}

func isChannelEnabledForGroupModelDB(group string, modelName string, channelID int) bool {
	var count int64
	err := DB.Model(&Ability{}).
		Where(commonGroupCol+" = ? and model = ? and channel_id = ? and enabled = ?", group, modelName, channelID, true).
		Count(&count).Error
	if err == nil && count > 0 {
		return true
	}
	normalized := ratio_setting.FormatMatchingModelName(modelName)
	if normalized == "" || normalized == modelName {
		return false
	}
	count = 0
	err = DB.Model(&Ability{}).
		Where(commonGroupCol+" = ? and model = ? and channel_id = ? and enabled = ?", group, normalized, channelID, true).
		Count(&count).Error
	return err == nil && count > 0
}

func isChannelIDInList(list []int, channelID int) bool {
	for _, id := range list {
		if id == channelID {
			return true
		}
	}
	return false
}

// GetEnabledChannelIDsForGroupModel returns the distinct enabled channel IDs
// serving modelName (or its normalized matching name) in group.
func GetEnabledChannelIDsForGroupModel(group string, modelName string) []int {
	if group == "" || modelName == "" {
		return nil
	}
	if !common.MemoryCacheEnabled {
		return getEnabledChannelIDsForGroupModelDB(group, modelName)
	}

	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	if group2model2channels == nil {
		return nil
	}
	raw := group2model2channels[group][modelName]
	if len(raw) == 0 {
		normalized := ratio_setting.FormatMatchingModelName(modelName)
		if normalized != "" && normalized != modelName {
			raw = group2model2channels[group][normalized]
		}
	}
	if len(raw) == 0 {
		return nil
	}
	out := make([]int, len(raw))
	copy(out, raw)
	return out
}

func getEnabledChannelIDsForGroupModelDB(group string, modelName string) []int {
	if DB == nil {
		return nil
	}
	groupCol := quotedGroupColumn()
	var ids []int
	err := DB.Table("abilities").
		Distinct("abilities.channel_id").
		Joins("JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities."+groupCol+" = ? and abilities.model = ? and abilities.enabled = ? and channels.status = ?",
			group, modelName, true, common.ChannelStatusEnabled).
		Pluck("abilities.channel_id", &ids).Error
	if err == nil && len(ids) > 0 {
		return ids
	}
	normalized := ratio_setting.FormatMatchingModelName(modelName)
	if normalized == "" || normalized == modelName {
		return nil
	}
	ids = nil
	err = DB.Table("abilities").
		Distinct("abilities.channel_id").
		Joins("JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities."+groupCol+" = ? and abilities.model = ? and abilities.enabled = ? and channels.status = ?",
			group, normalized, true, common.ChannelStatusEnabled).
		Pluck("abilities.channel_id", &ids).Error
	if err != nil {
		return nil
	}
	return ids
}
