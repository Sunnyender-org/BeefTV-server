package model_setting

import "testing"

func TestIsGeminiModelSupportImagineFallsBackForImagePreviewModels(t *testing.T) {
	original := geminiSettings
	t.Cleanup(func() {
		geminiSettings = original
	})

	geminiSettings.SupportedImagineModels = []string{}

	if !IsGeminiModelSupportImagine("gemini-3.1-flash-image-preview") {
		t.Fatal("expected image-preview model to be treated as supported imagine model")
	}

	if IsGeminiModelSupportImagine("gemini-3.1-flash-preview") {
		t.Fatal("did not expect non-image preview model to be treated as imagine model")
	}
}
