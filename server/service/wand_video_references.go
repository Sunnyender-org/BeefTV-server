package service

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"math"
	"strings"

	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// Validate the supplier's stricter media limits before a paid create. Measured
// input seconds belong to the customer billing snapshot, never VOD's minimums.
func WandVideoReferenceBilling(c *gin.Context, version string, refs []map[string]string) (*rc.WandVideoBilling, error) {
	return wandVideoReferenceBilling(c, version, refs, false)
}

// WandEditVideoReferenceBilling checks codec, dimensions, frame rate, and byte
// limits while leaving per-video and aggregate duration bounds to
// ValidateWandEditVideoDuration so <2s and >30s edit clips stay on the route
// and return actionable edit-duration copy instead of skipping the channel.
func WandEditVideoReferenceBilling(c *gin.Context, version string, refs []map[string]string) (*rc.WandVideoBilling, error) {
	return wandVideoReferenceBilling(c, version, refs, true)
}

func wandVideoReferenceBilling(c *gin.Context, version string, refs []map[string]string, deferVideoDuration bool) (*rc.WandVideoBilling, error) {
	if c == nil || c.Request == nil {
		return nil, fmt.Errorf("video references require a request context")
	}
	maxSeconds, maxBytes, minDimension, maxDimension := 15.0, int64(50<<20), 300, 6000
	maxImages, maxVideos, maxAudios, maxFiles := 9, 3, 3, 12
	allowAudioOnly := false
	var minPixels, maxPixels int64 = 409600, 8295044
	minSeconds := 2.0
	if limits, ok := rc.WandSeedanceLimitsForVersion(version); ok {
		if limits.MaxInputVideoSeconds > 0 {
			maxSeconds = float64(limits.MaxInputVideoSeconds)
		} else {
			maxSeconds = float64(limits.MaxSeconds)
		}
		if limits.MinSeconds > 0 {
			minSeconds = float64(limits.MinSeconds)
		}
		if limits.MinDimension > 0 {
			minDimension = limits.MinDimension
		}
		if limits.MaxDimension > 0 {
			maxDimension = limits.MaxDimension
		}
		maxBytes = limits.MaxVideoBytes
		maxImages, maxVideos, maxAudios, maxFiles = limits.MaxImages, limits.MaxVideos, limits.MaxAudios, limits.MaxFiles
		allowAudioOnly = limits.AllowAudioOnly
		minPixels, maxPixels = limits.MinVideoPixels, limits.MaxVideoPixels
	} else if version == "1.0-lite" {
		minDimension, maxDimension = 256, 5760
	} else {
		return nil, fmt.Errorf("unsupported video route")
	}
	counts := map[string]int{}
	for _, ref := range refs {
		counts[ref["Category"]]++
	}
	if counts["Image"] > maxImages || counts["Video"] > maxVideos || counts["Audio"] > maxAudios || len(refs) > maxFiles || (!allowAudioOnly && counts["Audio"] > 0 && counts["Image"]+counts["Video"] == 0) {
		return nil, fmt.Errorf("reference media exceeds this video route's limits")
	}
	facts := map[string]ReferenceVideoMetadata{}
	if cached, ok := c.Get("measured_reference_video_metadata"); ok {
		facts, _ = cached.(map[string]ReferenceVideoMetadata)
	}
	if facts == nil {
		facts = map[string]ReferenceVideoMetadata{}
	}
	c.Set("measured_reference_video_metadata", facts)
	audioFacts := map[string]ReferenceAudio{}
	audioCacheKey := "measured_reference_audio"
	if version == "1.0-lite" {
		audioCacheKey = "fal_h3_audio"
	}
	if cached, ok := c.Get(audioCacheKey); ok {
		audioFacts, _ = cached.(map[string]ReferenceAudio)
	}
	if audioFacts == nil {
		audioFacts = map[string]ReferenceAudio{}
	}
	c.Set(audioCacheKey, audioFacts)
	billing := &rc.WandVideoBilling{Version: version}
	images, audios, audioSeconds := 0, 0, 0.0
	for _, ref := range refs {
		source := ref["Url"]
		switch ref["Category"] {
		case "Image":
			if strings.HasPrefix(source, "data:") {
				if _, _, err := ValidateInlineReferenceImage(source); err != nil {
					return nil, fmt.Errorf("invalid inline reference image")
				}
			}
			images++
		case "Video":
			m, ok := facts[source]
			if !ok {
				var err error
				if c.GetString(MediaTaskTypeContextKey) == "video" {
					m, err = LoadManagedReferenceVideo(c.Request.Context(), source)
				} else if version == "1.0-lite" {
					// H3's canonical builder needs the same complete MP4 bytes.
					// Share its existing cache instead of probing a second source.
					cache, _ := c.Get("fal_h3_videos")
					videos, _ := cache.(map[string]ReferenceVideo)
					if videos == nil {
						videos = map[string]ReferenceVideo{}
						c.Set("fal_h3_videos", videos)
					}
					v, found := videos[source]
					if !found {
						if encoded, inline := strings.CutPrefix(source, "data:video/mp4;base64,"); inline {
							if len(encoded) > base64.StdEncoding.EncodedLen(50<<20) {
								return nil, fmt.Errorf("reference video exceeds its size limit")
							}
							data, decodeErr := base64.StdEncoding.DecodeString(encoded)
							if decodeErr != nil {
								return nil, fmt.Errorf("invalid reference video")
							}
							v, err = MeasureReferenceVideo(c.Request.Context(), data)
						} else {
							v, err = LoadReferenceVideo(c.Request.Context(), source)
						}
						if err == nil {
							videos[source] = v
						}
					}
					if err == nil {
						if len(v.Data) > 0 {
							m, err = measureSeedanceVideoMetadata(bytes.NewReader(v.Data), int64(len(v.Data)))
						} else {
							m, err = LoadSeedanceVideoMetadata(c.Request.Context(), source)
						}
					}
				} else {
					m, err = LoadSeedanceVideoMetadata(c.Request.Context(), source)
				}
				if err != nil {
					return nil, fmt.Errorf("reference video cannot be validated")
				}
				facts[source] = m
			}
			if math.IsNaN(m.DurationSeconds) || math.IsInf(m.DurationSeconds, 0) || m.DurationSeconds <= 0 ||
				(!deferVideoDuration && (m.DurationSeconds < minSeconds || m.DurationSeconds > maxSeconds)) || m.SizeBytes > maxBytes ||
				m.Width < minDimension || m.Height < minDimension || m.Width > maxDimension || m.Height > maxDimension ||
				float64(m.Width)/float64(m.Height) < .4 || float64(m.Width)/float64(m.Height) > 2.5 ||
				(m.VideoCodec != "avc1" && m.VideoCodec != "avc3" && m.VideoCodec != "hvc1" && m.VideoCodec != "hev1") {
				return nil, fmt.Errorf("reference video requires another compatible route")
			}
			pixels := int64(m.Width) * int64(m.Height)
			if version != "1.0-lite" && (m.FrameRate < 23.5 || m.FrameRate > 60 || pixels < minPixels || pixels > maxPixels) {
				return nil, fmt.Errorf("reference video dimensions or frame rate require another compatible route")
			}
			billing.InputVideoCount++
			billing.InputVideoSeconds += m.DurationSeconds
		case "Audio":
			a, ok := audioFacts[source]
			if !ok {
				var err error
				if c.GetString(MediaTaskTypeContextKey) == "video" {
					a, err = LoadManagedReferenceAudio(c.Request.Context(), source)
				} else {
					a, err = LoadReferenceAudio(c.Request.Context(), source)
				}
				if err != nil {
					return nil, fmt.Errorf("reference audio cannot be validated")
				}
				audioFacts[source] = a
			}
			if (a.Format != ".wav" && a.Format != ".mp3") || math.IsNaN(a.DurationSeconds) || math.IsInf(a.DurationSeconds, 0) || a.DurationSeconds < 2 || a.DurationSeconds > maxSeconds || a.SizeBytes > 15<<20 {
				return nil, fmt.Errorf("reference audio requires another compatible route")
			}
			audios++
			audioSeconds += a.DurationSeconds
		default:
			return nil, fmt.Errorf("unsupported reference category")
		}
		if strings.HasPrefix(source, "asset://") {
			return nil, fmt.Errorf("provider-owned references cannot move between routes")
		}
	}
	if images > maxImages || billing.InputVideoCount > maxVideos || audios > maxAudios || len(refs) > maxFiles ||
		(!deferVideoDuration && billing.InputVideoSeconds > maxSeconds) || audioSeconds > maxSeconds || (!allowAudioOnly && audios > 0 && images+billing.InputVideoCount == 0) {
		return nil, fmt.Errorf("reference media exceeds this video route's limits")
	}
	return billing, nil
}

func ValidateWandEditVideoDuration(c *gin.Context, refs []map[string]string) error {
	return ValidateWandEditVideoDurationForVersion(c, "", refs)
}

func ValidateWandEditVideoDurationForVersion(c *gin.Context, version string, refs []map[string]string) error {
	minDur, maxDur := 4.0, 30.0
	if limits, ok := rc.WandSeedanceLimitsForVersion(version); ok && limits.MaxInputVideoSeconds > 0 {
		maxDur = float64(limits.MaxInputVideoSeconds)
		if limits.MinSeconds > 0 {
			minDur = float64(limits.MinSeconds)
		}
	}
	cached, _ := c.Get("measured_reference_video_metadata")
	facts, _ := cached.(map[string]ReferenceVideoMetadata)
	videos, total := 0, 0.0
	for _, ref := range refs {
		if ref["Category"] != "Video" {
			continue
		}
		videos++
		meta, ok := facts[ref["Url"]]
		if !ok || math.IsNaN(meta.DurationSeconds) || math.IsInf(meta.DurationSeconds, 0) || meta.DurationSeconds <= 0 {
			return fmt.Errorf("第 %d 个参考视频时长无法读取，请重新导入素材后再提交", videos)
		}
		if meta.DurationSeconds < minDur || meta.DurationSeconds > maxDur+1e-6 {
			return fmt.Errorf("第 %d 个参考视频时长为 %.3f 秒，视频编辑需要 %.0f–%.0f 秒；请裁剪或更换素材后再提交", videos, meta.DurationSeconds, minDur, maxDur)
		}
		total += meta.DurationSeconds
	}
	if videos == 0 {
		return fmt.Errorf("edit requires a reference video, ratio adaptive, and duration -1")
	}
	if total > maxDur+1e-6 {
		return fmt.Errorf("参考视频总时长为 %.3f 秒，当前模型最多支持 %.0f 秒；请裁剪或减少参考视频后再提交", total, maxDur)
	}
	return nil
}
