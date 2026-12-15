package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func setupCloudSyncSpacesTestDB(t *testing.T) {
	t.Helper()
	db := setupCloudSyncServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.CloudSyncDownloadUsage{},
		&model.CloudSyncUserOverride{},
		&model.BeefTVMembershipPlan{},
		&model.BeefTVMembership{},
		&model.BeefTVTeam{},
		&model.BeefTVTeamMember{},
		&model.BeefTVTeamInvite{},
		&model.BeefTVTeamWalletLedger{},
	))
	require.NoError(t, model.EnsureCloudSyncSpaceIndexesWithDB(db))
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())

	// Isolate common.OptionMap for tests that mutate live runtime options.
	common.OptionMapRWMutex.Lock()
	prevMap := common.OptionMap
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevMap
		common.OptionMapRWMutex.Unlock()
	})
}

func makeSHA(tag string) string {
	hexChars := "0123456789abcdef"
	out := make([]byte, 64)
	for i := 0; i < 64; i++ {
		b := byte(i)
		if len(tag) > 0 {
			b ^= tag[i%len(tag)]
		}
		out[i] = hexChars[int(b)%16]
	}
	return string(out)
}

func uploadConfirmBlobForSpace(t *testing.T, userID int, teamPublicID string, mock *mockCloudSyncBlobStore, sha string, size int64) error {
	t.Helper()
	presigned, err := PresignCloudSyncBlobUploadForSpace(context.Background(), userID, teamPublicID, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha, SizeBytes: size, MimeType: "image/png"}},
	})
	if err != nil {
		return err
	}
	for _, it := range presigned.Items {
		if !it.Exists {
			mock.SetObject(it.ObjectKey, it.SizeBytes)
		}
	}
	_, err = ConfirmCloudSyncBlobsForSpace(context.Background(), userID, teamPublicID, CloudSyncBlobConfirmRequest{SHA256s: []string{sha}})
	return err
}

func TestCloudSyncMembershipTierQuotasAndOverrides(t *testing.T) {
	setupCloudSyncSpacesTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", AffCode: "aff_1", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 2, Username: "bob", DisplayName: "Bob", AffCode: "aff_2", Status: common.UserStatusEnabled}).Error)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     1 << 30,
		MaxBlobBytes:          500 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	defer restoreStore()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return now })
	defer restoreNow()

	// 1. Free user resolves live Free plan (1 GiB storage, 5 GiB monthly download).
	stFree, err := GetCloudSyncStatusForSpace(context.Background(), 1, "")
	require.NoError(t, err)
	require.Equal(t, model.BeefTVPlanFree, stFree.PlanCode)
	require.Equal(t, int64(1)<<30, stFree.QuotaBytes)
	require.Equal(t, int64(5)<<30, stFree.MonthlyDownloadLimitBytes)
	require.Equal(t, "2026-12", stFree.UsageMonth)

	// 2. Grant Pro -> immediately switches to 50 GiB storage & 100 GiB monthly download.
	_, err = model.AdminGrantBeefTVMembership(model.BeefTVAdminGrantParams{
		OwnerType:    model.BeefTVMembershipOwnerUser,
		UserID:       1,
		PlanCode:     model.BeefTVPlanPro,
		DurationDays: 30,
	}, now)
	require.NoError(t, err)

	stPro, err := GetCloudSyncStatusForSpace(context.Background(), 1, "")
	require.NoError(t, err)
	require.Equal(t, model.BeefTVPlanPro, stPro.PlanCode)
	require.Equal(t, int64(50)<<30, stPro.QuotaBytes)
	require.Equal(t, int64(100)<<30, stPro.MonthlyDownloadLimitBytes)

	// 3. Root custom personal storage override takes precedence over plan.
	customBytes := int64(300) << 30
	_, err = model.UpsertCloudSyncUserOverride(1, customBytes, "VIP 扩容")
	require.NoError(t, err)
	stOverride, err := GetCloudSyncStatusForSpace(context.Background(), 1, "")
	require.NoError(t, err)
	require.Equal(t, customBytes, stOverride.QuotaBytes)

	// 4. Root live-tunes Free plan to 2 GiB -> Bob immediately sees 2 GiB with zero restart.
	twoGiB := int64(2) << 30
	_, err = model.UpdateBeefTVMembershipPlan(model.BeefTVPlanFree, model.BeefTVPlanUpdateInput{
		StorageLimitBytes: &twoGiB,
	})
	require.NoError(t, err)
	stBob, err := GetCloudSyncStatusForSpace(context.Background(), 2, "")
	require.NoError(t, err)
	require.Equal(t, twoGiB, stBob.QuotaBytes)

	// 5. Root live-tunes Pro & Studio plan storage/download -> existing active memberships reflect it immediately
	//    (while clearing Alice's custom override falls back to the newly tuned live Pro quota).
	proNewStorage := int64(80) << 30
	proNewDL := int64(150) << 30
	_, err = model.UpdateBeefTVMembershipPlan(model.BeefTVPlanPro, model.BeefTVPlanUpdateInput{
		StorageLimitBytes:    &proNewStorage,
		MonthlyDownloadBytes: &proNewDL,
	})
	require.NoError(t, err)
	_, err = model.UpsertCloudSyncUserOverride(1, 0, "")
	require.NoError(t, err)
	stProLive, err := GetCloudSyncStatusForSpace(context.Background(), 1, "")
	require.NoError(t, err)
	require.Equal(t, proNewStorage, stProLive.QuotaBytes)
	require.Equal(t, proNewDL, stProLive.MonthlyDownloadLimitBytes)

	team, _, err := model.CreateBeefTVTeamForAdmin(1, "Live Studio", 5, 30, now)
	require.NoError(t, err)
	studioNewStorage := int64(320) << 30
	studioNewDL := int64(2) << 40
	_, err = model.UpdateBeefTVMembershipPlan(model.BeefTVPlanStudio, model.BeefTVPlanUpdateInput{
		StorageLimitBytes:    &studioNewStorage,
		MonthlyDownloadBytes: &studioNewDL,
	})
	require.NoError(t, err)
	stTeamLive, err := GetCloudSyncStatusForSpace(context.Background(), 1, team.PublicID)
	require.NoError(t, err)
	require.Equal(t, studioNewStorage, stTeamLive.QuotaBytes)
	require.Equal(t, studioNewDL, stTeamLive.MonthlyDownloadLimitBytes)
}

func TestCloudSyncPersonalVsTeamSpaceIsolationAndCollaboration(t *testing.T) {
	setupCloudSyncSpacesTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "owner", DisplayName: "Owner", AffCode: "aff_owner", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 2, Username: "member", DisplayName: "Member", AffCode: "aff_member", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 3, Username: "outsider", DisplayName: "Outsider", AffCode: "aff_outsider", Status: common.UserStatusEnabled}).Error)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     1 << 30,
		MaxBlobBytes:          500 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	defer restoreStore()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return now })
	defer restoreNow()

	// Create Studio team owned by user 1, add user 2 with 1000-byte per-member storage cap.
	team, _, err := model.CreateBeefTVTeamForAdmin(1, "影视一队", 5, 30, now)
	require.NoError(t, err)
	_, _, err = model.AdminAddBeefTVTeamMember(model.AdminAddBeefTVTeamMemberParams{
		ActorRole:         common.RoleRootUser,
		TeamPublicID:      team.PublicID,
		TargetUserID:      2,
		Role:              model.BeefTVTeamRoleMember,
		LimitMode:         model.BeefTVLimitModeUnlimited,
		StorageLimitBytes: 1000,
		CloudSyncEnabled:  true,
	}, now)
	require.NoError(t, err)

	// 1. User 1 uploads identical SHA and identical canvas_id to BOTH personal and team spaces.
	sharedSHA := makeSHA("shared_asset")
	require.NoError(t, uploadConfirmBlobForSpace(t, 1, "", mockStore, sharedSHA, 600))
	require.NoError(t, uploadConfirmBlobForSpace(t, 1, team.PublicID, mockStore, sharedSHA, 600))

	manifest := []json.RawMessage{json.RawMessage(fmt.Sprintf(`{"sha256":%q,"size_bytes":600}`, sharedSHA))}
	_, err = PutCloudSyncCanvasForSpace(context.Background(), 1, "", "ep1", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "个人私密分镜",
		PayloadJSON:  `{"nodes":[{"id":"personal"}]}`,
		Resources:    manifest,
	})
	require.NoError(t, err)
	_, err = PutCloudSyncCanvasForSpace(context.Background(), 1, team.PublicID, "ep1", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "团队协作分镜",
		PayloadJSON:  `{"nodes":[{"id":"team"}]}`,
		Resources:    manifest,
	})
	require.NoError(t, err)

	// Verify distinct COS prefixes (u1 vs t{id}).
	personalKey, err := BuildCloudSyncBlobObjectKeyForSpace(0, 1, sharedSHA)
	require.NoError(t, err)
	teamKey, err := BuildCloudSyncBlobObjectKeyForSpace(team.ID, 0, sharedSHA)
	require.NoError(t, err)
	require.NotEqual(t, personalKey, teamKey)
	require.True(t, mockStore.HasObject(personalKey))
	require.True(t, mockStore.HasObject(teamKey))

	// 2. User 2 sees BOTH personal + team in /status.spaces, sees team ep1, can download owner's blob, and cannot see user 1's personal canvas.
	st2, err := GetCloudSyncStatusForSpace(context.Background(), 2, team.PublicID)
	require.NoError(t, err)
	require.Equal(t, CloudSyncSpaceTypeTeam, st2.SpaceType)
	require.Equal(t, team.PublicID, st2.TeamID)
	require.Equal(t, int64(1000), st2.MemberStorageLimitBytes)
	require.Len(t, st2.Spaces, 2)
	require.Equal(t, CloudSyncSpaceTypePersonal, st2.Spaces[0].SpaceType)
	require.Equal(t, CloudSyncSpaceTypeTeam, st2.Spaces[1].SpaceType)

	teamList2, err := ListCloudSyncCanvasesForSpace(context.Background(), 2, team.PublicID, false, 0, "", 20)
	require.NoError(t, err)
	require.Len(t, teamList2.Items, 1)
	require.Equal(t, "团队协作分镜", teamList2.Items[0].Title)

	personalList2, err := ListCloudSyncCanvasesForSpace(context.Background(), 2, "", false, 0, "", 20)
	require.NoError(t, err)
	require.Empty(t, personalList2.Items)

	dl2, err := PresignCloudSyncBlobDownloadForSpace(context.Background(), 2, team.PublicID, CloudSyncBlobPresignDownloadRequest{SHA256s: []string{sharedSHA}})
	require.NoError(t, err)
	require.Contains(t, dl2.URLs, sharedSHA)

	// 3. Outsider (user 3) is strictly rejected from team space.
	_, err = ListCloudSyncCanvasesForSpace(context.Background(), 3, team.PublicID, false, 0, "", 20)
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)

	// 4. Member (user 2) storage cap enforcement (1000 B): 700 B passes, +400 B rejected even though team pool is 200 GiB.
	memberSHA1 := makeSHA("m2_blob1")
	memberSHA2 := makeSHA("m2_blob2")
	require.NoError(t, uploadConfirmBlobForSpace(t, 2, team.PublicID, mockStore, memberSHA1, 700))
	err = uploadConfirmBlobForSpace(t, 2, team.PublicID, mockStore, memberSHA2, 400)
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)
	require.Equal(t, "sync_member_storage_quota_exceeded", syncErr.Code)

	// 5. Regular member cannot purge team trash; owner can.
	_, err = PurgeCloudSyncTrashForSpace(context.Background(), 2, team.PublicID)
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)
	_, err = PurgeCloudSyncTrashForSpace(context.Background(), 1, team.PublicID)
	require.NoError(t, err)

	// 6. Removing user 2 blocks team space immediately while leaving user 2's personal space & team canvases intact.
	require.NoError(t, uploadConfirmBlobForSpace(t, 2, "", mockStore, memberSHA2, 400))
	require.NoError(t, model.RemoveBeefTVTeamMember(team.PublicID, 1, 2))
	_, err = GetCloudSyncStatusForSpace(context.Background(), 2, team.PublicID)
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)

	st2Personal, err := GetCloudSyncStatusForSpace(context.Background(), 2, "")
	require.NoError(t, err)
	require.Equal(t, int64(400), st2Personal.UsedBytes)
	require.Len(t, st2Personal.Spaces, 1) // no longer in any team -> zero switcher clutter

	// 7. Team Studio plan expiry (grace/expired) -> reads still succeed, writes return 402.
	futureGrace := now.Add(35 * 24 * time.Hour)
	restoreFuture := SetCloudSyncNowForTest(func() time.Time { return futureGrace })
	defer restoreFuture()

	_, err = ListCloudSyncCanvasesForSpace(context.Background(), 1, team.PublicID, false, 0, "", 20)
	require.NoError(t, err)
	err = uploadConfirmBlobForSpace(t, 1, team.PublicID, mockStore, makeSHA("expired_write"), 100)
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusPaymentRequired, syncErr.HTTPStatus)
	require.Equal(t, "sync_membership_expired", syncErr.Code)
}

func TestCloudSyncMonthlyDownloadBlockingAndRollover(t *testing.T) {
	setupCloudSyncSpacesTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", Status: common.UserStatusEnabled}).Error)

	// Configure Free plan monthly download cap to 1000 bytes for deterministic test.
	dlCap := int64(1000)
	_, err := model.UpdateBeefTVMembershipPlan(model.BeefTVPlanFree, model.BeefTVPlanUpdateInput{
		MonthlyDownloadBytes: &dlCap,
	})
	require.NoError(t, err)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     1 << 30,
		MaxBlobBytes:          500 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	defer restoreStore()

	curTime := time.Date(2026, 12, 20, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return curTime })
	defer restoreNow()

	sha600 := makeSHA("dl600")
	sha500 := makeSHA("dl500")
	require.NoError(t, uploadConfirmBlobForSpace(t, 1, "", mockStore, sha600, 600))
	require.NoError(t, uploadConfirmBlobForSpace(t, 1, "", mockStore, sha500, 500))

	// First download (600 / 1000) succeeds.
	dl1, err := PresignCloudSyncBlobDownloadForSpace(context.Background(), 1, "", CloudSyncBlobPresignDownloadRequest{SHA256s: []string{sha600}})
	require.NoError(t, err)
	require.Equal(t, int64(600), dl1.MonthlyDownloadUsedBytes)
	require.Equal(t, int64(1000), dl1.MonthlyDownloadLimitBytes)
	require.Contains(t, dl1.URLs, sha600)

	// Second download (600 + 500 > 1000) blocked with HTTP 429 and zero URLs leaked.
	dl2, err := PresignCloudSyncBlobDownloadForSpace(context.Background(), 1, "", CloudSyncBlobPresignDownloadRequest{SHA256s: []string{sha500}})
	require.Nil(t, dl2)
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusTooManyRequests, syncErr.HTTPStatus)
	require.Equal(t, "sync_download_quota_exceeded", syncErr.Code)

	// Status still reports 600 used (failed attempt never charged).
	st, err := GetCloudSyncStatusForSpace(context.Background(), 1, "")
	require.NoError(t, err)
	require.Equal(t, int64(600), st.MonthlyDownloadUsedBytes)

	// Advance into next CST month (2027-01) -> resets cleanly and succeeds.
	curTime = time.Date(2027, 1, 1, 0, 5, 0, 0, time.FixedZone("CST", 8*3600))
	dl3, err := PresignCloudSyncBlobDownloadForSpace(context.Background(), 1, "", CloudSyncBlobPresignDownloadRequest{SHA256s: []string{sha500}})
	require.NoError(t, err)
	require.Equal(t, int64(500), dl3.MonthlyDownloadUsedBytes)
	require.Equal(t, "2027-01", dl3.UsageMonth)
}

func TestCloudSyncLiveAdminOptionsAndGCAcrossSpaces(t *testing.T) {
	setupCloudSyncSpacesTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", AffCode: "aff_1", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 2, Username: "bob", DisplayName: "Bob", AffCode: "aff_2", Status: common.UserStatusEnabled}).Error)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     1 << 30,
		MaxBlobBytes:          500 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	defer restoreStore()

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return now })
	defer restoreNow()

	// Switch to allowlist mode with only user 1.
	modeAllow := CloudSyncAccessModeAllowlist
	allowIDs := []int{1}
	days := 3
	maxMB := 128
	require.NoError(t, UpdateAdminCloudSyncConfig(AdminUpdateCloudSyncConfigRequest{
		AccessMode:         &modeAllow,
		AllowlistUserIDs:   &allowIDs,
		TrashRetentionDays: &days,
		MaxBlobMB:          &maxMB,
	}))

	st1, err := GetCloudSyncStatusForSpace(context.Background(), 1, "")
	require.NoError(t, err)
	require.True(t, st1.Enabled)
	require.Equal(t, 72, st1.TrashRetentionHours)
	require.Equal(t, int64(128)<<20, st1.MaxBlobBytes)

	st2, err := GetCloudSyncStatusForSpace(context.Background(), 2, "")
	require.NoError(t, err)
	require.False(t, st2.Enabled)

	// Switch to disabled -> blocks even user 1 with 503 on write.
	modeDisabled := CloudSyncAccessModeDisabled
	require.NoError(t, UpdateAdminCloudSyncConfig(AdminUpdateCloudSyncConfigRequest{AccessMode: &modeDisabled}))
	_, err = ListCloudSyncCanvasesForSpace(context.Background(), 1, "", false, 0, "", 20)
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusServiceUnavailable, syncErr.HTTPStatus)

	// Re-open and verify GC cleans BOTH personal (0, 1) and team (tid, 0) spaces cleanly.
	modeOpen := CloudSyncAccessModeOpen
	oneDay := 1
	require.NoError(t, UpdateAdminCloudSyncConfig(AdminUpdateCloudSyncConfigRequest{AccessMode: &modeOpen, TrashRetentionDays: &oneDay}))

	team, _, err := model.CreateBeefTVTeamForAdmin(1, "GC测试队", 5, 30, now)
	require.NoError(t, err)

	shaP := makeSHA("gc_personal")
	shaT := makeSHA("gc_team")
	require.NoError(t, uploadConfirmBlobForSpace(t, 1, "", mockStore, shaP, 500))
	require.NoError(t, uploadConfirmBlobForSpace(t, 1, team.PublicID, mockStore, shaT, 800))

	_, err = PutCloudSyncCanvasForSpace(context.Background(), 1, "", "p_del", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Personal Trash",
		PayloadJSON:  `{"nodes":[]}`,
		Resources:    []json.RawMessage{json.RawMessage(fmt.Sprintf(`{"sha256":%q,"size_bytes":500}`, shaP))},
	})
	require.NoError(t, err)
	_, err = DeleteCloudSyncCanvasForSpace(context.Background(), 1, "", "p_del", nil, "Mac")
	require.NoError(t, err)

	_, err = PutCloudSyncCanvasForSpace(context.Background(), 1, team.PublicID, "t_del", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Team Trash",
		PayloadJSON:  `{"nodes":[]}`,
		Resources:    []json.RawMessage{json.RawMessage(fmt.Sprintf(`{"sha256":%q,"size_bytes":800}`, shaT))},
	})
	require.NoError(t, err)
	_, err = DeleteCloudSyncCanvasForSpace(context.Background(), 1, team.PublicID, "t_del", nil, "Mac")
	require.NoError(t, err)

	gcRes, err := CleanupCloudSyncStorage(context.Background(), now.Add(25*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 2, gcRes.PurgedTrashCanvases)
	require.Equal(t, 2, gcRes.DeletedCOSBlobs)
	require.Equal(t, int64(1300), gcRes.FreedBytes)
}

// TestCloudSyncSpacesQuotaDownloadStress hammers personal spaces and multi-member
// Studio teams concurrently under -race to verify zero quota overruns, zero
// monthly download cap overruns, and strict personal/team isolation.
func TestCloudSyncSpacesQuotaDownloadStress(t *testing.T) {
	setupCloudSyncSpacesTestDB(t)
	for uid := 1; uid <= 6; uid++ {
		require.NoError(t, model.DB.Create(&model.User{
			Id:          uid,
			Username:    fmt.Sprintf("user_%d", uid),
			DisplayName: fmt.Sprintf("User %d", uid),
			AffCode:     fmt.Sprintf("aff_stress_%d", uid),
			Status:      common.UserStatusEnabled,
		}).Error)
	}

	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.FixedZone("CST", 8*3600))
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return now })
	defer restoreNow()

	// Tighten plan caps so concurrent writers & downloaders collide right at the limits.
	freeStorage := int64(1000)
	freeDL := int64(1200)
	studioStorage := int64(2500)
	studioDL := int64(2000)
	_, err := model.UpdateBeefTVMembershipPlan(model.BeefTVPlanFree, model.BeefTVPlanUpdateInput{
		StorageLimitBytes:    &freeStorage,
		MonthlyDownloadBytes: &freeDL,
	})
	require.NoError(t, err)
	_, err = model.UpdateBeefTVMembershipPlan(model.BeefTVPlanStudio, model.BeefTVPlanUpdateInput{
		StorageLimitBytes:    &studioStorage,
		MonthlyDownloadBytes: &studioDL,
	})
	require.NoError(t, err)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     freeStorage,
		MaxBlobBytes:          10 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	defer restoreStore()

	// Team A: owner=1, member=2 (cap 800 B), member=3 (no individual cap).
	teamA, _, err := model.CreateBeefTVTeamForAdmin(1, "并发压测队A", 10, 30, now)
	require.NoError(t, err)
	_, _, err = model.AdminAddBeefTVTeamMember(model.AdminAddBeefTVTeamMemberParams{
		ActorRole:         common.RoleRootUser,
		TeamPublicID:      teamA.PublicID,
		TargetUserID:      2,
		Role:              model.BeefTVTeamRoleMember,
		LimitMode:         model.BeefTVLimitModeUnlimited,
		StorageLimitBytes: 800,
		CloudSyncEnabled:  true,
	}, now)
	require.NoError(t, err)
	_, _, err = model.AdminAddBeefTVTeamMember(model.AdminAddBeefTVTeamMemberParams{
		ActorRole:         common.RoleRootUser,
		TeamPublicID:      teamA.PublicID,
		TargetUserID:      3,
		Role:              model.BeefTVTeamRoleMember,
		LimitMode:         model.BeefTVLimitModeUnlimited,
		StorageLimitBytes: 0,
		CloudSyncEnabled:  true,
	}, now)
	require.NoError(t, err)

	// Seed 1 shared blob in Team A (200 B) and 1 blob in User 4 personal (200 B) for download hammering.
	seedTeamSHA := makeSHA("stress_team_seed")
	seedPersonalSHA := makeSHA("stress_personal_seed")
	require.NoError(t, uploadConfirmBlobForSpace(t, 1, teamA.PublicID, mockStore, seedTeamSHA, 200))
	require.NoError(t, uploadConfirmBlobForSpace(t, 4, "", mockStore, seedPersonalSHA, 200))

	var (
		wg                     sync.WaitGroup
		teamUploadOK           atomic.Int64
		teamUploadQuotaBlocked atomic.Int64
		memberCapBlocked       atomic.Int64
		teamDownloadOK         atomic.Int64
		teamDownloadBlocked    atomic.Int64
		personalUploadOK       atomic.Int64
		personalDownloadOK     atomic.Int64
		personalDownloadBlock  atomic.Int64
		unexpectedErrs         atomic.Int64
	)

	// 18 concurrent team uploaders across users 1, 2, 3 (each trying 300 B unique blob).
	for i := 0; i < 18; i++ {
		uid := (i % 3) + 1
		sha := makeSHA(fmt.Sprintf("team_u%d_i%d", uid, i))
		wg.Add(1)
		go func(u int, digest string) {
			defer wg.Done()
			err := uploadConfirmBlobForSpace(t, u, teamA.PublicID, mockStore, digest, 300)
			if err == nil {
				teamUploadOK.Add(1)
				return
			}
			var se *CloudSyncError
			if errors.As(err, &se) {
				if se.Code == "sync_member_storage_quota_exceeded" {
					memberCapBlocked.Add(1)
					return
				}
				if se.Code == "sync_quota_exceeded" {
					teamUploadQuotaBlocked.Add(1)
					return
				}
			}
			unexpectedErrs.Add(1)
		}(uid, sha)
	}

	// 15 concurrent team downloaders across users 1, 2, 3 (each 200 B; cap = 2000 B -> max 10 allowed).
	for i := 0; i < 15; i++ {
		uid := (i % 3) + 1
		wg.Add(1)
		go func(u int) {
			defer wg.Done()
			_, err := PresignCloudSyncBlobDownloadForSpace(context.Background(), u, teamA.PublicID, CloudSyncBlobPresignDownloadRequest{SHA256s: []string{seedTeamSHA}})
			if err == nil {
				teamDownloadOK.Add(1)
				return
			}
			var se *CloudSyncError
			if errors.As(err, &se) && se.Code == "sync_download_quota_exceeded" {
				teamDownloadBlocked.Add(1)
				return
			}
			unexpectedErrs.Add(1)
		}(uid)
	}

	// 8 concurrent personal uploaders on user 4 (200 B already used; cap = 1000 B -> max 2x300 B more allowed).
	for i := 0; i < 8; i++ {
		sha := makeSHA(fmt.Sprintf("personal_u4_i%d", i))
		wg.Add(1)
		go func(digest string) {
			defer wg.Done()
			err := uploadConfirmBlobForSpace(t, 4, "", mockStore, digest, 300)
			if err == nil {
				personalUploadOK.Add(1)
				return
			}
			var se *CloudSyncError
			if errors.As(err, &se) && se.Code == "sync_quota_exceeded" {
				return
			}
			unexpectedErrs.Add(1)
		}(sha)
	}

	// 10 concurrent personal downloaders on user 4 (each 200 B; cap = 1200 B -> max 6 allowed).
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := PresignCloudSyncBlobDownloadForSpace(context.Background(), 4, "", CloudSyncBlobPresignDownloadRequest{SHA256s: []string{seedPersonalSHA}})
			if err == nil {
				personalDownloadOK.Add(1)
				return
			}
			var se *CloudSyncError
			if errors.As(err, &se) && se.Code == "sync_download_quota_exceeded" {
				personalDownloadBlock.Add(1)
				return
			}
			unexpectedErrs.Add(1)
		}()
	}

	wg.Wait()

	require.Zero(t, unexpectedErrs.Load(), "stress test encountered unexpected errors")

	// Verify exact storage & download invariants with zero overruns.
	teamUsed, _, err := sumCloudSyncSpaceReadyBytes(model.DB, teamA.ID, 0)
	require.NoError(t, err)
	require.LessOrEqual(t, teamUsed, studioStorage, "team shared pool storage exceeded cap")
	require.Equal(t, int64(200)+teamUploadOK.Load()*300, teamUsed)
	require.Greater(t, teamUploadQuotaBlocked.Load()+memberCapBlocked.Load(), int64(0))

	member2Used, err := sumCloudSyncMemberTeamReadyBytes(model.DB, teamA.ID, 2)
	require.NoError(t, err)
	require.LessOrEqual(t, member2Used, int64(800), "member 2 per-member storage cap exceeded")

	teamDLUsed, _, err := getCloudSyncMonthlyDownloadUsage(model.DB, model.CloudSyncScopeTypeTeam, teamA.ID, "2026-12")
	require.NoError(t, err)
	require.Equal(t, int64(2000), teamDLUsed)
	require.Equal(t, int64(10), teamDownloadOK.Load())
	require.Equal(t, int64(5), teamDownloadBlocked.Load())

	p4Used, _, err := sumCloudSyncSpaceReadyBytes(model.DB, 0, 4)
	require.NoError(t, err)
	require.LessOrEqual(t, p4Used, freeStorage, "personal user 4 storage exceeded cap")
	require.Equal(t, int64(200)+personalUploadOK.Load()*300, p4Used)

	p4DLUsed, _, err := getCloudSyncMonthlyDownloadUsage(model.DB, model.CloudSyncScopeTypeUser, 4, "2026-12")
	require.NoError(t, err)
	require.Equal(t, int64(1200), p4DLUsed)
	require.Equal(t, int64(6), personalDownloadOK.Load())
	require.Equal(t, int64(4), personalDownloadBlock.Load())

	t.Logf("STRESS OK: teamUploadOK=%d teamQuotaBlock=%d memberCapBlock=%d teamUsed=%d/%d member2Used=%d/800 teamDL=%d/%d personal4Used=%d/%d personal4DL=%d/%d",
		teamUploadOK.Load(), teamUploadQuotaBlocked.Load(), memberCapBlocked.Load(),
		teamUsed, studioStorage, member2Used, teamDLUsed, studioDL, p4Used, freeStorage, p4DLUsed, freeDL)
}

func TestCloudSyncRevisionHistoryDaysEnforcementAndGC(t *testing.T) {
	setupCloudSyncSpacesTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", AffCode: "aff_h1", Status: common.UserStatusEnabled}).Error)
	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     1 << 30,
		MaxBlobBytes:          500 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	defer restoreStore()

	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	curNow := base
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return curNow })
	defer restoreNow()

	// Free plan retains 7 days of historical revisions.
	_, err := PutCloudSyncCanvasForSpace(context.Background(), 1, "", "hist-c1", CloudSyncPutCanvasRequest{
		BaseRevision: 0, Title: "v1", PayloadJSON: `{"v":1}`,
	})
	require.NoError(t, err)

	curNow = base.Add(5 * 24 * time.Hour)
	_, err = PutCloudSyncCanvasForSpace(context.Background(), 1, "", "hist-c1", CloudSyncPutCanvasRequest{
		BaseRevision: 1, Title: "v2", PayloadJSON: `{"v":2}`,
	})
	require.NoError(t, err)

	// At day 10: rev 1 (10d old) is beyond Free 7d window -> filtered out on list/get and pruned by GC.
	// Rev 2 (5d old) is retained, and even if rev 2 later becomes 25d old as the LATEST revision it is NEVER pruned.
	curNow = base.Add(10 * 24 * time.Hour)
	listBeforeGC, err := ListCloudSyncCanvasRevisionsForSpace(context.Background(), 1, "", "hist-c1", 50)
	require.NoError(t, err)
	require.Len(t, listBeforeGC.Items, 1)
	require.Equal(t, int64(2), listBeforeGC.Items[0].CloudRevision)

	_, err = GetCloudSyncCanvasRevisionForSpace(context.Background(), 1, "", "hist-c1", 1)
	require.Error(t, err)

	gcRes, err := CleanupCloudSyncStorage(context.Background(), curNow)
	require.NoError(t, err)
	require.Equal(t, 1, gcRes.PrunedRevisions)

	// Even at day 30 with no new writes, latest rev 2 MUST survive GC and remain readable.
	curNow = base.Add(30 * 24 * time.Hour)
	gcLater, err := CleanupCloudSyncStorage(context.Background(), curNow)
	require.NoError(t, err)
	require.Equal(t, 0, gcLater.PrunedRevisions)
	rev2, err := GetCloudSyncCanvasRevisionForSpace(context.Background(), 1, "", "hist-c1", 2)
	require.NoError(t, err)
	require.Equal(t, int64(2), rev2.CloudRevision)

	// Grant Pro (30d history): rev pushed at day 30 + rev at day 50 -> both retained (20d <= 30d).
	_, err = model.AdminGrantBeefTVMembership(model.BeefTVAdminGrantParams{
		OwnerType:    model.BeefTVMembershipOwnerUser,
		UserID:       1,
		PlanCode:     model.BeefTVPlanPro,
		DurationDays: 60,
	}, curNow)
	require.NoError(t, err)
	_, err = PutCloudSyncCanvasForSpace(context.Background(), 1, "", "hist-c1", CloudSyncPutCanvasRequest{
		BaseRevision: 2, Title: "v3", PayloadJSON: `{"v":3}`,
	})
	require.NoError(t, err)
	curNow = base.Add(50 * 24 * time.Hour)
	_, err = PutCloudSyncCanvasForSpace(context.Background(), 1, "", "hist-c1", CloudSyncPutCanvasRequest{
		BaseRevision: 3, Title: "v4", PayloadJSON: `{"v":4}`,
	})
	require.NoError(t, err)
	listPro, err := ListCloudSyncCanvasRevisionsForSpace(context.Background(), 1, "", "hist-c1", 50)
	require.NoError(t, err)
	require.Len(t, listPro.Items, 2)
	require.Equal(t, int64(4), listPro.Items[0].CloudRevision)
	require.Equal(t, int64(3), listPro.Items[1].CloudRevision)

	// Custom Studio version_history_days (45d): team push, read, and GC MUST honor plan config (NOT hardcoded 90d).
	customStudioDays := 45
	_, err = model.UpdateBeefTVMembershipPlan(model.BeefTVPlanStudio, model.BeefTVPlanUpdateInput{
		VersionHistoryDays: &customStudioDays,
	})
	require.NoError(t, err)
	team, _, err := model.CreateBeefTVTeamForAdmin(1, "自定义历史天数团队", 5, 180, curNow)
	require.NoError(t, err)
	_, err = PutCloudSyncCanvasForSpace(context.Background(), 1, team.PublicID, "team-hist-1", CloudSyncPutCanvasRequest{
		BaseRevision: 0, Title: "tv1", PayloadJSON: `{"tv":1}`,
	})
	require.NoError(t, err)
	// Advance 20 days -> push rev 2; then advance another 30 days (rev 1 is 50d old > 45d, rev 2 is 30d old <= 45d).
	curNow = curNow.Add(20 * 24 * time.Hour)
	_, err = PutCloudSyncCanvasForSpace(context.Background(), 1, team.PublicID, "team-hist-1", CloudSyncPutCanvasRequest{
		BaseRevision: 1, Title: "tv2", PayloadJSON: `{"tv":2}`,
	})
	require.NoError(t, err)
	curNow = curNow.Add(30 * 24 * time.Hour)
	teamList, err := ListCloudSyncCanvasRevisionsForSpace(context.Background(), 1, team.PublicID, "team-hist-1", 50)
	require.NoError(t, err)
	require.Len(t, teamList.Items, 1)
	require.Equal(t, int64(2), teamList.Items[0].CloudRevision)
	gcTeam, err := CleanupCloudSyncStorage(context.Background(), curNow)
	require.NoError(t, err)
	require.GreaterOrEqual(t, gcTeam.PrunedRevisions, 1)
	var remainingTeamRevs []model.CloudSyncCanvasRevision
	require.NoError(t, model.DB.Where("team_id = ? AND canvas_id = ?", team.ID, "team-hist-1").Find(&remainingTeamRevs).Error)
	require.Len(t, remainingTeamRevs, 1)
	require.Equal(t, int64(2), remainingTeamRevs[0].CloudRevision)
}

func TestCloudSyncFreeTeamAndUnassignedSeatAccessEnforcement(t *testing.T) {
	setupCloudSyncSpacesTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "owner", DisplayName: "Owner", AffCode: "aff_owner", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 2, Username: "member", DisplayName: "Member", AffCode: "aff_member", Status: common.UserStatusEnabled}).Error)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     1 << 30,
		MaxBlobBytes:          500 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	defer restoreStore()

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return now })
	defer restoreNow()

	// 1. Free team (no Studio membership): /status returns plan_status="none", data access fails with sync_team_cloud_not_activated.
	freeTeam, err := model.CreateBeefTVTeamForUser(1, "免费算力协作队", now)
	require.NoError(t, err)
	stFree, err := GetCloudSyncStatusForSpace(context.Background(), 1, freeTeam.PublicID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMembershipStatusNone, stFree.PlanStatus)
	require.False(t, stFree.CanWrite)
	require.False(t, stFree.CloudSyncSeatAssigned)
	require.Zero(t, stFree.QuotaBytes)

	_, err = ListCloudSyncCanvasesForSpace(context.Background(), 1, freeTeam.PublicID, false, 0, "", 20)
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)
	require.Equal(t, "sync_team_cloud_not_activated", syncErr.Code)

	// 2. Studio team: owner uploads a canvas, unseated member gets status with cloud_sync_seat_assigned=false & hidden stats,
	//    and data access fails with 403 sync_team_seat_unassigned.
	studioTeam, _, err := model.CreateBeefTVTeamForAdmin(1, "Studio协作队", 5, 30, now)
	require.NoError(t, err)
	_, _, err = model.AdminAddBeefTVTeamMember(model.AdminAddBeefTVTeamMemberParams{
		ActorRole:        common.RoleRootUser,
		TeamPublicID:     studioTeam.PublicID,
		TargetUserID:     2,
		Role:             model.BeefTVTeamRoleMember,
		CloudSyncEnabled: false,
	}, now)
	require.NoError(t, err)

	_, err = PutCloudSyncCanvasForSpace(context.Background(), 1, studioTeam.PublicID, "ep_studio_1", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "机密团队分镜",
		PayloadJSON:  `{"nodes":[]}`,
	})
	require.NoError(t, err)

	stUnseated, err := GetCloudSyncStatusForSpace(context.Background(), 2, studioTeam.PublicID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMembershipStatusActive, stUnseated.PlanStatus)
	require.False(t, stUnseated.CloudSyncSeatAssigned)
	require.False(t, stUnseated.CanWrite)
	require.Zero(t, stUnseated.CanvasCount, "unseated regular member must not see team canvas count")

	_, err = ListCloudSyncCanvasesForSpace(context.Background(), 2, studioTeam.PublicID, false, 0, "", 20)
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)
	require.Equal(t, "sync_team_seat_unassigned", syncErr.Code)

	// 3. Assign cloud-sync seat to member 2 -> immediately gains full read/write access!
	seatOn := true
	_, err = model.UpdateBeefTVTeamMember(model.BeefTVUpdateMemberParams{
		TeamPublicID:     studioTeam.PublicID,
		ActorUserID:      1,
		TargetUserID:     2,
		CloudSyncEnabled: &seatOn,
	})
	require.NoError(t, err)

	stSeated, err := GetCloudSyncStatusForSpace(context.Background(), 2, studioTeam.PublicID)
	require.NoError(t, err)
	require.True(t, stSeated.CloudSyncSeatAssigned)
	require.True(t, stSeated.CanWrite)
	require.EqualValues(t, 1, stSeated.CanvasCount)

	listSeated, err := ListCloudSyncCanvasesForSpace(context.Background(), 2, studioTeam.PublicID, false, 0, "", 20)
	require.NoError(t, err)
	require.Len(t, listSeated.Items, 1)
}
