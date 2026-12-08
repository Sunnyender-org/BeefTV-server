package klingv4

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
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func KlingImageCredentialFingerprint(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("klingv4|" + trimmed))
	return hex.EncodeToString(sum[:])
}

func (a *Adaptor) ImageRecoveryConfig(info *relaycommon.RelayInfo) (model.ImageRecovery, error) {
	if a.outputCount <= 0 || strings.TrimSpace(a.apiKey) == "" {
		return model.ImageRecovery{}, errors.New("Kling Image 4.0 recovery requires a validated image request")
	}
	base := a.resolvedBaseURL(info)
	endpoint, err := url.Parse(base)
	if err != nil || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || (endpoint.Path != "" && endpoint.Path != "/") {
		return model.ImageRecovery{}, errors.New("Kling Image 4.0 recovery requires an origin URL")
	}
	modelName := strings.TrimSpace(a.modelName)
	if modelName == "" {
		modelName = constant.KlingImage40Model
	}
	return model.ImageRecovery{
		BaseURL:               base,
		CredentialFingerprint: KlingImageCredentialFingerprint(a.apiKey),
		ModelName:             modelName,
		OutputCount:           a.outputCount,
		ResultFormat:          a.resultFormat,
	}, nil
}

// QueryKlingV4ImageTask never creates a new upstream task; it only queries
// GET /tasks?task_ids=... for an already-submitted Kling Image 4.0 task using
// the original channel key matched by credential fingerprint.
func QueryKlingV4ImageTask(ctx context.Context, task *model.Task, ch *model.Channel) ([]byte, *types.NewAPIError, error) {
	config := task.PrivateData.ImageRecovery
	if config == nil || strings.TrimSpace(task.PrivateData.UpstreamTaskID) == "" {
		return nil, nil, errors.New("Kling Image 4.0 original identity missing")
	}
	key := ""
	for _, candidate := range ch.GetKeys() {
		if KlingImageCredentialFingerprint(candidate) == config.CredentialFingerprint {
			key = strings.TrimSpace(candidate)
			break
		}
	}
	if key == "" {
		return nil, nil, errors.New("Kling Image 4.0 original account unavailable")
	}
	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeKlingV4,
			ApiKey:         key,
			ChannelBaseUrl: config.BaseURL,
			ChannelSetting: ch.GetSetting(),
		},
	}
	a := &Adaptor{}
	a.Init(info)
	a.outputCount = config.OutputCount
	a.resultFormat = config.ResultFormat

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("durable_sync_image", true)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil).WithContext(ctx)
	if config.MediaProtocol != "" {
		c.Request.Header.Set(service.MediaProtocolHeader, config.MediaProtocol)
	}

	taskID := strings.TrimSpace(task.PrivateData.UpstreamTaskID)
	pollResp, statusCode, err := a.queryTask(ctx, config.BaseURL, info, taskID)
	if err != nil {
		return nil, nil, errors.New("Kling Image 4.0 query transport failed")
	}
	if statusCode != http.StatusOK || pollResp == nil {
		return nil, nil, fmt.Errorf("Kling Image 4.0 query HTTP %d", statusCode)
	}
	if pollResp.RequestID != "" && task.TaskID != "" && task.UserId > 0 {
		service.ObserveOnlineImageIdentity(c, task.TaskID, task.UserId)
		if err := service.SetSyncImageUpstreamIdentity(c, taskID, pollResp.RequestID); err != nil {
			return nil, nil, errors.New("Kling Image 4.0 query identity persistence failed")
		}
	}
	if pollResp.Code != 0 {
		return nil, nil, fmt.Errorf("Kling Image 4.0 query rejected (code %d)", pollResp.Code)
	}
	if len(pollResp.Data) == 0 || strings.TrimSpace(pollResp.Data[0].ID) != taskID {
		return nil, nil, errors.New("Kling Image 4.0 query task identity mismatch")
	}

	item := pollResp.Data[0]
	switch strings.ToLower(strings.TrimSpace(item.Status)) {
	case "submitted", "processing", "pending", "":
		return nil, nil, nil
	case "failed":
		msg := extractKlingImageTaskError(item)
		return nil, types.NewErrorWithStatusCode(errors.New(msg), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry()), nil
	case "succeeded":
		normalized, apiErr := a.NormalizeImageResponse(c, klingImageEnvelopeResponse(klingImageResultEnvelope{
			Poll:    pollResp,
			TaskID:  taskID,
			Unknown: false,
		}), info)
		if apiErr != nil {
			return nil, nil, errors.New("Kling Image 4.0 result not yet retrievable")
		}
		defer normalized.Body.Close()
		body, readErr := io.ReadAll(io.LimitReader(normalized.Body, service.MaxImageReceiptBytes+1))
		if readErr != nil || int64(len(body)) > service.MaxImageReceiptBytes {
			return nil, nil, errors.New("Kling Image 4.0 normalized result invalid")
		}
		return body, nil, nil
	default:
		return nil, nil, errors.New("Kling Image 4.0 query status unrecognized")
	}
}

// NormalizeRecoveryResult determines whether a Kling Image 4.0 failure is
// definitive (safe to fail and refund) vs unknown (must stay pending for recovery).
func (a *Adaptor) NormalizeRecoveryResult(c *gin.Context, response *http.Response, info *relaycommon.RelayInfo) (*http.Response, bool, *types.NewAPIError) {
	service.LimitDirectImageResponse(c, response)
	if response == nil || response.Body == nil {
		return nil, false, types.NewErrorWithStatusCode(errors.New("missing Kling Image 4.0 result"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, service.MaxImageReceiptBytes+1))
	closeErr := response.Body.Close()
	if err != nil || closeErr != nil || int64(len(body)) > service.MaxImageReceiptBytes {
		return nil, false, types.NewErrorWithStatusCode(errors.New("invalid Kling Image 4.0 result"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	var env klingImageResultEnvelope
	definitive := false
	if common.Unmarshal(body, &env) == nil && !env.Unknown {
		if env.Create != nil && env.TaskID == "" && strings.TrimSpace(env.Create.Data.ID) == "" &&
			!constant.IsKlingRetryableFailoverCode(env.Create.Code) &&
			!constant.IsKlingAmbiguousServerCode(env.Create.Code) &&
			(env.Create.Code < http.StatusInternalServerError || env.Create.Code >= 600) &&
			env.Create.Code != http.StatusRequestTimeout &&
			(env.Create.Code != 0 || (env.Create.Error != nil && strings.TrimSpace(env.Create.Error.Message) != "")) {
			definitive = true
		}
		if env.Poll != nil && len(env.Poll.Data) > 0 &&
			strings.EqualFold(strings.TrimSpace(env.Poll.Data[0].Status), "failed") &&
			len(env.Poll.Data[0].Outputs) == 0 {
			definitive = true
		}
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	normalized, apiErr := a.NormalizeImageResponse(c, response, info)
	return normalized, definitive, apiErr
}
