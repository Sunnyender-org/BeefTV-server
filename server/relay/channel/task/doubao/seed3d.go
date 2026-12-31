package doubao

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	arkSeed3DChannelName   = "ark-seed3d"
	arkSeed3DTasksPath     = "/api/v3/contents/generations/tasks"
	arkSeed3DMaxImages     = 6
	arkSeed3DMaxImageBytes = 10 << 20
)

type seed3DMultiViewInput struct {
	ViewType        string `json:"view_type,omitempty"`
	ViewImageURL    string `json:"view_image_url,omitempty"`
	ViewImageBase64 string `json:"view_image_base64,omitempty"`
	ImageURL        string `json:"image_url,omitempty"`
	ImageBase64     string `json:"image_base64,omitempty"`
}

type seed3DImageItem struct {
	URL  string
	Role string
}

type seed3DSubmitPlan struct {
	Spec              ratio_setting.ArkSeed3DModelSpec
	UpstreamModel     string
	Images            []seed3DImageItem
	GeometryQuality   string
	Texture           bool
	TextureResolution string
	FileFormat        string
	PricePerK         float64
	ReserveAmount     float64
	Currency          string
}

func normalizeSeed3DViewRole(raw string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "":
		return "", nil
	case "front", "front_view":
		return "front_view", nil
	case "back", "back_view":
		return "back_view", nil
	case "left", "left_view":
		return "left_view", nil
	case "right", "right_view":
		return "right_view", nil
	case "top", "top_view":
		return "top_view", nil
	case "bottom", "bottom_view":
		return "bottom_view", nil
	default:
		return "", fmt.Errorf("unsupported multi_view_images view_type %q (supported: front, back, left, right, top, bottom)", raw)
	}
}

type arkSeed3DCreateResponse struct {
	ID    string `json:"id"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Param   string `json:"param"`
	} `json:"error,omitempty"`
}

// Seed3DAdaptor implements Volcengine Ark Doubao-Seed3D-3.0 on
// POST/GET /api/v3/contents/generations/tasks with structured top-level
// parameters and exact post-hoc geometry+texture token billing.
type Seed3DAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
	plan        *seed3DSubmitPlan
}

func (a *Seed3DAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	if info != nil && info.ChannelMeta != nil {
		a.ChannelType = info.ChannelType
		a.apiKey = strings.TrimSpace(info.ApiKey)
		a.baseURL = resolveArkSeed3DBaseURL(info.ChannelBaseUrl, info.ChannelType)
	}
}

func (a *Seed3DAdaptor) GetModelList() []string {
	return []string{ratio_setting.ArkSeed3DModel}
}

func (a *Seed3DAdaptor) GetChannelName() string {
	return arkSeed3DChannelName
}

func resolveArkSeed3DBaseURL(raw string, channelType int) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if base == "" && channelType >= 0 && channelType < len(constant.ChannelBaseURLs) {
		base = strings.TrimRight(strings.TrimSpace(constant.ChannelBaseURLs[channelType]), "/")
	}
	if base == "" {
		base = "https://ark.cn-beijing.volces.com"
	}
	return base
}

func buildArkSeed3DTasksURL(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, "/api/v3") {
		return base + "/contents/generations/tasks"
	}
	if strings.HasSuffix(base, "/api/v3/contents/generations/tasks") {
		return base
	}
	return base + arkSeed3DTasksPath
}

func normalizeSeed3DImageDataURI(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("image_base64 must not be empty")
	}
	mimeType := ""
	if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		comma := strings.IndexByte(trimmed, ',')
		if comma <= 0 {
			return "", errors.New("invalid image data URI")
		}
		header := strings.ToLower(strings.TrimSpace(trimmed[:comma]))
		if !strings.HasPrefix(header, "data:image/") || !strings.Contains(header, ";base64") {
			return "", errors.New("image data URI must use a base64 image MIME type")
		}
		mimeType = strings.TrimPrefix(strings.Split(header, ";")[0], "data:")
		trimmed = strings.TrimSpace(trimmed[comma+1:])
	}
	if len(trimmed) > (arkSeed3DMaxImageBytes*4/3)+64 {
		return "", errors.New("image exceeds 10 MB limit")
	}
	cleaned := strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(trimmed)
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(cleaned)
		if err != nil {
			return "", errors.New("image_base64 must be valid base64")
		}
	}
	if len(decoded) == 0 || len(decoded) > arkSeed3DMaxImageBytes {
		return "", errors.New("decoded image must be non-empty and within 10 MB")
	}
	detected := http.DetectContentType(decoded)
	if !strings.HasPrefix(detected, "image/") {
		return "", errors.New("image must be a valid PNG, JPEG, WebP, GIF, or BMP image")
	}
	if mimeType == "" {
		mimeType = strings.TrimSpace(strings.Split(detected, ";")[0])
	}
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(decoded), nil
}

func normalizeSeed3DImageInput(urlInput, b64Input, label string) (string, error) {
	u := strings.TrimSpace(urlInput)
	b64 := strings.TrimSpace(b64Input)
	if u != "" && b64 != "" {
		return "", fmt.Errorf("%s URL and base64 are mutually exclusive", label)
	}
	if u != "" {
		if strings.HasPrefix(strings.ToLower(u), "data:") {
			normalized, err := normalizeSeed3DImageDataURI(u)
			if err != nil {
				return "", fmt.Errorf("%s: %w", label, err)
			}
			return normalized, nil
		}
		if !service.IsDirectImageHTTPS(u) {
			return "", fmt.Errorf("%s must be a public https URL or image data URI", label)
		}
		return u, nil
	}
	if b64 != "" {
		normalized, err := normalizeSeed3DImageDataURI(b64)
		if err != nil {
			return "", fmt.Errorf("%s: %w", label, err)
		}
		return normalized, nil
	}
	return "", nil
}

func (a *Seed3DAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	var raw struct {
		Model             string                 `json:"model"`
		Prompt            string                 `json:"prompt"`
		ImageURL          string                 `json:"image_url"`
		ImageBase64       string                 `json:"image_base64"`
		MultiViewImages   []seed3DMultiViewInput `json:"multi_view_images"`
		GeometryQuality   string                 `json:"geometry_quality"`
		Texture           *bool                  `json:"texture"`
		EnablePBR         *bool                  `json:"enable_pbr"`
		GenerateType      string                 `json:"generate_type"`
		TextureResolution string                 `json:"texture_resolution"`
		TexRes            string                 `json:"tex_res"`
		FileFormat        string                 `json:"file_format"`
		ResultFormat      string                 `json:"result_format"`
	}
	if err := common.UnmarshalBodyReusable(c, &raw); err != nil {
		return service.TaskErrorWrapperLocal(errors.New("invalid 3D request body"), "invalid_request", http.StatusBadRequest)
	}
	modelName := strings.TrimSpace(raw.Model)
	if info != nil && strings.TrimSpace(info.OriginModelName) != "" {
		modelName = strings.TrimSpace(info.OriginModelName)
	}
	spec, ok := ratio_setting.ArkSeed3DForModel(modelName)
	if !ok {
		return service.TaskErrorWrapperLocal(fmt.Errorf("unsupported 3D model %q", modelName), "invalid_model", http.StatusBadRequest)
	}

	if strings.TrimSpace(raw.Prompt) != "" {
		return service.TaskErrorWrapperLocal(errors.New("doubao-seed3d-3.0 does not support text prompt; provide 1–6 reference images or use hy-3d-3.6 / hy-3d-3.6-flash for text-to-3D"), "invalid_request", http.StatusBadRequest)
	}

	images := make([]seed3DImageItem, 0, arkSeed3DMaxImages)
	seenRoles := make(map[string]bool, arkSeed3DMaxImages)
	primaryImg, err := normalizeSeed3DImageInput(raw.ImageURL, raw.ImageBase64, "image")
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if primaryImg != "" {
		images = append(images, seed3DImageItem{URL: primaryImg, Role: "front_view"})
		seenRoles["front_view"] = true
	}
	for idx, mv := range raw.MultiViewImages {
		mvURL := strings.TrimSpace(mv.ViewImageURL)
		if mvURL == "" {
			mvURL = strings.TrimSpace(mv.ImageURL)
		}
		mvB64 := strings.TrimSpace(mv.ViewImageBase64)
		if mvB64 == "" {
			mvB64 = strings.TrimSpace(mv.ImageBase64)
		}
		normalized, mvErr := normalizeSeed3DImageInput(mvURL, mvB64, fmt.Sprintf("multi_view_images[%d]", idx))
		if mvErr != nil {
			return service.TaskErrorWrapperLocal(mvErr, "invalid_request", http.StatusBadRequest)
		}
		if normalized == "" {
			return service.TaskErrorWrapperLocal(fmt.Errorf("multi_view_images[%d] requires view_image_url or view_image_base64", idx), "invalid_request", http.StatusBadRequest)
		}
		role, roleErr := normalizeSeed3DViewRole(mv.ViewType)
		if roleErr != nil {
			return service.TaskErrorWrapperLocal(roleErr, "invalid_request", http.StatusBadRequest)
		}
		if role != "" {
			if seenRoles[role] {
				return service.TaskErrorWrapperLocal(fmt.Errorf("duplicate multi_view_images view_type %q", role), "invalid_request", http.StatusBadRequest)
			}
			seenRoles[role] = true
		}
		images = append(images, seed3DImageItem{URL: normalized, Role: role})
	}
	if len(images) == 0 {
		return service.TaskErrorWrapperLocal(errors.New("doubao-seed3d-3.0 only supports image-to-3D (1–6 reference images); use hy-3d-3.6 or hy-3d-3.6-flash for text-to-3D"), "invalid_request", http.StatusBadRequest)
	}
	if len(images) > arkSeed3DMaxImages {
		return service.TaskErrorWrapperLocal(fmt.Errorf("doubao-seed3d-3.0 supports at most %d reference images", arkSeed3DMaxImages), "invalid_request", http.StatusBadRequest)
	}
	if len(images) > 1 {
		for idx, item := range images {
			if item.Role == "" {
				return service.TaskErrorWrapperLocal(fmt.Errorf("multi_view_images[%d] requires view_type (front, back, left, right, top, or bottom) when passing multiple views", idx), "invalid_request", http.StatusBadRequest)
			}
		}
		if !seenRoles["front_view"] {
			return service.TaskErrorWrapperLocal(errors.New("multi_view_images must include a front view (or pass image_url/image_base64 as the front view)"), "invalid_request", http.StatusBadRequest)
		}
	}

	geometryQuality := strings.ToLower(strings.TrimSpace(raw.GeometryQuality))
	if geometryQuality == "" {
		geometryQuality = "low"
	}
	switch geometryQuality {
	case "low", "medium", "high", "xhigh", "ultra":
	default:
		return service.TaskErrorWrapperLocal(errors.New("geometry_quality must be low, medium, high, xhigh, or ultra"), "invalid_request", http.StatusBadRequest)
	}

	genType := strings.ToLower(strings.TrimSpace(raw.GenerateType))
	if genType != "" && genType != "normal" && genType != "geometry" {
		return service.TaskErrorWrapperLocal(errors.New("generate_type must be Normal or Geometry"), "invalid_request", http.StatusBadRequest)
	}

	texture := true
	if raw.Texture != nil {
		texture = *raw.Texture
	} else if genType == "geometry" {
		texture = false
	} else if raw.EnablePBR != nil {
		texture = *raw.EnablePBR
	}

	texRes := strings.ToLower(strings.TrimSpace(raw.TextureResolution))
	if texRes == "" {
		texRes = strings.ToLower(strings.TrimSpace(raw.TexRes))
	}
	if texture {
		if texRes == "" {
			texRes = "4k"
		}
		if texRes != "4k" && texRes != "8k" {
			return service.TaskErrorWrapperLocal(errors.New("doubao-seed3d-3.0 supports texture_resolution 4k or 8k"), "invalid_request", http.StatusBadRequest)
		}
	} else {
		texRes = ""
	}

	fileFormat := strings.ToLower(strings.TrimSpace(raw.FileFormat))
	if fileFormat == "" {
		fileFormat = strings.ToLower(strings.TrimSpace(raw.ResultFormat))
	}
	if fileFormat == "" {
		fileFormat = "glb"
	}
	switch fileFormat {
	case "glb", "obj", "usd", "usdz", "fbx", "stl", "3mf":
	default:
		return service.TaskErrorWrapperLocal(errors.New("file_format must be glb, obj, usd, usdz, fbx, stl, or 3mf"), "invalid_request", http.StatusBadRequest)
	}
	if fileFormat == "stl" && texture {
		return service.TaskErrorWrapperLocal(errors.New("file_format \"stl\" only supports white-mesh mode (set texture=false, enable_pbr=false, or generate_type=\"Geometry\")"), "invalid_request", http.StatusBadRequest)
	}

	upstreamModel := ratio_setting.ArkSeed3DUpstreamModel
	if info != nil && info.ChannelMeta != nil {
		cand := strings.TrimSpace(info.UpstreamModelName)
		if cand != "" && (strings.HasPrefix(strings.ToLower(cand), "ep-") || ratio_setting.IsArkSeed3DUpstreamModel(cand)) {
			upstreamModel = cand
			if strings.EqualFold(upstreamModel, ratio_setting.ArkSeed3DModel) {
				upstreamModel = ratio_setting.ArkSeed3DUpstreamModel
			}
		}
		info.UpstreamModelName = upstreamModel
	}

	market := model.WalletMarketEnterprise
	if info != nil && info.WalletMarket != "" {
		market = info.WalletMarket
	}
	pricePerK, ok := ratio_setting.ArkSeed3DTokenPricePerKForMarket(spec.ID, market)
	if !ok {
		return service.TaskErrorWrapperLocal(fmt.Errorf("3D pricing is not configured for %q", spec.ID), "billing_unavailable", http.StatusServiceUnavailable)
	}
	currency := "CNY"
	if market == model.WalletMarketGlobal {
		currency = "USD"
	}
	reserveTokens := ratio_setting.ArkSeed3DReserveTokens(geometryQuality, texture, texRes)
	reserveAmount := ratio_setting.ArkSeed3DTokenCost(reserveTokens, pricePerK)

	a.plan = &seed3DSubmitPlan{
		Spec:              spec,
		UpstreamModel:     upstreamModel,
		Images:            images,
		GeometryQuality:   geometryQuality,
		Texture:           texture,
		TextureResolution: texRes,
		FileFormat:        fileFormat,
		PricePerK:         pricePerK,
		ReserveAmount:     reserveAmount,
		Currency:          currency,
	}

	action := "image_to_3d"
	if len(images) > 1 {
		action = "multi_view_to_3d"
	}
	if info != nil && info.TaskRelayInfo != nil {
		if strings.TrimSpace(info.OriginModelName) == "" {
			info.OriginModelName = spec.ID
		}
		info.Action = action
	}
	c.Set("task_request", relaycommon.TaskSubmitReq{Model: spec.ID})
	return nil
}

func (a *Seed3DAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	base := a.baseURL
	if base == "" && info != nil {
		base = resolveArkSeed3DBaseURL(info.ChannelBaseUrl, info.ChannelType)
	}
	if base == "" {
		return "", errors.New("ark seed3d has no upstream base url")
	}
	return buildArkSeed3DTasksURL(base), nil
}

func (a *Seed3DAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	apiKey := a.apiKey
	if apiKey == "" && info != nil && info.ChannelMeta != nil {
		apiKey = strings.TrimSpace(info.ApiKey)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	return nil
}

func (a *Seed3DAdaptor) BuildRequestBody(_ *gin.Context, _ *relaycommon.RelayInfo) (io.Reader, error) {
	if a.plan == nil {
		return nil, errors.New("ark seed3d request not validated")
	}
	content := make([]map[string]any, 0, len(a.plan.Images))
	multiView := len(a.plan.Images) > 1
	for _, img := range a.plan.Images {
		entry := map[string]any{
			"type": "image_url",
			"image_url": map[string]string{
				"url": img.URL,
			},
		}
		if multiView && img.Role != "" {
			entry["role"] = img.Role
		}
		content = append(content, entry)
	}
	body := map[string]any{
		"model":            a.plan.UpstreamModel,
		"content":          content,
		"geometry_quality": a.plan.GeometryQuality,
		"file_format":      a.plan.FileFormat,
		"texture":          a.plan.Texture,
	}
	if a.plan.Texture && a.plan.TextureResolution != "" {
		body["texture_resolution"] = a.plan.TextureResolution
	}
	encoded, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(encoded), nil
}

func (a *Seed3DAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *Seed3DAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	if resp == nil || resp.Body == nil || info == nil {
		return "", nil, service.TaskErrorWrapperLocal(errors.New("Upstream 3D service returned an empty response"), "invalid_response", http.StatusBadGateway)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	var parsed arkSeed3DCreateResponse
	if err := common.Unmarshal(body, &parsed); err != nil {
		return "", body, service.TaskErrorWrapperLocal(errors.New("Upstream 3D service returned invalid JSON"), "invalid_response", http.StatusBadGateway)
	}
	id := strings.TrimSpace(parsed.ID)
	if id != "" {
		publicTaskID := ""
		if info.TaskRelayInfo != nil {
			publicTaskID = info.PublicTaskID
		}
		c.JSON(http.StatusAccepted, gin.H{
			"id":         publicTaskID,
			"task_id":    publicTaskID,
			"object":     "3d.task",
			"model":      info.OriginModelName,
			"status":     dto.VideoStatusQueued,
			"created_at": time.Now().Unix(),
			"poll_url":   "/v1/3d/tasks/" + publicTaskID,
		})
		return id, body, nil
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
		c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(body)))
		c.Set(service.VideoProviderStatusKey, resp.StatusCode)
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout {
			c.Set("video_submission_rejected", true)
		}
		msg := strings.TrimSpace(common.MaskSensitiveInfo(relaycommon.StripUpstreamRequestID(parsed.Error.Message)))
		if msg == "" {
			msg = "Seed3D 3.0 generation request was rejected"
		}
		status := resp.StatusCode
		if status < 400 {
			status = http.StatusBadGateway
		}
		return "", body, service.TaskErrorWrapper(errors.New(msg), "seed3d_rejected", status)
	}
	return "", body, service.TaskErrorWrapperLocal(errors.New("Upstream 3D service did not return a task id"), "invalid_response", http.StatusBadGateway)
}

func (a *Seed3DAdaptor) FetchTask(baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, body, proxy)
}

func (a *Seed3DAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, _ := body["task_id"].(string)
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || strings.ContainsAny(taskID, "/?# \r\n\t") {
		return nil, errors.New("invalid Ark Seed3D task ID")
	}
	base := resolveArkSeed3DBaseURL(baseURL, constant.ChannelTypeVolcEngine)
	uri := buildArkSeed3DTasksURL(base) + "/" + url.PathEscape(taskID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(key))
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	return client.Do(req)
}

func (a *Seed3DAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	var q service.ArkSeed3DStoredResponse
	if err := common.Unmarshal(respBody, &q); err != nil {
		return nil, fmt.Errorf("failed to unmarshal ark seed3d status: %w", err)
	}
	info := &relaycommon.TaskInfo{TaskID: strings.TrimSpace(q.ID)}
	switch strings.ToLower(strings.TrimSpace(q.Status)) {
	case "queued", "submitted", "pending":
		info.Status = model.TaskStatusQueued
		info.Progress = taskcommon.ProgressQueued
	case "running", "in_progress", "processing":
		info.Status = model.TaskStatusInProgress
		info.Progress = taskcommon.ProgressInProgress
	case "succeeded", "completed", "success":
		fileURL := strings.TrimSpace(q.Content.FileURL)
		if !service.IsDirectImageHTTPS(fileURL) {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("Ark Seed3D 3.0 result has no valid HTTPS file_url")
		}
		info.Status = model.TaskStatusSuccess
		info.Progress = taskcommon.ProgressComplete
		info.Url = fileURL
		if tokens := q.BillableTokens(); tokens > 0 {
			info.TotalTokens = tokens
		}
	case "failed", "failure", "expired", "cancelled", "canceled":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		info.ErrorCode = "generation_failed"
		msg := ""
		if q.Error != nil {
			msg = strings.TrimSpace(common.MaskSensitiveInfo(relaycommon.SanitizePollFailureReason(relaycommon.StripUpstreamRequestID(q.Error.Message))))
		}
		if msg == "" {
			msg = "Doubao Seed3D 3.0 generation failed"
		}
		info.Reason = msg
	default:
		return nil, fmt.Errorf("unknown Ark Seed3D status: %s", q.Status)
	}
	return info, nil
}

func (a *Seed3DAdaptor) EstimateBilling(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil || a.plan.ReserveAmount <= 0 {
		return nil
	}
	currency := a.plan.Currency
	if currency == "" {
		currency = "CNY"
	}
	if c != nil {
		meta := map[string]any{
			"billing_mode":     service.ArkSeed3DBillingMode,
			"currency":         currency,
			"geometry_quality": a.plan.GeometryQuality,
			"texture":          a.plan.Texture,
			"file_format":      a.plan.FileFormat,
		}
		if a.plan.TextureResolution != "" {
			meta["texture_resolution"] = a.plan.TextureResolution
		}
		if currency == "USD" {
			meta["token_price_per_k_usd"] = a.plan.PricePerK
			meta["reserve_usd"] = a.plan.ReserveAmount
		} else {
			meta["token_price_per_k_cny"] = a.plan.PricePerK
			meta["reserve_cny"] = a.plan.ReserveAmount
		}
		c.Set("video_second_billing", meta)
	}
	return map[string]float64{"billable_units": a.plan.ReserveAmount}
}

func (a *Seed3DAdaptor) AdjustBillingOnSubmit(_ *relaycommon.RelayInfo, _ []byte) map[string]float64 {
	return nil
}

func (a *Seed3DAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	if task == nil {
		return nil, errors.New("task is nil")
	}
	return common.Marshal(service.TokenHub3DReceipt(task))
}
