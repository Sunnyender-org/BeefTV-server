package doubao

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/samber/lo"
)

// NormalizeSeedanceRequest shares the public field precedence and ordered
// references with alternate transports. It does not choose a supplier route.
func NormalizeSeedanceRequest(c *gin.Context, info *relaycommon.RelayInfo, req *relaycommon.TaskSubmitReq) (*requestPayload, error) {
	a := &TaskAdaptor{}
	body, err := a.convertToRequestPayload(c, info, req)
	if err == nil {
		a.applyCatalogResolution(body, c, info)
		err = a.catalogPayloadError(body, c, info)
	}
	return body, err
}

func (a *TaskAdaptor) convertToRequestPayload(c *gin.Context, info *relaycommon.RelayInfo, req *relaycommon.TaskSubmitReq) (*requestPayload, error) {
	raw := map[string]any{}
	if c != nil && c.Request != nil {
		if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
			return nil, err
		}
	} else if req != nil {
		raw = relaycommon.SeedanceRawFromSubmit(*req)
	}
	var operationSpec ratio_setting.VideoModelSpec
	if c != nil && info != nil {
		operationSpec, _ = relaycommon.RequestVideoCapability(c, info)
	}
	if err := relaycommon.NormalizeSeedanceOperation(operationSpec, raw); err != nil {
		return nil, err
	}
	eff, err := relaycommon.ParseSeedanceEffective(raw)
	if err != nil {
		return nil, err
	}
	if eff.MetadataModel {
		return nil, errors.New("metadata.model is not supported")
	}
	if eff.HasDraftTask() {
		if eff.Draft != nil && *eff.Draft {
			return nil, errors.New("draft cannot be combined with draft_task_id")
		}
		if eff.HasMedia() {
			return nil, errors.New("draft_task_id does not accept media references")
		}
		draftID := strings.TrimSpace(*eff.DraftTaskID)
		if c != nil {
			if resolved := strings.TrimSpace(c.GetString("resolved_draft_task_id")); resolved != "" {
				draftID = resolved
			}
		}
		r := requestPayload{
			Model:       authorizedSeedanceModel(info, req),
			DraftTaskID: draftID,
			Content: []ContentItem{
				{
					Type:      "draft_task",
					DraftTask: &DraftTask{ID: draftID},
				},
			},
		}
		applySeedanceDraftTaskEffective(&r, eff)
		applyVideoCallbackFallback(&r, eff, info)
		return &r, nil
	}
	content, err := contentItems(eff.Items)
	if err != nil {
		return nil, errors.Wrap(err, "invalid content")
	}
	r := requestPayload{
		Model:   authorizedSeedanceModel(info, req),
		Content: content,
	}
	applySeedanceEffective(&r, eff)
	applyVideoCallbackFallback(&r, eff, info)
	if r.Duration != nil && !allowedTaskDuration(int(*r.Duration)) {
		return nil, errors.New("duration must be a positive bounded integer")
	}
	prompt := ""
	if req != nil {
		prompt = req.Prompt
	}
	// Normalization derives the compatibility prompt from native text items.
	// Preserve their positions when no different prompt overrides them.
	var texts []string
	for _, item := range r.Content {
		if item.Type == "text" {
			texts = append(texts, item.Text)
		}
	}
	if len(texts) == 0 || strings.Join(texts, "\n") != prompt {
		r.Content = lo.Reject(r.Content, func(item ContentItem, _ int) bool { return item.Type == "text" })
		r.Content = append(r.Content, ContentItem{Type: "text", Text: prompt})
	}
	for i := len(r.Content) - 1; i >= 0; i-- {
		if r.Content[i].Type == "text" {
			r.Content[i].Text = eff.AppendImageLabels(r.Content[i].Text)
			break
		}
	}
	return &r, nil
}

// applyVideoCallbackFallback gives every managed submission a provider callback
// unless the caller asked for one of its own. The callbacks are the only way to
// recover the upstream task id when the synchronous create response is lost, so
// they are attached where the request body is actually built, which covers the
// online experience, the batch dispatcher and the public /v1/videos paths alike.
func applyVideoCallbackFallback(r *requestPayload, eff relaycommon.SeedanceEffective, info *relaycommon.RelayInfo) {
	// A present-but-blank value is not a choice. Callers that template every
	// optional field would otherwise switch the platform's only recovery path
	// off for themselves, and whitespace would be sent as a usable-looking URL.
	if eff.CallbackURL != nil {
		if strings.TrimSpace(*eff.CallbackURL) != "" {
			return
		}
		r.CallbackURL = ""
	}
	// TaskRelayInfo is an embedded pointer: reading PublicTaskID through a nil
	// one panics, and estimation paths can run without it.
	if info == nil || info.TaskRelayInfo == nil {
		return
	}
	r.CallbackURL = service.VideoCallbackURL(info.PublicTaskID)
}

func applySeedanceEffective(r *requestPayload, eff relaycommon.SeedanceEffective) {
	if eff.Duration != nil {
		r.Duration = lo.ToPtr(dto.IntValue(*eff.Duration))
	}
	if eff.Resolution != nil {
		r.Resolution = *eff.Resolution
	}
	if eff.Ratio != nil {
		r.Ratio = *eff.Ratio
	}
	if eff.OmniReferenceTaskType != nil {
		r.OmniReferenceTaskType = *eff.OmniReferenceTaskType
	}
	if eff.OutputFormat != nil {
		r.OutputFormat = *eff.OutputFormat
	}
	if eff.CallbackURL != nil {
		r.CallbackURL = *eff.CallbackURL
	}
	if eff.SafetyIdentifier != nil {
		r.SafetyIdentifier = *eff.SafetyIdentifier
	}
	if eff.ServiceTier != nil {
		r.ServiceTier = *eff.ServiceTier
	}
	if eff.GenerateAudio != nil {
		r.GenerateAudio = lo.ToPtr(dto.BoolValue(*eff.GenerateAudio))
	}
	if eff.ReturnLastFrame != nil {
		r.ReturnLastFrame = lo.ToPtr(dto.BoolValue(*eff.ReturnLastFrame))
	}
	if eff.Watermark != nil {
		r.Watermark = lo.ToPtr(dto.BoolValue(*eff.Watermark))
	}
	if eff.CameraFixed != nil {
		r.CameraFixed = lo.ToPtr(dto.BoolValue(*eff.CameraFixed))
	}
	if eff.Draft != nil {
		r.Draft = lo.ToPtr(dto.BoolValue(*eff.Draft))
	}
	if eff.Priority != nil {
		r.Priority = lo.ToPtr(dto.IntValue(*eff.Priority))
	}
	if eff.ExecutionExpiresAfter != nil {
		r.ExecutionExpiresAfter = lo.ToPtr(dto.IntValue(*eff.ExecutionExpiresAfter))
	}
	if eff.Seed != nil {
		r.Seed = lo.ToPtr(dto.IntValue(*eff.Seed))
	}
	if eff.Frames != nil {
		r.Frames = lo.ToPtr(dto.IntValue(*eff.Frames))
	}
	for _, tool := range eff.Tools {
		r.Tools = append(r.Tools, struct {
			Type string `json:"type,omitempty"`
		}{Type: tool})
	}
}

func applySeedanceDraftTaskEffective(r *requestPayload, eff relaycommon.SeedanceEffective) {
	if eff.Resolution != nil {
		r.Resolution = *eff.Resolution
	}
	if eff.OutputFormat != nil {
		r.OutputFormat = *eff.OutputFormat
	}
	if eff.CallbackURL != nil {
		r.CallbackURL = *eff.CallbackURL
	}
	if eff.SafetyIdentifier != nil {
		r.SafetyIdentifier = *eff.SafetyIdentifier
	}
	if eff.ServiceTier != nil {
		r.ServiceTier = *eff.ServiceTier
	}
	if eff.ReturnLastFrame != nil {
		r.ReturnLastFrame = lo.ToPtr(dto.BoolValue(*eff.ReturnLastFrame))
	}
	if eff.Watermark != nil {
		r.Watermark = lo.ToPtr(dto.BoolValue(*eff.Watermark))
	}
	if eff.Priority != nil {
		r.Priority = lo.ToPtr(dto.IntValue(*eff.Priority))
	}
	if eff.ExecutionExpiresAfter != nil {
		r.ExecutionExpiresAfter = lo.ToPtr(dto.IntValue(*eff.ExecutionExpiresAfter))
	}
	if eff.Seed != nil {
		r.Seed = lo.ToPtr(dto.IntValue(*eff.Seed))
	}
}

func contentItems(items []map[string]any) ([]ContentItem, error) {
	out := make([]ContentItem, 0, len(items))
	raw, err := common.Marshal(items)
	if err != nil || len(items) == 0 {
		return out, err
	}
	err = common.Unmarshal(raw, &out)
	return out, err
}

func allowedTaskDuration(n int) bool {
	return n == -1 || (n > 0 && n <= relaycommon.MaxTaskDurationSeconds)
}

func authorizedSeedanceModel(info *relaycommon.RelayInfo, req *relaycommon.TaskSubmitReq) string {
	if info != nil && info.ChannelMeta != nil && info.IsModelMapped && strings.TrimSpace(info.UpstreamModelName) != "" {
		return info.UpstreamModelName
	}
	if info != nil && strings.TrimSpace(info.OriginModelName) != "" {
		return info.OriginModelName
	}
	if req != nil {
		return req.Model
	}
	return ""
}

func (a *TaskAdaptor) applyCatalogResolution(body *requestPayload, c *gin.Context, info *relaycommon.RelayInfo) {
	if body == nil || strings.TrimSpace(body.Resolution) != "" || c == nil || info == nil {
		return
	}
	spec, ok := relaycommon.RequestVideoCapability(c, info)
	if !ok {
		return
	}
	var draft *bool
	if body.Draft != nil {
		v := bool(*body.Draft)
		draft = &v
	}
	body.Resolution = spec.EffectiveDefaultResolution(draft)
}

func (a *TaskAdaptor) catalogPayloadError(body *requestPayload, c *gin.Context, info *relaycommon.RelayInfo) error {
	if body != nil && info != nil {
		upstream := body.Model
		if info.ChannelMeta != nil && info.UpstreamModelName != "" {
			upstream = info.UpstreamModelName
		}
		// The first validation precedes mapping. The final body always verifies
		// the mapped family, including the owner-approved official fallback.
		portrait := ratio_setting.SeedancePortraitBase(info.OriginModelName) != ""
		if portrait {
			if c == nil {
				return errors.New("portrait video price is not configured")
			}
			if _, ok := relaycommon.RequestVideoModel(c, info); !ok {
				return errors.New("portrait video price is not configured")
			}
		}
		if portrait && info.IsModelMapped && !relaycommon.WhatsTokenPortraitMappingAllowed(info.OriginModelName, a.baseURL, upstream) {
			return errors.New("portrait video model has no compatible supplier mapping")
		}
	}
	if body != nil {
		if relaycommon.IsWhatsTokenBaseURL(a.baseURL) && body.Model == "seedance-2.5-official-relay" {
			// Validate the final mapped payload too: a pinned channel bypasses
			// the selector, and catalog defaults must not expand rollout scope.
			encoded, err := common.Marshal(body)
			if err != nil {
				return err
			}
			var raw map[string]any
			if err = common.Unmarshal(encoded, &raw); err != nil {
				return err
			}
			eff, err := relaycommon.ParseSeedanceEffective(raw)
			if err != nil {
				return err
			}
			callback := ""
			if c != nil {
				callback = c.GetString("seedance_managed_callback_url")
			}
			if info != nil && info.TaskRelayInfo != nil {
				callback = service.VideoCallbackURL(info.PublicTaskID)
			}
			if err = relaycommon.WhatsTokenOfficialRelayRequestError(a.baseURL, body.Model, eff, callback); err != nil {
				return err
			}
		}
		var audio *bool
		if body.GenerateAudio != nil {
			value := bool(*body.GenerateAudio)
			audio = &value
		}
		if err := relaycommon.WhatsTokenSeedanceRequestError(a.baseURL, body.Model, body.Resolution, audio); err != nil {
			return err
		}
	}

	spec, ok := relaycommon.RequestVideoCapability(c, info)
	if !ok || body == nil {
		if body != nil && body.Duration != nil && int(*body.Duration) == -1 {
			return errors.New("automatic duration is not supported")
		}
		return nil
	}
	if body.Duration != nil && int(*body.Duration) == -1 && (spec.Seconds == nil || !spec.Seconds.Auto) {
		return errors.New("automatic duration is not supported")
	}
	if err := seedanceBillingGuards(body, spec); err != nil {
		return err
	}
	priced, pricedOK := relaycommon.RequestVideoModel(c, info)
	if pricedOK {
		if body.Resolution == "" || !common.StringsContains(priced.Resolutions, body.Resolution) {
			return errors.New("video resolution is not supported")
		}
		if _, ok := priced.Pricing.Rates[body.Resolution]; !ok {
			return errors.New("video resolution has no price")
		}
	} else if body.Resolution != "" && len(spec.Resolutions) > 0 && !common.StringsContains(spec.Resolutions, body.Resolution) {
		return errors.New("video resolution is not supported")
	}
	return nil
}

func seedanceBillingGuards(body *requestPayload, spec ratio_setting.VideoModelSpec) error {
	if body == nil {
		return nil
	}
	if body.Draft != nil && bool(*body.Draft) {
		if !spec.SupportsDraft480p() {
			return errors.New("draft, non-default service tiers and tools do not yet have configured video token prices")
		}
		if body.Resolution != "" && !strings.EqualFold(body.Resolution, "480p") {
			return errors.New("draft mode requires 480p resolution")
		}
	}
	if body.DraftTaskID != "" {
		if !spec.SupportsDraft480p() {
			return errors.New("draft_task_id is not supported")
		}
		if body.Resolution != "" && !strings.EqualFold(body.Resolution, "720p") && !strings.EqualFold(body.Resolution, "1080p") {
			return errors.New("draft_task_id requires 720p or 1080p resolution")
		}
	}
	if body.ServiceTier != "" && body.ServiceTier != "default" {
		return errors.New("draft, non-default service tiers and tools do not yet have configured video token prices")
	}
	if len(body.Tools) == 0 {
		return nil
	}
	if !spec.WebSearch || len(body.Tools) != 1 || body.Tools[0].Type != "web_search" {
		return errors.New("draft, non-default service tiers and tools do not yet have configured video token prices")
	}
	for _, item := range body.Content {
		if item.Type != "" && item.Type != "text" {
			return errors.New("web_search requires a text-only request")
		}
	}
	return nil
}

func (a *TaskAdaptor) billedModelName(body *requestPayload, c *gin.Context, info *relaycommon.RelayInfo) string {
	if spec, ok := relaycommon.RequestVideoModel(c, info); ok {
		return spec.ID
	}
	if info != nil && info.ChannelMeta != nil && strings.TrimSpace(info.ChannelMeta.UpstreamModelName) != "" {
		return info.ChannelMeta.UpstreamModelName
	}
	if info != nil && strings.TrimSpace(info.OriginModelName) != "" {
		return info.OriginModelName
	}
	if body != nil {
		return body.Model
	}
	return ""
}
