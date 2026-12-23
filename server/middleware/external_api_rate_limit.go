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
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

const (
	externalAPIRateWindowMs           int64 = 60_000
	externalAPIRateRedisTTLMs         int64 = 130_000
	externalAPIRateMemoryIdleTTL            = 5 * time.Minute
	externalAPIRateRedisKeyPrefix           = "extapi:rate:user:"
	externalAPIMaxFormProbeBytes      int64 = 4 << 20
	externalAPIMaxMultipartField            = 4096
	externalAPIMidjourneyGridUnits          = 4
	externalAPIResolvedModelKey             = "_extapi_resolved_model"
	externalAPIResolvedModelCachedKey       = "_extapi_resolved_model_cached"
	externalAPIMultipartProbeKey            = "_extapi_multipart_probe"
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
	CheckAndConsumeSplit(ctx context.Context, ipmUserKey, rpmUserKey string, imageCost, ipmLimit, rpmLimit int) (externalAPIRateResult, error)
}

// Atomic 2-window sliding counter across IPM (KEYS[1]) and RPM (KEYS[2]).
// When KEYS[1] == KEYS[2] both counters share a single hash key (default path).
// When KEYS[1] ~= KEYS[2] (isolated per-model RPM), both are checked before
// either key is mutated so rejections never burn quota in the other bucket.
// Uses Redis server TIME (unless ARGV[1] > 0 test clock override) and monotonic
// bucket clamping so clock skew / NTP step backward can never wipe active counters.
// Uses exact integer arithmetic: prev*(W-e) + (curr+cost)*W <= limit*W.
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

local base_bucket = math.floor(now_ms / window_ms)
local base_elapsed = now_ms - base_bucket * window_ms
local base_rem = window_ms - base_elapsed

local function clamp_bucket(prev_b)
  if prev_b and prev_b > base_bucket then
    return prev_b, window_ms
  end
  return base_bucket, base_rem
end

local function advance(b, c_raw, p_raw, bucket)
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

local function retry_ms(curr, prev, cost, limit, rem)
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

local same_key = (KEYS[1] == KEYS[2])
local ipm_vals = redis.call('HMGET', KEYS[1], 'ipm_b', 'ipm_c', 'ipm_p')
local rpm_vals
if same_key then
  rpm_vals = redis.call('HMGET', KEYS[1], 'rpm_b', 'rpm_c', 'rpm_p')
else
  rpm_vals = redis.call('HMGET', KEYS[2], 'rpm_b', 'rpm_c', 'rpm_p')
end

local ipm_b = tonumber(ipm_vals[1])
local rpm_b = tonumber(rpm_vals[1])
local ipm_bucket, ipm_rem
local rpm_bucket, rpm_rem

if same_key then
  local bucket = base_bucket
  local rem = base_rem
  if ipm_b and ipm_b > bucket then
    bucket = ipm_b
    rem = window_ms
  end
  if rpm_b and rpm_b > bucket then
    bucket = rpm_b
    rem = window_ms
  end
  ipm_bucket, ipm_rem = bucket, rem
  rpm_bucket, rpm_rem = bucket, rem
else
  ipm_bucket, ipm_rem = clamp_bucket(ipm_b)
  rpm_bucket, rpm_rem = clamp_bucket(rpm_b)
end

local ipm_c, ipm_p = advance(ipm_b, ipm_vals[2], ipm_vals[3], ipm_bucket)
local rpm_c, rpm_p = advance(rpm_b, rpm_vals[2], rpm_vals[3], rpm_bucket)

if ipm_limit > 0 and img_cost > 0 then
  if ipm_p * ipm_rem + (ipm_c + img_cost) * window_ms > ipm_limit * window_ms then
    local wait, oversized = retry_ms(ipm_c, ipm_p, img_cost, ipm_limit, ipm_rem)
    return {1, wait, oversized}
  end
end

if rpm_limit > 0 then
  if rpm_p * rpm_rem + (rpm_c + 1) * window_ms > rpm_limit * window_ms then
    local wait, oversized = retry_ms(rpm_c, rpm_p, 1, rpm_limit, rpm_rem)
    return {2, wait, oversized}
  end
end

if same_key then
  if ipm_limit > 0 and img_cost > 0 then
    ipm_c = ipm_c + img_cost
  end
  if rpm_limit > 0 then
    rpm_c = rpm_c + 1
  end
  redis.call('HSET', KEYS[1],
    'ipm_b', ipm_bucket, 'ipm_c', ipm_c, 'ipm_p', ipm_p,
    'rpm_b', rpm_bucket, 'rpm_c', rpm_c, 'rpm_p', rpm_p
  )
  redis.call('PEXPIRE', KEYS[1], ttl_ms)
else
  if ipm_limit > 0 and img_cost > 0 then
    ipm_c = ipm_c + img_cost
    redis.call('HSET', KEYS[1], 'ipm_b', ipm_bucket, 'ipm_c', ipm_c, 'ipm_p', ipm_p)
    redis.call('PEXPIRE', KEYS[1], ttl_ms)
  end
  if rpm_limit > 0 then
    rpm_c = rpm_c + 1
    redis.call('HSET', KEYS[2], 'rpm_b', rpm_bucket, 'rpm_c', rpm_c, 'rpm_p', rpm_p)
    redis.call('PEXPIRE', KEYS[2], ttl_ms)
  end
end
return {0, 0, 0}
`)

type redisExternalAPIRateStore struct {
	client *redis.Client
	// now is nil in production so the Lua script uses Redis server TIME.
	// Tests may set now for deterministic sliding-window assertions.
	now func() time.Time
}

func (s *redisExternalAPIRateStore) CheckAndConsume(ctx context.Context, userKey string, imageCost, ipmLimit, rpmLimit int) (externalAPIRateResult, error) {
	return s.CheckAndConsumeSplit(ctx, userKey, userKey, imageCost, ipmLimit, rpmLimit)
}

func (s *redisExternalAPIRateStore) CheckAndConsumeSplit(ctx context.Context, ipmUserKey, rpmUserKey string, imageCost, ipmLimit, rpmLimit int) (externalAPIRateResult, error) {
	var nowOverrideMs int64
	if s.now != nil {
		nowOverrideMs = s.now().UnixMilli()
	}
	raw, err := redisExternalAPIRateScript.Run(
		ctx,
		s.client,
		[]string{externalAPIRateRedisKeyPrefix + ipmUserKey, externalAPIRateRedisKeyPrefix + rpmUserKey},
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

func (s *memoryExternalAPIRateStore) CheckAndConsume(ctx context.Context, userKey string, imageCost, ipmLimit, rpmLimit int) (externalAPIRateResult, error) {
	return s.CheckAndConsumeSplit(ctx, userKey, userKey, imageCost, ipmLimit, rpmLimit)
}

func (s *memoryExternalAPIRateStore) CheckAndConsumeSplit(_ context.Context, ipmUserKey, rpmUserKey string, imageCost, ipmLimit, rpmLimit int) (externalAPIRateResult, error) {
	now := s.now()
	nowMs := now.UnixMilli()
	baseBucket := nowMs / externalAPIRateWindowMs
	baseElapsed := nowMs - baseBucket*externalAPIRateWindowMs
	baseRem := externalAPIRateWindowMs - baseElapsed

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

	sameKey := ipmUserKey == rpmUserKey
	ipmEntry := s.entries[ipmUserKey]
	if ipmEntry == nil {
		ipmEntry = &memoryExternalAPIRateEntry{}
		if ipmLimit > 0 && imageCost > 0 || sameKey {
			s.entries[ipmUserKey] = ipmEntry
		}
	}
	rpmEntry := ipmEntry
	if !sameKey {
		rpmEntry = s.entries[rpmUserKey]
		if rpmEntry == nil {
			rpmEntry = &memoryExternalAPIRateEntry{}
			if rpmLimit > 0 {
				s.entries[rpmUserKey] = rpmEntry
			}
		}
	}

	ipmBucket, ipmRem := baseBucket, baseRem
	rpmBucket, rpmRem := baseBucket, baseRem
	if sameKey {
		if ipmEntry.ipmBucket > ipmBucket {
			ipmBucket = ipmEntry.ipmBucket
			ipmRem = externalAPIRateWindowMs
		}
		if ipmEntry.rpmBucket > ipmBucket {
			ipmBucket = ipmEntry.rpmBucket
			ipmRem = externalAPIRateWindowMs
		}
		rpmBucket, rpmRem = ipmBucket, ipmRem
	} else {
		if ipmEntry.ipmBucket > ipmBucket {
			ipmBucket = ipmEntry.ipmBucket
			ipmRem = externalAPIRateWindowMs
		}
		if rpmEntry.rpmBucket > rpmBucket {
			rpmBucket = rpmEntry.rpmBucket
			rpmRem = externalAPIRateWindowMs
		}
	}

	ipmCurr, ipmPrev := advanceSlidingWindow(ipmEntry.ipmBucket, ipmEntry.ipmCurr, ipmEntry.ipmPrev, ipmBucket)
	rpmCurr, rpmPrev := advanceSlidingWindow(rpmEntry.rpmBucket, rpmEntry.rpmCurr, rpmEntry.rpmPrev, rpmBucket)

	if ipmLimit > 0 && imageCost > 0 {
		cost64 := int64(imageCost)
		limit64 := int64(ipmLimit)
		if ipmPrev*ipmRem+(ipmCurr+cost64)*externalAPIRateWindowMs > limit64*externalAPIRateWindowMs {
			wait, oversized := slidingWindowRetryMs(ipmCurr, ipmPrev, cost64, limit64, ipmRem)
			return externalAPIRateResult{
				Blocked:      externalAPIRateBlockedIPM,
				RetryAfterMs: wait,
				Oversized:    oversized,
			}, nil
		}
	}
	if rpmLimit > 0 {
		limit64 := int64(rpmLimit)
		if rpmPrev*rpmRem+(rpmCurr+1)*externalAPIRateWindowMs > limit64*externalAPIRateWindowMs {
			wait, oversized := slidingWindowRetryMs(rpmCurr, rpmPrev, 1, limit64, rpmRem)
			return externalAPIRateResult{
				Blocked:      externalAPIRateBlockedRPM,
				RetryAfterMs: wait,
				Oversized:    oversized,
			}, nil
		}
	}

	if sameKey {
		if ipmLimit > 0 && imageCost > 0 {
			ipmCurr += int64(imageCost)
		}
		if rpmLimit > 0 {
			rpmCurr++
		}
		ipmEntry.ipmBucket, ipmEntry.ipmCurr, ipmEntry.ipmPrev = ipmBucket, ipmCurr, ipmPrev
		ipmEntry.rpmBucket, ipmEntry.rpmCurr, ipmEntry.rpmPrev = rpmBucket, rpmCurr, rpmPrev
		ipmEntry.updatedAt = now
	} else {
		if ipmLimit > 0 && imageCost > 0 {
			ipmCurr += int64(imageCost)
			ipmEntry.ipmBucket, ipmEntry.ipmCurr, ipmEntry.ipmPrev = ipmBucket, ipmCurr, ipmPrev
			ipmEntry.updatedAt = now
		}
		if rpmLimit > 0 {
			rpmCurr++
			rpmEntry.rpmBucket, rpmEntry.rpmCurr, rpmEntry.rpmPrev = rpmBucket, rpmCurr, rpmPrev
			rpmEntry.updatedAt = now
		}
	}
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
	if c != nil {
		if cached, ok := c.Get(externalAPIMultipartProbeKey); ok {
			if m, ok := cached.(map[string]string); ok {
				return m, nil
			}
		}
	}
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
	c.Set(externalAPIMultipartProbeKey, fields)
	return fields, nil
}

type externalAPIImageJSONProbe struct {
	Model                     string          `json:"model"`
	N                         int             `json:"n"`
	ResultType                string          `json:"result_type"`
	SeriesAmount              json.RawMessage `json:"series_amount"`
	SequentialImageGeneration string          `json:"sequential_image_generation"`
	SequentialImageGenOptions *struct {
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

func extractRemixOriginVideoID(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	path := c.Request.URL.Path
	if !strings.Contains(path, "/v1/videos/") || !strings.HasSuffix(path, "/remix") {
		return ""
	}
	if vid := strings.TrimSpace(c.Param("video_id")); vid != "" {
		return vid
	}
	const prefix = "/v1/videos/"
	idx := strings.Index(path, prefix)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSuffix(path[idx+len(prefix):], "/remix")
	rest = strings.Trim(rest, "/")
	if rest == "" || strings.Contains(rest, "/") {
		return ""
	}
	return rest
}

func resolveRemixOriginModel(c *gin.Context) string {
	videoID := extractRemixOriginVideoID(c)
	userID := c.GetInt("id")
	if videoID == "" || userID <= 0 || model.DB == nil {
		return ""
	}
	originTask, exist, err := model.GetByTaskId(userID, videoID)
	if err != nil || !exist || originTask == nil {
		return ""
	}
	if !model.TaskMatchesEnterpriseBoundary(originTask, service.ResolveSiteContext(c.Request.Host).Market) {
		return ""
	}
	if m := strings.TrimSpace(originTask.Properties.OriginModelName); m != "" {
		return m
	}
	if m := strings.TrimSpace(originTask.Properties.UpstreamModelName); m != "" {
		return m
	}
	var taskData map[string]any
	if len(originTask.Data) > 0 && common.Unmarshal(originTask.Data, &taskData) == nil {
		if m, ok := taskData["model"].(string); ok && strings.TrimSpace(m) != "" {
			return strings.TrimSpace(m)
		}
	}
	return ""
}

// resolveExternalAPIRequestModel extracts and caches the requested model ID
// non-destructively so concurrency & RPM checks probe the request body at most once.
func resolveExternalAPIRequestModel(c *gin.Context) (string, error) {
	if c == nil || c.Request == nil {
		return "", nil
	}
	if c.GetBool(externalAPIResolvedModelCachedKey) {
		return c.GetString(externalAPIResolvedModelKey), nil
	}
	cache := func(modelName string) (string, error) {
		norm := strings.TrimSpace(modelName)
		c.Set(externalAPIResolvedModelKey, norm)
		c.Set(externalAPIResolvedModelCachedKey, true)
		return norm, nil
	}

	if m := strings.TrimSpace(c.GetString("original_model")); m != "" {
		return cache(m)
	}
	if m := strings.TrimSpace(c.GetString("model")); m != "" {
		return cache(m)
	}

	path := c.Request.URL.Path
	if strings.Contains(path, "/mj/") {
		relayMode := relayconstant.Path2RelayModeMidjourney(path)
		if relayMode != relayconstant.RelayModeMidjourneyTaskFetch &&
			relayMode != relayconstant.RelayModeMidjourneyTaskFetchByCondition &&
			relayMode != relayconstant.RelayModeMidjourneyNotify &&
			relayMode != relayconstant.RelayModeMidjourneyTaskImageSeed {
			var mjReq dto.MidjourneyRequest
			if err := decodeReusableJSON(c, &mjReq); err != nil {
				return "", err
			}
			mjModel, mjErr, _ := service.GetMjRequestModel(relayMode, &mjReq)
			if mjErr == nil && strings.TrimSpace(mjModel) != "" {
				return cache(mjModel)
			}
		}
		return cache("")
	}
	if strings.Contains(path, "/suno/") {
		relayMode := relayconstant.Path2RelaySuno(c.Request.Method, path)
		if relayMode != relayconstant.RelayModeSunoFetch &&
			relayMode != relayconstant.RelayModeSunoFetchByID {
			action := strings.TrimSpace(c.Param("action"))
			if action == "" {
				if idx := strings.Index(path, "/submit/"); idx >= 0 {
					rest := strings.Trim(path[idx+len("/submit/"):], "/")
					if slash := strings.Index(rest, "/"); slash >= 0 {
						rest = rest[:slash]
					}
					action = strings.TrimSpace(rest)
				}
			}
			if m := strings.TrimSpace(service.CoverTaskActionToModelName(constant.TaskPlatformSuno, action)); m != "" {
				return cache(m)
			}
		}
		return cache("")
	}
	if strings.HasPrefix(path, "/v1/realtime") {
		if m := strings.TrimSpace(c.Query("model")); m != "" {
			return cache(m)
		}
	}
	if strings.Contains(path, "/v1/videos/") && strings.HasSuffix(path, "/remix") {
		return cache(resolveRemixOriginModel(c))
	}
	if path == "/v1/media/tasks" {
		if raw, ok := c.Get(service.MediaTaskRequestContextKey); ok {
			if data, ok := raw.([]byte); ok && len(data) > 0 {
				var probe struct {
					Model string `json:"model"`
				}
				if json.Unmarshal(data, &probe) == nil && strings.TrimSpace(probe.Model) != "" {
					return cache(probe.Model)
				}
			}
		}
		return cache("")
	}
	if strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/") {
		if m := strings.TrimSpace(extractModelNameFromGeminiPath(path)); m != "" {
			return cache(m)
		}
	}

	fallbackModel := func(decoded string) (string, error) {
		if strings.TrimSpace(decoded) != "" {
			return cache(decoded)
		}
		if strings.HasPrefix(path, "/v1/moderations") {
			return cache("text-moderation-stable")
		}
		if strings.HasSuffix(path, "embeddings") {
			if m := strings.TrimSpace(c.Param("model")); m != "" {
				return cache(m)
			}
		}
		return cache("")
	}

	if c.Request.Body == nil {
		return fallbackModel("")
	}
	contentType := strings.ToLower(strings.TrimSpace(c.Request.Header.Get("Content-Type")))
	switch {
	case strings.Contains(contentType, gin.MIMEMultipartPOSTForm):
		fields, err := extractMultipartImageProbe(c)
		if err != nil {
			return "", err
		}
		return fallbackModel(fields["model"])
	case strings.Contains(contentType, gin.MIMEPOSTForm):
		values, err := readBoundedFormValues(c)
		if err != nil {
			return "", err
		}
		return fallbackModel(values.Get("model"))
	case contentType == "" || strings.Contains(contentType, "json"):
		var probe struct {
			Model string `json:"model"`
		}
		if err := decodeReusableJSON(c, &probe); err != nil {
			return "", err
		}
		return fallbackModel(probe.Model)
	default:
		return fallbackModel("")
	}
}

func enforceExternalAPIRateLimits(c *gin.Context, userID int) bool {
	if !service.IsExternalAPIKeyContext(c) || userID <= 0 {
		return true
	}
	if !service.HasAnyExternalAPIRateOrConcurrencyLimits(c, userID) {
		return true
	}
	modelName, modelErr := resolveExternalAPIRequestModel(c)
	if modelErr != nil {
		if common.IsRequestBodyTooLargeError(modelErr) {
			abortWithOpenAiMessage(c, http.StatusRequestEntityTooLarge, modelErr.Error(), types.ErrorCodeInvalidRequest)
			return false
		}
		// Non-413 body read error: fall through so downstream validation reports it.
	}
	ipmLimit := service.EffectiveExternalAPIImageIPM(c, userID)
	rpmRes := service.ResolveExternalAPIRequestRPM(c, userID, modelName)
	rpmLimit := rpmRes.Limit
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
	ipmKey := userKey
	rpmKey := userKey
	if rpmRes.Isolated && rpmRes.ScopeModel != "" {
		rpmKey = userKey + ":m:" + rpmRes.ScopeModel
		if imageCost == 0 || ipmLimit <= 0 {
			// Single-key path when only isolated model RPM is charged.
			ipmKey = rpmKey
		}
	}
	store := currentExternalAPIRateStoreFn()
	res, err := store.CheckAndConsumeSplit(c.Request.Context(), ipmKey, rpmKey, imageCost, ipmLimit, rpmLimit)
	if err != nil {
		if c.Request.Context().Err() != nil {
			c.Abort()
			return false
		}
		if store != fallbackExternalAPIRateStore {
			common.SysLog(fmt.Sprintf("external api rate limit Redis check failed, using local fallback: %v", err))
			res, err = fallbackExternalAPIRateStore.CheckAndConsumeSplit(c.Request.Context(), ipmKey, rpmKey, imageCost, ipmLimit, rpmLimit)
		}
	}
	if err != nil {
		abortWithOpenAiMessage(c, http.StatusInternalServerError, "external_api_rate_limit_check_failed")
		return false
	}

	switch res.Blocked {
	case externalAPIRateBlockedIPM:
		abortExternalAPIRateLimited(c, "external-api-ipm", "external_api_ipm_limit_reached", retryAfterSeconds(res.RetryAfterMs), !res.Oversized)
		return false
	case externalAPIRateBlockedRPM:
		abortExternalAPIRateLimited(c, "external-api-rpm", "external_api_rpm_limit_reached", retryAfterSeconds(res.RetryAfterMs), !res.Oversized)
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

func abortExternalAPIConcurrencyLimited(c *gin.Context) {
	c.Header("Retry-After", "1")
	c.Header("X-BeefAPI-Limit-Scope", "external-api-concurrency")
	c.Header("x-should-retry", "true")
	message := service.ExternalAPIConcurrencyLimitMessage(c)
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
	abortWithOpenAiMessage(c, http.StatusTooManyRequests, message, types.ErrorCode("external_api_concurrency_limit_reached"))
}

func abortExternalAPIRateLimited(c *gin.Context, scope, code string, retrySec int, shouldRetry bool) {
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
		if !shouldRetry {
			if isGlobal {
				message = "Images requested in a single call exceed your external API key rate limit. Reduce the image count per request or contact support to raise it."
			} else {
				message = "单次请求生图张数超过外部 API Key 频率上限，请减少单次生成张数，或联系客服调整频率上限"
			}
		} else if isGlobal {
			message = fmt.Sprintf("External API key image rate limit reached. Retry in %ds or contact support to raise it.", retrySec)
		} else {
			message = fmt.Sprintf("外部 API Key 生图频率已达上限，请 %d 秒后重试，或联系客服调整频率上限", retrySec)
		}
	} else {
		if isGlobal {
			message = fmt.Sprintf("External API key request rate limit reached. Retry in %ds or contact support to raise it.", retrySec)
		} else {
			message = fmt.Sprintf("外部 API Key 调用频率已达上限，请 %d 秒后重试，或联系客服调整频率上限", retrySec)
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
	abortWithOpenAiMessage(c, http.StatusTooManyRequests, message, types.ErrorCode(code))
}
