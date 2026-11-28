package service

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func publishedHubDraft(t *testing.T, h *SkillHub) SkillHubDraft {
	t.Helper()
	d := readyHubDraft(t, h)
	d, err := h.Submit(context.Background(), d.SubmissionID, 1, d.Revision, d.PreviewDigest, hubID("submit-"))
	require.NoError(t, err)
	return d
}

func TestSkillHubUnlistNotificationsAndDisabledAuthorSubmit(t *testing.T) {
	h := skillHubFixture(t)
	d := publishedHubDraft(t, h)
	require.Equal(t, "published", d.Status)
	require.NotEmpty(t, d.ReleaseID)
	release, err := h.Release(d.SkillID, d.ReleaseID)
	require.NoError(t, err)
	require.Nil(t, release.Review)
	require.Equal(t, "unverified", skillHubVerification(release, "beeftv"))
	require.Equal(t, "unverified", skillHubVerification(release, "codex"))
	require.Equal(t, "unverified", skillHubVerification(release, "portable"))

	requireHubReason(t, h.Unlist(d.SkillID, d.ReleaseID, "", 3), "review_reason_required")
	require.NoError(t, h.Unlist(d.SkillID, d.ReleaseID, "停止分发测试", 3))
	require.NoError(t, h.Unlist(d.SkillID, d.ReleaseID, "Repeat", 3))
	notifications, err := h.Notifications(1)
	require.NoError(t, err)
	require.EqualValues(t, 1, notifications.UnreadCount)
	require.Len(t, notifications.Items, 1)
	require.Equal(t, "unlist", notifications.Items[0].Decision)
	require.Equal(t, "停止分发测试", notifications.Items[0].Reason)
	requireHubReason(t, h.ReadNotification(notifications.Items[0].ID, 2), "not_found")
	require.NoError(t, h.ReadNotification(notifications.Items[0].ID, 1))
	require.NoError(t, h.ReadNotification(notifications.Items[0].ID, 1))
	notifications, err = h.Notifications(1)
	require.NoError(t, err)
	require.Zero(t, notifications.UnreadCount)
	require.NotEmpty(t, notifications.Items[0].ReadAt)
	other, err := h.Notifications(2)
	require.NoError(t, err)
	require.Empty(t, other.Items)

	next := readyHubDraft(t, h)
	require.NoError(t, h.DB.Model(&model.User{}).Where("id = ?", 1).Update("status", common.UserStatusDisabled).Error)
	_, err = h.Submit(context.Background(), next.SubmissionID, 1, next.Revision, next.PreviewDigest, "disabled-author-submit")
	requireHubReason(t, err, "author_disabled")
}

func TestSkillHubMigratePendingSubmissionsPublishesValidAndRevertsConflictingOrCorrupted(t *testing.T) {
	h := skillHubFixture(t)
	// No submitted rows -> zero writes.
	require.NoError(t, h.MigratePendingSubmissions(context.Background()))

	// 1. Valid legacy submitted row -> migrated to published release.
	valid := readyHubDraft(t, h)
	require.NoError(t, h.DB.Model(&model.SkillHubSubmission{}).Where("id = ?", valid.SubmissionID).Update("status", "submitted").Error)

	// 2. Duplicate version for the same skill -> falls back to draft with empty previewDigest.
	dupDraft, _, err := h.CreateDraft(1, hubMetadata(), "dup-create")
	require.NoError(t, err)
	dupDraft, err = h.Upload(context.Background(), dupDraft.SubmissionID, 1, dupDraft.Revision, skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown}))
	require.NoError(t, err)
	dupDraft, err = h.Validate(context.Background(), dupDraft.SubmissionID, 1, dupDraft.Revision)
	require.NoError(t, err)
	require.NoError(t, h.DB.Model(&model.SkillHubSubmission{}).Where("id = ?", dupDraft.SubmissionID).Updates(map[string]any{"skill_id": valid.SkillID, "status": "submitted", "created_at": h.now() + 10}).Error)

	// 3. Corrupted/missing package in store -> falls back to draft with empty previewDigest.
	corrupted := readyHubDraft(t, h)
	var corruptedRow model.SkillHubSubmission
	require.NoError(t, h.DB.First(&corruptedRow, "id = ?", corrupted.SubmissionID).Error)
	require.NoError(t, h.Store.Delete(context.Background(), corruptedRow.ObjectKey))
	require.NoError(t, h.DB.Model(&model.SkillHubSubmission{}).Where("id = ?", corrupted.SubmissionID).Updates(map[string]any{"status": "submitted", "created_at": h.now() + 20}).Error)

	require.NoError(t, MigratePendingSkillHubSubmissions(context.Background(), h.DB, h.Store))

	migratedValid, err := h.Draft(valid.SubmissionID, 1)
	require.NoError(t, err)
	require.Equal(t, "published", migratedValid.Status)
	require.NotEmpty(t, migratedValid.ReleaseID)
	rel, err := h.Release(valid.SkillID, migratedValid.ReleaseID)
	require.NoError(t, err)
	require.Equal(t, valid.ContentHash, rel.ContentHash)
	require.Nil(t, rel.Review)

	migratedDup, err := h.Draft(dupDraft.SubmissionID, 1)
	require.NoError(t, err)
	require.Equal(t, "draft", migratedDup.Status)
	require.Empty(t, migratedDup.PreviewDigest)
	require.Empty(t, migratedDup.ReleaseID)

	migratedCorrupted, err := h.Draft(corrupted.SubmissionID, 1)
	require.NoError(t, err)
	require.Equal(t, "draft", migratedCorrupted.Status)
	require.Empty(t, migratedCorrupted.PreviewDigest)
	require.Empty(t, migratedCorrupted.ReleaseID)

	// Repeat migration is idempotent and does not alter published releases.
	require.NoError(t, h.MigratePendingSubmissions(context.Background()))
	var releaseCount int64
	require.NoError(t, h.DB.Model(&model.SkillHubRelease{}).Count(&releaseCount).Error)
	require.EqualValues(t, 1, releaseCount)
}

func TestSkillHubRequirementsAreIDsAndUnknownConfigurationStaysUnverified(t *testing.T) {
	m := hubMetadata()
	m.Requirements = []string{"需要视频理解模型"}
	requireHubReason(t, validateHubMetadata(&m), "invalid_requirement")
	m.Requirements = []string{"model.video", "beeftv.canvas"}
	m.RequirementNotes = "Use a video model and keep a ¥1 cost limit."
	require.NoError(t, validateHubMetadata(&m))
	v := SkillHubReleaseView{Requirements: m.Requirements}
	unknown := false
	require.Equal(t, "unverified", SkillHubCheckCompatibility(v, SkillHubTarget{Target: "beeftv", Capabilities: []string{"beeftv.canvas"}, CapabilitiesKnown: &unknown}).Status)
	require.Equal(t, "unsupported", SkillHubCheckCompatibility(v, SkillHubTarget{Target: "beeftv", Capabilities: []string{"beeftv.canvas"}}).Status)
	require.Equal(t, "supported", SkillHubCheckCompatibility(v, SkillHubTarget{Target: "beeftv", Capabilities: []string{"beeftv.canvas", "model.video"}}).Status)
	require.Equal(t, "unverified", SkillHubCheckCompatibility(SkillHubReleaseView{Requirements: []string{"legacy prose"}}, SkillHubTarget{Target: "beeftv"}).Status)
	_ = strings.TrimSpace
}
