package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
)

// VideoBatchDispatchContextKey marks a synthetic request context that belongs to
// a batch item. Shared reference media is released by the batch, not by one item,
// so the per-item failure path must not delete it.
const VideoBatchDispatchContextKey = "video_batch_dispatch"

// VideoBatchContextKey carries the batch a request context is sending for, so
// acceptance updates that position's item row instead of the submission.
const VideoBatchContextKey = "video_batch_id"

// VideoBatchReceipt is the public acceptance document (delivery plan §4.1). It
// reports positions and state; money is read from the existing task ledger.
type VideoBatchReceipt struct {
	Object         string                  `json:"object"`
	BatchID        string                  `json:"batch_id"`
	Status         string                  `json:"status"`
	RequestedCount int                     `json:"requested_count"`
	CompletedCount int                     `json:"completed_count"`
	FailedCount    int                     `json:"failed_count"`
	StatusURL      string                  `json:"status_url"`
	Items          []VideoBatchReceiptItem `json:"items"`
}

type VideoBatchReceiptItem struct {
	Index    int                   `json:"index"`
	TaskID   string                `json:"task_id"`
	Status   string                `json:"status"`
	VideoURL *string               `json:"video_url"`
	Error    *dto.OpenAIVideoError `json:"error"`
	// Usage is the existing public receipt view of one task: what was reserved,
	// what has been charged so far, and the settled adjustment. Money truth stays
	// in the task ledger; this is a projection of it.
	Usage *VideoBatchItemUsage `json:"usage,omitempty"`
}

type VideoBatchItemUsage struct {
	State           string `json:"state"`
	ReservedQuota   int    `json:"reserved_quota"`
	ChargedQuota    int    `json:"charged_quota"`
	AdjustmentQuota int    `json:"adjustment_quota"`
}

// VideoBatchStatusURL is the canonical read path for a batch.
func VideoBatchStatusURL(batchID string) string {
	return "/v1/video/batches/" + batchID
}

// PrepareVideoBatch accepts a whole batch from one claimed submission: N tasks
// with fixed positions, funded from a single source, plus the send plan a
// deferred sender needs. No provider call happens here — the receipt is durable
// before any upstream sees the request.
func PrepareVideoBatch(c *gin.Context, info *relaycommon.RelayInfo, platform constant.TaskPlatform, count int, payload []byte) (*model.VideoBatch, []model.VideoBatchItem, error) {
	submission := VideoSubmissionFromContext(c)
	if submission == nil {
		return nil, nil, errors.New("video submission missing")
	}
	if count < 2 {
		return nil, nil, errors.New("video batch needs at least two videos")
	}
	tasks := make([]*model.Task, 0, count)
	items := make([]model.VideoBatchItem, 0, count)
	for i := 0; i < count; i++ {
		task := snapshotVideoTask(c, info, platform)
		if info.PriceData.FreeModel {
			task.Quota = 0
		}
		// The first position keeps the public task id the claim already
		// published, so the submission keeps one stable identity.
		if i == 0 {
			task.TaskID = submission.PublicTaskID
		} else {
			task.TaskID = model.GenerateTaskID()
		}
		tasks = append(tasks, task)
		items = append(items, model.VideoBatchItem{ItemIndex: i, PublicTaskID: task.TaskID})
	}
	batch := &model.VideoBatch{
		ID:             model.GenerateVideoBatchID(),
		SubmissionID:   submission.ID,
		RequestedCount: count,
		ChannelID:      info.ChannelId,
		Platform:       string(platform),
		RoutingGroup:   info.UsingGroup,
		ModelName:      info.OriginModelName,
		Payload:        payload,
	}
	// Shared input media belongs to the batch: every position reads the same
	// objects, so one finishing position must not release them.
	if err := batch.SetReferenceKeys(info.ReferenceVideoObjectKeys); err != nil {
		return nil, nil, err
	}
	if err := model.ReserveVideoBatch(c.Request.Context(), submission.ID, batch, tasks, items, info.UserSetting.BillingPreference, common.NormalizeSubscriptionConsumeOrder(info.UserSetting.SubscriptionConsumeOrder)); err != nil {
		return nil, nil, err
	}
	submission.TaskID = tasks[0].ID
	total := 0
	for _, task := range tasks {
		total += task.Quota
	}
	info.FinalPreConsumedQuota = total
	logCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := PublishVideoSubmissionLogs(logCtx, submission.ID); err != nil {
		common.SysLog("video_submission_log_pending")
	}
	return batch, items, nil
}

// VideoBatchReceiptFor projects a stored batch onto its public document.
func VideoBatchReceiptFor(ctx context.Context, batch *model.VideoBatch, items []model.VideoBatchItem) (*VideoBatchReceipt, error) {
	views, err := model.VideoBatchItemViews(ctx, items)
	if err != nil {
		return nil, err
	}
	tasks, err := model.VideoBatchTasksOf(ctx, items)
	if err != nil {
		return nil, err
	}
	directURLs := make(map[int64]string, len(views))
	for i := range views {
		if views[i].Status != model.VideoBatchItemCompleted {
			continue
		}
		task := tasks[views[i].TaskID]
		directURL, directState := ResolveDirectVideoDelivery(task)
		switch directState {
		case DirectVideoStatePending:
			views[i].Status = model.VideoBatchItemSaving
		case DirectVideoStateReady:
			directURLs[views[i].TaskID] = directURL
		case DirectVideoStateInvalid, DirectVideoStateHidden:
			views[i].Status = model.VideoBatchItemDeliveryFailed
		}
	}
	receipt := &VideoBatchReceipt{
		Object:         "video.batch",
		BatchID:        batch.ID,
		Status:         model.VideoBatchStateFromItems(views),
		RequestedCount: batch.RequestedCount,
		StatusURL:      VideoBatchStatusURL(batch.ID),
		Items:          make([]VideoBatchReceiptItem, 0, len(views)),
	}
	for _, view := range views {
		entry := VideoBatchReceiptItem{Index: view.Index, TaskID: view.PublicTaskID, Status: view.Status}
		if task := tasks[view.TaskID]; task != nil {
			usage := model.TaskUsageDisplayOf(task)
			entry.Usage = &VideoBatchItemUsage{
				State:           usage.State,
				ReservedQuota:   usage.ReservedQuota,
				ChargedQuota:    usage.ChargedQuota,
				AdjustmentQuota: usage.AdjustmentQuota,
			}
		}
		switch view.Status {
		case model.VideoBatchItemCompleted:
			url := "/v1/videos/" + view.PublicTaskID + "/content"
			if directURL := directURLs[view.TaskID]; directURL != "" {
				url = directURL
			}
			entry.VideoURL = &url
			receipt.CompletedCount++
		case model.VideoBatchItemDeliveryFailed:
			if _, directState := ResolveDirectVideoDelivery(tasks[view.TaskID]); directState == DirectVideoStateInvalid {
				entry.Error = &dto.OpenAIVideoError{Code: "video_delivery_failed", Message: "The direct media result URL is invalid and cannot be delivered."}
			}
		case model.VideoBatchItemFailed:
			receipt.FailedCount++
			message := view.FailReason
			if message == "" {
				message = "This video could not be generated."
			}
			entry.Error = &dto.OpenAIVideoError{Code: "failed", Message: message}
		}
		receipt.Items = append(receipt.Items, entry)
	}
	return receipt, nil
}

// ErrVideoBatchNotFound is the single answer for "you cannot read this batch":
// a missing batch, another account's batch and a batch this token may not read
// are indistinguishable to the caller, so a batch id cannot be used to probe.
var ErrVideoBatchNotFound = errors.New("video batch not found")

// GetOwnedVideoBatch reads one batch for the authenticated caller. Ownership and
// market are part of the lookup, and every position is checked against the token
// rules a single-video read already applies (model allowlist and the Seedance
// video access rule), so a batch id never grants more than its own task would.
func GetOwnedVideoBatch(ctx context.Context, c *gin.Context, batchID string) (*VideoBatchReceipt, error) {
	userID := c.GetInt("id")
	market := ResolveSiteContext(c.Request.Host).Market
	batch, items, err := model.GetUserVideoBatch(ctx, userID, market, batchID)
	if err != nil {
		return nil, ErrVideoBatchNotFound
	}
	tasks, err := model.VideoBatchTasksOf(ctx, items)
	if err != nil {
		return nil, err
	}
	limited, allow := TokenModelAllowlist(c)
	tokenID := c.GetInt("token_id")
	for _, item := range items {
		task := tasks[item.TaskID]
		if task == nil || DenySeedanceVideoAccess(task, tokenID, limited, allow) {
			return nil, ErrVideoBatchNotFound
		}
	}
	return VideoBatchReceiptFor(ctx, batch, items)
}

// VideoBatchResponse is the HTTP shape of an accepted batch: 202 with the
// receipt and a Location header pointing at the canonical read path.
func VideoBatchResponse(c *gin.Context, status int, receipt *VideoBatchReceipt) {
	c.Header("Cache-Control", "no-store")
	c.Header("Location", receipt.StatusURL)
	c.JSON(status, receipt)
}
