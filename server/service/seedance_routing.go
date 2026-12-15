package service

import (
	"bytes"
	"context"
	"math"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

func IsSeedanceInputFaceRestriction(code string) bool {
	return model.IsSeedanceInputFaceRestriction(code)
}

// seedanceViduCreditRejectionCode is Vidu's own name for an exhausted credit
// account (documented as HTTP 400). Its create path also serves an
// Ark-compatible envelope, so a Vidu base URL is inspected on any definite
// create rejection instead of only 402.
const seedanceViduCreditRejectionCode = "CreditInsufficient"

// SeedanceBalanceRejectionForResponse decides whether a create response means
// "this supplier cannot take new work until it is topped up". Ark-compatible
// suppliers answer HTTP 402 with InsufficientBalance. Vidu answers
// CreditInsufficient, which is normalised to the same canonical code so the
// existing fallback machinery can move the request to another supplier.
// Only a complete error body without an accepted receipt counts. Transport
// errors, polling failures and prose are never treated as this rejection.
func SeedanceBalanceRejectionForResponse(baseURL string, status int, body []byte) string {
	if len(bytes.TrimSpace(body)) == 0 {
		return ""
	}
	vidu := relaycommon.IsViduSeedanceBaseURL(baseURL)
	if vidu {
		if !IsDefiniteVideoCreateRejection(status) {
			return ""
		}
	} else if status != http.StatusPaymentRequired {
		return ""
	}
	return seedanceBalanceRejectionCode(body, vidu)
}

func seedanceBalanceRejectionCode(body []byte, allowVidu bool) string {
	var response struct {
		ID      string `json:"id"`
		TaskID  string `json:"task_id"`
		Code    any    `json:"code"`
		Reason  any    `json:"reason"`
		ErrCode any    `json:"err_code"`
		Error   struct {
			Code any `json:"code"`
		} `json:"error"`
	}
	if common.Unmarshal(body, &response) != nil || response.ID != "" || response.TaskID != "" {
		return ""
	}
	arkCode := relaycommon.EnvelopeCodeString(response.Error.Code)
	if arkCode == model.SeedanceInsufficientBalanceCode {
		return arkCode
	}
	if !allowVidu {
		return ""
	}
	// Vidu documents its own envelope (code/reason/message) and also serves an
	// Ark-compatible one, so accept the business code from either shape.
	for _, candidate := range []string{arkCode, relaycommon.EnvelopeCodeString(response.Code), relaycommon.EnvelopeCodeString(response.Reason), relaycommon.EnvelopeCodeString(response.ErrCode)} {
		if candidate == seedanceViduCreditRejectionCode {
			return model.SeedanceInsufficientBalanceCode
		}
	}
	return ""
}

func isSeedanceFallbackRejection(task *model.Task, code string) bool {
	return model.CanQueueSeedanceFallback(task, code)
}

// Structured codes only: never infer permission failures from arbitrary text.
func SeedanceFaceRestrictionCode(body []byte) string {
	var response struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if common.Unmarshal(body, &response) == nil && IsSeedanceInputFaceRestriction(response.Error.Code) {
		return response.Error.Code
	}
	return ""
}

func seedanceRouteFamily(name string) string {
	if family := relaycommon.BytePlusSeedanceFamily(name); family != "" {
		return family
	}
	if base := ratio_setting.SeedancePortraitBase(name); base != "" {
		return base
	}
	switch name {
	case "seedance-2.0", "seedance-2.0-self-developed", "seedance-2.0-aicc", "seedance-2.0-proxy", "doubao-seedance-2-0-260128":
		return "seedance-2.0"
	case "seedance-2.5", "seedance-2.5-official-relay", "doubao-seedance-2-5-260628":
		return "seedance-2.5"
	case "seedance-2.5-flash", "doubao-seedance-2-5-flash-261115":
		return "seedance-2.5-flash"
	case "seedance-2.0-fast", "doubao-seedance-2-0-fast-260128":
		return "seedance-2.0-fast"
	case "seedance-2.0-mini", "doubao-seedance-2-0-mini-260615":
		return "seedance-2.0-mini"
	}
	return ""
}

func SeedanceChannelRoute(ch *model.Channel, publicModel string) (dto.SeedanceRouteSettings, string, bool) {
	if ch == nil || ch.Type != constant.ChannelTypeDoubaoVideo || seedanceRouteFamily(publicModel) == "" {
		return dto.SeedanceRouteSettings{}, "", false
	}
	settings := ch.GetSetting()
	route, ok := settings.SeedanceRoutes[publicModel]
	if !ok {
		route, ok = settings.SeedanceRoutes[ratio_setting.SeedancePortraitBase(publicModel)]
	}
	if !ok {
		return route, "", false
	}
	if relaycommon.IsViduSeedanceBaseURL(ch.GetBaseURL()) {
		mapped, ok := relaycommon.ResolveModelMappingChain(publicModel, ch.GetModelMapping())
		return route, mapped, ok && relaycommon.ViduSeedanceFamily(mapped) == publicModel
	}
	upstream := publicModel
	if mapping := ch.GetModelMapping(); mapping != "" {
		var names map[string]string
		if common.UnmarshalJsonStr(mapping, &names) != nil {
			return route, "", false
		}
		if mapped := names[publicModel]; mapped != "" {
			upstream = mapped
		}
	}
	return route, upstream, seedanceRouteFamily(publicModel) == seedanceRouteFamily(upstream)
}

func seedanceRequestCost(c *gin.Context, group, name string, route dto.SeedanceRouteSettings, vidu bool) (float64, bool) {
	if c == nil || c.Request == nil {
		return 0, false
	}
	var raw map[string]any
	if relaycommon.UnmarshalVideoRequest(c, &raw) != nil {
		return 0, false
	}
	eff, err := relaycommon.ParseSeedanceEffective(raw)
	if err != nil {
		return 0, false
	}
	if vidu {
		// Draft identities belong to their original provider. Flash's public
		// catalogue also includes high-resolution WAND-only outputs.
		if eff.HasDraftTask() || (eff.Draft != nil && *eff.Draft) || eff.CameraFixed != nil || eff.Frames != nil || eff.Seed != nil {
			return 0, false
		}
		if name == "seedance-2.5" || name == "seedance-2.5-flash" {
			_, _, _, first, last := eff.MediaCounts()
			if (first || last) && eff.Ratio != nil && *eff.Ratio != "" && *eff.Ratio != "adaptive" {
				spec, ok := ratio_setting.ResolveEnterpriseVideoModel(name)
				if op, err := relaycommon.VideoOperation(raw); !ok || err != nil || op == "" || !spec.FrameRatioAdaptive {
					return 0, false
				}
			}
		}
		if eff.OutputFormat != nil && *eff.OutputFormat == "mov" && name != "seedance-2.5" {
			return 0, false
		}
	}
	// Provider-account assets and caller callbacks cannot be moved transparently.
	if eff.CallbackURL != nil && *eff.CallbackURL != "" && *eff.CallbackURL != c.GetString("seedance_managed_callback_url") {
		return 0, false
	}
	for _, item := range eff.Items {
		for _, kind := range []string{"image_url", "video_url", "audio_url"} {
			if media, ok := item[kind].(map[string]any); ok {
				if url, _ := media["url"].(string); strings.HasPrefix(url, "asset://") {
					return 0, false
				}
			}
		}
	}
	resolution := ""
	if eff.Resolution != nil {
		resolution = *eff.Resolution
	}
	if resolution == "" {
		spec, ok := ratio_setting.ResolveVideoCapability(name, group)
		if c.GetString("token_site_scope") == model.WalletMarketEnterprise {
			spec, ok = ratio_setting.ResolveEnterpriseVideoModel(name)
		}
		if !ok {
			return 0, false
		}
		resolution = spec.EffectiveDefaultResolution(eff.Draft)
	}
	if vidu && name == "seedance-2.5-flash" && resolution != "480p" && resolution != "720p" {
		return 0, false
	}
	price, ok := route.PricesCNY[strings.ToLower(resolution)]
	if !ok {
		return 0, false
	}
	cost := price.WithoutReferenceVideo
	for _, item := range eff.Items {
		if item["type"] == "video_url" {
			cost = price.WithReferenceVideo
			break
		}
	}
	return cost, cost > 0 && !math.IsNaN(cost) && !math.IsInf(cost, 0)
}

// SelectSeedanceCostChannel keeps exact group/model membership and provider
// compatibility; it changes procurement ordering, never the customer's quote.
func SelectSeedanceCostChannel(c *gin.Context, group, name string, excluded []int, facesOnly bool) (*model.Channel, error) {
	if seedanceRouteFamily(name) == "" || c == nil || c.Request == nil {
		return nil, nil
	}
	if _, pinned := c.Get("specific_channel_id"); pinned || strings.HasSuffix(c.Request.URL.Path, "/remix") {
		return nil, nil
	}
	channels, err := model.ConfiguredSeedanceRouteChannels(c.Request.Context(), group, name)
	if err != nil {
		return nil, err
	}
	if pinnedCh := selectOriginDraftSeedanceChannel(c, group, name, channels, excluded); pinnedCh != nil {
		return pinnedCh, nil
	}
	var best *model.Channel
	bestCost := math.Inf(1)
	for _, ch := range channels {
		skip := false
		for _, id := range excluded {
			if ch.Id == id {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		if !ChannelAllowsCaller(c, ch) {
			continue
		}
		// Enterprise preferred suppliers are visited in descending priority.
		if !facesOnly {
			if handled, allowed := wandVideoAllowsRequest(c, name, ch); handled && allowed && ratio_setting.WorkBuddyRouteAllowsChannel(group, name, ch.GetGroups()) {
				return ch, nil
			}
		}
		route, _, compatible := SeedanceChannelRoute(ch, name)
		if !compatible || (facesOnly && !route.FacesVerified) || !ratio_setting.WorkBuddyRouteAllowsChannel(group, name, ch.GetGroups()) || !VideoChannelAllowsRequest(c, group, name, ch) {
			continue
		}
		if relaycommon.IsViduSeedanceBaseURL(ch.GetBaseURL()) {
			// VideoChannelAllowsRequest also checked the configured price tier.
			return ch, nil
		}
		cost, ok := seedanceRequestCost(c, group, name, route, false)
		if ok && (cost < bestCost || (cost == bestCost && (best == nil || ch.Id < best.Id))) {
			best, bestCost = ch, cost
		}
	}
	return best, nil
}

func selectOriginDraftSeedanceChannel(c *gin.Context, group, name string, channels []*model.Channel, excluded []int) *model.Channel {
	if c == nil || c.Request == nil {
		return nil
	}
	var raw map[string]any
	if relaycommon.UnmarshalVideoRequest(c, &raw) != nil {
		return nil
	}
	eff, err := relaycommon.ParseSeedanceEffective(raw)
	if err != nil || !eff.HasDraftTask() {
		return nil
	}
	originTask, exist, err := model.ResolveUserDraftVideoTask(c.GetInt("id"), *eff.DraftTaskID)
	if err != nil || !exist || originTask == nil {
		return nil
	}
	for _, id := range excluded {
		if originTask.ChannelId == id {
			return nil
		}
	}
	for _, ch := range channels {
		if ch != nil && ch.Id == originTask.ChannelId && ChannelAllowsCaller(c, ch) && ratio_setting.WorkBuddyRouteAllowsChannel(group, name, ch.GetGroups()) {
			return ch
		}
	}
	return nil
}

type videoFaceFallbackHandler func(context.Context, *model.Task, string) (bool, error)

var videoFaceFallback videoFaceFallbackHandler

func RegisterVideoFaceFallback(handler videoFaceFallbackHandler) { videoFaceFallback = handler }

// Called before any terminal publication or refund. A winning handler leaves
// the same task pending; its durable plan can be recovered after a restart.
func TryVideoFaceFallback(ctx context.Context, task *model.Task, code string) (bool, error) {
	if task == nil || !isSeedanceFallbackRejection(task, code) || videoFaceFallback == nil || task.PrivateData.VideoRoutePinned || task.Action == constant.TaskActionRemix {
		return false, nil
	}
	if task.Platform == constant.TaskPlatform("54") && task.PrivateData.VideoSubmissionID != "" {
		owned, err := model.RecordVideoFaceRejection(ctx, task, code)
		if err != nil && ctx.Err() == nil {
			// The journal write is idempotent and has no provider call. Retry a
			// transient write failure before losing the only definite response.
			owned, err = model.RecordVideoFaceRejection(ctx, task, code)
		}
		if err != nil || !owned {
			return true, err // do not finalize an unjournaled or stale response
		}
	}
	return videoFaceFallback(ctx, task, code)
}
