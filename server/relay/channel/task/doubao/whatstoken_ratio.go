package doubao

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/pkg/imagefetch"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func (a *TaskAdaptor) isWhatsTokenOfficial(model string) bool {
	u, err := url.Parse(a.baseURL)
	return err == nil && (strings.EqualFold(u.Hostname(), "whatstoken.ai") || strings.EqualFold(u.Hostname(), "www.whatstoken.ai")) &&
		(model == "seedance-2.0-official2" || model == "seedance-2.5-official")
}

// adaptWhatsTokenRatio preserves first-frame composition using the mapped
// endpoint contract: current variants omit adaptive, while the legacy official
// endpoint requires an explicit supported ratio. Never crop or round the source.
func (a *TaskAdaptor) adaptWhatsTokenRatio(c *gin.Context, body *requestPayload) error {
	if body == nil {
		return nil
	}
	modern := relaycommon.IsWhatsTokenSeedance(a.baseURL, body.Model) &&
		(body.Model == "seedance-2.5" || body.Model == "seedance-2-5-NSFW")
	if !modern && (!a.isWhatsTokenOfficial(body.Model) || body.Model != "seedance-2.5-official") {
		return nil
	}
	var first string
	for _, item := range body.Content {
		if item.Type == "video_url" || item.Role == "reference_image" {
			return nil
		}
		if item.Type == "image_url" && item.ImageURL != nil && (item.Role == "first_frame" || item.Role == "") && first == "" {
			first = item.ImageURL.URL
		}
	}
	if first == "" {
		return nil
	}
	// Current BytePlus variants follow the first frame when ratio is omitted.
	// Preserve explicit fixed ratios: public catalog validation must reject a
	// conflict instead of silently changing the user's requested composition.
	if modern {
		if body.Ratio == "adaptive" {
			body.Ratio = ""
		}
		return nil
	}
	// Cache within the request: validation runs before and after model mapping,
	// and BuildRequestBody must freeze exactly the ratio that was validated.
	const cacheKey = "doubao.whatstoken.first_frame_ratio"
	if c != nil {
		if v, ok := c.Get(cacheKey); ok {
			if cached, ok := v.(struct{ Source, Ratio string }); ok && cached.Source == first {
				return applyFrameRatio(body, cached.Ratio)
			}
		}
	}
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cfg, err := whatsTokenFrameConfig(ctx, first)
	if err != nil {
		return fmt.Errorf("video_first_frame_ratio_unreadable: cannot read first-frame dimensions; re-upload a PNG, JPEG or WebP image")
	}
	ratio := exactFrameRatio(cfg.Width, cfg.Height)
	if ratio == "" {
		return fmt.Errorf("video_first_frame_ratio_unsupported: first-frame aspect ratio must be 1:1, 4:3, 3:4, 9:16, 16:9 or 21:9; resize the image or choose another model")
	}
	if c != nil {
		c.Set(cacheKey, struct{ Source, Ratio string }{first, ratio})
	}
	return applyFrameRatio(body, ratio)
}

func applyFrameRatio(body *requestPayload, ratio string) error {
	if body.Ratio != "" && body.Ratio != "adaptive" && body.Ratio != ratio {
		return fmt.Errorf("video_first_frame_ratio_mismatch: output aspect ratio must follow the first frame; use adaptive or resize the first-frame image")
	}
	body.Ratio = ratio
	return nil
}

func whatsTokenFrameConfig(ctx context.Context, source string) (image.Config, error) {
	if strings.HasPrefix(source, "data:") {
		header, data, ok := strings.Cut(source, ",")
		if !ok || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") || len(data) > base64.StdEncoding.EncodedLen(30<<20) {
			return image.Config{}, fmt.Errorf("invalid inline image")
		}
		cfg, _, err := image.DecodeConfig(io.LimitReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)), 1<<20))
		return cfg, err
	}
	// The existing downloader validates HTTPS, every DNS resolution and redirect,
	// enforces a byte limit, and never forwards the upstream credential.
	data, _, err := imagefetch.Download(ctx, source, 30<<20)
	if err != nil {
		return image.Config{}, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	return cfg, err
}

func exactFrameRatio(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	for _, ratio := range []struct {
		W, H int
		Name string
	}{{1, 1, "1:1"}, {4, 3, "4:3"}, {3, 4, "3:4"}, {9, 16, "9:16"}, {16, 9, "16:9"}, {21, 9, "21:9"}} {
		if w*ratio.H == h*ratio.W {
			return ratio.Name
		}
	}
	return ""
}
