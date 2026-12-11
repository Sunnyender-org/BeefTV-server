package relay

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func init() {
	// The recovery sweep lives with the video health monitor in service; the
	// sender lives here, so register it instead of importing relay from service.
	service.RegisterVideoBatchDispatcher(DispatchVideoBatch)
}

// VideoBatchDispatchBatchSize bounds how many items one pass claims.
const VideoBatchDispatchBatchSize = 8

// VideoBatchDispatchConcurrency bounds how many provider calls one process makes
// at a time. Sending is not the generation: the videos are produced by the
// provider after the create call returns.
func VideoBatchDispatchConcurrency() int {
	configured := common.GetEnvOrDefault("VIDEO_BATCH_DISPATCH_CONCURRENCY", 2)
	if configured < 1 {
		configured = 1
	}
	// SQLite serializes writers by design: parallel positions would only deadlock
	// each other's acceptance transaction instead of sending faster.
	if common.UsingSQLite && configured > 1 {
		return 1
	}
	return configured
}

// DispatchVideoBatch sends the items of one accepted batch that were never sent.
// Acceptance (money, identity, positions) is already committed, so this pass only
// touches the provider; every item runs on its own synthetic request context and
// its own relay info, and a crash leaves the remaining items claimable rather
// than half-sent under a shared request.
func DispatchVideoBatch(ctx context.Context, batchID string) {
	claims, err := model.ClaimVideoBatchItems(ctx, batchID, VideoBatchDispatchBatchSize)
	if err != nil || len(claims) == 0 {
		return
	}
	limit := make(chan struct{}, VideoBatchDispatchConcurrency())
	done := make(chan struct{}, len(claims))
	for _, claim := range claims {
		claim := claim
		go func() {
			// One item must never take the process down with it: a panic here is
			// that item's failure, and its position stays reconcilable.
			defer func() {
				if r := recover(); r != nil {
					// A panic in a background sender is an incident: keep the stack
					// so the position can be reconciled and the cause fixed.
					common.SysError(fmt.Sprintf("video batch dispatch panic: %v\n%s", r, debug.Stack()))
				}
				done <- struct{}{}
			}()
			limit <- struct{}{}
			defer func() { <-limit }()
			// The persisted marker is the fence: a second worker that loses this
			// race must not create a second paid generation.
			won, markErr := model.MarkVideoBatchItemDispatched(ctx, claim.Item.ID)
			if markErr != nil || !won {
				return
			}
			dispatchVideoBatchItem(ctx, claim)
		}()
	}
	for range claims {
		<-done
	}
}

func dispatchVideoBatchItem(ctx context.Context, claim model.VideoBatchDispatchItem) {
	platform := constant.TaskPlatform(claim.Batch.Platform)
	adaptor := GetTaskAdaptor(platform)
	if adaptor == nil {
		return
	}
	channel, err := model.GetChannelById(claim.Batch.ChannelID, true)
	if err != nil || channel == nil {
		return
	}
	var submission model.VideoSubmission
	if err := model.DB.WithContext(ctx).First(&submission, "id = ?", claim.Batch.SubmissionID).Error; err != nil {
		return
	}
	relayCtx, _ := newVideoBatchRelayContext(ctx, claim, &submission, channel)
	info, err := relaycommon.GenRelayInfo(relayCtx, types.RelayFormatTask, nil, nil)
	if err != nil {
		return
	}
	info.InitChannelMeta(relayCtx)
	info.OriginModelName = claim.Batch.ModelName
	if upstream := strings.TrimSpace(claim.Task.Properties.UpstreamModelName); upstream != "" && upstream != info.OriginModelName {
		info.UpstreamModelName, info.IsModelMapped = upstream, true
		if info.ChannelMeta != nil {
			info.ChannelMeta.UpstreamModelName = upstream
			info.ChannelMeta.IsModelMapped = true
		}
	}
	info.PublicTaskID = claim.Task.TaskID
	info.Action = claim.Task.Action
	info.TokenId = claim.Batch.TokenID
	info.UsingGroup = claim.Batch.RoutingGroup
	info.ForcePreConsume = false
	info.DirectVideoDelivery = claim.Task.PrivateData.DirectVideoDelivery
	if data := priceDataFromTask(&claim.Task); data != nil {
		info.PriceData = *data
	}
	adaptor.Init(info)
	// The batch froze one body, but every position is its own provider task:
	// the signed callback URL has to name this position's task id.
	payload := service.VideoBatchItemPayload(claim.Batch.Payload, claim.Task.TaskID)
	result, taskErr := SendReservedVideoTaskBody(relayCtx, info, adaptor, platform, bytes.NewReader(payload))
	if taskErr != nil {
		common.SysLog(fmt.Sprintf("video batch item %s (%d) dispatch failed: %s: %s", claim.Batch.ID, claim.Item.ItemIndex, taskErr.Code, taskErr.Message))
		if handled, err := service.TryVideoFaceFallback(ctx, service.ReservedVideoTask(relayCtx), taskErr.Code); err != nil || handled {
			if err != nil {
				common.SysLog("seedance face fallback recovery pending task=" + claim.Task.TaskID)
			}
			return
		}
		// Only an explicit rejection refunds this item; anything unknown keeps the
		// money and the reservation for reconciliation, exactly like a synchronous
		// submit that lost its answer.
		service.FinishFailedVideoSubmit(relayCtx, taskErr.Message)
		return
	}
	if err := service.AcceptVideoTask(relayCtx, info, result.UpstreamTaskID, result.TaskData, result.Quota); err != nil {
		common.SysLog(fmt.Sprintf("video batch item %s (%d) acceptance failed: %v", claim.Batch.ID, claim.Item.ItemIndex, err))
		service.FinishFailedVideoSubmit(relayCtx, "video_acceptance_unknown")
	}
}

// normalizeVideoBatchPayload removes the gateway-only request count before the
// body is frozen. A pass-through adapter rebuilds the outbound body from the
// client request, so forwarding `n` would let the provider create n videos per
// position — several times what the caller paid for.
func normalizeVideoBatchPayload(payload []byte) []byte {
	if len(payload) == 0 {
		return payload
	}
	var body map[string]any
	if err := common.Unmarshal(payload, &body); err != nil || body == nil {
		return payload
	}
	changed := false
	for key := range body {
		if key == "n" || relaycommon.IsVideoCompatDecoration(key) {
			delete(body, key)
			changed = true
		}
	}
	if !changed {
		return payload
	}
	encoded, err := common.Marshal(body)
	if err != nil {
		return payload
	}
	return encoded
}

// newVideoBatchRelayContext gives one item its own request: the outbound body is
// the batch's frozen payload, the channel is the one acceptance fixed, and the
// response is written to a private recorder instead of a client connection.
func newVideoBatchRelayContext(ctx context.Context, claim model.VideoBatchDispatchItem, submission *model.VideoSubmission, channel *model.Channel) (*gin.Context, func()) {
	recorder := httptest.NewRecorder()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/videos", bytes.NewReader(claim.Batch.Payload))
	if err != nil {
		req, _ = http.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(claim.Batch.Payload))
	}
	req.Header.Set("Content-Type", "application/json")
	relayCtx, _ := gin.CreateTestContext(recorder)
	relayCtx.Request = req
	if err := middleware.SetupContextForSelectedChannel(relayCtx, channel, claim.Batch.ModelName); err != nil {
		return relayCtx, func() {}
	}
	common.SetContextKey(relayCtx, constant.ContextKeyOriginalModel, claim.Batch.ModelName)
	common.SetContextKey(relayCtx, constant.ContextKeyUsingGroup, claim.Batch.RoutingGroup)
	common.SetContextKey(relayCtx, constant.ContextKeyUserId, claim.Batch.UserID)
	common.SetContextKey(relayCtx, constant.ContextKeyTokenId, claim.Batch.TokenID)
	common.SetContextKey(relayCtx, common.RequestIdKey, submission.RequestID)
	relayCtx.Set("token_site_scope", claim.Batch.Market)
	relayCtx.Set("market", claim.Batch.Market)
	applyVideoSiteLanguage(relayCtx, claim.Batch.Market)
	relayCtx.Set(service.VideoSubmissionContextKey, submission)
	relayCtx.Set(service.VideoBatchDispatchContextKey, true)
	relayCtx.Set(service.VideoBatchContextKey, claim.Batch.ID)
	task := claim.Task
	if billing := task.PrivateData.BillingContext; billing != nil {
		if billing.WandVideoBilling != nil {
			relayCtx.Set("wand_video_billing", billing.WandVideoBilling)
		}
		relayCtx.Set("pricebook_id", billing.PricebookID)
		relayCtx.Set("pricing_version", billing.PricingVersion)
		relayCtx.Set("billing_currency", billing.BillingCurrency)
		if billing.VideoSecondBilling != nil {
			relayCtx.Set("video_second_billing", billing.VideoSecondBilling)
		}
	}
	service.SetReservedVideoTask(relayCtx, &task)
	return relayCtx, func() {}
}

// priceDataFromTask rebuilds the frozen price snapshot acceptance stored on the
// task. The dispatcher must never recompute prices: the caller already paid.
func priceDataFromTask(task *model.Task) *types.PriceData {
	context := task.PrivateData.BillingContext
	if context == nil {
		return nil
	}
	return &types.PriceData{
		ModelPrice: context.ModelPrice,
		ModelRatio: context.ModelRatio,
		OtherRatios: func() map[string]float64 {
			if context.OtherRatios == nil {
				return map[string]float64{}
			}
			return context.OtherRatios
		}(),
		UsePrice: context.PerCallBilling,
		Quota:    task.Quota,
		GroupRatioInfo: types.GroupRatioInfo{
			GroupRatio: context.GroupRatio,
		},
	}
}
