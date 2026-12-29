package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const maxSeedAudioSubtitleBytes int64 = 512 << 10

type SeedAudioFile struct {
	URL         string   `json:"url,omitempty"`
	ContentType string   `json:"content_type,omitempty"`
	FileName    string   `json:"file_name,omitempty"`
	FileSize    int64    `json:"file_size,omitempty"`
	Duration    *float64 `json:"duration,omitempty"`
	Channels    *int     `json:"channels,omitempty"`
	SampleRate  *int     `json:"sample_rate,omitempty"`
	Width       *int     `json:"width,omitempty"`
	Height      *int     `json:"height,omitempty"`
	FPS         *float64 `json:"fps,omitempty"`
}

type SeedAudioStem struct {
	Audio       *SeedAudioFile `json:"audio,omitempty"`
	Type        string         `json:"type,omitempty"`
	Description string         `json:"description,omitempty"`
}

// SeedAudioOutputEnvelope is stored in task.Data once BytePlus/Ark finishes.
// Note: field name "output_video" (never top-level "video") deliberately avoids
// RedactVideoResponseBody stripping signed TOS query parameters before COS transfer.
type SeedAudioOutputEnvelope struct {
	RequestID       string          `json:"request_id"`
	UpstreamID      string          `json:"upstream_id,omitempty"`
	Status          string          `json:"status"`
	Operation       string          `json:"operation,omitempty"`
	TargetLanguage  string          `json:"target_language,omitempty"`
	OutputFormat    string          `json:"output_format,omitempty"`
	UsageDurationMs int64           `json:"usage_duration_ms,omitempty"`
	FinalDurationMs int64           `json:"final_duration_ms,omitempty"`
	Error           string          `json:"error,omitempty"`
	Audio           *SeedAudioFile  `json:"audio,omitempty"`
	Stems           []SeedAudioStem `json:"stems,omitempty"`
	OutputVideo     *SeedAudioFile  `json:"output_video,omitempty"`
	Subtitles       *SeedAudioFile  `json:"subtitles,omitempty"`
	SourceSubtitles *SeedAudioFile  `json:"source_subtitles,omitempty"`
}

func seedAudioDerivedObjectKey(primaryKey string, index int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:seed-audio-artifact:%d", primaryKey, index)))
	return common.COSPrimaryVideoPrefix + hex.EncodeToString(sum[:16])
}

func seedAudioFileMetadata(file *SeedAudioFile, extra map[string]any) map[string]any {
	meta := map[string]any{}
	for k, v := range extra {
		if v != nil && v != "" {
			meta[k] = v
		}
	}
	if file != nil {
		if file.Duration != nil && *file.Duration > 0 {
			meta["duration"] = *file.Duration
		}
		if file.SampleRate != nil && *file.SampleRate > 0 {
			meta["sample_rate"] = *file.SampleRate
		}
		if file.Channels != nil && *file.Channels > 0 {
			meta["channels"] = *file.Channels
		}
		if strings.TrimSpace(file.ContentType) != "" {
			meta["content_type"] = strings.TrimSpace(file.ContentType)
		}
		if file.Width != nil && *file.Width > 0 {
			meta["width"] = *file.Width
		}
		if file.Height != nil && *file.Height > 0 {
			meta["height"] = *file.Height
		}
		if file.FPS != nil && *file.FPS > 0 {
			meta["fps"] = *file.FPS
		}
	}
	if len(meta) == 0 {
		return nil
	}
	return meta
}

func seedAudioEnvelopeFromTask(task *model.Task) (*SeedAudioOutputEnvelope, error) {
	if task == nil || len(task.Data) == 0 {
		return nil, errors.New("missing Seed Audio 1.5 task data")
	}
	var env SeedAudioOutputEnvelope
	if err := common.Unmarshal(task.Data, &env); err != nil {
		return nil, err
	}
	if env.Audio == nil && env.OutputVideo == nil && len(env.Stems) == 0 {
		return nil, errors.New("Seed Audio 1.5 task data has no media outputs")
	}
	return &env, nil
}

func seedAudioArtifactsFromEnvelope(env *SeedAudioOutputEnvelope, primaryKey string) ([]model.ManagedTaskArtifact, error) {
	if env == nil {
		return nil, errors.New("missing Seed Audio 1.5 output envelope")
	}
	var out []model.ManagedTaskArtifact
	switch {
	case len(env.Stems) > 0:
		for i, stem := range env.Stems {
			if stem.Audio == nil || strings.TrimSpace(stem.Audio.URL) == "" {
				return nil, fmt.Errorf("stem %d is missing audio URL", i)
			}
			key := primaryKey
			if i > 0 {
				key = seedAudioDerivedObjectKey(primaryKey, i)
			}
			out = append(out, model.ManagedTaskArtifact{
				Kind:        "audio",
				ObjectKey:   key,
				SourceURL:   strings.TrimSpace(stem.Audio.URL),
				ContentType: strings.TrimSpace(stem.Audio.ContentType),
				Metadata: seedAudioFileMetadata(stem.Audio, map[string]any{
					"stem_type":   strings.TrimSpace(stem.Type),
					"description": strings.TrimSpace(stem.Description),
				}),
			})
		}
	case env.OutputVideo != nil && strings.TrimSpace(env.OutputVideo.URL) != "":
		out = append(out, model.ManagedTaskArtifact{
			Kind:        "video",
			ObjectKey:   primaryKey,
			SourceURL:   strings.TrimSpace(env.OutputVideo.URL),
			ContentType: strings.TrimSpace(env.OutputVideo.ContentType),
			Metadata:    seedAudioFileMetadata(env.OutputVideo, map[string]any{"role": "translated_video"}),
		})
		if env.Audio != nil && strings.TrimSpace(env.Audio.URL) != "" {
			out = append(out, model.ManagedTaskArtifact{
				Kind:        "audio",
				ObjectKey:   seedAudioDerivedObjectKey(primaryKey, 1),
				SourceURL:   strings.TrimSpace(env.Audio.URL),
				ContentType: strings.TrimSpace(env.Audio.ContentType),
				Metadata:    seedAudioFileMetadata(env.Audio, map[string]any{"role": "dubbed_audio"}),
			})
		}
	case env.Audio != nil && strings.TrimSpace(env.Audio.URL) != "":
		out = append(out, model.ManagedTaskArtifact{
			Kind:        "audio",
			ObjectKey:   primaryKey,
			SourceURL:   strings.TrimSpace(env.Audio.URL),
			ContentType: strings.TrimSpace(env.Audio.ContentType),
			Metadata:    seedAudioFileMetadata(env.Audio, nil),
		})
	default:
		return nil, errors.New("Seed Audio 1.5 output contains no media files")
	}
	return out, nil
}

func isAllowedArkSubtitleHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return strings.HasSuffix(h, ".volces.com") ||
		strings.HasSuffix(h, ".bytepluses.com") ||
		strings.HasSuffix(h, ".byteplusapi.com") ||
		strings.HasSuffix(h, ".volcvideo.com")
}

func downloadSeedAudioSubtitleText(ctx context.Context, task *model.Task, rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", nil
	}
	if task != nil && !safeFalUpscaleTransferSource(task, rawURL) {
		return "", errors.New("subtitle URL is not an allowed transfer source")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" {
		return "", errors.New("invalid subtitle URL")
	}
	if !isAllowedArkSubtitleHost(parsed.Hostname()) {
		return "", errors.New("subtitle download requires an official BytePlus/Ark storage host")
	}
	safeTarget := parsed.Hostname() + parsed.Path
	protection, err := common.NewSSRFProtection(false, false, false, nil, nil, []string{"443"}, true)
	if err != nil {
		return "", errors.New("subtitle download policy unavailable")
	}
	if err := validateReferenceAudioURL(rawURL, protection); err != nil {
		return "", fmt.Errorf("subtitle URL validation failed for %s", safeTarget)
	}
	dlCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	client, err := newProtectedDownloadClient(protection)
	if err != nil {
		return "", errors.New("subtitle download client unavailable")
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("subtitle request init failed for %s", safeTarget)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("subtitle download failed for %s", safeTarget)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("subtitle download returned HTTP %d for %s", resp.StatusCode, safeTarget)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSeedAudioSubtitleBytes+1))
	if err != nil {
		return "", fmt.Errorf("subtitle read failed for %s", safeTarget)
	}
	if int64(len(data)) > maxSeedAudioSubtitleBytes {
		return "", errors.New("subtitle file exceeds size limit")
	}
	if !utf8.Valid(data) {
		return "", errors.New("subtitle file is not valid UTF-8")
	}
	return strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff")), nil
}

func scrubSeedAudioEnvelopeURLs(env *SeedAudioOutputEnvelope) []byte {
	if env == nil {
		return nil
	}
	clean := SeedAudioOutputEnvelope{
		RequestID:       env.RequestID,
		UpstreamID:      env.UpstreamID,
		Status:          env.Status,
		Operation:       env.Operation,
		TargetLanguage:  env.TargetLanguage,
		OutputFormat:    env.OutputFormat,
		UsageDurationMs: env.UsageDurationMs,
		FinalDurationMs: env.FinalDurationMs,
	}
	data, _ := common.Marshal(clean)
	return data
}

func transferSeedAudioJob(ctx context.Context, task *model.Task, job *model.VideoDelivery) (int64, error) {
	if !common.IsCOSPrimaryVideoKey(job.ObjectKey) || cosVideoStore == nil {
		return 0, errors.New("Seed Audio 1.5 cloud transfer unavailable")
	}
	ctx, cancel := context.WithDeadline(ctx, time.Unix(job.Deadline, 0))
	defer cancel()

	env, err := seedAudioEnvelopeFromTask(task)
	if err != nil {
		return 0, err
	}
	artifacts, err := seedAudioArtifactsFromEnvelope(env, job.ObjectKey)
	if err != nil {
		return 0, err
	}

	var totalBytes int64
	for i := range artifacts {
		art := &artifacts[i]
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if !safeFalUpscaleTransferSource(task, art.SourceURL) {
			return 0, errors.New("Seed Audio 1.5 cloud source unavailable")
		}
		subJob := *job
		subJob.ObjectKey = art.ObjectKey
		subJob.SourceURL = art.SourceURL
		var size int64
		if art.Kind == "video" {
			size, err = cosVideoStore.TransferVideo(ctx, &subJob)
		} else {
			size, err = cosVideoStore.TransferAudio(ctx, &subJob)
		}
		if err != nil {
			return 0, err
		}
		art.Bytes = size
		// Clear internal upstream URL once persisted to owned COS storage.
		art.SourceURL = ""
		totalBytes += size
	}

	var subtitles *model.ManagedTaskSubtitles
	if (env.Subtitles != nil && strings.TrimSpace(env.Subtitles.URL) != "") || (env.SourceSubtitles != nil && strings.TrimSpace(env.SourceSubtitles.URL) != "") {
		sub := &model.ManagedTaskSubtitles{
			Format:     "srt",
			TargetLang: strings.TrimSpace(env.TargetLanguage),
		}
		if env.Subtitles != nil && strings.TrimSpace(env.Subtitles.URL) != "" {
			text, sErr := downloadSeedAudioSubtitleText(ctx, task, env.Subtitles.URL)
			if sErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf("seed audio task %d translated subtitle fetch failed: %v", task.ID, sErr))
				return 0, sErr
			}
			sub.TranslatedText = text
		}
		if env.SourceSubtitles != nil && strings.TrimSpace(env.SourceSubtitles.URL) != "" {
			text, sErr := downloadSeedAudioSubtitleText(ctx, task, env.SourceSubtitles.URL)
			if sErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf("seed audio task %d source subtitle fetch failed: %v", task.ID, sErr))
				return 0, sErr
			}
			sub.OriginText = text
		}
		if sub.OriginText != "" || sub.TranslatedText != "" {
			subtitles = sub
		}
	}

	// Keep task.Data intact until CompleteVideoDelivery commits so a retry
	// after a transient CompleteVideoDelivery failure never loses source URLs.
	if err := persistSeedAudioArtifacts(task.ID, artifacts, subtitles, nil); err != nil {
		return 0, err
	}
	return totalBytes, nil
}

func scrubSeedAudioTaskData(taskID int64) {
	if model.DB == nil || taskID <= 0 {
		return
	}
	_ = withVideoDeliveryFinishContext(func(finishCtx context.Context) error {
		return model.DB.WithContext(finishCtx).Transaction(func(tx *gorm.DB) error {
			var current model.Task
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "platform", "data").First(&current, taskID).Error; err != nil {
				return err
			}
			if current.Platform != constant.TaskPlatformArkSeedAudio || len(current.Data) == 0 {
				return nil
			}
			var env SeedAudioOutputEnvelope
			if common.Unmarshal(current.Data, &env) != nil {
				return nil
			}
			if env.Audio == nil && env.OutputVideo == nil && len(env.Stems) == 0 && env.Subtitles == nil && env.SourceSubtitles == nil {
				return nil
			}
			return tx.Model(&model.Task{}).Where("id = ?", taskID).Update("data", scrubSeedAudioEnvelopeURLs(&env)).Error
		})
	})
}

func persistSeedAudioArtifacts(taskID int64, artifacts []model.ManagedTaskArtifact, subtitles *model.ManagedTaskSubtitles, scrubbedData []byte) error {
	if model.DB == nil || taskID <= 0 {
		return nil
	}
	return withVideoDeliveryFinishContext(func(finishCtx context.Context) error {
		return model.DB.WithContext(finishCtx).Transaction(func(tx *gorm.DB) error {
			var current model.Task
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, taskID).Error; err != nil {
				return err
			}
			if current.Status != model.TaskStatusSuccess || current.Properties.Deleted {
				return nil
			}
			current.PrivateData.ResultArtifacts = artifacts
			if subtitles != nil {
				current.PrivateData.Subtitles = subtitles
			}
			updates := map[string]any{"private_data": current.PrivateData}
			if len(scrubbedData) > 0 {
				updates["data"] = scrubbedData
			}
			return tx.Model(&model.Task{}).Where("id = ?", taskID).Updates(updates).Error
		})
	})
}

func deleteSeedAudioExtraObjects(ctx context.Context, taskID int64, primaryKey string) error {
	if model.DB == nil || cosVideoStore == nil || taskID <= 0 {
		return nil
	}
	var task model.Task
	if err := model.DB.WithContext(ctx).Select("id", "platform", "properties", "private_data").First(&task, taskID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if task.Platform != constant.TaskPlatformArkSeedAudio {
		return nil
	}
	scrubSeedAudioTaskData(taskID)
	keys := map[string]struct{}{}
	for _, art := range task.PrivateData.ResultArtifacts {
		if art.ObjectKey != "" && art.ObjectKey != primaryKey {
			keys[art.ObjectKey] = struct{}{}
		}
	}
	if len(keys) == 0 && primaryKey != "" {
		if spec, ok := ratio_setting.SeedAudioForModel(task.Properties.OriginModelName); ok && spec.MaxOutputs > 1 {
			for i := 1; i < spec.MaxOutputs; i++ {
				keys[seedAudioDerivedObjectKey(primaryKey, i)] = struct{}{}
			}
		}
	}
	var firstErr error
	for key := range keys {
		if err := cosVideoStore.Delete(ctx, key); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// projectSeedAudioOutputs signs every persisted COS artifact for a completed
// Seed Audio 1.5 task and returns the projected outputs plus optional subtitle metadata.
func projectSeedAudioOutputs(ctx context.Context, task *model.Task) ([]dto.MediaTaskOutput, map[string]json.RawMessage, error) {
	if task == nil || task.PrivateData.ResultObjectKey == "" {
		return nil, nil, errors.New("owned Seed Audio 1.5 output pending")
	}
	artifacts := task.PrivateData.ResultArtifacts
	if len(artifacts) == 0 {
		kind := "audio"
		if task.Action == "video_translation" {
			kind = "video"
		}
		artifacts = []model.ManagedTaskArtifact{{Kind: kind, ObjectKey: task.PrivateData.ResultObjectKey}}
	}
	outputs := make([]dto.MediaTaskOutput, 0, len(artifacts))
	for _, art := range artifacts {
		var signed string
		var err error
		if art.Kind == "video" {
			signed, err = managedVideoTaskURL(ctx, art.ObjectKey)
		} else {
			signed, err = managedAudioTaskURL(ctx, art.ObjectKey)
		}
		if err != nil {
			return nil, nil, err
		}
		var meta map[string]json.RawMessage
		if len(art.Metadata) > 0 {
			meta = make(map[string]json.RawMessage, len(art.Metadata))
			for k, v := range art.Metadata {
				if encoded, mErr := common.Marshal(v); mErr == nil {
					meta[k] = encoded
				}
			}
		}
		outputs = append(outputs, dto.MediaTaskOutput{
			Kind:     art.Kind,
			URL:      signed,
			Metadata: meta,
		})
	}
	var taskMeta map[string]json.RawMessage
	if sub := task.PrivateData.Subtitles; sub != nil && (sub.OriginText != "" || sub.TranslatedText != "") {
		payload := map[string]string{"format": sub.Format}
		if payload["format"] == "" {
			payload["format"] = "srt"
		}
		if sub.OriginText != "" {
			payload["origin_text"] = sub.OriginText
		}
		if sub.TranslatedText != "" {
			payload["translated_text"] = sub.TranslatedText
		}
		if sub.TargetLang != "" {
			payload["target_lang"] = sub.TargetLang
		}
		if encoded, mErr := common.Marshal(payload); mErr == nil {
			taskMeta = map[string]json.RawMessage{"subtitles": encoded}
		}
	}
	return outputs, taskMeta, nil
}

func isArkSeedAudioTask(task *model.Task) bool {
	if task == nil || task.Platform != constant.TaskPlatformArkSeedAudio {
		return false
	}
	bc := task.PrivateData.BillingContext
	return bc != nil && bc.VideoSecondBilling != nil && bc.VideoSecondBilling["billing_mode"] == ratio_setting.ArkSeedAudioBillingMode
}

func arkSeedAudioFinalQuota(task *model.Task, result *relaycommon.TaskInfo) (int, error) {
	if !isArkSeedAudioTask(task) || result == nil || result.TaskID != task.GetUpstreamTaskID() {
		return 0, fmt.Errorf("Seed Audio 1.5 task is missing its billing snapshot or identity")
	}
	bc := task.PrivateData.BillingContext
	if bc.BillingCurrency != "CNY" && bc.BillingCurrency != "USD" {
		return 0, fmt.Errorf("Seed Audio 1.5 billing requires a CNY or USD wallet snapshot")
	}
	billing := bc.VideoSecondBilling
	rateKey := "rate_cny_per_minute"
	priceKey := "output_price_cny"
	if bc.BillingCurrency == "USD" {
		rateKey = "rate_usd_per_minute"
		priceKey = "output_price_usd"
	}
	ratePerMin, _ := billing[rateKey].(float64)
	seconds := result.BillableSeconds
	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return 0, fmt.Errorf("Seed Audio 1.5 completion is missing billable duration")
	}
	amount, err := ratio_setting.SeedAudioSellCNY(ratePerMin, seconds)
	if err != nil {
		return 0, err
	}
	quota := amount * common.QuotaPerUnit
	if math.IsNaN(quota) || math.IsInf(quota, 0) || quota > float64(math.MaxInt) {
		return 0, fmt.Errorf("Seed Audio 1.5 settlement exceeds quota limits")
	}
	settled := common.QuotaFromFloat(quota)
	if settled < 1 {
		settled = 1
	}
	billing["output_seconds"] = seconds
	billing[priceKey] = amount
	return settled, nil
}

var arkRequestIDPattern = regexp.MustCompile(`(?is)\s*request[\s_-]*id\s*[:=]\s*.*$`)

// DescribeArkSeedAudioError maps BytePlus/Volcengine Ark Seed Audio 1.5 API
// error envelopes into clean, caller-safe Chinese messages without leaking
// upstream request IDs or internal model names.
func DescribeArkSeedAudioError(statusCode int, body []byte) string {
	var parsed struct {
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	code, msg := "", ""
	if common.Unmarshal(body, &parsed) == nil && parsed.Error != nil {
		code = strings.TrimSpace(parsed.Error.Code)
		msg = strings.TrimSpace(arkRequestIDPattern.ReplaceAllString(strings.TrimSpace(parsed.Error.Message), ""))
	}
	lower := strings.ToLower(code + " " + msg)
	switch {
	case statusCode == http.StatusTooManyRequests || strings.Contains(lower, "ratelimit") || strings.Contains(lower, "concurrency") || strings.Contains(lower, "too many requests"):
		return "音频生成当前并发较高，请稍后重试"
	case strings.Contains(lower, "copyright"):
		return "输入或生成内容可能涉及版权限制，请更换参考素材或调整内容后重试"
	case strings.Contains(lower, "sensitive") || strings.Contains(lower, "moderation") || strings.Contains(lower, "safety") || strings.Contains(lower, "policy"):
		return "内容未通过安全审核，请调整提示词或参考素材后重试"
	case strings.Contains(lower, "referenceaudiobindingmismatch") || strings.Contains(lower, "does not refer to all of the uploaded reference audio"):
		return "提示词未引用全部上传的参考音频，请在提示词中用 @音频1、@音频2 等标明每段参考音频用途，或移除未使用的参考音频后重试"
	case strings.Contains(lower, "speechcontentnotspecifiedbyprompt") || strings.Contains(lower, "speech content") || strings.Contains(lower, "readabletext") || strings.Contains(lower, "no readable text") || strings.Contains(lower, "dialogue"):
		return "提示词中缺少完整的朗读台词，请在提示词中写明要说出的具体文本后重试"
	case strings.Contains(lower, "duration"):
		return "输入音视频时长超出要求（参考音频 2–30 秒、分轨音频 2–360 秒、视频 4–360 秒），请调整后重试"
	case strings.Contains(lower, "download"):
		return "参考素材下载超时或不可访问，请重新上传素材后重试"
	case strings.Contains(lower, "subtitle") || strings.Contains(lower, "srt"):
		return "外部 SRT 字幕格式或时间轴不符合要求（需 UTF-8 编码、顺序不重叠、单句 ≤15 秒），请检查后重试"
	case strings.Contains(lower, "valid audio stream") || strings.Contains(lower, "no audio stream"):
		return "输入视频不包含有效音轨，无法进行音视频译配，请更换带声音的视频后重试"
	case strings.Contains(lower, "no speech was detected") || strings.Contains(lower, "audible speech track"):
		return "输入音视频中未检测到清晰人声，请更换包含说话人声的素材后重试"
	case strings.Contains(lower, "does not support content generation"):
		return "当前接口参数或模型配置与所选音频操作不匹配，请稍后重试"
	case strings.Contains(lower, "could not be read") || strings.Contains(lower, "decoded") || strings.Contains(lower, "supported format"):
		return "输入音视频无法读取或解码，请确认文件未损坏且为受支持格式（音频 MP3/WAV、视频 MP4/MOV）后重试"
	case strings.Contains(lower, "resolution") || strings.Contains(lower, "pixel") || strings.Contains(lower, "aspect ratio") || strings.Contains(lower, "fps"):
		return "输入视频或图片规格超出要求（视频 360p–1080p、12–60 fps、宽高比 0.4–2.5），请调整后重试"
	}
	if statusCode >= 400 && statusCode < 500 {
		return "音频生成参数不符合要求，请检查输入素材和设置后重试"
	}
	return "音频生成服务暂时不可用，请稍后重试"
}
