package gemini

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const maxVeoImageSize = 20 * 1024 * 1024 // 20 MB

// ExtractMultipartImage preserves a single uploaded reference and reports
// unreadable uploads instead of silently submitting text-to-video.
func ExtractMultipartImage(c *gin.Context, info *relaycommon.RelayInfo) (*VeoImageInput, error) {
	if !strings.Contains(c.GetHeader("Content-Type"), "multipart/form-data") {
		return nil, nil
	}
	mf, err := c.MultipartForm()
	if err != nil {
		return nil, fmt.Errorf("invalid multipart image: %w", err)
	}
	files := append(mf.File["input_reference"], mf.File["input_reference[]"]...)
	if len(files) == 0 {
		return nil, nil
	}
	if len(files) != 1 {
		return nil, fmt.Errorf("use referenceImages for multiple Veo images")
	}
	fh := files[0]
	if fh.Size > maxVeoImageSize {
		return nil, fmt.Errorf("Veo image exceeds 20 MiB")
	}
	file, err := fh.Open()
	if err != nil {
		return nil, fmt.Errorf("could not read Veo image")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxVeoImageSize+1))
	if err != nil || len(data) == 0 || len(data) > maxVeoImageSize {
		return nil, fmt.Errorf("invalid Veo image size")
	}
	mimeType := fh.Header.Get("Content-Type")
	if mimeType == "" || mimeType == "application/octet-stream" {
		mimeType = http.DetectContentType(data)
	}
	info.Action = constant.TaskActionGenerate
	return &VeoImageInput{BytesBase64Encoded: base64.StdEncoding.EncodeToString(data), MimeType: mimeType}, nil
}

// ParseImageInput parses an image string (data URI or raw base64) into a
// VeoImageInput. Returns nil if the input is empty or invalid.
// TODO: support downloading HTTP URL images and converting to base64
func ParseImageInput(imageStr string) *VeoImageInput {
	imageStr = strings.TrimSpace(imageStr)
	if imageStr == "" {
		return nil
	}

	if strings.HasPrefix(imageStr, "data:") {
		return parseDataURI(imageStr)
	}

	raw, err := base64.StdEncoding.DecodeString(imageStr)
	if err != nil {
		return nil
	}
	return &VeoImageInput{
		BytesBase64Encoded: imageStr,
		MimeType:           http.DetectContentType(raw),
	}
}

func parseDataURI(uri string) *VeoImageInput {
	// data:image/png;base64,iVBOR...
	rest := uri[len("data:"):]
	idx := strings.Index(rest, ",")
	if idx < 0 {
		return nil
	}
	meta := rest[:idx]
	b64 := rest[idx+1:]
	if b64 == "" {
		return nil
	}

	mimeType := "application/octet-stream"
	parts := strings.SplitN(meta, ";", 2)
	if len(parts) >= 1 && parts[0] != "" {
		mimeType = parts[0]
	}

	return &VeoImageInput{
		BytesBase64Encoded: b64,
		MimeType:           mimeType,
	}
}
