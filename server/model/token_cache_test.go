package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

type tokenScriptErrorHook struct {
	failScripts atomic.Bool
	delCalls    atomic.Int64
}

func (h *tokenScriptErrorHook) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	name := strings.ToLower(cmd.Name())
	if name == "del" {
		h.delCalls.Add(1)
	}
	if h.failScripts.Load() && (name == "eval" || name == "evalsha") {
		return ctx, errors.New("ERR simulated transient script failure")
	}
	return ctx, nil
}

func (h *tokenScriptErrorHook) AfterProcess(ctx context.Context, cmd redis.Cmder) error {
	return nil
}

func (h *tokenScriptErrorHook) BeforeProcessPipeline(ctx context.Context, cmds []redis.Cmder) (context.Context, error) {
	return ctx, nil
}

func (h *tokenScriptErrorHook) AfterProcessPipeline(ctx context.Context, cmds []redis.Cmder) error {
	return nil
}

func TestTokenCacheColdRefillAndLiveHashPreservation(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	ctx := context.Background()

	allowIps := "192.0.2.10"
	tok := &Token{
		UserId:         1,
		Name:           "cold-refill-key",
		Key:            "coldrefillkey12345678",
		Status:         common.TokenStatusEnabled,
		CreatedTime:    100,
		AccessedTime:   100,
		ExpiredTime:    -1,
		UnlimitedQuota: false,
		RemainQuota:    10_000_000,
		AllowIps:       &allowIps,
		Group:          "default",
		SiteScope:      WalletMarketDomestic,
	}
	if err := db.Create(tok).Error; err != nil {
		t.Fatalf("create token: %v", err)
	}

	redisKey := tokenCacheKey(tok.Key)
	if common.RDB.Exists(ctx, redisKey).Val() != 0 {
		t.Fatalf("expected cold cache before first lookup")
	}

	// Cold read populates Redis synchronously with TTL and without storing raw secret key.
	loaded, err := GetTokenByKey(tok.Key, false)
	if err != nil {
		t.Fatalf("GetTokenByKey cold miss: %v", err)
	}
	if loaded.RemainQuota != 10_000_000 || loaded.Name != "cold-refill-key" {
		t.Fatalf("unexpected cold-loaded token: %+v", loaded)
	}
	ttl, err := common.RDB.TTL(ctx, redisKey).Result()
	if err != nil || ttl <= 0 {
		t.Fatalf("expected positive TTL after cold refill, got ttl=%v err=%v", ttl, err)
	}
	if storedKey := common.RDB.HGet(ctx, redisKey, "Key").Val(); storedKey != "" {
		t.Fatalf("raw token key must never be stored in Redis hash, got %q", storedKey)
	}

	// Warm hit serves Redis state without touching DB, and cacheSetTokenIfAbsent never overwrites live hash.
	if err := cacheDecrTokenQuota(tok.Key, 2_500_000); err != nil {
		t.Fatalf("cacheDecrTokenQuota: %v", err)
	}
	staleSnapshot := *tok
	staleSnapshot.RemainQuota = 99_999_999
	if err := cacheSetTokenIfAbsent(staleSnapshot); err != nil {
		t.Fatalf("cacheSetTokenIfAbsent: %v", err)
	}
	warm, err := GetTokenByKey(tok.Key, false)
	if err != nil {
		t.Fatalf("GetTokenByKey warm hit: %v", err)
	}
	if warm.RemainQuota != 7_500_000 {
		t.Fatalf("expected live Redis quota 7_500_000 preserved against cold refill, got %d", warm.RemainQuota)
	}
	if warm.Key != tok.Key || warm.AllowIps == nil || *warm.AllowIps != allowIps {
		t.Fatalf("expected decoded key and AllowIps preserved, got %+v", warm)
	}
}

func TestTokenCacheHotPathQuotaDebitCreditAndBatchFlush(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	ctx := context.Background()

	prevBatch := common.BatchUpdateEnabled
	t.Cleanup(func() {
		common.BatchUpdateEnabled = prevBatch
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
		batchUpdateStores[BatchUpdateTypeTokenQuota] = make(map[int]int)
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()
	})

	tok := &Token{
		UserId:         2,
		Name:           "hot-quota-key",
		Key:            "hotquotakey1234567890",
		Status:         common.TokenStatusEnabled,
		CreatedTime:    1,
		AccessedTime:   1,
		ExpiredTime:    -1,
		UnlimitedQuota: false,
		RemainQuota:    10_000_000,
		SiteScope:      WalletMarketDomestic,
	}
	if err := db.Create(tok).Error; err != nil {
		t.Fatalf("create token: %v", err)
	}
	redisKey := tokenCacheKey(tok.Key)

	// 1. Cold cache: DecreaseTokenQuota does not create partial hash.
	common.BatchUpdateEnabled = false
	if err := DecreaseTokenQuota(tok.Id, tok.Key, 1_000_000); err != nil {
		t.Fatalf("DecreaseTokenQuota cold: %v", err)
	}
	if exists := common.RDB.Exists(ctx, redisKey).Val(); exists != 0 {
		t.Fatalf("expected cold debit to leave Redis key absent, got exists=%d", exists)
	}
	loaded, err := GetTokenByKey(tok.Key, false)
	if err != nil || loaded.RemainQuota != 9_000_000 {
		t.Fatalf("expected DB remain_quota=9_000_000 after cold debit, got %+v err=%v", loaded, err)
	}

	// 2. Warm cache immediate mode: debit and refund update DB and live Redis atomically while keeping TTL.
	if err := DecreaseTokenQuota(tok.Id, tok.Key, 2_000_000); err != nil {
		t.Fatalf("DecreaseTokenQuota warm: %v", err)
	}
	if err := IncreaseTokenQuota(tok.Id, tok.Key, 500_000); err != nil {
		t.Fatalf("IncreaseTokenQuota warm: %v", err)
	}
	warm, err := GetTokenByKey(tok.Key, false)
	if err != nil || warm.RemainQuota != 7_500_000 {
		t.Fatalf("expected live Redis remain=7_500_000, got %+v err=%v", warm, err)
	}
	if ttl := common.RDB.TTL(ctx, redisKey).Val(); ttl <= 0 {
		t.Fatalf("expected positive TTL preserved after hot quota updates, got %v", ttl)
	}

	// 3. Script failure on post-commit hot debit falls back to DEL so stale Redis quota is evicted.
	hook := &tokenScriptErrorHook{}
	hook.failScripts.Store(true)
	common.RDB.AddHook(hook)
	if err := DecreaseTokenQuota(tok.Id, tok.Key, 500_000); err != nil {
		t.Fatalf("DecreaseTokenQuota should still succeed on DB commit when Redis fails: %v", err)
	}
	if common.RDB.Exists(ctx, redisKey).Val() != 0 {
		t.Fatalf("expected fallback DEL to evict stale hash after hot debit script failure")
	}
	hook.failScripts.Store(false)
	reloaded, err := GetTokenByKey(tok.Key, false)
	if err != nil || reloaded.RemainQuota != 7_000_000 {
		t.Fatalf("expected DB reload remain=7_000_000 after fallback DEL, got %+v err=%v", reloaded, err)
	}

	// 4. Batch mode: debits/credits update warm Redis immediately and flush to DB cleanly.
	common.BatchUpdateEnabled = true
	if err := DecreaseTokenQuota(tok.Id, tok.Key, 1_500_000); err != nil {
		t.Fatalf("batch DecreaseTokenQuota: %v", err)
	}
	if err := IncreaseTokenQuota(tok.Id, tok.Key, 250_000); err != nil {
		t.Fatalf("batch IncreaseTokenQuota: %v", err)
	}
	cachedBatch, err := GetTokenByKey(tok.Key, false)
	if err != nil || cachedBatch.RemainQuota != 5_750_000 {
		t.Fatalf("expected live batch Redis remain=5_750_000, got %+v err=%v", cachedBatch, err)
	}
	batchUpdate()
	var dbAfterBatch Token
	if err := db.First(&dbAfterBatch, tok.Id).Error; err != nil {
		t.Fatalf("load DB after batch flush: %v", err)
	}
	if dbAfterBatch.RemainQuota != 5_750_000 {
		t.Fatalf("expected DB remain=5_750_000 after batchUpdate, got %d", dbAfterBatch.RemainQuota)
	}
}

func TestTokenCacheAdminMutationsPostCommitClampAndFallback(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	mr := setupDesktopAuthTokenCache(t)
	ctx := context.Background()
	maxQuota := int(1000000000 * common.QuotaPerUnit) // 500_000_000_000_000

	tok := &Token{
		UserId:         3,
		Name:           "admin-ops-key",
		Key:            "adminopskey1234567890",
		Status:         common.TokenStatusEnabled,
		CreatedTime:    1,
		AccessedTime:   1,
		ExpiredTime:    -1,
		UnlimitedQuota: false,
		RemainQuota:    400_000_000_000_000,
		SiteScope:      WalletMarketDomestic,
	}
	if err := db.Create(tok).Error; err != nil {
		t.Fatalf("create token: %v", err)
	}
	redisKey := tokenCacheKey(tok.Key)

	// Cold UpdateWithQuotaDelta must not create a partial hash.
	if err := tok.UpdateWithQuotaDelta(10_000, maxQuota, common.GetTimestamp()); err != nil {
		t.Fatalf("cold UpdateWithQuotaDelta: %v", err)
	}
	if common.RDB.Exists(ctx, redisKey).Val() != 0 {
		t.Fatalf("expected cold UpdateWithQuotaDelta to leave Redis absent")
	}

	// Warm cache, clamp to maxQuota, and verify plain decimal string (no scientific notation).
	if _, err := GetTokenByKey(tok.Key, false); err != nil {
		t.Fatalf("warm cache: %v", err)
	}
	if err := tok.UpdateWithQuotaDelta(200_000_000_000_000, maxQuota, common.GetTimestamp()); err != nil {
		t.Fatalf("clamped UpdateWithQuotaDelta: %v", err)
	}
	rawRemain := common.RDB.HGet(ctx, redisKey, constant.TokenFiledRemainQuota).Val()
	if strings.ContainsAny(rawRemain, "eE+") || rawRemain != "500000000000000" {
		t.Fatalf("expected plain decimal 500000000000000, got %q", rawRemain)
	}

	// UpdateWithoutQuota preserves live Redis quota while updating metadata.
	if err := cacheDecrTokenQuota(tok.Key, 1_000_000); err != nil {
		t.Fatalf("simulate live debit: %v", err)
	}
	tok.Name = "meta-renamed"
	if err := tok.UpdateWithoutQuota(); err != nil {
		t.Fatalf("UpdateWithoutQuota: %v", err)
	}
	afterMeta, err := GetTokenByKey(tok.Key, false)
	if err != nil {
		t.Fatalf("GetTokenByKey after UpdateWithoutQuota: %v", err)
	}
	if afterMeta.Name != "meta-renamed" || afterMeta.RemainQuota != maxQuota-1_000_000 {
		t.Fatalf("expected metadata updated and live quota preserved, got %+v", afterMeta)
	}

	// UpdateStatus revokes in DB even during full Redis outage.
	mr.SetError("ERR simulated redis outage")
	if err := tok.UpdateStatus(common.TokenStatusDisabled); err != nil {
		t.Fatalf("UpdateStatus must commit to DB during Redis outage: %v", err)
	}
	mr.SetError("")
	var dbAfterOutage Token
	if err := db.First(&dbAfterOutage, tok.Id).Error; err != nil {
		t.Fatalf("load DB after outage: %v", err)
	}
	if dbAfterOutage.Status != common.TokenStatusDisabled {
		t.Fatalf("expected DB Status=Disabled(2), got %d", dbAfterOutage.Status)
	}

	// Script failure on UpdateStatus/UpdateWithoutQuota/UpdateWithQuotaDelta falls back to DEL.
	hook := &tokenScriptErrorHook{}
	common.RDB.AddHook(hook)
	hook.failScripts.Store(true)
	if err := tok.UpdateStatus(common.TokenStatusEnabled); err != nil {
		t.Fatalf("UpdateStatus with script failure: %v", err)
	}
	if common.RDB.Exists(ctx, redisKey).Val() != 0 || hook.delCalls.Load() == 0 {
		t.Fatalf("expected fallback DEL on UpdateStatus script failure")
	}
	hook.failScripts.Store(false)

	// UpdateSync / Delete / BatchDeleteTokens invalidate cache post-commit.
	if err := cacheSetToken(*tok); err != nil {
		t.Fatalf("rewarm cache: %v", err)
	}
	tok.Name = "synced-name"
	tok.RemainQuota = 123_456
	if err := tok.UpdateSync(); err != nil {
		t.Fatalf("UpdateSync: %v", err)
	}
	if common.RDB.Exists(ctx, redisKey).Val() != 0 {
		t.Fatalf("expected UpdateSync to invalidate Redis hash post-commit")
	}
	reloaded, err := GetTokenByKey(tok.Key, false)
	if err != nil || reloaded.Name != "synced-name" || reloaded.RemainQuota != 123_456 {
		t.Fatalf("expected DB reload after UpdateSync, got %+v err=%v", reloaded, err)
	}
	if err := tok.Delete(); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if common.RDB.Exists(ctx, redisKey).Val() != 0 {
		t.Fatalf("expected Delete to evict Redis hash")
	}
	if _, err := GetTokenByKey(tok.Key, false); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected gorm.ErrRecordNotFound after Delete, got %v", err)
	}

	// BatchDeleteTokens invalidates all deleted keys.
	tokA := &Token{UserId: 3, Name: "batch-a", Key: "batchdeletekeyA12345", Status: common.TokenStatusEnabled, ExpiredTime: -1, SiteScope: WalletMarketDomestic}
	tokB := &Token{UserId: 3, Name: "batch-b", Key: "batchdeletekeyB12345", Status: common.TokenStatusEnabled, ExpiredTime: -1, SiteScope: WalletMarketDomestic}
	if err := db.Create(tokA).Error; err != nil {
		t.Fatalf("create tokA: %v", err)
	}
	if err := db.Create(tokB).Error; err != nil {
		t.Fatalf("create tokB: %v", err)
	}
	_ = cacheSetToken(*tokA)
	_ = cacheSetToken(*tokB)
	deletedCount, err := BatchDeleteTokens([]int{tokA.Id, tokB.Id}, 3, WalletMarketDomestic)
	if err != nil || deletedCount != 2 {
		t.Fatalf("BatchDeleteTokens: count=%d err=%v", deletedCount, err)
	}
	if common.RDB.Exists(ctx, tokenCacheKey(tokA.Key)).Val() != 0 || common.RDB.Exists(ctx, tokenCacheKey(tokB.Key)).Val() != 0 {
		t.Fatalf("expected BatchDeleteTokens to evict both Redis hashes")
	}
}

func TestTokenCacheRejectsNoTTLAndPartialHashes(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	ctx := context.Background()

	tok := &Token{
		UserId:         4,
		Name:           "nottl-key",
		Key:            "nottlpartialkey123456",
		Status:         common.TokenStatusEnabled,
		CreatedTime:    1,
		AccessedTime:   1,
		ExpiredTime:    -1,
		UnlimitedQuota: false,
		RemainQuota:    30_000_000,
		SiteScope:      WalletMarketGlobal,
	}
	if err := db.Create(tok).Error; err != nil {
		t.Fatalf("create tok: %v", err)
	}
	if err := cacheSetToken(*tok); err != nil {
		t.Fatalf("warm cache: %v", err)
	}
	redisKey := tokenCacheKey(tok.Key)
	if err := common.RDB.HSet(ctx, redisKey, constant.TokenFiledRemainQuota, "999").Err(); err != nil {
		t.Fatalf("poison remain: %v", err)
	}
	if err := common.RDB.Persist(ctx, redisKey).Err(); err != nil {
		t.Fatalf("persist key: %v", err)
	}

	if _, err := cacheGetTokenByKey(tok.Key); err == nil {
		t.Fatalf("expected cacheGetTokenByKey to reject hash without TTL")
	}
	probe := *tok
	OverlayCachedTokenStates([]*Token{&probe})
	if probe.RemainQuota != 30_000_000 {
		t.Fatalf("expected OverlayCachedTokenStates to ignore no-TTL hash, got %d", probe.RemainQuota)
	}
	// GetTokenByKey falls through to DB and repairs the no-TTL hash synchronously.
	reloaded, err := GetTokenByKey(tok.Key, false)
	if err != nil || reloaded.RemainQuota != 30_000_000 {
		t.Fatalf("expected DB reload remain=30_000_000, got %+v err=%v", reloaded, err)
	}
	if ttl := common.RDB.TTL(ctx, redisKey).Val(); ttl <= 0 {
		t.Fatalf("expected repaired TTL > 0 after GetTokenByKey refill, got %v", ttl)
	}

	// Partial hash with TTL but missing core fields is rejected by reads/overlays and left untouched by meta/delta writes.
	if err := common.RDB.Del(ctx, redisKey).Err(); err != nil {
		t.Fatalf("del key: %v", err)
	}
	if err := common.RDB.HSet(ctx, redisKey, map[string]any{
		"Status":         "1",
		"UnlimitedQuota": "false",
	}).Err(); err != nil {
		t.Fatalf("seed partial hash: %v", err)
	}
	if err := common.RDB.Expire(ctx, redisKey, 5*time.Minute).Err(); err != nil {
		t.Fatalf("expire partial hash: %v", err)
	}
	if _, err := cacheGetTokenByKey(tok.Key); err == nil {
		t.Fatalf("expected cacheGetTokenByKey to reject partial hash")
	}
	tok.Name = "partial-meta"
	if err := tok.UpdateWithoutQuota(); err != nil {
		t.Fatalf("UpdateWithoutQuota on partial hash: %v", err)
	}
	if err := tok.UpdateWithQuotaDelta(1_000, int(1000000000*common.QuotaPerUnit), common.GetTimestamp()); err != nil {
		t.Fatalf("UpdateWithQuotaDelta on partial hash: %v", err)
	}
	fields := common.RDB.HGetAll(ctx, redisKey).Val()
	if len(fields) != 2 || fields["Status"] != "1" || fields["UnlimitedQuota"] != "false" {
		t.Fatalf("expected partial hash untouched by meta/delta writes, got %#v", fields)
	}
	// UpdateStatus evicts partial hash immediately.
	if err := tok.UpdateStatus(common.TokenStatusDisabled); err != nil {
		t.Fatalf("UpdateStatus on partial hash: %v", err)
	}
	if common.RDB.Exists(ctx, redisKey).Val() != 0 {
		t.Fatalf("expected UpdateStatus to evict partial hash")
	}
}

func TestTokenCacheManualDisabledPriorityBidirectional(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	ctx := context.Background()
	maxQuota := int(1000000000 * common.QuotaPerUnit)

	cases := []struct {
		name        string
		dbStatus    int
		cacheStatus int
		editQuota   bool
	}{
		{name: "db2_cache1_meta", dbStatus: common.TokenStatusDisabled, cacheStatus: common.TokenStatusEnabled, editQuota: false},
		{name: "db1_cache2_meta", dbStatus: common.TokenStatusEnabled, cacheStatus: common.TokenStatusDisabled, editQuota: false},
		{name: "db2_cache1_delta", dbStatus: common.TokenStatusDisabled, cacheStatus: common.TokenStatusEnabled, editQuota: true},
		{name: "db1_cache2_delta", dbStatus: common.TokenStatusEnabled, cacheStatus: common.TokenStatusDisabled, editQuota: true},
	}

	for idx, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok := &Token{
				UserId:         5,
				Name:           tc.name,
				Key:            fmt.Sprintf("disabledprio%08d", idx+1),
				Status:         tc.dbStatus,
				CreatedTime:    1,
				AccessedTime:   1,
				ExpiredTime:    -1,
				UnlimitedQuota: false,
				RemainQuota:    10_000_000,
				SiteScope:      WalletMarketDomestic,
			}
			if err := db.Create(tok).Error; err != nil {
				t.Fatalf("create token: %v", err)
			}
			cachedSeed := *tok
			cachedSeed.Status = tc.cacheStatus
			if err := cacheSetToken(cachedSeed); err != nil {
				t.Fatalf("warm cache: %v", err)
			}

			tok.Name = tc.name + "-edited"
			if tc.editQuota {
				if err := tok.UpdateWithQuotaDelta(5_000_000, maxQuota, common.GetTimestamp()); err != nil {
					t.Fatalf("UpdateWithQuotaDelta: %v", err)
				}
			} else {
				if err := tok.UpdateWithoutQuota(); err != nil {
					t.Fatalf("UpdateWithoutQuota: %v", err)
				}
			}

			var dbAfter Token
			if err := db.First(&dbAfter, tok.Id).Error; err != nil {
				t.Fatalf("load DB: %v", err)
			}
			if dbAfter.Status != common.TokenStatusDisabled {
				t.Fatalf("expected DB status Disabled(2), got %d", dbAfter.Status)
			}
			rawStatus := common.RDB.HGet(ctx, tokenCacheKey(tok.Key), "Status").Val()
			if rawStatus != strconv.Itoa(common.TokenStatusDisabled) {
				t.Fatalf("expected Redis Status=2, got %q", rawStatus)
			}
		})
	}
}

func TestTokenCacheConcurrentReadsDebitsAndAdminMutations(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	setupDesktopAuthTokenCache(t)

	prevBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = true
	t.Cleanup(func() {
		common.BatchUpdateEnabled = prevBatch
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
		batchUpdateStores[BatchUpdateTypeTokenQuota] = make(map[int]int)
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()
	})

	tok := &Token{
		UserId:         9,
		Name:           "concurrent-key",
		Key:            "concurrenttokencache12",
		Status:         common.TokenStatusEnabled,
		CreatedTime:    1,
		AccessedTime:   1,
		ExpiredTime:    -1,
		UnlimitedQuota: false,
		RemainQuota:    1_000_000,
		SiteScope:      WalletMarketDomestic,
	}
	if err := db.Create(tok).Error; err != nil {
		t.Fatalf("create token: %v", err)
	}
	if err := cacheSetToken(*tok); err != nil {
		t.Fatalf("warm cache: %v", err)
	}

	const debitWorkers = 8
	const debitsPerWorker = 25
	const debitUnit = 100
	errCh := make(chan error, 64)
	var wg sync.WaitGroup

	for w := 0; w < debitWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < debitsPerWorker; i++ {
				if err := DecreaseTokenQuota(tok.Id, tok.Key, debitUnit); err != nil {
					errCh <- fmt.Errorf("DecreaseTokenQuota: %w", err)
					return
				}
			}
		}()
	}

	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				got, err := GetTokenByKey(tok.Key, false)
				if err != nil {
					errCh <- fmt.Errorf("GetTokenByKey: %w", err)
					return
				}
				if got.Id != tok.Id || got.UserId != tok.UserId || got.SiteScope != WalletMarketDomestic {
					errCh <- fmt.Errorf("corrupt cached token read: %+v", got)
					return
				}
				probe := *tok
				OverlayCachedTokenStates([]*Token{&probe})
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 15; i++ {
			edit := *tok
			edit.Name = fmt.Sprintf("concurrent-name-%d", i)
			if err := edit.UpdateWithoutQuota(); err != nil {
				errCh <- fmt.Errorf("UpdateWithoutQuota: %w", err)
				return
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	// Verify exact total debit applied across all concurrent workers in both Redis and DB after batch flush.
	expectedRemain := 1_000_000 - debitWorkers*debitsPerWorker*debitUnit
	cached, err := GetTokenByKey(tok.Key, false)
	if err != nil {
		t.Fatalf("final GetTokenByKey: %v", err)
	}
	if cached.RemainQuota != expectedRemain {
		t.Fatalf("expected exact Redis RemainQuota=%d, got %d", expectedRemain, cached.RemainQuota)
	}
	batchUpdate()
	var dbFinal Token
	if err := db.First(&dbFinal, tok.Id).Error; err != nil {
		t.Fatalf("load dbFinal: %v", err)
	}
	if dbFinal.RemainQuota != expectedRemain {
		t.Fatalf("expected exact DB RemainQuota=%d after batch flush, got %d", expectedRemain, dbFinal.RemainQuota)
	}
}

func TestBatchFlushColdCacheRefillDoesNotOverstateQuota(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	ctx := context.Background()

	prevBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = true
	t.Cleanup(func() {
		common.BatchUpdateEnabled = prevBatch
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
		batchUpdateStores[BatchUpdateTypeTokenQuota] = make(map[int]int)
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()
	})

	tok := &Token{
		UserId:         202,
		Key:            "coldbatchrefillkey1234",
		Name:           "cold-batch-refill",
		Status:         common.TokenStatusEnabled,
		RemainQuota:    10_000_000,
		UnlimitedQuota: false,
		ExpiredTime:    -1,
		SiteScope:      WalletMarketDomestic,
	}
	if err := db.Create(tok).Error; err != nil {
		t.Fatalf("create token: %v", err)
	}
	redisKey := tokenCacheKey(tok.Key)

	// Case A: Cold Redis hash at debit time (-3M queued in batch store) -> cold refill -> batch flush.
	if err := DecreaseTokenQuota(tok.Id, tok.Key, 3_000_000); err != nil {
		t.Fatalf("DecreaseTokenQuota(cold batch): %v", err)
	}
	gotA, err := GetTokenByKey(tok.Key, false)
	if err != nil {
		t.Fatalf("GetTokenByKey cold refill (Case A): %v", err)
	}
	if gotA.RemainQuota != 7_000_000 {
		t.Fatalf("Case A: expected cold refill to include pending -3M -> 7_000_000, got %d", gotA.RemainQuota)
	}
	if raw := common.RDB.HGet(ctx, redisKey, constant.TokenFiledRemainQuota).Val(); raw != "7000000" {
		t.Fatalf("Case A: expected Redis RemainQuota=7000000 before flush, got %q", raw)
	}
	batchUpdate()
	gotAAfterFlush, err := GetTokenByKey(tok.Key, false)
	if err != nil || gotAAfterFlush.RemainQuota != 7_000_000 {
		t.Fatalf("Case A: expected Redis RemainQuota=7_000_000 after flush, got %+v err=%v", gotAAfterFlush, err)
	}
	var dbAfterA Token
	if err := db.First(&dbAfterA, tok.Id).Error; err != nil || dbAfterA.RemainQuota != 7_000_000 {
		t.Fatalf("Case A: expected DB RemainQuota=7_000_000 after flush, got %+v err=%v", dbAfterA, err)
	}

	// Case B: Warm cache debit (7M -> 5M in Redis, -2M queued in batch store) -> cache expires/evicts ->
	// cold refill from pre-flush DB (7M) -> batch flush: Redis and DB must both settle at 5M.
	if err := DecreaseTokenQuota(tok.Id, tok.Key, 2_000_000); err != nil {
		t.Fatalf("DecreaseTokenQuota(warm batch): %v", err)
	}
	if raw := common.RDB.HGet(ctx, redisKey, constant.TokenFiledRemainQuota).Val(); raw != "5000000" {
		t.Fatalf("Case B: expected warm debit Redis RemainQuota=5000000, got %q", raw)
	}
	if err := common.RedisDelKey(redisKey); err != nil {
		t.Fatalf("Case B: simulate expiry/eviction: %v", err)
	}
	gotB, err := GetTokenByKey(tok.Key, false)
	if err != nil {
		t.Fatalf("Case B: GetTokenByKey after eviction: %v", err)
	}
	if gotB.RemainQuota != 5_000_000 {
		t.Fatalf("Case B: expected rebuilt cache RemainQuota=5_000_000 (not 7M), got %d", gotB.RemainQuota)
	}
	batchUpdate()
	gotBAfterFlush, err := GetTokenByKey(tok.Key, false)
	if err != nil || gotBAfterFlush.RemainQuota != 5_000_000 {
		t.Fatalf("Case B: expected Redis RemainQuota=5_000_000 after flush, got %+v err=%v", gotBAfterFlush, err)
	}
	var dbAfterB Token
	if err := db.First(&dbAfterB, tok.Id).Error; err != nil || dbAfterB.RemainQuota != 5_000_000 {
		t.Fatalf("Case B: expected DB RemainQuota=5_000_000 after flush, got %+v err=%v", dbAfterB, err)
	}

	// Case C: Concurrent batch flush overlapping DB SELECT skips cold refill so neither overstated nor double-debited.
	if err := common.RedisDelKey(redisKey); err != nil {
		t.Fatalf("Case C: clear cache: %v", err)
	}
	if err := DecreaseTokenQuota(tok.Id, tok.Key, 1_000_000); err != nil {
		t.Fatalf("Case C: queue debit: %v", err)
	}
	var flushOnce sync.Once
	cbName := "test:overlap_batch_flush_during_select"
	if err := db.Callback().Query().After("gorm:query").Register(cbName, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "tokens" {
			flushOnce.Do(func() { batchUpdate() })
		}
	}); err != nil {
		t.Fatalf("register query callback: %v", err)
	}
	defer func() { _ = db.Callback().Query().Remove(cbName) }()

	if _, err := GetTokenByKey(tok.Key, false); err != nil {
		t.Fatalf("Case C: GetTokenByKey during overlapping flush: %v", err)
	}
	if common.RDB.Exists(ctx, redisKey).Val() != 0 {
		t.Fatalf("Case C: expected overlapping flush to skip cold refill instead of writing stale balance")
	}
	_ = db.Callback().Query().Remove(cbName)
	gotC, err := GetTokenByKey(tok.Key, false)
	if err != nil || gotC.RemainQuota != 4_000_000 {
		t.Fatalf("Case C: expected clean refill after flush RemainQuota=4_000_000, got %+v err=%v", gotC, err)
	}
}

func TestTokenCacheInvalidationFenceNoResurrectionAndDirtyRecovery(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	mr := setupDesktopAuthTokenCache(t)
	ctx := context.Background()

	// (a1) Concurrent UpdateStatus(Disabled) between GetTokenByKey DB SELECT and cold refill must never resurrect Enabled.
	tokDisable := &Token{
		UserId:         205,
		Key:            "fencedisablekey1234567",
		Name:           "fence-disable",
		Status:         common.TokenStatusEnabled,
		RemainQuota:    10_000_000,
		UnlimitedQuota: false,
		ExpiredTime:    -1,
		SiteScope:      WalletMarketDomestic,
	}
	if err := db.Create(tokDisable).Error; err != nil {
		t.Fatalf("create tokDisable: %v", err)
	}
	var disableOnce sync.Once
	disableCB := "test:concurrent_disable_during_select"
	if err := db.Callback().Query().After("gorm:query").Register(disableCB, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "tokens" {
			disableOnce.Do(func() {
				cp := *tokDisable
				_ = cp.UpdateStatus(common.TokenStatusDisabled)
			})
		}
	}); err != nil {
		t.Fatalf("register disable callback: %v", err)
	}
	if _, err := GetTokenByKey(tokDisable.Key, false); err != nil {
		t.Fatalf("GetTokenByKey racing with UpdateStatus: %v", err)
	}
	_ = db.Callback().Query().Remove(disableCB)
	if common.RDB.Exists(ctx, tokenCacheKey(tokDisable.Key)).Val() != 0 {
		t.Fatalf("expected stale cold refill skipped after concurrent UpdateStatus(Disabled)")
	}
	afterDisable, err := GetTokenByKey(tokDisable.Key, false)
	if err != nil || afterDisable.Status != common.TokenStatusDisabled {
		t.Fatalf("expected Disabled(2) after concurrent revoke, got %+v err=%v", afterDisable, err)
	}

	// (a2) Concurrent Delete between GetTokenByKey DB SELECT and cold refill must never resurrect deleted key.
	tokDel := &Token{
		UserId:         206,
		Key:            "fencedeletekey12345678",
		Name:           "fence-delete",
		Status:         common.TokenStatusEnabled,
		RemainQuota:    10_000_000,
		UnlimitedQuota: false,
		ExpiredTime:    -1,
		SiteScope:      WalletMarketDomestic,
	}
	if err := db.Create(tokDel).Error; err != nil {
		t.Fatalf("create tokDel: %v", err)
	}
	var deleteOnce sync.Once
	deleteCB := "test:concurrent_delete_during_select"
	if err := db.Callback().Query().After("gorm:query").Register(deleteCB, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "tokens" {
			deleteOnce.Do(func() {
				cp := *tokDel
				_ = cp.Delete()
			})
		}
	}); err != nil {
		t.Fatalf("register delete callback: %v", err)
	}
	if _, err := GetTokenByKey(tokDel.Key, false); err != nil {
		t.Fatalf("GetTokenByKey racing with Delete: %v", err)
	}
	_ = db.Callback().Query().Remove(deleteCB)
	if common.RDB.Exists(ctx, tokenCacheKey(tokDel.Key)).Val() != 0 {
		t.Fatalf("expected stale cold refill skipped after concurrent Delete")
	}
	if _, err := GetTokenByKey(tokDel.Key, false); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected gorm.ErrRecordNotFound after concurrent Delete, got %v", err)
	}

	// (b) Redis outage causes both DEL retries to fail -> dirty mark prevents stale Enabled hit after Redis recovers.
	tokDirty := &Token{
		UserId:         207,
		Key:            "dirtyrecoverykey123456",
		Name:           "dirty-recovery",
		Status:         common.TokenStatusEnabled,
		RemainQuota:    10_000_000,
		UnlimitedQuota: false,
		ExpiredTime:    -1,
		SiteScope:      WalletMarketDomestic,
	}
	if err := db.Create(tokDirty).Error; err != nil {
		t.Fatalf("create tokDirty: %v", err)
	}
	if err := cacheSetToken(*tokDirty); err != nil {
		t.Fatalf("warm tokDirty: %v", err)
	}
	dirtyRedisKey := tokenCacheKey(tokDirty.Key)
	mr.SetError("ERR simulated redis outage")
	if err := tokDirty.UpdateStatus(common.TokenStatusDisabled); err != nil {
		t.Fatalf("UpdateStatus must commit DB during Redis outage: %v", err)
	}
	// While Redis is still down, GetTokenByKey bypasses Redis and returns authoritative DB Disabled(2).
	duringOutage, err := GetTokenByKey(tokDirty.Key, false)
	if err != nil || duringOutage.Status != common.TokenStatusDisabled {
		t.Fatalf("expected Disabled(2) from DB during outage, got %+v err=%v", duringOutage, err)
	}
	// Once Redis recovers, stale Enabled(1) is still sitting in Redis until dirty eviction runs.
	mr.SetError("")
	if raw := common.RDB.HGet(ctx, dirtyRedisKey, "Status").Val(); raw != "1" {
		t.Fatalf("expected stale Status=1 in Redis right after outage recovery, got %q", raw)
	}
	afterRecovery, err := GetTokenByKey(tokDirty.Key, false)
	if err != nil || afterRecovery.Status != common.TokenStatusDisabled {
		t.Fatalf("expected dirty eviction + DB Disabled(2) after recovery, got %+v err=%v", afterRecovery, err)
	}
	if raw := common.RDB.HGet(ctx, dirtyRedisKey, "Status").Val(); raw != "2" {
		t.Fatalf("expected Redis hash refreshed to Status=2 after dirty eviction, got %q", raw)
	}
}

func TestUpdateWithQuotaDeltaMidTxRebuildNeverDoubleAppliesDelta(t *testing.T) {
	db := setupDesktopAuthModelTestDB(t)
	setupDesktopAuthTokenCache(t)
	ctx := context.Background()
	maxQuota := int(1000000000 * common.QuotaPerUnit)

	tok := &Token{
		UserId:         208,
		Key:            "midtxrebuildkey1234567",
		Name:           "midtx-rebuild",
		Status:         common.TokenStatusEnabled,
		RemainQuota:    10_000_000,
		UnlimitedQuota: false,
		ExpiredTime:    -1,
		SiteScope:      WalletMarketDomestic,
	}
	if err := db.Create(tok).Error; err != nil {
		t.Fatalf("create tok: %v", err)
	}
	if _, err := GetTokenByKey(tok.Key, false); err != nil {
		t.Fatalf("warm cache: %v", err)
	}
	redisKey := tokenCacheKey(tok.Key)

	// Simulate cache deletion and rebuild (new _cache_gen) during UpdateWithQuotaDelta's SQL transaction.
	var rebuildOnce sync.Once
	rebuildCB := "test:rebuild_cache_during_quota_delta_tx"
	if err := db.Callback().Update().After("gorm:update").Register(rebuildCB, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "tokens" {
			rebuildOnce.Do(func() {
				_ = common.RedisDelKey(redisKey)
				rebuilt := *tok
				rebuilt.RemainQuota = 15_000_000 // already reflects post-SQL delta
				_ = cacheSetTokenIfAbsent(rebuilt)
			})
		}
	}); err != nil {
		t.Fatalf("register rebuild callback: %v", err)
	}
	defer func() { _ = db.Callback().Update().Remove(rebuildCB) }()

	if err := tok.UpdateWithQuotaDelta(5_000_000, maxQuota, common.GetTimestamp()); err != nil {
		t.Fatalf("UpdateWithQuotaDelta: %v", err)
	}
	_ = db.Callback().Update().Remove(rebuildCB)

	// Generation mismatch must evict the rebuilt hash instead of applying +5M a second time (20M).
	if common.RDB.Exists(ctx, redisKey).Val() != 0 {
		t.Fatalf("expected cache_gen mismatch to invalidate rebuilt hash")
	}
	loaded, err := GetTokenByKey(tok.Key, false)
	if err != nil || loaded.RemainQuota != 15_000_000 {
		t.Fatalf("expected exact single delta 15_000_000 (no double-delta), got %+v err=%v", loaded, err)
	}
}
