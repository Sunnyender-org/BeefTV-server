package common

import "strings"

// COS primary keys stay inside the existing restricted video prefix. The
// persisted namespace pins storage independently of later feature toggles.
const COSPrimaryVideoPrefix = "transient/video/v1/cos/"

func IsCOSPrimaryVideoKey(key string) bool {
	return strings.HasPrefix(key, COSPrimaryVideoPrefix)
}

// Activation is separate from reader compatibility so a rolling release never
// publishes COS-only keys while old binaries can still claim or read tasks.
func COSPrimaryVideoEnabled() bool {
	return GetEnvOrDefaultBool("COS_VIDEO_DELIVERY_ENABLED", false) && GetEnvOrDefaultBool("COS_VIDEO_PRIMARY_ENABLED", false)
}
