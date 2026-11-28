package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// VideoBatch owns the acceptance identity of one multi-video request: which
// submission claimed it, how many videos it asked for, and how its fixed item
// positions are doing. It is a projection over its items — generation, money and
// delivery truth stay on the tasks, so a batch never becomes a second ledger and
// never stores a state of its own: the summary is rebuilt from the items.
type VideoBatch struct {
	ID             string `gorm:"primaryKey;type:varchar(64)"`
	SubmissionID   string `gorm:"type:varchar(64);index"`
	UserID         int    `gorm:"index"`
	TokenID        int
	Market         string `gorm:"type:varchar(16);index"`
	RequestedCount int
	// Send plan: the batch fixes the channel, model and outbound body once, so a
	// deferred sender can reproduce the provider call without the original HTTP
	// request. It never re-plans across channels (§5.3).
	ChannelID    int
	Platform     string `gorm:"type:varchar(32)"`
	RoutingGroup string `gorm:"type:varchar(64)"`
	ModelName    string `gorm:"type:varchar(191)"`
	Payload      []byte
	// ReferenceObjectKeys holds the shared input media of the batch as a JSON
	// array. Ownership sits with the batch, not with one position: the objects are
	// released once every position is terminal.
	ReferenceObjectKeys string `gorm:"type:text"`
	CreatedAt           int64  `gorm:"index"`
	UpdatedAt           int64
}

// ReferenceKeys reads the shared input objects. A malformed value is treated as
// "nothing left to release" rather than as media the batch still owns.
func (b *VideoBatch) ReferenceKeys() []string {
	if b == nil || b.ReferenceObjectKeys == "" {
		return nil
	}
	var keys []string
	if err := common.UnmarshalJsonStr(b.ReferenceObjectKeys, &keys); err != nil {
		return nil
	}
	return keys
}

// SetReferenceKeys records the shared input objects in the batch's JSON column.
func (b *VideoBatch) SetReferenceKeys(keys []string) error {
	if len(keys) == 0 {
		b.ReferenceObjectKeys = ""
		return nil
	}
	encoded, err := common.Marshal(keys)
	if err != nil {
		return err
	}
	b.ReferenceObjectKeys = string(encoded)
	return nil
}

// GetVideoBatchByID reads one batch regardless of owner; callers that serve a
// request must scope the lookup to the caller instead.
func GetVideoBatchByID(ctx context.Context, batchID string) (*VideoBatch, error) {
	var batch VideoBatch
	if err := DB.WithContext(ctx).First(&batch, "id = ?", batchID).Error; err != nil {
		return nil, err
	}
	return &batch, nil
}

// VideoBatchForTask returns the batch one task is a position of, or an empty id
// when the task is an ordinary single-video submission.
func VideoBatchForTask(ctx context.Context, taskID int64) (string, error) {
	return videoBatchIDForTaskWithDB(DB.WithContext(ctx), taskID)
}

// videoBatchIDForTaskWithDB answers the same question inside a caller's
// transaction, so reconciliation reads the association it is about to update.
func videoBatchIDForTaskWithDB(tx *gorm.DB, taskID int64) (string, error) {
	if taskID == 0 {
		return "", nil
	}
	var item VideoBatchItem
	if err := tx.Select("batch_id").First(&item, "task_id = ?", taskID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil
		}
		return "", err
	}
	return item.BatchID, nil
}

// UndispatchedVideoBatchIDs lists accepted batches that still hold positions
// nobody sent. A batch accepted just before a restart would otherwise only be
// refunded by the stale sweep, after its caller already received a receipt.
func UndispatchedVideoBatchIDs(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 4
	}
	var ids []string
	err := DB.WithContext(ctx).Table("video_batch_items AS i").
		Joins("JOIN tasks t ON t.id = i.task_id").
		Where("i.dispatched_at = 0 AND t.status = ?", TaskStatusSubmitting).
		Distinct("i.batch_id").
		Limit(limit).
		Pluck("i.batch_id", &ids).Error
	return ids, err
}

// VideoBatchAllPositionsTerminal reports whether every position of the batch has
// finished. Media is only released once nothing can read it any more.
func VideoBatchAllPositionsTerminal(ctx context.Context, batchID string) (bool, error) {
	var items []VideoBatchItem
	if err := DB.WithContext(ctx).Where("batch_id = ?", batchID).Find(&items).Error; err != nil {
		return false, err
	}
	if len(items) == 0 {
		return false, nil
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.TaskID)
	}
	var pending int64
	err := DB.WithContext(ctx).Model(&Task{}).
		Where("id IN ? AND status NOT IN ?", ids, []TaskStatus{TaskStatusSuccess, TaskStatusFailure}).
		Count(&pending).Error
	if err != nil {
		return false, err
	}
	return pending == 0, nil
}

// ClearVideoBatchReferenceKeys gives up ownership once. The conditional update is
// the fence: exactly one finishing position releases the shared objects.
func ClearVideoBatchReferenceKeys(ctx context.Context, batchID string) (bool, error) {
	r := DB.WithContext(ctx).Model(&VideoBatch{}).
		Where("id = ? AND reference_object_keys <> ?", batchID, "").
		Updates(map[string]any{"reference_object_keys": "", "updated_at": time.Now().Unix()})
	if r.Error != nil {
		return false, r.Error
	}
	return r.RowsAffected == 1, nil
}

// VideoBatchItem binds one fixed batch position to the task that generates it.
// The unique (batch_id, item_index) pair is the client-visible identity and the
// reason a completed position never gets renumbered. Log delivery progress is
// per item: one submission-level counter would let a later item go unwritten.
type VideoBatchItem struct {
	ID                  int64  `gorm:"primaryKey;autoIncrement"`
	BatchID             string `gorm:"type:varchar(64);uniqueIndex:idx_video_batch_item"`
	ItemIndex           int    `gorm:"uniqueIndex:idx_video_batch_item"`
	TaskID              int64  `gorm:"index"`
	PublicTaskID        string `gorm:"type:varchar(191);index"`
	PublishedLogVersion int
	// DispatchedAt is the persisted "dispatch started" fence: the sender claims an
	// item by setting it before the provider call, so a crash or a second worker
	// can never turn one item into two paid generations.
	DispatchedAt int64 `gorm:"index"`
	// AcceptedAt records when the provider confirmed this position. It is the
	// acceptance fence for batches: a position can only be accepted once.
	AcceptedAt int64
	CreatedAt  int64
}

// Batch item states, mapped from the task and delivery state. They are the only
// states a caller sees; internal task statuses are not re-exported.
const (
	VideoBatchItemPending        = "pending"
	VideoBatchItemGenerating     = "generating"
	VideoBatchItemSaving         = "saving"
	VideoBatchItemCompleted      = "completed"
	VideoBatchItemFailed         = "failed"
	VideoBatchItemReconciling    = "reconciling"
	VideoBatchItemDeliveryFailed = "delivery_failed"
)

// Batch summary states, derived from the item states (see the delivery plan
// §4.2). needs_attention never blocks the other items and is not a batch
// terminal state.
const (
	VideoBatchStateProcessing     = "processing"
	VideoBatchStateCompleted      = "completed"
	VideoBatchStatePartialFailed  = "partial_failed"
	VideoBatchStateFailed         = "failed"
	VideoBatchStateNeedsAttention = "needs_attention"
)

// VideoBatchItemState projects one task onto the public item state. The task
// carries generation truth; the private delivery projection says whether the
// finished video is readable yet.
func VideoBatchItemState(task *Task) string {
	if task == nil {
		return VideoBatchItemFailed
	}
	switch task.Status {
	case TaskStatusSuccess:
		switch task.PrivateData.VideoDeliveryState {
		case "failed":
			return VideoBatchItemDeliveryFailed
		case "pending", "saving", "cleanup":
			// Generated but not readable yet: "saving", never "failed".
			return VideoBatchItemSaving
		default:
			// No delivery record (caller-managed storage) or a ready object:
			// the video is readable as soon as the task succeeded.
			return VideoBatchItemCompleted
		}
	case TaskStatusFailure:
		return VideoBatchItemFailed
	case TaskStatusReconciling, TaskStatusUnknown:
		return VideoBatchItemReconciling
	case TaskStatusSubmitting:
		// A dispatched task may have been accepted upstream without us seeing
		// the answer; one that never left is still simply pending.
		if task.PrivateData.VideoDispatchStarted {
			return VideoBatchItemReconciling
		}
		return VideoBatchItemPending
	default:
		return VideoBatchItemPending
	}
}

// VideoBatchStateFromItems applies the batch summary priority: attention first,
// then anything unfinished, then all-failed, then a mixed ending.
func VideoBatchStateFromItems(items []VideoBatchItemView) string {
	if len(items) == 0 {
		return VideoBatchStateProcessing
	}
	completed, failed := 0, 0
	for _, item := range items {
		switch item.Status {
		case VideoBatchItemCompleted:
			completed++
		case VideoBatchItemFailed:
			failed++
		case VideoBatchItemReconciling, VideoBatchItemDeliveryFailed:
			return VideoBatchStateNeedsAttention
		}
	}
	if completed+failed < len(items) {
		return VideoBatchStateProcessing
	}
	switch {
	case failed == 0:
		return VideoBatchStateCompleted
	case completed == 0:
		return VideoBatchStateFailed
	default:
		return VideoBatchStatePartialFailed
	}
}

// VideoBatchItemView is one item with the task projection the caller may see.
type VideoBatchItemView struct {
	Index        int
	TaskID       int64
	PublicTaskID string
	Status       string
	FailReason   string
}

// CreateVideoBatchWithDB writes the batch and its fixed item positions inside
// the caller's funding transaction: either the whole batch exists, or nothing.
func CreateVideoBatchWithDB(tx *gorm.DB, batch *VideoBatch, items []VideoBatchItem) error {
	now := time.Now().Unix()
	batch.CreatedAt, batch.UpdatedAt = now, now
	if err := tx.Create(batch).Error; err != nil {
		return err
	}
	for i := range items {
		items[i].BatchID = batch.ID
		items[i].CreatedAt = now
	}
	if len(items) == 0 {
		return nil
	}
	return tx.Create(&items).Error
}

// GetUserVideoBatch reads one batch the caller owns. A batch without items is
// not returned: the caller must never see a half-written acceptance.
func GetUserVideoBatch(ctx context.Context, userID int, market, batchID string) (*VideoBatch, []VideoBatchItem, error) {
	if strings.TrimSpace(batchID) == "" {
		return nil, nil, gorm.ErrRecordNotFound
	}
	db := DB.WithContext(ctx)
	var batch VideoBatch
	if err := db.Where("id = ? AND user_id = ? AND market = ?", batchID, userID, normalizeWalletMarket(market)).First(&batch).Error; err != nil {
		return nil, nil, err
	}
	var items []VideoBatchItem
	if err := db.Where("batch_id = ?", batch.ID).Order("item_index").Find(&items).Error; err != nil {
		return nil, nil, err
	}
	if len(items) == 0 {
		return nil, nil, gorm.ErrRecordNotFound
	}
	return &batch, items, nil
}

// GenerateVideoBatchID returns the public batch identity. It is deliberately a
// different prefix from task ids: a batch is never addressed as its first task.
func GenerateVideoBatchID() string {
	key, _ := common.GenerateRandomCharsKey(32)
	return "batch_" + key
}

// GetVideoBatchBySubmission finds the batch one submission claimed. A submission
// without a batch is an ordinary single-video request, not an error.
func GetVideoBatchBySubmission(ctx context.Context, submissionID string) (*VideoBatch, []VideoBatchItem, error) {
	db := DB.WithContext(ctx)
	var batch VideoBatch
	if err := db.Where("submission_id = ?", submissionID).First(&batch).Error; err != nil {
		return nil, nil, err
	}
	var items []VideoBatchItem
	if err := db.Where("batch_id = ?", batch.ID).Order("item_index").Find(&items).Error; err != nil {
		return nil, nil, err
	}
	return &batch, items, nil
}

// MarkVideoBatchItemLogPublished advances one item's log delivery progress.
// Progress moves only forward, so a replayed publisher cannot reopen work.
func MarkVideoBatchItemLogPublished(ctx context.Context, itemID int64, version int) error {
	return DB.WithContext(ctx).Model(&VideoBatchItem{}).
		Where("id = ? AND published_log_version < ?", itemID, version).
		Update("published_log_version", version).Error
}

// VideoBatchDispatchItem is one reserved item the sender still owns.
type VideoBatchDispatchItem struct {
	Batch VideoBatch
	Item  VideoBatchItem
	Task  Task
}

// ClaimVideoBatchItems returns the items of one batch that were never sent,
// oldest position first. An item whose dispatch marker is set is never returned
// again — that fence is what stops a second paid generation.
func ClaimVideoBatchItems(ctx context.Context, batchID string, limit int) ([]VideoBatchDispatchItem, error) {
	db := DB.WithContext(ctx)
	var batch VideoBatch
	if err := db.First(&batch, "id = ?", batchID).Error; err != nil {
		return nil, err
	}
	var items []VideoBatchItem
	if err := db.Where("batch_id = ? AND dispatched_at = 0", batchID).Order("item_index").Limit(limit).Find(&items).Error; err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.TaskID)
	}
	var tasks []Task
	if err := db.Where("id IN ?", ids).Find(&tasks).Error; err != nil {
		return nil, err
	}
	byID := make(map[int64]*Task, len(tasks))
	for i := range tasks {
		byID[tasks[i].ID] = &tasks[i]
	}
	out := make([]VideoBatchDispatchItem, 0, len(items))
	for _, item := range items {
		task := byID[item.TaskID]
		if task == nil || task.Status != TaskStatusSubmitting {
			// Another writer already accepted, failed or reconciled this item.
			continue
		}
		out = append(out, VideoBatchDispatchItem{Batch: batch, Item: item, Task: *task})
	}
	return out, nil
}

// MarkVideoBatchItemDispatched sets the dispatch fence and reports whether this
// caller won it. The update is conditional, so exactly one sender can proceed.
func MarkVideoBatchItemDispatched(ctx context.Context, itemID int64) (bool, error) {
	r := DB.WithContext(ctx).Model(&VideoBatchItem{}).
		Where("id = ? AND dispatched_at = 0", itemID).
		Update("dispatched_at", time.Now().Unix())
	if r.Error != nil {
		return false, r.Error
	}
	return r.RowsAffected == 1, nil
}

// VideoBatchTasksOf loads the tasks behind a set of positions, so a caller can
// project per-position usage without reading the rows one by one.
func VideoBatchTasksOf(ctx context.Context, items []VideoBatchItem) (map[int64]*Task, error) {
	byID := make(map[int64]*Task, len(items))
	if len(items) == 0 {
		return byID, nil
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.TaskID)
	}
	var tasks []Task
	if err := DB.WithContext(ctx).Where("id IN ?", ids).Find(&tasks).Error; err != nil {
		return nil, err
	}
	for i := range tasks {
		byID[tasks[i].ID] = &tasks[i]
	}
	return byID, nil
}

// VideoBatchItemViews projects the batch items onto their public state, reading
// the tasks the batch fixed at acceptance.
func VideoBatchItemViews(ctx context.Context, items []VideoBatchItem) ([]VideoBatchItemView, error) {
	views := make([]VideoBatchItemView, 0, len(items))
	if len(items) == 0 {
		return views, nil
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.TaskID)
	}
	var tasks []Task
	if err := DB.WithContext(ctx).Where("id IN ?", ids).Find(&tasks).Error; err != nil {
		return nil, err
	}
	byID := make(map[int64]*Task, len(tasks))
	for i := range tasks {
		byID[tasks[i].ID] = &tasks[i]
	}
	for _, item := range items {
		task := byID[item.TaskID]
		view := VideoBatchItemView{Index: item.ItemIndex, TaskID: item.TaskID, PublicTaskID: item.PublicTaskID}
		if task != nil && task.TaskID != "" {
			view.PublicTaskID = task.TaskID
		}
		view.Status = VideoBatchItemState(task)
		if task != nil {
			view.FailReason = task.PublicFailReason()
		}
		views = append(views, view)
	}
	return views, nil
}
