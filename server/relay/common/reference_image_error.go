package common

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
)

const imageReferenceSlotsContextKey = "image_reference_slots"

// ReferenceMediaSlot tracks a 1-based input media item (image or mask) and all
// wire URLs used for it (including any R2 edge fallback alias).
type ReferenceMediaSlot struct {
	Kind    string
	Ordinal int
	URLs    []string
}

func SetImageReferenceSlots(c *gin.Context, slots []ReferenceMediaSlot) {
	if c == nil {
		return
	}
	c.Set(imageReferenceSlotsContextKey, slots)
}

func GetImageReferenceSlots(c *gin.Context) []ReferenceMediaSlot {
	if c == nil {
		return nil
	}
	raw, exists := c.Get(imageReferenceSlotsContextKey)
	if !exists {
		return nil
	}
	slots, _ := raw.([]ReferenceMediaSlot)
	return slots
}

// AddReferenceSlotAlias binds an edge-bridged URL to the same 1-based input slot
// as originalURL so post-retry upstream errors still point to the right @图片N.
func AddReferenceSlotAlias(slots []ReferenceMediaSlot, originalURL, bridgedURL string) {
	origNorm := NormalizeReferenceURLIdentity(originalURL)
	bridgedNorm := NormalizeReferenceURLIdentity(bridgedURL)
	if origNorm == "" || bridgedNorm == "" {
		return
	}
	for i := range slots {
		for _, candidate := range slots[i].URLs {
			if NormalizeReferenceURLIdentity(candidate) == origNorm {
				slots[i].URLs = append(slots[i].URLs, bridgedURL)
				break
			}
		}
	}
}

// ImageReferenceSlots extracts ordered 1-based image and mask slots from an
// ImageRequest across all supported input fields.
func ImageReferenceSlots(req *dto.ImageRequest) []ReferenceMediaSlot {
	if req == nil {
		return nil
	}
	var slots []ReferenceMediaSlot
	imgOrdinal := 0
	for _, raw := range [][]byte{req.Image, req.Images, req.ReferenceImages, req.RefAssets} {
		if len(raw) == 0 {
			continue
		}
		refs, err := dto.ImageReferenceURLs(raw)
		if err != nil {
			continue
		}
		for _, ref := range refs {
			imgOrdinal++
			slots = append(slots, ReferenceMediaSlot{
				Kind:    "image",
				Ordinal: imgOrdinal,
				URLs:    []string{ref},
			})
		}
	}
	maskOrdinal := 0
	for _, raw := range [][]byte{req.Mask, req.MaskImageURL} {
		if len(raw) == 0 {
			continue
		}
		refs, err := dto.ImageReferenceURLs(raw)
		if err != nil {
			continue
		}
		for _, ref := range refs {
			maskOrdinal++
			slots = append(slots, ReferenceMediaSlot{
				Kind:    "mask",
				Ordinal: maskOrdinal,
				URLs:    []string{ref},
			})
		}
	}
	return slots
}

var (
	statusCodeLeadPattern  = regexp.MustCompile(`(?i)^status_code=\d+,\s*`)
	embeddedHTTPURLPattern = regexp.MustCompile(`(?i)https?://[^\s"'<>()]+`)
	workerDeliveryPathRe   = regexp.MustCompile(`^/o/[A-Za-z0-9._-]{20,}(?:/|$)`)
)

// NormalizeReferenceURLIdentity strips query strings, fragments, and trailing
// punctuation from an HTTP(S) URL so presigned URLs match regardless of expiry
// or mid-query truncation.
func NormalizeReferenceURLIdentity(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	trimmed = strings.TrimRight(trimmed, ".,;:!?)…'\"`]> ")
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return ""
	}
	if qIdx := strings.IndexAny(trimmed, "?#"); qIdx >= 0 {
		trimmed = trimmed[:qIdx]
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return ""
	}
	cleanPath := strings.TrimRight(u.EscapedPath(), "/")
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Hostname()) + cleanPath
}

// matchSlotByEmbeddedURL matches an embedded error URL against input slots.
// Exact normalized path equality always wins; a truncated path prefix is only
// accepted when it uniquely identifies a single slot (never guessing slot #1
// when truncation occurred before the object ID).
func matchSlotByEmbeddedURL(slots []ReferenceMediaSlot, embeddedURL string) *ReferenceMediaSlot {
	trimmed := strings.TrimSpace(embeddedURL)
	wasTruncated := strings.HasSuffix(trimmed, "…") || strings.HasSuffix(trimmed, "...")
	hasQuery := strings.Contains(trimmed, "?")
	norm := NormalizeReferenceURLIdentity(trimmed)
	if norm == "" {
		return nil
	}
	for i := range slots {
		for _, candidate := range slots[i].URLs {
			if NormalizeReferenceURLIdentity(candidate) == norm {
				return &slots[i]
			}
		}
	}
	if !wasTruncated || hasQuery || len(norm) < 36 || strings.HasSuffix(norm, "/cos-object") {
		return nil
	}
	var uniqueMatch *ReferenceMediaSlot
	for i := range slots {
		slotMatched := false
		for _, candidate := range slots[i].URLs {
			candNorm := NormalizeReferenceURLIdentity(candidate)
			if candNorm != "" && strings.HasPrefix(candNorm, norm) {
				slotMatched = true
				break
			}
		}
		if slotMatched {
			if uniqueMatch != nil {
				return nil
			}
			uniqueMatch = &slots[i]
		}
	}
	return uniqueMatch
}

func isManagedStorageURL(rawURL string) bool {
	lower := strings.ToLower(rawURL)
	for _, marker := range []string{
		".myqcloud.com/",
		".tencentcos.cn/",
		"images.beefapi.com/",
		"media.beeftv.app/",
		"/transient/image/",
		"/transient/video/",
		"x-amz-signature=",
		"x-amz-algorithm=",
		"q-signature=",
		"signature=",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	if u, err := url.Parse(strings.TrimRight(strings.TrimSpace(rawURL), ".,;:!?)…'\"`]> ")); err == nil {
		if workerDeliveryPathRe.MatchString(u.EscapedPath()) {
			return true
		}
	}
	return false
}

func referenceMediaSlotLabel(slot *ReferenceMediaSlot, zh bool) string {
	if slot == nil {
		return ""
	}
	if slot.Kind == "mask" {
		if zh {
			return "遮罩图（mask）"
		}
		return "Mask image"
	}
	return ReferenceAssetSlotLabel(slot.Kind, slot.Ordinal, zh)
}

func blamesMaskInput(lower string) bool {
	return strings.Contains(lower, "parameter `mask`") ||
		strings.Contains(lower, "parameter 'mask'") ||
		strings.Contains(lower, "parameter \"mask\"") ||
		strings.Contains(lower, "mask image")
}

func blamesImageReferenceInput(lower string) bool {
	for _, marker := range []string{
		"parameter `image`",
		"parameter 'image'",
		"parameter \"image\"",
		"parameter image ",
		"reference image",
		"reference video",
		"reference audio",
		"input image",
		"input_image",
		"timeout while downloading",
		"error while downloading",
		"failed to download image",
		"failed to download video",
		"failed to download audio",
		"failed to download media",
		"downloadfailed",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// ReferenceDownloadClassification is the single shared classification of an
// upstream error's download/URL signals across retry and error presentation.
type ReferenceDownloadClassification struct {
	NormalizedText         string
	EffectiveCode          string
	EmbeddedURLs           []string
	MatchedSlot            *ReferenceMediaSlot
	HasManagedURL          bool
	BlamesInputMedia       bool
	IsDownloadTimeout      bool
	IsDownloadFailure      bool
	IsUnreadableMediaFetch bool
}

// ClassifyUpstreamReferenceDownload unwraps optional JSON envelopes, extracts
// embedded URLs, matches 1-based input slots, and classifies input download
// timeouts vs non-timeout fetch failures from one canonical implementation.
func ClassifyUpstreamReferenceDownload(code, raw string, slots []ReferenceMediaSlot) ReferenceDownloadClassification {
	var out ReferenceDownloadClassification
	msg := strings.TrimSpace(raw)
	msg = statusCodeLeadPattern.ReplaceAllString(msg, "")
	effCode := strings.TrimSpace(code)
	if strings.HasPrefix(msg, "{") {
		unwrappedMsg, envCode, _ := unwrapUpstreamErrorEnvelope(msg)
		if unwrappedMsg != "" {
			msg = unwrappedMsg
		}
		if effCode == "" && envCode != "" {
			effCode = envCode
		}
	}
	msg = strings.TrimSpace(StripUpstreamRequestID(msg))
	if msg == "" {
		return out
	}

	normalized := pollReasonEscapedSlash.Replace(msg)
	out.NormalizedText = normalized
	out.EffectiveCode = effCode
	out.EmbeddedURLs = embeddedHTTPURLPattern.FindAllString(normalized, -1)
	for _, u := range out.EmbeddedURLs {
		if isManagedStorageURL(u) {
			out.HasManagedURL = true
		}
		if out.MatchedSlot == nil && len(slots) > 0 {
			out.MatchedSlot = matchSlotByEmbeddedURL(slots, u)
		}
	}

	lower := strings.ToLower(normalized)
	lowerCode := strings.ToLower(effCode)
	out.IsUnreadableMediaFetch = !blamesOutputDelivery(lower) &&
		strings.Contains(lower, "could not be read or decoded") &&
		strings.Contains(lower, "url is accessible")
	out.BlamesInputMedia = !blamesOutputDelivery(lower) && (blamesImageReferenceInput(lower) || blamesMaskInput(lower) || strings.Contains(lowerCode, "downloadfailed") || out.IsUnreadableMediaFetch)

	if out.MatchedSlot == nil && len(slots) > 0 && len(out.EmbeddedURLs) == 0 {
		var imageSlots, maskSlots []ReferenceMediaSlot
		for _, s := range slots {
			if s.Kind == "mask" {
				maskSlots = append(maskSlots, s)
			} else {
				imageSlots = append(imageSlots, s)
			}
		}
		if blamesMaskInput(lower) && len(maskSlots) == 1 {
			out.MatchedSlot = &maskSlots[0]
		} else if blamesImageReferenceInput(lower) && len(imageSlots) == 1 && len(maskSlots) == 0 {
			out.MatchedSlot = &imageSlots[0]
		}
	}

	if blamesOutputDelivery(lower) {
		return out
	}
	if HasExplicitImageConstraintError(normalized) {
		return out
	}
	hasDownloadSignal := strings.Contains(lower, "failed to download") ||
		strings.Contains(lower, "download failed") ||
		strings.Contains(lower, "downloadfailed") ||
		strings.Contains(lowerCode, "downloadfailed") ||
		strings.Contains(lower, "error while downloading") ||
		strings.Contains(lower, "error downloading") ||
		strings.Contains(lower, "unable to download") ||
		strings.Contains(lower, "could not download")
	out.IsDownloadTimeout = strings.Contains(lower, "timeout while downloading") ||
		(hasDownloadSignal && (strings.Contains(lower, "timeout") ||
			strings.Contains(lower, "timed out") ||
			strings.Contains(lower, "deadline exceeded") ||
			strings.Contains(lower, "connection reset") ||
			strings.Contains(lower, "unexpected eof") ||
			strings.Contains(lower, " eof")))
	out.IsDownloadFailure = !out.IsDownloadTimeout && hasDownloadSignal
	return out
}

// FormatUpstreamImageReferenceError translates upstream 4xx reference-media
// rejections into localized, URL-redacted messages attributed to the exact
// 1-based input slot (@图片N / mask) whenever determinable.
func FormatUpstreamImageReferenceError(code, raw string, slots []ReferenceMediaSlot, zh bool) (string, string, bool) {
	cls := ClassifyUpstreamReferenceDownload(code, raw, slots)
	if cls.NormalizedText == "" {
		return "", "", false
	}
	normalized := cls.NormalizedText
	lower := strings.ToLower(normalized)
	matchedSlot := cls.MatchedSlot
	label := referenceMediaSlotLabel(matchedSlot, zh)

	if cls.IsDownloadTimeout {
		if label != "" {
			if zh {
				return fmt.Sprintf("%s上游拉取超时，本次未扣费，请直接重试", label), "media_download_timeout", true
			}
			return fmt.Sprintf("%s timed out while upstream was downloading it; no charge was incurred, please retry", label), "media_download_timeout", true
		}
		if zh {
			return "上游拉取参考素材超时，本次未扣费，请直接重试", "media_download_timeout", true
		}
		return "Upstream timed out while downloading reference media; no charge was incurred, please retry", "media_download_timeout", true
	}

	if cls.IsDownloadFailure {
		if label != "" {
			if zh {
				return fmt.Sprintf("%s无法被上游读取或链接已失效，本次未扣费，请重新上传该图片后重试", label), "media_download_failed", true
			}
			return fmt.Sprintf("%s could not be fetched by upstream or its link expired; no charge was incurred, please re-upload and retry", label), "media_download_failed", true
		}
		if zh {
			return "参考图片无法被上游读取或链接已失效，本次未扣费，请重新上传后重试", "media_download_failed", true
		}
		return "Reference image could not be fetched by upstream or its link expired; no charge was incurred, please re-upload and retry", "media_download_failed", true
	}

	if imgMsg, imgCode, ok := NormalizeImageConstraintUpstreamError(normalized, cls.EffectiveCode, label, zh); ok {
		return imgMsg, imgCode, true
	}

	if matchedSlot != nil {
		if policyMsg, policyCode, ok := TranslateUpstreamMediaPolicyErrorWithCode(cls.EffectiveCode, normalized, zh); ok {
			if label != "" && !strings.Contains(policyMsg, "@图片") && !strings.Contains(strings.ToLower(policyMsg), "@image") && !strings.Contains(strings.ToLower(policyMsg), "mask") {
				if zh {
					return fmt.Sprintf("%s未通过审核：%s", label, policyMsg), policyCode, true
				}
				return fmt.Sprintf("%s: %s", label, policyMsg), policyCode, true
			}
			return policyMsg, policyCode, true
		}
		if dim := refDimensionRangePattern.FindStringSubmatch(normalized); dim != nil {
			actual := strings.ReplaceAll(strings.TrimSpace(dim[4]), "x", "×")
			dimWordZh, dimWordEn := "宽度", "width"
			if strings.EqualFold(dim[1], "height") {
				dimWordZh, dimWordEn = "高度", "height"
			}
			if zh {
				if actual != "" {
					return fmt.Sprintf("%s%s不符合要求（当前为 %s 像素，%s需在 %s–%s 像素之间），本次未扣费，请调整图片尺寸后重试", label, dimWordZh, actual, dimWordZh, dim[2], dim[3]), "InvalidParameter", true
				}
				return fmt.Sprintf("%s%s不符合要求（需在 %s–%s 像素之间），本次未扣费，请调整图片尺寸后重试", label, dimWordZh, dim[2], dim[3]), "InvalidParameter", true
			}
			return fmt.Sprintf("%s %s must be between %s px and %s px; no charge was incurred, please resize and retry", label, dimWordEn, dim[2], dim[3]), "InvalidParameter", true
		}
		if ratio := refAspectRatioRangePattern.FindStringSubmatch(normalized); ratio != nil {
			actual := strings.ReplaceAll(strings.TrimSpace(ratio[3]), "x", "×")
			if zh {
				if actual != "" {
					return fmt.Sprintf("%s宽高比不符合要求（当前为 %s 像素，宽高比需在 %s–%s 之间），本次未扣费，请裁剪或更换该图片后重试", label, actual, ratio[1], ratio[2]), "InvalidParameter", true
				}
				return fmt.Sprintf("%s宽高比不符合要求（需在 %s–%s 之间），本次未扣费，请裁剪或更换该图片后重试", label, ratio[1], ratio[2]), "InvalidParameter", true
			}
			return fmt.Sprintf("%s aspect ratio must be between %s and %s; no charge was incurred, please crop or replace it and retry", label, ratio[1], ratio[2]), "InvalidParameter", true
		}
		if strings.Contains(lower, "unsupported image") || strings.Contains(lower, "unsupported media format") ||
			strings.Contains(lower, "corrupted") || strings.Contains(lower, "cannot decode") ||
			strings.Contains(lower, "failed to decode") || strings.Contains(lower, "invalid image format") ||
			strings.Contains(lower, "format not supported") {
			if zh {
				return fmt.Sprintf("%s格式不受支持或图片文件已损坏，本次未扣费，请重新导出（推荐 PNG/JPG/WebP）后重试", label), "InvalidParameter", true
			}
			return fmt.Sprintf("%s has an unsupported format or corrupted image data; no charge was incurred, please re-export as PNG/JPG/WebP and retry", label), "InvalidParameter", true
		}
	}

	// Never leak embedded URLs on any matched slot, managed storage link, or
	// input-media parameter error (even when R2 uses a custom delivery domain).
	if len(cls.EmbeddedURLs) > 0 && (matchedSlot != nil || cls.HasManagedURL || cls.BlamesInputMedia) {
		cleaned := urlClauseNoisePattern.ReplaceAllString(normalized, "")
		cleaned = SanitizePollFailureReason(cleaned)
		cleaned = strings.TrimSpace(strings.TrimRight(cleaned, ":：,;.- "))
		if cleaned == "" {
			if label != "" {
				if zh {
					return fmt.Sprintf("%s参数校验未通过，本次未扣费，请检查该图片后重试", label), cls.EffectiveCode, true
				}
				return fmt.Sprintf("%s failed upstream validation; no charge was incurred", label), cls.EffectiveCode, true
			}
			if zh {
				return "参考图片参数校验未通过，本次未扣费，请检查图片后重试", cls.EffectiveCode, true
			}
			return "Reference image failed upstream validation; no charge was incurred", cls.EffectiveCode, true
		}
		if label != "" && !strings.Contains(cleaned, label) {
			if zh {
				return fmt.Sprintf("%s：%s", label, cleaned), cls.EffectiveCode, true
			}
			return fmt.Sprintf("%s: %s", label, cleaned), cls.EffectiveCode, true
		}
		return cleaned, cls.EffectiveCode, true
	}

	return "", "", false
}
