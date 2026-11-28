package helper

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relayconstant "github.com/QuantumNous/new-api/relay/constant"

	"github.com/gin-gonic/gin"
)

func TestGetAndValidOpenAIImageRequest_MultipartFileBecomesDataURL(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("model", "gpt-image-2")
	_ = writer.WriteField("prompt", "replace pants")
	_ = writer.WriteField("size", "1024x1536")
	_ = writer.WriteField("response_format", "b64_json")
	_ = writer.WriteField("background", "transparent")
	_ = writer.WriteField("output_format", "webp")
	_ = writer.WriteField("input_fidelity", "high")
	_ = writer.WriteField("extra_fields", `{"image_canvas":{"fit":"crop"}}`)
	part, err := writer.CreateFormFile("image", "model.png")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	// 1x1 transparent PNG.
	_, _ = part.Write([]byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	})
	if err := writer.Close(); err != nil {
		t.Fatalf("writer.Close: %v", err)
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	c.Request = req

	got, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
	if err != nil {
		t.Fatalf("GetAndValidOpenAIImageRequest: %v", err)
	}
	var imageURL string
	if err := json.Unmarshal(got.Image, &imageURL); err != nil {
		t.Fatalf("unmarshal image: %v", err)
	}
	if !strings.HasPrefix(imageURL, "data:image/png;base64,") {
		t.Fatalf("expected PNG data URL, got %q", imageURL[:min(len(imageURL), 40)])
	}
	if got.ResponseFormat != "b64_json" {
		t.Fatalf("expected response_format passthrough, got %q", got.ResponseFormat)
	}
	if string(got.ExtraFields) != `{"image_canvas":{"fit":"crop"}}` {
		t.Fatalf("expected canvas options passthrough, got %s", got.ExtraFields)
	}
	var outputFormat string
	if err := json.Unmarshal(got.OutputFormat, &outputFormat); err != nil {
		t.Fatalf("unmarshal output_format: %v", err)
	}
	if outputFormat != "webp" {
		t.Fatalf("expected output_format=webp, got %q", outputFormat)
	}
	var fidelity string
	if err := json.Unmarshal(got.InputFidelity, &fidelity); err != nil {
		t.Fatalf("unmarshal input_fidelity: %v", err)
	}
	if fidelity != "high" {
		t.Fatalf("expected input_fidelity=high, got %q", fidelity)
	}
}

func TestImageEditMultipartArrayAndMaskArePreserved(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("model", "custom-model-og-v2.6-f")
	_ = writer.WriteField("prompt", "edit")
	_ = writer.WriteField("logo_add", "0")
	_ = writer.WriteField("complexity", "high")
	_ = writer.WriteField("frame_count", "9")
	_ = writer.WriteField("frame_duration_ms", "200")
	_ = writer.WriteField("svg", `{"model":"gpt-6.1-terra","reasoning":{"effort":"medium"}}`)
	for _, field := range []string{"image[]", "image[]", "mask"} {
		part, err := writer.CreateFormFile(field, "reference.png")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d, 0x49, 0x48, 0x44, 0x52})
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/edits", &body)
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	got, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Image) == 0 || len(got.Images) == 0 || len(got.Mask) == 0 {
		t.Fatal("image[] references or uploaded mask were lost")
	}
	if got.LogoAdd == nil || *got.LogoAdd != 0 {
		t.Fatal("explicit logo_add=0 was lost")
	}
	if string(got.Complexity) != `"high"` || string(got.FrameCount) != "9" || string(got.FrameDurationMs) != "200" || string(got.SVG) != `{"model":"gpt-6.1-terra","reasoning":{"effort":"medium"}}` {
		t.Fatalf("unexpected 2.6 form fields: complexity=%s frame_count=%s frame_duration_ms=%s svg=%s", got.Complexity, got.FrameCount, got.FrameDurationMs, got.SVG)
	}
}
