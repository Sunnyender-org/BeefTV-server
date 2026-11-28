package service

import (
	"crypto/sha256"
	"encoding/binary"
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	OnlineExperienceSurfaceLegacy = "legacy"
	OnlineExperienceSurfaceV3     = "v3"
)

// OnlineExperienceBucket assigns a user to a stable [0, 100) bucket for one
// rollout version. Versioning lets a later rollout deliberately reshuffle the
// cohort without accepting any browser-provided cohort input.
func OnlineExperienceBucket(userID int, rolloutVersion string) int {
	payload := "online-experience/" + rolloutVersion + "/" + strconv.Itoa(userID)
	sum := sha256.Sum256([]byte(payload))
	return int(binary.BigEndian.Uint64(sum[:8]) % 100)
}

func ResolveOnlineExperienceSurface(userID int) (surface string, rolloutVersion string) {
	rollout := operation_setting.GetOnlineExperienceSettingSnapshot()
	rolloutVersion = strings.TrimSpace(rollout.RolloutVersion)
	if rolloutVersion == "" {
		rolloutVersion = operation_setting.DefaultOnlineExperienceRolloutVersion
	}

	if onlineExperienceHardOff() || userID <= 0 {
		return OnlineExperienceSurfaceLegacy, rolloutVersion
	}

	switch strings.ToLower(strings.TrimSpace(rollout.Mode)) {
	case operation_setting.OnlineExperienceModeOn:
		return OnlineExperienceSurfaceV3, rolloutVersion
	case operation_setting.OnlineExperienceModeCanary:
		if onlineExperienceUserAllowlisted(userID, rollout.AllowlistUserIDs) {
			return OnlineExperienceSurfaceV3, rolloutVersion
		}
		if rollout.CanaryPercent <= 0 || rollout.CanaryPercent > 100 {
			return OnlineExperienceSurfaceLegacy, rolloutVersion
		}
		if OnlineExperienceBucket(userID, rolloutVersion) < rollout.CanaryPercent {
			return OnlineExperienceSurfaceV3, rolloutVersion
		}
		return OnlineExperienceSurfaceLegacy, rolloutVersion
	case operation_setting.OnlineExperienceModeOff:
		fallthrough
	default:
		return OnlineExperienceSurfaceLegacy, rolloutVersion
	}
}

func onlineExperienceUserAllowlisted(userID int, allowlist []int) bool {
	for _, allowedUserID := range allowlist {
		if allowedUserID == userID {
			return true
		}
	}
	return false
}

func onlineExperienceHardOff() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ONLINE_EXPERIENCE_HARD_OFF"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
