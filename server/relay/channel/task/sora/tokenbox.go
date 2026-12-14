package sora

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type tokenBoxRequest struct {
	body               []byte
	action             string
	cost               float64
	resolution         string
	outputSeconds      int
	inputSeconds       int
	billedInputSeconds int
	price              ratio_setting.TokenBoxVideoPrice
	references         []tokenBoxReference
	objectKeys         []string
	hosted             bool
}

type tokenBoxReference struct {
	index int
	data  []byte
}

func (a *TaskAdaptor) validateTokenBox(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	if a.ChannelType != constant.ChannelTypeOpenAI || info.Action == constant.TaskActionRemix {
		return service.TaskErrorWrapperLocal(fmt.Errorf("TokenBox video requires an OpenAI channel and normal generation"), "invalid_request", 400)
	}
	if cached, ok := c.Get("tokenbox_prepared_request"); ok {
		a.tokenBox = cached.(*tokenBoxRequest)
		var req relaycommon.TaskSubmitReq
		if err := common.Unmarshal(a.tokenBox.body, &req); err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
		}
		c.Set("task_request", req)
		info.Action = a.tokenBox.action
		return nil
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_json", 400)
	}
	price, ok := ratio_setting.ResolveTokenBoxVideoPrice(info.OriginModelName, info.UsingGroup)
	if s, found := relaycommon.RequestVideoModel(c, info); found {
		p := s.Pricing
		price = ratio_setting.TokenBoxVideoPrice{Output720p: p.Rates["720p"].Output, Output1080p: p.Rates["1080p"].Output, Input720p: p.Rates["720p"].Input, Input1080p: p.Rates["1080p"].Input}
		ok = p.Mode == "combined_seconds"
	}
	if !ok {
		return service.TaskErrorWrapperLocal(fmt.Errorf("model has no TokenBox video price"), "model_price_error", 400)
	}
	loader := service.LoadReferenceVideo
	if c.GetString(service.MediaTaskTypeContextKey) == "video" {
		loader = service.LoadManagedBillingReferenceVideo
	}
	prepared, err := prepareTokenBoxRequest(c.Request.Context(), raw, price, loader)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	if spec, ok := relaycommon.RequestVideoModel(c, info); ok {
		if spec.Videos.MaxTotalSeconds > 0 && float64(prepared.inputSeconds) > spec.Videos.MaxTotalSeconds {
			return service.TaskErrorWrapperLocal(fmt.Errorf("reference duration exceeds configured model limit"), "invalid_request", 400)
		}
		images := 0
		if items, ok := raw["content"].([]any); ok {
			for _, v := range items {
				if item, ok := v.(map[string]any); ok && item["type"] == "image_url" {
					images++
				}
			}
		}
		prepared.cost, err = spec.Pricing.Cost(prepared.resolution, prepared.outputSeconds, prepared.inputSeconds, images)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "model_price_error", 400)
		}
		if prepared.inputSeconds > 0 {
			prepared.billedInputSeconds = max(prepared.inputSeconds, spec.Pricing.MinReferenceSeconds)
		}
	}
	a.tokenBox = prepared
	c.Set("tokenbox_prepared_request", prepared)
	var req relaycommon.TaskSubmitReq
	if err := common.Unmarshal(prepared.body, &req); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	c.Set("task_request", req)
	info.Action = prepared.action
	return nil
}

func prepareTokenBoxRequest(ctx context.Context, raw map[string]any, price ratio_setting.TokenBoxVideoPrice, measure func(context.Context, string) (service.ReferenceVideo, error)) (*tokenBoxRequest, error) {
	var err error
	raw, err = relaycommon.NormalizeVideoRequest(raw)
	if err != nil {
		return nil, err
	}
	operation, err := relaycommon.VideoOperation(raw)
	if err != nil {
		return nil, err
	}
	switch operation {
	case "", "text_to_video", "image_to_video", "reference_to_video":
	default:
		return nil, fmt.Errorf("unsupported TokenBox video operation")
	}
	if operation != "" {
		parsed, _, err := relaycommon.ParseVideoContent(raw)
		if err != nil {
			return nil, err
		}
		images := 0
		for _, item := range parsed {
			if item.Kind == "image_url" {
				images++
			}
		}
		if operation == "text_to_video" && len(parsed) > 0 || operation == "image_to_video" && images == 0 || operation == "reference_to_video" && len(parsed) == 0 {
			return nil, fmt.Errorf("TokenBox operation and references disagree")
		}
	}

	delete(raw, "operation")
	if meta, ok := raw["metadata"].(map[string]any); ok {
		delete(meta, "operation")
	}
	// These are provider options, not separate pricing authorities. Resolve their
	// top-level spellings into the metadata contract before validation/forwarding.
	metaOptions, _ := raw["metadata"].(map[string]any)
	if metaOptions == nil {
		metaOptions = map[string]any{}
	}
	for _, key := range []string{"ratio", "generate_audio", "watermark", "seed", "camera_fixed", "return_last_frame"} {
		if value, ok := raw[key]; ok {
			metaOptions[key] = value
			delete(raw, key)
		}
	}
	if value, ok := raw["aspect_ratio"]; ok {
		if _, explicit := metaOptions["ratio"]; !explicit {
			metaOptions["ratio"] = value
		}
		delete(raw, "aspect_ratio")
	}
	if value, ok := metaOptions["aspect_ratio"]; ok {
		if _, explicit := metaOptions["ratio"]; !explicit {
			metaOptions["ratio"] = value
		}
		delete(metaOptions, "aspect_ratio")
	}
	raw["metadata"] = metaOptions
	// Which models are sold by the second is decided by the price table the caller
	// already resolved for this model; here only the shape matters.
	if model, ok := raw["model"].(string); !ok || strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("model is required")
	}
	prompt, ok := raw["prompt"].(string)
	if !ok || strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	// A narrow allowlist prevents unpriced tools, draft modes or alternative
	// media fields from reaching upstream outside the measured content list.
	// "n" is the requested output count: validateRequestedVideoCount has already
	// refused anything but a single video on this entry, and the value never
	// reaches this upstream payload.
	allowed := map[string]bool{"model": true, "prompt": true, "seconds": true, "duration": true, "size": true, "resolution": true, "metadata": true, "content": true, "n": true}
	for k := range raw {
		if allowed[k] || relaycommon.IsVideoCompatDecoration(k) {
			continue
		}
		if canonical := relaycommon.NormalizeVideoAlias(k); canonical != k && allowed[canonical] {
			continue
		}
		return nil, fmt.Errorf("unsupported TokenBox video parameter %s", k)
	}
	meta := map[string]any{}
	if v, exists := raw["metadata"]; exists {
		var valid bool
		meta, valid = v.(map[string]any)
		if !valid {
			return nil, fmt.Errorf("metadata must be an object")
		}
	}
	metaAllowed := map[string]bool{"resolution": true, "duration": true, "ratio": true, "generate_audio": true, "watermark": true, "seed": true, "camera_fixed": true, "return_last_frame": true, "content": true}
	for k := range meta {
		if metaAllowed[k] || relaycommon.IsVideoCompatDecoration(k) {
			continue
		}
		if canonical := relaycommon.NormalizeVideoAlias(k); canonical != k && metaAllowed[canonical] {
			continue
		}
		return nil, fmt.Errorf("unsupported TokenBox video metadata %s", k)
	}
	seconds := 0
	for _, v := range []any{raw["seconds"], raw["duration"], meta["duration"]} {
		if v == nil {
			continue
		}
		n, err := tokenBoxInteger(v)
		if err != nil || n < 1 || n > 15 {
			return nil, fmt.Errorf("duration/seconds must be an integer from 1 to 15")
		}
		if seconds != 0 && seconds != n {
			return nil, fmt.Errorf("conflicting duration and seconds")
		}
		seconds = n
	}
	if seconds == 0 {
		seconds = 4
	}
	resolution := ""
	for _, v := range []any{raw["resolution"], meta["resolution"]} {
		if v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok || (s != "720p" && s != "1080p") {
			return nil, fmt.Errorf("resolution must be 720p or 1080p")
		}
		if resolution != "" && resolution != s {
			return nil, fmt.Errorf("conflicting resolution values")
		}
		resolution = s
	}
	if size, exists := raw["size"]; exists {
		s, ok := size.(string)
		if !ok {
			return nil, fmt.Errorf("size must be a string")
		}
		if strings.Contains(s, ":") {
			ratio := relaycommon.AspectRatioFromVideoSize(s)
			if ratio == "" {
				return nil, fmt.Errorf("size must contain width x height")
			}
			if _, explicit := meta["ratio"]; !explicit {
				meta["ratio"] = ratio
			}
			delete(raw, "size")
		} else {
			parts := strings.Split(strings.ToLower(strings.TrimSpace(s)), "x")
			if len(parts) != 2 {
				return nil, fmt.Errorf("size must contain width x height")
			}
			w, e1 := strconv.Atoi(strings.TrimSpace(parts[0]))
			h, e2 := strconv.Atoi(strings.TrimSpace(parts[1]))
			shortest := min(w, h)
			if e1 != nil || e2 != nil || w <= 0 || h <= 0 || (shortest != 720 && shortest != 1080) {
				return nil, fmt.Errorf("size must have a 720 or 1080 pixel short side")
			}
			r := strconv.Itoa(shortest) + "p"
			if resolution != "" && resolution != r {
				return nil, fmt.Errorf("size and resolution disagree")
			}
			resolution = r
			if ratio := relaycommon.AspectRatioFromVideoSize(s); ratio != "" {
				if _, explicit := meta["ratio"]; !explicit {
					meta["ratio"] = ratio
				}
			}
		}
	}
	if resolution == "" {
		resolution = "720p"
	}
	content, topExists := raw["content"]
	if nested, exists := meta["content"]; exists {
		if topExists {
			return nil, fmt.Errorf("content must be supplied only once")
		}
		content = nested
	}
	items := []any{}
	if content != nil {
		var ok bool
		items, ok = content.([]any)
		if !ok {
			return nil, fmt.Errorf("content must be an array")
		}
	}
	if len(items) > 12 {
		return nil, fmt.Errorf("at most 12 content items are supported")
	}
	inputSeconds, videos := 0, 0
	var refs []tokenBoxReference
	var referenceBytes int
	actionItems := make([]model.VideoActionMedia, 0, len(items))
	for index, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid content item")
		}
		kind, ok := m["type"].(string)
		if !ok || (kind != "image_url" && kind != "video_url") {
			return nil, fmt.Errorf("content supports image_url and video_url only; use prompt for text")
		}
		role, _ := m["role"].(string)
		actionItems = append(actionItems, model.VideoActionMedia{Kind: kind, Role: role})
		for k := range m {
			if k != "type" && k != kind && k != "role" {
				return nil, fmt.Errorf("unsupported content field %s", k)
			}
		}
		media, ok := m[kind].(map[string]any)
		if !ok || len(media) != 1 {
			return nil, fmt.Errorf("%s must contain a URL", kind)
		}
		u, ok := media["url"].(string)
		if !ok || !strings.HasPrefix(u, "https://") {
			return nil, fmt.Errorf("media URL must use HTTPS")
		}
		if kind == "video_url" {
			videos++
			if videos > 3 {
				return nil, fmt.Errorf("at most 3 reference videos are supported")
			}
			video, err := measure(ctx, u)
			if err != nil {
				return nil, err
			}
			if video.Seconds <= 0 || video.Seconds > 15 {
				return nil, fmt.Errorf("invalid measured video duration")
			}
			inputSeconds += video.Seconds
			referenceBytes += int(service.ReferenceVideoSize(video))
			if referenceBytes > 50<<20 {
				return nil, fmt.Errorf("combined reference video size exceeds 50 MiB")
			}
			if video.SourceURL != "" {
				media["url"] = video.SourceURL
			} else {
				refs = append(refs, tokenBoxReference{index: index, data: video.Data})
			}
		}
	}
	cost, err := price.Cost(resolution, seconds, inputSeconds)
	if err != nil {
		return nil, err
	}
	delete(meta, "content")
	meta["duration"], meta["resolution"] = seconds, resolution
	raw["duration"], raw["seconds"], raw["resolution"], raw["metadata"] = seconds, strconv.Itoa(seconds), resolution, meta
	if len(items) > 0 {
		raw["content"] = items
	} else {
		delete(raw, "content")
	}
	// The requested output count is a BeefAPI contract field: the count contract
	// has already refused anything but one video here, and the upstream payload
	// is the raw request, so it must not be forwarded as if the provider knew it.
	if _, ok := raw["n"]; ok {
		forwarded := make(map[string]any, len(raw))
		for key, value := range raw {
			if key != "n" {
				forwarded[key] = value
			}
		}
		raw = forwarded
	}
	body, err := common.Marshal(raw)
	if err != nil {
		return nil, err
	}
	billedInput := 0
	if inputSeconds > 0 {
		billedInput = max(inputSeconds, ratio_setting.TokenBoxMinReferenceSeconds)
	}
	return &tokenBoxRequest{
		body:               body,
		action:             model.ClassifyVideoTaskAction(actionItems, false),
		cost:               cost,
		resolution:         resolution,
		outputSeconds:      seconds,
		inputSeconds:       inputSeconds,
		billedInputSeconds: billedInput,
		price:              price,
		references:         refs,
	}, nil
}

func (p *tokenBoxRequest) billingDetails() map[string]any {
	details := map[string]any{
		"billing_mode":        "video_seconds",
		"resolution":          p.resolution,
		"output_seconds":      p.outputSeconds,
		"input_video_seconds": p.inputSeconds,
		"video_second_prices": p.price,
		"currency":            "CNY",
	}
	totalSeconds := p.outputSeconds + p.billedInputSeconds
	if p.billedInputSeconds > p.inputSeconds {
		details["billable_input_seconds"] = p.billedInputSeconds
	}
	var unitPrice float64
	switch p.resolution {
	case "720p":
		if p.inputSeconds > 0 {
			unitPrice = p.price.Input720p
		} else {
			unitPrice = p.price.Output720p
		}
	case "1080p":
		if p.inputSeconds > 0 {
			unitPrice = p.price.Input1080p
		} else {
			unitPrice = p.price.Output1080p
		}
	}
	if totalSeconds > 0 && unitPrice > 0 && math.Abs(p.cost-float64(totalSeconds)*unitPrice) <= 1e-6 {
		details["total_seconds"] = totalSeconds
		details["output_price_cny"] = unitPrice
	}
	return details
}

// withUpstreamModel returns the forwarded body with the model renamed to what the
// channel mapping resolved. Every other field, including measured content, is unchanged.
func (p *tokenBoxRequest) withUpstreamModel(upstreamModel string) ([]byte, error) {
	if upstreamModel == "" {
		return p.body, nil
	}
	var body map[string]any
	if err := common.Unmarshal(p.body, &body); err != nil {
		return nil, err
	}
	if body["model"] == upstreamModel {
		return p.body, nil
	}
	body["model"] = upstreamModel
	return common.Marshal(body)
}

func (p *tokenBoxRequest) hostReferences(ctx context.Context, snapshot func(context.Context, []byte) (string, string, error)) error {
	if p.hosted || len(p.references) == 0 {
		return nil
	}
	var body map[string]any
	if err := common.Unmarshal(p.body, &body); err != nil {
		return err
	}
	items := body["content"].([]any)
	for i, ref := range p.references {
		key, u, err := snapshot(ctx, ref.data)
		if err != nil {
			return &relaycommon.ReferenceAssetPrepError{Kind: "video", Ordinal: i + 1, Err: err}
		}
		p.objectKeys = append(p.objectKeys, key)
		items[ref.index].(map[string]any)["video_url"] = map[string]any{"url": u}
	}
	encoded, err := common.Marshal(body)
	if err != nil {
		return err
	}
	p.body = encoded
	p.hosted = true
	p.references = nil
	return nil
}

func tokenBoxInteger(v any) (int, error) {
	switch n := v.(type) {
	case string:
		return strconv.Atoi(n)
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) && n == math.Trunc(n) && n >= 0 && n <= 3600 {
			return int(n), nil
		}
	case int:
		return n, nil
	}
	return 0, fmt.Errorf("expected integer")
}
