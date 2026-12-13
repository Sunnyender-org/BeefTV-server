package doubao

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/singleflight"
)

const (
	arkAssetAPIVersion            = "2024-01-01"
	arkAssetService               = "ark"
	arkAssetDefaultProjectName    = "default"
	arkAssetDefaultGroupName      = "beefapi-shared-aigc"
	arkAssetDefaultGroupDesc      = "BeefAPI managed AIGC reference assets"
	defaultArkAssetGroupType      = "AIGC"
	defaultArkAssetLRUCapacity    = 45
	defaultArkAssetCacheTTL       = 12 * time.Hour
	defaultArkAssetPollTimeout    = 120 * time.Second
	defaultArkAssetPollInterval   = 1 * time.Second
	defaultArkAssetCreateRetries  = 2
	defaultArkAssetRetryInterval  = 500 * time.Millisecond
	defaultArkAssetMaxConcurrency = 4
)

const arkAssetGroupTypeAIGC = defaultArkAssetGroupType

var (
	arkAssetNow                     = time.Now
	arkAssetPollInterval            = defaultArkAssetPollInterval
	arkAssetRetryInterval           = defaultArkAssetRetryInterval
	arkAssetPrepTimeout             = defaultArkAssetPollTimeout
	arkAssetOverseasBridgeURL       = service.BridgeOverseasReferenceMediaURL
	arkAssetLookupCachedOverseasURL = service.LookupCachedOverseasReferenceMediaURL
	arkAssetInvalidateOverseasCache = service.InvalidateOverseasReferenceBridgeURL
	arkAssetHostReferenceImage      = service.HostVideoReferenceImage
	arkAssetImageDimensionProbe     = relaycommon.ProbeReferenceImageDimensionsWithBounds
	arkAssetLRUCapacity             = func() int {
		capVal := common.GetEnvOrDefault("ARK_ASSET_LRU_CAPACITY", defaultArkAssetLRUCapacity)
		if capVal < 1 {
			return 1
		}
		return capVal
	}
)

type arkSkipPolicy uint8

const (
	arkSkipUnknown arkSkipPolicy = iota
	arkSkipSupported
	arkSkipUnsupported
)

type arkAssetAccountState struct {
	groupID              string
	skipPolicy           arkSkipPolicy
	skipProbeDone        chan struct{}
	reclaimCooldownUntil time.Time
	rateLimitedUntil     time.Time
	nextCreateAt         time.Time
}

type arkAssetRegistry struct {
	mu            sync.Mutex
	accounts      map[string]*arkAssetAccountState
	flights       map[string]*arkAssetFlight
	activeFlights sync.WaitGroup
	assets        *relaycommon.ProviderAssetRegistry
	groupFlight   singleflight.Group
	reclaimFlight singleflight.Group
}

var globalArkAssetRegistry = &arkAssetRegistry{
	accounts: make(map[string]*arkAssetAccountState),
	flights:  make(map[string]*arkAssetFlight),
	assets:   relaycommon.NewProviderAssetRegistry(defaultArkAssetCacheTTL),
}

func (r *arkAssetRegistry) ensureAccountLocked(scopeKey string) *arkAssetAccountState {
	state, ok := r.accounts[scopeKey]
	if !ok {
		state = &arkAssetAccountState{}
		r.accounts[scopeKey] = state
	}
	return state
}

func (r *arkAssetRegistry) getAsset(scopeKey, identityKey string, now time.Time) (string, bool) {
	entry, ok := r.assets.Get(scopeKey, identityKey, now)
	if !ok || entry.AssetID == "" {
		return "", false
	}
	return entry.AssetID, true
}

func (r *arkAssetRegistry) putAsset(scopeKey, identityKey, assetID string, capacity int, now time.Time) []string {
	evicted := r.assets.Put(scopeKey, relaycommon.ProviderAssetEntry{
		ScopeKey:    scopeKey,
		IdentityKey: identityKey,
		AssetID:     assetID,
		CreatedAt:   now,
	}, capacity, now)
	if len(evicted) == 0 {
		return nil
	}
	ids := make([]string, 0, len(evicted))
	for _, old := range evicted {
		if old.AssetID != "" && old.AssetID != assetID {
			ids = append(ids, old.AssetID)
		}
	}
	return ids
}

func (r *arkAssetRegistry) evictOldest(scopeKey string) string {
	if old, ok := r.assets.EvictOldest(scopeKey); ok {
		return old.AssetID
	}
	return ""
}

func (r *arkAssetRegistry) deleteAsset(scopeKey, identityKey, assetID string) bool {
	if assetID != "" {
		return r.assets.DeleteIfAssetID(scopeKey, identityKey, assetID)
	}
	r.assets.Delete(scopeKey, identityKey)
	return true
}

func (r *arkAssetRegistry) getGroupID(scopeKey string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if state, ok := r.accounts[scopeKey]; ok {
		return state.groupID
	}
	return ""
}

func (r *arkAssetRegistry) setGroupID(scopeKey, groupID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureAccountLocked(scopeKey).groupID = groupID
}

func (r *arkAssetRegistry) isSkipUnsupported(scopeKey string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if state, ok := r.accounts[scopeKey]; ok {
		return state.skipPolicy == arkSkipUnsupported
	}
	return false
}

func (r *arkAssetRegistry) markSkipUnsupported(scopeKey string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureAccountLocked(scopeKey).skipPolicy = arkSkipUnsupported
}

// acquireSkipProbe deduplicates the cold-account Moderation.Strategy=Skip probe
// per scopeKey so concurrent workers on an account that rejects Skip emit only
// one failing probe instead of N parallel rejections. Once resolved to
// Supported or Unsupported, subsequent calls return immediately without waiting.
func (r *arkAssetRegistry) acquireSkipProbe(ctx context.Context, scopeKey string) (bool, func(arkSkipPolicy), error) {
	for {
		r.mu.Lock()
		state := r.ensureAccountLocked(scopeKey)
		switch state.skipPolicy {
		case arkSkipSupported:
			r.mu.Unlock()
			return true, nil, nil
		case arkSkipUnsupported:
			r.mu.Unlock()
			return false, nil, nil
		}
		if state.skipProbeDone == nil {
			done := make(chan struct{})
			state.skipProbeDone = done
			r.mu.Unlock()
			var once sync.Once
			return true, func(outcome arkSkipPolicy) {
				once.Do(func() {
					r.mu.Lock()
					if st, ok := r.accounts[scopeKey]; ok {
						if outcome != arkSkipUnknown {
							st.skipPolicy = outcome
						}
						if st.skipProbeDone == done {
							st.skipProbeDone = nil
						}
					}
					r.mu.Unlock()
					close(done)
				})
			}, nil
		}
		waitCh := state.skipProbeDone
		r.mu.Unlock()

		select {
		case <-ctx.Done():
			return false, nil, errors.New("ark asset registration timed out")
		case <-waitCh:
		}
	}
}

func supportsArkAssetLibrary(models ...string) bool {
	for _, raw := range models {
		m := strings.ToLower(strings.TrimSpace(raw))
		if m == "" {
			continue
		}
		if relaycommon.BytePlusSeedanceFamily(m) != "" || ratio_setting.SeedancePortraitBase(m) != "" {
			return true
		}
		if strings.Contains(m, "seedance-2-0") || strings.Contains(m, "seedance-2.0") ||
			strings.Contains(m, "seedance-2-5") || strings.Contains(m, "seedance-2.5") {
			return true
		}
	}
	return false
}

func arkAssetIdentityKey(assetType, sourceURL string) string {
	return assetType + "\x00" + normalizeArkAssetSourceURL(sourceURL)
}

func validateNoClientArkAssetRefs(refs []doubaoContentRef) error {
	for i := range refs {
		if strings.HasPrefix(strings.ToLower(refs[i].sourceURL), "asset://") {
			return &relaycommon.ReferenceAssetPrepError{
				Kind:    refs[i].kind,
				Ordinal: refs[i].ordinal,
				Err:     errors.New("client asset:// reference is not allowed on shared asset channel"),
			}
		}
	}
	return nil
}

func (a *TaskAdaptor) prepareArkAssets(c *gin.Context, info *relaycommon.RelayInfo, cfg arkAssetClientConfig, reader io.Reader) (io.Reader, []byte, error) {
	if reader == nil {
		return nil, nil, nil
	}
	rawBytes, err := io.ReadAll(reader)
	if err != nil {
		return nil, nil, err
	}
	if len(bytes.TrimSpace(rawBytes)) == 0 {
		return bytes.NewReader(rawBytes), nil, nil
	}
	var body map[string]any
	if err := common.Unmarshal(rawBytes, &body); err != nil {
		return nil, nil, err
	}
	bodyModel, _ := body["model"].(string)
	originModel, upstreamModel := "", ""
	if info != nil {
		originModel = info.OriginModelName
		upstreamModel = info.UpstreamModelName
	}
	if !supportsArkAssetLibrary(bodyModel, originModel, upstreamModel) {
		return bytes.NewReader(rawBytes), nil, nil
	}

	refs := collectDoubaoContentRefs(body)
	if len(refs) == 0 {
		return bytes.NewReader(rawBytes), nil, nil
	}
	if err := validateNoClientArkAssetRefs(refs); err != nil {
		return nil, nil, err
	}

	reqCtx := context.Background()
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	prepCtx, prepCancel := context.WithTimeout(reqCtx, arkAssetPrepTimeout)
	defer prepCancel()

	allowDirectFallback := !requiresArkAssetLibrary(c, bodyModel, originModel, upstreamModel)
	hostedChanged, err := hostInlineDoubaoContentRefs(prepCtx, refs)
	if err != nil {
		return nil, nil, err
	}
	var directFallback []byte
	if allowDirectFallback {
		if hostedChanged {
			if marshaled, marshalErr := common.Marshal(body); marshalErr == nil {
				directFallback = marshaled
			}
		} else {
			directFallback = rawBytes
		}
	}

	assetIDs, err := registerDoubaoContentAssetRefs(prepCtx, c, info, cfg, refs, allowDirectFallback)
	if err != nil {
		return nil, directFallback, err
	}

	for i := range refs {
		refs[i].mediaMap["url"] = "asset://" + assetIDs[i]
	}

	updated, err := common.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	return bytes.NewReader(updated), nil, nil
}

// hostInlineDoubaoContentRefs converts inline data: URLs in refs to Tencent COS
// HTTPS URLs so BytePlus/Volcengine pulls media directly from COS rather than
// through BeefAPI, and verifies every ref URL is HTTP(S).
func hostInlineDoubaoContentRefs(prepCtx context.Context, refs []doubaoContentRef) (bool, error) {
	hostedData := make(map[string]string)
	hostedChanged := false
	for i := range refs {
		source := refs[i].sourceURL
		if strings.HasPrefix(source, "data:") {
			cacheKey := refs[i].kind + "\x00" + source
			hosted, found := hostedData[cacheKey]
			if !found {
				var hostErr error
				if refs[i].kind == "image" {
					hosted, hostErr = arkAssetHostReferenceImage(prepCtx, source)
				} else {
					hosted, hostErr = service.HostVideoReferenceMedia(prepCtx, source, refs[i].kind)
				}
				if hostErr != nil {
					return hostedChanged, &relaycommon.ReferenceAssetPrepError{
						Kind:    refs[i].kind,
						Ordinal: refs[i].ordinal,
						Err:     fmt.Errorf("reference %s storage unavailable: %w", refs[i].kind, hostErr),
					}
				}
				hostedData[cacheKey] = hosted
			}
			refs[i].sourceURL = hosted
			refs[i].mediaMap["url"] = hosted
			hostedChanged = true
		}
		parsedURL, parseErr := url.Parse(refs[i].sourceURL)
		if parseErr != nil || (parsedURL.Scheme != "https" && parsedURL.Scheme != "http") || parsedURL.Host == "" {
			return hostedChanged, &relaycommon.ReferenceAssetPrepError{
				Kind:    refs[i].kind,
				Ordinal: refs[i].ordinal,
				Err:     errors.New("invalid reference media URL"),
			}
		}
	}
	return hostedChanged, nil
}

func registerDoubaoContentAssetRefs(prepCtx context.Context, c *gin.Context, info *relaycommon.RelayInfo, cfg arkAssetClientConfig, refs []doubaoContentRef, allowDirectFallback bool) ([]string, error) {
	imageBounds := relaycommon.SeedanceReferenceImageBounds
	if spec, ok := relaycommon.RequestVideoCapability(c, info); ok {
		if resolved, has := relaycommon.ReferenceImageBoundsForSpec(spec); has {
			imageBounds = resolved
		}
	}

	assetIDs := make([]string, len(refs))
	if len(refs) == 1 {
		assetID, regErr := registerOrReuseArkAsset(prepCtx, cfg, refs[0].assetType, refs[0].sourceURL, imageBounds, allowDirectFallback)
		if regErr != nil {
			return nil, &relaycommon.ReferenceAssetPrepError{
				Kind:    refs[0].kind,
				Ordinal: refs[0].ordinal,
				Err:     regErr,
			}
		}
		assetIDs[0] = assetID
		return assetIDs, nil
	}

	slotErrs := make([]error, len(refs))
	done := make([]bool, len(refs))
	batchCtx, cancelBatch := context.WithCancel(prepCtx)
	defer cancelBatch()

	var stateMu sync.Mutex
	markDone := func(idx int, assetID string, regErr error) {
		stateMu.Lock()
		defer stateMu.Unlock()
		assetIDs[idx] = assetID
		slotErrs[idx] = regErr
		done[idx] = true
		for i := 0; i < len(refs); i++ {
			if !done[i] {
				return
			}
			if slotErrs[i] != nil {
				cancelBatch()
				return
			}
		}
	}

	workCh := make(chan int, len(refs))
	for i := range refs {
		workCh <- i
	}
	close(workCh)

	workers := len(refs)
	if globalArkAssetRegistry.isRateLimited(cfg.accountScopeKey(), arkAssetNow()) {
		workers = 1
	} else if workers > defaultArkAssetMaxConcurrency {
		workers = defaultArkAssetMaxConcurrency
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for idx := range workCh {
				if batchCtx.Err() != nil {
					if errors.Is(batchCtx.Err(), context.DeadlineExceeded) && globalArkAssetRegistry.isRateLimited(cfg.accountScopeKey(), arkAssetNow()) {
						markDone(idx, "", errArkCreateQueueSaturated)
						continue
					}
					markDone(idx, "", errors.New("ark asset registration timed out"))
					continue
				}
				assetID, regErr := registerOrReuseArkAsset(batchCtx, cfg, refs[idx].assetType, refs[idx].sourceURL, imageBounds, allowDirectFallback)
				markDone(idx, assetID, regErr)
			}
		}()
	}
	wg.Wait()

	for i := range refs {
		if slotErrs[i] != nil {
			return nil, &relaycommon.ReferenceAssetPrepError{
				Kind:    refs[i].kind,
				Ordinal: refs[i].ordinal,
				Err:     slotErrs[i],
			}
		}
		if !done[i] || strings.TrimSpace(assetIDs[i]) == "" {
			return nil, &relaycommon.ReferenceAssetPrepError{
				Kind:    refs[i].kind,
				Ordinal: refs[i].ordinal,
				Err:     errors.New("ark asset registration timed out"),
			}
		}
	}
	return assetIDs, nil
}

func registerOrReuseArkAsset(ctx context.Context, cfg arkAssetClientConfig, assetType, sourceURL string, imageBounds relaycommon.ReferenceImageBounds, allowDirectFallback bool) (string, error) {
	scopeKey := cfg.accountScopeKey()
	identityKey := arkAssetIdentityKey(assetType, sourceURL)
	if cachedID, ok := globalArkAssetRegistry.getAsset(scopeKey, identityKey, arkAssetNow()); ok {
		return cachedID, nil
	}
	if ctx.Err() != nil {
		return "", errors.New("ark asset registration timed out")
	}

	flightKey := fmt.Sprintf("%s\x00%s\x00%t", scopeKey, identityKey, allowDirectFallback)
	return globalArkAssetRegistry.doFlight(ctx, flightKey, func(flightCtx context.Context) (string, error) {
		if cachedID, ok := globalArkAssetRegistry.getAsset(scopeKey, identityKey, arkAssetNow()); ok {
			return cachedID, nil
		}

		groupID, err := ensureArkAssetGroup(flightCtx, cfg)
		if err != nil {
			return "", err
		}

		currentURL := sourceURL
		bridged := false
		startedFromWarmCache := false
		if cfg.region == "ap-southeast-1" && arkAssetLookupCachedOverseasURL != nil {
			if cachedURL, ok := arkAssetLookupCachedOverseasURL(flightCtx, currentURL); ok && strings.TrimSpace(cachedURL) != "" {
				currentURL = strings.TrimSpace(cachedURL)
				bridged = true
				startedFromWarmCache = true
			}
		}

		for pollAttempt := 0; pollAttempt < 2; pollAttempt++ {
			assetID, usedURL, usedBridge, err := createArkAssetWithFallback(flightCtx, cfg, groupID, assetType, currentURL, bridged, identityKey, allowDirectFallback)
			currentURL, bridged = usedURL, usedBridge
			usedBridgedURL := currentURL != sourceURL
			if err != nil {
				if usedBridgedURL && isArkDownloadFailureError(err) {
					if arkAssetInvalidateOverseasCache != nil {
						arkAssetInvalidateOverseasCache(sourceURL)
					}
					if pollAttempt == 0 && startedFromWarmCache && flightCtx.Err() == nil {
						currentURL = sourceURL
						bridged = false
						startedFromWarmCache = false
						common.SysLog(fmt.Sprintf("doubao ark asset create failed on cached r2 bridge, evicted cache and falling back to cos asset_type=%s", assetType))
						continue
					}
				}
				return "", err
			}
			pollErr := awaitArkAssetActive(flightCtx, cfg, assetID)
			if pollErr == nil {
				evicted := globalArkAssetRegistry.putAsset(scopeKey, identityKey, assetID, arkAssetLRUCapacity(), arkAssetNow())
				for _, oldID := range evicted {
					deleteArkAssetBestEffort(cfg, oldID)
				}
				return assetID, nil
			}
			deleteArkAssetBestEffort(cfg, assetID)
			if usedBridgedURL && isArkDownloadFailureError(pollErr) {
				if arkAssetInvalidateOverseasCache != nil {
					arkAssetInvalidateOverseasCache(sourceURL)
				}
				if pollAttempt == 0 && startedFromWarmCache && flightCtx.Err() == nil {
					currentURL = sourceURL
					bridged = false
					startedFromWarmCache = false
					common.SysLog(fmt.Sprintf("doubao ark asset async download failed on cached r2 bridge, evicted cache and falling back to cos asset_type=%s", assetType))
					timer := time.NewTimer(arkAssetRetryInterval)
					select {
					case <-flightCtx.Done():
						timer.Stop()
						return "", pollErr
					case <-timer.C:
					}
					continue
				}
			}
			if pollAttempt == 0 && flightCtx.Err() == nil && isArkTransientDownloadError(pollErr) {
				if !bridged && cfg.region == "ap-southeast-1" && arkAssetOverseasBridgeURL != nil {
					bridged = true
					if bridgedURL, bridgeErr := arkAssetOverseasBridgeURL(flightCtx, currentURL); bridgeErr == nil && strings.TrimSpace(bridgedURL) != "" {
						currentURL = strings.TrimSpace(bridgedURL)
						common.SysLog(fmt.Sprintf("doubao ark asset async download failed on cos, bridged to r2 edge asset_type=%s", assetType))
					} else if bridgeErr != nil {
						common.SysLog(fmt.Sprintf("doubao ark asset async r2 bridge failed asset_type=%s err=%v", assetType, bridgeErr))
					}
				}
				timer := time.NewTimer(arkAssetRetryInterval)
				select {
				case <-flightCtx.Done():
					timer.Stop()
					return "", pollErr
				case <-timer.C:
				}
				continue
			}
			if assetType == "Image" && pollErr.Error() == "ark asset registration failed" && arkAssetImageDimensionProbe != nil {
				if dimDetail := arkAssetImageDimensionProbe(flightCtx, sourceURL, imageBounds); dimDetail != "" {
					pollErr = fmt.Errorf("ark asset registration failed: %s", dimDetail)
				}
			}
			return "", pollErr
		}
		return "", errors.New("ark asset registration failed")
	})
}

func ensureArkAssetGroup(ctx context.Context, cfg arkAssetClientConfig) (string, error) {
	scopeKey := cfg.accountScopeKey()
	if cached := globalArkAssetRegistry.getGroupID(scopeKey); cached != "" {
		return cached, nil
	}
	ch := globalArkAssetRegistry.groupFlight.DoChan(scopeKey, func() (any, error) {
		if cached := globalArkAssetRegistry.getGroupID(scopeKey); cached != "" {
			return cached, nil
		}
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), arkAssetPrepTimeout)
		defer cancel()
		if listResp, err := callArkAssetControlAPI(flightCtx, cfg, "ListAssetGroups", map[string]any{
			"ProjectName": cfg.projectName,
			"Filter":      map[string]any{"GroupType": arkAssetGroupTypeAIGC},
		}); err == nil {
			if existingID := pickExistingArkAssetGroupID(listResp); existingID != "" {
				globalArkAssetRegistry.setGroupID(scopeKey, existingID)
				return existingID, nil
			}
		}
		createResp, err := callArkAssetControlAPI(flightCtx, cfg, "CreateAssetGroup", map[string]any{
			"Name":        arkAssetDefaultGroupName,
			"Description": arkAssetDefaultGroupDesc,
			"GroupType":   arkAssetGroupTypeAIGC,
			"ProjectName": cfg.projectName,
		})
		if err != nil {
			return "", err
		}
		groupID := extractArkResultString(createResp, "Id", "GroupId", "GroupID", "id")
		if groupID == "" {
			return "", errors.New("ark asset group response omitted Id")
		}
		globalArkAssetRegistry.setGroupID(scopeKey, groupID)
		return groupID, nil
	})
	select {
	case <-ctx.Done():
		return "", errors.New("ark asset registration timed out")
	case res := <-ch:
		if res.Err != nil {
			return "", res.Err
		}
		return res.Val.(string), nil
	}
}

func pickExistingArkAssetGroupID(resp map[string]any) string {
	result, _ := resp["Result"].(map[string]any)
	if result == nil {
		return ""
	}
	items, _ := result["Items"].([]any)
	fallback := ""
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if item == nil {
			continue
		}
		id := strings.TrimSpace(fmt.Sprint(item["Id"]))
		if id == "" || id == "<nil>" {
			continue
		}
		groupType := strings.TrimSpace(fmt.Sprint(item["GroupType"]))
		if groupType != "" && !strings.EqualFold(groupType, arkAssetGroupTypeAIGC) {
			continue
		}
		if strings.TrimSpace(fmt.Sprint(item["Name"])) == arkAssetDefaultGroupName {
			return id
		}
		if fallback == "" {
			fallback = id
		}
	}
	return fallback
}

func createArkAssetWithFallback(ctx context.Context, cfg arkAssetClientConfig, groupID, assetType, sourceURL string, bridged bool, identityKey string, allowDirectFallback bool) (string, string, bool, error) {
	scopeKey := cfg.accountScopeKey()
	assetName := arkAssetName(assetType, identityKey)
	currentURL := sourceURL
	basePayload := func(includeSkip bool) map[string]any {
		m := map[string]any{
			"GroupId":     groupID,
			"URL":         currentURL,
			"AssetType":   assetType,
			"Name":        assetName,
			"ProjectName": cfg.projectName,
		}
		if includeSkip {
			m["Moderation"] = map[string]any{"Strategy": "Skip"}
		}
		return m
	}

	maxRateLimitRetries := defaultArkAssetRateLimitRetries
	maxWait := arkAssetQPMMaxWaitFallback
	if !allowDirectFallback {
		maxRateLimitRetries = defaultArkAssetPortraitQPMRetries
		maxWait = arkAssetQPMMaxWaitPortrait
	}

	tryCreate := func(includeSkip bool) (string, error) {
		var lastErr error
		remainingQueueWait := maxWait
		for attempt := 0; ; attempt++ {
			if attempt > 0 {
				wait := arkAssetRetryInterval
				if isArkRateLimitError(lastErr) {
					wait = arkAssetRateLimitRetryDelay(attempt)
				}
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					if lastErr != nil {
						return "", lastErr
					}
					return "", errors.New("ark asset registration timed out")
				case <-timer.C:
				}
			}
			waited, slotErr := globalArkAssetRegistry.reserveCreateSlot(ctx, scopeKey, remainingQueueWait)
			if slotErr != nil {
				if ctx.Err() != nil && lastErr != nil {
					return "", lastErr
				}
				return "", slotErr
			}
			if remainingQueueWait >= 0 {
				remainingQueueWait -= waited
				if remainingQueueWait < 0 {
					remainingQueueWait = 0
				}
			}
			resp, err := callArkAssetControlAPI(ctx, cfg, "CreateAsset", basePayload(includeSkip))
			if err != nil {
				lastErr = err
				if isArkRateLimitError(err) {
					globalArkAssetRegistry.noteRateLimited(scopeKey, arkAssetNow())
					globalArkAssetRegistry.noteFlightRateLimit(ctx, err)
				} else {
					globalArkAssetRegistry.clearFlightRateLimit(ctx)
				}
				retryLimit := defaultArkAssetCreateRetries
				if isArkRateLimitError(err) {
					retryLimit = maxRateLimitRetries
				}
				if attempt < retryLimit && ctx.Err() == nil && isArkTransientCreateError(err) {
					if !bridged && cfg.region == "ap-southeast-1" && (isArkTransientDownloadError(err) || isArkRPCTimeoutError(err)) && arkAssetOverseasBridgeURL != nil {
						bridged = true
						if bridgedURL, bridgeErr := arkAssetOverseasBridgeURL(ctx, currentURL); bridgeErr == nil && strings.TrimSpace(bridgedURL) != "" {
							currentURL = strings.TrimSpace(bridgedURL)
							common.SysLog(fmt.Sprintf("doubao ark asset download failed on cos, bridged to r2 edge asset_type=%s", assetType))
						} else if bridgeErr != nil {
							common.SysLog(fmt.Sprintf("doubao ark asset r2 bridge failed asset_type=%s err=%v", assetType, bridgeErr))
						}
					}
					continue
				}
				return "", err
			}
			globalArkAssetRegistry.clearFlightRateLimit(ctx)
			id := extractArkResultString(resp, "Id", "AssetId", "AssetID", "id")
			if id == "" {
				return "", errors.New("ark asset registration omitted Id")
			}
			return id, nil
		}
	}

	recoverQuota := func(includeSkip bool, createErr error) (string, error) {
		if createErr == nil || !isArkQuotaExceededError(createErr) {
			return "", createErr
		}
		// Reclaim oldest orphaned remote BeefAPI assets first so hot in-memory
		// LRU entries stay cached and restarted processes drain legacy orphans
		// instead of thrashing local eviction on every cache miss.
		if reclaimed := reclaimRemoteArkAssets(ctx, cfg, groupID); reclaimed > 0 {
			id, err := tryCreate(includeSkip)
			if err == nil || !isArkQuotaExceededError(err) {
				return id, err
			}
			createErr = err
		}
		if evictedID := globalArkAssetRegistry.evictOldest(scopeKey); evictedID != "" {
			deleteArkAssetBestEffort(cfg, evictedID)
			return tryCreate(includeSkip)
		}
		return "", createErr
	}

	useSkip, finishSkipProbe, err := globalArkAssetRegistry.acquireSkipProbe(ctx, scopeKey)
	if err != nil {
		return "", currentURL, bridged, err
	}
	if finishSkipProbe != nil {
		defer finishSkipProbe(arkSkipUnknown)
	}
	id, err := tryCreate(useSkip)
	if err != nil && isArkQuotaExceededError(err) {
		id, err = recoverQuota(useSkip, err)
	}
	if err == nil {
		if finishSkipProbe != nil {
			finishSkipProbe(arkSkipSupported)
		}
		return id, currentURL, bridged, nil
	}
	if useSkip && isArkModerationSkipError(err) {
		if finishSkipProbe != nil {
			finishSkipProbe(arkSkipUnsupported)
		} else {
			globalArkAssetRegistry.markSkipUnsupported(scopeKey)
		}
		id, err = tryCreate(false)
		if err != nil && isArkQuotaExceededError(err) {
			id, err = recoverQuota(false, err)
		}
	}
	return id, currentURL, bridged, err
}

func awaitArkAssetActive(ctx context.Context, cfg arkAssetClientConfig, assetID string) error {
	for poll := 0; ; poll++ {
		if poll > 0 {
			timer := time.NewTimer(arkAssetPollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return errors.New("ark asset registration timed out")
			case <-timer.C:
			}
		}
		resp, err := callArkAssetControlAPI(ctx, cfg, "GetAsset", map[string]any{
			"Id":          assetID,
			"ProjectName": cfg.projectName,
		})
		if err == nil {
			status := strings.ToLower(extractArkResultString(resp, "Status", "status"))
			switch status {
			case "active":
				return nil
			case "failed":
				if detail := extractArkAssetFailureDetail(resp); detail != "" {
					return fmt.Errorf("ark asset registration failed: %s", detail)
				}
				return errors.New("ark asset registration failed")
			case "processing", "creating", "pending", "waiting", "":
			default:
				return fmt.Errorf("unknown ark asset status: %s", status)
			}
		} else if ctx.Err() != nil {
			return errors.New("ark asset registration timed out")
		}
	}
}
