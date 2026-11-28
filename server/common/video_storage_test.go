package common

import "testing"

func TestCOSPrimaryRequiresExplicitActivation(t *testing.T) {
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "")
	if COSPrimaryVideoEnabled() {
		t.Fatal("compatibility release must not publish COS-only objects")
	}
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	if !COSPrimaryVideoEnabled() {
		t.Fatal("explicit activation ignored")
	}
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "false")
	if COSPrimaryVideoEnabled() {
		t.Fatal("primary requires COS delivery configuration")
	}
	if !IsCOSPrimaryVideoKey(COSPrimaryVideoPrefix + "1234567890abcdef1234567890abcdef") {
		t.Fatal("stored location must survive disabled flags")
	}
}
