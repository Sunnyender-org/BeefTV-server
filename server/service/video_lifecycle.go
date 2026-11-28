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
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const (
	seedanceVideoListDefaultLimit   = 20
	seedanceVideoListMaxLimit       = 100
	seedanceVideoListScanBatch      = 50
	seedanceVideoListMaxScanBatches = 20
	seedanceVideoUpstreamTimeout    = 15 * time.Second
	seedanceVideoUpstreamBodyLimit  = 1 << 20
)

var (
	errSeedanceVideoNotFound    = errors.New("task not found")
	errSeedanceVideoRunning     = errors.New("task is running")
	errSeedanceVideoCompleted   = errors.New("task already completed")
	errSeedanceVideoUpstream    = errors.New("upstream delete failed")
	errSeedanceVideoTimeout     = errors.New("upstream timed out")
	errSeedanceVideoUnconfirmed = errors.New("task status could not be confirmed")
	errSeedanceVideoCursor      = errors.New("invalid cursor")
)

// SeedanceVideoError is the public lifecycle failure. Message is caller-safe.
type SeedanceVideoError struct {
	Status  int
	Message string
	err     error
}

func (e *SeedanceVideoError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *SeedanceVideoError) Unwrap() error { return e.err }

func seedanceVideoErr(status int, message string, err error) *SeedanceVideoError {
	return &SeedanceVideoError{Status: status, Message: message, err: err}
}

type SeedanceVideoListQuery struct {
	UserID        int
	TokenID       int
	Limit         int
	AfterTaskID   string
	Cursor        string
	OrderAsc      bool
	Model         string
	AllowedModels map[string]bool
	ModelLimited  bool
}

type SeedanceVideoListPage struct {
	Tasks      []*model.Task
	HasMore    bool
	NextCursor string
}

const seedanceListCursorVersion = 1

type seedanceListCursor struct {
	V int    `json:"v"`
	O string `json:"o"`
	P int64  `json:"p"`
	M string `json:"m,omitempty"`
}

type seedanceUpstreamClient interface {
	GetStatus(ctx context.Context, baseURL, key, upstreamTaskID, proxy string) (status string, code int, err error)
	Delete(ctx context.Context, baseURL, key, upstreamTaskID, proxy string) (code int, err error)
}

var seedanceUpstream seedanceUpstreamClient = nativeSeedanceUpstream{}

type nativeSeedanceUpstream struct{}

type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
	once   sync.Once
}

func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.cancel)
	return err
}

func (nativeSeedanceUpstream) GetStatus(ctx context.Context, baseURL, key, upstreamTaskID, proxy string) (string, int, error) {
	resp, err := seedanceUpstreamDo(ctx, http.MethodGet, seedanceTaskURL(baseURL, upstreamTaskID), key, proxy)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, seedanceVideoUpstreamBodyLimit))
	if resp.StatusCode == http.StatusNotFound {
		return "", resp.StatusCode, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", resp.StatusCode, errSeedanceVideoUpstream
	}
	var parsed struct {
		Status string `json:"status"`
	}
	if err := common.Unmarshal(body, &parsed); err != nil || strings.TrimSpace(parsed.Status) == "" {
		return "", resp.StatusCode, errSeedanceVideoUpstream
	}
	return parsed.Status, resp.StatusCode, nil
}

func (nativeSeedanceUpstream) Delete(ctx context.Context, baseURL, key, upstreamTaskID, proxy string) (int, error) {
	resp, err := seedanceUpstreamDo(ctx, http.MethodDelete, seedanceTaskURL(baseURL, upstreamTaskID), key, proxy)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, seedanceVideoUpstreamBodyLimit))
	return resp.StatusCode, nil
}

func seedanceTaskURL(baseURL, upstreamTaskID string) string {
	return strings.TrimRight(baseURL, "/") + "/api/v3/contents/generations/tasks/" + url.PathEscape(upstreamTaskID)
}

func seedanceUpstreamDo(ctx context.Context, method, rawURL, key, proxy string) (*http.Response, error) {
	if GetHttpClient() == nil {
		InitHttpClient()
	}
	client, err := GetHttpClientWithProxy(proxy)
	if err != nil || client == nil {
		return nil, errSeedanceVideoUpstream
	}
	reqCtx, cancel := context.WithTimeout(ctx, seedanceVideoUpstreamTimeout)
	req, err := http.NewRequestWithContext(reqCtx, method, rawURL, nil)
	if err != nil {
		cancel()
		return nil, errSeedanceVideoUpstream
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil {
		ctxErr := reqCtx.Err()
		cancel()
		if ctxErr != nil {
			return nil, errSeedanceVideoTimeout
		}
		return nil, errSeedanceVideoUpstream
	}
	resp.Body = &cancelOnCloseBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

func ListOwnedSeedanceVideos(ctx context.Context, q SeedanceVideoListQuery) (*SeedanceVideoListPage, *SeedanceVideoError) {
	_ = ctx
	empty := &SeedanceVideoListPage{Tasks: []*model.Task{}}
	if q.UserID <= 0 || q.TokenID <= 0 {
		return nil, seedanceVideoErr(http.StatusUnauthorized, "task not found", errSeedanceVideoNotFound)
	}
	if strings.TrimSpace(q.AfterTaskID) != "" && strings.TrimSpace(q.Cursor) != "" {
		return nil, seedanceVideoErr(http.StatusBadRequest, "use after or cursor", errSeedanceVideoCursor)
	}
	if q.ModelLimited && len(q.AllowedModels) == 0 {
		return empty, nil
	}
	if q.Model != "" && !modelAllowedByToken(q.ModelLimited, q.AllowedModels, q.Model) {
		return empty, nil
	}
	limit := q.Limit
	if limit <= 0 {
		limit = seedanceVideoListDefaultLimit
	}
	if limit > seedanceVideoListMaxLimit {
		limit = seedanceVideoListMaxLimit
	}
	afterID := int64(0)
	if q.Cursor != "" {
		pos, err := decodeSeedanceListCursor(q.Cursor, q.OrderAsc, q.Model)
		if err != nil {
			return nil, seedanceVideoErr(http.StatusBadRequest, "invalid cursor", errSeedanceVideoCursor)
		}
		afterID = pos
	} else if q.AfterTaskID != "" {
		cursorTask, exist, err := model.GetByTaskIdAndToken(q.UserID, q.TokenID, q.AfterTaskID)
		if err != nil {
			return nil, seedanceVideoErr(http.StatusInternalServerError, "Failed to query task", err)
		}
		if !exist || cursorTask == nil {
			return empty, nil
		}
		afterID = cursorTask.ID
	}
	matched := make([]*model.Task, 0, limit+1)
	scanID := afterID
	var lastScannedID int64
	batches := 0
	lastBatchFull := false
	for batches < seedanceVideoListMaxScanBatches && len(matched) < limit+1 {
		batch, err := model.ListUserPlatformsTasks(q.UserID, []constant.TaskPlatform{model.DoubaoVideoTaskPlatform(), constant.TaskPlatform("55")}, scanID, seedanceVideoListScanBatch, q.OrderAsc)
		if err != nil {
			return nil, seedanceVideoErr(http.StatusInternalServerError, "Failed to query task", err)
		}
		batches++
		if len(batch) == 0 {
			lastBatchFull = false
			break
		}
		lastBatchFull = len(batch) == seedanceVideoListScanBatch
		for _, task := range batch {
			lastScannedID = task.ID
			scanID = task.ID
			if !seedanceVideoVisibleToCaller(task, q) {
				continue
			}
			matched = append(matched, task)
			if len(matched) >= limit+1 {
				break
			}
		}
		if !lastBatchFull {
			break
		}
	}
	page := &SeedanceVideoListPage{Tasks: matched}
	if len(matched) > limit {
		page.HasMore = true
		page.NextCursor = encodeSeedanceListCursor(matched[limit-1].ID, q.OrderAsc, q.Model)
		page.Tasks = matched[:limit]
	} else if lastBatchFull && batches >= seedanceVideoListMaxScanBatches && lastScannedID > 0 {
		page.HasMore = true
		page.NextCursor = encodeSeedanceListCursor(lastScannedID, q.OrderAsc, q.Model)
	}
	if page.HasMore && page.NextCursor == "" {
		page.HasMore = false
	}
	return page, nil
}

func encodeSeedanceListCursor(id int64, asc bool, modelName string) string {
	if id <= 0 {
		return ""
	}
	cur := seedanceListCursor{V: seedanceListCursorVersion, O: "d", P: id, M: strings.TrimSpace(modelName)}
	if asc {
		cur.O = "a"
	}
	raw, err := common.Marshal(cur)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSeedanceListCursor(raw string, asc bool, modelName string) (int64, error) {
	if len(raw) > 4096 {
		return 0, errSeedanceVideoCursor
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(payload) == 0 {
		return 0, errSeedanceVideoCursor
	}
	var cur seedanceListCursor
	if err := common.Unmarshal(payload, &cur); err != nil {
		return 0, errSeedanceVideoCursor
	}
	want := "d"
	if asc {
		want = "a"
	}
	if cur.V != seedanceListCursorVersion || cur.O != want || cur.P <= 0 {
		return 0, errSeedanceVideoCursor
	}
	if strings.TrimSpace(cur.M) != strings.TrimSpace(modelName) {
		return 0, errSeedanceVideoCursor
	}
	return cur.P, nil
}

func DeleteOwnedSeedanceVideo(ctx context.Context, userID, tokenID int, taskID string, allowedModels map[string]bool, modelLimited bool) (*model.Task, *SeedanceVideoError) {
	if userID <= 0 || tokenID <= 0 || strings.TrimSpace(taskID) == "" {
		return nil, seedanceVideoErr(http.StatusNotFound, "Task not found", errSeedanceVideoNotFound)
	}
	task, exist, err := model.GetByTaskIdAndToken(userID, tokenID, taskID)
	if err != nil {
		return nil, seedanceVideoErr(http.StatusInternalServerError, "Failed to query task", err)
	}
	if !exist || task == nil || !isSeedanceLifecycleTask(task) || !modelAllowedByToken(modelLimited, allowedModels, seedanceTaskModelName(task)) {
		return nil, seedanceVideoErr(http.StatusNotFound, "Task not found", errSeedanceVideoNotFound)
	}
	if task.ResultHidden() {
		return task, nil
	}
	if task.Properties.VideoProvider == "laoli" {
		// Laoli has no documented cancellation API. Never refund a still-running
		// generation or send an Ark DELETE against its unrelated endpoint.
		if task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure {
			return nil, seedanceVideoErr(http.StatusConflict, "This task cannot be cancelled after submission", errSeedanceVideoRunning)
		}
		if err := persistSeedanceHidden(task); err != nil {
			return nil, err
		}
		return task, nil
	}
	switch task.Status {
	case model.TaskStatusSuccess, model.TaskStatusFailure:
		return hideSeedanceTerminalTask(ctx, task)
	case model.TaskStatusInProgress:
		return cancelOrRejectSeedanceTask(ctx, task)
	default:
		return cancelOrRejectSeedanceTask(ctx, task)
	}
}

func hideSeedanceTerminalTask(ctx context.Context, task *model.Task) (*model.Task, *SeedanceVideoError) {
	if err := deleteSeedanceUpstreamRecord(ctx, task, true); err != nil {
		return nil, err
	}
	if hideErr := persistSeedanceHidden(task); hideErr != nil {
		return nil, hideErr
	}
	return task, nil
}

func cancelOrRejectSeedanceTask(ctx context.Context, task *model.Task) (*model.Task, *SeedanceVideoError) {
	nativeStatus, fetchErr := fetchSeedanceNativeStatus(ctx, task)
	if fetchErr != nil {
		return nil, fetchErr
	}
	switch nativeStatus {
	case "succeeded":
		return nil, seedanceVideoErr(http.StatusConflict, "Task already completed", errSeedanceVideoCompleted)
	case "running":
		return nil, seedanceVideoErr(http.StatusConflict, "This task cannot be cancelled while it is running", errSeedanceVideoRunning)
	case "queued", "pending":
		if delErr := deleteSeedanceUpstreamRecord(ctx, task, false); delErr != nil {
			return nil, delErr
		}
		return confirmSeedanceCancel(ctx, task)
	case "failed", "expired", "cancelled":
		return failHiddenSeedanceTask(ctx, task, "video task "+nativeStatus)
	default:
		return nil, seedanceVideoErr(http.StatusConflict, "Task status could not be confirmed", errSeedanceVideoUnconfirmed)
	}
}

func confirmSeedanceCancel(ctx context.Context, task *model.Task) (*model.Task, *SeedanceVideoError) {
	confirmed, fetchErr := fetchSeedanceNativeStatus(ctx, task)
	if fetchErr != nil {
		return nil, fetchErr
	}
	switch confirmed {
	case "cancelled", "failed", "expired":
		return failHiddenSeedanceTask(ctx, task, "video task "+confirmed)
	case "succeeded":
		return nil, seedanceVideoErr(http.StatusConflict, "Task already completed", errSeedanceVideoCompleted)
	case "running":
		return nil, seedanceVideoErr(http.StatusConflict, "This task cannot be cancelled while it is running", errSeedanceVideoRunning)
	default:
		return nil, seedanceVideoErr(http.StatusConflict, "Task status could not be confirmed", errSeedanceVideoUnconfirmed)
	}
}

func failHiddenSeedanceTask(ctx context.Context, task *model.Task, reason string) (*model.Task, *SeedanceVideoError) {
	fresh, exist, err := model.GetByTaskIdAndToken(task.UserId, task.PrivateData.TokenId, task.TaskID)
	if err != nil {
		return nil, seedanceVideoErr(http.StatusInternalServerError, "Failed to query task", err)
	}
	if !exist || fresh == nil {
		return nil, seedanceVideoErr(http.StatusNotFound, "Task not found", errSeedanceVideoNotFound)
	}
	if fresh.Status == model.TaskStatusSuccess {
		return nil, seedanceVideoErr(http.StatusConflict, "Task already completed", errSeedanceVideoCompleted)
	}
	if fresh.ResultHidden() && fresh.Status == model.TaskStatusFailure {
		return fresh, nil
	}
	from := fresh.Status
	fresh.Status = model.TaskStatusFailure
	fresh.Progress = "100%"
	fresh.FinishTime = common.GetTimestamp()
	fresh.FailReason = reason
	fresh.Properties.Deleted = true
	won, err := FinalizeTaskBilling(ctx, fresh, from, 0, reason)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("seedance video cancel billing failed for %s", task.TaskID))
		return nil, seedanceVideoErr(http.StatusInternalServerError, "Failed to cancel task", err)
	}
	if !won {
		latest, _, loadErr := model.GetByTaskIdAndToken(task.UserId, task.PrivateData.TokenId, task.TaskID)
		if loadErr != nil {
			return nil, seedanceVideoErr(http.StatusInternalServerError, "Failed to query task", loadErr)
		}
		if latest != nil && latest.Status == model.TaskStatusSuccess {
			return nil, seedanceVideoErr(http.StatusConflict, "Task already completed", errSeedanceVideoCompleted)
		}
		if latest != nil && latest.ResultHidden() {
			return latest, nil
		}
		return nil, seedanceVideoErr(http.StatusConflict, "Task already completed", errSeedanceVideoCompleted)
	}
	return fresh, nil
}

func persistSeedanceHidden(task *model.Task) *SeedanceVideoError {
	fresh, exist, err := model.GetByTaskIdAndToken(task.UserId, task.PrivateData.TokenId, task.TaskID)
	if err != nil {
		return seedanceVideoErr(http.StatusInternalServerError, "Failed to query task", err)
	}
	if !exist || fresh == nil {
		return seedanceVideoErr(http.StatusNotFound, "Task not found", errSeedanceVideoNotFound)
	}
	if fresh.ResultHidden() {
		*task = *fresh
		return nil
	}
	won, err := fresh.HideTaskResult()
	if err != nil {
		return seedanceVideoErr(http.StatusInternalServerError, "Failed to update task", err)
	}
	if !won {
		latest, _, loadErr := model.GetByTaskIdAndToken(task.UserId, task.PrivateData.TokenId, task.TaskID)
		if loadErr == nil && latest != nil && latest.ResultHidden() {
			*task = *latest
			return nil
		}
		return seedanceVideoErr(http.StatusConflict, "Task already completed", errSeedanceVideoCompleted)
	}
	reloaded, _, loadErr := model.GetByTaskIdAndToken(task.UserId, task.PrivateData.TokenId, task.TaskID)
	if loadErr == nil && reloaded != nil {
		*task = *reloaded
	} else {
		*task = *fresh
	}
	return nil
}

func fetchSeedanceOfficialTaskID(ctx context.Context, task *model.Task) string {
	if task == nil {
		return ""
	}
	upstreamID := strings.TrimSpace(task.PrivateData.UpstreamTaskID)
	if upstreamID == "" || model.LooksLikeOfficialVideoTaskID(upstreamID) || strings.HasPrefix(upstreamID, "task_") {
		return ""
	}
	baseURL, key, proxy, credErr := seedanceTaskChannelCreds(task)
	if credErr != nil {
		return ""
	}
	resp, err := seedanceUpstreamDo(ctx, http.MethodGet, seedanceTaskURL(baseURL, upstreamID), key, proxy)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, seedanceVideoUpstreamBodyLimit))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	var parsed struct {
		ID string `json:"id"`
	}
	if err := common.Unmarshal(body, &parsed); err != nil {
		return ""
	}
	if !model.LooksLikeOfficialVideoTaskID(parsed.ID) {
		return ""
	}
	return strings.TrimSpace(parsed.ID)
}

func EnsureOfficialVideoTaskID(ctx context.Context, task *model.Task) string {
	if task == nil {
		return ""
	}
	if err := model.PersistOfficialVideoTaskID(task); err != nil {
		logger.LogError(ctx, "persist official video task id failed for "+task.TaskID)
	}
	if official := model.OfficialVideoTaskID(task); official != "" {
		return official
	}
	fetched := fetchSeedanceOfficialTaskID(ctx, task)
	if fetched == "" {
		return ""
	}
	if err := model.SaveOfficialVideoTaskID(task, fetched); err != nil {
		logger.LogError(ctx, "persist fetched official video task id failed for "+task.TaskID)
	}
	return fetched
}

func fetchSeedanceNativeStatus(ctx context.Context, task *model.Task) (string, *SeedanceVideoError) {
	upstreamID := strings.TrimSpace(task.PrivateData.UpstreamTaskID)
	if upstreamID == "" {
		return "", seedanceVideoErr(http.StatusConflict, "Task status could not be confirmed", errSeedanceVideoUnconfirmed)
	}
	baseURL, key, proxy, err := seedanceTaskChannelCreds(task)
	if err != nil {
		return "", err
	}
	status, code, callErr := seedanceUpstream.GetStatus(ctx, baseURL, key, upstreamID, proxy)
	if callErr != nil {
		if errors.Is(callErr, errSeedanceVideoTimeout) {
			return "", seedanceVideoErr(http.StatusGatewayTimeout, "Upstream timed out", errSeedanceVideoTimeout)
		}
		logger.LogError(ctx, fmt.Sprintf("seedance video status fetch failed for %s", task.TaskID))
		return "", seedanceVideoErr(http.StatusBadGateway, "Failed to cancel task", errSeedanceVideoUpstream)
	}
	if code == http.StatusNotFound {
		return "", seedanceVideoErr(http.StatusConflict, "Task status could not be confirmed", errSeedanceVideoUnconfirmed)
	}
	if code < 200 || code >= 300 {
		return "", seedanceVideoErr(http.StatusBadGateway, "Failed to cancel task", errSeedanceVideoUpstream)
	}
	return status, nil
}

func deleteSeedanceUpstreamRecord(ctx context.Context, task *model.Task, notFoundOK bool) *SeedanceVideoError {
	upstreamID := strings.TrimSpace(task.PrivateData.UpstreamTaskID)
	if upstreamID == "" {
		if notFoundOK {
			return nil
		}
		return seedanceVideoErr(http.StatusConflict, "Task status could not be confirmed", errSeedanceVideoUnconfirmed)
	}
	baseURL, key, proxy, err := seedanceTaskChannelCreds(task)
	if err != nil {
		return err
	}
	code, callErr := seedanceUpstream.Delete(ctx, baseURL, key, upstreamID, proxy)
	if callErr != nil {
		if errors.Is(callErr, errSeedanceVideoTimeout) {
			return seedanceVideoErr(http.StatusGatewayTimeout, "Upstream timed out", errSeedanceVideoTimeout)
		}
		logger.LogError(ctx, fmt.Sprintf("seedance video delete failed for %s", task.TaskID))
		return seedanceVideoErr(http.StatusBadGateway, "Failed to delete task", errSeedanceVideoUpstream)
	}
	if code == http.StatusOK || code == http.StatusNoContent {
		return nil
	}
	if code == http.StatusNotFound && notFoundOK {
		return nil
	}
	if code == http.StatusNotFound {
		return seedanceVideoErr(http.StatusConflict, "Task status could not be confirmed", errSeedanceVideoUnconfirmed)
	}
	if code == http.StatusBadRequest || code == http.StatusConflict {
		return seedanceVideoErr(http.StatusConflict, "This task cannot be cancelled while it is running", errSeedanceVideoRunning)
	}
	logger.LogError(ctx, fmt.Sprintf("seedance video delete rejected for %s with status %d", task.TaskID, code))
	return seedanceVideoErr(http.StatusBadGateway, "Failed to delete task", errSeedanceVideoUpstream)
}

func seedanceTaskChannelCreds(task *model.Task) (baseURL, key, proxy string, apiErr *SeedanceVideoError) {
	if task == nil || task.ChannelId <= 0 {
		return "", "", "", seedanceVideoErr(http.StatusBadGateway, "Failed to delete task", errSeedanceVideoUpstream)
	}
	channel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil || channel == nil {
		return "", "", "", seedanceVideoErr(http.StatusBadGateway, "Failed to delete task", errSeedanceVideoUpstream)
	}
	if channel.Type != constant.ChannelTypeDoubaoVideo {
		return "", "", "", seedanceVideoErr(http.StatusNotFound, "Task not found", errSeedanceVideoNotFound)
	}
	baseURL = channel.GetBaseURL()
	key = strings.TrimSpace(task.PrivateData.Key)
	if key == "" {
		if channel.ChannelInfo.IsMultiKey {
			return "", "", "", seedanceVideoErr(http.StatusBadGateway, "Failed to delete task", errSeedanceVideoUpstream)
		}
		key = channel.Key
	}
	if strings.TrimSpace(baseURL) == "" || strings.TrimSpace(key) == "" {
		return "", "", "", seedanceVideoErr(http.StatusBadGateway, "Failed to delete task", errSeedanceVideoUpstream)
	}
	return baseURL, key, channel.GetSetting().Proxy, nil
}

func seedanceVideoVisibleToCaller(task *model.Task, q SeedanceVideoListQuery) bool {
	if task == nil || task.ResultHidden() {
		return false
	}
	if task.PrivateData.TokenId != q.TokenID {
		return false
	}
	if !isSeedanceLifecycleTask(task) {
		return false
	}
	if !modelAllowedByToken(q.ModelLimited, q.AllowedModels, seedanceTaskModelName(task)) {
		return false
	}
	if q.Model != "" && seedanceTaskModelName(task) != q.Model {
		return false
	}
	return true
}

func isSeedanceType54Task(task *model.Task) bool {
	return task != nil && task.Platform == model.DoubaoVideoTaskPlatform() && isSeedanceType54Model(seedanceTaskModelName(task))
}

func seedanceTaskModelName(task *model.Task) string {
	if task == nil {
		return ""
	}
	if name := strings.TrimSpace(task.Properties.OriginModelName); name != "" {
		return name
	}
	if task.PrivateData.BillingContext != nil {
		if name := strings.TrimSpace(task.PrivateData.BillingContext.OriginModelName); name != "" {
			return name
		}
	}
	return strings.TrimSpace(task.Properties.UpstreamModelName)
}

func isSeedanceType54Model(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	if spec, ok := ratio_setting.ConfiguredVideoModel(name); ok && spec.Payload == "seedance" && spec.Pricing.Mode == "tokens" {
		return true
	}
	if spec, ok := ratio_setting.ConfiguredVideoModel(name + "-self-developed"); ok && spec.Payload == "seedance" && spec.Pricing.Mode == "tokens" {
		return true
	}
	return len(ratio_setting.SeedancePriceTiers(name)) > 0
}

func modelAllowedByToken(limited bool, allowed map[string]bool, name string) bool {
	if !limited {
		return true
	}
	if name == "" || allowed == nil {
		return false
	}
	return allowed[name]
}

func isSeedanceLifecycleTask(task *model.Task) bool {
	return isSeedanceType54Task(task) || task != nil && task.Properties.VideoProvider == "laoli" && (seedanceTaskModelName(task) == "seedance-2.0" || seedanceTaskModelName(task) == "seedance-2.5")
}
