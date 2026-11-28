package sora

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/task/laoli"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"strings"
)

type laoliPrepared struct {
	plan    *laoli.Plan
	channel int
	body    []byte
}

func (a *TaskAdaptor) validateLaoli(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	fail := func(err error) *dto.TaskError {
		return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", 400)
	}
	if a.ChannelType != constant.ChannelTypeSora || info.Action == constant.TaskActionRemix {
		return fail(fmt.Errorf("Laoli only supports normal video generation"))
	}
	if cached, ok := c.Get("laoli_prepared_request"); ok {
		p := cached.(*laoliPrepared)
		if p.channel == info.ChannelId && p.plan.PublicModel == info.OriginModelName {
			a.laoli = p
			info.Action = laoliTaskAction(p.plan.Request)
			return nil
		}
	}
	spec, ok := relaycommon.RequestVideoModel(c, info)
	if !ok {
		return fail(fmt.Errorf("video price is not configured"))
	}
	spec, err := laoli.Spec(spec, info.ChannelSetting.LaoliVideo, info.WalletMarket == "enterprise")
	if err != nil {
		return fail(err)
	}
	var raw map[string]any
	if err = relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return fail(err)
	}
	plan, err := laoli.Prepare(c.Request.Context(), raw, spec, service.LaoliReferenceProbe(c))
	if err != nil {
		return fail(err)
	}
	a.laoli = &laoliPrepared{plan: plan, channel: info.ChannelId}
	c.Set("laoli_prepared_request", a.laoli)
	c.Set("task_request", relaycommon.TaskSubmitReq{Model: info.OriginModelName, Prompt: plan.Request.Prompt, Duration: plan.Request.Seconds})
	info.Action = laoliTaskAction(plan.Request)
	return nil
}

func laoliTaskAction(req laoli.Request) string {
	if len(req.References) == 0 {
		return constant.TaskActionText2Video
	}
	return constant.TaskActionReferenceGenerate
}
func (p *laoliPrepared) requestBody(ctx context.Context, model string) ([]byte, error) {
	if p.body != nil {
		return p.body, nil
	}
	hosted := map[string]string{}
	kindCounts := map[string]int{}
	for i := range p.plan.Request.References {
		r := &p.plan.Request.References[i]
		kind := strings.ToLower(strings.TrimSpace(r.Type))
		if kind == "" {
			kind = "media"
		}
		kindCounts[kind]++
		ordinal := kindCounts[kind]
		if !strings.HasPrefix(r.Source, "data:") {
			continue
		}
		cacheKey := r.Type + ":" + r.Source
		url, ok := hosted[cacheKey]
		if !ok {
			var err error
			if r.Type == "image" {
				url, err = service.HostVideoReferenceImage(ctx, r.Source)
			} else {
				url, err = service.HostVideoReferenceMedia(ctx, r.Source, r.Type)
			}
			if err != nil {
				return nil, &relaycommon.ReferenceAssetPrepError{Kind: kind, Ordinal: ordinal, Err: err}
			}
			hosted[cacheKey] = url
		}
		r.Source = url
	}
	body, err := p.plan.Body(model)
	if err != nil {
		return nil, err
	}
	p.body = body
	return body, nil
}
func (a *TaskAdaptor) estimateLaoli(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	p := a.laoli.plan
	c.Set("video_second_billing", map[string]any{"billing_mode": "video_seconds", "resolution": p.Request.Resolution, "output_seconds": p.Request.Seconds, "output_price_cny": p.Cost / float64(p.Request.Seconds), "provider": "laoli"})
	c.Set("billing_currency", "CNY")
	c.Set("pricebook_id", "laoli_video_channel")
	if info.WalletMarket == "enterprise" {
		c.Set("pricebook_id", "laoli_video_channel_enterprise")
	}
	rates := info.ChannelSetting.LaoliVideo.Prices
	if info.WalletMarket == "enterprise" {
		rates = info.ChannelSetting.LaoliVideo.EnterprisePrices
	}
	encoded, _ := common.Marshal(rates)
	c.Set("pricing_version", fmt.Sprintf("laoli-%x", sha256.Sum256(encoded)))
	info.PriceData.OtherRatios = nil
	info.PriceData.FreeModel = false
	info.PriceData.ModelPrice = 1
	info.PriceData.ModelRatio = 0
	info.PriceData.CompletionRatio = 0
	info.PriceData.UsePrice = true
	info.PriceData.Quota = common.QuotaFromFloat(common.QuotaPerUnit)
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.PriceData.GroupRatioInfo.GroupSpecialRatio = -1
	info.PriceData.GroupRatioInfo.HasSpecialRatio = false
	return map[string]float64{"billable_units": p.Cost}
}

// Laoli documents seconds as either a string or an integer. It is not used for
// settlement: the accepted request's seconds and rate are already frozen.
func decodeVideoResponse(data []byte, response *responseTask, laoliProvider bool) error {
	if !laoliProvider {
		return common.Unmarshal(data, response)
	}
	var fields map[string]any
	if err := common.Unmarshal(data, &fields); err != nil {
		return err
	}
	delete(fields, "seconds")
	data, err := common.Marshal(fields)
	if err != nil {
		return err
	}
	return common.Unmarshal(data, response)
}
