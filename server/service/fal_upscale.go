package service

import (
	"context"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"io"
	"net/http"
	"time"
)

// The same durable Task and funding journal own create, replay, polling and
// settlement. Only this projection differs from the video protocol envelope.
func FalUpscaleReceipt(ctx context.Context, task *model.Task) map[string]any {
	out := map[string]any{
		"id": task.TaskID, "task_id": task.TaskID, "object": "media.upscale.task",
		"model": task.Properties.OriginModelName, "status": task.Status.ToVideoStatus(),
		"created_at": task.SubmitTime, "poll_url": "/v1/media-upscale/tasks/" + task.TaskID,
	}
	if spec, ok := ratio_setting.FalUpscaleForModel(task.Properties.OriginModelName); ok {
		out["media_type"] = spec.MediaType
	}
	if task.Status == model.TaskStatusSubmitting {
		out["status"] = "queued"
	}
	if out["status"] == "queued" && task.PrivateData.QueuePosition != nil && *task.PrivateData.QueuePosition > 0 {
		out["queue_position"] = *task.PrivateData.QueuePosition
	}
	if task.Status == model.TaskStatusReconciling {
		out["status"] = "unknown"
	}
	if task.Status == model.TaskStatusInProgress {
		var queue struct {
			Status string `json:"status"`
		}
		if common.Unmarshal(task.Data, &queue) == nil && queue.Status == "CANCELLATION_REQUESTED" {
			out["status"] = "cancelling"
		}
	}
	if task.Status == model.TaskStatusSuccess {
		out["generation_status"], out["delivery_status"] = "completed", "pending"
		out["status"] = "in_progress"
		if task.PrivateData.VideoDeliveryState == "failed" {
			out["delivery_status"] = "failed"
		}
		if resultURL, err := FalUpscaleResultURL(ctx, task); err == nil {
			out["status"], out["delivery_status"], out["result_url"] = "completed", "ready", resultURL
		}
		out["billing_status"] = "settled"
		if task.FalUpscaleInvoicePending() {
			out["billing_status"] = "pending"
		}
	}
	if task.Status == model.TaskStatusFailure {
		out["error"] = map[string]string{"code": "upscale_failed", "message": task.PublicFailReason()}
	}
	if pct, ok := receiptProgressIntForStatus(task.Progress, fmt.Sprint(out["status"])); ok {
		out["progress"] = pct
	}
	return out
}

// SelfHostedFalChannelReady reports whether channelID is an enabled fal channel
// configured with a valid non-official custom gateway base URL.
func SelfHostedFalChannelReady(channelID int) bool {
	if channelID <= 0 {
		return false
	}
	ch, err := model.CacheGetChannel(channelID)
	if err != nil || ch == nil || ch.Type != constant.ChannelTypeFal {
		return false
	}
	return ratio_setting.ValidateSelfHostedFalBaseURL(ch.GetBaseURL()) == nil
}

// HasReadySelfHostedFalAbility reports whether group has at least one enabled
// non-official custom fal channel serving modelID.
func HasReadySelfHostedFalAbility(group, modelID string) bool {
	for _, channelID := range model.GetEnabledChannelIDsForAbility(group, modelID, constant.ChannelTypeFal) {
		if SelfHostedFalChannelReady(channelID) {
			return true
		}
	}
	return false
}

// Only the original supplier invoice can change the reserved amount. This is
// called by the existing leased poll queue, independently of content retrieval.
func reconcileFalUpscaleInvoice(ctx context.Context, task *model.Task) error {
	if !task.FalUpscaleInvoicePending() {
		return nil
	}
	if isSelfHostedUpscaleTask(task) {
		result := &relaycommon.TaskInfo{TaskID: task.GetUpstreamTaskID(), Status: string(model.TaskStatusSuccess)}
		_, err := FinalizePolledTaskBilling(ctx, nil, task, model.TaskStatusSuccess, result)
		return err
	}
	if !isFalInvoiceTask(task) {
		return fmt.Errorf("original Topaz invoice snapshot is missing")
	}
	ch, err := model.GetChannelById(task.ChannelId, true)
	if err != nil || ch.Type != constant.ChannelTypeFal {
		return fmt.Errorf("original fal channel is unavailable")
	}
	key := FalBillingKey(task.ChannelId)
	if key == "" {
		key = task.PrivateData.Key
		if key == "" && !ch.ChannelInfo.IsMultiKey {
			key = ch.Key
		}
	}
	client, err := GetHttpClientWithProxy(ch.GetSetting().Proxy)
	if err != nil {
		return err
	}
	invoice, err := ReadFalInvoice(ctx, client, key, task.GetUpstreamTaskID(), time.Unix(task.SubmitTime, 0))
	if err != nil {
		return err
	}
	result := &relaycommon.TaskInfo{TaskID: task.GetUpstreamTaskID(), Status: string(model.TaskStatusSuccess), SupplierInvoiceNanoUSD: &invoice.NanoUSD}
	_, err = FinalizePolledTaskBilling(ctx, nil, task, model.TaskStatusSuccess, result)
	return err
}

func IsFalUpscaleImage(task *model.Task) bool {
	return task != nil && task.Platform == constant.TaskPlatformFalUpscale && task.Action == "upscale_image"
}

// Refreshes only the existing supplier result; it never publishes a financial
// transition or changes a successful task while a client downloads it.
func RefreshFalUpscaleResult(ctx context.Context, task *model.Task) (string, error) {
	if task == nil || task.Platform != constant.TaskPlatformFalUpscale || task.Status != model.TaskStatusSuccess || task.ResultHidden() || task.GetUpstreamTaskID() == "" || GetTaskAdaptorFunc == nil {
		return "", fmt.Errorf("original upscale result is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ch, err := model.GetChannelById(task.ChannelId, true)
	if err != nil || ch.Type != constant.ChannelTypeFal {
		return "", fmt.Errorf("original fal channel is unavailable")
	}
	key := task.PrivateData.Key
	base := ch.GetBaseURL()
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeFal]
	}
	if key == "" {
		if ch.ChannelInfo.IsMultiKey {
			return "", fmt.Errorf("original fal credential is unavailable")
		}
		key = ch.Key
	}
	adapter := GetTaskAdaptorFunc(task.Platform)
	if adapter == nil || task.PrivateData.BillingContext == nil {
		return "", fmt.Errorf("original upscale snapshot is unavailable")
	}
	name := task.Properties.UpstreamModelName
	if name == "" {
		name = task.Properties.OriginModelName
	}
	query := map[string]any{"task_id": task.GetUpstreamTaskID(), "model": name, "action": task.Action, "channel_id": task.ChannelId, "fal_billing": task.PrivateData.BillingContext.VideoSecondBilling, "submit_time": task.SubmitTime}
	adapter.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: ch.Type, ChannelBaseUrl: base, ApiKey: key, ChannelSetting: ch.GetSetting()}})
	var response *http.Response
	if contextual, ok := adapter.(ContextTaskPollingAdaptor); ok {
		response, err = contextual.FetchTaskWithContext(ctx, base, key, query, ch.GetSetting().Proxy)
	} else {
		response, err = adapter.FetchTask(base, key, query, ch.GetSetting().Proxy)
	}
	if err != nil {
		return "", fmt.Errorf("original upscale query failed")
	}
	if response == nil || response.Body == nil {
		return "", fmt.Errorf("original upscale query returned no result")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return "", fmt.Errorf("original upscale query is unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return "", fmt.Errorf("invalid original upscale result")
	}
	result, err := adapter.ParseTaskResult(data)
	if err != nil || result == nil || result.TaskID != task.GetUpstreamTaskID() || result.Status != string(model.TaskStatusSuccess) || result.Url == "" {
		return "", fmt.Errorf("original upscale result could not be confirmed")
	}
	return result.Url, nil
}
