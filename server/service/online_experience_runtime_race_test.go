package service_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOnlineExperienceRuntimeConcurrentOptionUpdatesUseAtomicSnapshot(t *testing.T) {
	previousDB := model.DB
	previousUsingSQLite := common.UsingSQLite
	previousUsingMySQL := common.UsingMySQL
	previousUsingPostgreSQL := common.UsingPostgreSQL
	common.OptionMapRWMutex.Lock()
	previousOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	model.DB = db
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	restoreOnlineExperienceSetting(t, operation_setting.OnlineExperienceSetting{
		Mode:             operation_setting.OnlineExperienceModeCanary,
		CanaryPercent:    50,
		AllowlistUserIDs: []int{1, 2, 3},
		RolloutVersion:   "race-initial",
	})
	t.Cleanup(func() {
		model.DB = previousDB
		common.UsingSQLite = previousUsingSQLite
		common.UsingMySQL = previousUsingMySQL
		common.UsingPostgreSQL = previousUsingPostgreSQL
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptionMap
		common.OptionMapRWMutex.Unlock()
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	const iterations = 100
	errCh := make(chan error, 1)
	var readers sync.WaitGroup
	for reader := 0; reader < 8; reader++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for i := 0; i < iterations*10; i++ {
				snapshot := operation_setting.GetOnlineExperienceSettingSnapshot()
				if !isCompleteOnlineExperienceAllowlist(snapshot.AllowlistUserIDs) {
					select {
					case errCh <- fmt.Errorf("observed partial allowlist: %v", snapshot.AllowlistUserIDs):
					default:
					}
					return
				}
				service.ResolveOnlineExperienceSurface(42)
			}
		}()
	}

	for i := 0; i < iterations; i++ {
		allowlist := "[1,2,3]"
		version := "race-a"
		if i%2 == 1 {
			allowlist = "[4,5]"
			version = "race-b"
		}
		require.NoError(t, model.UpdateOption("online_experience_setting.allowlist_user_ids", allowlist))
		require.NoError(t, model.UpdateOption("online_experience_setting.rollout_version", version))
	}
	readers.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}
	finalSnapshot := operation_setting.GetOnlineExperienceSettingSnapshot()
	require.Equal(t, []int{4, 5}, finalSnapshot.AllowlistUserIDs)
	require.Equal(t, "race-b", finalSnapshot.RolloutVersion)
}

func isCompleteOnlineExperienceAllowlist(ids []int) bool {
	if len(ids) == 3 {
		return ids[0] == 1 && ids[1] == 2 && ids[2] == 3
	}
	if len(ids) == 2 {
		return ids[0] == 4 && ids[1] == 5
	}
	return false
}
