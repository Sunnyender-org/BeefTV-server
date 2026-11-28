package doubao

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
)

// One transport pipeline serves provider defaults and explicit channel policy.
// Generation limits remain owned by the model capability catalog.
func (a *TaskAdaptor) hostOfficialReferenceImages(ctx context.Context, body *requestPayload) error {
	policy, err := a.resolveReferenceTransport(body.Model)
	if err != nil {
		return err
	}
	if policy == "preserve" {
		return nil
	}
	hosted := map[string]string{}
	kindCounts := map[string]int{}
	for i := range body.Content {
		item := &body.Content[i]
		var media *MediaURL
		kind := ""
		switch item.Type {
		case "image_url":
			media, kind = item.ImageURL, "image"
		case "video_url":
			media, kind = item.VideoURL, "video"
		case "audio_url":
			media, kind = item.AudioURL, "audio"
		}
		if media == nil {
			continue
		}
		kindCounts[kind]++
		ordinal := kindCounts[kind]
		if !strings.HasPrefix(media.URL, "data:") {
			continue
		}
		if policy == "video_https" && kind != "video" {
			continue
		}
		source := media.URL
		cacheKey := kind + ":" + source
		target, ok := hosted[cacheKey]
		if !ok {
			if kind == "image" {
				target, err = service.HostVideoReferenceImage(ctx, source)
			} else {
				target, err = service.HostVideoReferenceMedia(ctx, source, kind)
			}
			if err != nil {
				return &relaycommon.ReferenceAssetPrepError{Kind: kind, Ordinal: ordinal, Err: err}
			}
			hosted[cacheKey] = target
		}
		media.URL = target
	}
	return nil
}

func (a *TaskAdaptor) resolveReferenceTransport(model string) (string, error) {
	policy := a.referenceTransport[model]
	if policy == "" {
		policy = a.referenceTransport["default"]
	}
	if policy == "" {
		policy = "preserve"
		u, err := url.Parse(a.baseURL)
		if err == nil {
			host := strings.ToLower(u.Hostname())
			if relaycommon.IsWhatsTokenSeedance(a.baseURL, model) {
				policy = "https"
			} else if host == "ark.cn-beijing.volces.com" || host == "ark.cn-shanghai.volces.com" || relaycommon.IsBytePlusArkBaseURL(a.baseURL) {
				policy = "video_https"
			}
		}
	}
	switch policy {
	case "preserve", "https", "video_https":
		return policy, nil
	default:
		return "", fmt.Errorf("invalid Seedance reference transport policy")
	}
}
