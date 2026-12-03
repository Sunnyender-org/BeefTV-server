package tencent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func imageCredentialFingerprint(key string) string {
	parts := strings.Split(key, "|")
	if len(parts) != 4 || parts[0] != "vod" {
		return ""
	}
	sum := sha256.Sum256([]byte("vod|" + parts[1] + "|" + parts[2]))
	return hex.EncodeToString(sum[:])
}

func (a *VODImageAdaptor) ImageRecoveryConfig(info *relaycommon.RelayInfo) (model.ImageRecovery, error) {
	if a.subAppID <= 0 || a.outputCount <= 0 || a.secretID == "" {
		return model.ImageRecovery{}, errors.New("VOD recovery requires a validated image request")
	}
	base := info.ChannelBaseUrl
	endpoint, err := url.Parse(base)
	if err != nil || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || (endpoint.Path != "" && endpoint.Path != "/") {
		return model.ImageRecovery{}, errors.New("VOD recovery requires an origin URL")
	}
	if base == "https://gateway.vod-qcloud.com" {
		base = vodImageBaseURL
	}
	return model.ImageRecovery{BaseURL: base, CredentialFingerprint: imageCredentialFingerprint(info.ApiKey), SubAppID: a.subAppID, ModelName: a.modelName, OutputCount: a.outputCount, OutputFormat: a.outputFormat, ResultFormat: a.resultFormat}, nil
}

// QueryVODImageTask cannot create: only DescribeTaskDetail is reachable here.
// Recover the original account from channel configuration without storing keys.
func QueryVODImageTask(ctx context.Context, task *model.Task, ch *model.Channel) ([]byte, *types.NewAPIError, error) {
	config := task.PrivateData.ImageRecovery
	if config == nil || task.PrivateData.UpstreamTaskID == "" {
		return nil, nil, errors.New("VOD original identity missing")
	}
	key := ""
	for _, candidate := range ch.GetKeys() {
		if imageCredentialFingerprint(candidate) == config.CredentialFingerprint {
			key = candidate
			break
		}
	}
	if key == "" {
		return nil, nil, errors.New("VOD original account unavailable")
	}
	parts := strings.Split(key, "|")
	if len(parts) != 4 || parts[0] != "vod" {
		return nil, nil, errors.New("VOD original account invalid")
	}
	info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, ChannelMeta: &relaycommon.ChannelMeta{ApiKey: key, ChannelBaseUrl: config.BaseURL, ChannelSetting: ch.GetSetting()}}
	a := &VODImageAdaptor{}
	a.Init(info)
	a.subAppID = config.SubAppID
	a.secretID = parts[2]
	a.secretKey = parts[3]
	a.modelName = config.ModelName
	a.outputCount = config.OutputCount
	a.outputFormat = config.OutputFormat
	a.resultFormat = config.ResultFormat
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("durable_sync_image", true)
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil).WithContext(ctx)
	if config.MediaProtocol != "" {
		c.Request.Header.Set(service.MediaProtocolHeader, config.MediaProtocol)
	}
	query, _ := common.Marshal(map[string]any{"TaskId": task.PrivateData.UpstreamTaskID, "SubAppId": config.SubAppID})
	response, err := a.call(c, info, "DescribeTaskDetail", query)
	if err != nil {
		return nil, nil, errors.New("VOD query transport failed")
	}
	defer service.CloseResponseBodyGracefully(response)
	var result vodImageEnvelope
	if common.DecodeJson(io.LimitReader(response.Body, 1<<20), &result) != nil {
		return nil, nil, errors.New("VOD query response invalid")
	}
	if result.Response.RequestID != "" {
		service.ObserveOnlineImageIdentity(c, task.TaskID, task.UserId)
		if err := service.SetSyncImageUpstreamIdentity(c, task.PrivateData.UpstreamTaskID, result.Response.RequestID); err != nil {
			return nil, nil, errors.New("VOD query identity persistence failed")
		}
	}
	if response.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("VOD query HTTP %d", response.StatusCode)
	}
	if result.Response.Error != nil {
		return nil, nil, fmt.Errorf("VOD query rejected [%s]", safeVODQueryCode(result.Response.Error.Code))
	}
	if result.Response.Task == nil {
		return nil, nil, errors.New("VOD query task missing")
	}
	if result.Response.Task.Status == "WAITING" || result.Response.Task.Status == "PROCESSING" {
		return nil, nil, nil
	}
	if result.Response.Task.Status != "FINISH" {
		return nil, nil, errors.New("VOD query status unrecognized")
	}
	normalized, apiErr := a.NormalizeImageResponse(c, vodImageResult(result, task.PrivateData.UpstreamTaskID, false), info)
	if apiErr != nil {
		if (result.Response.Task.ErrCode != 0 || result.Response.Task.ErrCodeExt != "") && len(result.Response.Task.Output.Files) == 0 {
			return nil, apiErr, nil
		}
		return nil, nil, errors.New("VOD result not yet retrievable")
	}
	defer normalized.Body.Close()
	body, err := io.ReadAll(io.LimitReader(normalized.Body, service.MaxImageReceiptBytes+1))
	if err != nil || int64(len(body)) > service.MaxImageReceiptBytes {
		return nil, nil, errors.New("VOD normalized result invalid")
	}
	return body, nil, nil
}

func safeVODQueryCode(code string) string {
	if vodImageDebugID.MatchString(code) {
		return code
	}
	return "query_error"
}

// Definitive failures require authoritative submission rejection, or FINISH
// with no outputs. Query errors and partial/missing output never authorize refund.
func (a *VODImageAdaptor) NormalizeRecoveryResult(c *gin.Context, response *http.Response, info *relaycommon.RelayInfo) (*http.Response, bool, *types.NewAPIError) {
	service.LimitDirectImageResponse(c, response)
	if response == nil || response.Body == nil {
		return nil, false, vodImagePresentationError("unknown", "", "missing result", "", "", 502)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, service.MaxImageReceiptBytes+1))
	closeErr := response.Body.Close()
	if err != nil || closeErr != nil || int64(len(body)) > service.MaxImageReceiptBytes {
		return nil, false, vodImagePresentationError("unknown", "", "invalid result", "", "", 502)
	}
	var payload struct {
		Result  vodImageEnvelope `json:"result"`
		TaskID  string           `json:"task_id"`
		Unknown bool             `json:"unknown"`
	}
	definitive := false
	if common.Unmarshal(body, &payload) == nil && !payload.Unknown {
		r := payload.Result.Response
		if payload.TaskID == "" && r.TaskID == "" && r.Task == nil && r.Error != nil {
			definitive = vodImageSubmissionRejection(r.Error.Code) != "" || vodImageModerationFailure(r.Error.Code, r.Error.Message) || vodImageDefinitiveCreateRejection(r.Error.Code)
		}
		if r.Task != nil && r.Task.Status == "FINISH" && (r.Task.ErrCode != 0 || r.Task.ErrCodeExt != "") && len(r.Task.Output.Files) == 0 {
			definitive = true
		}
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	normalized, apiErr := a.NormalizeImageResponse(c, response, info)
	return normalized, definitive, apiErr
}
