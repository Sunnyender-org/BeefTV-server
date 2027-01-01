package mps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentmps"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
)

var (
	mpsBucketTokenPattern = regexp.MustCompile(`\b[a-z0-9][a-z0-9-]{2,49}-[0-9]{8,20}\b`)
	mpsSecretPattern      = regexp.MustCompile(`\bAKID[0-9A-Za-z]{12,64}\b`)
	mpsDottedCodePattern  = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)+$`)
	mpsSubtitleReader     = tencentmps.ReadCOSStagingSubtitle
)

type mpsPollSnapshot struct {
	ID              string  `json:"id"`
	RequestID       string  `json:"request_id,omitempty"`
	Status          string  `json:"status"`
	Progress        int64   `json:"progress,omitempty"`
	OutputPath      string  `json:"output_path,omitempty"`
	DurationSeconds float64 `json:"duration_seconds,omitempty"`
	ErrorCode       string  `json:"error_code,omitempty"`
	Message         string  `json:"message,omitempty"`
	service.MPSSubtitleSnapshot
}

type mpsDescribeTaskDetailEnvelope struct {
	Response struct {
		TaskType     string           `json:"TaskType"`
		Status       string           `json:"Status"`
		WorkflowTask *mpsWorkflowTask `json:"WorkflowTask,omitempty"`
		Error        *mpsAPIError     `json:"Error,omitempty"`
	} `json:"Response"`
}

type mpsWorkflowTask struct {
	TaskId                string                    `json:"TaskId"`
	Status                string                    `json:"Status"`
	ErrCode               int64                     `json:"ErrCode"`
	Message               string                    `json:"Message"`
	MetaData              *mpsMediaMetaData         `json:"MetaData,omitempty"`
	MediaProcessResultSet []*mpsMediaProcessResult  `json:"MediaProcessResultSet,omitempty"`
	SmartEraseTaskResult  *mpsSmartEraseTaskOutcome `json:"SmartEraseTaskResult,omitempty"`
}

type mpsMediaMetaData struct {
	Duration      *float64 `json:"Duration,omitempty"`
	VideoDuration *float64 `json:"VideoDuration,omitempty"`
}

type mpsMediaProcessResult struct {
	Type          string                   `json:"Type"`
	TranscodeTask *mpsTranscodeTaskOutcome `json:"TranscodeTask,omitempty"`
}

type mpsTranscodeTaskOutcome struct {
	Status     string             `json:"Status"`
	ErrCodeExt string             `json:"ErrCodeExt"`
	ErrCode    int64              `json:"ErrCode"`
	Message    string             `json:"Message"`
	Progress   *int64             `json:"Progress,omitempty"`
	Output     *mpsTranscodeMedia `json:"Output,omitempty"`
}

type mpsTranscodeMedia struct {
	Path     string   `json:"Path"`
	Duration *float64 `json:"Duration,omitempty"`
}

type mpsSmartEraseTaskOutcome struct {
	Status     string                 `json:"Status"`
	ErrCodeExt string                 `json:"ErrCodeExt"`
	Message    string                 `json:"Message"`
	Progress   *uint64                `json:"Progress,omitempty"`
	Input      *mpsSmartEraseTaskBody `json:"Input,omitempty"`
	Output     *mpsSmartEraseMedia    `json:"Output,omitempty"`
}

type mpsSmartEraseMedia struct {
	Path                  string `json:"Path"`
	ErasedVideoPath       string `json:"ErasedVideoPath"`
	OriginSubtitlePath    string `json:"OriginSubtitlePath,omitempty"`
	TranslateSubtitlePath string `json:"TranslateSubtitlePath,omitempty"`
}

func (a *TaskAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), base, key, body, proxy)
}

func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
	upstreamID, _ := body["task_id"].(string)
	publicTaskID, _ := body["public_task_id"].(string)
	if !validMPSTaskID(upstreamID) {
		return nil, errors.New("invalid MPS task ID")
	}
	cosRegion, cosBucket, secretID, secretKey, err := tencentmps.ParseStorage(key)
	if err != nil {
		return nil, err
	}
	endpoint := tencentmps.ResolveEndpoint(base)
	reqBody, err := common.Marshal(map[string]string{"TaskId": upstreamID})
	if err != nil {
		return nil, err
	}
	raw, code, err := mpsJSONAction(ctx, endpoint, key, cosRegion, "DescribeTaskDetail", reqBody, proxy)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("MPS DescribeTaskDetail HTTP %d", code)
	}
	snap, err := decodeDescribeTaskDetail(raw, upstreamID, publicTaskID)
	if err != nil {
		return nil, err
	}
	if snap.Status == "SUCCESS" && (snap.OriginSubtitlePath != "" || snap.TranslateSubtitlePath != "") {
		hydrateMPSSubtitlesFromCOS(ctx, cosRegion, cosBucket, secretID, secretKey, proxy, snap)
	}
	if publicTaskID != "" && (snap.Status == "FAIL" || snap.Status == "SUCCESS") {
		service.CleanupMPSStagedInput(ctx, key, proxy, publicTaskID)
	}
	encoded, err := common.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(encoded)),
	}, nil
}

func readSubtitleWithRetry(ctx context.Context, client *http.Client, region, bucket, objectPath, secretID, secretKey string) (string, string, bool) {
	for attempt := 0; attempt < 2; attempt++ {
		if ctx.Err() != nil {
			return "", "", false
		}
		txt, fmtExt, err := mpsSubtitleReader(ctx, client, region, bucket, objectPath, secretID, secretKey, time.Now())
		if err == nil {
			return txt, fmtExt, true
		}
		if attempt == 0 {
			timer := time.NewTimer(150 * time.Millisecond)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return "", "", false
			}
		}
	}
	return "", "", false
}

func hydrateMPSSubtitlesFromCOS(ctx context.Context, region, bucket, secretID, secretKey, proxy string, snap *mpsPollSnapshot) {
	if snap == nil {
		return
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return
	}
	subCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if snap.OriginSubtitlePath != "" {
		if txt, fmtExt, ok := readSubtitleWithRetry(subCtx, client, region, bucket, snap.OriginSubtitlePath, secretID, secretKey); ok {
			snap.OriginSubtitleText = txt
			if snap.SubtitleFormat == "" {
				snap.SubtitleFormat = fmtExt
			}
		}
	}
	if snap.TranslateSubtitlePath != "" {
		if txt, fmtExt, ok := readSubtitleWithRetry(subCtx, client, region, bucket, snap.TranslateSubtitlePath, secretID, secretKey); ok {
			snap.TranslateSubtitleText = txt
			if snap.SubtitleFormat == "" {
				snap.SubtitleFormat = fmtExt
			}
		}
	}
}

func decodeDescribeTaskDetail(raw []byte, expectedTaskID, publicTaskID string) (*mpsPollSnapshot, error) {
	var env mpsDescribeTaskDetailEnvelope
	if err := common.Unmarshal(raw, &env); err != nil {
		return nil, errors.New("invalid MPS DescribeTaskDetail payload")
	}
	if env.Response.Error != nil {
		// Transient query errors must return error so the poller retains the pending task.
		return nil, fmt.Errorf("MPS DescribeTaskDetail error %s", env.Response.Error.Code)
	}
	snap := &mpsPollSnapshot{ID: expectedTaskID}
	wf := env.Response.WorkflowTask
	if wf != nil && wf.TaskId != "" && wf.TaskId != expectedTaskID {
		return nil, errors.New("MPS task identity mismatch")
	}

	topStatus := strings.ToUpper(strings.TrimSpace(env.Response.Status))
	switch topStatus {
	case "WAITING":
		snap.Status = "WAITING"
		return snap, nil
	case "PROCESSING":
		snap.Status = "PROCESSING"
		if wf != nil {
			if wf.SmartEraseTaskResult != nil && wf.SmartEraseTaskResult.Progress != nil {
				snap.Progress = clampMPSProgress(*wf.SmartEraseTaskResult.Progress)
			} else if len(wf.MediaProcessResultSet) > 0 && wf.MediaProcessResultSet[0].TranscodeTask != nil && wf.MediaProcessResultSet[0].TranscodeTask.Progress != nil {
				snap.Progress = *wf.MediaProcessResultSet[0].TranscodeTask.Progress
			}
		}
		return snap, nil
	case "FINISH":
	default:
		return nil, fmt.Errorf("unknown MPS task status %q", topStatus)
	}

	if wf == nil {
		return nil, errors.New("MPS FINISH response is missing WorkflowTask")
	}
	if wf.ErrCode != 0 {
		snap.Status = "FAIL"
		snap.ErrorCode = fmt.Sprintf("WorkflowErr_%d", wf.ErrCode)
		snap.Message = translateMPSErrorMessage(snap.ErrorCode, wf.Message)
		return snap, nil
	}

	metaDuration := extractMetaDuration(wf.MetaData)

	if se := wf.SmartEraseTaskResult; se != nil {
		switch strings.ToUpper(strings.TrimSpace(se.Status)) {
		case "PROCESSING":
			snap.Status = "PROCESSING"
			if se.Progress != nil {
				snap.Progress = clampMPSProgress(*se.Progress)
			}
			return snap, nil
		case "FAIL":
			snap.Status = "FAIL"
			snap.ErrorCode = strings.TrimSpace(se.ErrCodeExt)
			snap.Message = translateMPSErrorMessage(snap.ErrorCode, se.Message)
			return snap, nil
		case "SUCCESS":
			if se.Output == nil {
				return nil, relaycommon.NewTerminalSuccessMissingOutputError("MPS SmartErase completion is missing Output")
			}
			rawPath := strings.TrimSpace(se.Output.Path)
			if rawPath == "" {
				rawPath = strings.TrimSpace(se.Output.ErasedVideoPath)
			}
			cleanPath, err := validateReturnedOutputPath(rawPath, publicTaskID)
			if err != nil {
				return nil, relaycommon.NewTerminalSuccessMissingOutputError(err.Error())
			}
			snap.Status = "SUCCESS"
			snap.Progress = 100
			snap.OutputPath = cleanPath
			snap.DurationSeconds = metaDuration
			populateSnapshotSubtitleMeta(snap, se)
			return snap, nil
		default:
			return nil, fmt.Errorf("unknown MPS SmartErase status %q", se.Status)
		}
	}

	for _, item := range wf.MediaProcessResultSet {
		if item == nil || item.TranscodeTask == nil {
			continue
		}
		tr := item.TranscodeTask
		switch strings.ToUpper(strings.TrimSpace(tr.Status)) {
		case "PROCESSING":
			snap.Status = "PROCESSING"
			if tr.Progress != nil {
				snap.Progress = *tr.Progress
			}
			return snap, nil
		case "FAIL":
			snap.Status = "FAIL"
			snap.ErrorCode = strings.TrimSpace(tr.ErrCodeExt)
			if snap.ErrorCode == "" && tr.ErrCode != 0 {
				snap.ErrorCode = fmt.Sprintf("TranscodeErr_%d", tr.ErrCode)
			}
			snap.Message = translateMPSErrorMessage(snap.ErrorCode, tr.Message)
			return snap, nil
		case "SUCCESS":
			if tr.Output == nil {
				return nil, relaycommon.NewTerminalSuccessMissingOutputError("MPS Transcode completion is missing Output")
			}
			cleanPath, err := validateReturnedOutputPath(tr.Output.Path, publicTaskID)
			if err != nil {
				return nil, relaycommon.NewTerminalSuccessMissingOutputError(err.Error())
			}
			dur := metaDuration
			if tr.Output.Duration != nil && *tr.Output.Duration > 0 {
				dur = *tr.Output.Duration
			}
			snap.Status = "SUCCESS"
			snap.Progress = 100
			snap.OutputPath = cleanPath
			snap.DurationSeconds = dur
			return snap, nil
		default:
			return nil, fmt.Errorf("unknown MPS Transcode status %q", tr.Status)
		}
	}

	return nil, errors.New("MPS WorkflowTask has no recognized subtask result")
}

func populateSnapshotSubtitleMeta(snap *mpsPollSnapshot, se *mpsSmartEraseTaskOutcome) {
	if snap == nil || se == nil || se.Output == nil {
		return
	}
	if cleanOrigin, fmtExt, ok := tencentmps.ValidStagingSubtitlePath(se.Output.OriginSubtitlePath); ok {
		snap.OriginSubtitlePath = cleanOrigin
		snap.SubtitleFormat = fmtExt
	}
	if cleanTrans, fmtExt, ok := tencentmps.ValidStagingSubtitlePath(se.Output.TranslateSubtitlePath); ok {
		snap.TranslateSubtitlePath = cleanTrans
		if snap.SubtitleFormat == "" {
			snap.SubtitleFormat = fmtExt
		}
	}
	if se.Input != nil {
		if se.Input.OverrideParameter != nil && se.Input.OverrideParameter.EraseSubtitleConfig != nil {
			cfg := se.Input.OverrideParameter.EraseSubtitleConfig
			if snap.SubtitleFormat == "" && cfg.SubtitleFormat != "" {
				snap.SubtitleFormat = strings.ToLower(strings.TrimSpace(cfg.SubtitleFormat))
			}
			if cfg.TransDstLang != "" {
				snap.TranslateDstLang = strings.ToLower(strings.TrimSpace(cfg.TransDstLang))
			}
		} else if se.Input.RawParameter != nil && se.Input.RawParameter.EraseSubtitleConfig != nil {
			cfg := se.Input.RawParameter.EraseSubtitleConfig
			if snap.SubtitleFormat == "" && cfg.SubtitleFormat != "" {
				snap.SubtitleFormat = strings.ToLower(strings.TrimSpace(cfg.SubtitleFormat))
			}
			if cfg.TransDstLang != "" {
				snap.TranslateDstLang = strings.ToLower(strings.TrimSpace(cfg.TransDstLang))
			}
		}
	}
}

func extractMetaDuration(meta *mpsMediaMetaData) float64 {
	if meta == nil {
		return 0
	}
	if meta.Duration != nil && *meta.Duration > 0 {
		return *meta.Duration
	}
	if meta.VideoDuration != nil && *meta.VideoDuration > 0 {
		return *meta.VideoDuration
	}
	return 0
}

func validateReturnedOutputPath(rawPath, publicTaskID string) (string, error) {
	if strings.TrimSpace(publicTaskID) != "" {
		clean, ok := tencentmps.ValidStagingOutputPath(rawPath, publicTaskID)
		if !ok {
			return "", errors.New("MPS output path does not match expected task staging key")
		}
		return clean, nil
	}
	clean := strings.TrimPrefix(strings.TrimSpace(rawPath), "/")
	if !strings.HasPrefix(clean, tencentmps.StagingPrefix) || strings.Contains(clean, "..") {
		return "", errors.New("MPS output path is outside staging prefix")
	}
	return clean, nil
}

func (a *TaskAdaptor) ParseTaskResult(data []byte) (*relaycommon.TaskInfo, error) {
	var snap mpsPollSnapshot
	if err := common.Unmarshal(data, &snap); err != nil || !validMPSTaskID(snap.ID) {
		// Also accept raw DescribeTaskDetail JSON if passed directly in tests.
		decoded, rawErr := decodeDescribeTaskDetail(data, "mps-direct-test", "")
		if rawErr != nil {
			if errors.Is(rawErr, relaycommon.ErrTerminalSuccessMissingOutput) {
				return nil, rawErr
			}
			return nil, errors.New("invalid MPS status snapshot")
		}
		snap = *decoded
	}
	info := &relaycommon.TaskInfo{TaskID: snap.ID}
	switch snap.Status {
	case "WAITING":
		info.Status = model.TaskStatusSubmitted
		info.Progress = taskcommon.ProgressSubmitted
	case "PROCESSING":
		info.Status = model.TaskStatusInProgress
		info.Progress = taskcommon.ProgressInProgress
		if snap.Progress > 0 && snap.Progress < 100 {
			info.Progress = fmt.Sprintf("%d%%", snap.Progress)
		}
	case "SUCCESS":
		if !strings.HasPrefix(snap.OutputPath, tencentmps.StagingPrefix) {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("MPS completion is missing verified staging output path")
		}
		info.Status = model.TaskStatusSuccess
		info.Progress = taskcommon.ProgressComplete
		info.BillableSeconds = snap.DurationSeconds
	case "FAIL":
		info.Status = model.TaskStatusFailure
		info.Progress = taskcommon.ProgressComplete
		info.ErrorCode = snap.ErrorCode
		info.Reason = translateMPSErrorMessage(snap.ErrorCode, snap.Message)
	default:
		return nil, fmt.Errorf("unknown MPS snapshot status %q", snap.Status)
	}
	return info, nil
}

func sanitizeMPSReason(raw string) string {
	cleaned := relaycommon.SanitizePollFailureReason(strings.TrimSpace(raw))
	cleaned = mpsBucketTokenPattern.ReplaceAllString(cleaned, "[bucket]")
	cleaned = mpsSecretPattern.ReplaceAllString(cleaned, "[credential]")
	return strings.TrimSpace(cleaned)
}

func translateMPSErrorMessage(errCode, rawMsg string) string {
	code := strings.TrimSpace(errCode)
	cleaned := sanitizeMPSReason(rawMsg)
	combinedLower := strings.ToLower(code + " " + cleaned)

	switch {
	case strings.Contains(combinedLower, "invalidparametervalue.customareas"):
		return "指定擦除区域坐标或时间段超出视频有效范围，请调整擦除框位置或起止时间后重试"
	case strings.Contains(combinedLower, "invalidparametervalue.autoareas"):
		return "自动擦除区域坐标超出视频有效范围，请调整区域范围后重试"
	case strings.Contains(combinedLower, "invalidparametervalue.subtitlelang"):
		return "字幕识别语言参数不受支持，请选择中英文（zh_en）或多语种（multi）"
	case strings.Contains(combinedLower, "invalidparametervalue.transdstlang"):
		return "字幕翻译目标语言不受支持，请更换目标语言后重试"
	case strings.Contains(combinedLower, "invalidparametervalue.subtitleformat"):
		return "字幕输出格式不受支持，请选择 srt 或 vtt"
	case strings.Contains(combinedLower, "invalidparametervalue.subtitleembedid"):
		return "字幕压制模板 ID 无效或不存在，请检查压制模板配置后重试"
	case strings.Contains(combinedLower, "smarterasetask.invalidparameter"),
		strings.Contains(combinedLower, "invalidparametervalue.smarterasetask"),
		strings.Contains(combinedLower, "invalidparametervalue.erasetype"),
		strings.Contains(combinedLower, "invalidparametervalue.subtitleerasemethod"),
		strings.Contains(combinedLower, "invalidparametervalue.subtitlemodel"),
		strings.Contains(combinedLower, "invalidparametervalue.watermarkerasemethod"),
		strings.Contains(combinedLower, "invalidparametervalue.watermarkmodel"),
		strings.Contains(combinedLower, "invalidparametervalue.privacymodel"),
		strings.Contains(combinedLower, "invalidparametervalue.privacytargets"):
		return "智能擦除参数无效，请检查擦除模式、区域坐标或字幕配置后重试"
	case strings.Contains(combinedLower, "invalidparametervalue.resolution"),
		strings.Contains(combinedLower, "failedoperation.videoresolution"):
		return "源视频分辨率超出支持范围，请使用短边不超过 2160px、长边不超过 4096px 的视频后重试"
	case strings.Contains(combinedLower, "invalidparametervalue.duration"),
		strings.Contains(combinedLower, "failedoperation.videoduration"):
		return "源视频时长超出当前模型处理上限，请分段裁剪后重试"
	case strings.Contains(combinedLower, "invalidparametervalue.srcfile"),
		strings.Contains(combinedLower, "mediadecodefailed"),
		strings.Contains(combinedLower, "decodefailed"),
		strings.Contains(combinedLower, "novideostream"),
		strings.Contains(combinedLower, "corrupt"),
		strings.Contains(combinedLower, "unsupported codec"),
		strings.Contains(combinedLower, "unsupported format"):
		return "源视频文件无法解码或编码格式不受支持，请确认视频为未损坏的 MP4/MOV（含有效视频轨）后重试"
	case strings.Contains(combinedLower, "contentsecurity"),
		strings.Contains(combinedLower, "sensitive"),
		strings.Contains(combinedLower, "illegal"):
		return "视频内容未通过安全审核，请调整素材后重试"
	case strings.Contains(combinedLower, "requestlimitexceeded"),
		strings.Contains(combinedLower, "limitexceeded"),
		strings.Contains(combinedLower, "serverbusy"):
		return "当前媒体处理并发繁忙，请稍后重试"
	case strings.Contains(combinedLower, "authfailure"),
		strings.Contains(combinedLower, "unauthorizedoperation"),
		strings.Contains(combinedLower, "operationdenied"),
		strings.Contains(combinedLower, "resourceinsufficient"),
		strings.Contains(combinedLower, "resourceunavailable"),
		strings.Contains(combinedLower, "cosbucket"),
		strings.Contains(combinedLower, "errorgetcos"),
		strings.Contains(combinedLower, "internalerror"):
		return "媒体处理服务暂时不可用，请稍后重试"
	}

	if cleaned == "" || cleaned == code || mpsDottedCodePattern.MatchString(cleaned) {
		if strings.Contains(combinedLower, "invalidparameter") || strings.Contains(combinedLower, "missingparameter") {
			return "视频处理参数不符合要求，请检查视频格式、时长、分辨率或擦除区域后重试"
		}
		return "视频处理失败，请检查源视频格式、分辨率或内容后重试"
	}
	return cleaned
}

// CancelTask sends ManageTask(OperationType="Abort") to Tencent MPS.
// Note that MPS only aborts WAITING tasks; cancellation is a request, never a refund proof.
func CancelTask(ctx context.Context, base, key, upstreamTaskID, proxy string) error {
	if !validMPSTaskID(upstreamTaskID) {
		return errors.New("invalid MPS task ID")
	}
	cosRegion, _, _, _, err := tencentmps.ParseStorage(key)
	if err != nil {
		return err
	}
	endpoint := tencentmps.ResolveEndpoint(base)
	payload, err := common.Marshal(map[string]string{
		"OperationType": "Abort",
		"TaskId":        upstreamTaskID,
	})
	if err != nil {
		return err
	}
	raw, code, err := mpsJSONAction(ctx, endpoint, key, cosRegion, "ManageTask", payload, proxy)
	if err != nil || code != http.StatusOK {
		return errors.New("MPS cancellation could not be confirmed")
	}
	var env struct {
		Response struct {
			Error *mpsAPIError `json:"Error,omitempty"`
		} `json:"Response"`
	}
	if common.Unmarshal(raw, &env) != nil || env.Response.Error != nil {
		return errors.New("MPS cancellation was rejected by upstream")
	}
	return nil
}

// CancelTaskWithConfirm sends ManageTask(OperationType="Abort") to Tencent MPS
// and confirms the post-abort status via DescribeTaskDetail so confirmed
// terminal failures can be refunded while already-processing/completed tasks
// map cleanly to 409 conflicts.
func CancelTaskWithConfirm(ctx context.Context, base, key, upstreamTaskID, proxy string) (confirmedCancelled bool, alreadyCompleted bool, notCancellable bool, err error) {
	if !validMPSTaskID(upstreamTaskID) {
		return false, false, false, errors.New("invalid MPS task ID")
	}
	cosRegion, _, _, _, err := tencentmps.ParseStorage(key)
	if err != nil {
		return false, false, false, err
	}
	endpoint := tencentmps.ResolveEndpoint(base)
	abortPayload, err := common.Marshal(map[string]string{
		"OperationType": "Abort",
		"TaskId":        upstreamTaskID,
	})
	if err != nil {
		return false, false, false, err
	}
	raw, code, abortErr := mpsJSONAction(ctx, endpoint, key, cosRegion, "ManageTask", abortPayload, proxy)
	abortRejected := false
	if abortErr != nil || code != http.StatusOK {
		return false, false, false, errors.New("MPS cancellation could not be confirmed")
	}
	var env struct {
		Response struct {
			Error *mpsAPIError `json:"Error,omitempty"`
		} `json:"Response"`
	}
	if common.Unmarshal(raw, &env) != nil {
		return false, false, false, errors.New("MPS cancellation response is invalid")
	}
	if env.Response.Error != nil {
		abortRejected = true
	}

	descPayload, err := common.Marshal(map[string]string{"TaskId": upstreamTaskID})
	if err != nil {
		if abortRejected {
			return false, false, false, errors.New("MPS cancellation was rejected by upstream")
		}
		return false, false, false, nil
	}
	descRaw, descCode, descErr := mpsJSONAction(ctx, endpoint, key, cosRegion, "DescribeTaskDetail", descPayload, proxy)
	if descErr != nil || descCode != http.StatusOK {
		if abortRejected {
			return false, false, false, errors.New("MPS cancellation was rejected by upstream")
		}
		return false, false, false, nil
	}
	snap, snapErr := decodeDescribeTaskDetail(descRaw, upstreamTaskID, "")
	if snapErr != nil || snap == nil {
		if abortRejected {
			return false, false, false, errors.New("MPS cancellation was rejected by upstream")
		}
		return false, false, false, nil
	}
	switch snap.Status {
	case "SUCCESS":
		return false, true, false, nil
	case "FAIL":
		return true, false, false, nil
	case "PROCESSING":
		if abortRejected {
			return false, false, true, nil
		}
		return false, false, false, nil
	case "WAITING":
		if abortRejected {
			return false, false, false, errors.New("MPS cancellation was rejected by upstream")
		}
		return false, false, false, nil
	default:
		if abortRejected {
			return false, false, false, errors.New("MPS cancellation was rejected by upstream")
		}
		return false, false, false, nil
	}
}

func mpsJSONAction(ctx context.Context, endpoint, key, cosRegion, action string, payload []byte, proxy string) ([]byte, int, error) {
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	if err := tencentmps.SignRequest(req, key, action, cosRegion, payload, time.Now().Unix()); err != nil {
		return nil, 0, err
	}
	copyClient := *client
	copyClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := copyClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if closeErr := resp.Body.Close(); readErr == nil {
		readErr = closeErr
	}
	if readErr != nil || len(data) > 1<<20 {
		return nil, resp.StatusCode, errors.New("invalid MPS upstream response")
	}
	return data, resp.StatusCode, nil
}

func clampMPSProgress(v uint64) int64 {
	if v > 100 {
		return 100
	}
	return int64(v)
}
