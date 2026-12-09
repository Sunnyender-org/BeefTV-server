package service

import (
	"errors"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const DirectVideoDeliveryHeader = constant.DirectVideoDeliveryHeader
const VideoDeliveryPreferenceDirect = constant.VideoDeliveryPreferenceDirect
const VideoDeliveryPreferenceManaged = constant.VideoDeliveryPreferenceManaged

// VideoSubmissionReleaseClaimKey signals VideoSubmissionGuard to release an
// unstarted managed submission claim (task_id == 0) on transient pre-dispatch
// 503 rejections such as media_delivery_unavailable so callers can safely retry
// with the same Idempotency-Key.
const VideoSubmissionReleaseClaimKey = "video_submission_release_claim"

func init() {
	model.DirectVideoURLValidator = IsDirectUpstreamVideoURL
}

// VideoDeliveryPreference reads and validates the optional X-Beeftv-Video-Delivery
// header on task creation requests. Omitted returns ("", nil) to preserve existing
// managed COS delivery. GET endpoints ignore this header so older desktop clients
// stay on managed COS delivery.
func VideoDeliveryPreference(c *gin.Context) (string, error) {
	if c == nil || c.Request == nil {
		return "", nil
	}
	values := c.Request.Header.Values(DirectVideoDeliveryHeader)
	if len(values) == 0 {
		return "", nil
	}
	if len(values) != 1 {
		return "", errors.New("X-Beeftv-Video-Delivery must be specified at most once")
	}
	switch strings.ToLower(strings.TrimSpace(values[0])) {
	case VideoDeliveryPreferenceDirect:
		return VideoDeliveryPreferenceDirect, nil
	case VideoDeliveryPreferenceManaged:
		return VideoDeliveryPreferenceManaged, nil
	default:
		return "", errors.New("unsupported X-Beeftv-Video-Delivery value; use direct or managed")
	}
}

// NormalizeVideoDeliveryOption validates an optional delivery mode string
// ("direct" or "managed") supplied via header or JSON options.delivery.
func NormalizeVideoDeliveryOption(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case VideoDeliveryPreferenceDirect:
		return VideoDeliveryPreferenceDirect, nil
	case VideoDeliveryPreferenceManaged:
		return VideoDeliveryPreferenceManaged, nil
	default:
		return "", errors.New("unsupported video delivery mode; use direct or managed")
	}
}

// DirectVideoDeliveryRequested reports whether the caller opted into direct
// upstream video URL delivery at task submission time.
func DirectVideoDeliveryRequested(c *gin.Context) bool {
	pref, err := VideoDeliveryPreference(c)
	return err == nil && pref == VideoDeliveryPreferenceDirect
}

// IsDirectVideoDeliverySupportedPlatform reports whether a task platform yields
// a single external upstream media URL that can safely bypass managed COS
// transfer. Multi-artifact or COS-owned platforms (MPS, Ark Seed Audio, Fal
// Upscale) always stay on managed delivery.
func IsDirectVideoDeliverySupportedPlatform(platform constant.TaskPlatform) bool {
	return constant.SupportsDirectMediaTaskPlatform(platform)
}

// ShouldUseDirectVideoDelivery resolves whether a video or managed audio task
// should skip COS output storage and deliver its validated upstream HTTPS URL.
// Explicit caller "managed" overrides channel-level "direct".
func ShouldUseDirectVideoDelivery(c *gin.Context, info *relaycommon.RelayInfo, platform constant.TaskPlatform) bool {
	if !IsDirectVideoDeliverySupportedPlatform(platform) {
		return false
	}
	pref, err := VideoDeliveryPreference(c)
	if err != nil || pref == VideoDeliveryPreferenceManaged {
		return false
	}
	if ChannelDirectMediaDeliveryEnabled(info) {
		return true
	}
	return pref == VideoDeliveryPreferenceDirect && IsDirectVideoDeliveryRoute(info)
}

// IsDirectVideoDeliveryModelName reports whether name belongs to a Seedance
// video family approved for opt-in official upstream URL delivery
// (seedance-2.0-fast and seedance-2.0-mini).
func IsDirectVideoDeliveryModelName(name string) bool {
	switch seedanceRouteFamily(strings.ToLower(strings.TrimSpace(name))) {
	case "seedance-2.0-fast", "seedance-2.0-mini":
		return true
	default:
		return false
	}
}

// IsDirectVideoDeliveryRoute reports whether the selected video route is an
// official Volcengine/BytePlus Ark channel serving an approved direct-delivery
// Seedance model (seedance-2.0-fast or seedance-2.0-mini).
func IsDirectVideoDeliveryRoute(info *relaycommon.RelayInfo) bool {
	if info == nil || info.ChannelMeta == nil {
		return false
	}
	if info.ChannelType != constant.ChannelTypeDoubaoVideo || !model.IsOfficialVolcengineOrBytePlusBaseURL(info.ChannelBaseUrl) {
		return false
	}
	origin := strings.ToLower(strings.TrimSpace(info.OriginModelName))
	if !IsDirectVideoDeliveryModelName(origin) {
		return false
	}
	upstream := strings.ToLower(strings.TrimSpace(info.UpstreamModelName))
	if upstream != "" && !strings.HasPrefix(upstream, "ep-") && seedanceRouteFamily(upstream) != seedanceRouteFamily(origin) {
		return false
	}
	return true
}

// IsDirectUpstreamVideoURL reports whether raw is a safe public external HTTPS
// video URL eligible for direct upstream delivery (excluding own media hosts,
// proxy paths, own COS buckets, IPs, credentials, and private/local domains).
func IsDirectUpstreamVideoURL(raw string) bool {
	if !IsDirectImageHTTPS(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || strings.HasPrefix(u.Path, "/v1/videos/") || strings.HasPrefix(u.Path, "/v1/images/proxy") {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if cosObjectStore != nil && cosObjectStore.R2ObjectStore != nil && cosObjectStore.bucket != "" {
		if strings.HasPrefix(host, strings.ToLower(cosObjectStore.bucket)+".") {
			return false
		}
	}
	if cosVideoStore != nil && cosVideoStore.bucket != "" {
		if strings.HasPrefix(host, strings.ToLower(cosVideoStore.bucket)+".") {
			return false
		}
	}
	if isOwnCOSCDNHost(host) {
		return false
	}
	return true
}

// DirectUpstreamVideoURL returns the validated official upstream video URL for a
// task that was server-approved for direct delivery at creation time.
func DirectUpstreamVideoURL(task *model.Task) string {
	if task == nil ||
		task.Status != model.TaskStatusSuccess ||
		!task.PrivateData.DirectVideoDelivery ||
		task.PrivateData.VideoDeliveryManaged ||
		!constant.SupportsDirectMediaTaskPlatform(task.Platform) ||
		task.ResultHidden() ||
		task.PrivateData.ExternalVideoOutput {
		return ""
	}
	source := task.DirectVideoSource()
	if !IsDirectUpstreamVideoURL(source) {
		return ""
	}
	return source
}

type DirectVideoDeliveryState string

const (
	DirectVideoStateNone    DirectVideoDeliveryState = ""
	DirectVideoStateHidden  DirectVideoDeliveryState = "hidden"
	DirectVideoStatePending DirectVideoDeliveryState = "pending"
	DirectVideoStateReady   DirectVideoDeliveryState = "ready"
	DirectVideoStateInvalid DirectVideoDeliveryState = "invalid"
)

// ResolveDirectVideoDelivery is the single source of truth for whether a
// successful video task can expose its official upstream URL across all read
// surfaces (/v1/media/tasks, /v1/videos*, /content, batches, webhooks, task DTOs).
func ResolveDirectVideoDelivery(task *model.Task) (string, DirectVideoDeliveryState) {
	if task == nil ||
		task.Status != model.TaskStatusSuccess ||
		!task.PrivateData.DirectVideoDelivery ||
		task.PrivateData.VideoDeliveryManaged ||
		!constant.SupportsDirectMediaTaskPlatform(task.Platform) ||
		strings.TrimSpace(task.PrivateData.ResultObjectKey) != "" ||
		task.PrivateData.ExternalVideoOutput {
		return "", DirectVideoStateNone
	}
	if task.ResultHidden() {
		return "", DirectVideoStateHidden
	}
	if task.PrivateData.BillingState != "" && task.PrivateData.BillingState != model.TaskBillingSettled {
		return "", DirectVideoStatePending
	}
	if directURL := DirectUpstreamVideoURL(task); directURL != "" {
		return directURL, DirectVideoStateReady
	}
	if task.PrivateData.VideoDeliveryState == "" {
		return "", DirectVideoStateInvalid
	}
	return "", DirectVideoStateNone
}

// SetCompatVideoDeliveryHeader echoes the effective video delivery mode on
// compatibility endpoints (/v1/videos*) whenever the caller explicitly sent
// X-Beeftv-Video-Delivery at task creation time.
func SetCompatVideoDeliveryHeader(c *gin.Context, direct bool) {
	if c == nil || c.GetString(MediaTaskTypeContextKey) != "" {
		return
	}
	if pref, err := VideoDeliveryPreference(c); err == nil && pref != "" {
		if direct {
			c.Header(DirectVideoDeliveryHeader, VideoDeliveryPreferenceDirect)
		} else {
			c.Header(DirectVideoDeliveryHeader, VideoDeliveryPreferenceManaged)
		}
	}
}
