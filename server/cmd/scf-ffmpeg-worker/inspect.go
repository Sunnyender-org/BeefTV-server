package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxInspectSourceBytes   int64 = 256 << 20
	// Double-base64 (inner media part + outer signedEnvelope.payload_b64) expands
	// raw bytes by ~16/9 (~1.78x). 3 MiB raw -> ~4.0 MiB inner -> ~5.33 MiB outer,
	// leaving safe headroom under SCF's 6 MiB synchronous response limit.
	maxInspectRawPartBytes  int64 = 3 << 20
	maxInspectSceneCuts           = 400
	defaultInspectNoiseDB         = -35.0
	defaultInspectMinMs           = 120
	defaultInspectThreshold       = 0.15
)

type inspectParams struct {
	Operation      string                 `json:"operation"`
	StartMs        int64                  `json:"start_ms,omitempty"`
	EndMs          int64                  `json:"end_ms,omitempty"`
	Mode           string                 `json:"mode,omitempty"`
	DetectScenes   bool                   `json:"detect_scenes,omitempty"`
	SceneThreshold *float64               `json:"scene_threshold,omitempty"`
	SilenceNoiseDB *float64               `json:"silence_noise_db,omitempty"`
	SilenceMinMs   *int                   `json:"silence_min_ms,omitempty"`
	Evidence       *inspectEvidenceParams `json:"evidence,omitempty"`
}

type inspectEvidenceParams struct {
	StartMs int64    `json:"start_ms"`
	EndMs   int64    `json:"end_ms"`
	Modes   []string `json:"modes"`
	Checks  bool     `json:"checks"`
}

type inspectResultPayload struct {
	DurationMs       int64                   `json:"duration_ms"`
	HasVideo         bool                    `json:"has_video"`
	HasAudio         bool                    `json:"has_audio"`
	StartMs          int64                   `json:"start_ms"`
	EndMs            int64                   `json:"end_ms"`
	Content          []inspectMediaPart      `json:"content,omitempty"`
	BlackIntervals   []inspectInterval       `json:"black_intervals,omitempty"`
	FreezeIntervals  []inspectInterval       `json:"freeze_intervals,omitempty"`
	SilenceIntervals []inspectInterval       `json:"silence_intervals,omitempty"`
	SilenceDetection *inspectSilenceMeta     `json:"silence_detection,omitempty"`
	SceneCutsMs      []int64                 `json:"scene_cuts_ms,omitempty"`
	SceneDetection   *inspectSceneMeta       `json:"scene_detection,omitempty"`
	MeanDB           *float64                `json:"mean_db,omitempty"`
	PeakDB           *float64                `json:"peak_db,omitempty"`
	LoudnessLUFS     *float64                `json:"loudness_lufs,omitempty"`
	TruePeakDBFS     *float64                `json:"true_peak_dbfs,omitempty"`
	Evidence         []string                `json:"evidence,omitempty"`
	Note             string                  `json:"note,omitempty"`
	Width            int                     `json:"width,omitempty"`
	Height           int                     `json:"height,omitempty"`
}

type inspectMediaPart struct {
	Type          string `json:"type"`
	MimeType      string `json:"mime_type"`
	Data          string `json:"data"`
	SHA256        string `json:"sha256"`
	StartMs       int64  `json:"start_ms"`
	EndMs         int64  `json:"end_ms"`
	TimestampKind string `json:"timestamp_kind,omitempty"`
}

type inspectInterval struct {
	StartMs int64 `json:"start_ms"`
	EndMs   int64 `json:"end_ms"`
}

type inspectSilenceMeta struct {
	NoiseDB           float64 `json:"noise_db"`
	MinimumDurationMs int64   `json:"minimum_duration_ms"`
	TimestampKind     string  `json:"timestamp_kind"`
}

type inspectSceneMeta struct {
	Threshold     float64 `json:"threshold"`
	TimestampKind string  `json:"timestamp_kind"`
}

type frameTier struct {
	maxEdge int
	qscale  string
}

var inspectFrameTiers = []frameTier{
	{maxEdge: 1024, qscale: "3"},
	{maxEdge: 768, qscale: "5"},
	{maxEdge: 640, qscale: "7"},
	{maxEdge: 480, qscale: "9"},
}

var (
	inspectBlackRe     = regexp.MustCompile(`black_start:([\d.]+) black_end:([\d.]+) black_duration:([\d.]+)`)
	inspectFreezeRe    = regexp.MustCompile(`freeze_(start|end):\s*([-+]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][-+]?\d+)?)`)
	inspectVolumeRe    = regexp.MustCompile(`(mean|max)_volume: ([-\d.]+) dB`)
	inspectLoudnessIRe = regexp.MustCompile(`(?m)^\s*I:\s*([-+]?\d+(?:\.\d+)?)\s*LUFS\b`)
	inspectLoudnessPRe = regexp.MustCompile(`(?m)^\s*Peak:\s*([-+]?\d+(?:\.\d+)?)\s*dBFS\b`)
	inspectSilenceRe   = regexp.MustCompile(`silence_(start|end):\s*([-+]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][-+]?\d+)?)`)
	inspectPtsTimeRe   = regexp.MustCompile(`pts_time:\s*([-+]?\d+(?:\.\d+)?)`)
)

func executeInspectJob(ctx context.Context, cfg workerConfig, req jobRequest, jobDir string) (*inspectResultPayload, error) {
	if len(req.Inputs) != 1 {
		return nil, errors.New("media_inspect requires exactly 1 input")
	}
	if req.Params.Inspect == nil {
		return nil, errors.New("media_inspect requires params.inspect")
	}
	spec := *req.Params.Inspect
	switch spec.Operation {
	case "media.overview", "media.inspect", "media.check":
	default:
		return nil, fmt.Errorf("unsupported inspect operation %q", spec.Operation)
	}
	if spec.Evidence != nil {
		if spec.Operation != "media.overview" || len(spec.Evidence.Modes) == 0 || len(spec.Evidence.Modes) > 3 {
			return nil, errors.New("invalid inspect evidence specification")
		}
		if spec.Evidence.StartMs < 0 || spec.Evidence.EndMs <= spec.Evidence.StartMs || spec.Evidence.EndMs-spec.Evidence.StartMs > 15000 {
			return nil, errors.New("evidence interval must be positive and at most 15s")
		}
		seen := map[string]bool{}
		for _, m := range spec.Evidence.Modes {
			if (m != "frames" && m != "video" && m != "audio") || seen[m] {
				return nil, fmt.Errorf("invalid evidence mode %q", m)
			}
			seen[m] = true
		}
	}

	inputPath := filepath.Join(jobDir, "inspect_in.media")
	if _, err := downloadURLToFile(ctx, cfg.client(), req.Inputs[0].GetURL, inputPath, maxInspectSourceBytes); err != nil {
		return nil, fmt.Errorf("download inspect input: %w", err)
	}
	info, err := probeMedia(ctx, cfg.ffprobeBin, inputPath)
	if err != nil {
		return nil, err
	}
	durationMs := int64(math.Round(info.duration * 1000))
	if durationMs < 0 {
		durationMs = 0
	}
	hasVideo := info.videoCodec != ""
	hasAudio := info.hasAudio

	if spec.Evidence == nil {
		return runSingleInspectOp(ctx, cfg, inputPath, jobDir, durationMs, info.width, info.height, hasVideo, hasAudio, spec, maxInspectRawPartBytes)
	}

	modes := append([]string{}, spec.Evidence.Modes...)
	if spec.Evidence.Checks {
		modes = append(modes, "check")
	}
	var merged *inspectResultPayload
	var totalRaw int64
	for i, m := range modes {
		sub := spec
		sub.StartMs = spec.Evidence.StartMs
		sub.EndMs = spec.Evidence.EndMs
		sub.Evidence = nil
		if m == "check" {
			sub.Operation = "media.check"
			sub.Mode = ""
		} else {
			if maxInspectRawPartBytes-totalRaw <= 0 {
				return nil, errors.New("media evidence exceeded sync response budget")
			}
			sub.Operation = "media.inspect"
			sub.Mode = m
		}
		part, err := runSingleInspectOp(ctx, cfg, inputPath, jobDir, durationMs, info.width, info.height, hasVideo, hasAudio, sub, maxInspectRawPartBytes-totalRaw)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			merged = part
		} else if m == "check" {
			merged.BlackIntervals = part.BlackIntervals
			merged.FreezeIntervals = part.FreezeIntervals
			merged.SilenceIntervals = part.SilenceIntervals
			merged.SilenceDetection = part.SilenceDetection
			merged.MeanDB = part.MeanDB
			merged.PeakDB = part.PeakDB
			merged.LoudnessLUFS = part.LoudnessLUFS
			merged.TruePeakDBFS = part.TruePeakDBFS
			merged.Note = part.Note
		} else {
			merged.Content = append(merged.Content, part.Content...)
		}
		for _, c := range part.Content {
			totalRaw += int64(base64.StdEncoding.DecodedLen(len(c.Data)))
		}
		if totalRaw > maxInspectRawPartBytes {
			return nil, errors.New("media evidence exceeded sync response budget")
		}
	}
	merged.Evidence = modes
	return merged, nil
}

func runSingleInspectOp(
	ctx context.Context,
	cfg workerConfig,
	inputPath, jobDir string,
	durationMs int64,
	width, height int,
	hasVideo, hasAudio bool,
	spec inspectParams,
	budgetBytes int64,
) (*inspectResultPayload, error) {
	startMs := spec.StartMs
	endMs := spec.EndMs
	if spec.Operation == "media.overview" {
		startMs = 0
		endMs = durationMs
	}
	if spec.Operation == "media.check" && startMs == 0 && endMs == 0 {
		endMs = durationMs
	}
	if startMs < 0 || endMs <= startMs || (durationMs > 0 && endMs > durationMs) {
		return nil, errors.New("requested interval is outside media duration")
	}
	if spec.Operation == "media.inspect" && endMs-startMs > 15000 {
		return nil, errors.New("media.inspect interval must be at most 15s")
	}
	if spec.Operation == "media.check" && endMs-startMs > 300000 {
		return nil, errors.New("media.check interval must be at most 5m")
	}

	res := &inspectResultPayload{
		DurationMs: durationMs,
		HasVideo:   hasVideo,
		HasAudio:   hasAudio,
		StartMs:    startMs,
		EndMs:      endMs,
		Width:      width,
		Height:     height,
	}

	if spec.Operation == "media.check" {
		return runInspectCheck(ctx, cfg.ffmpegBin, inputPath, startMs, endMs, hasVideo, hasAudio, spec, res)
	}

	mode := strings.ToLower(strings.TrimSpace(spec.Mode))
	if mode == "" || spec.Operation == "media.overview" {
		mode = "frames"
	}
	if spec.Operation == "media.overview" && !hasVideo {
		return res, nil
	}
	switch mode {
	case "frames":
		if !hasVideo {
			return nil, errors.New("media has no video stream")
		}
		count := 4
		if spec.Operation == "media.overview" {
			count = 3
		}
		return runInspectFrames(ctx, cfg.ffmpegBin, inputPath, jobDir, durationMs, startMs, endMs, count, budgetBytes, res)
	case "audio":
		if !hasAudio {
			return nil, errors.New("media has no audio stream")
		}
		outPath := filepath.Join(jobDir, fmt.Sprintf("clip_%d_%d.wav", startMs, endMs))
		args := []string{"-nostdin", "-v", "error", "-i", inputPath, "-ss", formatInspectSec(startMs), "-t", formatInspectSec(endMs - startMs), "-vn", "-ac", "1", "-ar", "24000", "-c:a", "pcm_s16le", "-fs", strconv.FormatInt(budgetBytes+1, 10), "-y", outPath}
		if err := runFFmpeg(ctx, cfg.ffmpegBin, args); err != nil {
			return nil, err
		}
		part, err := readInspectPart(outPath, "media", "audio/wav", startMs, endMs, "", budgetBytes)
		if err != nil {
			return nil, err
		}
		res.Content = []inspectMediaPart{part}
		return res, nil
	case "video":
		if !hasVideo {
			return nil, errors.New("media has no video stream")
		}
		outPath := filepath.Join(jobDir, fmt.Sprintf("clip_%d_%d.mp4", startMs, endMs))
		profiles := [][]string{
			{"-vf", "scale=640:-2", "-c:v", "libx264", "-preset", "fast", "-crf", "28", "-maxrate", "1200k", "-bufsize", "2000k", "-pix_fmt", "yuv420p"},
			{"-vf", "scale=480:-2", "-c:v", "libx264", "-preset", "fast", "-crf", "32", "-maxrate", "800k", "-bufsize", "1400k", "-pix_fmt", "yuv420p"},
		}
		var lastErr error
		for _, prof := range profiles {
			_ = os.Remove(outPath)
			args := []string{"-nostdin", "-v", "error", "-i", inputPath, "-ss", formatInspectSec(startMs), "-t", formatInspectSec(endMs - startMs)}
			args = append(args, prof...)
			if hasAudio {
				args = append(args, "-c:a", "aac", "-b:a", "96k")
			} else {
				args = append(args, "-an")
			}
			args = append(args, "-movflags", "+faststart", "-fs", strconv.FormatInt(budgetBytes+1, 10), "-y", outPath)
			if err := runFFmpeg(ctx, cfg.ffmpegBin, args); err != nil {
				lastErr = err
				continue
			}
			part, err := readInspectPart(outPath, "media", "video/mp4", startMs, endMs, "", budgetBytes)
			if err != nil {
				lastErr = err
				continue
			}
			res.Content = []inspectMediaPart{part}
			return res, nil
		}
		return nil, lastErr
	default:
		return nil, fmt.Errorf("unsupported inspect mode %q", mode)
	}
}

func runInspectCheck(
	ctx context.Context,
	ffmpegBin, inputPath string,
	startMs, endMs int64,
	hasVideo, hasAudio bool,
	spec inspectParams,
	res *inspectResultPayload,
) (*inspectResultPayload, error) {
	threshold := defaultInspectThreshold
	if spec.SceneThreshold != nil {
		v := *spec.SceneThreshold
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0.05 || v > 0.9 {
			return nil, errors.New("scene_threshold out of range")
		}
		threshold = v
	}
	noiseDB := defaultInspectNoiseDB
	if spec.SilenceNoiseDB != nil {
		v := *spec.SilenceNoiseDB
		if math.IsNaN(v) || math.IsInf(v, 0) || v < -60 || v > -10 {
			return nil, errors.New("silence_noise_db out of range")
		}
		noiseDB = v
	}
	minMs := defaultInspectMinMs
	if spec.SilenceMinMs != nil {
		v := *spec.SilenceMinMs
		if v < 100 || v > 5000 {
			return nil, errors.New("silence_min_ms out of range")
		}
		minMs = v
	}

	args := []string{"-nostdin", "-hide_banner", "-ss", formatInspectSec(startMs), "-i", inputPath, "-t", formatInspectSec(endMs - startMs)}
	if hasVideo {
		vf := "blackdetect=d=0.15:pix_th=0.1,freezedetect=n=-60dB:d=1.0"
		if spec.DetectScenes {
			vf = fmt.Sprintf("trim=duration=%s,%s,select='gt(scene,%s)*lt(selected_n,%d)',showinfo",
				formatInspectSec(endMs-startMs), vf, strconv.FormatFloat(threshold, 'f', -1, 64), maxInspectSceneCuts)
		}
		args = append(args, "-vf", vf)
	}
	if hasAudio {
		af := fmt.Sprintf("volumedetect,silencedetect=noise=%sdB:d=%s,ebur128=peak=true:framelog=quiet",
			strconv.FormatFloat(noiseDB, 'f', -1, 64), formatInspectSec(int64(minMs)))
		args = append(args, "-af", af)
	}
	args = append(args, "-f", "null", "-")

	cmd := exec.CommandContext(ctx, ffmpegBin, args...)
	var logBuf bytes.Buffer
	cmd.Stdout = &logBuf
	cmd.Stderr = &logBuf
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg check failed: %s", truncateMsg(logBuf.String(), 320))
	}
	logText := logBuf.String()
	for _, m := range inspectBlackRe.FindAllStringSubmatch(logText, -1) {
		s, errS := strconv.ParseFloat(m[1], 64)
		e, errE := strconv.ParseFloat(m[2], 64)
		if errS != nil || errE != nil || math.IsNaN(s) || math.IsNaN(e) || math.IsInf(s, 0) || math.IsInf(e, 0) {
			continue
		}
		a := startMs + int64(s*1000)
		b := startMs + int64(e*1000)
		if a < startMs {
			a = startMs
		}
		if b > endMs {
			b = endMs
		}
		if b > a {
			res.BlackIntervals = append(res.BlackIntervals, inspectInterval{StartMs: a, EndMs: b})
		}
	}
	for _, m := range inspectVolumeRe.FindAllStringSubmatch(logText, -1) {
		v, err := strconv.ParseFloat(m[2], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		val := v
		if m[1] == "mean" {
			res.MeanDB = &val
		} else {
			res.PeakDB = &val
		}
	}
	if hasVideo {
		res.FreezeIntervals = parseInspectIntervals(inspectFreezeRe, logText, startMs, endMs, true)
		if spec.DetectScenes {
			res.SceneCutsMs = parseInspectSceneCuts(logText, startMs, endMs, maxInspectSceneCuts)
			res.SceneDetection = &inspectSceneMeta{Threshold: threshold, TimestampKind: "source_time"}
		}
	}
	if hasAudio {
		res.SilenceIntervals = parseInspectIntervals(inspectSilenceRe, logText, startMs, endMs, false)
		res.SilenceDetection = &inspectSilenceMeta{NoiseDB: noiseDB, MinimumDurationMs: int64(minMs), TimestampKind: "source_time"}
		if ms := inspectLoudnessIRe.FindAllStringSubmatch(logText, -1); len(ms) > 0 {
			if v, err := strconv.ParseFloat(ms[len(ms)-1][1], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
				res.LoudnessLUFS = &v
			}
		}
		if ms := inspectLoudnessPRe.FindAllStringSubmatch(logText, -1); len(ms) > 0 {
			if v, err := strconv.ParseFloat(ms[len(ms)-1][1], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
				res.TruePeakDBFS = &v
			}
		}
	}
	return res, nil
}

func runInspectFrames(
	ctx context.Context,
	ffmpegBin, inputPath, jobDir string,
	durationMs, startMs, endMs int64,
	count int,
	budgetBytes int64,
	res *inspectResultPayload,
) (*inspectResultPayload, error) {
	if budgetBytes <= 0 {
		return nil, errors.New("media evidence exceeded sync response budget")
	}
	timestamps := inspectFrameTimestamps(startMs, endMs, count)
	tierIdx := 0
	var totalBytes int64

	for i, at := range timestamps {
		outPath := filepath.Join(jobDir, fmt.Sprintf("frame_%d_%d.jpg", startMs, i))
		isTail := i == len(timestamps)-1
		remainingFrames := int64(len(timestamps) - i)
		var part inspectMediaPart
		var gotSize int64
		var usedMs int64
		var lastErr error

		for t := tierIdx; t < len(inspectFrameTiers); t++ {
			size, actualMs, err := extractInspectFrame(ctx, ffmpegBin, inputPath, outPath, at, startMs, endMs, durationMs, isTail, inspectFrameTiers[t])
			if err != nil {
				lastErr = err
				break
			}
			remaining := budgetBytes - totalBytes
			softCap := remaining / remainingFrames
			if totalBytes+size > budgetBytes || (size > softCap && t+1 < len(inspectFrameTiers)) {
				tierIdx = t + 1
				lastErr = errors.New("frame exceeded sync response budget")
				continue
			}
			p, pErr := readInspectPart(outPath, "image", "image/jpeg", actualMs, actualMs, "requested_seek", remaining)
			if pErr != nil {
				lastErr = pErr
				break
			}
			part, gotSize, usedMs, lastErr = p, size, actualMs, nil
			break
		}
		if lastErr != nil {
			return nil, lastErr
		}
		part.StartMs = usedMs
		part.EndMs = usedMs
		res.Content = append(res.Content, part)
		totalBytes += gotSize
	}
	return res, nil
}

func extractInspectFrame(
	ctx context.Context,
	ffmpegBin, inputPath, outPath string,
	atMs, startMs, endMs, durationMs int64,
	isTail bool,
	tier frameTier,
) (int64, int64, error) {
	vf := fmt.Sprintf("scale=w='min(iw,%d)':h='min(ih,%d)':force_original_aspect_ratio=decrease", tier.maxEdge, tier.maxEdge)
	tryCmd := func(args []string) (int64, bool) {
		_ = os.Remove(outPath)
		if err := runFFmpeg(ctx, ffmpegBin, args); err != nil {
			return 0, false
		}
		fi, err := os.Stat(outPath)
		if err != nil || fi.Size() == 0 {
			return 0, false
		}
		return fi.Size(), true
	}
	if s, ok := tryCmd([]string{"-nostdin", "-v", "error", "-ss", formatInspectSec(atMs), "-i", inputPath, "-frames:v", "1", "-vf", vf, "-q:v", tier.qscale, "-y", outPath}); ok {
		return s, atMs, nil
	}
	if isTail && durationMs > 0 && endMs >= durationMs-100 {
		if s, ok := tryCmd([]string{"-nostdin", "-v", "error", "-sseof", "-0.1", "-i", inputPath, "-frames:v", "1", "-vf", vf, "-q:v", tier.qscale, "-y", outPath}); ok {
			return s, atMs, nil
		}
	}
	span := endMs - startMs
	fb := startMs + (span*9)/10
	if fb == atMs && span > 0 {
		fb = startMs + (span*8)/10
	}
	if fb < startMs {
		fb = startMs
	}
	if fb != atMs {
		if s, ok := tryCmd([]string{"-nostdin", "-v", "error", "-ss", formatInspectSec(fb), "-i", inputPath, "-frames:v", "1", "-vf", vf, "-q:v", tier.qscale, "-y", outPath}); ok {
			return s, fb, nil
		}
	}
	if s, ok := tryCmd([]string{"-nostdin", "-v", "error", "-i", inputPath, "-ss", formatInspectSec(fb), "-frames:v", "1", "-vf", vf, "-q:v", tier.qscale, "-y", outPath}); ok {
		return s, fb, nil
	}
	if startMs != fb {
		if s, ok := tryCmd([]string{"-nostdin", "-v", "error", "-ss", formatInspectSec(startMs), "-i", inputPath, "-frames:v", "1", "-vf", vf, "-q:v", tier.qscale, "-y", outPath}); ok {
			return s, startMs, nil
		}
	}
	if s, ok := tryCmd([]string{"-nostdin", "-v", "error", "-i", inputPath, "-frames:v", "1", "-vf", vf, "-q:v", tier.qscale, "-y", outPath}); ok {
		return s, startMs, nil
	}
	return 0, atMs, errors.New("frame extraction produced no output")
}

func readInspectPart(filePath, kind, mime string, startMs, endMs int64, tsKind string, limit int64) (inspectMediaPart, error) {
	fi, err := os.Stat(filePath)
	if err != nil || fi.Size() == 0 {
		return inspectMediaPart{}, errors.New("media part output empty")
	}
	if fi.Size() > limit {
		return inspectMediaPart{}, errors.New("media part exceeds sync response budget")
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return inspectMediaPart{}, err
	}
	sum := sha256.Sum256(data)
	return inspectMediaPart{
		Type:          kind,
		MimeType:      mime,
		Data:          base64.StdEncoding.EncodeToString(data),
		SHA256:        hex.EncodeToString(sum[:]),
		StartMs:       startMs,
		EndMs:         endMs,
		TimestampKind: tsKind,
	}, nil
}

func inspectFrameTimestamps(startMs, endMs int64, count int) []int64 {
	if count <= 1 {
		return []int64{startMs}
	}
	span := endMs - startMs
	if span <= 0 {
		out := make([]int64, count)
		for i := range out {
			out[i] = startMs
		}
		return out
	}
	tail := startMs + (span*9)/10
	if span > 100 {
		tail = endMs - 100
	}
	if tail < startMs {
		tail = startMs
	}
	if tail > endMs {
		tail = endMs
	}
	ts := make([]int64, count)
	ts[0] = startMs
	ts[count-1] = tail
	for i := 1; i < count-1; i++ {
		ts[i] = startMs + (tail-startMs)*int64(i)/int64(count-1)
	}
	return ts
}

func parseInspectIntervals(re *regexp.Regexp, logText string, startMs, endMs int64, round bool) []inspectInterval {
	var out []inspectInterval
	open := int64(-1)
	appendSpan := func(a, b int64) {
		if a < startMs {
			a = startMs
		}
		if b > endMs {
			b = endMs
		}
		if b > a {
			out = append(out, inspectInterval{StartMs: a, EndMs: b})
		}
	}
	for _, m := range re.FindAllStringSubmatch(logText, -1) {
		sec, err := strconv.ParseFloat(m[2], 64)
		if err != nil || math.IsNaN(sec) || math.IsInf(sec, 0) {
			continue
		}
		if sec < 0 {
			sec = 0
		}
		if maxSec := float64(endMs-startMs) / 1000; sec > maxSec {
			sec = maxSec
		}
		off := int64(sec * 1000)
		if round {
			off = int64(math.Round(sec * 1000))
		}
		at := startMs + off
		if m[1] == "start" {
			if open < 0 {
				open = at
			}
		} else {
			if open < 0 {
				open = startMs
			}
			appendSpan(open, at)
			open = -1
		}
	}
	if open >= 0 {
		appendSpan(open, endMs)
	}
	return out
}

func parseInspectSceneCuts(logText string, startMs, endMs int64, maxCuts int) []int64 {
	var cuts []int64
	for _, line := range strings.Split(logText, "\n") {
		if !strings.Contains(line, "showinfo") {
			continue
		}
		m := inspectPtsTimeRe.FindStringSubmatch(line)
		if len(m) < 2 {
			continue
		}
		sec, err := strconv.ParseFloat(m[1], 64)
		if err != nil || math.IsNaN(sec) || math.IsInf(sec, 0) {
			continue
		}
		at := startMs + int64(math.Round(sec*1000))
		if at < startMs {
			at = startMs
		}
		if at > endMs {
			at = endMs
		}
		cuts = append(cuts, at)
		if len(cuts) >= maxCuts {
			break
		}
	}
	return cuts
}

func formatInspectSec(ms int64) string {
	return fmt.Sprintf("%.3f", float64(ms)/1000.0)
}
