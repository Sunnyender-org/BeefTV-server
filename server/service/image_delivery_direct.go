package service

import (
	"bufio"
	"bytes"
	"errors"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const DirectImageDeliveryHeader = constant.DirectImageDeliveryHeader
const ImageDeliveryPreferenceDirect = constant.ImageDeliveryPreferenceDirect
const ImageDeliveryPreferenceManaged = constant.ImageDeliveryPreferenceManaged

// ImageDeliveryPreference reads and validates the optional X-Beeftv-Image-Delivery
// header. Omitted returns ("", nil) to preserve existing managed COS delivery.
func ImageDeliveryPreference(c *gin.Context) (string, error) {
	if c == nil || c.Request == nil {
		return "", nil
	}
	values := c.Request.Header.Values(DirectImageDeliveryHeader)
	if len(values) == 0 {
		return "", nil
	}
	if len(values) != 1 {
		return "", errors.New("X-Beeftv-Image-Delivery must be specified at most once")
	}
	switch strings.ToLower(strings.TrimSpace(values[0])) {
	case ImageDeliveryPreferenceDirect:
		return ImageDeliveryPreferenceDirect, nil
	case ImageDeliveryPreferenceManaged:
		return ImageDeliveryPreferenceManaged, nil
	default:
		return "", errors.New("unsupported X-Beeftv-Image-Delivery value; use direct or managed")
	}
}

// NormalizeImageDeliveryOption validates an optional delivery mode string
// ("direct" or "managed") supplied via header or JSON options.delivery.
func NormalizeImageDeliveryOption(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ImageDeliveryPreferenceDirect:
		return ImageDeliveryPreferenceDirect, nil
	case ImageDeliveryPreferenceManaged:
		return ImageDeliveryPreferenceManaged, nil
	default:
		return "", errors.New("unsupported image delivery mode; use direct or managed")
	}
}

// ValidateImageDeliveryPreference rejects malformed delivery preferences and
// prevents combining direct URL delivery with unmanaged direct-protocol calls
// outside /v1/media/tasks.
func ValidateImageDeliveryPreference(c *gin.Context) error {
	pref, err := ImageDeliveryPreference(c)
	if err != nil {
		return err
	}
	if pref == ImageDeliveryPreferenceDirect && DirectImageMedia(c) && c.GetString(MediaTaskRefContextKey) == "" {
		return errors.New("X-Beeftv-Image-Delivery: direct with managed-media-v1 requires /v1/media/tasks")
	}
	return nil
}

// DirectImageDeliveryRequested reports whether the caller opted into direct
// upstream image URL delivery on /v1/images/* or a managed /v1/media/tasks
// image submission.
func DirectImageDeliveryRequested(c *gin.Context) bool {
	pref, err := ImageDeliveryPreference(c)
	if err != nil || pref != ImageDeliveryPreferenceDirect {
		return false
	}
	if DirectImageMedia(c) {
		return c.GetString(MediaTaskRefContextKey) != ""
	}
	return true
}

// ChannelDirectMediaDeliveryEnabled reports whether the selected channel's
// settings opt into direct upstream media URL delivery.
func ChannelDirectMediaDeliveryEnabled(info *relaycommon.RelayInfo) bool {
	return info != nil && info.ChannelMeta != nil && info.ChannelSetting.UsesDirectMediaDelivery()
}

func directImageRequestDisallowed(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if c != nil && c.Request != nil && info != nil && c.GetHeader("X-BeefAPI-Require-Stable-Image") == "1" && info.TokenGroup == "workbuddy" {
		return true
	}
	if info == nil {
		return false
	}
	req, ok := info.Request.(*dto.ImageRequest)
	if !ok || req == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(req.ResponseFormat), "b64_json") {
		return true
	}
	if len(req.OutputFormat) > 0 {
		var format string
		if err := common.Unmarshal(req.OutputFormat, &format); err == nil {
			switch strings.ToLower(strings.TrimSpace(format)) {
			case "gif", "svg":
				return true
			}
		}
	}
	return false
}

// ShouldUseDirectImageDelivery resolves whether a channel-configured direct
// media delivery policy applies to this image request. Explicit caller
// "managed" preference, WorkBuddy stable-image requests, b64_json / gif / svg
// outputs, and unmanaged direct-protocol calls outside /v1/media/tasks stay on
// managed delivery.
func ShouldUseDirectImageDelivery(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if !ChannelDirectMediaDeliveryEnabled(info) {
		return false
	}
	if directImageRequestDisallowed(c, info) {
		return false
	}
	pref, err := ImageDeliveryPreference(c)
	if err != nil || pref == ImageDeliveryPreferenceManaged {
		return false
	}
	if DirectImageMedia(c) && c.GetString(MediaTaskRefContextKey) == "" {
		return false
	}
	return true
}

// ShouldUseSeedreamDirectImageDelivery resolves direct delivery for native
// Seedream responses, uniting explicit caller opt-in and channel-configured
// direct mode behind the shared b64_json / non-raster / WorkBuddy stable gate.
func ShouldUseSeedreamDirectImageDelivery(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if directImageRequestDisallowed(c, info) {
		return false
	}
	return DirectImageDeliveryRequested(c) || ShouldUseDirectImageDelivery(c, info)
}

// IsDirectUpstreamImageURL reports whether raw is a safe public external HTTPS
// image URL eligible for direct upstream delivery (excluding own media hosts,
// proxy paths, own COS bucket, IPs, credentials, and private/local domains).
func IsDirectUpstreamImageURL(raw string) bool {
	if !IsDirectImageHTTPS(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || strings.HasPrefix(u.Path, "/v1/images/proxy") || strings.HasPrefix(u.Path, "/v1/videos/") {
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

// IsDirectImageDeliveryBody reports whether a JSON image response contains at
// least one image URL and every returned item uses a safe public external HTTPS
// URL without inline b64_json bytes (excluding own proxy/media hosts, own COS
// buckets, IPs, credentials, and private/local domains).
func IsDirectImageDeliveryBody(body []byte) bool {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return false
	}
	items := gjson.GetBytes(body, "data").Array()
	if len(items) == 0 {
		return false
	}
	hasURL := false
	for _, item := range items {
		if b64 := item.Get("b64_json"); b64.Exists() && b64.Type != gjson.Null && strings.TrimSpace(b64.String()) != "" {
			return false
		}
		urlField := item.Get("url")
		if !urlField.Exists() || urlField.Type == gjson.Null {
			continue
		}
		if urlField.Type != gjson.String {
			return false
		}
		raw := strings.TrimSpace(urlField.String())
		if raw == "" {
			continue
		}
		if !IsDirectUpstreamImageURL(raw) {
			return false
		}
		hasURL = true
	}
	return hasURL
}

// IsDirectImageDeliveryStream reports whether a saved Seedream SSE response
// carries at least one direct external HTTPS image URL and no own/unsafe URLs.
func IsDirectImageDeliveryStream(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 16*1024), int(MaxDirectImageResponseBytes))
	var data []string
	hasURL := false
	checkEvent := func() bool {
		if len(data) == 0 {
			return true
		}
		payload := strings.Join(data, "\n")
		data = nil
		if gjson.Get(payload, "type").String() != "image_generation.partial_succeeded" {
			return true
		}
		urlField := gjson.Get(payload, "url")
		if !urlField.Exists() || urlField.Type == gjson.Null {
			return true
		}
		if urlField.Type != gjson.String {
			return false
		}
		raw := strings.TrimSpace(urlField.String())
		if raw == "" {
			return true
		}
		if !IsDirectUpstreamImageURL(raw) {
			return false
		}
		hasURL = true
		return true
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
		if line == "" {
			if !checkEvent() {
				return false
			}
		}
	}
	if scanner.Err() != nil || !checkEvent() {
		return false
	}
	return hasURL
}
