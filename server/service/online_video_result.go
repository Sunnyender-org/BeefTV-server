package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// Resolve only the server-persisted task result. Consumer requests never provide
// a download URL. Managed delivery remains authoritative while it is pending.
func loadOnlineVideoHTTPResult(ctx context.Context, task *model.Task) ([]byte, string, error) {
	if task.Status != model.TaskStatusSuccess || task.PrivateData.VideoDeliveryState != "" || task.PrivateData.ResultObjectKey != "" {
		return nil, "", errors.New("video result is not available")
	}
	channel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil {
		return nil, "", errors.New("video result channel is unavailable")
	}
	source, authorization, err := onlineVideoResultLocation(task, channel)
	if err != nil {
		return nil, "", err
	}
	return downloadOnlineVideoResult(ctx, source, authorization)
}

func onlineVideoResultLocation(task *model.Task, channel *model.Channel) (string, string, error) {
	if task == nil || channel == nil {
		return "", "", errors.New("video result is unavailable")
	}
	switch channel.Type {
	case constant.ChannelTypeOpenAI:
		upstreamID := task.GetUpstreamTaskID()
		if upstreamID == "" {
			return "", "", errors.New("video upstream task is unavailable")
		}
		key := task.PrivateData.Key
		if key == "" {
			key = channel.Key
		}
		if key == "" {
			return "", "", errors.New("video result credential is unavailable")
		}
		base := strings.TrimRight(channel.GetBaseURL(), "/")
		if base == "" {
			base = "https://api.openai.com"
		}
		return base + "/v1/videos/" + url.PathEscape(upstreamID) + "/content", "Bearer " + key, nil
	case constant.ChannelTypeDoubaoVideo:
		source := strings.TrimSpace(task.PrivateData.ResultURL)
		u, err := url.Parse(source)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.HasPrefix(u.Path, "/v1/videos/") {
			return "", "", errors.New("video result location is unavailable")
		}
		return source, "", nil
	default:
		return "", "", errors.New("video result requires managed delivery")
	}
}

func downloadOnlineVideoResult(ctx context.Context, source, authorization string) ([]byte, string, error) {
	settings := system_setting.GetFetchSetting()
	protection, err := common.NewSSRFProtection(settings.AllowPrivateIp, settings.DomainFilterMode, settings.IpFilterMode, settings.DomainList, settings.IpList, settings.AllowedPorts, settings.ApplyIPFilterForDomain)
	if err != nil {
		return nil, "", err
	}
	if err := protection.ValidateURL(source); err != nil {
		return nil, "", errors.New("video result location blocked")
	}
	client, err := newProtectedDownloadClient(protection)
	if err != nil {
		return nil, "", err
	}
	validateRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if authorization != "" && len(via) > 0 && (req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme) {
			return errors.New("video content redirect changed origin")
		}
		return validateRedirect(req, via)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, "", err
	}
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, "", errors.New("video result download failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, "", errors.New("video result download rejected")
	}
	if response.ContentLength > MaxInlineVideoBytes {
		return nil, "", fmt.Errorf("%w: video result download rejected", errOnlineVideoArchiveTooLarge)
	}
	payload, err := io.ReadAll(io.LimitReader(response.Body, MaxInlineVideoBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(payload) == 0 {
		return nil, "", errors.New("video result size is invalid")
	}
	if int64(len(payload)) > MaxInlineVideoBytes {
		return nil, "", fmt.Errorf("%w: video result size is invalid", errOnlineVideoArchiveTooLarge)
	}
	return payload, response.Header.Get("Content-Type"), nil
}

func decodeDataURL(value string) ([]byte, string, error) {
	return decodeDataURLWithLimit(value, MaxInlineVideoBytes)
}

func decodeDataURLWithLimit(value string, maxBytes int64) ([]byte, string, error) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "data:") {
		return nil, "", errors.New("video result is not available")
	}
	header, data, ok := strings.Cut(strings.TrimPrefix(value, "data:"), ",")
	if !ok {
		return nil, "", errors.New("video result is not available")
	}
	if maxBytes > 0 && int64(len(data)) > int64(base64.StdEncoding.EncodedLen(int(maxBytes))) {
		return nil, "", fmt.Errorf("%w: video result exceeds inline read limit", errOnlineVideoArchiveTooLarge)
	}
	payload, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, "", err
	}
	if maxBytes > 0 && int64(len(payload)) > maxBytes {
		return nil, "", errors.New("video result exceeds inline read limit")
	}
	mimeType := strings.TrimSuffix(header, ";base64")
	if mimeType == "" {
		mimeType = "video/mp4"
	}
	return payload, mimeType, nil
}
