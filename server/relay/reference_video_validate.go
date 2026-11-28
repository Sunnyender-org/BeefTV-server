package relay

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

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
	return validateMeasuredSeedanceVideosForTask(c, spec, eff.Items, taskType, maxSeconds, loader)
}

func validateMeasuredSeedanceVideos(c *gin.Context, spec ratio_setting.VideoModelSpec, items []map[string]any, maxSeconds float64, load func(context.Context, string) (service.ReferenceVideoMetadata, error)) error {
	return validateMeasuredSeedanceVideosForTask(c, spec, items, "", maxSeconds, load)
}

func validateMeasuredSeedanceVideosForTask(c *gin.Context, spec ratio_setting.VideoModelSpec, items []map[string]any, taskType string, maxSeconds float64, load func(context.Context, string) (service.ReferenceVideoMetadata, error)) error {
	ctx, cancel := context.WithTimeout(c.Request.Context(), service.ReferenceAudioProbeTimeout)
	defer cancel()
	cache, _ := c.Get("measured_reference_video_metadata")
	measured, _ := cache.(map[string]service.ReferenceVideoMetadata)
	if measured == nil {
		measured = map[string]service.ReferenceVideoMetadata{}
		c.Set("measured_reference_video_metadata", measured)
	}
	minimumPixels := int64(409600)
	if c.GetBool("seedance_material_conversion") {
		minimumPixels = 407696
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
		if pixels < minimumPixels || pixels > 8295044 {
			return fmt.Errorf("%s像素总量为 %d（%d×%d），需要 %d–8295044 像素；请换用更高分辨率的原视频或调整尺寸后再提交，修改生成分辨率不会改变参考视频", label, pixels, value.Width, value.Height, minimumPixels)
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
