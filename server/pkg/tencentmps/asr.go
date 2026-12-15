package tencentmps

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	srtTimeLineRegex = regexp.MustCompile(`^(\d{1,2}:\d{2}:\d{2}[,.]\d{1,3})\s*-->\s*(\d{1,2}:\d{2}:\d{2}[,.]\d{1,3})`)
	vttShortTimeReg  = regexp.MustCompile(`^(\d{1,2}:\d{2}\.\d{1,3})\s*-->\s*(\d{1,2}:\d{2}\.\d{1,3})`)
)

// SmartSubtitlesTaskBody represents Tencent Cloud MPS ProcessMedia SmartSubtitlesTask.
// Per MPS contract, Definition MUST be 0 (omitted) when RawParameter is supplied.
type SmartSubtitlesTaskBody struct {
	Definition       uint64                      `json:"Definition,omitempty"`
	RawParameter     *SmartSubtitlesRawParameter `json:"RawParameter,omitempty"`
	OutputObjectPath string                      `json:"OutputObjectPath,omitempty"`
}

// SmartSubtitlesRawParameter mirrors official Tencent MPS RawSmartSubtitleParameter.
type SmartSubtitlesRawParameter struct {
	SubtitleType         int64                 `json:"SubtitleType"`
	ProcessType          uint64                `json:"ProcessType"`
	VideoSrcLanguage     string                `json:"VideoSrcLanguage,omitempty"`
	SubtitleFormat       string                `json:"SubtitleFormat,omitempty"`
	TranslateSwitch      string                `json:"TranslateSwitch,omitempty"`
	TranslateDstLanguage string                `json:"TranslateDstLanguage,omitempty"`
	AsrHotWordsConfigure *AsrHotWordsConfigure `json:"AsrHotWordsConfigure,omitempty"`
}

// AsrHotWordsConfigure passes domain hotwords for MPS ASR recognition (official tag LibraryId).
type AsrHotWordsConfigure struct {
	Switch    string `json:"Switch,omitempty"`
	LibraryId string `json:"LibraryId,omitempty"`
}

// ASRTranscribeSpec holds validated inputs for building a ProcessMedia SmartSubtitlesTask request.
type ASRTranscribeSpec struct {
	Region           string
	Bucket           string
	InputObjectKey   string
	OutputDir        string
	OutputObjectPath string
	Language         string
	Format           string
	TranslateTo      string
	HotWordsLibrary  string
	SessionID        string
}

// BuildASRTranscribeRequest builds an official Tencent Cloud MPS ProcessMedia SmartSubtitlesTask
// payload reading directly from COS and writing SRT/VTT output to OutputDir.
func BuildASRTranscribeRequest(spec ASRTranscribeSpec) (*ProcessMediaRequest, error) {
	if !ValidDNSLabel(spec.Region) || !ValidDNSLabel(spec.Bucket) {
		return nil, errors.New("invalid MPS COS region or bucket")
	}
	cleanIn := "/" + strings.TrimPrefix(strings.TrimSpace(spec.InputObjectKey), "/")
	if cleanIn == "/" || strings.Contains(cleanIn, "..") {
		return nil, errors.New("invalid input object key")
	}
	outDir := strings.TrimSpace(spec.OutputDir)
	if outDir == "" || strings.Contains(outDir, "..") || strings.ContainsAny(outDir, "\\\x00\r\n") {
		return nil, errors.New("invalid ASR output directory")
	}
	if !strings.HasPrefix(outDir, "/") {
		outDir = "/" + outDir
	}
	if !strings.HasSuffix(outDir, "/") {
		outDir += "/"
	}
	if !strings.HasPrefix(outDir, "/sync/mps-out/v1/") {
		return nil, errors.New("ASR output directory must reside under /sync/mps-out/v1/")
	}

	format := strings.ToLower(strings.TrimSpace(spec.Format))
	if format == "" {
		format = "srt"
	}
	if format != "srt" && format != "vtt" {
		return nil, fmt.Errorf("unsupported ASR subtitle format %q", format)
	}

	lang := strings.ToLower(strings.TrimSpace(spec.Language))
	if lang == "" {
		lang = "zh_en"
	}
	if len(lang) > 24 || strings.ContainsAny(lang, " \r\n\t") {
		return nil, errors.New("invalid ASR source language")
	}

	rawParam := &SmartSubtitlesRawParameter{
		SubtitleType:     0,
		ProcessType:      0,
		VideoSrcLanguage: lang,
		SubtitleFormat:   format,
		TranslateSwitch:  "OFF",
	}
	if dst := strings.ToLower(strings.TrimSpace(spec.TranslateTo)); dst != "" {
		if len(dst) > 24 || strings.ContainsAny(dst, " \r\n\t") {
			return nil, errors.New("invalid ASR target translation language")
		}
		rawParam.SubtitleType = 2
		rawParam.TranslateSwitch = "ON"
		rawParam.TranslateDstLanguage = dst
	}
	if hw := strings.TrimSpace(spec.HotWordsLibrary); hw != "" {
		if !validOutputFilenameRegex.MatchString(hw) {
			return nil, errors.New("invalid hotwords library id (allowed: [A-Za-z0-9_-], max 64 chars)")
		}
		rawParam.AsrHotWordsConfigure = &AsrHotWordsConfigure{
			Switch:    "ON",
			LibraryId: hw,
		}
	}

	var outObjPath string
	if rawOutObj := strings.TrimSpace(spec.OutputObjectPath); rawOutObj != "" {
		normalizedOut, err := NormalizeMediaOutputPath(rawOutObj)
		if err != nil {
			return nil, err
		}
		outObjPath = normalizedOut
	}

	return &ProcessMediaRequest{
		InputInfo: &MediaInputInfo{
			Type: "COS",
			CosInputInfo: &CosInputInfo{
				Bucket: spec.Bucket,
				Region: spec.Region,
				Object: cleanIn,
			},
		},
		OutputStorage: &TaskOutputStorage{
			Type: "COS",
			CosOutputStorage: CosOutputStorage{
				Bucket: spec.Bucket,
				Region: spec.Region,
			},
		},
		OutputDir: outDir,
		SmartSubtitlesTask: &SmartSubtitlesTaskBody{
			// Definition intentionally 0 when RawParameter is supplied.
			RawParameter:     rawParam,
			OutputObjectPath: outObjPath,
		},
		SessionId: strings.TrimSpace(spec.SessionID),
	}, nil
}

// TranscriptSegment represents a single timed ASR caption cue.
type TranscriptSegment struct {
	Index     int    `json:"index"`
	StartMs   int64  `json:"start_ms"`
	EndMs     int64  `json:"end_ms"`
	StartTime string `json:"start_time"`
	EndTime   string `json:"end_time"`
	Text      string `json:"text"`
}

// TranscriptResult holds the structured transcription result persisted on a succeeded ASR job.
type TranscriptResult struct {
	Format   string              `json:"format"`
	Language string              `json:"language,omitempty"`
	Text     string              `json:"text"`
	SRT      string              `json:"srt"`
	Segments []TranscriptSegment `json:"segments"`
}

// ParseSubtitleTranscript parses SRT or VTT subtitle content into a structured TranscriptResult.
func ParseSubtitleTranscript(raw, format, language string) *TranscriptResult {
	normFmt := strings.ToLower(strings.TrimSpace(format))
	if normFmt != "vtt" {
		normFmt = "srt"
	}
	segments, plainText := parseSRTOrVTTSegments(raw)
	return &TranscriptResult{
		Format:   normFmt,
		Language: strings.TrimSpace(language),
		Text:     plainText,
		SRT:      raw,
		Segments: segments,
	}
}

// ParseSRT parses standard SubRip (.srt) text into timed segments and joined plain text.
func ParseSRT(raw string) ([]TranscriptSegment, string) {
	return parseSRTOrVTTSegments(raw)
}

func parseSRTOrVTTSegments(raw string) ([]TranscriptSegment, string) {
	normalized := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	normalized = strings.TrimPrefix(normalized, "\uFEFF")
	blocks := strings.Split(normalized, "\n\n")
	segments := make([]TranscriptSegment, 0, len(blocks))
	textParts := make([]string, 0, len(blocks))

	for _, block := range blocks {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		if len(lines) == 0 {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(lines[0])), "WEBVTT") {
			lines = lines[1:]
			if len(lines) == 0 {
				continue
			}
		}
		timeLineIdx := -1
		var startRaw, endRaw string
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if m := srtTimeLineRegex.FindStringSubmatch(trimmed); len(m) == 3 {
				timeLineIdx = i
				startRaw, endRaw = m[1], m[2]
				break
			}
			if m := vttShortTimeReg.FindStringSubmatch(trimmed); len(m) == 3 {
				timeLineIdx = i
				startRaw, endRaw = "00:"+m[1], "00:"+m[2]
				break
			}
		}
		if timeLineIdx < 0 || timeLineIdx+1 >= len(lines) {
			continue
		}
		cueLines := make([]string, 0, len(lines)-timeLineIdx-1)
		for _, l := range lines[timeLineIdx+1:] {
			t := strings.TrimSpace(l)
			if t != "" {
				cueLines = append(cueLines, t)
			}
		}
		if len(cueLines) == 0 {
			continue
		}
		cueText := strings.Join(cueLines, "\n")
		startMs, ok1 := parseTimestampMs(startRaw)
		endMs, ok2 := parseTimestampMs(endRaw)
		if !ok1 || !ok2 {
			continue
		}
		idx := len(segments) + 1
		if timeLineIdx > 0 {
			if parsedIdx, err := strconv.Atoi(strings.TrimSpace(lines[0])); err == nil && parsedIdx > 0 {
				idx = parsedIdx
			}
		}
		segments = append(segments, TranscriptSegment{
			Index:     idx,
			StartMs:   startMs,
			EndMs:     endMs,
			StartTime: strings.ReplaceAll(startRaw, ".", ","),
			EndTime:   strings.ReplaceAll(endRaw, ".", ","),
			Text:      cueText,
		})
		textParts = append(textParts, cueText)
	}
	return segments, strings.Join(textParts, "\n")
}

func parseTimestampMs(ts string) (int64, bool) {
	clean := strings.ReplaceAll(strings.TrimSpace(ts), ".", ",")
	parts := strings.Split(clean, ":")
	if len(parts) != 3 {
		return 0, false
	}
	h, err1 := strconv.ParseInt(parts[0], 10, 64)
	m, err2 := strconv.ParseInt(parts[1], 10, 64)
	secParts := strings.Split(parts[2], ",")
	if len(secParts) != 2 || err1 != nil || err2 != nil {
		return 0, false
	}
	s, err3 := strconv.ParseInt(secParts[0], 10, 64)
	msStr := secParts[1]
	for len(msStr) < 3 {
		msStr += "0"
	}
	ms, err4 := strconv.ParseInt(msStr[:3], 10, 64)
	if err3 != nil || err4 != nil {
		return 0, false
	}
	return ((h*3600 + m*60 + s) * 1000) + ms, true
}
