package doubao

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	defaultArkAssetRemoteReclaimBatch     = 10
	defaultArkAssetRemoteReclaimPage      = 50
	defaultArkAssetRemoteReclaimMaxErrors = 3
	defaultArkAssetRemoteReclaimTimeout   = 20 * time.Second
	defaultArkAssetRemoteReclaimCool      = 30 * time.Second
)

var (
	arkAssetRemoteReclaimBatch    = defaultArkAssetRemoteReclaimBatch
	arkAssetRemoteReclaimCooldown = defaultArkAssetRemoteReclaimCool
)

func (r *arkAssetRegistry) containsAssetID(scopeKey, assetID string) bool {
	return r.assets.ContainsAssetID(scopeKey, assetID)
}

func (r *arkAssetRegistry) inReclaimCooldown(scopeKey string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, ok := r.accounts[scopeKey]
	return ok && !state.reclaimCooldownUntil.IsZero() && now.Before(state.reclaimCooldownUntil)
}

func (r *arkAssetRegistry) setReclaimCooldown(scopeKey string, until time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureAccountLocked(scopeKey).reclaimCooldownUntil = until
}

func reclaimRemoteArkAssets(ctx context.Context, cfg arkAssetClientConfig, groupID string) int {
	if strings.TrimSpace(groupID) == "" {
		return 0
	}
	scopeKey := cfg.accountScopeKey()
	if globalArkAssetRegistry.inReclaimCooldown(scopeKey, arkAssetNow()) {
		return 0
	}
	ch := globalArkAssetRegistry.reclaimFlight.DoChan(scopeKey, func() (any, error) {
		if globalArkAssetRegistry.inReclaimCooldown(scopeKey, arkAssetNow()) {
			return 0, nil
		}
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultArkAssetRemoteReclaimTimeout)
		defer cancel()

		// BytePlus/Volcengine Ark ListAssets filters by plural Filter.GroupIds
		// (singular Filter.GroupId is silently ignored server-side).
		listResp, err := callArkAssetControlAPI(flightCtx, cfg, "ListAssets", map[string]any{
			"ProjectName": cfg.projectName,
			"Filter": map[string]any{
				"GroupIds":  []string{groupID},
				"GroupType": arkAssetGroupTypeAIGC,
			},
			"PageNumber": 1,
			"PageSize":   defaultArkAssetRemoteReclaimPage,
			"SortBy":     "CreateTime",
			"SortOrder":  "Asc",
		})
		if err != nil {
			if isArkRateLimitError(err) {
				globalArkAssetRegistry.noteRateLimited(scopeKey, arkAssetNow())
			}
			if arkAssetRemoteReclaimCooldown > 0 {
				globalArkAssetRegistry.setReclaimCooldown(scopeKey, arkAssetNow().Add(arkAssetRemoteReclaimCooldown))
			}
			common.SysError(fmt.Sprintf("doubao ark remote asset list failed group=%s: %v", groupID, err))
			return 0, nil
		}

		candidates := extractReclaimableArkAssetIDs(listResp, scopeKey, groupID)
		batchLimit := arkAssetRemoteReclaimBatch
		if batchLimit < 1 {
			batchLimit = 1
		}
		deleted := 0
		rateLimited := false
		consecutiveErrors := 0
		for _, id := range candidates {
			if deleted >= batchLimit || flightCtx.Err() != nil {
				break
			}
			_, delErr := callArkAssetControlAPI(flightCtx, cfg, "DeleteAsset", map[string]any{
				"Id":          id,
				"ProjectName": cfg.projectName,
			})
			if delErr == nil {
				deleted++
				consecutiveErrors = 0
				continue
			}
			if isArkRateLimitError(delErr) {
				globalArkAssetRegistry.noteRateLimited(scopeKey, arkAssetNow())
				rateLimited = true
				break
			}
			errLower := strings.ToLower(delErr.Error())
			if strings.Contains(errLower, "notfound") || strings.Contains(errLower, "not found") {
				continue
			}
			consecutiveErrors++
			common.SysError(fmt.Sprintf("doubao ark remote asset cleanup failed id=%s: %v", id, delErr))
			if consecutiveErrors >= defaultArkAssetRemoteReclaimMaxErrors {
				break
			}
		}
		if (deleted == 0 || rateLimited || consecutiveErrors >= defaultArkAssetRemoteReclaimMaxErrors) && arkAssetRemoteReclaimCooldown > 0 {
			globalArkAssetRegistry.setReclaimCooldown(scopeKey, arkAssetNow().Add(arkAssetRemoteReclaimCooldown))
		}
		common.SysLog(fmt.Sprintf("doubao ark remote asset reclaim group=%s deleted=%d candidates=%d rate_limited=%t", groupID, deleted, len(candidates), rateLimited))
		return deleted, nil
	})
	select {
	case <-ctx.Done():
		return 0
	case res := <-ch:
		deleted, _ := res.Val.(int)
		return deleted
	}
}

func extractReclaimableArkAssetIDs(resp map[string]any, scopeKey, expectedGroupID string) []string {
	result, _ := resp["Result"].(map[string]any)
	if result == nil {
		return nil
	}
	items, _ := result["Items"].([]any)
	if len(items) == 0 {
		return nil
	}
	ids := make([]string, 0, len(items))
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if item == nil {
			continue
		}
		id := extractArkResultString(item, "Id", "AssetId", "AssetID", "id")
		if id == "" || globalArkAssetRegistry.containsAssetID(scopeKey, id) {
			continue
		}
		if itemGroupID := extractArkResultString(item, "GroupId", "GroupID", "group_id"); itemGroupID != "" && expectedGroupID != "" && itemGroupID != expectedGroupID {
			continue
		}
		name := strings.ToLower(extractArkResultString(item, "Name", "name"))
		if !strings.HasPrefix(name, "beefapi-") {
			continue
		}
		status := strings.ToLower(extractArkResultString(item, "Status", "status"))
		switch status {
		case "processing", "creating", "pending", "waiting":
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

func deleteArkAssetBestEffort(cfg arkAssetClientConfig, assetID string) {
	if strings.TrimSpace(assetID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := callArkAssetControlAPI(ctx, cfg, "DeleteAsset", map[string]any{
		"Id":          assetID,
		"ProjectName": cfg.projectName,
	}); err != nil {
		if isArkRateLimitError(err) {
			globalArkAssetRegistry.noteRateLimited(cfg.accountScopeKey(), arkAssetNow())
		}
		common.SysError(fmt.Sprintf("ark asset cleanup failed id=%s: %v", assetID, err))
	}
}
