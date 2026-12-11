package doubao

import (
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// EstimatePreConsumedQuota estimates a reservation, NEVER a settlement multiplier.
// Final billing continues to use provider usage and the frozen unit prices.
func (a *TaskAdaptor) EstimatePreConsumedQuota(c *gin.Context, info *relaycommon.RelayInfo) (int, error) {
	if info.PriceData.UsePrice {
		return info.PriceData.Quota, nil
	}
	spec, configured := relaycommon.RequestVideoCapability(c, info)
	name := a.billedModelName(nil, c, info)
	// Earlier Seedance models and unrelated token models keep their own policy.
	if !(configured && spec.Family == "seedance") && len(ratio_setting.SeedancePriceTiers(name)) == 0 {
		return info.PriceData.Quota, nil
	}
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return 0, err
	}
	body, err := a.convertToRequestPayload(c, info, &req)
	if err != nil {
		return 0, err
	}
	a.applyCatalogResolution(body, c, info)
	if err := a.catalogPayloadError(body, c, info); err != nil {
		return 0, err
	}
	referenceSeconds, err := wandReservationReferenceSeconds(c, info, body)
	if err != nil {
		return 0, err
	}
	isWAND := info.ChannelMeta != nil && info.ChannelType == constant.ChannelTypeTencent && info.WalletMarket == "enterprise"
	if referenceSeconds == nil && !isWAND {
		referenceSeconds = measuredSeedanceReferenceSeconds(c, body)
	}
	if body.DraftTaskID != "" && body.Duration == nil && c != nil {
		if originSec := c.GetInt("draft_origin_duration_seconds"); originSec > 0 {
			d := dto.IntValue(originSec)
			copyBody := *body
			copyBody.Duration = &d
			body = &copyBody
		}
	}
	tokens, err := seedanceReservationTokens(body, spec, name, referenceSeconds)
	if err != nil {
		return 0, err
	}
	quota := float64(tokens) * info.PriceData.ModelRatio * info.PriceData.GroupRatioInfo.GroupRatio
	for _, factor := range info.PriceData.OtherRatios {
		quota *= factor
	}
	if math.IsNaN(quota) || math.IsInf(quota, 0) || quota < 0 || quota >= float64(common.MaxQuota) {
		return 0, fmt.Errorf("video reservation exceeds the supported quota range")
	}
	return int(math.Ceil(quota)), nil
}

// Pixel tables: https://docs.byteplus.com/zh-CN/docs/modelark/2298881
// Token estimate: https://docs.byteplus.com/en/docs/ModelArk/1544106
// The published formula is pixels * (input + output seconds) * 24 / 1024.
// Reserve one additional frame and 5% headroom for encoding/rounding variance.
// The extra frame is a conservative allowance, not a provider billing contract.
func seedanceReservationTokens(body *requestPayload, spec ratio_setting.VideoModelSpec, name string, measuredReferenceSeconds *float64) (int, error) {
	maxSeconds := 15
	if strings.Contains(name, "2.5") || strings.Contains(name, "2-5") {
		maxSeconds = 30
	}
	if spec.Seconds != nil && spec.Seconds.Max > 0 {
		maxSeconds = spec.Seconds.Max
	}
	// Missing duration may mean automatic upstream. Do not assume a short default
	// unless it is the same explicit value present in the outgoing payload, or an
	// edit task whose input reference video duration was measured by the server.
	seconds := maxSeconds
	if body.Duration != nil && int(*body.Duration) > 0 {
		seconds = int(*body.Duration)
	} else if strings.EqualFold(strings.TrimSpace(body.OmniReferenceTaskType), "edit") &&
		measuredReferenceSeconds != nil && !math.IsNaN(*measuredReferenceSeconds) && !math.IsInf(*measuredReferenceSeconds, 0) && *measuredReferenceSeconds > 0 {
		seconds = int(math.Ceil(*measuredReferenceSeconds)) + 1
		if seconds < 4 {
			seconds = 4
		}
		if seconds > maxSeconds {
			seconds = maxSeconds
		}
	}
	frames := float64(seconds)*24 + 1
	if body.Frames != nil && int(*body.Frames) > 0 {
		frames = float64(*body.Frames) + 1
	}
	for _, item := range body.Content {
		if item.Type == "video_url" && item.VideoURL != nil && strings.TrimSpace(item.VideoURL.URL) != "" {
			// URLs and asset:// references have no trusted duration in this payload.
			// Reserve the model's aggregate input limit once, not once per reference.
			inputSeconds := float64(maxSeconds)
			if spec.Videos.MaxTotalSeconds > 0 {
				inputSeconds = spec.Videos.MaxTotalSeconds
			}
			if measuredReferenceSeconds != nil {
				inputSeconds = *measuredReferenceSeconds
			} else {
				inputSeconds = math.Max(4, inputSeconds)
			}
			frames += inputSeconds * 24
			break
		}
	}
	resolution := strings.ToLower(strings.TrimSpace(body.Resolution))
	if resolution == "" {
		resolution = "720p"
	}
	// Landscape/portrait share a pixel count. Adaptive selects the largest row.
	areas := map[string][]int{
		"480p":  {864 * 496, 752 * 560, 640 * 640, 992 * 432},
		"720p":  {1280 * 720, 1112 * 834, 960 * 960, 1470 * 630},
		"1080p": {1920 * 1080, 1664 * 1248, 1440 * 1440, 2206 * 946},
		// For 4k conservatively scale the 1080p pixel budget by four.
		// Third-party 2k is not an official Seedance size: budget the next known tier.
		"2k": {3840 * 2160, 3328 * 2496, 2880 * 2880, 4412 * 1892},
		"4k": {3840 * 2160, 3328 * 2496, 2880 * 2880, 4412 * 1892},
	}
	choices, ok := areas[resolution]
	if !ok {
		return 0, fmt.Errorf("video resolution has no reservation estimate")
	}
	area := 0
	switch body.Ratio {
	case "16:9", "9:16":
		area = choices[0]
	case "4:3", "3:4":
		area = choices[1]
	case "1:1":
		area = choices[2]
	case "21:9":
		area = choices[3]
	default:
		for _, candidate := range choices {
			area = max(area, candidate)
		}
	}
	return int(math.Ceil(float64(area) * frames / 1024 * 1.05)), nil
}

// WAND validation measures every input before reservation and freezes the same
// facts for final settlement. Only that server-owned snapshot can reduce the
// conservative reference budget; client JSON never supplies this context value.
func wandReservationReferenceSeconds(c *gin.Context, info *relaycommon.RelayInfo, body *requestPayload) (*float64, error) {
	if c == nil || info == nil || info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeTencent || info.WalletMarket != "enterprise" {
		return nil, nil
	}
	value, exists := c.Get("wand_video_billing")
	if !exists {
		return nil, nil
	}
	billing, ok := value.(*relaycommon.WandVideoBilling)
	count := 0
	for _, item := range body.Content {
		if item.Type == "video_url" && item.VideoURL != nil && strings.TrimSpace(item.VideoURL.URL) != "" {
			count++
		}
	}
	if !ok || billing == nil || !relaycommon.IsValidWandVideoVersionForModel(info.OriginModelName, billing.Version) {
		return nil, fmt.Errorf("video reservation is missing compatible measured reference facts")
	}
	limit := 15.0
	if relaycommon.IsWandSeedance25Version(billing.Version) {
		limit = 30
	}
	if billing.InputVideoCount != count ||
		math.IsNaN(billing.InputVideoSeconds) || math.IsInf(billing.InputVideoSeconds, 0) ||
		count == 0 && billing.InputVideoSeconds != 0 || count > 0 && (billing.InputVideoSeconds < float64(count)*2 || billing.InputVideoSeconds > limit) {
		return nil, fmt.Errorf("video reservation is missing compatible measured reference facts")
	}
	if count == 0 {
		return nil, nil
	}
	seconds := billing.InputVideoSeconds
	return &seconds, nil
}

// measuredSeedanceReferenceSeconds returns the sum of server-measured reference
// video durations cached during validateSeedanceReferenceVideos on non-WAND
// routes (e.g. BytePlus/Ark). Only immutable server-managed assets (signed COS
// transient uploads or inline data URIs) can tighten reservations; external
// third-party URLs, opaque asset:// IDs, or missing/invalid entries return nil
// so reservation falls back to the conservative model ceiling.
func measuredSeedanceReferenceSeconds(c *gin.Context, body *requestPayload) *float64 {
	if c == nil || body == nil {
		return nil
	}
	urls := make([]string, 0, len(body.Content))
	for _, item := range body.Content {
		if item.Type != "video_url" || item.VideoURL == nil {
			continue
		}
		urls = append(urls, strings.TrimSpace(item.VideoURL.URL))
	}
	cache, _ := c.Get("measured_reference_video_metadata")
	return service.SumMeasuredReferenceVideoSeconds(cache, urls)
}
