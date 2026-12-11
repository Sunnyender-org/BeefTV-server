package relay

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const referenceReserveProbeTimeout = 5 * time.Second

func validateSeedanceReferenceVideos(c *gin.Context, info *relaycommon.RelayInfo) error {
	spec, ok := relaycommon.RequestVideoCapability(c, info)
	if !ok || spec.Payload != "seedance" || spec.Videos.Max == 0 {
		return nil
	}
	maxSeconds := seedanceReferenceAudioMax(info.OriginModelName, info.UpstreamModelName, spec.ID)
	if maxSeconds == 0 {
		return nil
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return err
	}
	_ = relaycommon.NormalizeSeedanceOperation(spec, raw)
	eff, err := relaycommon.ParseSeedanceEffective(raw)
	if err != nil {
		return err
	}
	taskType := ""
	if eff.OmniReferenceTaskType != nil {
		taskType = *eff.OmniReferenceTaskType
	}
	c.Set("seedance_material_conversion", false)
	if relaycommon.IsBytePlusArkBaseURL(info.ChannelBaseUrl) {
		c.Set("seedance_material_conversion", true)
	}
	if u, err := url.Parse(info.ChannelBaseUrl); err == nil {
		switch strings.ToLower(u.Hostname()) {
		case "whatstoken.ai", "www.whatstoken.ai", "ark.cn-beijing.volces.com", "ark.cn-shanghai.volces.com":
			c.Set("seedance_material_conversion", true)
		}
	}
	loader := service.LoadSeedanceVideoMetadata
	if c.GetString(service.MediaTaskTypeContextKey) == "video" {
		loader = service.LoadManagedReferenceVideo
	}
	minPixels, maxPixels := relaycommon.SeedanceReferenceVideoPixelBounds(info.OriginModelName, info.UpstreamModelName, c.GetBool("seedance_material_conversion"))
	return validateMeasuredSeedanceVideosWithBounds(c, spec, eff.Items, taskType, maxSeconds, minPixels, maxPixels, loader)
}

func validateMeasuredSeedanceVideos(c *gin.Context, spec ratio_setting.VideoModelSpec, items []map[string]any, maxSeconds float64, load func(context.Context, string) (service.ReferenceVideoMetadata, error)) error {
	return validateMeasuredSeedanceVideosForTask(c, spec, items, "", maxSeconds, load)
}

func validateMeasuredSeedanceVideosForTask(c *gin.Context, spec ratio_setting.VideoModelSpec, items []map[string]any, taskType string, maxSeconds float64, load func(context.Context, string) (service.ReferenceVideoMetadata, error)) error {
	minPixels, maxPixels := relaycommon.SeedanceReferenceVideoPixelBounds(spec.ID, "", c.GetBool("seedance_material_conversion"))
	return validateMeasuredSeedanceVideosWithBounds(c, spec, items, taskType, maxSeconds, minPixels, maxPixels, load)
}

func validateMeasuredSeedanceVideosWithBounds(c *gin.Context, spec ratio_setting.VideoModelSpec, items []map[string]any, taskType string, maxSeconds float64, minimumPixels, maximumPixels int64, load func(context.Context, string) (service.ReferenceVideoMetadata, error)) error {
	ctx, cancel := context.WithTimeout(c.Request.Context(), service.ReferenceAudioProbeTimeout)
	defer cancel()
	cache, _ := c.Get("measured_reference_video_metadata")
	measured, _ := cache.(map[string]service.ReferenceVideoMetadata)
	if measured == nil {
		measured = map[string]service.ReferenceVideoMetadata{}
		c.Set("measured_reference_video_metadata", measured)
	}
	count, total := 0, 0.0
	for _, item := range items {
		if item["type"] != "video_url" {
			continue
		}
		count++
		media, _ := item["video_url"].(map[string]any)
		rawURL, _ := media["url"].(string)
		rawURL = strings.TrimSpace(rawURL)
		// Opaque provider-owned assets cannot be inspected by this gateway.
		if seedanceAudioAssetID.MatchString(rawURL) {
			continue
		}
		value, found := measured[rawURL]
		if !found {
			var err error
			value, err = load(ctx, rawURL)
			if err != nil {
				return fmt.Errorf("第 %d 个参考视频：%w", count, err)
			}
			measured[rawURL] = value
		}
		label := fmt.Sprintf("第 %d 个参考视频", count)
		if value.Width <= 0 || value.Height <= 0 {
			return fmt.Errorf("%s尺寸无法读取，请重新导入素材后再提交", label)
		}
		if value.Width < 300 || value.Width > 6000 || value.Height < 300 || value.Height > 6000 {
			return fmt.Errorf("%s尺寸为 %d×%d，需要宽高均在 300–6000 像素之间；请调整尺寸后再提交", label, value.Width, value.Height)
		}
		aspect := float64(value.Width) / float64(value.Height)
		if aspect < 0.4 || aspect > 2.5 {
			return fmt.Errorf("%s宽高比为 %.3f，需要 0.4–2.5；请调整尺寸后再提交", label, aspect)
		}
		pixels := int64(value.Width) * int64(value.Height)
		if pixels < minimumPixels || pixels > maximumPixels {
			return fmt.Errorf("%s像素总量为 %d（%d×%d），需要 %d–%d 像素；请换用更高分辨率的原视频或调整尺寸后再提交，修改生成分辨率不会改变参考视频", label, pixels, value.Width, value.Height, minimumPixels, maximumPixels)
		}
		if value.SizeBytes > service.SeedanceReferenceVideoMaxBytes {
			return fmt.Errorf("%s文件不能超过 200MB", label)
		}
		// Both native Ark and WhatsToken document the 24–60 FPS contract.
		// Unknown custom providers keep their existing validation behavior.
		if c.GetBool("seedance_material_conversion") && (value.FrameRate <= 0 || math.IsNaN(value.FrameRate) || math.IsInf(value.FrameRate, 0)) {
			return fmt.Errorf("%s帧率无法读取，请重新导出 MP4/MOV 后上传", label)
		}
		if c.GetBool("seedance_material_conversion") && value.FrameRate > 0 && (value.FrameRate < 24-1e-6 || value.FrameRate > 60+1e-6) {
			return fmt.Errorf("%s平均帧率为 %.3f FPS，需要 24–60 FPS；请将参考视频重新导出为 24–60 FPS 后再提交", label, value.FrameRate)
		}
		duration := value.DurationSeconds
		if taskType == "edit" {
			editMax := math.Min(maxSeconds, 30)
			if math.IsNaN(duration) || math.IsInf(duration, 0) || duration < 4 || duration > editMax+1e-6 {
				return fmt.Errorf("%s时长为 %.3f 秒，视频编辑需要 4–%.0f 秒；请裁剪或更换素材后再提交", label, duration, editMax)
			}
		} else if math.IsNaN(duration) || math.IsInf(duration, 0) || duration < 2 || duration > maxSeconds+1e-6 {
			return fmt.Errorf("%s时长为 %.3f 秒，需要 2–%.0f 秒；请裁剪或更换素材后再提交", label, duration, maxSeconds)
		}
		total += duration
	}
	maxTotal := maxSeconds
	if spec.Videos.MaxTotalSeconds > 0 {
		maxTotal = math.Min(maxTotal, spec.Videos.MaxTotalSeconds)
	}
	if total > maxTotal+1e-6 {
		return fmt.Errorf("参考视频总时长为 %.3f 秒，当前模型最多支持 %.0f 秒；请裁剪或减少参考视频后再提交", total, maxTotal)
	}
	return nil
}

// measureManagedReferenceVideosForReserve probes managed Guangzhou COS transient
// reference video durations through the local intranet reference-validator so
// reservation estimates reflect actual reference video duration instead of
// worst-case model ceilings. External third-party URLs are skipped with zero
// network I/O, and validator failures fall back cleanly to conservative ceilings.
func measureManagedReferenceVideosForReserve(c *gin.Context, urls []string) {
	if c == nil || len(urls) == 0 {
		return
	}
	managedURLs := make([]string, 0, len(urls))
	for _, rawURL := range urls {
		u := strings.TrimSpace(rawURL)
		if u == "" || !service.CanInspectManagedReferenceVideo(u) {
			continue
		}
		managedURLs = append(managedURLs, u)
	}
	measureManagedReferenceVideosWithLoader(c, managedURLs, service.LoadManagedReferenceVideoForReserve)
}

func measureManagedReferenceVideosWithLoader(c *gin.Context, urls []string, load func(context.Context, string) (service.ReferenceVideoMetadata, error)) {
	if c == nil || len(urls) == 0 || load == nil {
		return
	}
	baseCtx := context.Background()
	if c.Request != nil {
		baseCtx = c.Request.Context()
	}

	cache, _ := c.Get("measured_reference_video_metadata")
	measured, _ := cache.(map[string]service.ReferenceVideoMetadata)
	if measured == nil {
		measured = map[string]service.ReferenceVideoMetadata{}
		c.Set("measured_reference_video_metadata", measured)
	}
	attemptedRaw, _ := c.Get("reserve_reference_video_probe_attempted")
	attempted, _ := attemptedRaw.(map[string]struct{})
	if attempted == nil {
		attempted = map[string]struct{}{}
		c.Set("reserve_reference_video_probe_attempted", attempted)
	}

	for _, rawURL := range urls {
		u := strings.TrimSpace(rawURL)
		if u == "" {
			continue
		}
		if _, found := measured[u]; found {
			continue
		}
		if _, tried := attempted[u]; tried {
			continue
		}
		attempted[u] = struct{}{}
		ctx, cancel := context.WithTimeout(baseCtx, referenceReserveProbeTimeout)
		meta, probeErr := load(ctx, u)
		cancel()
		if probeErr != nil {
			logger.LogWarn(c, fmt.Sprintf("reserve reference video probe fallback: %v", probeErr))
			continue
		}
		if !math.IsNaN(meta.DurationSeconds) && !math.IsInf(meta.DurationSeconds, 0) && meta.DurationSeconds > 0 {
			measured[u] = meta
		}
	}
}
