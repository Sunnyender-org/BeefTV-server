package console_setting

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
)

func buildAnnouncementsJSON(t *testing.T, content string, extra string) string {
	t.Helper()
	item := map[string]interface{}{
		"id":          1,
		"content":     content,
		"publishDate": "2026-06-22T09:00:00Z",
		"type":        "default",
	}
	if extra != "" {
		item["extra"] = extra
	}
	data, err := common.Marshal([]map[string]interface{}{item})
	if err != nil {
		t.Fatalf("marshal announcements: %v", err)
	}
	return string(data)
}

func TestValidateAnnouncementsCountsUnicodeCharacters(t *testing.T) {
	payload := buildAnnouncementsJSON(t, strings.Repeat("中", 500), "")

	if err := ValidateConsoleSettings(payload, "Announcements"); err != nil {
		t.Fatalf("expected 500 Chinese characters to pass, got %v", err)
	}
}

func TestValidateAnnouncementsRejectsMoreThan500Characters(t *testing.T) {
	payload := buildAnnouncementsJSON(t, strings.Repeat("中", 501), "")

	err := ValidateConsoleSettings(payload, "Announcements")
	if err == nil {
		t.Fatal("expected 501 Chinese characters to fail")
	}
	if !strings.Contains(err.Error(), "内容长度不能超过500字符") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateAnnouncementExtraCountsUnicodeCharacters(t *testing.T) {
	payload := buildAnnouncementsJSON(t, "公告内容", strings.Repeat("说明", 100))

	if err := ValidateConsoleSettings(payload, "Announcements"); err != nil {
		t.Fatalf("expected 200 Chinese extra characters to pass, got %v", err)
	}
}
