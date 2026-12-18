package ali

import (
	"context"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"net/url"
	"strconv"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// ValidateWan3ReferenceVideos enforces the Wan 3.0 reference video byte ceiling
// for BeefAPI-owned transient video URLs so a >200 MiB purpose=media_tool upload
// cannot bypass the 100 MiB Wan 3.0 generative bound on either Ali or VOD paths.
func ValidateWan3ReferenceVideos(ctx context.Context, plan *AliVideoRequest) error {
	if plan == nil {
		return nil
	}
	for _, media := range plan.Input.Media {
		if media.Type != "reference_video" {
			continue
		}
		if err := service.ValidateOwnedReferenceVideoMaxBytes(ctx, media.URL, ratio_setting.Wan3MaxVideoBytes); err != nil {
			return err
		}
	}
	return nil
}

type AliVideoMedia struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// Wan3TaskAction maps normalized Wan 3.0 media to the console task action so
// reference-video/audio/image jobs display as reference generation rather than
// image-to-video.
func Wan3TaskAction(plan *AliVideoRequest) string {
	if plan == nil || len(plan.Input.Media) == 0 {
		return constant.TaskActionText2Video
	}
	items := make([]model.VideoActionMedia, 0, len(plan.Input.Media))
	for _, media := range plan.Input.Media {
		items = append(items, model.VideoActionMedia{Kind: media.Type, Role: media.Type})
	}
	return model.ClassifyVideoTaskAction(items, false)
}

// Wan3MediaKinds extracts the ordered media kind list matching Wan 3.0's
// 1-based input.media array so async media[N] errors attribute the exact slot.
func Wan3MediaKinds(plan *AliVideoRequest) []string {
	if plan == nil || len(plan.Input.Media) == 0 {
		return nil
	}
	kinds := make([]string, 0, len(plan.Input.Media))
	for _, media := range plan.Input.Media {
		switch media.Type {
		case "first_frame", "last_frame":
			kinds = append(kinds, media.Type)
		case "reference_image":
			kinds = append(kinds, "image")
		case "reference_video":
			kinds = append(kinds, "video")
		case "reference_audio":
			kinds = append(kinds, "audio")
		default:
			kinds = append(kinds, media.Type)
		}
	}
	return kinds
}

// BuildWan3Request shares the public Wan request contract with VOD without
// allowing a provider mapping or metadata to change the canonical model.
func BuildWan3Request(req relaycommon.TaskSubmitReq) (*AliVideoRequest, error) {
	req.Model = "wan3.0-video"
	return (&TaskAdaptor{}).convertToAliRequest(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}, req)
}

// ReferenceVideoURLs returns the normalized reference_video URLs for an Ali
// Wan 3.0 / HappyWan (or VOD Wan 3.0) submission using the same parser that
// builds the outgoing request.
func ReferenceVideoURLs(info *relaycommon.RelayInfo, req relaycommon.TaskSubmitReq) []string {
	if info == nil {
		return nil
	}
	var (
		aliReq *AliVideoRequest
		err    error
	)
	if info.ChannelMeta != nil && info.UpstreamModelName == "vod/Wan/3.0" {
		aliReq, err = BuildWan3Request(req)
	} else {
		aliReq, err = (&TaskAdaptor{}).convertToAliRequest(info, req)
	}
	if err != nil || aliReq == nil {
		return nil
	}
	urls := make([]string, 0, len(aliReq.Input.Media))
	for _, m := range aliReq.Input.Media {
		if m.Type == "reference_video" {
			if u := strings.TrimSpace(m.URL); u != "" {
				urls = append(urls, u)
			}
		}
	}
	return urls
}

// MeasuredReferenceVideoSeconds returns the total server-measured duration in
// seconds across all reference_video items in media using the request context's
// server-owned metadata cache. If any reference video is empty, unmeasured,
// invalid, or not an immutable managed asset, it returns nil so callers fall
// back to conservative worst-case ceilings.
func MeasuredReferenceVideoSeconds(c *gin.Context, media []AliVideoMedia) *float64 {
	if c == nil || len(media) == 0 {
		return nil
	}
	urls := make([]string, 0, len(media))
	for _, m := range media {
		if m.Type != "reference_video" {
			continue
		}
		urls = append(urls, strings.TrimSpace(m.URL))
	}
	raw, _ := c.Get("measured_reference_video_metadata")
	return service.SumMeasuredReferenceVideoSeconds(raw, urls)
}

// Wan 3 uses resolution and ratio; sending a Wan 2 size can select a different
// upstream default than the tier we reserved. Normalize the final merged body.
func normalizeWan3Request(body *AliVideoRequest, req relaycommon.TaskSubmitReq) error {
	p := body.Parameters
	if p == nil {
		return fmt.Errorf("wan3.0-video parameters are required")
	}
	if req.Duration < 0 || p.Duration < ratio_setting.Wan3MinDuration || p.Duration > ratio_setting.Wan3MaxDuration {
		return fmt.Errorf("wan3.0-video duration must be between %d and %d seconds", ratio_setting.Wan3MinDuration, ratio_setting.Wan3MaxDuration)
	}
	if p.Size != "" {
		sizes := map[string][2]string{
			"854*480": {"480P", "16:9"}, "480*854": {"480P", "9:16"},
			"832*480": {"480P", "16:9"}, "480*832": {"480P", "9:16"}, "624*624": {"480P", "1:1"},
			"1280*720": {"720P", "16:9"}, "720*1280": {"720P", "9:16"}, "960*960": {"720P", "1:1"},
			"1088*832": {"720P", "4:3"}, "832*1088": {"720P", "3:4"},
			"1920*1080": {"1080P", "16:9"}, "1080*1920": {"1080P", "9:16"}, "1440*1440": {"1080P", "1:1"},
			"1632*1248": {"1080P", "4:3"}, "1248*1632": {"1080P", "3:4"},
		}
		dims, ok := sizes[strings.ReplaceAll(strings.ToLower(p.Size), "x", "*")]
		if !ok {
			return fmt.Errorf("unsupported wan3.0-video size")
		}
		p.Resolution = dims[0]
		if p.Ratio == "" {
			p.Ratio = dims[1]
		}
		p.Size = ""
	}
	p.Resolution = strings.ToUpper(p.Resolution)
	if !strings.HasSuffix(p.Resolution, "P") {
		p.Resolution += "P"
	}
	if _, supported := ratio_setting.Wan3ResolutionRatio(p.Resolution); !supported {
		return fmt.Errorf("wan3.0-video supports 480p, 720p or 1080p")
	}
	if req.DynamicRange != nil && strings.TrimSpace(*req.DynamicRange) != "" {
		return fmt.Errorf("wan3.0-video does not support dynamic_range")
	}
	if strings.TrimSpace(p.DynamicRange) != "" {
		return fmt.Errorf("wan3.0-video does not support dynamic_range")
	}
	if req.Metadata != nil {
		if value, exists := req.Metadata["dynamic_range"]; exists && value != nil {
			if s, ok := value.(string); !ok || strings.TrimSpace(s) != "" {
				return fmt.Errorf("wan3.0-video does not support dynamic_range")
			}
		}
	}
	p.DynamicRange = ""
	if req.AspectRatio != nil {
		p.Ratio = *req.AspectRatio
	}
	if req.Ratio != nil {
		p.Ratio = *req.Ratio
	}
	if p.Ratio == "" {
		p.Ratio = ratio_setting.Wan3DefaultRatio
	}
	if !common.StringsContains(ratio_setting.Wan3Ratios(), p.Ratio) {
		return fmt.Errorf("unsupported wan3.0-video ratio")
	}
	counts, err := normalizeWan3Media(body, req)
	if err != nil {
		return err
	}
	if p.Audio == nil {
		defaultAudio := ratio_setting.Wan3DefaultAudio
		p.Audio = &defaultAudio
	}
	body.Input.Prompt = rewriteWan3ReferenceMentions(body.Input.Prompt, counts)
	return nil
}

func normalizeWan3Media(body *AliVideoRequest, req relaycommon.TaskSubmitReq) (map[string]int, error) {
	if len(req.Content) > 0 && string(req.Content) != "null" {
		var items []any
		if err := common.Unmarshal(req.Content, &items); err != nil {
			return nil, fmt.Errorf("invalid Wan 3 content")
		}
		raw := map[string]any{"content": items, "metadata": req.Metadata}
		if req.Operation != nil {
			raw["operation"] = *req.Operation
		}
		operation, err := relaycommon.VideoOperation(raw)
		if err != nil {
			return nil, err
		}
		switch operation {
		case "", "text_to_video", "image_to_video", "reference_to_video":
		default:
			return nil, fmt.Errorf("unsupported Wan 3 operation")
		}
		parsed, _, err := relaycommon.ParseVideoContent(raw)
		if err != nil {
			return nil, err
		}
		if len(req.Media) > 0 || len(body.Input.Media) > 0 || req.Image != "" || len(req.Images) > 0 || body.Input.ImgURL != "" || body.Input.FirstFrameURL != "" || body.Input.LastFrameURL != "" || body.Input.AudioURL != "" {
			return nil, fmt.Errorf("supply Wan 3 media once")
		}
		if operation == "text_to_video" && len(parsed) > 0 || operation != "" && operation != "text_to_video" && len(parsed) == 0 {
			return nil, fmt.Errorf("Wan 3 operation and references disagree")
		}
		for i, item := range parsed {
			role := item.Role
			if role == "" {
				role = "reference_" + strings.TrimSuffix(item.Kind, "_url")
			}
			if operation == "image_to_video" {
				if item.Kind != "image_url" || len(parsed) > 2 {
					return nil, fmt.Errorf("Wan 3 image_to_video accepts at most two frame images")
				}
				if role == "reference_image" || item.Role == "" {
					role = "first_frame"
					if i == 1 {
						role = "last_frame"
					}
				}
			}
			if operation == "reference_to_video" && (role == "first_frame" || role == "last_frame") {
				return nil, fmt.Errorf("Wan 3 reference mode cannot use frame roles")
			}
			body.Input.Media = append(body.Input.Media, AliVideoMedia{Type: role, URL: item.URL})
		}
	}
	if len(req.Media) > 0 && string(req.Media) != "null" {
		if len(body.Input.Media) > 0 {
			return nil, fmt.Errorf("supply media once")
		}
		if err := common.Unmarshal(req.Media, &body.Input.Media); err != nil {
			return nil, fmt.Errorf("invalid Wan 3 media")
		}
	}
	images := req.Images
	if len(images) == 0 && req.Image != "" {
		images = []string{req.Image}
	}
	if len(images) == 0 && body.Input.ImgURL != "" {
		images = []string{body.Input.ImgURL}
	}
	if len(images) > 0 {
		if len(body.Input.Media) > 0 {
			return nil, fmt.Errorf("do not mix images and media")
		}
		for i, u := range images {
			kind := "reference_image"
			if len(images) <= 2 {
				kind = "first_frame"
				if i == 1 {
					kind = "last_frame"
				}
			}
			body.Input.Media = append(body.Input.Media, AliVideoMedia{kind, u})
		}
	}
	if body.Input.FirstFrameURL != "" {
		body.Input.Media = append(body.Input.Media, AliVideoMedia{"first_frame", body.Input.FirstFrameURL})
	}
	if body.Input.LastFrameURL != "" {
		body.Input.Media = append(body.Input.Media, AliVideoMedia{"last_frame", body.Input.LastFrameURL})
	}
	if body.Input.AudioURL != "" {
		body.Input.Media = append(body.Input.Media, AliVideoMedia{"reference_audio", body.Input.AudioURL})
	}
	counts := map[string]int{}
	limits := ratio_setting.Wan3MediaLimits()
	for _, m := range body.Input.Media {
		max, ok := limits[m.Type]
		if !ok || m.URL == "" {
			return nil, fmt.Errorf("invalid Wan 3 media type or URL")
		}
		counts[m.Type]++
		if counts[m.Type] > max {
			return nil, fmt.Errorf("too many Wan 3 %s items", m.Type)
		}
		u, e := url.Parse(m.URL)
		if e != nil || !((u.Scheme == "https" || u.Scheme == "http") && u.Host != "" || u.Scheme == "data" && (m.Type == "first_frame" || m.Type == "last_frame" || m.Type == "reference_image")) {
			return nil, fmt.Errorf("unsupported Wan 3 media URL")
		}
	}
	if counts["last_frame"] > 0 && counts["first_frame"] == 0 {
		return nil, fmt.Errorf("last frame requires first frame")
	}
	if counts["first_frame"]+counts["last_frame"] > 0 && len(body.Input.Media) > counts["first_frame"]+counts["last_frame"] {
		return nil, fmt.Errorf("frame and reference modes cannot be mixed")
	}
	if counts["file"] > 0 && counts["link"] > 0 {
		return nil, fmt.Errorf("file and link cannot be mixed")
	}
	p := body.Parameters
	if req.Seed != nil {
		p.Seed = req.Seed
	}
	if req.Watermark != nil {
		p.Watermark = req.Watermark
	}
	if req.PromptExtend != nil {
		p.PromptExtend = req.PromptExtend
	}
	if req.Audio != nil && req.GenerateAudio == nil {
		p.Audio = req.Audio
	}
	if (counts["file"]+counts["link"] > 0) && p.PromptExtend != nil && !*p.PromptExtend {
		return nil, fmt.Errorf("file/link requires prompt_extend")
	}
	body.Input.ImgURL = ""
	body.Input.FirstFrameURL = ""
	body.Input.LastFrameURL = ""
	body.Input.AudioURL = ""
	return counts, nil
}

// Wan 3.0 (both DashScope and Tencent VOD §3.18.4) binds reference media by
// per-kind 1-based tokens ("图1".."图N", "视频1".."视频N", "音频1".."音频N") rather
// than downstream's canonical "@图片N" / "@视频N" / "@音频N" mentions.
func rewriteWan3ReferenceMentions(prompt string, counts map[string]int) string {
	imgMax, vidMax, audMax := counts["reference_image"], counts["reference_video"], counts["reference_audio"]
	if (imgMax == 0 && vidMax == 0 && audMax == 0) || !strings.Contains(prompt, "@") {
		return prompt
	}
	type rule struct {
		mention string
		target  string
		max     int
	}
	rules := []rule{
		{mention: "图片", target: "图", max: imgMax},
		{mention: "图", target: "图", max: imgMax},
		{mention: "视频", target: "视频", max: vidMax},
		{mention: "音频", target: "音频", max: audMax},
	}
	var out strings.Builder
	out.Grow(len(prompt))
	last := 0
	for i := 0; i < len(prompt); {
		if prompt[i] != '@' {
			i++
			continue
		}
		rest := prompt[i+1:]
		matched := false
		for _, r := range rules {
			if r.max <= 0 || !strings.HasPrefix(rest, r.mention) {
				continue
			}
			after := rest[len(r.mention):]
			digits := 0
			for digits < len(after) && after[digits] >= '0' && after[digits] <= '9' {
				digits++
			}
			if digits == 0 || after[0] == '0' {
				break
			}
			n, err := strconv.Atoi(after[:digits])
			if err != nil || n < 1 || n > r.max {
				break
			}
			out.WriteString(prompt[last:i])
			prefix := prompt[:i]
			if strings.HasSuffix(prefix, "参照"+r.target) || strings.HasSuffix(prefix, "参考"+r.target) {
				out.WriteString(after[:digits])
			} else {
				out.WriteString(r.target)
				out.WriteString(after[:digits])
			}
			i += 1 + len(r.mention) + digits
			last = i
			matched = true
			break
		}
		if !matched {
			i++
		}
	}
	if last == 0 {
		return prompt
	}
	out.WriteString(prompt[last:])
	return out.String()
}
