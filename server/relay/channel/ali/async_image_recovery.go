package ali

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
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func AliAsyncImageCredentialFingerprint(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("ali_async_image|" + trimmed))
	return hex.EncodeToString(sum[:])
}

func (a *Adaptor) ImageRecoveryConfig(info *relaycommon.RelayInfo) (model.ImageRecovery, error) {
	apiKey := a.resolvedAsyncAPIKey(info)
	if a.outputCount <= 0 || apiKey == "" {
		return model.ImageRecovery{}, errors.New("DashScope async image recovery requires a validated image request")
	}
	base := a.resolvedAsyncBaseURL(info)
	if !isValidAliAsyncImageBaseURL(base) {
		return model.ImageRecovery{}, errors.New("DashScope async image recovery requires a valid HTTP(S) base URL without query, fragment, or userinfo")
	}
	return model.ImageRecovery{
		BaseURL:               base,
		CredentialFingerprint: AliAsyncImageCredentialFingerprint(apiKey),
		ModelName:             strings.TrimSpace(a.modelName),
		OutputCount:           a.outputCount,
		ResultFormat:          a.resultFormat,
	}, nil
}

// QueryAliAsyncImageTask never creates a new upstream task; it only queries
// GET {base}/api/v1/tasks/{task_id} using the original channel key matched by
// credential fingerprint.
func QueryAliAsyncImageTask(ctx context.Context, task *model.Task, ch *model.Channel) ([]byte, *types.NewAPIError, error) {
	config := task.PrivateData.ImageRecovery
	if config == nil || strings.TrimSpace(task.PrivateData.UpstreamTaskID) == "" {
		return nil, nil, errors.New("DashScope async image original identity missing")
	}
	key := ""
	for _, candidate := range ch.GetKeys() {
		if AliAsyncImageCredentialFingerprint(candidate) == config.CredentialFingerprint {
			key = strings.TrimSpace(candidate)
			break
		}
	}
	if key == "" {
		return nil, nil, errors.New("DashScope async image original account unavailable")
	}
	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeAli,
			ApiKey:         key,
			ChannelBaseUrl: config.BaseURL,
			ChannelSetting: ch.GetSetting(),
		},
	}
	a := &Adaptor{
		asyncImageV2: true,
		baseURL:      strings.TrimRight(strings.TrimSpace(config.BaseURL), "/"),
		apiKey:       key,
		outputCount:  config.OutputCount,
		resultFormat: config.ResultFormat,
	}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("durable_sync_image", true)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil).WithContext(ctx)
	if config.MediaProtocol != "" {
		c.Request.Header.Set(service.MediaProtocolHeader, config.MediaProtocol)
	}

	taskID := strings.TrimSpace(task.PrivateData.UpstreamTaskID)
	pollResp, statusCode, _, err := a.queryAsyncImageV2Task(ctx, a.baseURL, key, info, taskID)
	if err != nil {
		return nil, nil, errors.New("DashScope async image query transport failed")
	}
	if statusCode != http.StatusOK || pollResp == nil {
		return nil, nil, fmt.Errorf("DashScope async image query HTTP %d", statusCode)
	}
	if gotID := strings.TrimSpace(pollResp.Output.TaskId); gotID != "" && gotID != taskID {
		return nil, nil, errors.New("DashScope async image task id mismatch")
	}
	if strings.TrimSpace(pollResp.RequestId) != "" && task.TaskID != "" && task.UserId > 0 {
		service.ObserveOnlineImageIdentity(c, task.TaskID, task.UserId)
		if err := service.SetSyncImageUpstreamIdentity(c, taskID, pollResp.RequestId); err != nil {
			return nil, nil, errors.New("DashScope async image query identity persistence failed")
		}
	}

	status := strings.ToUpper(strings.TrimSpace(pollResp.Output.TaskStatus))
	switch status {
	case "PENDING", "RUNNING", "":
		return nil, nil, nil
	case "UNKNOWN":
		return nil, nil, errors.New("DashScope async image task status is UNKNOWN")
	case "FAILED", "CANCELED":
		if isAliSubmissionUnconfirmed(pollResp.Output.Code, pollResp.Output.Message) {
			return nil, nil, errors.New("DashScope async image task submission_unconfirmed; manual verification required")
		}
		msg := strings.TrimSpace(pollResp.Output.Message)
		if msg == "" {
			msg = fmt.Sprintf("DashScope image task ended with status %s", status)
		}
		return nil, types.NewErrorWithStatusCode(errors.New(msg), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry()), nil
	case "SUCCEEDED":
		normalized, apiErr := a.NormalizeImageResponse(c, aliAsyncImageEnvelopeResponse(aliAsyncImageResultEnvelope{
			Poll:   pollResp,
			TaskID: taskID,
			HTTP:   http.StatusOK,
		}), info)
		if apiErr != nil {
			if strings.Contains(apiErr.Error(), aliAsyncTooManyImagesErrMsg) {
				return nil, apiErr, nil
			}
			return nil, nil, errors.New("DashScope async image result not yet retrievable")
		}
		defer normalized.Body.Close()
		body, readErr := io.ReadAll(io.LimitReader(normalized.Body, service.MaxImageReceiptBytes+1))
		if readErr != nil || int64(len(body)) > service.MaxImageReceiptBytes {
			return nil, nil, errors.New("DashScope async image normalized result invalid")
		}
		return body, nil, nil
	default:
		return nil, nil, errors.New("DashScope async image query status unrecognized")
	}
}

// NormalizeRecoveryResult determines whether a DashScope async image failure is
// definitive (safe to fail and refund) vs unknown (must stay pending for recovery).
func (a *Adaptor) NormalizeRecoveryResult(c *gin.Context, response *http.Response, info *relaycommon.RelayInfo) (*http.Response, bool, *types.NewAPIError) {
	service.LimitDirectImageResponse(c, response)
	if response == nil || response.Body == nil {
		return nil, false, types.NewErrorWithStatusCode(errors.New("missing DashScope image result"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, service.MaxImageReceiptBytes+1))
	closeErr := response.Body.Close()
	if err != nil || closeErr != nil || int64(len(body)) > service.MaxImageReceiptBytes {
		return nil, false, types.NewErrorWithStatusCode(errors.New("invalid DashScope image result"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	var env aliAsyncImageResultEnvelope
	definitive := false
	if common.Unmarshal(body, &env) == nil && !env.Unknown {
		if env.Create != nil && strings.TrimSpace(env.TaskID) == "" && strings.TrimSpace(env.Create.Output.TaskId) == "" {
			code := env.Create.Code
			if code == "" {
				code = env.Create.Output.Code
			}
			msg := env.Create.Message
			if msg == "" {
				msg = env.Create.Output.Message
			}
			if env.HTTP >= 400 && env.HTTP < 500 && env.HTTP != http.StatusRequestTimeout && !isAliSubmissionUnconfirmed(code, msg) {
				definitive = true
			}
		}
		if env.Poll != nil {
			status := strings.ToUpper(strings.TrimSpace(env.Poll.Output.TaskStatus))
			if (status == "FAILED" || status == "CANCELED") && !isAliSubmissionUnconfirmed(env.Poll.Output.Code, env.Poll.Output.Message) {
				definitive = true
			}
		}
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	normalized, apiErr := a.NormalizeImageResponse(c, response, info)
	if apiErr != nil && strings.Contains(apiErr.Error(), aliAsyncTooManyImagesErrMsg) {
		definitive = true
	}
	return normalized, definitive, apiErr
}
