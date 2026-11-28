package controller

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestApplyGlobalStatusBoundaryRemovesDomesticSurface(t *testing.T) {
	data := gin.H{
		"github_oauth":          true,
		"google_oauth":          true,
		"wechat_login":          true,
		"footer_html":           "domestic footer",
		"top_up_link":           "https://domestic.example/topup",
		"announcements_enabled": true,
		"faq_enabled":           true,
		"HeaderNavModules":      `{"home":true}`,
	}

	applyGlobalStatusBoundary(data)

	for _, key := range []string{"github_oauth", "wechat_login", "announcements_enabled", "faq_enabled"} {
		if value, ok := data[key].(bool); !ok || value {
			t.Fatalf("expected %s to be disabled, got %#v", key, data[key])
		}
	}
	if value, ok := data["google_oauth"].(bool); !ok || !value {
		t.Fatalf("expected global Google OAuth to preserve the configured state, got %#v", data["google_oauth"])
	}
	for _, key := range []string{"footer_html", "top_up_link", "wechat_qrcode", "chats"} {
		if value, ok := data[key].(string); !ok || value != "" {
			t.Fatalf("expected %s to be empty, got %#v", key, data[key])
		}
	}
	if got := data["docs_link"]; got != "https://global.beefapi.com/docs" {
		t.Fatalf("unexpected global docs link: %#v", got)
	}
	if got, ok := data["HeaderNavModules"].(string); !ok || !strings.Contains(got, `"invitation":false`) {
		t.Fatalf("expected global invitation navigation to be disabled, got %#v", data["HeaderNavModules"])
	}
}
