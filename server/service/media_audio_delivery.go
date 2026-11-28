package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const MaxManagedAudioBytes int64 = 64 << 20

var allowedManagedAudioMimes = []string{
	"audio/mpeg", "audio/mp3", "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave",
	"audio/flac", "audio/x-flac", "audio/ogg", "audio/opus", "audio/aac", "audio/x-aac",
	"audio/mp4", "audio/x-m4a", "audio/m4a", "audio/webm",
}

// Audio intentionally shares the existing restricted COS transient namespace.
// Task kind and verified MIME distinguish it; no bucket/IAM expansion is needed.
// ManagedMediaStorageReady reports whether the owned COS delivery path is
// ready for managed video and audio submissions. Both types write through the
// same keyring, store and delivery URL.
func ManagedMediaStorageReady() bool {
	return ManagedAudioStorageReady()
}

func ManagedAudioStorageReady() bool {
	d := getImageDelivery()
	return common.GetEnvOrDefaultBool("SEEDANCE_MANAGED_DELIVERY", false) && common.COSPrimaryVideoEnabled() && cosVideoStore != nil && cosVideoStore.presigner != nil && d.keyring != nil && d.hasCOSTransferEndpoint()
}
func verifiedCOSAudioSize(meta ObjectMeta) (int64, error) {
	mime := normalizeDeliveryContentType(meta.ContentType)
	validMime := false
	for _, allowed := range allowedManagedAudioMimes {
		if mime == allowed {
			validMime = true
			break
		}
	}
	if !validMime {
		return 0, errors.New("owned audio content type invalid")
	}
	if meta.SizeBytes <= 0 || meta.SizeBytes > MaxManagedAudioBytes {
		return 0, errors.New("owned audio size invalid")
	}
	return meta.SizeBytes, nil
}
func managedAudioTaskURL(ctx context.Context, key string) (string, error) {
	if !common.IsCOSPrimaryVideoKey(key) || cosVideoStore == nil || cosVideoStore.presigner == nil {
		return "", errors.New("owned audio storage unavailable")
	}
	kind, _, err := ParseObjectKey(key)
	if err != nil || kind != ObjectKindTransientVideo {
		return "", errors.New("owned audio key invalid")
	}
	meta, expected, err := cosVideoStore.headTransferMetadata(ctx, key)
	if err != nil {
		return "", err
	}
	size, err := verifiedCOSAudioSize(meta)
	if err != nil || expected != size {
		return "", errors.New("owned audio metadata mismatch")
	}
	// Shared COSVideoStore objects use its existing fixed retention, not a renewed lease.
	result, err := cosVideoStore.presigner.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(cosVideoStore.bucket), Key: aws.String(key), ResponseContentType: aws.String(strings.TrimSpace(meta.ContentType))}, func(o *s3.PresignOptions) { o.Expires = managedVideoReadTTL })
	if err != nil || result == nil || !IsDirectImageHTTPS(result.URL) {
		return "", errors.New("owned audio signing unavailable")
	}
	return result.URL, nil
}

func RefreshManagedAudioResult(ctx context.Context, task *model.Task) (string, error) {
	if task == nil || task.Platform != constant.TaskPlatformManagedAudio || task.Status != model.TaskStatusSuccess || task.ResultHidden() {
		return "", fmt.Errorf("original audio result is unavailable")
	}
	if direct := task.DirectVideoSource(); direct != "" && strings.HasPrefix(task.GetUpstreamTaskID(), "local:") {
		return direct, nil
	}
	if task.GetUpstreamTaskID() == "" || GetTaskAdaptorFunc == nil {
		if direct := task.DirectVideoSource(); direct != "" {
			return direct, nil
		}
		return "", fmt.Errorf("original audio result is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ch, err := model.GetChannelById(task.ChannelId, true)
	if err != nil || ch == nil {
		return "", fmt.Errorf("original audio channel is unavailable")
	}
	key := task.PrivateData.Key
	base := ch.GetBaseURL()
	if base == "" && ch.Type >= 0 && ch.Type < len(constant.ChannelBaseURLs) {
		base = constant.ChannelBaseURLs[ch.Type]
	}
	if key == "" {
		if ch.ChannelInfo.IsMultiKey {
			return "", fmt.Errorf("original audio credential is unavailable")
		}
		key = ch.Key
	}
	adapter := GetTaskAdaptorFunc(task.Platform)
	if adapter == nil {
		return "", fmt.Errorf("original audio adaptor is unavailable")
	}
	name := task.Properties.UpstreamModelName
	if name == "" {
		name = task.Properties.OriginModelName
	}
	query := map[string]any{"task_id": task.GetUpstreamTaskID(), "model": name, "action": task.Action, "channel_id": task.ChannelId}
	adapter.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: ch.Type, ChannelBaseUrl: base, ApiKey: key, ChannelSetting: ch.GetSetting()}})
	var response *http.Response
	if contextual, ok := adapter.(ContextTaskPollingAdaptor); ok {
		response, err = contextual.FetchTaskWithContext(ctx, base, key, query, ch.GetSetting().Proxy)
	} else {
		response, err = adapter.FetchTask(base, key, query, ch.GetSetting().Proxy)
	}
	if err != nil || response == nil || response.Body == nil {
		return "", fmt.Errorf("original audio query failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("original audio query is unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return "", fmt.Errorf("invalid original audio result")
	}
	result, err := adapter.ParseTaskResult(data)
	if err != nil || result == nil || result.TaskID != task.GetUpstreamTaskID() || result.Status != string(model.TaskStatusSuccess) || result.Url == "" {
		return "", fmt.Errorf("original audio result could not be confirmed")
	}
	return result.Url, nil
}

// Re-queue recent (<24h) managed_audio tasks that failed before domestic COS
// accelerate routing or worker audio support was active. Uses the existing
// RetryFailedVideoDelivery transaction without touching billing or regenerating.
func reconcileRecentFailedManagedAudioDeliveries(ctx context.Context) {
	if model.DB == nil {
		return
	}
	cutoff := time.Now().Add(-24 * time.Hour).Unix()
	var tasks []model.Task
	err := model.DB.WithContext(ctx).
		Table("tasks AS t").
		Select("t.task_id").
		Joins("JOIN video_deliveries d ON d.task_id = t.id").
		Where("t.platform = ? AND t.status = ? AND (t.finish_time >= ? OR (t.finish_time <= 0 AND t.submit_time >= ?))", constant.TaskPlatformManagedAudio, model.TaskStatusSuccess, cutoff, cutoff).
		Where("d.state = ? AND d.last_error IN ?", "failed", []string{"invalid_transfer", "transfer_retry"}).
		Order("t.id").
		Limit(100).
		Find(&tasks).Error
	if err != nil {
		return
	}
	for _, task := range tasks {
		if ctx.Err() != nil {
			return
		}
		if state, retryErr := model.RetryFailedVideoDelivery(model.DB.WithContext(ctx), task.TaskID); retryErr == nil && state == "pending" {
			common.SysLog("managed_audio_delivery_reconciled task=" + task.TaskID)
		}
	}
}
