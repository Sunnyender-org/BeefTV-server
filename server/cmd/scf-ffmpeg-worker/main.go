package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	requestHMACDomain  = "scf-ffmpeg-request-v1"
	receiptHMACDomain  = "scf-ffmpeg-receipt-v1"
	maxInputBytes      = int64(2 << 30) // 2 GiB
	maxTotalInputBytes = int64(2 << 30) // 2 GiB cumulative across inputs
	maxOutputBytes     = int64(2 << 30) // 2 GiB
	maxEnvelopeBytes   = int64(1 << 20) // 1 MiB
	maxTrimSegments    = 32
	maxMergeClips      = 64
	maxDurationSec     = 3600.0
	maxDim             = 3840
	maxFPS             = 60.0
	jobExecTimeout     = 270 * time.Second
	clockSkewGraceSec  = int64(60)
)

type signedEnvelope struct {
	PayloadB64 string `json:"payload_b64"`
	Signature  string `json:"signature"`
}

type jobRequest struct {
	JobID         string      `json:"job_id"`
	Op            string      `json:"op"`
	Container     string      `json:"container,omitempty"`
	Inputs        []jobInput  `json:"inputs"`
	Outputs       []jobOutput `json:"outputs"`
	ReceiptPutURL string      `json:"receipt_put_url"`
	Params        jobParams   `json:"params"`
	ExpiresAt     int64       `json:"expires_at"`
	Nonce         string      `json:"nonce"`
}

type jobInput struct {
	Key    string `json:"key"`
	GetURL string `json:"get_url"`
}

type jobOutput struct {
	Key      string `json:"key"`
	PutURL   string `json:"put_url"`
	MimeType string `json:"mime_type"`
}

type jobParams struct {
	StartTime *float64      `json:"start_time,omitempty"`
	EndTime   *float64      `json:"end_time,omitempty"`
	Width     int           `json:"width,omitempty"`
	Height    int           `json:"height,omitempty"`
	Fps       float64       `json:"fps,omitempty"`
	Segments  []trimSegment  `json:"segments,omitempty"`
	Clips     []mergeClip    `json:"clips,omitempty"`
	Inspect   *inspectParams `json:"inspect,omitempty"`
}

type trimSegment struct {
	StartTime float64 `json:"start_time"`
	EndTime   float64 `json:"end_time"`
	OutputKey string  `json:"output_key"`
}

type mergeClip struct {
	InputKey  string   `json:"input_key"`
	StartTime *float64 `json:"start_time,omitempty"`
	EndTime   *float64 `json:"end_time,omitempty"`
}

type receiptPayload struct {
	JobID           string          `json:"job_id"`
	RequestSHA256   string          `json:"request_sha256"`
	Status          string          `json:"status"`
	DurationSeconds float64         `json:"duration_seconds"`
	Outputs         []receiptOutput       `json:"outputs,omitempty"`
	Inspect         *inspectResultPayload `json:"inspect,omitempty"`
	ErrorCode       string                `json:"error_code,omitempty"`
	ErrorMessage    string          `json:"error_message,omitempty"`
	CompletedAt     int64           `json:"completed_at"`
}

type receiptOutput struct {
	Key             string  `json:"key"`
	SizeBytes       int64   `json:"size_bytes"`
	SHA256          string  `json:"sha256"`
	DurationSeconds float64 `json:"duration_seconds"`
}

type workerConfig struct {
	hmacSecret    []byte
	allowedHost   string
	allowLoopback bool
	ffmpegBin     string
	ffprobeBin    string
	tmpRoot       string
	httpClient    *http.Client
	now           func() time.Time
}

func (c workerConfig) client() *http.Client {
	if c.httpClient != nil {
		return c.httpClient
	}
	return &http.Client{
		Timeout: 0,
		Transport: &http.Transport{
			Proxy:                 nil,
			DisableCompression:    true,
			DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       60 * time.Second,
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func signMAC(secret []byte, domain string, body []byte) string {
	m := hmac.New(sha256.New, secret)
	_, _ = m.Write([]byte(domain + "\n"))
	_, _ = m.Write(body)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func verifyMAC(secret []byte, domain string, body []byte, sig string) bool {
	if len(secret) == 0 || strings.TrimSpace(sig) == "" {
		return false
	}
	expected := signMAC(secret, domain, body)
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(sig)))
}

func resolveToolBinary(name string) string {
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), name)
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return name
}

func isValidHex(s string, exactLen int) bool {
	if len(s) != exactLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func validateCOSURL(rawURL string, cfg workerConfig, requiredPrefix string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("empty COS URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil || u.Fragment != "" || u.Host == "" {
		return errors.New("malformed COS URL")
	}
	if strings.Contains(u.Path, "..") || strings.Contains(trimmed, "\\") {
		return errors.New("COS URL path traversal rejected")
	}
	isLoopback := cfg.allowLoopback && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")
	if !isLoopback {
		if u.Scheme != "https" {
			return errors.New("COS URL must use HTTPS")
		}
		if !strings.EqualFold(u.Host, cfg.allowedHost) {
			return fmt.Errorf("COS URL host %q not allowed", u.Host)
		}
	}
	if requiredPrefix != "" && !strings.HasPrefix(u.EscapedPath(), requiredPrefix) {
		return fmt.Errorf("COS URL path must start with %s", requiredPrefix)
	}
	return nil
}

func (c workerConfig) nowTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func sanitizeHTTPError(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %v", ue.Op, ue.Err)
	}
	return err
}

func sweepStaleJobDirs(tmpRoot string) {
	if tmpRoot == "" {
		tmpRoot = os.TempDir()
	}
	entries, err := os.ReadDir(tmpRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() && (strings.HasPrefix(entry.Name(), "scf-job-") || strings.HasPrefix(entry.Name(), "scf-inspect-")) {
			_ = os.RemoveAll(filepath.Join(tmpRoot, entry.Name()))
		}
	}
}

func processSignedJob(ctx context.Context, cfg workerConfig, rawEnv []byte) (receiptPayload, error) {
	if int64(len(rawEnv)) > maxEnvelopeBytes {
		return receiptPayload{}, errors.New("envelope too large")
	}
	var env signedEnvelope
	if err := json.Unmarshal(rawEnv, &env); err != nil {
		return receiptPayload{}, errors.New("invalid envelope JSON")
	}
	payloadBytes, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(env.PayloadB64))
	if err != nil || len(payloadBytes) == 0 || !verifyMAC(cfg.hmacSecret, requestHMACDomain, payloadBytes, env.Signature) {
		return receiptPayload{}, errors.New("invalid request signature")
	}
	var req jobRequest
	if err := json.Unmarshal(payloadBytes, &req); err != nil {
		return receiptPayload{}, errors.New("invalid request payload JSON")
	}
	now := cfg.nowTime().Unix()
	if req.ExpiresAt <= now || req.ExpiresAt > now+900+clockSkewGraceSec {
		return receiptPayload{}, errors.New("request expired or TTL too large")
	}
	if !isValidHex(req.Nonce, 32) {
		return receiptPayload{}, errors.New("invalid nonce")
	}
	if strings.TrimSpace(req.JobID) == "" || len(req.JobID) > 64 {
		return receiptPayload{}, errors.New("invalid job_id")
	}
	if req.Op == "media_inspect" {
		if len(req.Inputs) != 1 || strings.TrimSpace(req.Inputs[0].Key) == "" {
			return receiptPayload{}, errors.New("media_inspect requires 1 input")
		}
		if err := validateCOSURL(req.Inputs[0].GetURL, cfg, "/sync/"); err != nil {
			return receiptPayload{}, fmt.Errorf("invalid input get_url: %w", err)
		}
		reqSum := sha256.Sum256(payloadBytes)
		reqSHA := hex.EncodeToString(reqSum[:])
		tmpRoot := cfg.tmpRoot
		if tmpRoot == "" {
			tmpRoot = os.TempDir()
		}
		jobDir, err := os.MkdirTemp(tmpRoot, "scf-inspect-"+req.Nonce[:12]+"-*")
		if err != nil {
			return receiptPayload{}, fmt.Errorf("create temp dir: %w", err)
		}
		defer os.RemoveAll(jobDir)
		receipt := receiptPayload{
			JobID:         req.JobID,
			RequestSHA256: reqSHA,
			Status:        "failed",
			CompletedAt:   cfg.nowTime().Unix(),
		}
		inspectRes, execErr := executeInspectJob(ctx, cfg, req, jobDir)
		if execErr != nil {
			receipt.ErrorCode = "scf_inspect_error"
			receipt.ErrorMessage = truncateMsg(execErr.Error(), 480)
			receipt.CompletedAt = cfg.nowTime().Unix()
			return receipt, nil
		}
		receipt.Status = "succeeded"
		receipt.Inspect = inspectRes
		receipt.DurationSeconds = math.Round(float64(inspectRes.DurationMs)) / 1000.0
		receipt.CompletedAt = cfg.nowTime().Unix()
		return receipt, nil
	}
	if err := validateCOSURL(req.ReceiptPutURL, cfg, "/sync/mps-out/v1/"); err != nil {
		return receiptPayload{}, fmt.Errorf("invalid receipt_put_url: %w", err)
	}
	if len(req.Inputs) == 0 || len(req.Inputs) > maxMergeClips {
		return receiptPayload{}, errors.New("invalid inputs count")
	}
	for _, in := range req.Inputs {
		if strings.TrimSpace(in.Key) == "" {
			return receiptPayload{}, errors.New("empty input key")
		}
		if err := validateCOSURL(in.GetURL, cfg, "/sync/"); err != nil {
			return receiptPayload{}, fmt.Errorf("invalid input get_url: %w", err)
		}
	}
	if len(req.Outputs) == 0 || len(req.Outputs) > maxTrimSegments {
		return receiptPayload{}, errors.New("invalid outputs count")
	}
	for _, out := range req.Outputs {
		if strings.TrimSpace(out.Key) == "" {
			return receiptPayload{}, errors.New("empty output key")
		}
		if err := validateCOSURL(out.PutURL, cfg, "/sync/mps-out/v1/"); err != nil {
			return receiptPayload{}, fmt.Errorf("invalid output put_url: %w", err)
		}
	}
	switch req.Op {
	case "transcode_playback", "separate_audio", "crop", "trim_batch", "merge":
	default:
		return receiptPayload{}, fmt.Errorf("unsupported op %q", req.Op)
	}

	reqSum := sha256.Sum256(payloadBytes)
	reqSHA := hex.EncodeToString(reqSum[:])

	tmpRoot := cfg.tmpRoot
	if tmpRoot == "" {
		tmpRoot = os.TempDir()
	}
	jobDir, err := os.MkdirTemp(tmpRoot, "scf-job-"+req.Nonce[:12]+"-*")
	if err != nil {
		return receiptPayload{}, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(jobDir)

	receipt := receiptPayload{
		JobID:         req.JobID,
		RequestSHA256: reqSHA,
		Status:        "failed",
		CompletedAt:   cfg.nowTime().Unix(),
	}

	execOutputs, totalDur, execErr := executeJob(ctx, cfg, req, jobDir)
	if execErr != nil {
		receipt.ErrorCode = "scf_ffmpeg_error"
		receipt.ErrorMessage = truncateMsg(execErr.Error(), 480)
		receipt.CompletedAt = cfg.nowTime().Unix()
		if putErr := uploadReceipt(ctx, cfg, req.ReceiptPutURL, receipt); putErr != nil {
			log.Printf("scf job=%s failed to upload failure receipt: %v", req.JobID, putErr)
		}
		return receipt, execErr
	}

	receipt.Status = "succeeded"
	receipt.DurationSeconds = math.Round(totalDur*1000) / 1000
	receipt.Outputs = execOutputs
	receipt.CompletedAt = cfg.nowTime().Unix()
	if err := uploadReceipt(ctx, cfg, req.ReceiptPutURL, receipt); err != nil {
		return receipt, fmt.Errorf("upload receipt: %w", err)
	}
	return receipt, nil
}

func executeJob(ctx context.Context, cfg workerConfig, req jobRequest, jobDir string) ([]receiptOutput, float64, error) {
	inputPaths := make(map[string]string, len(req.Inputs))
	var totalInBytes int64
	for i, in := range req.Inputs {
		dst := filepath.Join(jobDir, fmt.Sprintf("in_%02d.media", i))
		n, err := downloadURLToFile(ctx, cfg.client(), in.GetURL, dst, maxInputBytes-totalInBytes)
		if err != nil {
			return nil, 0, fmt.Errorf("download input %s: %w", in.Key, err)
		}
		totalInBytes += n
		if totalInBytes > maxTotalInputBytes {
			return nil, 0, errors.New("total input bytes exceeded limit")
		}
		inputPaths[in.Key] = dst
	}

	outByKey := make(map[string]jobOutput, len(req.Outputs))
	for _, out := range req.Outputs {
		outByKey[out.Key] = out
	}

	container := strings.ToLower(strings.TrimSpace(req.Container))
	if container != "mov" {
		container = "mp4"
	}

	var produced []struct {
		spec jobOutput
		path string
		dur  float64
	}
	addProduced := func(spec jobOutput, path string, dur float64) {
		produced = append(produced, struct {
			spec jobOutput
			path string
			dur  float64
		}{spec: spec, path: path, dur: dur})
	}

	switch req.Op {
	case "transcode_playback":
		if len(req.Inputs) != 1 || len(req.Outputs) != 1 {
			return nil, 0, errors.New("transcode_playback requires 1 input and 1 output")
		}
		if req.Params.Width < 0 || req.Params.Width > maxDim || req.Params.Height < 0 || req.Params.Height > maxDim {
			return nil, 0, errors.New("invalid width/height")
		}
		if math.IsNaN(req.Params.Fps) || math.IsInf(req.Params.Fps, 0) || req.Params.Fps < 0 || req.Params.Fps > maxFPS {
			return nil, 0, errors.New("invalid fps")
		}
		inPath := inputPaths[req.Inputs[0].Key]
		info, err := probeMedia(ctx, cfg.ffprobeBin, inPath)
		if err != nil {
			return nil, 0, fmt.Errorf("probe input: %w", err)
		}
		if info.videoCodec == "" {
			return nil, 0, errors.New("source media has no video stream")
		}
		outPath := filepath.Join(jobDir, "out_playback.mp4")
		args := []string{"-y", "-i", inPath}
		vf := buildScaleFilter(req.Params.Width, req.Params.Height)
		if vf == "" {
			vf = "scale=trunc(iw/2)*2:trunc(ih/2)*2"
		}
		args = append(args, "-vf", vf, "-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p")
		if req.Params.Fps > 0 {
			args = append(args, "-r", strconv.FormatFloat(req.Params.Fps, 'f', -1, 64))
		}
		if info.hasAudio {
			args = append(args, "-c:a", "aac", "-b:a", "128k")
		} else {
			args = append(args, "-an")
		}
		args = append(args, "-movflags", "+faststart", outPath)
		if err := runFFmpeg(ctx, cfg.ffmpegBin, args); err != nil {
			return nil, 0, err
		}
		outInfo, err := probeMedia(ctx, cfg.ffprobeBin, outPath)
		if err != nil {
			return nil, 0, fmt.Errorf("probe output: %w", err)
		}
		addProduced(req.Outputs[0], outPath, outInfo.duration)

	case "separate_audio":
		if len(req.Inputs) != 1 || len(req.Outputs) != 2 {
			return nil, 0, errors.New("separate_audio requires 1 input and 2 outputs")
		}
		inPath := inputPaths[req.Inputs[0].Key]
		info, err := probeMedia(ctx, cfg.ffprobeBin, inPath)
		if err != nil {
			return nil, 0, fmt.Errorf("probe input: %w", err)
		}
		if info.videoCodec == "" {
			return nil, 0, errors.New("source media has no video stream")
		}
		if !info.hasAudio {
			return nil, 0, errors.New("source media has no audio stream")
		}
		var audioSpec, videoSpec jobOutput
		for _, o := range req.Outputs {
			switch o.Key {
			case "audio":
				audioSpec = o
			case "video":
				videoSpec = o
			}
		}
		if audioSpec.Key == "" || videoSpec.Key == "" {
			for _, o := range req.Outputs {
				if strings.HasPrefix(o.MimeType, "audio/") && audioSpec.Key == "" {
					audioSpec = o
				} else if videoSpec.Key == "" {
					videoSpec = o
				}
			}
		}
		if audioSpec.Key == "" || videoSpec.Key == "" {
			audioSpec = req.Outputs[0]
			videoSpec = req.Outputs[1]
		}
		audioPath := filepath.Join(jobDir, "out_audio.mp3")
		if err := runFFmpeg(ctx, cfg.ffmpegBin, []string{"-y", "-i", inPath, "-vn", "-c:a", "libmp3lame", "-q:a", "2", audioPath}); err != nil {
			return nil, 0, fmt.Errorf("extract audio: %w", err)
		}
		videoPath := filepath.Join(jobDir, "out_video.mp4")
		vArgs := []string{"-y", "-i", inPath, "-an"}
		if info.videoCodec == "h264" && info.pixFmt == "yuv420p" {
			vArgs = append(vArgs, "-c:v", "copy")
		} else {
			vArgs = append(vArgs, "-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2", "-c:v", "libx264", "-preset", "veryfast", "-crf", "22", "-pix_fmt", "yuv420p")
		}
		vArgs = append(vArgs, "-movflags", "+faststart", videoPath)
		if err := runFFmpeg(ctx, cfg.ffmpegBin, vArgs); err != nil {
			return nil, 0, fmt.Errorf("extract video: %w", err)
		}
		vInfo, err := probeMedia(ctx, cfg.ffprobeBin, videoPath)
		if err != nil {
			return nil, 0, fmt.Errorf("probe video output: %w", err)
		}
		aInfo, err := probeMedia(ctx, cfg.ffprobeBin, audioPath)
		if err != nil {
			return nil, 0, fmt.Errorf("probe audio output: %w", err)
		}
		addProduced(audioSpec, audioPath, aInfo.duration)
		addProduced(videoSpec, videoPath, vInfo.duration)

	case "crop":
		if len(req.Inputs) != 1 || len(req.Outputs) != 1 {
			return nil, 0, errors.New("crop requires 1 input and 1 output")
		}
		if req.Params.StartTime == nil || req.Params.EndTime == nil {
			return nil, 0, errors.New("crop requires start_time and end_time")
		}
		start, end := *req.Params.StartTime, *req.Params.EndTime
		if start < 0 || end <= start || end-start > maxDurationSec {
			return nil, 0, errors.New("invalid crop range")
		}
		inPath := inputPaths[req.Inputs[0].Key]
		info, err := probeMedia(ctx, cfg.ffprobeBin, inPath)
		if err != nil {
			return nil, 0, fmt.Errorf("probe input: %w", err)
		}
		if info.videoCodec == "" {
			return nil, 0, errors.New("source media has no video stream")
		}
		outPath := filepath.Join(jobDir, "out_crop."+container)
		if err := trimSegmentFile(ctx, cfg.ffmpegBin, inPath, info.hasAudio, start, end, outPath); err != nil {
			return nil, 0, err
		}
		outInfo, err := probeMedia(ctx, cfg.ffprobeBin, outPath)
		if err != nil {
			return nil, 0, fmt.Errorf("probe output: %w", err)
		}
		addProduced(req.Outputs[0], outPath, outInfo.duration)

	case "trim_batch":
		if len(req.Inputs) != 1 {
			return nil, 0, errors.New("trim_batch requires 1 input")
		}
		if len(req.Params.Segments) == 0 || len(req.Params.Segments) > maxTrimSegments {
			return nil, 0, errors.New("invalid trim_batch segments count")
		}
		if len(req.Outputs) != len(req.Params.Segments) {
			return nil, 0, errors.New("trim_batch outputs count must match segments count")
		}
		inPath := inputPaths[req.Inputs[0].Key]
		info, err := probeMedia(ctx, cfg.ffprobeBin, inPath)
		if err != nil {
			return nil, 0, fmt.Errorf("probe input: %w", err)
		}
		if info.videoCodec == "" {
			return nil, 0, errors.New("source media has no video stream")
		}
		seenOutKeys := make(map[string]bool, len(req.Params.Segments))
		totalSegDur := 0.0
		for i, seg := range req.Params.Segments {
			if seg.StartTime < 0 || seg.EndTime <= seg.StartTime {
				return nil, 0, fmt.Errorf("segment %d invalid range", i)
			}
			totalSegDur += seg.EndTime - seg.StartTime
			if totalSegDur > maxDurationSec {
				return nil, 0, errors.New("trim_batch total duration exceeded")
			}
			if seenOutKeys[seg.OutputKey] {
				return nil, 0, fmt.Errorf("segment %d duplicate output key", i)
			}
			seenOutKeys[seg.OutputKey] = true
			outSpec, ok := outByKey[seg.OutputKey]
			if !ok {
				return nil, 0, fmt.Errorf("segment %d output key missing", i)
			}
			outPath := filepath.Join(jobDir, fmt.Sprintf("out_seg_%02d.%s", i, container))
			if err := trimSegmentFile(ctx, cfg.ffmpegBin, inPath, info.hasAudio, seg.StartTime, seg.EndTime, outPath); err != nil {
				return nil, 0, fmt.Errorf("segment %d: %w", i, err)
			}
			outInfo, err := probeMedia(ctx, cfg.ffprobeBin, outPath)
			if err != nil {
				return nil, 0, fmt.Errorf("probe segment %d: %w", i, err)
			}
			addProduced(outSpec, outPath, outInfo.duration)
		}

	case "merge":
		if len(req.Outputs) != 1 || len(req.Params.Clips) == 0 || len(req.Params.Clips) > maxMergeClips {
			return nil, 0, errors.New("invalid merge request")
		}
		targetW, targetH := 0, 0
		anyAudio := false
		clipInfos := make([]mediaInfo, len(req.Params.Clips))
		totalMergeDur := 0.0
		for i, cl := range req.Params.Clips {
			if cl.StartTime != nil && *cl.StartTime < 0 {
				return nil, 0, fmt.Errorf("merge clip %d negative start_time", i)
			}
			p, ok := inputPaths[cl.InputKey]
			if !ok {
				return nil, 0, fmt.Errorf("merge clip %d missing input %q", i, cl.InputKey)
			}
			info, err := probeMedia(ctx, cfg.ffprobeBin, p)
			if err != nil {
				return nil, 0, fmt.Errorf("probe merge clip %d: %w", i, err)
			}
			if info.videoCodec == "" {
				return nil, 0, fmt.Errorf("merge clip %d has no video stream", i)
			}
			clipInfos[i] = info
			start := 0.0
			if cl.StartTime != nil {
				start = *cl.StartTime
			}
			if cl.EndTime != nil {
				if *cl.EndTime <= start {
					return nil, 0, fmt.Errorf("merge clip %d end_time <= start_time", i)
				}
				totalMergeDur += *cl.EndTime - start
			} else if info.duration > start {
				totalMergeDur += info.duration - start
			}
			if totalMergeDur > maxDurationSec {
				return nil, 0, errors.New("merge total duration exceeded")
			}
			if i == 0 {
				targetW = evenDim(info.width)
				targetH = evenDim(info.height)
			}
			if info.hasAudio {
				anyAudio = true
			}
		}
		if targetW <= 0 || targetH <= 0 || targetW > maxDim || targetH > maxDim {
			targetW, targetH = 1280, 720
		}
		normFiles := make([]string, 0, len(req.Params.Clips))
		for i, cl := range req.Params.Clips {
			p := inputPaths[cl.InputKey]
			info := clipInfos[i]
			normName := fmt.Sprintf("norm_%02d.mp4", i)
			normPath := filepath.Join(jobDir, normName)
			args := []string{"-y"}
			start := 0.0
			if cl.StartTime != nil {
				start = *cl.StartTime
				args = append(args, "-ss", formatSec(start))
			}
			var clipDur float64
			if cl.EndTime != nil {
				clipDur = *cl.EndTime - start
				args = append(args, "-t", formatSec(clipDur))
			}
			args = append(args, "-i", p)
			if anyAudio && !info.hasAudio {
				args = append(args, "-f", "lavfi")
				if clipDur > 0 {
					args = append(args, "-t", formatSec(clipDur))
				}
				args = append(args, "-i", "anullsrc=channel_layout=stereo:sample_rate=44100")
			}
			vf := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,format=yuv420p", targetW, targetH, targetW, targetH)
			args = append(args, "-vf", vf, "-r", "30", "-video_track_timescale", "90000", "-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p")
			if anyAudio {
				args = append(args, "-map", "0:v:0")
				if info.hasAudio {
					args = append(args, "-map", "0:a:0")
				} else {
					args = append(args, "-map", "1:a:0", "-shortest")
				}
				args = append(args, "-c:a", "aac", "-ar", "44100", "-ac", "2", "-b:a", "128k")
			} else {
				args = append(args, "-an")
			}
			args = append(args, "-movflags", "+faststart", normPath)
			if err := runFFmpeg(ctx, cfg.ffmpegBin, args); err != nil {
				return nil, 0, fmt.Errorf("normalize clip %d: %w", i, err)
			}
			normFiles = append(normFiles, normName)
		}
		listPath := filepath.Join(jobDir, "concat.txt")
		var listBuf strings.Builder
		for _, nf := range normFiles {
			listBuf.WriteString("file '")
			listBuf.WriteString(nf)
			listBuf.WriteString("'\n")
		}
		if err := os.WriteFile(listPath, []byte(listBuf.String()), 0o600); err != nil {
			return nil, 0, err
		}
		outPath := filepath.Join(jobDir, "out_merge."+container)
		if err := runFFmpeg(ctx, cfg.ffmpegBin, []string{"-y", "-f", "concat", "-safe", "1", "-i", listPath, "-c", "copy", "-movflags", "+faststart", outPath}); err != nil {
			return nil, 0, fmt.Errorf("concat clips: %w", err)
		}
		outInfo, err := probeMedia(ctx, cfg.ffprobeBin, outPath)
		if err != nil {
			return nil, 0, fmt.Errorf("probe merge output: %w", err)
		}
		addProduced(req.Outputs[0], outPath, outInfo.duration)
	}

	var results []receiptOutput
	var totalDur float64
	for _, p := range produced {
		sz, sha, err := hashFile(p.path)
		if err != nil {
			return nil, 0, err
		}
		if sz <= 0 || sz > maxOutputBytes {
			return nil, 0, fmt.Errorf("output %s invalid size %d", p.spec.Key, sz)
		}
		mimeType := strings.TrimSpace(p.spec.MimeType)
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		if err := uploadFileToURL(ctx, cfg.client(), p.spec.PutURL, p.path, mimeType, sz); err != nil {
			return nil, 0, fmt.Errorf("upload output %s: %w", p.spec.Key, err)
		}
		results = append(results, receiptOutput{
			Key:             p.spec.Key,
			SizeBytes:       sz,
			SHA256:          sha,
			DurationSeconds: math.Round(p.dur*1000) / 1000,
		})
		if req.Op == "separate_audio" {
			if p.dur > totalDur {
				totalDur = p.dur
			}
		} else {
			totalDur += p.dur
		}
	}
	return results, totalDur, nil
}

func trimSegmentFile(ctx context.Context, ffmpegBin, inPath string, hasAudio bool, start, end float64, outPath string) error {
	args := []string{
		"-y",
		"-ss", formatSec(start),
		"-t", formatSec(end - start),
		"-i", inPath,
		"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p",
	}
	if hasAudio {
		args = append(args, "-c:a", "aac", "-b:a", "128k")
	} else {
		args = append(args, "-an")
	}
	args = append(args, "-movflags", "+faststart", outPath)
	return runFFmpeg(ctx, ffmpegBin, args)
}

func buildScaleFilter(width, height int) string {
	w := min(max(width, 0), maxDim)
	h := min(max(height, 0), maxDim)
	if w > 0 {
		w = evenDim(w)
	}
	if h > 0 {
		h = evenDim(h)
	}
	switch {
	case w > 0 && h > 0:
		return fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,scale=trunc(iw/2)*2:trunc(ih/2)*2", w, h)
	case w > 0:
		return fmt.Sprintf("scale=%d:-2", w)
	case h > 0:
		return fmt.Sprintf("scale=-2:%d", h)
	default:
		return ""
	}
}

func evenDim(v int) int {
	if v <= 2 {
		return 2
	}
	if v%2 != 0 {
		return v - 1
	}
	return v
}

func formatSec(s float64) string {
	return strconv.FormatFloat(math.Round(s*1000)/1000, 'f', -1, 64)
}

type mediaInfo struct {
	duration   float64
	width      int
	height     int
	videoCodec string
	pixFmt     string
	hasAudio   bool
}

func probeMedia(ctx context.Context, ffprobeBin, path string) (mediaInfo, error) {
	cmd := exec.CommandContext(ctx, ffprobeBin,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		path,
	)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return mediaInfo{}, fmt.Errorf("ffprobe failed: %s", truncateMsg(errBuf.String()+err.Error(), 240))
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			CodecName string `json:"codec_name"`
			PixFmt    string `json:"pix_fmt"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
			Duration  string `json:"duration"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		return mediaInfo{}, fmt.Errorf("ffprobe JSON parse error: %w", err)
	}
	var info mediaInfo
	if d, err := strconv.ParseFloat(strings.TrimSpace(parsed.Format.Duration), 64); err == nil && d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
		info.duration = d
	}
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			if info.videoCodec == "" {
				info.videoCodec = strings.ToLower(strings.TrimSpace(st.CodecName))
				info.pixFmt = strings.ToLower(strings.TrimSpace(st.PixFmt))
				info.width = st.Width
				info.height = st.Height
			}
		case "audio":
			info.hasAudio = true
		}
		if info.duration == 0 {
			if d, err := strconv.ParseFloat(strings.TrimSpace(st.Duration), 64); err == nil && d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
				info.duration = d
			}
		}
	}
	return info, nil
}

func runFFmpeg(ctx context.Context, ffmpegBin string, args []string) error {
	cmd := exec.CommandContext(ctx, ffmpegBin, args...)
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg failed: %s", truncateMsg(errBuf.String(), 320))
	}
	return nil
}

func downloadURLToFile(ctx context.Context, hc *http.Client, rawURL, dst string, maxBytes int64) (int64, error) {
	if maxBytes <= 0 {
		return 0, errors.New("total input bytes exceeded limit")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, sanitizeHTTPError(err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, sanitizeHTTPError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GET HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		return 0, sanitizeHTTPError(copyErr)
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if n > maxBytes {
		return 0, errors.New("input exceeded maximum allowed bytes")
	}
	return n, nil
}

func uploadFileToURL(ctx context.Context, hc *http.Client, putURL, filePath, contentType string, size int64) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, f)
	if err != nil {
		return sanitizeHTTPError(err)
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", contentType)
	resp, err := hc.Do(req)
	if err != nil {
		return sanitizeHTTPError(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("PUT HTTP %d", resp.StatusCode)
	}
	return nil
}

func uploadReceipt(ctx context.Context, cfg workerConfig, putURL string, receipt receiptPayload) error {
	payloadBytes, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	envBytes, err := json.Marshal(signedEnvelope{
		PayloadB64: base64.StdEncoding.EncodeToString(payloadBytes),
		Signature:  signMAC(cfg.hmacSecret, receiptHMACDomain, payloadBytes),
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, bytes.NewReader(envBytes))
	if err != nil {
		return sanitizeHTTPError(err)
	}
	req.ContentLength = int64(len(envBytes))
	req.Header.Set("Content-Type", "application/json")
	resp, err := cfg.client().Do(req)
	if err != nil {
		return sanitizeHTTPError(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("receipt PUT HTTP %d", resp.StatusCode)
	}
	return nil
}

func hashFile(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func truncateMsg(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

func runSCFRuntimeLoop(ctx context.Context, cfg workerConfig) error {
	host := strings.TrimSpace(os.Getenv("SCF_RUNTIME_API"))
	port := strings.TrimSpace(os.Getenv("SCF_RUNTIME_API_PORT"))
	if host == "" || port == "" {
		return errors.New("SCF_RUNTIME_API / SCF_RUNTIME_API_PORT not set")
	}
	base := fmt.Sprintf("http://%s:%s", host, port)
	hc := &http.Client{Timeout: 0}

	// Mark runtime ready
	if req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/runtime/init/ready", nil); err == nil {
		if resp, doErr := hc.Do(req); doErr == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		nextReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/runtime/invocation/next", nil)
		if err != nil {
			return err
		}
		resp, err := hc.Do(nextReq)
		if err != nil {
			log.Printf("scf runtime next error: %v", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxEnvelopeBytes+1))
		_ = resp.Body.Close()
		reqID := strings.TrimSpace(resp.Header.Get("Request-Id"))
		if reqID == "" {
			reqID = strings.TrimSpace(resp.Header.Get("Lambda-Runtime-Aws-Request-Id"))
		}
		if readErr != nil || int64(len(body)) > maxEnvelopeBytes {
			postRuntime(ctx, hc, base+"/runtime/invocation/error", reqID, []byte(`{"errorMessage":"failed to read event"}`))
			continue
		}
		jobCtx, cancelJob := context.WithTimeout(ctx, jobExecTimeout)
		receipt, procErr := processSignedJob(jobCtx, cfg, body)
		cancelJob()
		if procErr != nil {
			errJSON, _ := json.Marshal(map[string]any{"job_id": receipt.JobID, "status": "failed", "error": truncateMsg(procErr.Error(), 320)})
			postRuntime(ctx, hc, base+"/runtime/invocation/error", reqID, errJSON)
			continue
		}
		if receipt.Inspect != nil || receipt.ErrorCode == "scf_inspect_error" {
			payloadBytes, _ := json.Marshal(receipt)
			envJSON, _ := json.Marshal(signedEnvelope{
				PayloadB64: base64.StdEncoding.EncodeToString(payloadBytes),
				Signature:  signMAC(cfg.hmacSecret, receiptHMACDomain, payloadBytes),
			})
			if len(envJSON) > 6<<20 {
				failRec := receiptPayload{
					JobID:         receipt.JobID,
					RequestSHA256: receipt.RequestSHA256,
					Status:        "failed",
					ErrorCode:     "scf_inspect_error",
					ErrorMessage:  "media evidence exceeded sync response budget",
					CompletedAt:   cfg.nowTime().Unix(),
				}
				payloadBytes, _ = json.Marshal(failRec)
				envJSON, _ = json.Marshal(signedEnvelope{
					PayloadB64: base64.StdEncoding.EncodeToString(payloadBytes),
					Signature:  signMAC(cfg.hmacSecret, receiptHMACDomain, payloadBytes),
				})
			}
			postRuntime(ctx, hc, base+"/runtime/invocation/response", reqID, envJSON)
			continue
		}
		okJSON, _ := json.Marshal(receipt)
		postRuntime(ctx, hc, base+"/runtime/invocation/response", reqID, okJSON)
	}
}

func postRuntime(ctx context.Context, hc *http.Client, endpoint, reqID string, body []byte) {
	pCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		log.Printf("scf runtime post build error: %v", sanitizeHTTPError(err))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if reqID != "" {
		req.Header.Set("Request-Id", reqID)
	}
	resp, err := hc.Do(req)
	if err != nil {
		log.Printf("scf runtime post error: %v", sanitizeHTTPError(err))
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("scf runtime post unexpected status=%d endpoint=%s", resp.StatusCode, endpoint)
	}
}

func main() {
	listen := flag.String("listen", "", "Optional HTTP listen address for local testing")
	flag.Parse()

	secret := strings.TrimSpace(os.Getenv("WORKER_HMAC_SECRET"))
	allowedHost := strings.TrimSpace(os.Getenv("ALLOWED_COS_HOST"))
	if len(secret) < 32 || allowedHost == "" {
		log.Fatal("WORKER_HMAC_SECRET (>=32 bytes) and ALLOWED_COS_HOST must be configured")
	}

	sweepStaleJobDirs(os.TempDir())

	// Log intranet DNS resolution once on cold start (no secrets logged).
	if addrs, err := net.LookupHost(allowedHost); err == nil {
		log.Printf("scf-ffmpeg-worker cold start host=%s addrs=%v", allowedHost, addrs)
	} else {
		log.Printf("scf-ffmpeg-worker cold start host=%s lookup_err=%v", allowedHost, err)
	}

	cfg := workerConfig{
		hmacSecret:  []byte(secret),
		allowedHost: allowedHost,
		ffmpegBin:   resolveToolBinary("ffmpeg"),
		ffprobeBin:  resolveToolBinary("ffprobe"),
	}

	if strings.TrimSpace(*listen) != "" {
		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		})
		mux.HandleFunc("/invoke", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			body, err := io.ReadAll(io.LimitReader(r.Body, maxEnvelopeBytes+1))
			if err != nil || int64(len(body)) > maxEnvelopeBytes {
				http.Error(w, "invalid body", http.StatusBadRequest)
				return
			}
			jobCtx, cancelJob := context.WithTimeout(r.Context(), jobExecTimeout)
			receipt, procErr := processSignedJob(jobCtx, cfg, body)
			cancelJob()
			w.Header().Set("Content-Type", "application/json")
			if procErr != nil {
				w.WriteHeader(http.StatusUnprocessableEntity)
			}
			_ = json.NewEncoder(w).Encode(receipt)
		})
		srv := &http.Server{
			Addr:              *listen,
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      300 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		log.Fatal(srv.ListenAndServe())
	}

	log.Fatal(runSCFRuntimeLoop(context.Background(), cfg))
}
