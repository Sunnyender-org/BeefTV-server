package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

const (
	externalAPIRateWindowMs        int64 = 60_000
	externalAPIRateRedisTTLMs      int64 = 130_000
	externalAPIRateMemoryIdleTTL         = 5 * time.Minute
	externalAPIRateRedisKeyPrefix        = "extapi:rate:user:"
	externalAPIMaxFormProbeBytes   int64 = 4 << 20
	externalAPIMaxMultipartField         = 4096
	externalAPIMidjourneyGridUnits       = 4
)

type externalAPIRateBlockedKind int

const (
	externalAPIRateAllowed externalAPIRateBlockedKind = iota
	externalAPIRateBlockedIPM
	externalAPIRateBlockedRPM
)

type externalAPIRateResult struct {
	Blocked      externalAPIRateBlockedKind
	RetryAfterMs int64
	Oversized    bool
}

type externalAPIRateStore interface {
	CheckAndConsume(ctx context.Context, userKey string, imageCost, ipmLimit, rpmLimit int) (externalAPIRateResult, error)
}

// Single-key atomic 2-window sliding counter across both IPM and RPM.
// Uses Redis server TIME (unless ARGV[1] > 0 test clock override) and monotonic
// bucket clamping so clock skew / NTP step backward can never wipe active counters.
// Uses exact integer arithmetic: prev*(W-e) + (curr+cost)*W <= limit*W.
// If either IPM or RPM would exceed its cap, neither counter is mutated.
var redisExternalAPIRateScript = redis.NewScript(`
local now_ms = tonumber(ARGV[1])
if not now_ms or now_ms <= 0 then
  local t = redis.call('TIME')
  now_ms = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
end
local window_ms = tonumber(ARGV[2])
local ttl_ms = tonumber(ARGV[3])
local img_cost = tonumber(ARGV[4])
local ipm_limit = tonumber(ARGV[5])
local rpm_limit = tonumber(ARGV[6])

local bucket = math.floor(now_ms / window_ms)
local elapsed = now_ms - bucket * window_ms
local rem = window_ms - elapsed

local vals = redis.call('HMGET', KEYS[1], 'ipm_b', 'ipm_c', 'ipm_p', 'rpm_b', 'rpm_c', 'rpm_p')
local ipm_b = tonumber(vals[1])
local rpm_b = tonumber(vals[4])

-- Monotonic guard: never step backward across a minute boundary on clock skew.
if ipm_b and ipm_b > bucket then
  bucket = ipm_b
  elapsed = 0
  rem = window_ms
end
if rpm_b and rpm_b > bucket then
  bucket = rpm_b
  elapsed = 0
  rem = window_ms
end

local function advance(b, c_raw, p_raw)
  local c = tonumber(c_raw) or 0
  local p = tonumber(p_raw) or 0
  if b == bucket then
    return c, p
  elseif b == bucket - 1 then
    return 0, c
  else
    return 0, 0
  end
end

local function retry_ms(curr, prev, cost, limit)
  if cost > limit then
    return window_ms, 1
  end
  if curr + cost > limit then
    if curr <= 0 then
      return math.max(1000, rem), 0
    end
    local next_headroom = (limit - cost) * window_ms
    local next_max_rem = math.floor(next_headroom / curr)
    local next_elapsed = window_ms - next_max_rem
    local wait = rem + next_elapsed
    if wait < 1000 then wait = 1000 end
    if wait > 2 * window_ms then wait = 2 * window_ms end
    return wait, 0
  end
  if prev <= 0 then
    return 1000, 0
  end
  local headroom = (limit - curr - cost) * window_ms
  local max_rem = math.floor(headroom / prev)
  local wait = rem - max_rem
  if wait < 1000 then wait = 1000 end
  if wait > window_ms then wait = window_ms end
  return wait, 0
end

local ipm_c, ipm_p = advance(ipm_b, vals[2], vals[3])
local rpm_c, rpm_p = advance(rpm_b, vals[5], vals[6])

if ipm_limit > 0 and img_cost > 0 then
  if ipm_p * rem + (ipm_c + img_cost) * window_ms > ipm_limit * window_ms then
    local wait, oversized = retry_ms(ipm_c, ipm_p, img_cost, ipm_limit)
    return {1, wait, oversized}
  end
end

if rpm_limit > 0 then
  if rpm_p * rem + (rpm_c + 1) * window_ms > rpm_limit * window_ms then
    local wait, oversized = retry_ms(rpm_c, rpm_p, 1, rpm_limit)
    return {2, wait, oversized}
  end
end

if ipm_limit > 0 and img_cost > 0 then
  ipm_c = ipm_c + img_cost
end
if rpm_limit > 0 then
  rpm_c = rpm_c + 1
end

redis.call('HSET', KEYS[1],
  'ipm_b', bucket, 'ipm_c', ipm_c, 'ipm_p', ipm_p,
  'rpm_b', bucket, 'rpm_c', rpm_c, 'rpm_p', rpm_p
)
redis.call('PEXPIRE', KEYS[1], ttl_ms)
return {0, 0, 0}
`)

type redisExternalAPIRateStore struct {
	client *redis.Client
	// now is nil in production so the Lua script uses Redis server TIME.
	// Tests may set now for deterministic sliding-window assertions.
	now func() time.Time
}

func (s *redisExternalAPIRateStore) CheckAndConsume(ctx context.Context, userKey string, imageCost, ipmLimit, rpmLimit int) (externalAPIRateResult, error) {
	var nowOverrideMs int64
	if s.now != nil {
		nowOverrideMs = s.now().UnixMilli()
	}
	raw, err := redisExternalAPIRateScript.Run(
		ctx,
		s.client,
		[]string{externalAPIRateRedisKeyPrefix + userKey},
		nowOverrideMs,
		externalAPIRateWindowMs,
		externalAPIRateRedisTTLMs,
		imageCost,
		ipmLimit,
		rpmLimit,
	).Slice()
	if err != nil {
		return externalAPIRateResult{}, err
	}
	if len(raw) < 3 {
		return externalAPIRateResult{}, fmt.Errorf("unexpected redis external api rate script result length: %d", len(raw))
	}
	blocked, _ := raw[0].(int64)
	retryMs, _ := raw[1].(int64)
	oversized, _ := raw[2].(int64)
	return externalAPIRateResult{
		Blocked:      externalAPIRateBlockedKind(blocked),
		RetryAfterMs: retryMs,
		Oversized:    oversized != 0,
	}, nil
}

type memoryExternalAPIRateEntry struct {
	ipmBucket int64
	ipmCurr   int64
	ipmPrev   int64
	rpmBucket int64
	rpmCurr   int64
	rpmPrev   int64
	updatedAt time.Time
}

type memoryExternalAPIRateStore struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]*memoryExternalAPIRateEntry
	sweptAt time.Time
}

func newMemoryExternalAPIRateStore() *memoryExternalAPIRateStore {
	return &memoryExternalAPIRateStore{
		now:     time.Now,
		entries: make(map[string]*memoryExternalAPIRateEntry),
	}
}

func advanceSlidingWindow(prevBucket, prevCurr, prevPrev, curBucket int64) (int64, int64) {
	switch prevBucket {
	case curBucket:
		return prevCurr, prevPrev
	case curBucket - 1:
		return 0, prevCurr
	default:
		return 0, 0
	}
}

func slidingWindowRetryMs(curr, prev, cost, limit, rem int64) (int64, bool) {
	if cost > limit {
		return externalAPIRateWindowMs, true
	}
	if curr+cost > limit {
		if curr <= 0 {
			if rem < 1000 {
				return 1000, false
			}
			return rem, false
		}
		nextHeadroom := (limit - cost) * externalAPIRateWindowMs
		nextMaxRem := nextHeadroom / curr
		nextElapsed := externalAPIRateWindowMs - nextMaxRem
		wait := rem + nextElapsed
		if wait < 1000 {
			wait = 1000
		}
		if wait > 2*externalAPIRateWindowMs {
			wait = 2 * externalAPIRateWindowMs
		}
		return wait, false
	}
	if prev <= 0 {
		return 1000, false
	}
	headroom := (limit - curr - cost) * externalAPIRateWindowMs
	maxRem := headroom / prev
	wait := rem - maxRem
	if wait < 1000 {
		wait = 1000
	}
	if wait > externalAPIRateWindowMs {
		wait = externalAPIRateWindowMs
	}
	return wait, false
}

func (s *memoryExternalAPIRateStore) CheckAndConsume(_ context.Context, userKey string, imageCost, ipmLimit, rpmLimit int) (externalAPIRateResult, error) {
	now := s.now()
	nowMs := now.UnixMilli()
	bucket := nowMs / externalAPIRateWindowMs
	elapsed := nowMs - bucket*externalAPIRateWindowMs
	rem := externalAPIRateWindowMs - elapsed

	s.mu.Lock()
	defer s.mu.Unlock()

	if now.Sub(s.sweptAt) >= externalAPIRateMemoryIdleTTL {
		for k, entry := range s.entries {
			if now.Sub(entry.updatedAt) >= externalAPIRateMemoryIdleTTL {
				delete(s.entries, k)
			}
		}
		s.sweptAt = now
	}

	entry := s.entries[userKey]
	if entry == nil {
		entry = &memoryExternalAPIRateEntry{}
		s.entries[userKey] = entry
	}
	if entry.ipmBucket > bucket {
		bucket = entry.ipmBucket
		rem = externalAPIRateWindowMs
	}
	if entry.rpmBucket > bucket {
		bucket = entry.rpmBucket
		rem = externalAPIRateWindowMs
	}
	ipmCurr, ipmPrev := advanceSlidingWindow(entry.ipmBucket, entry.ipmCurr, entry.ipmPrev, bucket)
	rpmCurr, rpmPrev := advanceSlidingWindow(entry.rpmBucket, entry.rpmCurr, entry.rpmPrev, bucket)

	if ipmLimit > 0 && imageCost > 0 {
		cost64 := int64(imageCost)
		limit64 := int64(ipmLimit)
		if ipmPrev*rem+(ipmCurr+cost64)*externalAPIRateWindowMs > limit64*externalAPIRateWindowMs {
			wait, oversized := slidingWindowRetryMs(ipmCurr, ipmPrev, cost64, limit64, rem)
			return externalAPIRateResult{
				Blocked:      externalAPIRateBlockedIPM,
				RetryAfterMs: wait,
				Oversized:    oversized,
			}, nil
		}
	}
	if rpmLimit > 0 {
		limit64 := int64(rpmLimit)
		if rpmPrev*rem+(rpmCurr+1)*externalAPIRateWindowMs > limit64*externalAPIRateWindowMs {
			wait, oversized := slidingWindowRetryMs(rpmCurr, rpmPrev, 1, limit64, rem)
			return externalAPIRateResult{
				Blocked:      externalAPIRateBlockedRPM,
				RetryAfterMs: wait,
				Oversized:    oversized,
			}, nil
		}
	}

	if ipmLimit > 0 && imageCost > 0 {
		ipmCurr += int64(imageCost)
	}
	if rpmLimit > 0 {
		rpmCurr++
	}
	entry.ipmBucket, entry.ipmCurr, entry.ipmPrev = bucket, ipmCurr, ipmPrev
	entry.rpmBucket, entry.rpmCurr, entry.rpmPrev = bucket, rpmCurr, rpmPrev
	entry.updatedAt = now
	return externalAPIRateResult{Blocked: externalAPIRateAllowed}, nil
}

var fallbackExternalAPIRateStore = newMemoryExternalAPIRateStore()

var currentExternalAPIRateStoreFn = defaultCurrentExternalAPIRateStore

func defaultCurrentExternalAPIRateStore() externalAPIRateStore {
	if common.RedisEnabled && common.RDB != nil {
		return &redisExternalAPIRateStore{
			client: common.RDB,
		}
	}
	return fallbackExternalAPIRateStore
}

func isJimengResultPoll(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	path := c.Request.URL.Path
	if !strings.HasPrefix(path, "/jimeng") {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(c.Query("Action")), "CVSync2AsyncGetResult")
}

// isConfirmedIdempotentReplay reports whether an idempotent media submission
// request matches an already-claimed submission row for this caller, so funded
// external keys can always recover already-paid receipts without burning IPM/RPM.
func isConfirmedIdempotentReplay(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost || model.DB == nil {
		return false
	}
	path := c.Request.URL.Path
	isImagePath := path == "/v1/images/generations" || path == "/v1/images/edits"
	isMediaTask := path == "/v1/media/tasks"
	isVideoPath := path == "/v1/videos" ||
		path == "/v1/videos/generations" ||
		path == "/v1/video/generations" ||
		path == "/v1/videos/edits" ||
		path == "/v1/media-upscale/tasks" ||
		path == "/v1/video-subtitle-erase/tasks" ||
		path == "/v1/video-smart-erase/tasks" ||
		(strings.HasPrefix(path, "/v1/videos/") && strings.HasSuffix(path, "/remix"))
	if !isImagePath && !isMediaTask && !isVideoPath {
		return false
	}
	key, err := videoIdempotencyKey(c)
	if err != nil || key == "" || validateVideoIdempotencyKey(key) != nil || !service.ValidMediaTaskRef(key) {
		return false
	}
	caller := service.MediaTaskCallerFromContext(c)
	if caller.UserID <= 0 || caller.TokenID <= 0 {
		return false
	}
	if isImagePath || (isMediaTask && !service.IsManagedAsyncMedia(c.GetString(service.MediaTaskTypeContextKey))) {
		_, _, lookupErr := service.FindManagedImageSubmission(c.Request.Context(), caller, key)
		return lookupErr == nil
	}
	_, _, lookupErr := service.FindManagedVideoSubmission(c.Request.Context(), caller, key)
	return lookupErr == nil
}

func clampExternalAPIImageCount(n int) int {
	if n < 1 {
		return 1
	}
	if n > dto.MaxImageN {
		return dto.MaxImageN
	}
	return n
}

// decodeReusableJSON streams JSON directly from BodyStorage without materializing
// large disk-spilled bodies into RAM, always resetting the body for downstream handlers.
func decodeReusableJSON(c *gin.Context, dst any) error {
	if c == nil || c.Request == nil || c.Request.Body == nil {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = storage.Seek(0, io.SeekStart)
		c.Request.Body = io.NopCloser(storage)
	}()
	_, _ = storage.Seek(0, io.SeekStart)
	_ = json.NewDecoder(storage).Decode(dst)
	return nil
}

// isVideoSubmissionAdmittedPath reports whether this external request delegates
// its external concurrency slot to VideoSubmissionGuard / AdmitVideoRequest
// (so RelayUserConcurrencyLimit does not double-count it in the sync/image lease store).
func isVideoSubmissionAdmittedPath(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost {
		return false
	}
	if !common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_GUARD_ENABLED", false) {
		return false
	}
	path := c.Request.URL.Path
	if path == "/v1/media/tasks" {
		return service.IsManagedAsyncMedia(c.GetString(service.MediaTaskTypeContextKey))
	}
	return path == "/v1/videos" ||
		path == "/v1/videos/generations" ||
		path == "/v1/video/generations" ||
		path == "/v1/videos/edits" ||
		path == "/v1/media-upscale/tasks" ||
		path == "/v1/video-subtitle-erase/tasks" ||
		path == "/v1/video-smart-erase/tasks" ||
		(strings.HasPrefix(path, "/v1/videos/") && strings.HasSuffix(path, "/remix"))
}

func readBoundedFormValues(c *gin.Context) (url.Values, error) {
	if c == nil || c.Request == nil || c.Request.Body == nil {
		return nil, nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	defer func() {
		_, _ = storage.Seek(0, io.SeekStart)
		c.Request.Body = io.NopCloser(storage)
	}()
	_, _ = storage.Seek(0, io.SeekStart)
	data, readErr := io.ReadAll(io.LimitReader(storage, externalAPIMaxFormProbeBytes+1))
	if readErr != nil {
		return nil, readErr
	}
	if int64(len(data)) > externalAPIMaxFormProbeBytes {
		return nil, fmt.Errorf("%w: form body exceeds %d MB", common.ErrRequestBodyTooLarge, externalAPIMaxFormProbeBytes>>20)
	}
	values, _ := url.ParseQuery(string(data))
	return values, nil
}

func extractMultipartImageProbe(c *gin.Context) (map[string]string, error) {
	fields := map[string]string{}
	if c == nil || c.Request == nil || c.Request.Body == nil {
		return fields, nil
	}
	_, params, err := mime.ParseMediaType(c.Request.Header.Get("Content-Type"))
	if err != nil {
		return fields, nil
	}
	boundary := params["boundary"]
	if boundary == "" {
		return fields, nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return fields, err
	}
	defer func() {
		_, _ = storage.Seek(0, io.SeekStart)
		c.Request.Body = io.NopCloser(storage)
	}()
	_, _ = storage.Seek(0, io.SeekStart)
	reader := multipart.NewReader(storage, boundary)
	for {
		part, partErr := reader.NextPart()
		if partErr != nil {
			break
		}
		name := part.FormName()
		if part.FileName() == "" && (name == "n" || name == "model" || name == "result_type" || name == "series_amount" || name == "sequential_image_generation") {
			if _, seen := fields[name]; !seen {
				raw, readErr := io.ReadAll(io.LimitReader(part, externalAPIMaxMultipartField+1))
				_ = part.Close()
				if readErr == nil && len(raw) <= externalAPIMaxMultipartField {
					fields[name] = strings.TrimSpace(string(raw))
				}
				continue
			}
		}
		_ = part.Close()
	}
	return fields, nil
}

type externalAPIImageJSONProbe struct {
	Model                       string          `json:"model"`
	N                           int             `json:"n"`
	ResultType                  string          `json:"result_type"`
	SeriesAmount                json.RawMessage `json:"series_amount"`
	SequentialImageGeneration   string          `json:"sequential_image_generation"`
	SequentialImageGenOptions   *struct {
		MaxImages *int `json:"max_images"`
	} `json:"sequential_image_generation_options"`
	LayerDecomposition        bool `json:"layer_decomposition"`
	LayerDecompositionOptions *struct {
		MaxImages *int `json:"max_images"`
	} `json:"layer_decomposition_options"`
	Image  json.RawMessage `json:"image"`
	Images json.RawMessage `json:"images"`
	Tools  []struct {
		Type string `json:"type"`
	} `json:"tools"`
	// Gemini / Vertex fields (camelCase and snake_case)
	SampleCount      int `json:"sampleCount"`
	SampleCountSnake int `json:"sample_count"`
	Parameters       struct {
		SampleCount      int `json:"sampleCount"`
		SampleCountSnake int `json:"sample_count"`
	} `json:"parameters"`
	GenerationConfig struct {
		CandidateCount          int      `json:"candidateCount"`
		CandidateCountSnake     int      `json:"candidate_count"`
		ResponseModalities      []string `json:"responseModalities"`
		ResponseModalitiesSnake []string `json:"response_modalities"`
	} `json:"generationConfig"`
	GenerationConfigSnake struct {
		CandidateCount          int      `json:"candidateCount"`
		CandidateCountSnake     int      `json:"candidate_count"`
		ResponseModalities      []string `json:"responseModalities"`
		ResponseModalitiesSnake []string `json:"response_modalities"`
	} `json:"generation_config"`
}

func (p *externalAPIImageJSONProbe) hasResponsesImageTool() bool {
	for _, tool := range p.Tools {
		if strings.EqualFold(strings.TrimSpace(tool.Type), dto.BuildInToolImageGeneration) {
			return true
		}
	}
	return false
}

func (p *externalAPIImageJSONProbe) hasGeminiImageModality() bool {
	for _, list := range [][]string{
		p.GenerationConfig.ResponseModalities,
		p.GenerationConfig.ResponseModalitiesSnake,
		p.GenerationConfigSnake.ResponseModalities,
		p.GenerationConfigSnake.ResponseModalitiesSnake,
	} {
		for _, m := range list {
			if strings.EqualFold(strings.TrimSpace(m), "IMAGE") {
				return true
			}
		}
	}
	return false
}

func parseSeriesAmountRaw(raw json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var asInt int
	if json.Unmarshal(trimmed, &asInt) == nil && asInt > 0 {
		return asInt, true
	}
	var asStr string
	if json.Unmarshal(trimmed, &asStr) == nil {
		s := strings.ToLower(strings.TrimSpace(asStr))
		if s == "auto" {
			return dto.KlingImageDefaultSeriesN, true
		}
		if v, err := strconv.Atoi(s); err == nil && v > 0 {
			return v, true
		}
	}
	return 0, false
}

func countJSONInputImages(raw json.RawMessage) int {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0
	}
	if trimmed[0] == '[' {
		var arr []json.RawMessage
		if json.Unmarshal(trimmed, &arr) == nil {
			return len(arr)
		}
		return 0
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil && strings.TrimSpace(s) != "" {
			return 1
		}
	}
	return 0
}

func imageCountFromProbe(p *externalAPIImageJSONProbe, geminiStyle bool) int {
	if p == nil {
		return 1
	}
	if geminiStyle {
		for _, candidate := range []int{
			p.SampleCount,
			p.SampleCountSnake,
			p.Parameters.SampleCount,
			p.Parameters.SampleCountSnake,
			p.GenerationConfig.CandidateCount,
			p.GenerationConfig.CandidateCountSnake,
			p.GenerationConfigSnake.CandidateCount,
			p.GenerationConfigSnake.CandidateCountSnake,
			p.N,
		} {
			if candidate > 0 {
				return clampExternalAPIImageCount(candidate)
			}
		}
		return 1
	}

	// Seedream layer decomposition outputs up to 17 (or 30 on 5.5) layer images.
	if p.LayerDecomposition {
		if p.LayerDecompositionOptions != nil && p.LayerDecompositionOptions.MaxImages != nil && *p.LayerDecompositionOptions.MaxImages > 0 {
			return clampExternalAPIImageCount(*p.LayerDecompositionOptions.MaxImages)
		}
		if strings.Contains(strings.ToLower(p.Model), "5-5") || strings.Contains(strings.ToLower(p.Model), "5.5") {
			return 30
		}
		return 17
	}

	// Seedream sequential_image_generation="auto" and Kling result_type="series".
	resultType := strings.ToLower(strings.TrimSpace(p.ResultType))
	seqMode := strings.ToLower(strings.TrimSpace(p.SequentialImageGeneration))
	if resultType == "series" || seqMode == "auto" {
		if amount, ok := parseSeriesAmountRaw(p.SeriesAmount); ok {
			return clampExternalAPIImageCount(amount)
		}
		if p.SequentialImageGenOptions != nil && p.SequentialImageGenOptions.MaxImages != nil && *p.SequentialImageGenOptions.MaxImages > 0 {
			return clampExternalAPIImageCount(*p.SequentialImageGenOptions.MaxImages)
		}
		if resultType == "series" || strings.Contains(strings.ToLower(p.Model), "kling") {
			if p.N > 1 {
				return clampExternalAPIImageCount(p.N)
			}
			return dto.KlingImageDefaultSeriesN
		}
		inputImgs := countJSONInputImages(p.Images)
		if inputImgs == 0 {
			inputImgs = countJSONInputImages(p.Image)
		}
		return clampExternalAPIImageCount(max(1, 15-inputImgs))
	}

	if p.N > 0 {
		return clampExternalAPIImageCount(p.N)
	}
	return clampExternalAPIImageCount(int(dto.DefaultImageCount(p.Model)))
}

func extractImageCountFromJSONBytes(data []byte, geminiStyle bool) int {
	if len(data) == 0 {
		return 1
	}
	var probe externalAPIImageJSONProbe
	if json.Unmarshal(data, &probe) != nil {
		return 1
	}
	return imageCountFromProbe(&probe, geminiStyle)
}

func extractExternalAPIImageCount(c *gin.Context, geminiStyle bool) (int, error) {
	if c == nil || c.Request == nil {
		return 1, nil
	}
	contentType := strings.ToLower(strings.TrimSpace(c.Request.Header.Get("Content-Type")))
	switch {
	case strings.Contains(contentType, gin.MIMEMultipartPOSTForm):
		fields, err := extractMultipartImageProbe(c)
		if err != nil {
			return 0, err
		}
		var probe externalAPIImageJSONProbe
		probe.Model = fields["model"]
		probe.ResultType = fields["result_type"]
		probe.SequentialImageGeneration = fields["sequential_image_generation"]
		if v, convErr := strconv.Atoi(fields["n"]); convErr == nil {
			probe.N = v
		}
		if raw := fields["series_amount"]; raw != "" {
			if enc, mErr := json.Marshal(raw); mErr == nil {
				probe.SeriesAmount = enc
			}
		}
		return imageCountFromProbe(&probe, geminiStyle), nil
	case strings.Contains(contentType, gin.MIMEPOSTForm):
		values, err := readBoundedFormValues(c)
		if err != nil {
			return 0, err
		}
		var probe externalAPIImageJSONProbe
		probe.Model = values.Get("model")
		probe.ResultType = values.Get("result_type")
		probe.SequentialImageGeneration = values.Get("sequential_image_generation")
		if v, convErr := strconv.Atoi(strings.TrimSpace(values.Get("n"))); convErr == nil {
			probe.N = v
		}
		if raw := strings.TrimSpace(values.Get("series_amount")); raw != "" {
			if enc, mErr := json.Marshal(raw); mErr == nil {
				probe.SeriesAmount = enc
			}
		}
		return imageCountFromProbe(&probe, geminiStyle), nil
	default:
		var probe externalAPIImageJSONProbe
		if err := decodeReusableJSON(c, &probe); err != nil {
			return 0, err
		}
		return imageCountFromProbe(&probe, geminiStyle), nil
	}
}

func midjourneyImageUnits(c *gin.Context, path string) (bool, int, error) {
	mode := relayconstant.Path2RelayModeMidjourney(path)
	switch mode {
	case relayconstant.RelayModeMidjourneyImagine,
		relayconstant.RelayModeMidjourneyBlend,
		relayconstant.RelayModeMidjourneyEdits:
		return true, externalAPIMidjourneyGridUnits, nil
	case relayconstant.RelayModeSwapFace:
		return true, 1, nil
	case relayconstant.RelayModeMidjourneyChange,
		relayconstant.RelayModeMidjourneyAction:
		var mjReq dto.MidjourneyRequest
		if err := decodeReusableJSON(c, &mjReq); err != nil {
			return false, 0, err
		}
		action := strings.ToUpper(strings.TrimSpace(mjReq.Action))
		if action == "" && mjReq.CustomId != "" {
			_ = service.CoverPlusActionToNormalAction(&mjReq)
			action = strings.ToUpper(strings.TrimSpace(mjReq.Action))
		}
		if action == "" && mjReq.Content != "" {
			if params := service.ConvertSimpleChangeParams(mjReq.Content); params != nil {
				action = strings.ToUpper(strings.TrimSpace(params.Action))
			}
		}
		if action == constant.MjActionUpscale {
			return true, 1, nil
		}
		return true, externalAPIMidjourneyGridUnits, nil
	default:
		return false, 0, nil
	}
}

func classifyExternalAPIImageRequest(c *gin.Context, inspectChatModel bool) (bool, int, error) {
	if c == nil || c.Request == nil {
		return false, 0, nil
	}
	path := c.Request.URL.Path
	switch path {
	case "/v1/media/tasks":
		if c.GetString(service.MediaTaskTypeContextKey) != "image" {
			return false, 0, nil
		}
		if raw, ok := c.Get(service.MediaTaskRequestContextKey); ok {
			if data, ok := raw.([]byte); ok {
				return true, extractImageCountFromJSONBytes(data, false), nil
			}
		}
		return true, 1, nil
	case "/v1/images/generations", "/v1/images/edits", "/v1/edits",
		"/v1/images/generations/jobs", "/v1/images/edits/jobs":
		count, err := extractExternalAPIImageCount(c, false)
		if err != nil {
			return false, 0, err
		}
		return true, count, nil
	}

	if strings.Contains(path, "/mj/") {
		return midjourneyImageUnits(c, path)
	}

	if strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/") {
		modelName := extractModelNameFromGeminiPath(path)
		if strings.Contains(path, ":generateImages") ||
			strings.Contains(path, ":predict") ||
			isSingleKnownImageCapableModel(modelName) ||
			model_setting.IsGeminiModelSupportImagine(modelName) {
			count, err := extractExternalAPIImageCount(c, true)
			if err != nil {
				return false, 0, err
			}
			return true, count, nil
		}
		var probe externalAPIImageJSONProbe
		if err := decodeReusableJSON(c, &probe); err != nil {
			return false, 0, err
		}
		if probe.hasGeminiImageModality() {
			return true, imageCountFromProbe(&probe, true), nil
		}
		return false, 0, nil
	}

	isResponses := path == "/v1/responses" || path == "/responses"
	if inspectChatModel && (path == "/v1/chat/completions" || isResponses || path == "/v1/messages" || path == "/v1/completions") {
		contentType := strings.ToLower(strings.TrimSpace(c.Request.Header.Get("Content-Type")))
		if contentType == "" || strings.HasPrefix(contentType, "application/json") {
			var probe externalAPIImageJSONProbe
			if err := decodeReusableJSON(c, &probe); err != nil {
				return false, 0, err
			}
			if isSingleKnownImageCapableModel(probe.Model) || (isResponses && probe.hasResponsesImageTool()) {
				return true, imageCountFromProbe(&probe, false), nil
			}
		}
	}
	return false, 0, nil
}

func enforceExternalAPIRateLimits(c *gin.Context, userID int) bool {
	if !service.IsExternalAPIKeyContext(c) || userID <= 0 {
		return true
	}
	ipmLimit := operation_setting.GetExternalAPIImageIPMPerUser()
	rpmLimit := operation_setting.GetExternalAPIRequestRPMPerUser()
	if ipmLimit <= 0 && rpmLimit <= 0 {
		return true
	}

	imageCost := 0
	if ipmLimit > 0 {
		isImage, count, err := classifyExternalAPIImageRequest(c, true)
		if err != nil {
			if common.IsRequestBodyTooLargeError(err) {
				abortWithOpenAiMessage(c, http.StatusRequestEntityTooLarge, err.Error(), types.ErrorCodeInvalidRequest)
				return false
			}
			// Non-413 body read error: let downstream validation handle it.
		} else if isImage {
			imageCost = count
		}
	}
	if imageCost == 0 && rpmLimit <= 0 {
		return true
	}

	userKey := strconv.Itoa(userID)
	store := currentExternalAPIRateStoreFn()
	res, err := store.CheckAndConsume(c.Request.Context(), userKey, imageCost, ipmLimit, rpmLimit)
	if err != nil {
		if c.Request.Context().Err() != nil {
			c.Abort()
			return false
		}
		if store != fallbackExternalAPIRateStore {
			common.SysLog(fmt.Sprintf("external api rate limit Redis check failed, using local fallback: %v", err))
			res, err = fallbackExternalAPIRateStore.CheckAndConsume(c.Request.Context(), userKey, imageCost, ipmLimit, rpmLimit)
		}
	}
	if err != nil {
		abortWithOpenAiMessage(c, http.StatusInternalServerError, "external_api_rate_limit_check_failed")
		return false
	}

	switch res.Blocked {
	case externalAPIRateBlockedIPM:
		abortExternalAPIRateLimited(c, "external-api-ipm", "external_api_ipm_limit_reached", ipmLimit, retryAfterSeconds(res.RetryAfterMs), !res.Oversized)
		return false
	case externalAPIRateBlockedRPM:
		abortExternalAPIRateLimited(c, "external-api-rpm", "external_api_rpm_limit_reached", rpmLimit, retryAfterSeconds(res.RetryAfterMs), !res.Oversized)
		return false
	default:
		return true
	}
}

func retryAfterSeconds(retryAfterMs int64) int {
	sec := int((retryAfterMs + 999) / 1000)
	if sec < 1 {
		return 1
	}
	if sec > 120 {
		return 120
	}
	return sec
}

func abortExternalAPIConcurrencyLimited(c *gin.Context, limit int) {
	c.Header("Retry-After", "1")
	c.Header("X-BeefAPI-Limit-Scope", "external-api-concurrency")
	c.Header("x-should-retry", "true")
	message := fmt.Sprintf("外部 API Key 当前最多允许 %d 个并发请求，请稍后重试或使用 BeefTV 客户端", limit)
	if c != nil && c.Request != nil && service.ResolveSiteContext(c.Request.Host).SiteVariant == "global" {
		message = fmt.Sprintf("External API key concurrency limit reached (max %d concurrent requests). Retry shortly or use the BeefTV app.", limit)
	}
	if c.GetString(service.MediaTaskRefContextKey) != "" || c.Request.URL.Path == "/v1/media/tasks" {
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{
				"code":       "external_api_concurrency_limit_reached",
				"category":   "rate_limit",
				"message":    message,
				"request_id": c.GetString(common.RequestIdKey),
			},
		})
		return
	}
	abortWithOpenAiMessage(c, http.StatusTooManyRequests, message)
}

func abortExternalAPIRateLimited(c *gin.Context, scope, code string, limit, retrySec int, shouldRetry bool) {
	if shouldRetry {
		c.Header("Retry-After", strconv.Itoa(retrySec))
		c.Header("x-should-retry", "true")
	} else {
		c.Header("x-should-retry", "false")
	}
	c.Header("X-BeefAPI-Limit-Scope", scope)
	isGlobal := c != nil && c.Request != nil && service.ResolveSiteContext(c.Request.Host).SiteVariant == "global"
	var message string
	if scope == "external-api-ipm" {
		if isGlobal {
			message = fmt.Sprintf("External API key image rate limit reached (max %d images/min). Retry in %ds or use the BeefTV app.", limit, retrySec)
		} else {
			message = fmt.Sprintf("外部 API Key 生图频率超限（每分钟最多 %d 张），请 %d 秒后重试或使用 BeefTV 客户端", limit, retrySec)
		}
	} else {
		if isGlobal {
			message = fmt.Sprintf("External API key request rate limit reached (max %d requests/min). Retry in %ds or use the BeefTV app.", limit, retrySec)
		} else {
			message = fmt.Sprintf("外部 API Key 调用频率超限（每分钟最多 %d 次），请 %d 秒后重试或使用 BeefTV 客户端", limit, retrySec)
		}
	}
	if c.GetString(service.MediaTaskRefContextKey) != "" || c.Request.URL.Path == "/v1/media/tasks" {
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
			"error": gin.H{
				"code":       code,
				"category":   "rate_limit",
				"message":    message,
				"request_id": c.GetString(common.RequestIdKey),
			},
		})
		return
	}
	abortWithOpenAiMessage(c, http.StatusTooManyRequests, message)
}
