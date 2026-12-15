package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func setupCloudSyncExtrasTestDB(t *testing.T) {
	t.Helper()
	setupCloudSyncSpacesTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.CloudSyncUserPreferences{},
		&model.CloudSyncCanvasSession{},
	))
}

func TestCloudSyncPreferencesCRUDCASAndIsolation(t *testing.T) {
	setupCloudSyncExtrasTestDB(t)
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

	ctx := context.Background()

	// 1. Initial empty read returns exists=false.
	emptyResp, err := GetCloudSyncPreferences(ctx, 1)
	require.NoError(t, err)
	require.False(t, emptyResp.Exists)
	require.Equal(t, int64(0), emptyResp.Revision)

	// 2. Non-object JSON is rejected.
	_, err = PutCloudSyncPreferences(ctx, 1, CloudSyncPutPreferencesRequest{
		Preferences: json.RawMessage(`["not-an-object"]`),
	})
	var syncErr *CloudSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)

	// 3. Oversized payload (>512 KiB) is rejected with 413.
	huge := `{"instructions":"` + strings.Repeat("a", (512<<10)+16) + `"}`
	_, err = PutCloudSyncPreferences(ctx, 1, CloudSyncPutPreferencesRequest{
		Preferences: json.RawMessage(huge),
	})
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)

	// 4. First valid save creates rev 1.
	p1, err := PutCloudSyncPreferences(ctx, 1, CloudSyncPutPreferencesRequest{
		BaseRevision: 0,
		DeviceName:   "Mac Studio",
		Preferences:  json.RawMessage(`{"theme":"dark","canvasMinimap":true,"instructions":"concise"}`),
	})
	require.NoError(t, err)
	require.True(t, p1.Exists)
	require.Equal(t, int64(1), p1.Revision)
	require.Equal(t, "Mac Studio", p1.LastDeviceName)
	require.NotEmpty(t, p1.ContentHash)

	// 5. Logically identical JSON with different key order is idempotent (no revision bump).
	p1Again, err := PutCloudSyncPreferences(ctx, 1, CloudSyncPutPreferencesRequest{
		BaseRevision: 1,
		DeviceName:   "Windows PC",
		Preferences:  json.RawMessage(`{"instructions":"concise","canvasMinimap":true,"theme":"dark"}`),
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), p1Again.Revision)
	require.Equal(t, p1.ContentHash, p1Again.ContentHash)

	// 6. Stale base_revision returns 409 conflict unless force=true.
	_, err = PutCloudSyncPreferences(ctx, 1, CloudSyncPutPreferencesRequest{
		BaseRevision: 0,
		DeviceName:   "Old Laptop",
		Preferences:  json.RawMessage(`{"theme":"light"}`),
	})
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusConflict, syncErr.HTTPStatus)
	require.Equal(t, "sync_preferences_conflict", syncErr.Code)

	// 7. Force overwrite advances revision cleanly.
	p2, err := PutCloudSyncPreferences(ctx, 1, CloudSyncPutPreferencesRequest{
		BaseRevision: 0,
		Force:        true,
		DeviceName:   "Linux Workstation",
		Preferences:  json.RawMessage(`{"theme":"light","canvasMinimap":false}`),
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), p2.Revision)
	require.Equal(t, "Linux Workstation", p2.LastDeviceName)

	// 8. User isolation: Bob cannot see Alice's preferences.
	bobResp, err := GetCloudSyncPreferences(ctx, 2)
	require.NoError(t, err)
	require.False(t, bobResp.Exists)
}

func TestCloudSyncCanvasSessionsPrivacyCapAndTrashGC(t *testing.T) {
	setupCloudSyncExtrasTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", AffCode: "aff_1", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 2, Username: "bob", DisplayName: "Bob", AffCode: "aff_2", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 3, Username: "charlie", DisplayName: "Charlie", AffCode: "aff_3", Status: common.UserStatusEnabled}).Error)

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

	ctx := context.Background()

	// Create Studio team owned by Alice with Bob as active member.
	team, _, err := model.CreateBeefTVTeamForAdmin(1, "Drama Studio", 5, 30, now)
	require.NoError(t, err)
	_, _, err = model.AdminAddBeefTVTeamMember(model.AdminAddBeefTVTeamMemberParams{
		ActorRole:        common.RoleRootUser,
		TeamPublicID:     team.PublicID,
		TargetUserID:     2,
		Role:             model.BeefTVTeamRoleMember,
		LimitMode:        model.BeefTVLimitModeUnlimited,
		CloudSyncEnabled: true,
	}, now)
	require.NoError(t, err)

	// 1. Uploading a session before the parent canvas exists returns 404.
	_, err = PutCloudSyncCanvasSessionForSpace(ctx, 1, team.PublicID, "canvas_team_1", "durable:11111111-1111-1111-1111-111111111111", CloudSyncPutCanvasSessionRequest{
		Force:     true,
		IsCurrent: true,
		Title:     "Draft",
		TurnCount: 1,
		Payload:   json.RawMessage(`{"schemaVersion":1,"turns":[{"turnId":"t1"}]}`),
	})
	var syncErr *CloudSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusNotFound, syncErr.HTTPStatus)
	require.Equal(t, "sync_canvas_not_found", syncErr.Code)

	// 2. Push the shared team canvas first.
	_, err = PutCloudSyncCanvasForSpace(ctx, 1, team.PublicID, "canvas_team_1", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Episode 1",
		PayloadJSON:  `{"nodes":[]}`,
		DeviceName:   "Alice Mac",
	})
	require.NoError(t, err)

	// 3. Alice and Bob each upload their own assistant sessions on the SAME team canvas.
	aliceSess, err := PutCloudSyncCanvasSessionForSpace(ctx, 1, team.PublicID, "canvas_team_1", "durable:aaaaaaaa-1111-1111-1111-111111111111", CloudSyncPutCanvasSessionRequest{
		Force:      true,
		IsCurrent:  true,
		Title:      "Alice Private Shot Breakdown",
		TurnCount:  3,
		DeviceName: "Alice Mac",
		Payload:    json.RawMessage(`{"schemaVersion":1,"turns":[{"turnId":"alice-1","secretNote":"only-alice"}]}`),
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), aliceSess.Revision)
	require.True(t, aliceSess.IsCurrent)

	bobSess, err := PutCloudSyncCanvasSessionForSpace(ctx, 2, team.PublicID, "canvas_team_1", "durable:bbbbbbbb-2222-2222-2222-222222222222", CloudSyncPutCanvasSessionRequest{
		Force:      true,
		IsCurrent:  true,
		Title:      "Bob Private Audio Notes",
		TurnCount:  2,
		DeviceName: "Bob Win",
		Payload:    json.RawMessage(`{"schemaVersion":1,"turns":[{"turnId":"bob-1","secretNote":"only-bob"}]}`),
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), bobSess.Revision)

	// 4. Privacy check: Bob ONLY sees Bob's session; Alice ONLY sees Alice's; Charlie (non-member) gets 403.
	bobList, err := ListCloudSyncCanvasSessionsForSpace(ctx, 2, team.PublicID, "canvas_team_1", true)
	require.NoError(t, err)
	require.Len(t, bobList.Items, 1)
	require.Equal(t, "durable:bbbbbbbb-2222-2222-2222-222222222222", bobList.Items[0].SessionID)
	require.Contains(t, string(bobList.Items[0].Payload), "only-bob")
	require.NotContains(t, string(bobList.Items[0].Payload), "only-alice")

	aliceSummaryList, err := ListCloudSyncCanvasSessionsForSpace(ctx, 1, team.PublicID, "canvas_team_1", false)
	require.NoError(t, err)
	require.Len(t, aliceSummaryList.Items, 1)
	require.Equal(t, "durable:aaaaaaaa-1111-1111-1111-111111111111", aliceSummaryList.Items[0].SessionID)
	require.Empty(t, aliceSummaryList.Items[0].Payload)

	_, err = ListCloudSyncCanvasSessionsForSpace(ctx, 3, team.PublicID, "canvas_team_1", false)
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)

	// 5. Max 10 sessions per (space, user, canvas) prunes oldest non-current sessions.
	for i := 1; i <= 12; i++ {
		now = now.Add(time.Second)
		sid := fmt.Sprintf("durable:%08d-1111-1111-1111-111111111111", i)
		_, putErr := PutCloudSyncCanvasSessionForSpace(ctx, 1, team.PublicID, "canvas_team_1", sid, CloudSyncPutCanvasSessionRequest{
			Force:     true,
			IsCurrent: i == 12,
			Title:     fmt.Sprintf("Session %d", i),
			TurnCount: i,
			Payload:   json.RawMessage(fmt.Sprintf(`{"schemaVersion":1,"idx":%d}`, i)),
		})
		require.NoError(t, putErr)
	}
	cappedList, err := ListCloudSyncCanvasSessionsForSpace(ctx, 1, team.PublicID, "canvas_team_1", false)
	require.NoError(t, err)
	require.Len(t, cappedList.Items, cloudSyncMaxSessionsPerCanvas)
	require.Equal(t, "durable:00000012-1111-1111-1111-111111111111", cappedList.Items[0].SessionID)
	require.True(t, cappedList.Items[0].IsCurrent)
	for _, item := range cappedList.Items[1:] {
		require.False(t, item.IsCurrent)
	}

	// 6. Delete single session returns deleted=true, then deleted=false for missing or foreign sessions.
	delResp, err := DeleteCloudSyncCanvasSessionForSpace(ctx, 1, team.PublicID, "canvas_team_1", cappedList.Items[1].SessionID)
	require.NoError(t, err)
	require.True(t, delResp.Deleted)

	delMissing, err := DeleteCloudSyncCanvasSessionForSpace(ctx, 1, team.PublicID, "canvas_team_1", cappedList.Items[1].SessionID)
	require.NoError(t, err)
	require.False(t, delMissing.Deleted)

	delForeign, err := DeleteCloudSyncCanvasSessionForSpace(ctx, 1, team.PublicID, "canvas_team_1", "durable:bbbbbbbb-2222-2222-2222-222222222222")
	require.NoError(t, err)
	require.False(t, delForeign.Deleted)

	// 7. Switching is_current preserves previous current session's updated_at (no GORM auto-bump)
	// and prunes the genuinely oldest-updated non-current session.
	var prevCurrentRow model.CloudSyncCanvasSession
	require.NoError(t, model.DB.Where("team_id = ? AND user_id = ? AND canvas_id = ? AND is_current = ?", team.ID, 1, "canvas_team_1", true).First(&prevCurrentRow).Error)
	prevCurrentUpdatedAt := prevCurrentRow.UpdatedAt
	now = now.Add(5 * time.Minute)
	newCurrentID := "durable:99999999-1111-1111-1111-111111111111"
	_, err = PutCloudSyncCanvasSessionForSpace(ctx, 1, team.PublicID, "canvas_team_1", newCurrentID, CloudSyncPutCanvasSessionRequest{
		Force:     true,
		IsCurrent: true,
		Title:     "Newest Active Session",
		TurnCount: 15,
		Payload:   json.RawMessage(`{"schemaVersion":1,"text":"<canvas_changes> & ready"}`),
	})
	require.NoError(t, err)

	var afterSwitchRow model.CloudSyncCanvasSession
	require.NoError(t, model.DB.Where("id = ?", prevCurrentRow.ID).First(&afterSwitchRow).Error)
	require.False(t, afterSwitchRow.IsCurrent)
	require.Equal(t, prevCurrentUpdatedAt, afterSwitchRow.UpdatedAt, "resetting is_current must not bump updated_at")

	// Verify HTML characters (<, >, &) are NOT escaped/bloated during normalization.
	afterList, err := ListCloudSyncCanvasSessionsForSpace(ctx, 1, team.PublicID, "canvas_team_1", true)
	require.NoError(t, err)
	require.Equal(t, newCurrentID, afterList.Items[0].SessionID)
	require.Contains(t, string(afterList.Items[0].Payload), `<canvas_changes> & ready`)
	require.NotContains(t, string(afterList.Items[0].Payload), `\u003c`)

	// 8. Purging trashed team canvas removes BOTH Alice's and Bob's private sessions for that canvas.
	_, err = DeleteCloudSyncCanvasForSpace(ctx, 1, team.PublicID, "canvas_team_1", nil, "Alice Mac")
	require.NoError(t, err)
	purgeResp, err := PurgeCloudSyncTrashForSpace(ctx, 1, team.PublicID)
	require.NoError(t, err)
	require.Equal(t, 1, purgeResp.PurgedCanvases)

	var remainingSessions int64
	require.NoError(t, model.DB.Model(&model.CloudSyncCanvasSession{}).
		Where("team_id = ? AND canvas_id = ?", team.ID, "canvas_team_1").
		Count(&remainingSessions).Error)
	require.Equal(t, int64(0), remainingSessions)

	// 9. Purging personal canvas cleans ONLY owner's personal sessions (team_id=0) and preserves other users' sessions on the same canvas_id.
	_, err = PutCloudSyncCanvasForSpace(ctx, 1, "", "canvas_shared_id", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Alice Personal",
		PayloadJSON:  `{"nodes":[]}`,
		DeviceName:   "Alice Mac",
	})
	require.NoError(t, err)
	_, err = PutCloudSyncCanvasForSpace(ctx, 2, "", "canvas_shared_id", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Bob Personal",
		PayloadJSON:  `{"nodes":[]}`,
		DeviceName:   "Bob Win",
	})
	require.NoError(t, err)
	_, err = PutCloudSyncCanvasSessionForSpace(ctx, 1, "", "canvas_shared_id", "durable:aaaa0001-1111-1111-1111-111111111111", CloudSyncPutCanvasSessionRequest{
		Force: true, IsCurrent: true, Title: "Alice", TurnCount: 1, Payload: json.RawMessage(`{"schemaVersion":1}`),
	})
	require.NoError(t, err)
	_, err = PutCloudSyncCanvasSessionForSpace(ctx, 2, "", "canvas_shared_id", "durable:bbbb0001-1111-1111-1111-111111111111", CloudSyncPutCanvasSessionRequest{
		Force: true, IsCurrent: true, Title: "Bob", TurnCount: 1, Payload: json.RawMessage(`{"schemaVersion":1}`),
	})
	require.NoError(t, err)
	_, err = DeleteCloudSyncCanvasForSpace(ctx, 1, "", "canvas_shared_id", nil, "Alice Mac")
	require.NoError(t, err)
	_, err = PurgeCloudSyncTrashForSpace(ctx, 1, "")
	require.NoError(t, err)

	alicePersonalAfter, err := ListCloudSyncCanvasSessionsForSpace(ctx, 1, "", "canvas_shared_id", false)
	require.NoError(t, err)
	require.Empty(t, alicePersonalAfter.Items)
	bobPersonalAfter, err := ListCloudSyncCanvasSessionsForSpace(ctx, 2, "", "canvas_shared_id", false)
	require.NoError(t, err)
	require.Len(t, bobPersonalAfter.Items, 1)
}

func TestNormalizeCloudSyncJSONObjectNoHTMLEscapeAndPostEncodeLimit(t *testing.T) {
	// Near-limit payload full of '<', '>', '&' must NOT expand 6x when normalized.
	htmlBody := strings.Repeat("<tag>&", 80000) // 480,000 bytes (< 512 KiB)
	raw := json.RawMessage(fmt.Sprintf(`{"prompt":%q}`, htmlBody))
	canonical, _, err := normalizeCloudSyncJSONObject(raw, cloudSyncMaxPreferencesBytes, "empty", "invalid", "too large")
	require.NoError(t, err)
	require.LessOrEqual(t, len(canonical), cloudSyncMaxPreferencesBytes)
	require.Contains(t, canonical, "<tag>&")
	require.NotContains(t, canonical, `\u003c`)

	// Post-encode expansion from U+2028 / invalid UTF-8 bytes must still be caught by the post-encode maxBytes guard.
	// Each raw 0xff byte inside a JSON string expands to 3-byte UTF-8 replacement char U+FFFD when re-encoded.
	rawInvalidUTF8 := append([]byte(`{"x":"`), bytes.Repeat([]byte{0xff}, 40)...)
	rawInvalidUTF8 = append(rawInvalidUTF8, []byte(`"}`)...)
	_, _, err = normalizeCloudSyncJSONObject(json.RawMessage(rawInvalidUTF8), 100, "empty", "invalid", "too large")
	var syncErr *CloudSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)
	require.Equal(t, "sync_payload_too_large", syncErr.Code)
}
