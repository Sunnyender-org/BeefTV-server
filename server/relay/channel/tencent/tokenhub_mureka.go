package tencent

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const (
	wandMurekaGenerationPath     = "/v1/wand/mureka-music/generation"
	wandMurekaEasyGenerationPath = "/v1/wand/mureka-music/easy-generation"
	wandMurekaInstrumentalPath   = "/v1/wand/mureka-music/instrumental-generation"
	wandMurekaSoundtrackPath     = "/v1/wand/mureka-music/soundtrack-generation"
	wandMurekaRemixPath          = "/v1/wand/mureka-music/remix-generation"

	murekaMusicV95Model = ratio_setting.MurekaMusicV95Model
)

var murekaAllowedStyles = map[string]bool{
	"pop": true, "rock": true, "jazz": true, "r&b": true, "edm": true,
	"ambient": true, "folk": true, "latin": true, "k-pop": true, "j-pop": true,
	"house": true, "gospel": true, "lo-fi": true,
}

func isTokenHubMurekaMusicModel(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), murekaMusicV95Model)
}

func rejectPureTextMusicReferences(metadata json.RawMessage) error {
	if len(metadata) == 0 {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := common.Unmarshal(metadata, &obj); err != nil {
		return nil
	}
	raw, ok := obj["references"]
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	var refs []json.RawMessage
	if err := common.Unmarshal(raw, &refs); err != nil {
		return errors.New("当前音乐模型仅支持纯文本（曲风/歌词）生成，不支持 references 参数；如需歌曲混音/改词重唱或画面配乐，请改用 mureka-music-v9.5")
	}
	if len(refs) > 0 {
		return errors.New("当前音乐模型仅支持纯文本（曲风/歌词）生成，不支持参考音频、图片或视频；如需歌曲混音/改词重唱或画面配乐，请改用 mureka-music-v9.5")
	}
	return nil
}

type tokenHubMurekaMetadata struct {
	Lyrics         string                   `json:"lyrics"`
	IsInstrumental bool                     `json:"is_instrumental"`
	Gender         string                   `json:"gender"`
	Styles         []string                 `json:"styles"`
	Duration       *float64                 `json:"duration"`
	AudioStart     *float64                 `json:"audio_start"`
	AudioEnd       *float64                 `json:"audio_end"`
	References     []map[string]json.RawMessage `json:"references"`
}

// buildTokenHubMurekaMusicRequest maps BeefTV's audio generate request onto the
// exact TokenHub Mureka Music v9.5 sub-endpoint (generation / easy-generation /
// instrumental-generation / soundtrack-generation / remix-generation).
func buildTokenHubMurekaMusicRequest(info *relaycommon.RelayInfo, request dto.AudioRequest) (string, map[string]any, error) {
	model := strings.TrimSpace(request.Model)
	if model == "" {
		model = tokenHubEffectiveModel(info)
	}
	if !isTokenHubMurekaMusicModel(model) {
		return "", nil, fmt.Errorf("model %q is not a TokenHub Mureka Music v9.5 model", model)
	}
	if normaliseTokenHubAudioFormat(request.ResponseFormat) != "mp3" {
		return "", nil, errors.New("Mureka Music v9.5 当前仅支持 MP3 输出，请将输出格式设为 mp3")
	}
	if request.StreamFormat != "" && request.StreamFormat != "audio" && request.StreamFormat != "sse" {
		return "", nil, errors.New("stream_format 仅支持 audio 或 sse")
	}

	var meta tokenHubMurekaMetadata
	if len(request.Metadata) > 0 {
		if err := common.Unmarshal(request.Metadata, &meta); err != nil {
			return "", nil, fmt.Errorf("metadata 必须是合法的 JSON 对象: %w", err)
		}
	}

	prompt := strings.TrimSpace(request.Input)
	lyrics := strings.TrimSpace(meta.Lyrics)
	gender := strings.ToLower(strings.TrimSpace(meta.Gender))
	if gender != "" && gender != "female" && gender != "male" {
		return "", nil, errors.New("人声性别倾向（gender）仅支持 female 或 male")
	}

	var styles []string
	for _, raw := range meta.Styles {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		if !murekaAllowedStyles[s] {
			return "", nil, fmt.Errorf("不支持的音乐风格 %q，请从官方枚举值中选择", raw)
		}
		styles = append(styles, s)
	}

	var durationSec *int
	if meta.Duration != nil {
		if math.IsNaN(*meta.Duration) || math.IsInf(*meta.Duration, 0) || math.Trunc(*meta.Duration) != *meta.Duration || *meta.Duration < 120 || *meta.Duration > 300 {
			return "", nil, errors.New("目标时长（duration）须为 120～300 秒之间的整数")
		}
		d := int(*meta.Duration)
		durationSec = &d
	}

	var audioStartMs, audioEndMs *int
	if meta.AudioStart != nil {
		if math.IsNaN(*meta.AudioStart) || math.IsInf(*meta.AudioStart, 0) || math.Trunc(*meta.AudioStart) != *meta.AudioStart || *meta.AudioStart < 0 || *meta.AudioStart > math.MaxInt32 {
			return "", nil, errors.New("audio_start 须为 0～2147483647 之间的整数毫秒")
		}
		v := int(*meta.AudioStart)
		audioStartMs = &v
	}
	if meta.AudioEnd != nil {
		if math.IsNaN(*meta.AudioEnd) || math.IsInf(*meta.AudioEnd, 0) || math.Trunc(*meta.AudioEnd) != *meta.AudioEnd || *meta.AudioEnd <= 0 || *meta.AudioEnd > math.MaxInt32 {
			return "", nil, errors.New("audio_end 须为 1～2147483647 之间的整数毫秒")
		}
		v := int(*meta.AudioEnd)
		audioEndMs = &v
	}
	if audioStartMs != nil && audioEndMs != nil && *audioEndMs <= *audioStartMs {
		return "", nil, errors.New("audio_end 必须大于 audio_start")
	}

	var refAudioURL, refImageURL, refVideoURL string
	if len(meta.References) > 1 {
		return "", nil, errors.New("Mureka Music v9.5 单次仅支持传入 1 个参考素材（音频、图片或视频三选一）")
	}
	if len(meta.References) == 1 {
		ref := meta.References[0]
		readField := func(key string) (string, error) {
			raw, ok := ref[key]
			if !ok || string(raw) == "null" {
				return "", nil
			}
			var val string
			if err := common.Unmarshal(raw, &val); err != nil {
				return "", fmt.Errorf("参考素材字段 %s 必须是字符串 URL", key)
			}
			return strings.TrimSpace(val), nil
		}
		var err error
		if refAudioURL, err = readField("audio_url"); err != nil {
			return "", nil, err
		}
		if refImageURL, err = readField("image_url"); err != nil {
			return "", nil, err
		}
		if refVideoURL, err = readField("video_url"); err != nil {
			return "", nil, err
		}
		count := 0
		if refAudioURL != "" {
			count++
		}
		if refImageURL != "" {
			count++
		}
		if refVideoURL != "" {
			count++
		}
		if count != 1 {
			return "", nil, errors.New("参考素材须且仅须指定 audio_url、image_url 或 video_url 之一")
		}
		if refAudioURL != "" && !service.IsDirectMediaOrPrivateRefHTTPS(refAudioURL, "audio") {
			return "", nil, errors.New("参考音频须为公网 HTTPS 链接")
		}
		if refImageURL != "" && !service.IsDirectMediaOrPrivateRefHTTPS(refImageURL, "image") {
			return "", nil, errors.New("参考图片须为公网 HTTPS 链接")
		}
		if refVideoURL != "" && !service.IsDirectMediaOrPrivateRefHTTPS(refVideoURL, "video") {
			return "", nil, errors.New("参考视频须为公网 HTTPS 链接")
		}
	}

	payload := map[string]any{
		"model": murekaMusicV95Model,
		"n":     1,
	}

	switch {
	case refAudioURL != "":
		// 1. 歌曲混音 / 改词重唱
		if meta.IsInstrumental || gender != "" || len(styles) > 0 || durationSec != nil || audioStartMs != nil || audioEndMs != nil {
			return "", nil, errors.New("歌曲混音/改词模式不支持 is_instrumental、gender、styles、duration 或 audio_start/audio_end")
		}
		if prompt == "" {
			return "", nil, errors.New("歌曲混音/改词模式必须填写风格提示词（prompt），例如：华语抒情流行，温暖男声，木吉他伴奏")
		}
		if len([]rune(prompt)) > 1024 {
			return "", nil, errors.New("混音风格提示词（prompt）不能超过 1024 个字符")
		}
		if lyrics == "" {
			return "", nil, errors.New("歌曲混音/改词重唱模式必须填写新歌词（lyrics）。若使用旧版 BeefTV 客户端，请更新至最新版本后在「新歌词」栏填入完整歌词再提交")
		}
		if len([]rune(lyrics)) > 5000 {
			return "", nil, errors.New("歌词（lyrics）不能超过 5000 个字符")
		}
		payload["upload_audio_url"] = refAudioURL
		payload["prompt"] = prompt
		payload["lyrics"] = lyrics
		return wandMurekaRemixPath, payload, nil

	case refImageURL != "" || refVideoURL != "":
		// 2. 画面配乐
		if meta.IsInstrumental || lyrics != "" || gender != "" || len(styles) > 0 || durationSec != nil {
			return "", nil, errors.New("画面配乐模式不支持 lyrics、is_instrumental、gender、styles 或 duration")
		}
		if len([]rune(prompt)) > 1024 {
			return "", nil, errors.New("配乐风格提示词（prompt）不能超过 1024 个字符")
		}
		if refImageURL != "" {
			payload["image_url"] = refImageURL
		} else {
			payload["video_url"] = refVideoURL
		}
		if prompt != "" {
			payload["prompt"] = prompt
		}
		if audioStartMs != nil {
			payload["audio_start"] = *audioStartMs
		}
		if audioEndMs != nil {
			payload["audio_end"] = *audioEndMs
		}
		return wandMurekaSoundtrackPath, payload, nil

	case meta.IsInstrumental:
		// 3. 纯音乐
		if prompt == "" {
			return "", nil, errors.New("纯音乐模式必须填写风格提示词（prompt）")
		}
		if len([]rune(prompt)) > 1024 {
			return "", nil, errors.New("纯音乐提示词（prompt）不能超过 1024 个字符")
		}
		if lyrics != "" || gender != "" || len(styles) > 0 || audioStartMs != nil || audioEndMs != nil {
			return "", nil, errors.New("纯音乐模式不支持 lyrics、gender、styles 或 audio_start/audio_end")
		}
		payload["prompt"] = prompt
		if durationSec != nil {
			payload["duration"] = *durationSec
		}
		return wandMurekaInstrumentalPath, payload, nil

	case lyrics != "":
		// 4. 歌词生成歌曲
		if len([]rune(lyrics)) > 5000 {
			return "", nil, errors.New("歌词（lyrics）不能超过 5000 个字符")
		}
		if len([]rune(prompt)) > 1024 {
			return "", nil, errors.New("歌词生曲的风格提示词（prompt）不能超过 1024 个字符")
		}
		if len(styles) > 0 || audioStartMs != nil || audioEndMs != nil {
			return "", nil, errors.New("歌词生曲模式不支持 styles 或 audio_start/audio_end，请在 prompt 中描述曲风")
		}
		payload["lyrics"] = lyrics
		if prompt != "" {
			payload["prompt"] = prompt
		}
		if gender != "" {
			payload["gender"] = gender
		}
		if durationSec != nil {
			payload["duration"] = *durationSec
		}
		return wandMurekaGenerationPath, payload, nil

	default:
		// 5. 提示词生成歌曲（自动作词作曲演唱）
		if prompt == "" {
			return "", nil, errors.New("请填写音乐风格提示词（prompt）或歌词（lyrics）")
		}
		if len([]rune(prompt)) > 2000 {
			return "", nil, errors.New("提示词生曲的 prompt 不能超过 2000 个字符")
		}
		if gender != "" || audioStartMs != nil || audioEndMs != nil {
			return "", nil, errors.New("提示词生曲模式不支持 gender 或 audio_start/audio_end")
		}
		payload["prompt"] = prompt
		if len(styles) > 0 {
			payload["styles"] = styles
		}
		if durationSec != nil {
			payload["duration"] = *durationSec
		}
		return wandMurekaEasyGenerationPath, payload, nil
	}
}

type tokenHubMurekaChoice struct {
	URL      string `json:"url"`
	Duration int64  `json:"duration"`
}

type tokenHubMurekaResponse struct {
	ID            string                 `json:"id"`
	Model         string                 `json:"model"`
	Status        string                 `json:"status"`
	FailedReason  string                 `json:"failed_reason"`
	Watermarked   bool                   `json:"watermarked"`
	Choices       []tokenHubMurekaChoice `json:"choices"`
	TokenHubUsage struct {
		TotalTokens int `json:"total_tokens"`
	} `json:"tokenhub_usage"`
	Code    int64                  `json:"code"`
	Message string                 `json:"message"`
	Error   *tokenHubUpstreamError `json:"error"`
}

func isMurekaInternalOrRateLimitError(code int64, errCode, message string) bool {
	if code == 429005 || code == 504001 || code == 55001309 || (code >= 500 && code < 600) || (code >= 500000 && code < 600000) {
		return true
	}
	ec := strings.ToLower(strings.TrimSpace(errCode))
	if ec == "429005" || ec == "504001" || ec == "55001309" || strings.HasPrefix(ec, "5") {
		return true
	}
	msg := strings.ToLower(strings.TrimSpace(message))
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "rate limit") || strings.Contains(msg, "too many requests") || strings.Contains(msg, "internal server error") || strings.Contains(msg, "internal error")
}

func parseTokenHubMurekaAudioResponse(raw []byte) (audioURL string, totalTokens int, failedMsg string, rejected bool, err error) {
	var parsed tokenHubMurekaResponse
	if uErr := common.Unmarshal(raw, &parsed); uErr != nil {
		return "", 0, "", false, fmt.Errorf("failed to decode TokenHub Mureka response: %w", uErr)
	}
	status := strings.ToLower(strings.TrimSpace(parsed.Status))
	hasChoice := len(parsed.Choices) > 0 && strings.TrimSpace(parsed.Choices[0].URL) != ""
	hasUsage := parsed.TokenHubUsage.TotalTokens > 0

	// Never treat an output-bearing or usage-bearing response as a confirmed rejection/refund.
	if status == "succeeded" || hasChoice || hasUsage {
		if !hasChoice {
			return "", parsed.TokenHubUsage.TotalTokens, "", false, errors.New("TokenHub Mureka response contains no audio URL")
		}
		return strings.TrimSpace(parsed.Choices[0].URL), parsed.TokenHubUsage.TotalTokens, "", false, nil
	}

	if parsed.Error.isSet() || parsed.Code != 0 {
		errCode := ""
		errMsg := parsed.Message
		if parsed.Error != nil {
			errCode = parsed.Error.Code
			if strings.TrimSpace(parsed.Error.Message) != "" {
				errMsg = parsed.Error.Message
			}
		}
		msg := describeManagedAudioUpstreamRejection(tokenHubAudioResponse{
			Code:    parsed.Code,
			Message: parsed.Message,
			Error:   parsed.Error,
		})
		isUncertain := isMurekaInternalOrRateLimitError(parsed.Code, errCode, errMsg)
		return "", 0, msg, !isUncertain, nil
	}
	switch status {
	case "failed", "cancelled":
		reason := strings.TrimSpace(parsed.FailedReason)
		if reason == "" {
			return "", 0, "音乐生成未成功，请调整提示词或歌词后重试", true, nil
		}
		msg := describeManagedAudioUpstreamRejection(tokenHubAudioResponse{Message: reason})
		isUncertain := isMurekaInternalOrRateLimitError(0, "", reason)
		return "", 0, msg, !isUncertain, nil
	case "timeouted":
		return "", 0, "上游音乐生成超时，结果暂未确认，请稍后查询任务状态", false, nil
	default:
		return "", 0, "", false, fmt.Errorf("TokenHub Mureka task did not complete: %s", parsed.Status)
	}
}
