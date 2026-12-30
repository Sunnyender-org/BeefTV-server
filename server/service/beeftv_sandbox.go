package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentags"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	maxSandboxFiles          = 200
	maxSandboxTotalFileBytes = 4 << 20 // 4 MiB
	maxSandboxArgs           = 64
	maxSandboxArgBytes       = 4096
	maxSandboxTotalArgBytes  = 64 * 1024
	maxSandboxStdinBytes     = 64 * 1024
	maxSandboxOutputBytes    = 64 * 1024
	maxSandboxTimeoutSec     = 120
	defaultSandboxTimeoutSec = 60
	maxSandboxOutFiles       = 10
	maxSandboxOutFileBytes   = 10 << 20 // 10 MiB
	maxSandboxOutTotalBytes  = 20 << 20 // 20 MiB
	defaultMaxConcurrentSB   = 8
	maxSandboxPerUser        = 2
)

// BeefTVSandboxConfig holds runtime configuration for Tencent Cloud AGSX sandbox execution.
type BeefTVSandboxConfig struct {
	Enabled   bool
	Region    string
	Domain    string
	ToolName  string
	SecretID  string
	SecretKey string
	Endpoint  string
}

type BeefTVSandboxFileInput struct {
	Path          string `json:"path"`
	ContentBase64 string `json:"content_base64"`
}

type BeefTVSandboxRunRequest struct {
	TeamID       string                   `json:"team_id,omitempty"`
	Interpreter  string                   `json:"interpreter"`
	ScriptPath   string                   `json:"script_path"`
	Files        []BeefTVSandboxFileInput `json:"files"`
	Args         []string                 `json:"args,omitempty"`
	Stdin        string                   `json:"stdin,omitempty"`
	TimeoutSec   int                      `json:"timeout_sec,omitempty"`
	UseOutputDir bool                     `json:"use_output_dir,omitempty"`
}

type BeefTVSandboxOutputFile struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256,omitempty"`
	ObjectKey string `json:"object_key,omitempty"`
	MimeType  string `json:"mime_type,omitempty"`
}

type BeefTVSandboxRunResponse struct {
	ExitCode        int                       `json:"exit_code"`
	TimedOut        bool                      `json:"timed_out"`
	DurationMs      int64                     `json:"duration_ms"`
	Stdout          string                    `json:"stdout"`
	Stderr          string                    `json:"stderr"`
	StdoutTruncated bool                      `json:"stdout_truncated,omitempty"`
	StderrTruncated bool                      `json:"stderr_truncated,omitempty"`
	OutputFiles     []BeefTVSandboxOutputFile `json:"output_files,omitempty"`
}

type sandboxRunner interface {
	Stop(ctx context.Context) error
	UploadFile(ctx context.Context, remotePath string, data []byte) error
	DownloadFile(ctx context.Context, remotePath string, maxBytes int64) ([]byte, error)
	RunCommand(ctx context.Context, cmd string, args []string, cwd string, envs map[string]string, timeout time.Duration, maxOutBytes int) (tencentags.CommandResult, error)
}

type sandboxStartFunc func(ctx context.Context, cfg tencentags.Config, timeoutSec int) (sandboxRunner, error)

var (
	sandboxStartFn sandboxStartFunc = func(ctx context.Context, cfg tencentags.Config, timeoutSec int) (sandboxRunner, error) {
		return tencentags.StartInstance(ctx, cfg, timeoutSec)
	}
	sandboxSemOnce      sync.Once
	sandboxSem          chan struct{}
	sandboxUserMu       sync.Mutex
	sandboxInFlightUser = map[int]int{}
)

func acquireSandboxUserSlot(userID int) bool {
	sandboxUserMu.Lock()
	defer sandboxUserMu.Unlock()
	if sandboxInFlightUser[userID] >= maxSandboxPerUser {
		return false
	}
	sandboxInFlightUser[userID]++
	return true
}

func releaseSandboxUserSlot(userID int) {
	sandboxUserMu.Lock()
	defer sandboxUserMu.Unlock()
	if n := sandboxInFlightUser[userID]; n <= 1 {
		delete(sandboxInFlightUser, userID)
	} else {
		sandboxInFlightUser[userID] = n - 1
	}
}

func sanitizeSandboxErr(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %v", ue.Op, ue.Err)
	}
	return err
}

func getSandboxSemaphore() chan struct{} {
	sandboxSemOnce.Do(func() {
		limit := defaultMaxConcurrentSB
		if raw := strings.TrimSpace(os.Getenv("BEEFTV_SANDBOX_MAX_CONCURRENT")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 64 {
				limit = n
			}
		}
		sandboxSem = make(chan struct{}, limit)
	})
	return sandboxSem
}

func resolveBeefTVSandboxConfig() (BeefTVSandboxConfig, error) {
	enabled := strings.EqualFold(strings.TrimSpace(os.Getenv("BEEFTV_AGSX_ENABLED")), "true") ||
		strings.TrimSpace(os.Getenv("BEEFTV_AGSX_ENABLED")) == "1"
	if !enabled {
		return BeefTVSandboxConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "sandbox_disabled", "云端技能脚本沙箱尚未启用")
	}
	sid, err := common.ReadRestrictedSingleLineSecretFile("BEEFTV_AGSX_SECRET_ID", "BEEFTV_AGSX_SECRET_ID_FILE")
	if err != nil {
		return BeefTVSandboxConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "sandbox_config_unavailable", "云端沙箱凭证未配置")
	}
	skey, err := common.ReadRestrictedSingleLineSecretFile("BEEFTV_AGSX_SECRET_KEY", "BEEFTV_AGSX_SECRET_KEY_FILE")
	if err != nil {
		return BeefTVSandboxConfig{}, newCloudSyncError(http.StatusServiceUnavailable, "sandbox_config_unavailable", "云端沙箱凭证未配置")
	}
	region := strings.TrimSpace(os.Getenv("BEEFTV_AGSX_REGION"))
	if region == "" {
		region = tencentags.DefaultRegion
	}
	domain := strings.TrimSpace(os.Getenv("BEEFTV_AGSX_DOMAIN"))
	if domain == "" {
		domain = tencentags.DefaultDomain
	}
	tool := strings.TrimSpace(os.Getenv("BEEFTV_AGSX_TOOL_NAME"))
	if tool == "" {
		tool = "beeftv-skill-sandbox"
	}
	return BeefTVSandboxConfig{
		Enabled:   true,
		Region:    region,
		Domain:    domain,
		ToolName:  tool,
		SecretID:  sid,
		SecretKey: skey,
		Endpoint:  strings.TrimSpace(os.Getenv("BEEFTV_AGSX_ENDPOINT")),
	}, nil
}

func isValidSandboxRelPath(raw string) (string, bool) {
	if raw == "" || strings.ContainsRune(raw, 0) || strings.Contains(raw, "\\") || strings.HasPrefix(raw, "/") {
		return "", false
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") || cleaned != raw {
		return "", false
	}
	return cleaned, true
}

func validateSandboxRunRequest(req BeefTVSandboxRunRequest) (map[string][]byte, string, int, error) {
	interp := strings.TrimSpace(req.Interpreter)
	switch interp {
	case "python3", "node", "bash":
	default:
		return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "仅支持 python3、node 或 bash 脚本解释器")
	}
	scriptPath, ok := isValidSandboxRelPath(strings.TrimSpace(req.ScriptPath))
	if !ok || (!strings.HasPrefix(scriptPath, "scripts/") && !strings.HasPrefix(scriptPath, "script/")) {
		return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "script_path 必须位于 scripts/ 或 script/ 目录下且不含越界路径")
	}
	if len(req.Files) == 0 || len(req.Files) > maxSandboxFiles {
		return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "技能包文件数量超出限制（1-200）")
	}
	decoded := make(map[string][]byte, len(req.Files))
	var totalBytes int64
	for _, f := range req.Files {
		rel, valid := isValidSandboxRelPath(strings.TrimSpace(f.Path))
		if !valid {
			return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "技能包包含无效文件路径")
		}
		if _, dup := decoded[rel]; dup {
			return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "技能包包含重复文件路径")
		}
		b, err := base64.StdEncoding.DecodeString(f.ContentBase64)
		if err != nil {
			return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "技能包文件内容 Base64 解码失败")
		}
		totalBytes += int64(len(b))
		if totalBytes > maxSandboxTotalFileBytes {
			return nil, "", 0, newCloudSyncError(http.StatusRequestEntityTooLarge, "sandbox_payload_too_large", "技能包总大小超过 4 MiB 上限")
		}
		decoded[rel] = b
	}
	if _, exists := decoded[scriptPath]; !exists {
		return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "script_path 不在提交的技能文件清单中")
	}
	if len(req.Args) > maxSandboxArgs {
		return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "脚本参数数量不能超过 64 个")
	}
	argBytes := 0
	for _, a := range req.Args {
		if len(a) > maxSandboxArgBytes || strings.ContainsRune(a, 0) {
			return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "脚本参数长度超出限制或包含非法字符")
		}
		argBytes += len(a)
		if argBytes > maxSandboxTotalArgBytes {
			return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "脚本参数总长度超过 64 KiB")
		}
	}
	if len(req.Stdin) > maxSandboxStdinBytes || strings.ContainsRune(req.Stdin, 0) {
		return nil, "", 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "脚本标准输入超过 64 KiB 或包含非法字符")
	}
	timeoutSec := req.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultSandboxTimeoutSec
	}
	if timeoutSec > maxSandboxTimeoutSec {
		timeoutSec = maxSandboxTimeoutSec
	}
	return decoded, scriptPath, timeoutSec, nil
}

// sandboxRunnerPy reads /tmp/beeftv-skill/run.json, runs the exact argv with a
// clean environment (no shell interpolation), redirects stdin, captures stdout
// and stderr separately, and writes a manifest of output files when requested.
const sandboxRunnerPy = `import json, os, signal, subprocess, sys
cfg = json.load(open('/tmp/beeftv-skill/run.json', 'r', encoding='utf-8'))
root = '/tmp/beeftv-skill/skill'
home = '/tmp/beeftv-skill/home'
tmpd = '/tmp/beeftv-skill/tmp'
outd = '/tmp/beeftv-skill/out'
for d in (home, tmpd, outd):
    os.makedirs(d, exist_ok=True)
env = {
    'PATH': '/usr/local/bin:/usr/bin:/bin',
    'HOME': home,
    'TMPDIR': tmpd,
    'TEMP': tmpd,
    'TMP': tmpd,
    'LANG': 'C.UTF-8',
    'PYTHONIOENCODING': 'utf-8',
    'PYTHONUTF8': '1',
    'PYTHONDONTWRITEBYTECODE': '1',
    'NO_COLOR': '1',
    'TERM': 'dumb',
}
if cfg.get('use_output_dir'):
    env['BEEFTV_OUTPUT_DIR'] = outd
interp_map = {
    'python3': '/usr/local/bin/python3',
    'node': '/usr/bin/node',
    'bash': '/usr/bin/bash',
}
argv = [interp_map[cfg['interpreter']], cfg['script_path']] + list(cfg.get('args') or [])
with open('/tmp/beeftv-skill/stdin.bin', 'rb') as sin:
    proc = subprocess.Popen(argv, cwd=root, env=env, stdin=sin, stdout=sys.stdout, stderr=sys.stderr, start_new_session=True)
    try:
        rc = proc.wait()
    finally:
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except (ProcessLookupError, PermissionError):
            pass
if cfg.get('use_output_dir') and not os.path.islink(outd) and os.path.isdir(outd):
    out_real = os.path.realpath(outd)
    items = []
    for base, _, names in os.walk(outd):
        for name in sorted(names):
            full = os.path.join(base, name)
            if os.path.islink(full) or not os.path.isfile(full):
                continue
            real_full = os.path.realpath(full)
            if not real_full.startswith(out_real + os.sep):
                continue
            rel = os.path.relpath(real_full, out_real).replace('\\', '/')
            sz = os.path.getsize(real_full)
            if 0 < sz <= 10 * 1024 * 1024:
                items.append({'path': rel, 'size': sz})
            if len(items) >= 10:
                break
        if len(items) >= 10:
            break
    with open('/tmp/beeftv-skill/outputs.json', 'w', encoding='utf-8') as f:
        json.dump(items, f)
sys.exit(rc)
`

func sandboxOutputMimeType(rel string, data []byte) string {
	candidate := ""
	if ext := strings.ToLower(filepath.Ext(rel)); ext != "" {
		switch ext {
		case ".md", ".markdown":
			candidate = "text/markdown; charset=utf-8"
		case ".json":
			candidate = "application/json"
		case ".csv":
			candidate = "text/csv; charset=utf-8"
		case ".txt", ".log", ".srt", ".vtt":
			candidate = "text/plain; charset=utf-8"
		default:
			if mt := mime.TypeByExtension(ext); mt != "" && mt != "application/octet-stream" {
				candidate = mt
			}
		}
	}
	if candidate == "" && len(data) > 0 {
		candidate = http.DetectContentType(data)
	}
	if candidate == "" {
		return "application/octet-stream"
	}
	// Enforce cloud-sync MIME policy so active HTML/JS cannot be served inline from COS.
	if _, err := normalizeCloudSyncMimeType(candidate); err != nil {
		return "application/octet-stream"
	}
	return candidate
}

func putSandboxBlobToCOS(ctx context.Context, store CloudSyncBlobStore, objectKey string, data []byte, mimeType string) error {
	if cosStore, ok := store.(*COSCloudSyncStore); ok {
		if cosStore == nil || cosStore.presigner == nil || cosStore.bucket == "" {
			return errors.New("COS storage not configured")
		}
		signed, err := cosStore.presigner.PresignPutObject(ctx, &s3.PutObjectInput{
			Bucket:        aws.String(cosStore.bucket),
			Key:           aws.String(objectKey),
			ContentType:   aws.String(mimeType),
			ContentLength: aws.Int64(int64(len(data))),
		}, func(o *s3.PresignOptions) {
			o.Expires = 5 * time.Minute
		})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, signed.URL, bytes.NewReader(data))
		if err != nil {
			return err
		}
		req.ContentLength = int64(len(data))
		req.Header.Set("Content-Type", mimeType)
		hc := &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		resp, err := hc.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("COS PUT HTTP %d", resp.StatusCode)
		}
		return nil
	}
	return errors.New("sandbox output upload requires COS store")
}

// RunBeefTVSkillScriptInSandbox executes a verified skill package inside an
// isolated Guangzhou AGSX MicroVM and persists any declared output files to the
// caller's Guangzhou COS space.
func RunBeefTVSkillScriptInSandbox(ctx context.Context, userID int, teamPublicID string, req BeefTVSandboxRunRequest) (*BeefTVSandboxRunResponse, error) {
	space, _, _, _, err := resolveBeefTVMediaSpace(ctx, userID, teamPublicID)
	if err != nil {
		return nil, err
	}
	store := GetCloudSyncBlobStore()
	if req.UseOutputDir && store == nil {
		return nil, newCloudSyncError(http.StatusServiceUnavailable, "sandbox_storage_unavailable", "云端沙箱暂不支持当前区域的产物持久化")
	}
	sbCfg, err := resolveBeefTVSandboxConfig()
	if err != nil {
		return nil, err
	}
	files, scriptPath, timeoutSec, err := validateSandboxRunRequest(req)
	if err != nil {
		return nil, err
	}
	if !acquireSandboxUserSlot(userID) {
		return nil, newCloudSyncError(http.StatusTooManyRequests, "sandbox_busy", "当前账号同时运行的脚本任务已达上限，请等待完成后重试")
	}
	defer releaseSandboxUserSlot(userID)
	sem := getSandboxSemaphore()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		return nil, newCloudSyncError(http.StatusTooManyRequests, "sandbox_busy", "云端技能沙箱当前繁忙，请稍后重试")
	}

	opCtx, cancelOp := context.WithTimeout(ctx, time.Duration(timeoutSec+45)*time.Second)
	defer cancelOp()
	started := time.Now()
	inst, startErr := sandboxStartFn(opCtx, tencentags.Config{
		Endpoint:  sbCfg.Endpoint,
		Region:    sbCfg.Region,
		Domain:    sbCfg.Domain,
		ToolName:  sbCfg.ToolName,
		SecretID:  sbCfg.SecretID,
		SecretKey: sbCfg.SecretKey,
	}, 300)
	if startErr != nil {
		logger.LogError(context.WithoutCancel(ctx), fmt.Sprintf("beeftv sandbox start failed user=%d: %v", userID, startErr))
		return nil, newCloudSyncError(http.StatusBadGateway, "sandbox_start_failed", "启动云端隔离沙箱失败，请稍后重试")
	}
	defer func() {
		if stopErr := inst.Stop(context.WithoutCancel(ctx)); stopErr != nil {
			logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv sandbox stop failed user=%d: %v", userID, stopErr))
		}
	}()

	for rel, data := range files {
		if err := inst.UploadFile(opCtx, "/tmp/beeftv-skill/skill/"+rel, data); err != nil {
			return nil, newCloudSyncError(http.StatusBadGateway, "sandbox_upload_failed", "上传技能文件到隔离沙箱失败")
		}
	}
	if err := inst.UploadFile(opCtx, "/tmp/beeftv-skill/stdin.bin", []byte(req.Stdin)); err != nil {
		return nil, newCloudSyncError(http.StatusBadGateway, "sandbox_upload_failed", "上传脚本输入到隔离沙箱失败")
	}
	args := req.Args
	if args == nil {
		args = []string{}
	}
	runCfgBytes, _ := json.Marshal(map[string]any{
		"interpreter":    strings.TrimSpace(req.Interpreter),
		"script_path":    scriptPath,
		"args":           args,
		"use_output_dir": req.UseOutputDir,
	})
	if err := inst.UploadFile(opCtx, "/tmp/beeftv-skill/run.json", runCfgBytes); err != nil {
		return nil, newCloudSyncError(http.StatusBadGateway, "sandbox_upload_failed", "写入沙箱运行配置失败")
	}
	if err := inst.UploadFile(opCtx, "/tmp/beeftv-skill/runner.py", []byte(sandboxRunnerPy)); err != nil {
		return nil, newCloudSyncError(http.StatusBadGateway, "sandbox_upload_failed", "写入沙箱引导脚本失败")
	}

	cmdRes, runErr := inst.RunCommand(
		opCtx,
		"/usr/local/bin/python3",
		[]string{"/tmp/beeftv-skill/runner.py"},
		"/tmp/beeftv-skill/skill",
		nil,
		time.Duration(timeoutSec)*time.Second,
		maxSandboxOutputBytes,
	)
	if runErr != nil {
		logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv sandbox exec failed user=%d: %v", userID, runErr))
		return nil, newCloudSyncError(http.StatusBadGateway, "sandbox_exec_failed", "隔离沙箱执行异常，请重试")
	}

	out := &BeefTVSandboxRunResponse{
		ExitCode:        cmdRes.ExitCode,
		TimedOut:        cmdRes.TimedOut,
		DurationMs:      time.Since(started).Milliseconds(),
		Stdout:          cmdRes.Stdout,
		Stderr:          cmdRes.Stderr,
		StdoutTruncated: cmdRes.StdoutTruncated,
		StderrTruncated: cmdRes.StderrTruncated,
	}

	if req.UseOutputDir && !cmdRes.TimedOut && store != nil {
		if err := checkBeefTVMediaStorageHeadroom(ctx, space); err != nil {
			out.Stderr += "\n[输出未保存：云空间容量已满]"
			return out, nil
		}
		var readyBytes, memberReadyBytes int64
		if model.DB != nil {
			if space.StorageLimitBytes > 0 {
				var sumErr error
				readyBytes, _, sumErr = sumCloudSyncSpaceReadyBytes(model.DB.WithContext(ctx), space.TeamID, space.OwnerUserID)
				if sumErr != nil {
					out.Stderr += "\n[输出未保存：无法校验云空间容量]"
					return out, nil
				}
			}
			if space.TeamID > 0 && space.MemberStorageLimitBytes > 0 {
				var mErr error
				memberReadyBytes, mErr = sumCloudSyncMemberTeamReadyBytes(model.DB.WithContext(ctx), space.TeamID, userID)
				if mErr != nil {
					out.Stderr += "\n[输出未保存：无法校验成员配额]"
					return out, nil
				}
			}
		}
		manifestBytes, mErr := inst.DownloadFile(opCtx, "/tmp/beeftv-skill/outputs.json", 64*1024)
		if mErr == nil {
			var manifest []struct {
				Path string `json:"path"`
				Size int64  `json:"size"`
			}
			if json.Unmarshal(manifestBytes, &manifest) == nil && len(manifest) > 0 {
				var totalOut int64
				for _, item := range manifest {
					if len(out.OutputFiles) >= maxSandboxOutFiles {
						break
					}
					rel, valid := isValidSandboxRelPath(strings.TrimSpace(item.Path))
					if !valid || item.Size <= 0 || item.Size > maxSandboxOutFileBytes {
						continue
					}
					if totalOut >= maxSandboxOutTotalBytes {
						break
					}
					data, dlErr := inst.DownloadFile(opCtx, "/tmp/beeftv-skill/out/"+rel, maxSandboxOutFileBytes)
					if dlErr != nil || len(data) == 0 {
						continue
					}
					fileSize := int64(len(data))
					if totalOut+fileSize > maxSandboxOutTotalBytes {
						break
					}
					if space.StorageLimitBytes > 0 && readyBytes+totalOut+fileSize > space.StorageLimitBytes {
						break
					}
					if space.TeamID > 0 && space.MemberStorageLimitBytes > 0 && memberReadyBytes+totalOut+fileSize > space.MemberStorageLimitBytes {
						break
					}
					sum := sha256.Sum256(data)
					shaHex := hex.EncodeToString(sum[:])
					objKey, keyErr := space.buildObjectKey(shaHex)
					if keyErr != nil {
						logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv sandbox invalid object key user=%d: %v", userID, keyErr))
						continue
					}
					mimeType := sandboxOutputMimeType(rel, data)
					if putErr := putSandboxBlobToCOS(opCtx, store, objKey, data, mimeType); putErr != nil {
						logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv sandbox output COS put failed user=%d key=%s: %v", userID, objKey, sanitizeSandboxErr(putErr)))
						continue
					}
					now := cloudSyncNow().Unix()
					blobRow := model.CloudSyncBlob{
						TeamID:         space.TeamID,
						UserID:         space.OwnerUserID,
						UploaderUserID: userID,
						SHA256:         shaHex,
						ObjectKey:      objKey,
						SizeBytes:      fileSize,
						MimeType:       mimeType,
						Status:         model.CloudSyncBlobStatusReady,
						StorageBackend: cloudSyncStorageBackendName(store),
						CreatedAt:      now,
						ConfirmedAt:    now,
					}
					if model.DB != nil {
						txErr := model.DB.WithContext(opCtx).Transaction(func(tx *gorm.DB) error {
							var existing model.CloudSyncBlob
							findErr := tx.Where("team_id = ? AND user_id = ? AND sha256 = ?", space.TeamID, space.OwnerUserID, shaHex).First(&existing).Error
							if findErr == nil && existing.Status == model.CloudSyncBlobStatusReady {
								return nil
							}
							if findErr == nil && existing.Status == model.CloudSyncBlobStatusDeleting {
								return errSandboxBlobDeleting
							}
							if space.StorageLimitBytes > 0 {
								curReady, _, err := sumCloudSyncSpaceReadyBytes(tx, space.TeamID, space.OwnerUserID)
								if err != nil {
									return err
								}
								if curReady+fileSize > space.StorageLimitBytes {
									return errSandboxQuotaExceeded
								}
							}
							if space.TeamID > 0 && space.MemberStorageLimitBytes > 0 {
								curMember, err := sumCloudSyncMemberTeamReadyBytes(tx, space.TeamID, userID)
								if err != nil {
									return err
								}
								if curMember+fileSize > space.MemberStorageLimitBytes {
									return errSandboxQuotaExceeded
								}
							}
							return tx.Clauses(clause.OnConflict{
								Columns:   []clause.Column{{Name: "team_id"}, {Name: "user_id"}, {Name: "sha256"}},
								DoUpdates: clause.AssignmentColumns([]string{"uploader_user_id", "object_key", "status", "size_bytes", "mime_type", "storage_backend", "confirmed_at"}),
							}).Create(&blobRow).Error
						})
						if txErr != nil {
							logger.LogWarn(context.WithoutCancel(ctx), fmt.Sprintf("beeftv sandbox output DB register failed user=%d key=%s: %v", userID, objKey, txErr))
							continue
						}
					}
					totalOut += fileSize
					out.OutputFiles = append(out.OutputFiles, BeefTVSandboxOutputFile{
						Path:      rel,
						Size:      fileSize,
						SHA256:    shaHex,
						ObjectKey: objKey,
						MimeType:  mimeType,
					})
				}
			}
		}
	}
	return out, nil
}

var (
	errSandboxQuotaExceeded = errors.New("sandbox output quota exceeded")
	errSandboxBlobDeleting  = errors.New("sandbox output blob is being reclaimed")
)
