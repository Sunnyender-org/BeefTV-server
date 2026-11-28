package service

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestSkillHubPaddedEmptyDraftDigests(t *testing.T) {
	h := skillHubFixture(t)
	d, _, err := h.CreateDraft(1, hubMetadata(), "padded-empty-draft")
	require.NoError(t, err)
	// PostgreSQL returns an empty CHAR(64) as 64 ASCII spaces. Persist that
	// representation in the portable fixture to exercise the actual read paths.
	padding := strings.Repeat(" ", 64)
	require.NoError(t, h.DB.Model(&model.SkillHubSubmission{}).Where("id = ?", d.SubmissionID).Updates(map[string]any{
		"content_hash": padding, "archive_sha256": padding, "preview_digest": padding,
	}).Error)
	assertEmpty := func(got SkillHubDraft) {
		t.Helper()
		wire, err := common.Marshal(got)
		require.NoError(t, err)
		var fields map[string]any
		require.NoError(t, common.Unmarshal(wire, &fields))
		for _, key := range []string{"contentHash", "archiveSha256", "previewDigest"} {
			require.Equal(t, "", fields[key], key)
		}
		require.Zero(t, got.ArchiveBytes)
		require.Empty(t, got.Files)
	}
	fresh, err := h.Draft(d.SubmissionID, 1)
	require.NoError(t, err)
	assertEmpty(fresh)
	for _, admin := range []bool{false, true} {
		listed, err := h.Drafts(1, "", admin)
		require.NoError(t, err)
		require.Len(t, listed, 1)
		assertEmpty(listed[0])
	}
	var stored model.SkillHubSubmission
	require.NoError(t, h.DB.First(&stored, "id = ?", d.SubmissionID).Error)
	require.Equal(t, padding, stored.ContentHash, "reading a draft must not rewrite storage")

	// The original empty draft can accept an upload; real package identity and
	// subsequent preview invalidation must remain distinguishable from absence.
	uploaded, err := h.Upload(context.Background(), d.SubmissionID, 1, d.Revision, skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown}))
	require.NoError(t, err)
	require.Len(t, uploaded.ContentHash, 64)
	require.Len(t, uploaded.ArchiveSHA256, 64)
	ready, err := h.Validate(context.Background(), d.SubmissionID, 1, uploaded.Revision)
	require.NoError(t, err)
	_, err = h.Submit(context.Background(), d.SubmissionID, 1, ready.Revision, ready.PreviewDigest+" ", "padded-preview-reject")
	requireHubReason(t, err, "preview_changed")
	metadata := hubMetadata()
	metadata.Name = "Updated text plan"
	edited, err := h.EditDraft(d.SubmissionID, 1, ready.Revision, metadata)
	require.NoError(t, err)
	require.NoError(t, h.DB.Model(&model.SkillHubSubmission{}).Where("id = ?", d.SubmissionID).Update("preview_digest", padding).Error)
	fresh, err = h.Draft(d.SubmissionID, 1)
	require.NoError(t, err)
	require.Empty(t, fresh.PreviewDigest)
	require.Equal(t, uploaded.ContentHash, fresh.ContentHash)
	require.Equal(t, uploaded.ArchiveSHA256, fresh.ArchiveSHA256)
	_, err = h.Submit(context.Background(), d.SubmissionID, 1, edited.Revision, ready.PreviewDigest, "stale-preview-reject")
	requireHubReason(t, err, "preview_changed")
}

func TestSkillHubDraftViewPreservesNonemptyDigestBytes(t *testing.T) {
	for _, value := range []string{strings.Repeat("a", 64), " " + strings.Repeat("a", 63), strings.Repeat("a", 64) + " ", "\t"} {
		view := draftView(model.SkillHubSubmission{ContentHash: value, ArchiveSHA256: value, PreviewDigest: value})
		require.Equal(t, value, view.ContentHash)
		require.Equal(t, value, view.ArchiveSHA256)
		require.Equal(t, value, view.PreviewDigest)
	}
}

func TestSkillHubUploadedDigestMismatchRemainsRejected(t *testing.T) {
	for column, reason := range map[string]string{"content_hash": "content_integrity", "archive_sha256": "archive_integrity"} {
		t.Run(column, func(t *testing.T) {
			h := skillHubFixture(t)
			d := readyHubDraft(t, h)
			original := d.ContentHash
			if column == "archive_sha256" {
				original = d.ArchiveSHA256
			}
			prefix := "0"
			if original[0] == '0' {
				prefix = "1"
			}
			changed := prefix + original[1:]
			require.NoError(t, h.DB.Model(&model.SkillHubSubmission{}).Where("id = ?", d.SubmissionID).Update(column, changed).Error)
			fresh, err := h.Draft(d.SubmissionID, 1)
			require.NoError(t, err)
			if column == "content_hash" {
				require.Equal(t, changed, fresh.ContentHash)
			} else {
				require.Equal(t, changed, fresh.ArchiveSHA256)
			}
			_, err = h.Validate(context.Background(), d.SubmissionID, 1, d.Revision)
			requireHubReason(t, err, reason)
		})
	}
}
