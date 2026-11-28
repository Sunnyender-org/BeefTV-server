package operation_setting

import (
	"sync/atomic"

	"github.com/QuantumNous/new-api/setting/config"
)

const (
	OnlineExperienceModeOff    = "off"
	OnlineExperienceModeCanary = "canary"
	OnlineExperienceModeOn     = "on"

	DefaultOnlineExperienceRolloutVersion  = "v3-stage2a"
	MaxOnlineExperienceAllowlistUsers      = 1000
	MaxOnlineExperienceRolloutVersionRunes = 64
)

// OnlineExperienceSetting is the runtime-owned rollout control for the
// authenticated consumer experience. It is registered with the existing
// option/config system, so changing it does not require a schema migration.
// The default remains off to preserve the current production surface.
type OnlineExperienceSetting struct {
	Mode             string `json:"mode"`
	CanaryPercent    int    `json:"canary_percent"`
	AllowlistUserIDs []int  `json:"allowlist_user_ids"`
	RolloutVersion   string `json:"rollout_version"`
}

var onlineExperienceSetting = OnlineExperienceSetting{
	Mode:             OnlineExperienceModeOff,
	CanaryPercent:    0,
	AllowlistUserIDs: []int{},
	RolloutVersion:   DefaultOnlineExperienceRolloutVersion,
}

var onlineExperienceSettingSnapshot atomic.Pointer[OnlineExperienceSetting]

func init() {
	config.GlobalConfig.Register("online_experience_setting", &onlineExperienceSetting)
	RefreshOnlineExperienceSettingSnapshot()
}

// RefreshOnlineExperienceSettingSnapshot publishes a deep-copied immutable
// snapshot after the generic config reflector has finished mutating its
// registered target. Runtime request paths never read that mutable target.
func RefreshOnlineExperienceSettingSnapshot() {
	snapshot := onlineExperienceSetting
	snapshot.AllowlistUserIDs = append([]int{}, onlineExperienceSetting.AllowlistUserIDs...)
	onlineExperienceSettingSnapshot.Store(&snapshot)
}

// GetOnlineExperienceSettingSnapshot returns a defensive copy of the latest
// atomically published snapshot, so callers cannot mutate shared slice state.
func GetOnlineExperienceSettingSnapshot() OnlineExperienceSetting {
	snapshot := onlineExperienceSettingSnapshot.Load()
	if snapshot == nil {
		return OnlineExperienceSetting{
			Mode:             OnlineExperienceModeOff,
			CanaryPercent:    0,
			AllowlistUserIDs: []int{},
			RolloutVersion:   DefaultOnlineExperienceRolloutVersion,
		}
	}
	result := *snapshot
	result.AllowlistUserIDs = append([]int{}, snapshot.AllowlistUserIDs...)
	return result
}
