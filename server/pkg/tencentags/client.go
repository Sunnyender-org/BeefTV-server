package tencentags

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultEndpoint = "https://ags.tencentcloudapi.com"
	DefaultRegion   = "ap-guangzhou"
	DefaultDomain   = "ap-guangzhou.tencentags.com"
	APIVersion      = "2025-09-20"
	EnvdPort        = 49983
	maxControlResp  = 1 << 20
	maxStreamFrame  = 4 << 20
)

// Config holds minimal-privilege Tencent Cloud AGS control-plane credentials.
type Config struct {
	Endpoint      string
	Region        string
	Domain        string
	ToolName      string
	SecretID      string
	SecretKey     string
	HTTPClient    *http.Client
	DataPlaneBase func(instanceID string) string
	Now           func() time.Time
}

func (c Config) normalized() (Config, error) {
	if strings.TrimSpace(c.SecretID) == "" || strings.TrimSpace(c.SecretKey) == "" {
		return Config{}, errors.New("AGS credentials are required")
	}
	if strings.TrimSpace(c.ToolName) == "" {
		return Config{}, errors.New("AGS tool name is required")
	}
	out := c
	out.Endpoint = strings.TrimRight(strings.TrimSpace(out.Endpoint), "/")
	if out.Endpoint == "" {
		out.Endpoint = DefaultEndpoint
	}
	u, err := url.Parse(out.Endpoint)
	isLoopback := u != nil && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !isLoopback) {
		return Config{}, errors.New("AGS endpoint must be an HTTPS origin URL")
	}
	if strings.TrimSpace(out.Region) == "" {
		out.Region = DefaultRegion
	}
	if strings.TrimSpace(out.Domain) == "" {
		out.Domain = DefaultDomain
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.HTTPClient == nil {
		out.HTTPClient = &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	if out.DataPlaneBase == nil {
		dom := out.Domain
		out.DataPlaneBase = func(instanceID string) string {
			return fmt.Sprintf("https://%d-%s.%s", EnvdPort, instanceID, dom)
		}
	}
	return out, nil
}

type apiError struct {
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

// Instance represents a started AGS sandbox MicroVM.
type Instance struct {
	InstanceID string
	Token      string
	baseURL    string
	cfg        Config
}

// StartInstance launches a fresh sandbox instance and acquires its envd access token.
func StartInstance(ctx context.Context, cfg Config, timeoutSec int) (*Instance, error) {
	ncfg, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	if timeoutSec < 300 {
		timeoutSec = 300
	}
	if timeoutSec > 3600 {
		timeoutSec = 3600
	}
	raw, err := callTC3(ctx, ncfg, "StartSandboxInstance", map[string]any{
		"ToolName": ncfg.ToolName,
		"Timeout":  fmt.Sprintf("%ds", timeoutSec),
	})
	if err != nil {
		return nil, err
	}
	var startEnv struct {
		Response struct {
			Instance *struct {
				InstanceId string `json:"InstanceId"`
				Status     string `json:"Status"`
			} `json:"Instance"`
			Error *apiError `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(raw, &startEnv); err != nil {
		return nil, fmt.Errorf("invalid StartSandboxInstance response: %w", err)
	}
	if startEnv.Response.Error != nil {
		return nil, fmt.Errorf("StartSandboxInstance rejected (%s): %s", startEnv.Response.Error.Code, startEnv.Response.Error.Message)
	}
	if startEnv.Response.Instance == nil || strings.TrimSpace(startEnv.Response.Instance.InstanceId) == "" {
		return nil, errors.New("StartSandboxInstance returned empty InstanceId")
	}
	iid := strings.TrimSpace(startEnv.Response.Instance.InstanceId)
	inst := &Instance{
		InstanceID: iid,
		baseURL:    strings.TrimRight(ncfg.DataPlaneBase(iid), "/"),
		cfg:        ncfg,
	}

	tokRaw, err := callTC3(ctx, ncfg, "AcquireSandboxInstanceToken", map[string]any{
		"InstanceId": iid,
	})
	if err != nil {
		_ = inst.Stop(context.WithoutCancel(ctx))
		return nil, err
	}
	var tokEnv struct {
		Response struct {
			Token string    `json:"Token"`
			Error *apiError `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(tokRaw, &tokEnv); err != nil || tokEnv.Response.Error != nil || strings.TrimSpace(tokEnv.Response.Token) == "" {
		_ = inst.Stop(context.WithoutCancel(ctx))
		if tokEnv.Response.Error != nil {
			return nil, fmt.Errorf("AcquireSandboxInstanceToken rejected (%s): %s", tokEnv.Response.Error.Code, tokEnv.Response.Error.Message)
		}
		return nil, errors.New("AcquireSandboxInstanceToken returned empty token")
	}
	inst.Token = strings.TrimSpace(tokEnv.Response.Token)
	return inst, nil
}

// Stop terminates the sandbox instance so no MicroVM compute leaks.
func (i *Instance) Stop(ctx context.Context) error {
	if i == nil || i.InstanceID == "" {
		return nil
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	raw, err := callTC3(stopCtx, i.cfg, "StopSandboxInstance", map[string]any{
		"InstanceId": i.InstanceID,
	})
	if err != nil {
		return err
	}
	var env struct {
		Response struct {
			Error *apiError `json:"Error"`
		} `json:"Response"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Response.Error != nil {
		return fmt.Errorf("StopSandboxInstance rejected (%s): %s", env.Response.Error.Code, env.Response.Error.Message)
	}
	return nil
}

// UploadFile uploads bytes to an absolute path inside the sandbox as user "user".
func (i *Instance) UploadFile(ctx context.Context, remotePath string, data []byte) error {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", path.Base(remotePath))
	if err != nil {
		return err
	}
	if _, err := fw.Write(data); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}
	u := i.baseURL + "/files?path=" + url.QueryEscape(remotePath) + "&username=user"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, &body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Access-Token", i.Token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := i.noRedirectClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("sandbox UploadFile %s HTTP %d", remotePath, resp.StatusCode)
	}
	return nil
}

// DownloadFile downloads bytes from an absolute path inside the sandbox, bounded by maxBytes.
func (i *Instance) DownloadFile(ctx context.Context, remotePath string, maxBytes int64) ([]byte, error) {
	u := i.baseURL + "/files?path=" + url.QueryEscape(remotePath) + "&username=user"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Access-Token", i.Token)
	resp, err := i.noRedirectClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sandbox DownloadFile %s HTTP %d", remotePath, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("sandbox file exceeds size limit")
	}
	return data, nil
}

// CommandResult captures bounded stdout, stderr, exit code, and timeout state.
type CommandResult struct {
	ExitCode        int
	TimedOut        bool
	Stdout          string
	Stderr          string
	StdoutTruncated bool
	StderrTruncated bool
}

// RunCommand executes cmd+args via envd ConnectRPC /process.Process/Start.
func (i *Instance) RunCommand(
	ctx context.Context,
	cmd string,
	args []string,
	cwd string,
	envs map[string]string,
	timeout time.Duration,
	maxOutBytes int,
) (CommandResult, error) {
	if maxOutBytes <= 0 {
		maxOutBytes = 64 * 1024
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	processSpec := map[string]any{
		"cmd":  cmd,
		"args": args,
	}
	if strings.TrimSpace(cwd) != "" {
		processSpec["cwd"] = cwd
	}
	if len(envs) > 0 {
		processSpec["envs"] = envs
	}
	payload, err := json.Marshal(map[string]any{
		"process":                  processSpec,
		"stdin":                    false,
		"keepalivePingIntervalSec": 15,
	})
	if err != nil {
		return CommandResult{}, err
	}
	var frame bytes.Buffer
	frame.WriteByte(0)
	_ = binary.Write(&frame, binary.BigEndian, uint32(len(payload)))
	frame.Write(payload)

	req, err := http.NewRequestWithContext(execCtx, http.MethodPost, i.baseURL+"/process.Process/Start", &frame)
	if err != nil {
		return CommandResult{}, err
	}
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:"))
	req.Header.Set("X-Access-Token", i.Token)
	req.Header.Set("Authorization", basic)
	req.Header.Set("Content-Type", "application/connect+json")
	req.Header.Set("Connect-Protocol-Version", "1")

	hc := *i.noRedirectClient()
	hc.Timeout = 0
	resp, err := hc.Do(req)
	if err != nil {
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			return CommandResult{ExitCode: -1, TimedOut: true}, nil
		}
		return CommandResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return CommandResult{}, fmt.Errorf("sandbox Process/Start HTTP %d", resp.StatusCode)
	}

	var stdoutBuf, stderrBuf boundedBuf
	stdoutBuf.max = maxOutBytes
	stderrBuf.max = maxOutBytes
	exitCode := 0
	sawEnd := false

	var hdr [5]byte
	for {
		_, err := io.ReadFull(resp.Body, hdr[:])
		if err != nil {
			if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
				return CommandResult{
					ExitCode:        -1,
					TimedOut:        true,
					Stdout:          stdoutBuf.String(),
					Stderr:          stderrBuf.String(),
					StdoutTruncated: stdoutBuf.truncated,
					StderrTruncated: stderrBuf.truncated,
				}, nil
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return CommandResult{}, err
		}
		flags := hdr[0]
		flen := binary.BigEndian.Uint32(hdr[1:5])
		if flen > maxStreamFrame {
			return CommandResult{}, errors.New("sandbox RPC frame exceeded limit")
		}
		chunk := make([]byte, flen)
		if _, err := io.ReadFull(resp.Body, chunk); err != nil {
			if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
				return CommandResult{
					ExitCode:        -1,
					TimedOut:        true,
					Stdout:          stdoutBuf.String(),
					Stderr:          stderrBuf.String(),
					StdoutTruncated: stdoutBuf.truncated,
					StderrTruncated: stderrBuf.truncated,
				}, nil
			}
			return CommandResult{}, err
		}
		if flags&0x02 != 0 {
			// EndStreamResponse trailer frame
			var trailer struct {
				Error *struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(chunk, &trailer) == nil && trailer.Error != nil && trailer.Error.Code != "" {
				return CommandResult{
					ExitCode:        -1,
					Stdout:          stdoutBuf.String(),
					Stderr:          stderrBuf.String(),
					StdoutTruncated: stdoutBuf.truncated,
					StderrTruncated: stderrBuf.truncated,
				}, fmt.Errorf("sandbox RPC error (%s): %s", trailer.Error.Code, trailer.Error.Message)
			}
			break
		}
		var msg struct {
			Event *struct {
				Data *struct {
					Stdout string `json:"stdout"`
					Stderr string `json:"stderr"`
				} `json:"data"`
				End *struct {
					ExitCode *int   `json:"exitCode"`
					Status   string `json:"status"`
					Error    string `json:"error"`
				} `json:"end"`
			} `json:"event"`
		}
		if json.Unmarshal(chunk, &msg) != nil || msg.Event == nil {
			continue
		}
		if msg.Event.Data != nil {
			if msg.Event.Data.Stdout != "" {
				if b, decErr := base64.StdEncoding.DecodeString(msg.Event.Data.Stdout); decErr == nil {
					stdoutBuf.write(b)
				}
			}
			if msg.Event.Data.Stderr != "" {
				if b, decErr := base64.StdEncoding.DecodeString(msg.Event.Data.Stderr); decErr == nil {
					stderrBuf.write(b)
				}
			}
		}
		if msg.Event.End != nil {
			sawEnd = true
			if msg.Event.End.Error != "" {
				return CommandResult{
					ExitCode:        -1,
					Stdout:          stdoutBuf.String(),
					Stderr:          stderrBuf.String(),
					StdoutTruncated: stdoutBuf.truncated,
					StderrTruncated: stderrBuf.truncated,
				}, fmt.Errorf("sandbox command error: %s", msg.Event.End.Error)
			}
			if msg.Event.End.ExitCode != nil {
				exitCode = *msg.Event.End.ExitCode
			} else if msg.Event.End.Status != "" {
				parsedOK := false
				if idx := strings.LastIndex(msg.Event.End.Status, " "); idx >= 0 {
					if parsed, pErr := strconv.Atoi(strings.TrimSpace(msg.Event.End.Status[idx+1:])); pErr == nil {
						exitCode = parsed
						parsedOK = true
					}
				}
				if !parsedOK {
					exitCode = -1
				}
			}
		}
	}

	if !sawEnd {
		return CommandResult{
			ExitCode:        -1,
			Stdout:          stdoutBuf.String(),
			Stderr:          stderrBuf.String(),
			StdoutTruncated: stdoutBuf.truncated,
			StderrTruncated: stderrBuf.truncated,
		}, errors.New("sandbox RPC stream ended unexpectedly without end event")
	}

	return CommandResult{
		ExitCode:        exitCode,
		TimedOut:        false,
		Stdout:          stdoutBuf.String(),
		Stderr:          stderrBuf.String(),
		StdoutTruncated: stdoutBuf.truncated,
		StderrTruncated: stderrBuf.truncated,
	}, nil
}

func (i *Instance) noRedirectClient() *http.Client {
	hc := *i.cfg.HTTPClient
	hc.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &hc
}

type boundedBuf struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *boundedBuf) write(p []byte) {
	rem := b.max - b.buf.Len()
	if rem <= 0 {
		b.truncated = true
		return
	}
	if len(p) > rem {
		_, _ = b.buf.Write(p[:rem])
		b.truncated = true
		return
	}
	_, _ = b.buf.Write(p)
}

func (b *boundedBuf) String() string {
	return strings.ToValidUTF8(b.buf.String(), "")
}

func callTC3(ctx context.Context, cfg Config, action string, payload any) ([]byte, error) {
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
	scope := date + "/ags/tc3_request"
	contentType := "application/json; charset=utf-8"
	signedHeaders := "content-type;host;x-tc-action"
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + u.Host + "\nx-tc-action:" + strings.ToLower(action) + "\n"
	canonicalReq := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + sha256Hex(body)
	stringToSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(ts, 10) + "\n" + scope + "\n" + sha256Hex([]byte(canonicalReq))

	kDate := hmacSHA256([]byte("TC3"+cfg.SecretKey), []byte(date))
	kService := hmacSHA256(kDate, []byte("ags"))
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
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxControlResp+1))
	if readErr != nil || len(data) > maxControlResp {
		return nil, errors.New("AGS response exceeded limit or failed to read")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("AGS %s HTTP %d", action, resp.StatusCode)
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
