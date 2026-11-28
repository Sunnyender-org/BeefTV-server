package model

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BatchUpdateTypeUserQuota = iota
	BatchUpdateTypeTokenQuota
	BatchUpdateTypeUsedQuota
	BatchUpdateTypeChannelUsedQuota
	BatchUpdateTypeRequestCount
	BatchUpdateTypeChannelUsedQuotaGlobal
	BatchUpdateTypeChannelUsedQuotaEnterprise
	BatchUpdateTypeCount // if you add a new type, you need to add a new map and a new lock
)

var batchUpdateStores []map[int]int
var batchUpdateLocks []sync.Mutex
var batchTokenFlushEpoch atomic.Int64 // even at rest, odd while flushing token quotas to SQL
var batchTokenPendingSeq atomic.Int64 // incremented on every queued token quota delta

func pendingTokenQuotaSnapshot(tokenID int) (delta int, flushEpoch int64, pendingSeq int64) {
	batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
	delta = batchUpdateStores[BatchUpdateTypeTokenQuota][tokenID]
	flushEpoch = batchTokenFlushEpoch.Load()
	pendingSeq = batchTokenPendingSeq.Load()
	batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()
	return delta, flushEpoch, pendingSeq
}

func init() {
	for i := 0; i < BatchUpdateTypeCount; i++ {
		batchUpdateStores = append(batchUpdateStores, make(map[int]int))
		batchUpdateLocks = append(batchUpdateLocks, sync.Mutex{})
	}
}

func InitBatchUpdater() {
	gopool.Go(func() {
		for {
			time.Sleep(time.Duration(common.BatchUpdateInterval) * time.Second)
			batchUpdate()
		}
	})
}

func addNewRecord(type_ int, id int, value int) {
	batchUpdateLocks[type_].Lock()
	defer batchUpdateLocks[type_].Unlock()
	if _, ok := batchUpdateStores[type_][id]; !ok {
		batchUpdateStores[type_][id] = value
	} else {
		batchUpdateStores[type_][id] += value
	}
	if type_ == BatchUpdateTypeTokenQuota {
		batchTokenPendingSeq.Add(1)
	}
}

func batchUpdate() {
	// check if there's any data to update
	hasData := false
	for i := 0; i < BatchUpdateTypeCount; i++ {
		batchUpdateLocks[i].Lock()
		if len(batchUpdateStores[i]) > 0 {
			hasData = true
			batchUpdateLocks[i].Unlock()
			break
		}
		batchUpdateLocks[i].Unlock()
	}

	if !hasData {
		return
	}

	common.SysLog("batch update started")
	for i := 0; i < BatchUpdateTypeCount; i++ {
		batchUpdateLocks[i].Lock()
		store := batchUpdateStores[i]
		batchUpdateStores[i] = make(map[int]int)
		flushingTokens := i == BatchUpdateTypeTokenQuota && len(store) > 0
		if flushingTokens {
			batchTokenFlushEpoch.Add(1)
		}
		batchUpdateLocks[i].Unlock()
		// TODO: maybe we can combine updates with same key?
		for key, value := range store {
			switch i {
			case BatchUpdateTypeUserQuota:
				err := increaseUserQuota(key, value)
				if err != nil {
					common.SysLog("failed to batch update user quota: " + err.Error())
				}
			case BatchUpdateTypeTokenQuota:
				err := increaseTokenQuota(key, value)
				if err != nil {
					common.SysLog("failed to batch update token quota: " + err.Error())
				}
			case BatchUpdateTypeUsedQuota:
				updateUserUsedQuota(key, value)
			case BatchUpdateTypeRequestCount:
				updateUserRequestCount(key, value)
			case BatchUpdateTypeChannelUsedQuota:
				updateChannelUsedQuota(key, value)
			case BatchUpdateTypeChannelUsedQuotaEnterprise:
				updateChannelUsedQuotaColumn(key, "used_quota_enterprise", value)
			case BatchUpdateTypeChannelUsedQuotaGlobal:
				updateChannelUsedQuotaGlobal(key, value)
			}
		}
		if flushingTokens {
			batchTokenFlushEpoch.Add(1)
		}
	}
	common.SysLog("batch update finished")
}

func RecordExist(err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return false, err
}

func shouldUpdateRedis(fromDB bool, err error) bool {
	return common.RedisEnabled && fromDB && err == nil
}

// forUpdateTx acquires a row lock for a read that a funding transaction is
// about to mutate (order completion, redemption, affiliate transfer).
//
// It exists because the legacy GORM v1 row-lock setting is a silent no-op under
// GORM v2: "query_option" is a v1 setting that nothing reads any more, so those
// "locked" reads were plain SELECTs and concurrent webhook deliveries could both
// pass the pending-order check.
//
// MySQL and PostgreSQL emit `SELECT ... FOR UPDATE`. The SQLite driver
// (glebarez/sqlite) drops the clause because SQLite has no row-level locking,
// so SQLite paths must keep their conditional-WHERE / CAS guards — which is why
// every funding path asserts the expected order state inside the same
// transaction rather than relying on the lock alone.
func forUpdateTx(tx *gorm.DB) *gorm.DB {
	if tx == nil {
		return nil
	}
	return tx.Clauses(clause.Locking{Strength: "UPDATE"})
}
