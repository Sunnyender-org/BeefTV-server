package model

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

func ConfiguredSeedanceRouteChannels(ctx context.Context, group, name string) ([]*Channel, error) {
	var channels []*Channel
	db := DB.WithContext(ctx)
	// WAND uses supplier seconds rather than native Seedance token prices, so
	// it has no seedance_routes price entry. Include it for the enterprise
	// preference before comparing the remaining suppliers' native token costs.
	if err := db.Where("status = ? AND cooldown_until <= ?", common.ChannelStatusEnabled, time.Now().Unix()).
		Where("(type = ? AND setting LIKE ?) OR type = ?", constant.ChannelTypeDoubaoVideo, "%seedance_routes%", constant.ChannelTypeTencent).
		Order("priority DESC, id ASC").Find(&channels).Error; err != nil {
		return nil, err
	}
	if len(channels) == 0 {
		return nil, nil
	}
	var ids []int
	if err := db.Model(&Ability{}).Where(quotedGroupColumn()+" = ? AND model = ? AND enabled = ?", group, name, true).Pluck("channel_id", &ids).Error; err != nil {
		return nil, err
	}
	allowed := make(map[int]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	var eligible []*Channel
	for _, ch := range channels {
		if allowed[ch.Id] {
			eligible = append(eligible, ch)
		}
	}
	return eligible, nil
}

const SeedanceInsufficientBalanceCode = "InsufficientBalance"

// Balance fallback is create-only. A failed poll of an accepted task cannot
// authorize another generation, even if it reports this same provider code.
func IsSeedanceBalanceRejection(task *Task, code string) bool {
	return task != nil && code == SeedanceInsufficientBalanceCode && task.PrivateData.UpstreamTaskID == "" && task.Status == TaskStatusSubmitting
}

// VideoFallbackHistory also reads tasks created before multi-channel fallback.
func VideoFallbackHistory(task *Task) []VideoFaceFallback {
	if task == nil {
		return nil
	}
	if len(task.PrivateData.VideoFallbackHistory) > 0 {
		return task.PrivateData.VideoFallbackHistory
	}
	if task.PrivateData.VideoFaceFallback != nil {
		return []VideoFaceFallback{*task.PrivateData.VideoFaceFallback}
	}
	return nil
}

func IsSeedanceInputFaceRestriction(code string) bool {
	return code == "InputImageSensitiveContentDetected.PrivacyInformation" ||
		code == "InputVideoSensitiveContentDetected.PrivacyInformation" ||
		code == "InputSensitiveContentDetected.PrivacyInformation"
}

// Balance rejections may walk all compatible channels once. The existing face
// policy still allows only one face-triggered switch, including mixed chains.
func CanQueueSeedanceFallback(task *Task, code string) bool {
	if task == nil {
		return false
	}
	if code == SeedanceInsufficientBalanceCode {
		return IsSeedanceBalanceRejection(task, code)
	}
	if !IsSeedanceInputFaceRestriction(code) {
		return false
	}
	for _, attempt := range VideoFallbackHistory(task) {
		if IsSeedanceInputFaceRestriction(attempt.ErrorCode) {
			return false
		}
	}
	return true
}

func SeedanceFallbackRequiresFaces(task *Task, code string) bool {
	if IsSeedanceInputFaceRestriction(code) {
		return true
	}
	for _, attempt := range VideoFallbackHistory(task) {
		if IsSeedanceInputFaceRestriction(attempt.ErrorCode) {
			return true
		}
	}
	return false
}
