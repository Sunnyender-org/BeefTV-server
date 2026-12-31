package tencent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const vodImageBaseURL = "https://vod.tencentcloudapi.com"

const (
	vodStandardInputBytes = 7_000_000
	vodStandardBodyBytes  = 10_000_000
	vodGatewayBodyBytes   = 70_000_000
)

// Standard VOD uses an explicit credential discriminator so an existing Hunyuan
// channel can never accidentally submit a billable VOD task.
// Key: vod|SubAppId|SecretId|SecretKey. Model mapping: vod/OG/image2_medium/1K.
type VODImageAdaptor struct {
	openai.Adaptor
	action, authorization     string
	timestamp                 int64
	subAppID                  int64
	secretID, secretKey       string
	customSize                string
	aspectRatio               string
	modelVersion, resolution  string
	modelName                 string
	outputFormat              string
	resultFormat              string
	outputCount               int
	pricedContract            [32]byte
	pollInterval, pollTimeout time.Duration
	uploadReference           func(context.Context, []byte) (string, error)
}

func (a *VODImageAdaptor) Init(info *relaycommon.RelayInfo) {
	a.Adaptor.Init(info)
	a.modelName = "OG"
	a.uploadReference = service.UploadCOSImageReference
	a.pollInterval = 3 * time.Second
	a.pollTimeout = service.SyncImageWait
	if info.ChannelBaseUrl == "" || info.ChannelBaseUrl == "https://hunyuan.tencentcloudapi.com" {
		info.ChannelBaseUrl = vodImageBaseURL
	}
}
func (a *VODImageAdaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info.RelayMode != relayconstant.RelayModeImagesGenerations && info.RelayMode != relayconstant.RelayModeImagesEdits {
		return "", errors.New("VOD standard credentials support image requests only")
	}
	return strings.TrimRight(info.ChannelBaseUrl, "/") + "/", nil
}
func (a *VODImageAdaptor) RequiresImageRequestConversion(*relaycommon.RelayInfo) bool { return true }

func (a *VODImageAdaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	if info.RelayMode != relayconstant.RelayModeImagesGenerations && info.RelayMode != relayconstant.RelayModeImagesEdits {
		return nil, errors.New("VOD standard credentials support image requests only")
	}
	parts := strings.Split(info.ApiKey, "|")
	if len(parts) != 4 || parts[0] != "vod" || strings.TrimSpace(parts[2]) == "" || strings.TrimSpace(parts[3]) == "" {
		return nil, errors.New("VOD key must use vod|SubAppId|SecretId|SecretKey")
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || id <= 0 {
		return nil, errors.New("VOD SubAppId must be a positive integer")
	}
	a.subAppID = id
	a.secretID = parts[2]
	a.secretKey = parts[3]
	if strings.HasPrefix(tokenHubEffectiveModel(info), "vod/MJ/") {
		return a.convertMidjourneyImage(c, info, request)
	}
	if strings.HasPrefix(tokenHubEffectiveModel(info), "vod/GG/") {
		return a.convertGGImage(c, info, request)
	}
	model := strings.Split(tokenHubEffectiveModel(info), "/")
	if (len(model) != 3 && len(model) != 4) || model[0] != "vod" || model[1] != "OG" {
		return nil, errors.New("VOD model mapping must be vod/OG/<version>/<1K|2K|4K>")
	}
	version, resolution := model[2], ""
	if len(model) == 4 {
		resolution = model[3]
	} else {
		p := info.PriceData.ImagePricing
		if p == nil || constant.TencentImageFallbackModel(info.OriginModelName) != "" {
			request, resolution, err = legacyVODImageSelection(request, info.OriginModelName, version)
			if err != nil {
				return nil, err
			}
			version += "_" + request.Quality
		} else if dto.TencentImageFamily(p.Model) != version {
			return nil, errors.New("dynamic VOD mappings require a priced Tencent image model")
		} else {
			version, resolution = version+"_"+p.Quality, p.Resolution
		}
	}
	family := version
	for _, quality := range []string{"low", "medium", "high", "xhigh", "max"} {
		family = strings.TrimSuffix(family, "_"+quality)
	}
	if err := validatePricedImageRequest(info, request, family); err != nil {
		return nil, err
	}
	a.modelVersion, a.resolution = version, resolution
	validVersion := version == "image2_low" || version == "image2_medium" || version == "image2_high"
	for _, family := range []string{"image2.5_flare_", "image2.5_sunburst_", "image2.6_flare_", "image2.6_sunburst_"} {
		for _, quality := range []string{"low", "medium", "high", "xhigh", "max"} {
			if version == family+quality {
				validVersion = true
			}
		}
	}
	if !validVersion || (resolution != "1K" && resolution != "2K" && resolution != "4K") {
		return nil, errors.New("unsupported VOD OG version or resolution")
	}
	// Each public model names one resolution/quality tier with its own explicit
	// fixed price. Never infer an upstream procurement price or let size/quality
	// silently switch the configured tier.
	if !info.PriceData.UsePrice || info.PriceData.ModelPrice <= 0 {
		return nil, errors.New("VOD images require an explicit per-image price for each model and resolution")
	}
	if request.N != nil && (*request.N < 1 || *request.N > 8) {
		return nil, errors.New("VOD OG n must be between 1 and 8")
	}
	a.outputCount = 1
	if request.N != nil {
		a.outputCount = int(*request.N)
	}
	legacyFallback := constant.TencentImageFallbackModel(info.OriginModelName) != ""
	if request.ResponseFormat != "" && request.ResponseFormat != "url" && !(legacyFallback && request.ResponseFormat == "b64_json") {
		return nil, errors.New("VOD standard images return URLs; response_format must be url")
	}
	a.resultFormat = request.ResponseFormat
	if request.Quality != "" && !strings.HasSuffix(version, "_"+request.Quality) {
		return nil, errors.New("quality must match the configured VOD model version")
	}
	a.customSize, err = vodImageCustomSize(request.Size, version, resolution)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(request.Prompt) == "" {
		return nil, errors.New("prompt is required")
	}
	if len(request.OutputCompression) > 0 || len(request.PartialImages) > 0 || len(request.Moderation) > 0 || len(request.ExtraFields) > 0 || len(request.InputFidelity) > 0 || len(request.Style) > 0 || request.LogoAdd != nil || request.Watermark != nil {
		return nil, errors.New("unsupported VOD OG image parameter")
	}
	files := []map[string]any{}
	base64Bytes := 0
	hasBase64 := false
	for _, raw := range []jsonRawImage{{request.Image, ""}, {request.Images, ""}, {request.ReferenceImages, ""}, {request.RefAssets, ""}, {request.Mask, "mask"}, {request.MaskImageURL, "mask"}} {
		refs, err := tokenHubOGReferences(raw.data)
		if err != nil {
			return nil, err
		}
		if raw.kind == "mask" && len(refs) > 1 {
			return nil, errors.New("VOD supports one mask image")
		}
		for _, ref := range refs {
			file := map[string]any{}
			if strings.HasPrefix(ref.ImageURL, "data:") {
				split := strings.Index(ref.ImageURL, ",")
				if split < 0 || !strings.Contains(ref.ImageURL[:split], ";base64") {
					return nil, errors.New("VOD reference must be a base64 data URL or HTTP URL")
				}
				data := ref.ImageURL[split+1:]
				decoded, err := base64.StdEncoding.DecodeString(data)
				if err != nil {
					return nil, errors.New("invalid reference base64")
				}
				base64Bytes += len(decoded)
				hasBase64 = true
				if base64Bytes > 70<<20 {
					return nil, errors.New("VOD base64 inputs must total at most 70 MB")
				}
				file["Type"] = "Base64"
				file["Base64"] = data
			} else {
				u, err := url.Parse(ref.ImageURL)
				if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
					return nil, errors.New("VOD reference must be an HTTP URL or base64 data URL")
				}
				file["Type"] = "Url"
				file["Url"] = ref.ImageURL
			}
			if raw.kind != "" {
				file["ReferenceType"] = raw.kind
			}
			files = append(files, file)
		}
	}
	masks := 0
	for _, f := range files {
		if f["ReferenceType"] == "mask" {
			masks++
		}
	}
	if masks > 1 || len(files)-masks > 16 || (masks > 0 && len(files) == masks) {
		return nil, errors.New("VOD requires at most 16 images and one mask with an input image")
	}
	if info.RelayMode == relayconstant.RelayModeImagesEdits && len(files)-masks == 0 {
		return nil, errors.New("image edits require reference images")
	}
	out := map[string]any{"StorageMode": "Temporary", "Resolution": resolution}
	if request.N != nil {
		out["OutputImageCount"] = request.N
	}
	is26 := strings.HasPrefix(version, "image2.6_")
	opts, err := parseTencentImage26Options(request, is26, true)
	if err != nil {
		return nil, err
	}
	a.outputFormat = opts.OutputFormat
	parameters := map[string]any{}
	if a.customSize != "" {
		parameters["size"] = a.customSize
	}
	switch opts.OutputFormat {
	case "png", "jpeg":
		out["OutputFormat"] = opts.OutputFormat
	case "gif":
		if resolution != "1K" {
			return nil, errors.New("gif output_format requires 1K resolution")
		}
		delete(out, "Resolution")
		a.resolution = ""
		a.customSize = ""
		delete(parameters, "size")
		parameters["output_format"] = "gif"
		if opts.FrameCount != nil {
			parameters["frame_count"] = *opts.FrameCount
		}
		if opts.FrameDurationMs != nil {
			parameters["frame_duration_ms"] = *opts.FrameDurationMs
		}
	case "svg":
		parameters["output_format"] = "svg"
		if len(opts.SVG) > 0 {
			parameters["svg"] = opts.SVG
		}
	}
	if opts.Complexity != "" {
		parameters["complexity"] = opts.Complexity
	}
	if len(request.Background) > 0 {
		var background string
		if common.Unmarshal(request.Background, &background) != nil || (background != "transparent" && background != "opaque" && background != "auto") {
			return nil, errors.New("background must be transparent, opaque or auto")
		}
		if background == "transparent" {
			if opts.OutputFormat == "jpeg" || opts.OutputFormat == "gif" || opts.OutputFormat == "svg" {
				return nil, errors.New("transparent background requires output_format png")
			}
			out["OutputFormat"] = "png"
			parameters["background"] = background
		}
	}
	a.modelName = "OG"
	if vodOGToVega20ProEnabled(info) {
		if vegaVersion, ok := vodOGToVega20ProVersion(version, resolution, a.customSize, len(files), masks, opts.OutputFormat, opts.Complexity); ok {
			a.modelName = "wand-vega-image"
			a.modelVersion = vegaVersion
			common.SysLog("vod_image route model=" + info.OriginModelName + " og=" + version + "/" + resolution + " -> wand-vega-image/" + vegaVersion + " refs=" + strconv.Itoa(len(files)))
		}
	}
	body := map[string]any{"SubAppId": id, "ModelName": a.modelName, "ModelVersion": a.modelVersion, "Prompt": request.Prompt, "OutputConfig": out}
	if len(parameters) > 0 {
		encodedParameters, err := common.Marshal(parameters)
		if err != nil {
			return nil, err
		}
		extInfo, err := common.Marshal(map[string]string{"AdditionalParameters": string(encodedParameters)})
		if err != nil {
			return nil, err
		}
		body["ExtInfo"] = string(extInfo)
	}
	if len(files) > 0 {
		body["FileInfos"] = files
	}
	encoded, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	if hasBase64 {
		useCOS, routeErr := vodImageRequiresCOS(info.ChannelBaseUrl, base64Bytes, len(encoded))
		if routeErr != nil {
			return nil, routeErr
		}
		if useCOS {
			for _, file := range files {
				if file["Type"] != "Base64" {
					continue
				}
				data, decodeErr := base64.StdEncoding.DecodeString(file["Base64"].(string))
				if decodeErr != nil {
					return nil, errors.New("invalid reference base64")
				}
				if a.uploadReference == nil {
					return nil, errors.New("COS reference uploader unavailable")
				}
				value, uploadErr := a.uploadReference(c.Request.Context(), data)
				if uploadErr != nil {
					return nil, uploadErr
				}
				delete(file, "Base64")
				file["Type"], file["Url"] = "Url", value
			}
			info.ChannelBaseUrl = vodImageBaseURL
			encoded, err = common.Marshal(body)
			if err != nil {
				return nil, err
			}
		}
	}

	a.pricedContract, err = imageContractHash(encoded, true)
	if err != nil {
		return nil, err
	}
	return body, nil
}

// Keep small Base64 edits on the standard API. Large inputs use private COS
// URLs instead of the provider's large-body gateway. Custom origins stay intact.
func vodImageRequiresCOS(base string, inputBytes, bodyBytes int) (bool, error) {
	if bodyBytes > vodGatewayBodyBytes {
		return false, errors.New("VOD encoded image request must total at most 70 MB")
	}
	return (base == vodImageBaseURL || base == "https://gateway.vod-qcloud.com") &&
		(inputBytes >= vodStandardInputBytes || bodyBytes >= vodStandardBodyBytes), nil
}

func vodImageCustomSize(value, version, resolution string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, resolution) {
		return "", nil
	}
	if strings.EqualFold(value, "auto") {
		if !dto.TencentUpstreamSupportsAdaptiveSize("vod/OG/" + version + "/" + resolution) {
			return "", errors.New("auto size requires a verified 1K adaptive VOD OG model")
		}
		return "auto", nil
	}
	if strings.EqualFold(value, "1K") || strings.EqualFold(value, "2K") || strings.EqualFold(value, "4K") {
		return "", errors.New("size must match the configured VOD resolution (1K, 2K or 4K)")
	}
	size, err := normalizeTokenHubOGSize(value)
	if err != nil {
		return "", err
	}
	parts := strings.Split(size, "x")
	w, _ := strconv.Atoi(parts[0])
	h, _ := strconv.Atoi(parts[1])
	tier := dto.TencentImagePixelTier(w, h)
	if tier != resolution {
		return "", errors.New("pixel size must match the configured VOD resolution tier")
	}
	return size, nil
}

// The reference bytes stay within the parsed image request; no second upload or
// signed-result download is needed for standard VOD image submission.
type jsonRawImage struct {
	data []byte
	kind string
}

func (a *VODImageAdaptor) SetupRequestHeader(c *gin.Context, header *http.Header, info *relaycommon.RelayInfo) error {
	header.Set("Content-Type", "application/json")
	header.Set("Authorization", a.authorization)
	header.Set("X-TC-Action", a.action)
	header.Set("X-TC-Version", "2018-07-17")
	header.Set("X-TC-Timestamp", strconv.FormatInt(a.timestamp, 10))
	return nil
}

// Sign the actual bytes after parameter overrides, for both submission and
// polling. The existing HTTP transport retains proxy and cancellation behavior.
func (a *VODImageAdaptor) call(c *gin.Context, info *relaycommon.RelayInfo, action string, body []byte) (*http.Response, error) {
	endpoint, err := url.Parse(info.ChannelBaseUrl)
	if err != nil || endpoint.Host == "" || (endpoint.Path != "" && endpoint.Path != "/") || endpoint.RawQuery != "" {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: errors.New("VOD endpoint must be an origin URL")}
	}
	overrides, err := channel.ResolveHeaderOverride(info, c)
	if err != nil {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: err}
	}
	for name := range overrides {
		switch strings.ToLower(name) {
		case "authorization", "host", "content-type", "x-tc-action", "x-tc-version", "x-tc-timestamp":
			return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: errors.New("VOD signature headers cannot be overridden")}
		}
	}
	a.action = action
	a.timestamp = time.Now().Unix()
	a.authorization = vodAuthorization(a.secretID, a.secretKey, endpoint.Host, action, body, a.timestamp)
	response, requestErr := channel.DoApiRequest(a, c, info, bytes.NewReader(body))
	service.LimitDirectImageResponse(c, response)
	return response, requestErr
}

type vodImageEnvelope struct {
	Response struct {
		TaskID    string                          `json:"TaskId"`
		RequestID string                          `json:"RequestId"`
		Error     *struct{ Code, Message string } `json:"Error"`
		Task      *struct {
			Status     string `json:"Status"`
			ErrCode    int    `json:"ErrCode"`
			ErrCodeExt string `json:"ErrCodeExt"`
			Message    string `json:"Message"`
			Output     struct {
				Files []struct {
					URL string `json:"FileUrl"`
				} `json:"FileInfos"`
			} `json:"Output"`
		} `json:"AigcImageTask"`
	} `json:"Response"`
}

func (a *VODImageAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, reader io.Reader) (any, error) {
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: err}
	}
	// Re-validate billable identity after admin parameter overrides.
	var submitted struct {
		SubAppID                int64 `json:"SubAppId"`
		ModelName, ModelVersion string
		ExtInfo                 string
		Output                  struct {
			Resolution  string
			AspectRatio string
		} `json:"OutputConfig"`
	}
	if common.Unmarshal(body, &submitted) != nil {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: errors.New("invalid VOD image body")}
	}
	if submitted.SubAppID != a.subAppID || submitted.ModelName != a.modelName || submitted.ModelVersion != a.modelVersion || submitted.Output.Resolution != a.resolution || submitted.Output.AspectRatio != a.aspectRatio {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: errors.New("VOD overrides must not change application, model or price tier")}
	}
	var ext struct{ AdditionalParameters string }
	var parameters struct{ Size string }
	if (submitted.ExtInfo != "" && common.UnmarshalJsonStr(submitted.ExtInfo, &ext) != nil) ||
		(ext.AdditionalParameters != "" && common.UnmarshalJsonStr(ext.AdditionalParameters, &parameters) != nil) || parameters.Size != a.customSize {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: errors.New("VOD overrides must not change the requested image size")}
	}
	contract, err := imageContractHash(body, true)
	if err != nil || contract != a.pricedContract {
		return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: errors.New("VOD overrides must preserve the image inputs, storage mode and output count")}
	}
	if publicTaskID := service.ObservedImageTaskID(c); publicTaskID != "" && strings.TrimSpace(gjson.GetBytes(body, "SessionContext").String()) == "" {
		if ctxToken := service.SignedTaskCallbackContext(publicTaskID, 0); ctxToken != "" {
			if withCtx, setErr := sjson.SetBytes(body, "SessionContext", ctxToken); setErr == nil {
				body = withCtx
			}
		}
	}
	resp, err := a.call(c, info, "CreateAigcImageTask", body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return resp, nil
	}
	defer service.CloseResponseBodyGracefully(resp)
	var envelope vodImageEnvelope
	if err := common.DecodeJson(resp.Body, &envelope); err != nil {
		return nil, errors.New("invalid VOD submission response; result unknown")
	}
	if envelope.Response.Error != nil {
		return vodImageResult(envelope, "", false), nil
	}
	taskID := envelope.Response.TaskID
	if taskID == "" {
		return nil, errors.New("VOD submission omitted TaskId; result unknown")
	}
	if err := service.SetSyncImageUpstreamIdentity(c, taskID, envelope.Response.RequestID); err != nil {
		c.Set("sync_image_poll_stop_reason", "identity_persist_failed")
		return vodImageUnknown(taskID), nil
	}
	if c.GetBool("durable_sync_image") && c.GetString(service.MediaTaskRefContextKey) != "" {
		c.Set("sync_image_poll_stop_reason", "managed_async_handoff")
		return vodImageUnknown(taskID), nil
	}
	if info.ChannelBaseUrl == "https://gateway.vod-qcloud.com" {
		info.ChannelBaseUrl = vodImageBaseURL
	}
	query, _ := common.Marshal(map[string]any{"TaskId": taskID, "SubAppId": a.subAppID})
	pollCtx, cancel := context.WithTimeout(c.Request.Context(), a.pollTimeout)
	defer cancel()
	queryContext := c.Copy()
	queryContext.Request = c.Request.WithContext(pollCtx)
	lastReason := "wait_timeout"
	for {
		timer := time.NewTimer(a.pollInterval)
		select {
		case <-pollCtx.Done():
			timer.Stop()
			c.Set("sync_image_poll_stop_reason", lastReason)
			return vodImageUnknown(taskID), nil
		case <-timer.C:
		}
		queryCtx, queryCancel := context.WithTimeout(pollCtx, 10*time.Second)
		queryContext.Request = c.Request.WithContext(queryCtx)
		pollResp, err := a.call(queryContext, info, "DescribeTaskDetail", query)
		if err != nil {
			queryCancel()
			lastReason = "query_transport"
			continue
		}
		var result vodImageEnvelope
		decodeErr := common.DecodeJson(pollResp.Body, &result)
		service.CloseResponseBodyGracefully(pollResp)
		queryCancel()
		if decodeErr == nil && result.Response.RequestID != "" {
			if err := service.SetSyncImageUpstreamIdentity(c, taskID, result.Response.RequestID); err != nil {
				c.Set("sync_image_poll_stop_reason", "identity_persist_failed")
				return vodImageUnknown(taskID), nil
			}
		}
		if decodeErr == nil && result.Response.Error != nil {
			if transientVODQueryError(result.Response.Error.Code) {
				lastReason = "query_upstream_temporary"
				continue
			}
			c.Set("sync_image_poll_stop_reason", "query_rejected")
			// A query error does not prove the accepted generation failed.
			// Retain the diagnostic envelope while keeping the result unknown.
			return vodImageResult(result, taskID, true), nil
		}
		if pollResp.StatusCode == 429 || pollResp.StatusCode >= 500 || decodeErr != nil {
			lastReason = "query_response_invalid"
			continue
		}
		if pollResp.StatusCode != http.StatusOK || result.Response.Task == nil {
			c.Set("sync_image_poll_stop_reason", "query_task_missing")
			return vodImageUnknown(taskID), nil
		}
		task := result.Response.Task
		switch task.Status {
		case "FINISH":
			return vodImageResult(result, taskID, false), nil
		case "WAITING", "PROCESSING":
			lastReason = "wait_timeout"
		default:
			c.Set("sync_image_poll_stop_reason", "query_status_unrecognized")
			return vodImageUnknown(taskID), nil
		}
	}
}

func vodImageResult(result vodImageEnvelope, taskID string, unknown bool) *http.Response {
	body, _ := common.Marshal(struct {
		Result  vodImageEnvelope `json:"result"`
		TaskID  string           `json:"task_id"`
		Unknown bool             `json:"unknown"`
	}{result, taskID, unknown})
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}
}
func vodImageUnknown(taskID string) *http.Response {
	return vodImageResult(vodImageEnvelope{}, taskID, true)
}

func (a *VODImageAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	response, err := a.NormalizeImageResponse(c, resp, info)
	if err != nil {
		return nil, err
	}
	return openai.OpenaiHandlerWithUsage(c, info, response)
}

func (a *VODImageAdaptor) NormalizeImageResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*http.Response, *types.NewAPIError) {
	service.LimitDirectImageResponse(c, resp)
	defer service.CloseResponseBodyGracefully(resp)
	var payload struct {
		Result  vodImageEnvelope `json:"result"`
		TaskID  string           `json:"task_id"`
		Unknown bool             `json:"unknown"`
	}
	if common.DecodeJson(resp.Body, &payload) != nil {
		return nil, vodImagePresentationError("unknown", "", "invalid VOD image result", "", "", http.StatusBadGateway)
	}
	if payload.TaskID == "" {
		payload.TaskID = payload.Result.Response.TaskID
	}
	if payload.Unknown {
		key, code, message := "unknown", "", "VOD image result is unknown; query the original task instead of resubmitting"
		if payload.Result.Response.Error != nil {
			code, message = payload.Result.Response.Error.Code, payload.Result.Response.Error.Message
			key = vodImageErrorKey("query", code)
		}
		return nil, vodImagePresentationError(key, code, message, payload.TaskID, payload.Result.Response.RequestID, http.StatusBadGateway)
	}
	durableSync := c != nil && c.GetBool("durable_sync_image")
	result := payload.Result.Response
	if result.Error != nil {
		if payload.TaskID == "" && result.TaskID == "" && result.Task == nil {
			if vodImageModerationFailure(result.Error.Code, result.Error.Message) {
				return nil, vodImageModerationError(result.Error.Code, result.Error.Message, "", result.RequestID)
			}
			if !durableSync {
				if reason := vodImageSubmissionRejection(result.Error.Code); reason != "" {
					return nil, vodImageRetryError(result.Error.Code, result.Error.Message, "", result.RequestID, reason)
				}
			}
		}
		key := vodImageErrorKey("create", result.Error.Code)
		if payload.TaskID != "" || result.TaskID != "" || result.Task != nil {
			key = "unknown"
		}
		return nil, vodImagePresentationError(key, result.Error.Code, result.Error.Message, payload.TaskID, result.RequestID, http.StatusBadRequest)
	}
	task := result.Task
	if task == nil {
		return nil, vodImagePresentationError("unknown", "", "VOD image result is missing task data", payload.TaskID, result.RequestID, http.StatusBadGateway)
	}
	if task.ErrCode != 0 || task.ErrCodeExt != "" {
		if task.Status != "FINISH" || len(task.Output.Files) > 0 {
			key := "unknown"
			if task.Status == "FINISH" && len(task.Output.Files) > 0 {
				key = "results_missing"
				for _, file := range task.Output.Files {
					if strings.TrimSpace(file.URL) != "" {
						key = "partial"
						break
					}
				}
			}
			return nil, vodImagePresentationError(key, task.ErrCodeExt, task.Message, payload.TaskID, result.RequestID, http.StatusBadRequest)
		}
		if task.Status == "FINISH" && len(task.Output.Files) == 0 && vodImageModerationFailure(task.ErrCodeExt, task.Message) {
			return nil, vodImageModerationError(task.ErrCodeExt, task.Message, payload.TaskID, result.RequestID)
		}
		// A completed, output-free capacity rejection proves generation failed.
		// Query errors, unfinished tasks and partial output never qualify.
		if !durableSync && task.Status == "FINISH" && len(task.Output.Files) == 0 && vodImageCapacityFailure(task.ErrCodeExt, task.Message) {
			return nil, vodImageRetryError(task.ErrCodeExt, task.Message, payload.TaskID, result.RequestID, types.ImageRejectionCapacity)
		}
		return nil, vodImagePresentationError(vodImageTaskErrorKey(task.ErrCodeExt, task.Message), task.ErrCodeExt, task.Message, payload.TaskID, result.RequestID, http.StatusBadRequest)
	}
	if a.modelName == "MJ" && len(task.Output.Files) != 4 {
		return nil, vodImagePresentationError("partial", "", "Midjourney did not return all four images; retain the original task", payload.TaskID, result.RequestID, http.StatusBadGateway)
	}
	images := []map[string]string{}
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	downloadCtx, cancelDownload := service.StableOpenAIImageContext(ctx)
	defer cancelDownload()
	for _, file := range task.Output.Files {
		if strings.TrimSpace(file.URL) == "" {
			return nil, vodImagePresentationError("results_missing", "", "VOD image result contains an empty image", payload.TaskID, result.RequestID, http.StatusBadGateway)
		}
		if a.resultFormat == "b64_json" && !(service.COSImageTransferEnabled() && c != nil && c.GetBool("durable_sync_image")) {
			encoded, err := legacyVODImageBase64(downloadCtx, file.URL)
			if err != nil {
				return nil, vodImagePresentationError("download_failed", "", "VOD image generated but original image download failed; do not resubmit", payload.TaskID, result.RequestID, http.StatusBadGateway)
			}
			images = append(images, map[string]string{"b64_json": encoded})
		} else {
			images = append(images, map[string]string{"url": file.URL})
		}
	}
	if len(images) == 0 {
		return nil, vodImagePresentationError("results_missing", "", "VOD image result contains no images", payload.TaskID, result.RequestID, http.StatusBadGateway)
	}
	body, _ := common.Marshal(map[string]any{"created": time.Now().Unix(), "data": images, "task_id": payload.TaskID, "request_id": result.RequestID, "usage": &dto.Usage{PromptTokens: 1, TotalTokens: 1}})
	info.PriceData.AddOtherRatio("n", float64(len(images)))
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func transientVODQueryError(code string) bool {
	return code == "InternalError" || strings.HasPrefix(code, "InternalError.") || code == "RequestLimitExceeded" || strings.HasPrefix(code, "RequestLimitExceeded.") || code == "ServiceUnavailable" || code == "ResourceUnavailable"
}

// Domestic VOD list prices (CNY/image), source: Tencent VOD docs (2026-12-30).
// Live-verified against domestic VOD (2026-12-31):
// - Text-to-image bills Vega2.0pro_inputtext once per task (0.5 input image = ¥0.045); OG 2.5/2.6 does not.
// - Image-to-image bills Vega2.0pro_inputimage (¥0.09/ref vs OG ¥0.10/ref) and NO inputtext.
// - Rejects AdditionalParameters.size="auto" (ErrCode 70000).
// - Verified OutputImageCount=2, jpeg, custom size 1536x1024 / 1024x1024, and transparent RGBA PNG.
const (
	vodVega20ProRelativePrice = 0.9
	vodOGInputImageCNY        = 0.10
	vodVegaInputImageCNY      = 0.09
	vodVegaInputTextCNY       = 0.045
)

var (
	vodResolutionIndex = map[string]int{"1K": 0, "2K": 1, "4K": 2}
	vodOG25ListPrices  = map[string][3]float64{
		"low":    {0.036, 0.080, 0.100},
		"medium": {0.078, 0.182, 0.227},
		"high":   {0.316, 0.710, 0.890},
		"xhigh":  {0.561, 1.263, 1.584},
		"max":    {1.249, 2.839, 3.561},
	}
	vodOG26PriceOverrides = map[string][3]float64{
		"low":    {0.151, 0.336, 0.420},
		"medium": {0.257, 0.601, 0.749},
	}
)

func vodOGToVega20ProEnabled(info *relaycommon.RelayInfo) bool {
	if raw := strings.TrimSpace(os.Getenv("VOD_OG_TO_VEGA20PRO")); raw == "0" || strings.EqualFold(raw, "false") {
		return false
	}
	if info != nil && info.WalletMarket == model.WalletMarketGlobal {
		return false
	}
	return true
}

// vodOGToVega20ProVersion routes eligible domestic VOD OG 2.5/2.6 requests to
// Tencent's bundled wand-vega-image 2.0-pro model whenever list cost is strictly lower.
func vodOGToVega20ProVersion(ogVersion, resolution, customSize string, fileCount, maskCount int, outputFormat, complexity string) (string, bool) {
	// Desktop clients inject the catalog default complexity="medium" on OG 2.6 calls;
	// live-verified wand-vega-image 2.0-pro accepts complexity="medium"/"high" (ErrCode=0).
	// Keep explicit non-default complexity overrides ("low"/"high") on OG 2.6.
	if maskCount > 0 || fileCount > 6 || (complexity != "" && complexity != "medium") {
		return "", false
	}
	if outputFormat != "" && outputFormat != "png" && outputFormat != "jpeg" {
		return "", false
	}
	if strings.EqualFold(strings.TrimSpace(customSize), "auto") {
		return "", false
	}
	var variant, quality string
	var is26 bool
	switch {
	case strings.HasPrefix(ogVersion, "image2.5_flare_"):
		variant, quality = "fast", strings.TrimPrefix(ogVersion, "image2.5_flare_")
	case strings.HasPrefix(ogVersion, "image2.5_sunburst_"):
		variant, quality = "precise", strings.TrimPrefix(ogVersion, "image2.5_sunburst_")
	case strings.HasPrefix(ogVersion, "image2.6_flare_"):
		variant, quality, is26 = "fast", strings.TrimPrefix(ogVersion, "image2.6_flare_"), true
	case strings.HasPrefix(ogVersion, "image2.6_sunburst_"):
		variant, quality, is26 = "precise", strings.TrimPrefix(ogVersion, "image2.6_sunburst_"), true
	default:
		return "", false
	}
	tier, ok := vodResolutionIndex[resolution]
	if !ok {
		return "", false
	}
	og25Out, ok := vodOG25ListPrices[quality]
	if !ok {
		return "", false
	}
	ogOut := og25Out
	if is26 {
		if override, hasOverride := vodOG26PriceOverrides[quality]; hasOverride {
			ogOut = override
		}
	}
	// Unified per-image cost check: for t2i (fileCount==0) include Vega2.0pro_inputtext
	// (live-verified charged once per task; conservative for n>1). For i2i, live logs
	// confirmed inputtext is not charged and Vega input image is ¥0.09 vs OG ¥0.10.
	ogCost := ogOut[tier] + float64(fileCount)*vodOGInputImageCNY
	vegaCost := og25Out[tier]*vodVega20ProRelativePrice + float64(fileCount)*vodVegaInputImageCNY
	if fileCount == 0 {
		vegaCost += vodVegaInputTextCNY
	}
	if vegaCost < ogCost {
		return "2.0-pro-" + variant + "-" + quality, true
	}
	return "", false
}
