package vod

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	vodMaterialMaxConcurrency    = 4
	vodMaterialCacheTTL          = 12 * time.Hour
	defaultVODMaterialCleanGrace = 30 * time.Minute
)

var (
	vodMaterialRPCTimeout          = 15 * time.Second
	vodMaterialPollTimeout         = 120 * time.Second
	vodMaterialPollInterval        = time.Second
	vodMaterialCacheCapacity       = 128
	vodMaterialCreateBurst         = 4
	vodMaterialCreateInterval      = time.Second / 15
	vodMaterialRateLimitMaxRetries = 4
	vodMaterialRateLimitBackoff    = 250 * time.Millisecond
	vodMaterialNow                 = time.Now
	globalVODMaterialRegistry      = rc.NewProviderAssetRegistryWithGrace(vodMaterialCacheTTL, defaultVODMaterialCleanGrace)
	vodMaterialCreatePacersMu      sync.Mutex
	vodMaterialCreatePacers        = map[string]*vodMaterialTokenBucket{}
	vodMaterialCleanupSem          = make(chan struct{}, 4)
	vodMaterialCleanupWG           sync.WaitGroup
)

type vodMaterialTokenBucket struct {
	mu         sync.Mutex
	tokens     float64
	lastRefill time.Time
}

func waitVODMaterialCreateTurn(ctx context.Context, base, key string) error {
	if vodMaterialCreateInterval <= 0 {
		return nil
	}
	scope, err := vodMaterialScopeKey(base, key)
	if err != nil {
		scope = strings.TrimRight(strings.TrimSpace(base), "/")
	}
	vodMaterialCreatePacersMu.Lock()
	bucket, ok := vodMaterialCreatePacers[scope]
	if !ok {
		bucket = &vodMaterialTokenBucket{
			tokens:     float64(max(1, vodMaterialCreateBurst)),
			lastRefill: time.Now(),
		}
		vodMaterialCreatePacers[scope] = bucket
	}
	vodMaterialCreatePacersMu.Unlock()

	burst := float64(max(1, vodMaterialCreateBurst))
	interval := vodMaterialCreateInterval
	for {
		bucket.mu.Lock()
		now := time.Now()
		if !now.Before(bucket.lastRefill) {
			elapsed := now.Sub(bucket.lastRefill)
			bucket.tokens += float64(elapsed) / float64(interval)
			if bucket.tokens > burst {
				bucket.tokens = burst
			}
			bucket.lastRefill = now
		}
		if bucket.tokens >= 1 {
			bucket.tokens -= 1
			bucket.mu.Unlock()
			return nil
		}
		wait := time.Duration((1 - bucket.tokens) * float64(interval))
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		bucket.mu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func isVODMaterialRateLimitError(err error) bool {
	var apiErr *vodMaterialAPIError
	if !errors.As(err, &apiErr) || apiErr == nil {
		return false
	}
	code := strings.TrimSpace(apiErr.Code)
	return code == "RequestLimitExceeded" || strings.HasPrefix(code, "RequestLimitExceeded.")
}

func callCreateAigcMaterial(ctx context.Context, base, key, proxy string, params map[string]any) (*materialResponse, error) {
	var lastErr error
	for attempt := 0; attempt <= vodMaterialRateLimitMaxRetries; attempt++ {
		if err := waitVODMaterialCreateTurn(ctx, base, key); err != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, err
		}
		res, err := callMaterialAPI(ctx, base, key, proxy, "CreateAigcMaterial", params)
		if err == nil || !isVODMaterialRateLimitError(err) || attempt == vodMaterialRateLimitMaxRetries {
			return res, err
		}
		lastErr = err
		backoff := vodMaterialRateLimitBackoff << attempt
		if backoff > 0 {
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, lastErr
			case <-timer.C:
			}
		}
	}
	return nil, lastErr
}

func resetVODMaterialRegistryForTest() {
	waitVODMaterialCleanupsForTest()
	globalVODMaterialRegistry.Reset()
	globalVODMaterialRegistry.SetCleanupGrace(defaultVODMaterialCleanGrace)
	vodMaterialCreatePacersMu.Lock()
	vodMaterialCreatePacers = map[string]*vodMaterialTokenBucket{}
	vodMaterialCreatePacersMu.Unlock()
}

func waitVODMaterialCleanupsForTest() {
	vodMaterialCleanupWG.Wait()
}

// Materials for uncached URLs belong to one reserved task, never a shared face
// library. The dispatch worker already fences paid creates, including after restart.
func materialGroup(taskID string) string {
	sum := sha256.Sum256([]byte(taskID))
	return fmt.Sprintf("beefapi-video-%x", sum[:16])
}

func vodMaterialScopeKey(baseURL, key string) (string, error) {
	appID, secretID, _, err := tencent.ParseVODCredential(key)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "\x00" + strconv.FormatInt(appID, 10) + "\x00" + secretID, nil
}

type materialResponse struct {
	Response struct {
		RequestID string `json:"RequestId"`
		TaskID    string `json:"TaskId"`
		Status    string `json:"Status"`
		Error     *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error"`
		Task *struct {
			TaskID     string `json:"TaskId"`
			Status     string `json:"Status"`
			ErrCode    int    `json:"ErrCode"`
			ErrCodeExt string `json:"ErrCodeExt"`
			Message    string `json:"Message"`
			Output     struct {
				AssetID string `json:"AssetId"`
			} `json:"Output"`
		} `json:"CreateAigcMaterialTask"`
	} `json:"Response"`
}

type vodMaterialAPIError struct {
	Code      string
	Message   string
	RequestID string
}

func (e *vodMaterialAPIError) Error() string {
	var msg string
	if m := strings.TrimSpace(e.Message); m != "" {
		msg = fmt.Sprintf("material API rejected: (%s) %s", e.Code, m)
	} else {
		msg = fmt.Sprintf("material API rejected: %s", e.Code)
	}
	if reqID := strings.TrimSpace(e.RequestID); reqID != "" {
		return msg + " (request_id: " + reqID + ")"
	}
	return msg
}

func (e *vodMaterialAPIError) isUserActionable() bool {
	code := strings.ToLower(strings.TrimSpace(e.Code))
	msg := strings.ToLower(strings.TrimSpace(e.Message))
	if code == "" ||
		strings.Contains(code, "unauthorized") ||
		strings.Contains(code, "authfailure") ||
		strings.Contains(code, "internalerror") ||
		strings.Contains(code, "limitexceeded") ||
		strings.Contains(code, "requestlimit") ||
		strings.Contains(code, "resourceinsufficient") {
		return false
	}
	if strings.HasPrefix(code, "invalidparameter") {
		return msg != "" && !strings.Contains(msg, "subappid") && !strings.Contains(msg, "groupid") && !strings.Contains(msg, "sessionid")
	}
	if strings.HasPrefix(code, "failedoperation") {
		return strings.Contains(code, "media") ||
			strings.Contains(code, "url") ||
			strings.Contains(code, "image") ||
			strings.Contains(code, "video") ||
			strings.Contains(code, "moderation") ||
			strings.Contains(code, "copyright") ||
			strings.Contains(msg, "copyright") ||
			strings.Contains(msg, "sensitive") ||
			strings.Contains(msg, "moderation") ||
			strings.Contains(msg, "aspect ratio") ||
			strings.Contains(msg, "must be between")
	}
	return false
}

type vodMaterialTaskError struct {
	Kind       string
	ErrCode    int
	ErrCodeExt string
	Message    string
}

func (e *vodMaterialTaskError) Error() string {
	kind := e.Kind
	if kind == "" {
		kind = "image"
	}
	return fmt.Sprintf("reference %s registration failed (code=%d ext=%s)", kind, e.ErrCode, e.ErrCodeExt)
}

func (e *vodMaterialTaskError) Detail() string {
	base := e.Error()
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		return base
	}
	return base + ": " + msg
}

type vodSupplierMaterialError struct {
	err error
}

func (e *vodSupplierMaterialError) Error() string { return e.err.Error() }
func (e *vodSupplierMaterialError) Unwrap() error { return e.err }

func wrapVODCreateCallError(slot *vodMaterialSlot, err error) error {
	var apiErr *vodMaterialAPIError
	if errors.As(err, &apiErr) && apiErr.isUserActionable() {
		detail := rc.SanitizePollFailureReason(apiErr.Message)
		if detail == "" {
			detail = apiErr.Code
		}
		return &rc.ReferenceAssetPrepError{
			Kind:    slot.kind,
			Ordinal: slot.ordinal,
			Err:     errors.New(detail),
		}
	}
	return &vodSupplierMaterialError{err: err}
}

func isDeterministicVODMaterialFailure(err error) bool {
	var taskErr *vodMaterialTaskError
	if !errors.As(err, &taskErr) {
		return false
	}
	combined := strings.ToLower(taskErr.Detail())
	return strings.Contains(combined, "copyright") ||
		strings.Contains(combined, "moderation") ||
		strings.Contains(combined, "contentreview") ||
		strings.Contains(combined, "aspect ratio") ||
		strings.Contains(combined, "must be between")
}

func callMaterialAPI(ctx context.Context, base, key, proxy, action string, params map[string]any) (*materialResponse, error) {
	app, _, _, err := tencent.ParseVODCredential(key)
	if err != nil {
		return nil, err
	}
	params["SubAppId"] = app
	payload, err := common.Marshal(params)
	if err != nil {
		return nil, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, vodMaterialRPCTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rpcCtx, http.MethodPost, strings.TrimRight(base, "/")+"/", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	if err = tencent.SignVODRequest(req, key, action, payload, time.Now().Unix()); err != nil {
		return nil, err
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("material API transport failed")
	}
	defer resp.Body.Close()
	var result materialResponse
	if resp.StatusCode != http.StatusOK || common.DecodeJson(io.LimitReader(resp.Body, 1<<20), &result) != nil {
		return nil, errors.New("invalid material API response")
	}
	if result.Response.Error != nil {
		return nil, &vodMaterialAPIError{
			Code:      result.Response.Error.Code,
			Message:   result.Response.Error.Message,
			RequestID: strings.TrimSpace(result.Response.RequestID),
		}
	}
	return &result, nil
}

type vodMaterialSlot struct {
	slotIndex     int
	category      string
	kind          string
	ordinal       int
	source        string
	cosObj        string
	useCOSCache   bool
	initialTaskID string
	assetID       string
	err           error
	done          bool
}

// refreshVODTaskSessionFields ensures each frozen batch or deferred VOD send
// carries its own server-owned SessionId and signed SessionContext rather than
// reusing the batch leader's frozen identifiers.
func refreshVODTaskSessionFields(body map[string]any, info *rc.RelayInfo) {
	if info != nil && info.PublicTaskID != "" {
		body["SessionId"] = info.PublicTaskID
		if ctxRaw, ok := body["SessionContext"].(string); !ok || ctxRaw == "" || strings.HasPrefix(strings.TrimSpace(ctxRaw), service.TaskCallbackContextPrefix) {
			if ctxToken := service.SignedTaskCallbackContext(info.PublicTaskID, 0); ctxToken != "" {
				body["SessionContext"] = ctxToken
			} else {
				delete(body, "SessionContext")
			}
		}
	} else {
		delete(body, "SessionId")
	}
	delete(body, "callback_url") // injected by the generic batch callback helper
}

// No generation is sent unless every image/video has a completed registration.
// This also operates on frozen batch/deferred bodies, where a.vega is not populated.
func (a *TaskAdaptor) prepareMaterials(c *gin.Context, info *rc.RelayInfo, reader io.Reader) (io.Reader, error) {
	version := rc.WandVideoVersion(info.OriginModelName, info.UpstreamModelName)
	if version != "" && info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal {
		return nil, errors.New("invalid material market")
	}
	var body map[string]any
	if err := common.DecodeJson(reader, &body); err != nil {
		return nil, err
	}
	if version != "" {
		if info.PublicTaskID == "" {
			return nil, errors.New("missing material owner")
		}
		refreshVODTaskSessionFields(body, info)
	} else if isVODMagi2Request(c, info) || isVODKlingRequest(c, info) || isVODPixVerseRequest(c, info) {
		refreshVODTaskSessionFields(body, info)
		if _, hasSubApp := body["SubAppId"]; hasSubApp && strings.TrimSpace(a.key) != "" {
			if app, _, _, parseErr := tencent.ParseVODCredential(a.key); parseErr == nil {
				body["SubAppId"] = app
			}
		}
	}
	reqCtx := context.Background()
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	files, _ := body["FileInfos"].([]any)
	for _, item := range files {
		file, _ := item.(map[string]any)
		source, _ := file["Url"].(string)
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(source)), "data:") {
			continue
		}
		trimmedSource := strings.TrimSpace(source)
		if header, encoded, ok := strings.Cut(trimmedSource, ","); ok {
			trimmedSource = strings.ToLower(header) + "," + encoded
		}
		category, _ := file["Category"].(string)
		var hosted string
		var err error
		if category == "Image" {
			hosted, err = service.HostVideoReferenceImage(reqCtx, trimmedSource)
		} else {
			hosted, err = service.HostVideoReferenceMedia(reqCtx, trimmedSource, strings.ToLower(category))
		}
		if err != nil {
			return nil, errors.New("reference media storage unavailable")
		}
		file["Url"] = hosted
	}
	if version == "" {
		payload, err := common.Marshal(body)
		return bytes.NewReader(payload), err
	}

	var slots []*vodMaterialSlot
	slotByIdentity := make(map[string]*vodMaterialSlot)
	slotForFile := make(map[int]*vodMaterialSlot)
	kindCounts := make(map[string]int)

	for i, item := range files {
		file, _ := item.(map[string]any)
		if (file["Category"] != "Image" && file["Category"] != "Video") || version == "1.0-lite" {
			continue
		}
		source, _ := file["Url"].(string)
		u, err := url.Parse(source)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, errors.New("invalid material source")
		}
		category := fmt.Sprint(file["Category"])
		kind := "image"
		if category == "Video" {
			kind = "video"
		}
		kindCounts[kind]++
		ordinal := kindCounts[kind]

		cosObj, ok := rc.NormalizedManagedCOSObjectIdentity(source)
		useCOSCache := ok && info.UserId > 0
		identity := category + "\x00" + source
		if useCOSCache {
			identity = category + "\x00cos\x00" + cosObj
		}
		if existing, seen := slotByIdentity[identity]; seen {
			slotForFile[i] = existing
			continue
		}
		slot := &vodMaterialSlot{
			slotIndex:   i,
			category:    category,
			kind:        kind,
			ordinal:     ordinal,
			source:      source,
			cosObj:      cosObj,
			useCOSCache: useCOSCache,
		}
		slotByIdentity[identity] = slot
		slotForFile[i] = slot
		slots = append(slots, slot)
	}

	if len(slots) > 0 {
		proxy := info.ChannelSetting.Proxy
		taskGroup := materialGroup(info.PublicTaskID)

		// Phase 1: issue initial CreateAigcMaterial in deterministic slice order
		// for uncached task-owned materials, failing fast on unary RPC errors.
		for _, slot := range slots {
			if slot.useCOSCache {
				continue
			}
			a.materialOwner = info.PublicTaskID
			createCtx, cancel := context.WithTimeout(reqCtx, vodMaterialPollTimeout)
			// Tencent Pro guide section 4.1 documents False for the domestic
			// no-liveness allowlist. No moderation or liveness is bypassed.
			result, err := callCreateAigcMaterial(createCtx, a.baseURL, a.key, proxy, map[string]any{
				"FileInfo":     map[string]string{"Type": "Url", "Url": slot.source},
				"AssetType":    slot.category,
				"GroupId":      taskGroup,
				"AssetName":    fmt.Sprintf("reference-%d", slot.slotIndex),
				"IsRealPerson": "False",
				"SessionId":    fmt.Sprintf("%s-%d", taskGroup, slot.slotIndex),
			})
			cancel()
			if err != nil {
				var supErr *vodSupplierMaterialError
				if wrapped := wrapVODCreateCallError(slot, err); !errors.As(wrapped, &supErr) {
					return nil, wrapped
				}
				return nil, err
			}
			if result.Response.TaskID == "" {
				return nil, errors.New("material registration omitted task")
			}
			common.SysLog(fmt.Sprintf("video material registration owner=%s group=%s task=%s", info.PublicTaskID, taskGroup, result.Response.TaskID))
			slot.initialTaskID = result.Response.TaskID
		}

		// Phase 2: resolve cached COS slots and await uncached material tasks
		// concurrently across up to vodMaterialMaxConcurrency workers. Once all
		// prefix slots 0..k have settled and slots[k] failed, cancel all higher
		// slots immediately while preserving deterministic lowest-slot attribution.
		batchCtx, cancelBatch := context.WithCancel(reqCtx)
		defer cancelBatch()

		var stateMu sync.Mutex
		markSlotDone := func(slot *vodMaterialSlot, assetID string, err error) {
			stateMu.Lock()
			defer stateMu.Unlock()
			slot.assetID = assetID
			slot.err = err
			slot.done = true
			for _, s := range slots {
				if !s.done {
					return
				}
				if s.err != nil {
					cancelBatch()
					return
				}
			}
		}

		workCh := make(chan *vodMaterialSlot, len(slots))
		for _, slot := range slots {
			workCh <- slot
		}
		close(workCh)

		workers := len(slots)
		if workers > vodMaterialMaxConcurrency {
			workers = vodMaterialMaxConcurrency
		}
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for slot := range workCh {
					assetID, slotErr := a.resolveMaterialSlot(batchCtx, info, taskGroup, slot)
					markSlotDone(slot, assetID, slotErr)
				}
			}()
		}
		wg.Wait()

		for _, slot := range slots {
			if slot.err != nil {
				return nil, slot.err
			}
		}
		for i, item := range files {
			if slot, ok := slotForFile[i]; ok {
				file, _ := item.(map[string]any)
				file["Url"] = "asset://" + slot.assetID
			}
		}
	}

	payload, err := common.Marshal(body)
	return bytes.NewReader(payload), err
}

func (a *TaskAdaptor) resolveMaterialSlot(parentCtx context.Context, info *rc.RelayInfo, taskGroup string, slot *vodMaterialSlot) (string, error) {
	slotCtx, cancel := context.WithTimeout(parentCtx, vodMaterialPollTimeout)
	defer cancel()

	proxy := info.ChannelSetting.Proxy
	if slot.useCOSCache {
		assetID, err := a.resolveCachedCOSMaterial(slotCtx, info, slot)
		if err == nil {
			return assetID, nil
		}
		var supErr *vodSupplierMaterialError
		if errors.As(err, &supErr) {
			return "", supErr.err
		}
		var prepErr *rc.ReferenceAssetPrepError
		if errors.As(err, &prepErr) {
			return "", prepErr
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return "", &rc.ReferenceAssetPrepError{
				Kind:    slot.kind,
				Ordinal: slot.ordinal,
				Err:     fmt.Errorf("reference %s registration timed out", slot.kind),
			}
		}
		return "", &rc.ReferenceAssetPrepError{
			Kind:    slot.kind,
			Ordinal: slot.ordinal,
			Err:     err,
		}
	}

	asset, err := awaitMaterialForKind(slotCtx, a.baseURL, a.key, proxy, slot.initialTaskID, slot.kind)
	if err == nil {
		return asset, nil
	}
	var taskErr *vodMaterialTaskError
	if slotCtx.Err() == nil && errors.As(err, &taskErr) && !isDeterministicVODMaterialFailure(err) {
		session := fmt.Sprintf("%s-%d-1", taskGroup, slot.slotIndex)
		retryRes, createErr := callCreateAigcMaterial(slotCtx, a.baseURL, a.key, proxy, map[string]any{
			"FileInfo":     map[string]string{"Type": "Url", "Url": slot.source},
			"AssetType":    slot.category,
			"GroupId":      taskGroup,
			"AssetName":    fmt.Sprintf("reference-%d", slot.slotIndex),
			"IsRealPerson": "False",
			"SessionId":    session,
		})
		if createErr != nil {
			var supErr *vodSupplierMaterialError
			if wrapped := wrapVODCreateCallError(slot, createErr); !errors.As(wrapped, &supErr) {
				return "", wrapped
			}
			return "", createErr
		}
		if retryRes.Response.TaskID == "" {
			return "", errors.New("material registration omitted task")
		}
		common.SysLog(fmt.Sprintf("video material registration owner=%s group=%s task=%s", info.PublicTaskID, taskGroup, retryRes.Response.TaskID))
		asset, err = awaitMaterialForKind(slotCtx, a.baseURL, a.key, proxy, retryRes.Response.TaskID, slot.kind)
		if err == nil {
			return asset, nil
		}
	}
	detail := enrichVODMaterialFailureDetail(slotCtx, info, slot.kind, slot.source, err)
	return "", &rc.ReferenceAssetPrepError{
		Kind:    slot.kind,
		Ordinal: slot.ordinal,
		Err:     errors.New(detail),
	}
}

func (a *TaskAdaptor) resolveCachedCOSMaterial(ctx context.Context, info *rc.RelayInfo, slot *vodMaterialSlot) (string, error) {
	scopeKey, err := vodMaterialScopeKey(a.baseURL, a.key)
	if err != nil {
		return "", &vodSupplierMaterialError{err: err}
	}
	identityKey := fmt.Sprintf("u=%d|cat=%s|obj=%s", info.UserId, slot.category, slot.cosObj)
	now := vodMaterialNow()
	if matured := globalVODMaterialRegistry.DrainMatureEvictions(scopeKey, now, 4); len(matured) > 0 {
		scheduleVODMaterialGroupCleanups(a.baseURL, a.key, info.ChannelSetting.Proxy, info.PublicTaskID, matured)
	}
	if entry, ok := globalVODMaterialRegistry.Get(scopeKey, identityKey, now); ok && entry.AssetID != "" {
		globalVODMaterialRegistry.PinTaskGroup(info.PublicTaskID, scopeKey, entry.GroupID)
		return entry.AssetID, nil
	}

	proxy := info.ChannelSetting.Proxy
	owner := info.PublicTaskID
	flightKey := scopeKey + "\x00" + identityKey
	entry, err := globalVODMaterialRegistry.DoSingleflightContext(ctx, flightKey, func() (rc.ProviderAssetEntry, error) {
		if cached, ok := globalVODMaterialRegistry.Get(scopeKey, identityKey, vodMaterialNow()); ok && cached.AssetID != "" {
			return cached, nil
		}
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), vodMaterialPollTimeout)
		defer cancel()

		// Globally unique GroupId and SessionId per registration generation prevent
		// cross-instance or post-restart SessionId collisions and generation overlap.
		cmatGroup := rc.NewProviderAssetToken("beefapi-cmat-")
		createdAny := false

		for attempt := 0; attempt < 2; attempt++ {
			session := fmt.Sprintf("%s-%d", cmatGroup, attempt)
			result, createErr := callCreateAigcMaterial(flightCtx, a.baseURL, a.key, proxy, map[string]any{
				"FileInfo":     map[string]string{"Type": "Url", "Url": slot.source},
				"AssetType":    slot.category,
				"GroupId":      cmatGroup,
				"AssetName":    fmt.Sprintf("reference-%d", slot.slotIndex),
				"IsRealPerson": "False",
				"SessionId":    session,
			})
			if createErr != nil {
				if createdAny {
					scheduleVODMaterialGroupCleanup(a.baseURL, a.key, proxy, owner, cmatGroup)
				}
				return rc.ProviderAssetEntry{}, wrapVODCreateCallError(slot, createErr)
			}
			if result.Response.TaskID == "" {
				scheduleVODMaterialGroupCleanup(a.baseURL, a.key, proxy, owner, cmatGroup)
				return rc.ProviderAssetEntry{}, &vodSupplierMaterialError{err: errors.New("material registration omitted task")}
			}
			createdAny = true
			common.SysLog(fmt.Sprintf("video material registration owner=%s group=%s task=%s", owner, cmatGroup, result.Response.TaskID))
			assetID, pollErr := awaitMaterialForKind(flightCtx, a.baseURL, a.key, proxy, result.Response.TaskID, slot.kind)
			if pollErr == nil {
				putNow := vodMaterialNow()
				stored := rc.ProviderAssetEntry{
					ScopeKey:    scopeKey,
					IdentityKey: identityKey,
					AssetID:     assetID,
					GroupID:     cmatGroup,
					CreatedAt:   putNow,
					LastUsedAt:  putNow,
				}
				evicted := globalVODMaterialRegistry.Put(scopeKey, stored, vodMaterialCacheCapacity, putNow)
				scheduleVODMaterialGroupCleanups(a.baseURL, a.key, proxy, owner, evicted)
				return stored, nil
			}
			var taskErr *vodMaterialTaskError
			if attempt == 1 || flightCtx.Err() != nil || !errors.As(pollErr, &taskErr) || isDeterministicVODMaterialFailure(pollErr) {
				detail := enrichVODMaterialFailureDetail(flightCtx, info, slot.kind, slot.source, pollErr)
				scheduleVODMaterialGroupCleanup(a.baseURL, a.key, proxy, owner, cmatGroup)
				return rc.ProviderAssetEntry{}, errors.New(detail)
			}
		}
		return rc.ProviderAssetEntry{}, fmt.Errorf("reference %s registration failed", slot.kind)
	})
	if err != nil {
		return "", err
	}
	globalVODMaterialRegistry.PinTaskGroup(info.PublicTaskID, scopeKey, entry.GroupID)
	return entry.AssetID, nil
}

func enrichVODMaterialFailureDetail(ctx context.Context, info *rc.RelayInfo, kind, source string, err error) string {
	detail := err.Error()
	var taskErr *vodMaterialTaskError
	if errors.As(err, &taskErr) {
		detail = taskErr.Detail()
		if kind == "image" && strings.TrimSpace(taskErr.Message) == "" {
			imageBounds := rc.SeedanceReferenceImageBounds
			if info != nil {
				if spec, ok := ratio_setting.ResolveVideoCapability(info.OriginModelName, info.UsingGroup); ok {
					if resolved, has := rc.ReferenceImageBoundsForSpec(spec); has {
						imageBounds = resolved
					}
				}
			}
			if dimHint := rc.ProbeReferenceImageDimensionsWithBounds(ctx, source, imageBounds); dimHint != "" {
				detail = detail + "; " + dimHint
			}
		}
	}
	return detail
}

func awaitMaterial(ctx context.Context, base, key, proxy, id string) (string, error) {
	return awaitMaterialForKind(ctx, base, key, proxy, id, "image")
}

func awaitMaterialForKind(ctx context.Context, base, key, proxy, id, kind string) (string, error) {
	if kind == "" {
		kind = "image"
	}
	for {
		result, err := callMaterialAPI(ctx, base, key, proxy, "DescribeTaskDetail", map[string]any{"TaskId": id})
		if err == nil {
			task := result.Response.Task
			if task == nil {
				// VOD can acknowledge the original task before its material
				// detail is visible. Keep polling that id, never register again.
				if result.Response.Status == "FINISH" {
					return "", errors.New("completed material query omitted task")
				}
			} else if task.TaskID != id {
				return "", errors.New("material query omitted original task")
			} else {
				switch task.Status {
				case "FINISH":
					if task.ErrCode != 0 || task.ErrCodeExt != "" || !strings.HasPrefix(task.Output.AssetID, "asset-") {
						return "", &vodMaterialTaskError{
							Kind:       kind,
							ErrCode:    task.ErrCode,
							ErrCodeExt: task.ErrCodeExt,
							Message:    rc.SanitizePollFailureReason(task.Message),
						}
					}
					return task.Output.AssetID, nil
				case "WAITING", "PROCESSING":
				default:
					return "", errors.New("unknown material registration status")
				}
			}
		} else if ctx.Err() != nil {
			return "", fmt.Errorf("reference %s registration timed out", kind)
		}
		// Only the original read is retried; a transient query failure never
		// replays registration or the paid video create.
		timer := time.NewTimer(vodMaterialPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", fmt.Errorf("reference %s registration timed out", kind)
		case <-timer.C:
		}
	}
}

// Only task-owned or mature evicted groups are removed. Unknown paid submissions
// keep their materials for reconciliation; cleanup errors never discard a finished video.
func cleanupMaterials(base, key, proxy, taskID string) {
	if taskID == "" {
		return
	}
	globalVODMaterialRegistry.ReleaseTaskPins(taskID)
	cleanupMaterialGroup(base, key, proxy, taskID, materialGroup(taskID))
}

func scheduleVODMaterialGroupCleanups(base, key, proxy, owner string, entries []rc.ProviderAssetEntry) {
	for _, ev := range entries {
		scheduleVODMaterialGroupCleanup(base, key, proxy, owner, ev.GroupID)
	}
}

func scheduleVODMaterialGroupCleanup(base, key, proxy, owner, group string) {
	if group == "" {
		return
	}
	vodMaterialCleanupWG.Add(1)
	go func() {
		defer vodMaterialCleanupWG.Done()
		vodMaterialCleanupSem <- struct{}{}
		defer func() { <-vodMaterialCleanupSem }()
		cleanupMaterialGroup(base, key, proxy, owner, group)
	}()
}

func cleanupMaterialGroup(base, key, proxy, owner, group string) {
	if group == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := callMaterialAPI(ctx, base, key, proxy, "DeleteAigcMaterial", map[string]any{"GroupId": group}); err != nil {
		common.SysError(fmt.Sprintf("video material cleanup required owner=%s group=%s: %v", owner, group, err))
	}
}

// The settlement CAS has persisted the terminal result before this hook runs.
// Malformed/unknown results and losing pollers cannot release input materials.
func (a *TaskAdaptor) AfterTaskSettled(task *model.Task) {
	version := rc.WandVideoVersion(task.Properties.OriginModelName, task.Properties.UpstreamModelName)
	if (!rc.IsWandSeedanceVersion(version) && !rc.IsWandVega15LiteVersion(version)) || (task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure) {
		return
	}
	var result envelope
	if common.Unmarshal(task.Data, &result) != nil || result.Response.Task == nil {
		return
	}
	if result.Response.Task.TaskID != task.GetUpstreamTaskID() || result.Response.Task.Status != "FINISH" {
		return
	}
	cleanupMaterials(a.baseURL, a.key, a.materialProxy, task.TaskID)
}
