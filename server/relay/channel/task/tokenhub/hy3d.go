package tokenhub

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	taskcommon "github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	Hy3DChannelName    = "tokenhub-hy3d"
	Hy3DSubmitPath     = "/v1/api/3d/submit"
	Hy3DQueryPath      = "/v1/api/3d/query"
	hy3DMinFaceCount   = 1000
	hy3DMaxFaceCount   = 2_000_000
	hy3DMaxPromptRunes = 4096
	hy3DMaxMultiViews  = 8
	hy3DMaxImageBytes  = 10 << 20
)

type hy3DMultiViewImage struct {
	ViewType        string `json:"view_type"`
	ViewImageURL    string `json:"view_image_url,omitempty"`
	ViewImageBase64 string `json:"view_image_base64,omitempty"`
}

type hy3DSubmitRequest struct {
	Model           string               `json:"model"`
	Prompt          string               `json:"prompt,omitempty"`
	ImageURL        string               `json:"image_url,omitempty"`
	ImageBase64     string               `json:"image_base64,omitempty"`
	MultiViewImages []hy3DMultiViewImage `json:"multi_view_images,omitempty"`
	GenerateType    string               `json:"generate_type,omitempty"`
	EnablePBR       *bool                `json:"enable_pbr,omitempty"`
	FaceCount       *int                 `json:"face_count,omitempty"`
	FaceStrictMode  *bool                `json:"face_strict_mode,omitempty"`
	TexRes          string               `json:"tex_res,omitempty"`
	ResultFormat    string               `json:"result_format,omitempty"`
	PolygonType     string               `json:"polygon_type,omitempty"`
}

type hy3DSubmitResponse struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Error   *struct {
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

type Hy3DFileArtifact struct {
	Type            string `json:"type"`
	URL             string `json:"url"`
	PreviewImageURL string `json:"preview_image_url,omitempty"`
}

type Hy3DQueryResponse struct {
	ID                   string             `json:"id,omitempty"`
	Model                string             `json:"model,omitempty"`
	Status               string             `json:"status,omitempty"`
	Data                 []Hy3DFileArtifact `json:"data,omitempty"`
	ResultCreditConsumed *int               `json:"result_credit_consumed,omitempty"`
	ResultCreditDetails  string             `json:"result_credit_details,omitempty"`
	ErrorMessage         string             `json:"error_message,omitempty"`
	Code                 int                `json:"code,omitempty"`
	Message              string             `json:"message,omitempty"`
}

type hy3DSubmitPlan struct {
	Spec            ratio_setting.Hy3DModelSpec
	Prompt          string
	ImageURL        string
	ImageBase64     string
	MultiViewImages []hy3DMultiViewImage
	GenerateType    string
	EnablePBR       bool
	FaceCount       *int
	FaceStrictMode  *bool
	TexRes          string
	ResultFormat    string
	PolygonType     string
	CreditPrice     float64
	ReserveAmount   float64
	Currency        string
}

// Hy3DTaskAdaptor implements Tencent TokenHub Hunyuan 3D (hy-3d-3.6 & hy-3d-3.6-flash)
// on /v1/api/3d/submit and /v1/api/3d/query with exact 0.12 CNY/credit billing.
type Hy3DTaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
	plan        *hy3DSubmitPlan
}

func (a *Hy3DTaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	a.ChannelType = info.ChannelType
	a.apiKey = info.ApiKey
	a.baseURL = resolveBaseURL(info.ApiKey, info.ChannelBaseUrl)
	info.ChannelBaseUrl = a.baseURL
}

func (a *Hy3DTaskAdaptor) GetModelList() []string {
	return []string{ratio_setting.Hy3DFlashModel, ratio_setting.Hy3DModel}
}

func (a *Hy3DTaskAdaptor) GetChannelName() string {
	return Hy3DChannelName
}

func normalizeHy3DImageBase64(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("image_base64 must not be empty")
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		comma := strings.IndexByte(trimmed, ',')
		if comma <= 0 {
			return "", errors.New("invalid image data URI")
		}
		header := strings.ToLower(strings.TrimSpace(trimmed[:comma]))
		if !strings.HasPrefix(header, "data:image/") || !strings.Contains(header, ";base64") {
			return "", errors.New("image data URI must use a base64 image MIME type")
		}
		trimmed = strings.TrimSpace(trimmed[comma+1:])
	}
	// Reject oversized payloads before decoding (~14 MB base64 for 10 MB image).
	if len(trimmed) > (hy3DMaxImageBytes*4/3)+64 {
		return "", errors.New("image_base64 exceeds 10 MB limit")
	}
	cleaned := strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(trimmed)
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(cleaned)
		if err != nil {
			return "", errors.New("image_base64 must be valid base64")
		}
	}
	if len(decoded) == 0 || len(decoded) > hy3DMaxImageBytes {
		return "", errors.New("decoded image must be non-empty and within 10 MB")
	}
	if !strings.HasPrefix(http.DetectContentType(decoded), "image/") {
		return "", errors.New("image_base64 must contain a valid PNG, JPEG, WebP, GIF, or BMP image")
	}
	return base64.StdEncoding.EncodeToString(decoded), nil
}

func normalizeHy3DImageField(urlInput, base64Input, fieldLabel string) (string, string, error) {
	u := strings.TrimSpace(urlInput)
	b64 := strings.TrimSpace(base64Input)
	if u != "" && b64 != "" {
		return "", "", fmt.Errorf("%s URL and base64 are mutually exclusive", fieldLabel)
	}
	if u != "" {
		if strings.HasPrefix(strings.ToLower(u), "data:") {
			normalized, err := normalizeHy3DImageBase64(u)
			if err != nil {
				return "", "", fmt.Errorf("%s: %w", fieldLabel, err)
			}
			return "", normalized, nil
		}
		if !validHTTPSMediaURL(u) {
			return "", "", fmt.Errorf("%s must be an https URL or image data URI", fieldLabel)
		}
		return u, "", nil
	}
	if b64 != "" {
		normalized, err := normalizeHy3DImageBase64(b64)
		if err != nil {
			return "", "", fmt.Errorf("%s: %w", fieldLabel, err)
		}
		return "", normalized, nil
	}
	return "", "", nil
}

func (a *Hy3DTaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	var raw struct {
		Model           string               `json:"model"`
		Prompt          string               `json:"prompt"`
		ImageURL        string               `json:"image_url"`
		ImageBase64     string               `json:"image_base64"`
		MultiViewImages []hy3DMultiViewImage `json:"multi_view_images"`
		GenerateType    string               `json:"generate_type"`
		EnablePBR       *bool                `json:"enable_pbr"`
		FaceCount       *int                 `json:"face_count"`
		FaceStrictMode  *bool                `json:"face_strict_mode"`
		TexRes          string               `json:"tex_res"`
		ResultFormat    string               `json:"result_format"`
		PolygonType     string               `json:"polygon_type"`
	}
	if err := common.UnmarshalBodyReusable(c, &raw); err != nil {
		return service.TaskErrorWrapperLocal(errors.New("invalid 3D request body"), "invalid_request", http.StatusBadRequest)
	}
	modelName := strings.TrimSpace(raw.Model)
	if info != nil && strings.TrimSpace(info.OriginModelName) != "" {
		modelName = strings.TrimSpace(info.OriginModelName)
	} else if info != nil && strings.TrimSpace(info.UpstreamModelName) != "" {
		modelName = strings.TrimSpace(info.UpstreamModelName)
	}
	spec, ok := ratio_setting.Hy3DForModel(modelName)
	if !ok && info != nil && strings.TrimSpace(info.UpstreamModelName) != "" {
		spec, ok = ratio_setting.Hy3DForModel(info.UpstreamModelName)
	}
	if !ok {
		return service.TaskErrorWrapperLocal(fmt.Errorf("unsupported 3D model %q", modelName), "invalid_model", http.StatusBadRequest)
	}
	prompt := strings.TrimSpace(raw.Prompt)
	if utf8.RuneCountInString(prompt) > hy3DMaxPromptRunes {
		return service.TaskErrorWrapperLocal(fmt.Errorf("prompt exceeds %d characters", hy3DMaxPromptRunes), "invalid_request", http.StatusBadRequest)
	}
	imageURL, imageB64, err := normalizeHy3DImageField(raw.ImageURL, raw.ImageBase64, "image")
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	hasPrimaryImage := imageURL != "" || imageB64 != ""

	var multiViews []hy3DMultiViewImage
	hasFrontInMulti := false
	if len(raw.MultiViewImages) > 0 {
		if len(raw.MultiViewImages) > hy3DMaxMultiViews {
			return service.TaskErrorWrapperLocal(fmt.Errorf("multi_view_images supports at most %d views", hy3DMaxMultiViews), "invalid_request", http.StatusBadRequest)
		}
		seenViews := make(map[string]bool, len(raw.MultiViewImages))
		multiViews = make([]hy3DMultiViewImage, 0, len(raw.MultiViewImages))
		for idx, item := range raw.MultiViewImages {
			vt := strings.ToLower(strings.TrimSpace(item.ViewType))
			switch vt {
			case "front", "left", "right", "back", "top", "bottom", "left_back", "right_back":
			default:
				return service.TaskErrorWrapperLocal(fmt.Errorf("multi_view_images[%d].view_type %q is invalid (use front, left, right, back, top, bottom, left_back, or right_back)", idx, item.ViewType), "invalid_request", http.StatusBadRequest)
			}
			if seenViews[vt] {
				return service.TaskErrorWrapperLocal(fmt.Errorf("duplicate multi_view_images view_type %q", vt), "invalid_request", http.StatusBadRequest)
			}
			seenViews[vt] = true
			if vt == "front" {
				hasFrontInMulti = true
			}
			vu, vb, vErr := normalizeHy3DImageField(item.ViewImageURL, item.ViewImageBase64, fmt.Sprintf("multi_view_images[%d]", idx))
			if vErr != nil {
				return service.TaskErrorWrapperLocal(vErr, "invalid_request", http.StatusBadRequest)
			}
			if vu == "" && vb == "" {
				return service.TaskErrorWrapperLocal(fmt.Errorf("multi_view_images[%d] requires view_image_url or view_image_base64", idx), "invalid_request", http.StatusBadRequest)
			}
			multiViews = append(multiViews, hy3DMultiViewImage{
				ViewType:        vt,
				ViewImageURL:    vu,
				ViewImageBase64: vb,
			})
		}
	}
	hasAnyImage := hasPrimaryImage || len(multiViews) > 0
	if prompt == "" && !hasAnyImage {
		return service.TaskErrorWrapperLocal(errors.New("prompt, image_url, image_base64, or multi_view_images is required"), "invalid_request", http.StatusBadRequest)
	}
	if prompt != "" && hasAnyImage {
		return service.TaskErrorWrapperLocal(errors.New("prompt cannot be combined with image_url, image_base64, or multi_view_images"), "invalid_request", http.StatusBadRequest)
	}
	if len(multiViews) > 0 && !hasPrimaryImage && !hasFrontInMulti {
		return service.TaskErrorWrapperLocal(errors.New("multi_view_images requires a front view (either view_type=\"front\" or top-level image_url/image_base64)"), "invalid_request", http.StatusBadRequest)
	}
	if hasPrimaryImage && hasFrontInMulti {
		return service.TaskErrorWrapperLocal(errors.New("do not supply both top-level image_url/image_base64 and multi_view_images view_type=\"front\""), "invalid_request", http.StatusBadRequest)
	}

	genType := strings.TrimSpace(raw.GenerateType)
	switch strings.ToLower(genType) {
	case "", "normal":
		genType = "Normal"
	case "geometry":
		genType = "Geometry"
	default:
		return service.TaskErrorWrapperLocal(errors.New("generate_type must be Normal or Geometry"), "invalid_request", http.StatusBadRequest)
	}
	enablePBR := false
	if raw.EnablePBR != nil {
		enablePBR = *raw.EnablePBR
	}
	var faceCount *int
	if raw.FaceCount != nil {
		fc := *raw.FaceCount
		if fc < hy3DMinFaceCount || fc > hy3DMaxFaceCount {
			return service.TaskErrorWrapperLocal(fmt.Errorf("face_count must be between %d and %d", hy3DMinFaceCount, hy3DMaxFaceCount), "invalid_request", http.StatusBadRequest)
		}
		faceCount = &fc
	}
	var faceStrictMode *bool
	if raw.FaceStrictMode != nil {
		v := *raw.FaceStrictMode
		faceStrictMode = &v
	}
	texRes := strings.ToLower(strings.TrimSpace(raw.TexRes))
	if texRes != "" && texRes != "2k" && texRes != "4k" && texRes != "8k" {
		return service.TaskErrorWrapperLocal(errors.New("tex_res must be 2k, 4k, or 8k"), "invalid_request", http.StatusBadRequest)
	}
	resultFormat := strings.ToLower(strings.TrimSpace(raw.ResultFormat))
	if resultFormat != "" {
		switch resultFormat {
		case "glb", "obj", "fbx", "stl", "usdz":
		default:
			return service.TaskErrorWrapperLocal(errors.New("result_format must be glb, obj, fbx, stl, or usdz"), "invalid_request", http.StatusBadRequest)
		}
	}
	polygonType := strings.ToLower(strings.TrimSpace(raw.PolygonType))
	if polygonType != "" && polygonType != "triangle" && polygonType != "quadrilateral" {
		return service.TaskErrorWrapperLocal(errors.New("polygon_type must be triangle or quadrilateral"), "invalid_request", http.StatusBadRequest)
	}

	market := model.WalletMarketEnterprise
	if info != nil && info.WalletMarket != "" {
		market = info.WalletMarket
	}
	creditPrice, ok := ratio_setting.Hy3DCreditPriceForMarket(spec.ID, market)
	if !ok {
		return service.TaskErrorWrapperLocal(fmt.Errorf("3D USD pricing is not configured for %q", spec.ID), "billing_unavailable", http.StatusServiceUnavailable)
	}
	currency := "CNY"
	reserveAmount := spec.ReserveCNY
	if market == model.WalletMarketGlobal {
		currency = "USD"
		reserveAmount = math.Round(float64(spec.MaxCredits)*creditPrice*10000) / 10000
	}

	a.plan = &hy3DSubmitPlan{
		Spec:            spec,
		Prompt:          prompt,
		ImageURL:        imageURL,
		ImageBase64:     imageB64,
		MultiViewImages: multiViews,
		GenerateType:    genType,
		EnablePBR:       enablePBR,
		FaceCount:       faceCount,
		FaceStrictMode:  faceStrictMode,
		TexRes:          texRes,
		ResultFormat:    resultFormat,
		PolygonType:     polygonType,
		CreditPrice:     creditPrice,
		ReserveAmount:   reserveAmount,
		Currency:        currency,
	}
	action := "text_to_3d"
	if len(multiViews) > 0 {
		action = "multi_view_to_3d"
	} else if hasPrimaryImage {
		action = "image_to_3d"
	}
	if info != nil && info.TaskRelayInfo != nil {
		if strings.TrimSpace(info.OriginModelName) == "" {
			info.OriginModelName = spec.ID
		}
		info.Action = action
	}
	c.Set("task_request", relaycommon.TaskSubmitReq{Model: spec.ID, Prompt: prompt})
	return nil
}

func (a *Hy3DTaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(a.baseURL), "/")
	if base == "" && info != nil {
		base = resolveBaseURL(info.ApiKey, info.ChannelBaseUrl)
	}
	if base == "" {
		return "", errors.New("tokenhub 3d has no upstream base url")
	}
	return base + Hy3DSubmitPath, nil
}

func (a *Hy3DTaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	return nil
}

func (a *Hy3DTaskAdaptor) BuildRequestBody(_ *gin.Context, _ *relaycommon.RelayInfo) (io.Reader, error) {
	if a.plan == nil {
		return nil, errors.New("tokenhub 3d request not validated")
	}
	req := hy3DSubmitRequest{
		Model:           a.plan.Spec.ID,
		Prompt:          a.plan.Prompt,
		ImageURL:        a.plan.ImageURL,
		ImageBase64:     a.plan.ImageBase64,
		MultiViewImages: a.plan.MultiViewImages,
		GenerateType:    a.plan.GenerateType,
		FaceCount:       a.plan.FaceCount,
		FaceStrictMode:  a.plan.FaceStrictMode,
		ResultFormat:    a.plan.ResultFormat,
		PolygonType:     a.plan.PolygonType,
	}
	if a.plan.GenerateType != "Geometry" {
		enablePBR := a.plan.EnablePBR
		req.EnablePBR = &enablePBR
		req.TexRes = a.plan.TexRes
	}
	data, err := common.Marshal(req)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(data), nil
}

func (a *Hy3DTaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *Hy3DTaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	if resp == nil || resp.Body == nil || info == nil {
		return "", nil, service.TaskErrorWrapperLocal(errors.New("Upstream 3D service returned an empty response"), "invalid_response", http.StatusBadGateway)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	var parsed hy3DSubmitResponse
	if err := common.Unmarshal(body, &parsed); err != nil {
		return "", body, service.TaskErrorWrapperLocal(errors.New("Upstream 3D service returned invalid JSON"), "invalid_response", http.StatusBadGateway)
	}
	// Check task ID first: never discard an already-created paid task even if
	// the upstream envelope also includes a non-empty message or warning code.
	id := strings.TrimSpace(parsed.ID)
	if validTokenHubTaskID(id) {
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
	hasExplicitError := parsed.Code != 0 || (parsed.Error != nil && (magiErrorCodeString(parsed.Error.Code) != "" || strings.TrimSpace(parsed.Error.Message) != ""))
	if hasExplicitError {
		c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(body)))
		c.Set(service.VideoProviderStatusKey, resp.StatusCode)
		msg, code, status, definiteRejection := SanitizeTokenHubSubmitError("3d", resp.StatusCode, body)
		if definiteRejection {
			c.Set("video_submission_rejected", true)
		}
		return "", body, service.TaskErrorWrapper(errors.New(msg), code, status)
	}
	return "", body, service.TaskErrorWrapperLocal(errors.New("Upstream 3D service did not accept task"), "invalid_response", http.StatusBadGateway)
}

func (a *Hy3DTaskAdaptor) FetchTask(baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, body, proxy)
}

func (a *Hy3DTaskAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID := strings.TrimSpace(bodyString(body, "task_id"))
	if !validTokenHubTaskID(taskID) {
		return nil, errors.New("invalid TokenHub 3D task ID")
	}
	modelName := strings.TrimSpace(bodyString(body, "model"))
	if !ratio_setting.IsHy3DUpstreamModel(modelName) {
		if origin := strings.TrimSpace(bodyString(body, "origin_model")); ratio_setting.IsHy3DUpstreamModel(origin) {
			modelName = origin
		} else {
			modelName = ratio_setting.Hy3DFlashModel
		}
	}
	reqBytes, _ := common.Marshal(map[string]string{"model": modelName, "id": taskID})
	uri := resolveBaseURL(key, baseURL) + Hy3DQueryPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uri, bytes.NewReader(reqBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return resp, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if len(data) > 2<<20 {
		return nil, errors.New("TokenHub 3D status response is too large")
	}
	var q Hy3DQueryResponse
	if err := common.Unmarshal(data, &q); err != nil {
		return nil, errors.New("invalid TokenHub 3D status response")
	}
	if q.Code != 0 && strings.TrimSpace(q.Status) == "" {
		return nil, fmt.Errorf("tokenhub 3d query failed: %s", taskProviderMessage(q.Message, q.Code))
	}
	if strings.TrimSpace(q.ID) == "" {
		q.ID = taskID
	}
	if strings.TrimSpace(q.Model) == "" {
		q.Model = modelName
	}
	if enriched, mErr := common.Marshal(q); mErr == nil {
		data = enriched
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(data)),
	}, nil
}

func (a *Hy3DTaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	var q Hy3DQueryResponse
	if err := common.Unmarshal(respBody, &q); err != nil {
		return nil, fmt.Errorf("failed to unmarshal tokenhub 3d status: %w", err)
	}
	info := &relaycommon.TaskInfo{TaskID: strings.TrimSpace(q.ID)}
	switch strings.ToLower(strings.TrimSpace(q.Status)) {
	case "queued", "submitted":
		info.Status = model.TaskStatusQueued
		info.Progress = taskcommon.ProgressQueued
	case "in_progress", "processing", "running":
		info.Status = model.TaskStatusInProgress
		info.Progress = taskcommon.ProgressInProgress
	case "completed", "succeeded", "success":
		primaryURL := ""
		for _, pref := range []string{"glb", "obj", "fbx", "usdz", "stl", ""} {
			if candidate := PickHy3DArtifactURL(q.Data, pref); candidate != "" {
				primaryURL = candidate
				break
			}
		}
		if !validHTTPSMediaURL(primaryURL) {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("TokenHub 3D result has no valid HTTPS mesh URL")
		}
		info.Status = model.TaskStatusSuccess
		info.Progress = taskcommon.ProgressComplete
		info.Url = primaryURL
		if q.ResultCreditConsumed != nil {
			info.TotalTokens = *q.ResultCreditConsumed
		}
	case "failed", "failure":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		info.ErrorCode = "generation_failed"
		msg := strings.TrimSpace(common.MaskSensitiveInfo(relaycommon.SanitizePollFailureReason(relaycommon.StripUpstreamRequestID(q.ErrorMessage))))
		if msg == "" {
			msg = strings.TrimSpace(common.MaskSensitiveInfo(relaycommon.SanitizePollFailureReason(relaycommon.StripUpstreamRequestID(q.Message))))
		}
		if msg == "" {
			msg = "Hunyuan 3D generation failed"
		}
		info.Reason = msg
	default:
		return nil, fmt.Errorf("unknown TokenHub 3D status: %s", q.Status)
	}
	return info, nil
}

func PickHy3DArtifactURL(files []Hy3DFileArtifact, preferredType string) string {
	pref := strings.ToLower(strings.TrimSpace(preferredType))
	if pref == "preview" {
		for _, f := range files {
			if validHTTPSMediaURL(f.PreviewImageURL) {
				return strings.TrimSpace(f.PreviewImageURL)
			}
		}
		for _, f := range files {
			if strings.EqualFold(strings.TrimSpace(f.Type), "image") && validHTTPSMediaURL(f.URL) {
				return strings.TrimSpace(f.URL)
			}
		}
		return ""
	}
	for _, f := range files {
		if strings.EqualFold(strings.TrimSpace(f.Type), "image") {
			continue
		}
		if pref == "" || strings.EqualFold(strings.TrimSpace(f.Type), pref) {
			if validHTTPSMediaURL(f.URL) {
				return strings.TrimSpace(f.URL)
			}
		}
	}
	return ""
}

func (a *Hy3DTaskAdaptor) EstimateBilling(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil {
		return nil
	}
	currency := a.plan.Currency
	if currency == "" {
		currency = "CNY"
	}
	reserve := a.plan.ReserveAmount
	if reserve <= 0 && currency != "USD" {
		reserve = a.plan.Spec.ReserveCNY
	}
	if reserve <= 0 {
		return nil
	}
	if c != nil {
		meta := map[string]any{
			"billing_mode": service.TokenHub3DBillingMode,
			"currency":     currency,
		}
		if currency == "USD" {
			meta["credit_price_usd"] = a.plan.CreditPrice
			meta["reserve_usd"] = reserve
		} else {
			meta["credit_price_cny"] = ratio_setting.Hy3DCreditPriceCNY
			meta["reserve_cny"] = reserve
		}
		c.Set("video_second_billing", meta)
	}
	return map[string]float64{"billable_units": reserve}
}

func (a *Hy3DTaskAdaptor) AdjustBillingOnSubmit(_ *relaycommon.RelayInfo, _ []byte) map[string]float64 {
	return nil
}

func (a *Hy3DTaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	if task == nil {
		return nil, errors.New("task is nil")
	}
	return common.Marshal(service.TokenHub3DReceipt(task))
}
