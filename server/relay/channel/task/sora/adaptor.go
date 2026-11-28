package sora

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	taskcommon "github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/tidwall/sjson"
)

// ============================
// Request / Response structures
// ============================

type ContentItem struct {
	Type     string    `json:"type"`                // "text" or "image_url"
	Text     string    `json:"text,omitempty"`      // for text type
	ImageURL *ImageURL `json:"image_url,omitempty"` // for image_url type
}

type ImageURL struct {
	URL string `json:"url"`
}

type responseTask struct {
	ID                 string `json:"id"`
	TaskID             string `json:"task_id,omitempty"` //兼容旧接口
	Object             string `json:"object"`
	Model              string `json:"model"`
	Status             string `json:"status"`
	Progress           int    `json:"progress"`
	CreatedAt          int64  `json:"created_at"`
	CompletedAt        int64  `json:"completed_at,omitempty"`
	ExpiresAt          int64  `json:"expires_at,omitempty"`
	Seconds            string `json:"seconds,omitempty"`
	Size               string `json:"size,omitempty"`
	RemixedFromVideoID string `json:"remixed_from_video_id,omitempty"`
	Error              *struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	} `json:"error,omitempty"`
}

// ============================
// Adaptor implementation
// ============================

type TaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType   int
	apiKey        string
	baseURL       string
	tokenBox      *tokenBoxRequest
	laoli         *laoliPrepared
	polledLaoli   bool
	laoliProvider bool
	// Poll context from the FetchTask body: whether the task rides the TokenBox
	// per-second route, and which upstream task id we asked about.
	polledTokenBox bool
	polledTaskID   string
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.ChannelType = info.ChannelType
	a.baseURL = info.ChannelBaseUrl
	a.apiKey = info.ApiKey
	a.laoliProvider = info.ChannelType == constant.ChannelTypeSora && info.ChannelSetting.LaoliVideo != nil
}

func validateRemixRequest(c *gin.Context) *dto.TaskError {
	var req relaycommon.TaskSubmitReq
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return service.TaskErrorWrapperLocal(fmt.Errorf("field prompt is required"), "invalid_request", http.StatusBadRequest)
	}
	// 存储原始请求到 context，与 ValidateMultipartDirect 路径保持一致
	c.Set("task_request", req)
	return nil
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) (taskErr *dto.TaskError) {
	if info.ChannelSetting.LaoliVideo != nil {
		return a.validateLaoli(c, info)
	}
	if ratio_setting.IsTokenBoxVideoRoute(info.UsingGroup, info.OriginModelName) {
		return a.validateTokenBox(c, info)
	}
	if info.Action == constant.TaskActionRemix {
		return validateRemixRequest(c)
	}
	return relaycommon.ValidateMultipartDirect(c, info)
}

// EstimateBilling 根据用户请求的 seconds 和 size 计算 OtherRatios。
func (a *TaskAdaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	if a.laoli != nil {
		return a.estimateLaoli(c, info)
	}
	if a.tokenBox != nil {
		c.Set("video_second_billing", a.tokenBox.billingDetails())
		info.PriceData.ModelPrice = 1
		info.PriceData.UsePrice = true
		info.PriceData.Quota = common.QuotaFromFloat(common.QuotaPerUnit)
		info.PriceData.GroupRatioInfo.GroupRatio = 1
		info.PriceData.GroupRatioInfo.GroupSpecialRatio = -1
		info.PriceData.GroupRatioInfo.HasSpecialRatio = false
		return map[string]float64{"billable_units": a.tokenBox.cost}
	}
	// remix 路径的 OtherRatios 已在 ResolveOriginTask 中设置
	if info.Action == constant.TaskActionRemix {
		return nil
	}

	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil
	}

	seconds, _ := strconv.Atoi(req.Seconds)
	if seconds == 0 {
		seconds = req.Duration
	}
	if seconds <= 0 {
		seconds = 4
	}

	size := req.Size
	if size == "" {
		size = "720x1280"
	}

	ratios := map[string]float64{
		"seconds": float64(seconds),
		"size":    1,
	}
	if size == "1792x1024" || size == "1024x1792" {
		ratios["size"] = 1.666667
	}
	return ratios
}

func (a *TaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info.Action == constant.TaskActionRemix {
		return fmt.Sprintf("%s/v1/videos/%s/remix", a.baseURL, info.OriginTaskID), nil
	}
	return fmt.Sprintf("%s/v1/videos", a.baseURL), nil
}

// BuildRequestHeader sets required headers.
func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	if a.laoliProvider {
		if info.PublicTaskID == "" {
			return fmt.Errorf("missing video operation identity")
		}
		req.Header.Set("Idempotency-Key", "beefapi-"+info.PublicTaskID)
		req.Header.Set("Content-Type", "application/json")
		return nil
	}
	req.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
	if a.tokenBox != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	if a.laoli != nil {
		b, err := a.laoli.requestBody(c.Request.Context(), info.UpstreamModelName)
		return bytes.NewReader(b), err
	}
	if a.tokenBox != nil {
		// The channel's model mapping names the model on the wire (TokenBox lists Seedance
		// 2.0 as doubao-seedance-2-0-LLm); pricing and validation stay on the origin model.
		err := a.tokenBox.hostReferences(c.Request.Context(), service.SnapshotReferenceVideo)
		info.ReferenceVideoObjectKeys = append([]string(nil), a.tokenBox.objectKeys...)
		if err != nil {
			return nil, err
		}
		body, err := a.tokenBox.withUpstreamModel(info.UpstreamModelName)
		if err != nil {
			return nil, err
		}
		return bytes.NewReader(body), nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, errors.Wrap(err, "get_request_body_failed")
	}
	cachedBody, err := storage.Bytes()
	if err != nil {
		return nil, errors.Wrap(err, "read_body_bytes_failed")
	}
	contentType := c.GetHeader("Content-Type")

	if strings.HasPrefix(contentType, "application/json") {
		var bodyMap map[string]interface{}
		if err := relaycommon.UnmarshalVideoRequest(c, &bodyMap); err == nil {
			normalizeSoraSeconds(bodyMap)
			bodyMap["model"] = info.UpstreamModelName
			if newBody, err := common.Marshal(bodyMap); err == nil {
				return bytes.NewReader(newBody), nil
			}
		}
		return bytes.NewReader(cachedBody), nil
	}

	if strings.Contains(contentType, "multipart/form-data") {
		formData, err := common.ParseMultipartFormReusable(c)
		if err != nil {
			return bytes.NewReader(cachedBody), nil
		}
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		if err := writer.WriteField("model", info.UpstreamModelName); err != nil {
			return nil, fmt.Errorf("sora adaptor: write model field failed: %w", err)
		}
		defer formData.RemoveAll()
		var normalized map[string]any
		if err := relaycommon.UnmarshalVideoRequest(c, &normalized); err != nil {
			return nil, err
		}
		normalizeSoraSeconds(normalized)
		for key, value := range normalized {
			if key == "model" {
				continue
			}
			values := formData.Value[key]
			// Preserve repeated original fields; rewritten fields use the same
			// normalized value that validation and pricing consumed.
			if len(values) != 1 || key == "metadata" || key == "resolution" || key == "duration" {
				if len(values) <= 1 {
					if text, ok := value.(string); ok {
						values = []string{text}
					} else {
						encoded, err := common.Marshal(value)
						if err != nil {
							return nil, err
						}
						values = []string{string(encoded)}
					}
				}
			}
			for _, text := range values {
				if err := writer.WriteField(key, text); err != nil {
					return nil, fmt.Errorf("sora adaptor: write form field %q failed: %w", key, err)
				}
			}
		}
		for fieldName, fileHeaders := range formData.File {
			for _, fh := range fileHeaders {
				f, err := fh.Open()
				if err != nil {
					return nil, fmt.Errorf("sora adaptor: open file %q failed: %w", fh.Filename, err)
				}
				ct := fh.Header.Get("Content-Type")
				if ct == "" || ct == "application/octet-stream" {
					buf512 := make([]byte, 512)
					n, readErr := io.ReadFull(f, buf512)
					if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
						if closeErr := f.Close(); closeErr != nil {
							return nil, fmt.Errorf("sora adaptor: sniff file %q failed: %w; close failed: %v", fh.Filename, readErr, closeErr)
						}
						return nil, fmt.Errorf("sora adaptor: sniff file %q failed: %w", fh.Filename, readErr)
					}
					ct = http.DetectContentType(buf512[:n])
					// Re-open after sniffing so the full content is copied below
					if err := f.Close(); err != nil {
						return nil, fmt.Errorf("sora adaptor: close sniffed file %q failed: %w", fh.Filename, err)
					}
					f, err = fh.Open()
					if err != nil {
						return nil, fmt.Errorf("sora adaptor: reopen file %q failed: %w", fh.Filename, err)
					}
				}
				h := make(textproto.MIMEHeader)
				h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fieldName, fh.Filename))
				h.Set("Content-Type", ct)
				part, err := writer.CreatePart(h)
				if err != nil {
					if closeErr := f.Close(); closeErr != nil {
						return nil, fmt.Errorf("sora adaptor: create file part for %q failed: %w; close failed: %v", fh.Filename, err, closeErr)
					}
					return nil, fmt.Errorf("sora adaptor: create file part for %q failed: %w", fh.Filename, err)
				}
				if _, err := io.Copy(part, f); err != nil {
					if closeErr := f.Close(); closeErr != nil {
						return nil, fmt.Errorf("sora adaptor: copy file %q failed: %w; close failed: %v", fh.Filename, err, closeErr)
					}
					return nil, fmt.Errorf("sora adaptor: copy file %q failed: %w", fh.Filename, err)
				}
				if err := f.Close(); err != nil {
					return nil, fmt.Errorf("sora adaptor: close file %q failed: %w", fh.Filename, err)
				}
			}
		}
		if err := writer.Close(); err != nil {
			return nil, fmt.Errorf("sora adaptor: close multipart writer failed: %w", err)
		}
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		return &buf, nil
	}

	return common.ReaderOnly(storage), nil
}

// DoRequest delegates to common helper.
func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

// DoResponse handles upstream response, returns taskID etc.
func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (taskID string, taskData []byte, taskErr *dto.TaskError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		taskErr = service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
		return
	}
	_ = resp.Body.Close()

	// Parse Sora response
	var dResp responseTask
	if err := decodeVideoResponse(responseBody, &dResp, a.laoliProvider); err != nil {
		taskErr = service.TaskErrorWrapper(errors.Wrapf(err, "body: %s", responseBody), "unmarshal_response_body_failed", http.StatusInternalServerError)
		return
	}

	upstreamID := dResp.ID
	if upstreamID == "" {
		upstreamID = dResp.TaskID
	}
	if upstreamID == "" {
		taskErr = service.TaskErrorWrapper(fmt.Errorf("task_id is empty"), "invalid_response", http.StatusInternalServerError)
		return
	}

	// 使用公开 task_xxxx ID 返回给客户端
	if a.laoliProvider {
		if dResp.ID != "" && dResp.TaskID != "" && dResp.ID != dResp.TaskID {
			return "", nil, service.TaskErrorWrapper(fmt.Errorf("upstream video identity mismatch"), "invalid_response", 502)
		}
		dResp.Model = info.OriginModelName
		// Only the public receipt is exposed. Original provider data stays private.
		public := &model.Task{TaskID: info.PublicTaskID, Status: model.TaskStatusQueued, Properties: model.Properties{OriginModelName: info.OriginModelName}}
		c.JSON(http.StatusOK, public.ToPublicOpenAIVideo())
		return upstreamID, responseBody, nil
	}
	dResp.ID = info.PublicTaskID
	dResp.TaskID = info.PublicTaskID
	c.JSON(http.StatusOK, dResp)
	return upstreamID, responseBody, nil
}

// FetchTask fetch task status
func (a *TaskAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseUrl, key, body, proxy)
}

func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid task_id")
	}
	a.polledLaoli, _ = body["laoli_video"].(bool)
	a.polledTokenBox, _ = body["tokenbox_video"].(bool)
	a.polledTaskID = taskID

	uri := fmt.Sprintf("%s/v1/videos/%s", baseUrl, taskID)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+key)

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	return client.Do(req)
}

func (a *TaskAdaptor) GetModelList() []string {
	return ModelList
}

func (a *TaskAdaptor) GetChannelName() string {
	return ChannelName
}

func (a *TaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	resTask := responseTask{}
	if err := decodeVideoResponse(respBody, &resTask, a.polledLaoli); err != nil {
		return nil, errors.Wrap(err, "unmarshal task result failed")
	}

	if a.polledLaoli && (a.polledTaskID == "" || resTask.ID != a.polledTaskID || resTask.TaskID != "" && resTask.TaskID != a.polledTaskID) {
		return nil, fmt.Errorf("upstream video identity mismatch")
	}
	taskResult := relaycommon.TaskInfo{
		Code: 0,
	}

	switch resTask.Status {
	case "unknown":
		// TokenBox briefly reports accepted Seedance tasks as "unknown" before the
		// upstream status is available. Only on the TokenBox route, and only for the
		// task we asked about, does that mean "still live"; elsewhere it stays
		// unrecognised so the poller can fail and refund it.
		if a.polledTokenBox && a.polledTaskID != "" && (resTask.ID == a.polledTaskID || resTask.TaskID == a.polledTaskID) && resTask.Error == nil {
			taskResult.Status = model.TaskStatusQueued
		}
	case "queued", "pending":
		taskResult.Status = model.TaskStatusQueued
	case "processing", "in_progress":
		taskResult.Status = model.TaskStatusInProgress
	case "completed":
		taskResult.Status = model.TaskStatusSuccess
		// Url intentionally left empty — the caller constructs the proxy URL using the public task ID
	case "failed", "cancelled":
		taskResult.Status = model.TaskStatusFailure
		if resTask.Error != nil {
			taskResult.Reason = resTask.Error.Message
		} else {
			taskResult.Reason = "task failed"
		}
	default:
	}
	if resTask.Progress > 0 && resTask.Progress < 100 {
		taskResult.Progress = fmt.Sprintf("%d%%", resTask.Progress)
	}

	return &taskResult, nil
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	if task.Properties.VideoProvider == "laoli" {
		return common.Marshal(task.ToPublicOpenAIVideo())
	}
	data := task.Data
	var err error
	if data, err = sjson.SetBytes(data, "id", task.TaskID); err != nil {
		return nil, errors.Wrap(err, "set id failed")
	}
	return data, nil
}

// OpenAI Videos names the duration field seconds, unlike Ark and xAI.
func normalizeSoraSeconds(body map[string]any) {
	if _, exists := body["seconds"]; !exists {
		if value, ok := body["duration"]; ok {
			body["seconds"] = fmt.Sprint(value)
		}
	}
	delete(body, "duration")
}
