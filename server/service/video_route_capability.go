package service

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

// ExclusiveTopRouteChannelType reports the channel type shared by every
// enabled channel at the highest priority tier for group and model — the pool
// a request is routed from first. ok is false when that pool is empty, mixed,
// or cannot be read, so callers can fall back to the conservative capability.
func ExclusiveTopRouteChannelType(group, modelName string) (int, bool) {
	abilities, err := model.GetEnabledAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return 0, false
	}
	var top int64
	for i, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if i == 0 || priority > top {
			top = priority
		}
	}
	channelType := 0
	for _, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if priority != top || ability.ChannelType <= 0 {
			continue
		}
		if channelType != 0 && channelType != ability.ChannelType {
			return 0, false
		}
		channelType = ability.ChannelType
	}
	return channelType, channelType != 0
}

// ExclusiveTopRouteDirectVideoSupported reports whether every active channel at
// the highest priority tier for group and model is an official Volcengine or
// BytePlus Ark DoubaoVideo channel serving a direct-delivery-approved model.
func ExclusiveTopRouteDirectVideoSupported(group, modelName string) bool {
	if group == "" || group == "auto" || !IsDirectVideoDeliveryModelName(modelName) {
		return false
	}
	abilities, err := model.GetActiveAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return false
	}
	var top int64
	for i, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if i == 0 || priority > top {
			top = priority
		}
	}
	found := false
	for _, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if priority != top || ability.ChannelType <= 0 {
			continue
		}
		if ability.ChannelType != constant.ChannelTypeDoubaoVideo || !model.IsOfficialVolcengineOrBytePlusBaseURL(ability.ChannelBaseURL) {
			return false
		}
		found = true
	}
	return found
}
