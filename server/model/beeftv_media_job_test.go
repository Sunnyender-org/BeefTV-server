package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBeefTVMediaJobMigrationAndIndexes(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &User{})
	counts := map[string]int{}
	for _, m := range primaryMigrationModels() {
		counts[m.Name]++
	}
	require.Equal(t, 1, counts["BeefTVMediaJob"])
	require.Equal(t, 1, counts["BeefTVMediaMonthlyUsage"])

	require.NoError(t, db.AutoMigrate(&BeefTVMediaJob{}, &BeefTVMediaMonthlyUsage{}))
	require.True(t, db.Migrator().HasTable(&BeefTVMediaJob{}))
	require.True(t, db.Migrator().HasTable(&BeefTVMediaMonthlyUsage{}))
	require.True(t, db.Migrator().HasIndex(&BeefTVMediaJob{}, "ux_btv_media_job_req"))
	require.True(t, db.Migrator().HasIndex(&BeefTVMediaMonthlyUsage{}, "ux_btv_media_usage_scope_month"))

	// Multiple NULL request_id rows allowed in same scope
	require.NoError(t, db.Create(&BeefTVMediaJob{
		PublicID:  "mjob_null_1",
		UserID:    1,
		ScopeType: BeefTVMediaScopePersonal,
		ScopeID:   1,
		Operation: BeefTVMediaOpCrop,
	}).Error)
	require.NoError(t, db.Create(&BeefTVMediaJob{
		PublicID:  "mjob_null_2",
		UserID:    1,
		ScopeType: BeefTVMediaScopePersonal,
		ScopeID:   1,
		Operation: BeefTVMediaOpCrop,
	}).Error)

	// Duplicate non-nil request_id in same scope rejected
	req := "req-dup"
	require.NoError(t, db.Create(&BeefTVMediaJob{
		PublicID:  "mjob_req_1",
		UserID:    1,
		ScopeType: BeefTVMediaScopePersonal,
		ScopeID:   1,
		RequestID: &req,
		Operation: BeefTVMediaOpCrop,
	}).Error)
	require.Error(t, db.Create(&BeefTVMediaJob{
		PublicID:  "mjob_req_2",
		UserID:    1,
		ScopeType: BeefTVMediaScopePersonal,
		ScopeID:   1,
		RequestID: &req,
		Operation: BeefTVMediaOpCrop,
	}).Error)
}
