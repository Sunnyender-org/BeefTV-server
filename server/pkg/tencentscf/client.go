package tencentscf

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultEndpoint     = "https://scf.tencentcloudapi.com"
	DefaultRegion       = "ap-guangzhou"
	DefaultNS           = "default"
	APIVersion          = "2018-04-16"
	maxResponseSize     = 1 << 20
	maxSyncResponseSize = 8 << 20
	syncInvokeTimeout   = 120 * time.Second
)

// Config holds minimal-privilege SCF invocation credentials and target identity.
type Config struct {
	Endpoint     string
	Region       string
	Namespace    string
	FunctionName string
	SecretID     string
	SecretKey    string
	HTTPClient   *http.Client
	Now          func() time.Time
}

func (c Config) normalized() (Config, error) {
	if strings.TrimSpace(c.SecretID) == "" || strings.TrimSpace(c.SecretKey) == "" {
		return Config{}, errors.New("SCF credentials are required")
	}
	if strings.TrimSpace(c.FunctionName) == "" {
		return Config{}, errors.New("SCF function name is required")
	}
	out := c
	out.Endpoint = strings.TrimRight(strings.TrimSpace(out.Endpoint), "/")
	if out.Endpoint == "" {
		out.Endpoint = DefaultEndpoint
	}
	u, err := url.Parse(out.Endpoint)
	isLoopback := u != nil && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !isLoopback) {
		return Config{}, errors.New("SCF endpoint must be an HTTPS origin URL")
	}
	if strings.TrimSpace(out.Region) == "" {
		out.Region = DefaultRegion
	}
	if strings.TrimSpace(out.Namespace) == "" {
		out.Namespace = DefaultNS
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.HTTPClient == nil {
		out.HTTPClient = &http.Client{
			Timeout: 20 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return out, nil
}

type apiError struct {
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

// AsyncEventStatus represents the normalized state returned by GetAsyncEventStatus.
type AsyncEventStatus struct {
	Status          string `json:"Status"`
	StatusCode      int    `json:"StatusCode"`
	InvokeRequestID string `json:"InvokeRequestId"`
	StartTime       int64  `json:"StartTime"`
	EndTime         int64  `json:"EndTime"`
	RawMessage      string `json:"RawMessage,omitempty"`
}

// InvokeAsync dispatches an asynchronous Event invocation to SCF and returns its InvokeRequestId.
func InvokeAsync(ctx context.Context, cfg Config, clientContextJSON []byte) (string, error) {
	ncfg, err := cfg.normalized()
	if err != nil {
		return "", err
	}
	if len(clientContextJSON) == 0 {
		return "", errors.New("SCF ClientContext payload is required")
	}
	payload := map[string]any{
		"FunctionName":   ncfg.FunctionName,
		"Namespace":      ncfg.Namespace,
		"InvocationType": "Event",
		"ClientContext":  string(clientContextJSON),
	}
	raw, err := callTC3(ctx, ncfg, "Invoke", payload)
	if err != nil {
		return "", err
	}
	var env struct {
		Response struct {
			Result *struct {
				FunctionRequestId string `json:"FunctionRequestId"`
				InvokeResult      int    `json:"InvokeResult"`
				ErrMsg            string `json:"ErrMsg"`
			} `json:"Result"`
			RequestId string    `json:"RequestId"`
			Error     *apiError `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", fmt.Errorf("invalid SCF Invoke response: %w", err)
	}
	if env.Response.Error != nil {
		return "", fmt.Errorf("SCF Invoke rejected (%s): %s", env.Response.Error.Code, env.Response.Error.Message)
	}
	if env.Response.Result != nil && env.Response.Result.InvokeResult != 0 {
		return "", fmt.Errorf("SCF Invoke failed (code=%d): %s", env.Response.Result.InvokeResult, env.Response.Result.ErrMsg)
	}
	reqID := ""
	if env.Response.Result != nil {
		reqID = strings.TrimSpace(env.Response.Result.FunctionRequestId)
	}
	if reqID == "" {
		reqID = strings.TrimSpace(env.Response.RequestId)
	}
	if reqID == "" {
		return "", errors.New("SCF Invoke returned empty request ID")
	}
	return reqID, nil
}

// GetAsyncEventStatus queries Tencent Cloud SCF for the status of an async invocation.
func GetAsyncEventStatus(ctx context.Context, cfg Config, invokeRequestID string) (*AsyncEventStatus, error) {
	ncfg, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	reqID := strings.TrimSpace(invokeRequestID)
	if reqID == "" {
		return nil, errors.New("SCF invokeRequestID is required")
	}
	payload := map[string]any{
		"InvokeRequestId": reqID,
	}
	raw, err := callTC3(ctx, ncfg, "GetAsyncEventStatus", payload)
	if err != nil {
		return nil, err
	}
	var env struct {
		Response struct {
			Result *struct {
				Status          string `json:"Status"`
				StatusCode      int    `json:"StatusCode"`
				InvokeRequestId string `json:"InvokeRequestId"`
				StartTime       int64  `json:"StartTime"`
				EndTime         int64  `json:"EndTime"`
			} `json:"Result"`
			Error *apiError `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("invalid SCF GetAsyncEventStatus response: %w", err)
	}
	if env.Response.Error != nil {
		return nil, fmt.Errorf("SCF GetAsyncEventStatus rejected (%s): %s", env.Response.Error.Code, env.Response.Error.Message)
	}
	if env.Response.Result == nil {
		return nil, errors.New("SCF GetAsyncEventStatus returned empty Result")
	}
	res := env.Response.Result
	return &AsyncEventStatus{
		Status:          strings.ToUpper(strings.TrimSpace(res.Status)),
		StatusCode:      res.StatusCode,
		InvokeRequestID: strings.TrimSpace(res.InvokeRequestId),
		StartTime:       res.StartTime,
		EndTime:         res.EndTime,
	}, nil
}

// InvokeSync dispatches a synchronous RequestResponse invocation to SCF and
// returns the raw RetMsg payload produced by the runtime.
func InvokeSync(ctx context.Context, cfg Config, clientContextJSON []byte) ([]byte, error) {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{
			Timeout: syncInvokeTimeout,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	ncfg, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	if len(clientContextJSON) == 0 {
		return nil, errors.New("SCF ClientContext payload is required")
	}
	payload := map[string]any{
		"FunctionName":   ncfg.FunctionName,
		"Namespace":      ncfg.Namespace,
		"InvocationType": "RequestResponse",
		"ClientContext":  string(clientContextJSON),
	}
	raw, err := callTC3WithLimit(ctx, ncfg, "Invoke", payload, maxSyncResponseSize)
	if err != nil {
		return nil, err
	}
	var env struct {
		Response struct {
			Result *struct {
				FunctionRequestId string `json:"FunctionRequestId"`
				InvokeResult      int    `json:"InvokeResult"`
				ErrMsg            string `json:"ErrMsg"`
				RetMsg            string `json:"RetMsg"`
			} `json:"Result"`
			RequestId string    `json:"RequestId"`
			Error     *apiError `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("invalid SCF InvokeSync response: %w", err)
	}
	if env.Response.Error != nil {
		return nil, fmt.Errorf("SCF InvokeSync rejected (%s): %s", env.Response.Error.Code, env.Response.Error.Message)
	}
	if env.Response.Result == nil {
		return nil, errors.New("SCF InvokeSync returned empty Result")
	}
	if env.Response.Result.InvokeResult != 0 {
		return nil, fmt.Errorf("SCF InvokeSync failed (code=%d): %s", env.Response.Result.InvokeResult, env.Response.Result.ErrMsg)
	}
	return []byte(env.Response.Result.RetMsg), nil
}

func callTC3(ctx context.Context, cfg Config, action string, payload any) ([]byte, error) {
	return callTC3WithLimit(ctx, cfg, action, payload, maxResponseSize)
}

func callTC3WithLimit(ctx context.Context, cfg Config, action string, payload any, respLimit int64) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Endpoint+"/", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	ts := cfg.Now().Unix()
	date := time.Unix(ts, 0).UTC().Format("2006-01-02")
	scope := date + "/scf/tc3_request"
	contentType := "application/json; charset=utf-8"
	signedHeaders := "content-type;host;x-tc-action"
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + u.Host + "\nx-tc-action:" + strings.ToLower(action) + "\n"
	canonicalReq := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + sha256Hex(body)
	stringToSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(ts, 10) + "\n" + scope + "\n" + sha256Hex([]byte(canonicalReq))

	kDate := hmacSHA256([]byte("TC3"+cfg.SecretKey), []byte(date))
	kService := hmacSHA256(kDate, []byte("scf"))
	kSigning := hmacSHA256(kService, []byte("tc3_request"))
	sig := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))

	req.Header.Set("Authorization", "TC3-HMAC-SHA256 Credential="+cfg.SecretID+"/"+scope+", SignedHeaders="+signedHeaders+", Signature="+sig)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Host", u.Host)
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", APIVersion)
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-TC-Region", cfg.Region)

	hc := *cfg.HTTPClient
	hc.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, respLimit+1))
	if readErr != nil || int64(len(data)) > respLimit {
		return nil, errors.New("SCF response exceeded limit or failed to read")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("SCF %s HTTP %d", action, resp.StatusCode)
	}
	return data, nil
}

func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write(data)
	return m.Sum(nil)
}

func sha256Hex(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}
