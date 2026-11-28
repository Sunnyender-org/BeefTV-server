package service

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

type hubReviewFaultStore struct {
	ObjectStore
	failPut, failGet bool
	putCalls         int
}

func (s *hubReviewFaultStore) Put(ctx context.Context, key string, r io.Reader, mime string) (StoredObject, error) {
	s.putCalls++
	if s.failPut {
		return StoredObject{}, errors.New("synthetic store write unavailable")
	}
	return s.ObjectStore.Put(ctx, key, r, mime)
}
func (s *hubReviewFaultStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	if s.failGet {
		return nil, ObjectMeta{}, errors.New("synthetic store read unavailable")
	}
	return s.ObjectStore.Get(ctx, key)
}
func TestSkillHubReviewRequiresExistingBytesAndPerformsNoPostCommitPut(t *testing.T) {
	h := skillHubFixture(t)
	d := readyHubDraft(t, h)
	fault := &hubReviewFaultStore{ObjectStore: h.Store, failPut: true, failGet: true}
	h.Store = fault
	_, e := h.Submit(context.Background(), d.SubmissionID, 1, d.Revision, d.PreviewDigest, "review-store")
	require.Error(t, e)
	fresh, e := h.Draft(d.SubmissionID, 1)
	require.NoError(t, e)
	require.Equal(t, "ready_to_submit", fresh.Status)
	var releases int64
	require.NoError(t, h.DB.Model(&model.SkillHubRelease{}).Count(&releases).Error)
	require.Zero(t, releases)
	// A store which rejects every future write can still publish already durable,
	// validated bytes: Submit does not have a PutArchive/post-commit write path.
	fault.failGet = false
	published, e := h.Submit(context.Background(), d.SubmissionID, 1, d.Revision, d.PreviewDigest, "review-store")
	require.NoError(t, e)
	require.Equal(t, "published", published.Status)
	require.Zero(t, fault.putCalls)
	b, v, e := h.Archive(context.Background(), d.SkillID, published.ReleaseID)
	require.NoError(t, e)
	require.Equal(t, d.ArchiveSHA256, hubHash(b))
	require.Equal(t, d.ContentHash, v.ContentHash)
}
func TestSkillHubFailedUploadWriteCannotCommitPackageIdentity(t *testing.T) {
	h := skillHubFixture(t)
	d, _, e := h.CreateDraft(1, hubMetadata(), "failed-put-create")
	require.NoError(t, e)
	fault := &hubReviewFaultStore{ObjectStore: h.Store, failPut: true}
	h.Store = fault
	_, e = h.Upload(context.Background(), d.SubmissionID, 1, d.Revision, skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown}))
	require.Error(t, e)
	fresh, e := h.Draft(d.SubmissionID, 1)
	require.NoError(t, e)
	require.Equal(t, d.Revision, fresh.Revision)
	require.Empty(t, fresh.ArchiveSHA256)
	require.Empty(t, fresh.ContentHash)
	require.Empty(t, fresh.Files)
	fault.failPut = false
	retried, e := h.Upload(context.Background(), d.SubmissionID, 1, d.Revision, skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown}))
	require.NoError(t, e)
	require.NotEmpty(t, retried.ArchiveSHA256)
}
func TestSkillHubBearerExpiresAtExactThirtyMinuteBoundary(t *testing.T) {
	h := skillHubFixture(t)
	approved := h.Now()
	start, e := h.StartAuthorization("expiry-boundary")
	require.NoError(t, e)
	require.NoError(t, h.ApproveAuthorization(start["userCode"].(string), 1))
	grant, e := h.PollAuthorization(start["deviceCode"].(string))
	require.NoError(t, e)
	token := grant["accessToken"].(string)
	h.Now = func() time.Time { return approved.Add(1799 * time.Second) }
	u, e := h.PublishingUser(token)
	require.NoError(t, e)
	require.Equal(t, 1, u.Id)
	h.Now = func() time.Time { return approved.Add(1800 * time.Second) }
	_, e = h.PublishingUser(token)
	requireHubReason(t, e, "invalid_publishing_token")
}
func TestSkillHubIdempotencyIsBoundToOwnerOperationAndSubmissionPath(t *testing.T) {
	h := skillHubFixture(t)
	key := "shared-owner-path-key"
	a, _, e := h.CreateDraft(1, hubMetadata(), key)
	require.NoError(t, e)
	b, _, e := h.CreateDraft(2, hubMetadata(), key)
	require.NoError(t, e)
	require.NotEqual(t, a.SubmissionID, b.SubmissionID)
	// The same key also belongs to distinct operations and draft paths.
	a, e = h.Upload(context.Background(), a.SubmissionID, 1, a.Revision, skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown}))
	require.NoError(t, e)
	a, e = h.Validate(context.Background(), a.SubmissionID, 1, a.Revision)
	require.NoError(t, e)
	a, e = h.Submit(context.Background(), a.SubmissionID, 1, a.Revision, a.PreviewDigest, key)
	require.NoError(t, e)
	c := readyHubDraft(t, h)
	_, e = h.Submit(context.Background(), c.SubmissionID, 1, c.Revision, a.PreviewDigest, key)
	requireHubReason(t, e, "preview_changed")
	submitted, e := h.Submit(context.Background(), c.SubmissionID, 1, c.Revision, c.PreviewDigest, key)
	require.NoError(t, e)
	require.Equal(t, c.SubmissionID, submitted.SubmissionID)
	require.NotEqual(t, a.SubmissionID, submitted.SubmissionID)
	replay, e := h.Submit(context.Background(), a.SubmissionID, 1, a.Revision, a.PreviewDigest, key)
	require.NoError(t, e)
	require.Equal(t, a.SubmissionID, replay.SubmissionID)
}
func TestSkillHubConcurrentApprovalsHaveOneOwner(t *testing.T) {
	h := skillHubFixture(t)
	start, e := h.StartAuthorization("approval-race")
	require.NoError(t, e)
	code := start["userCode"].(string)
	begin := make(chan struct{})
	results := make(chan struct {
		owner int
		err   error
	}, 2)
	var wg sync.WaitGroup
	for _, owner := range []int{1, 2} {
		wg.Add(1)
		go func(owner int) {
			defer wg.Done()
			<-begin
			results <- struct {
				owner int
				err   error
			}{owner, h.ApproveAuthorization(code, owner)}
		}(owner)
	}
	close(begin)
	wg.Wait()
	close(results)
	winner := 0
	successes := 0
	for result := range results {
		if result.err == nil {
			successes++
			winner = result.owner
		}
	}
	require.Equal(t, 1, successes)
	var row model.SkillHubAuthorization
	require.NoError(t, h.DB.First(&row, "user_code = ?", code).Error)
	require.Equal(t, winner, row.UserID)
	require.NoError(t, h.ApproveAuthorization(code, winner))
	loser := 1
	if winner == 1 {
		loser = 2
	}
	requireHubReason(t, h.ApproveAuthorization(code, loser), "authorization_unavailable")
}
func TestSkillHubMigrationsAreRepeatableWithPopulatedFeatureTables(t *testing.T) {
	h := skillHubFixture(t)
	d := readyHubDraft(t, h)
	grant, e := h.StartAuthorization("migration-fixture")
	require.NoError(t, e)
	require.NoError(t, h.ApproveAuthorization(grant["userCode"].(string), 1))
	require.NoError(t, h.DB.AutoMigrate(&model.SkillHubAuthorization{}, &model.SkillHubSubmission{}, &model.SkillHubRelease{}, &model.SkillHubIdempotency{}, &model.SkillHubReview{}))
	fresh, e := h.Draft(d.SubmissionID, 1)
	require.NoError(t, e)
	require.Equal(t, d, fresh)
	// The SQLite driver's database/sql Nullable metadata is not authoritative;
	// inspect the real DDL column constraints for the alleged NOT NULL fields.
	for _, table := range []string{"skill_hub_authorizations", "skill_hub_submissions"} {
		var columns []struct {
			Name    string
			NotNull int `gorm:"column:notnull"`
		}
		require.NoError(t, h.DB.Raw("PRAGMA table_info("+table+")").Scan(&columns).Error)
		require.NotEmpty(t, columns)
		for _, column := range columns {
			if column.Name == "user_id" || column.Name == "revision" || column.Name == "archive_bytes" {
				require.Zero(t, column.NotNull, column.Name)
			}
		}
	}
}
