package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSkillHubCanonicalMigrationRetainsCOSAndExistingRows(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &User{})
	require.NoError(t, db.Create(&User{Username: "skillhub-migration", AffCode: "skillhub-migration", Quota: 42}).Error)
	counts := map[string]int{}
	var featureModels []any
	for _, migration := range primaryMigrationModels() {
		counts[migration.Name]++
		switch migration.Name {
		case "SkillHubAuthorization", "SkillHubSubmission", "SkillHubRelease", "SkillHubIdempotency", "SkillHubReview":
			featureModels = append(featureModels, migration.Model)
		}
	}
	for _, name := range []string{"COSImageReference", "SkillHubAuthorization", "SkillHubSubmission", "SkillHubRelease", "SkillHubIdempotency", "SkillHubReview"} {
		require.Equal(t, 1, counts[name], "shared serial/fast startup migration registry lost or duplicated "+name)
	}
	require.Len(t, featureModels, 5)
	require.NoError(t, db.AutoMigrate(featureModels...))
	require.NoError(t, db.Create(&SkillHubSubmission{ID: "migration-draft", OwnerID: 1, Revision: 3, Status: "draft", MetadataJSON: `{"license":"CC0-1.0"}`}).Error)
	require.NoError(t, db.Create(&SkillHubReview{ID: "migration-review", SubmissionID: "migration-draft", OwnerID: 1, ReviewerID: 2, Revision: 3, Decision: "reject", Reason: "Needs example", EvidenceJSON: "", ReadAt: 0}).Error)
	require.NoError(t, db.AutoMigrate(featureModels...))
	var draft SkillHubSubmission
	require.NoError(t, db.First(&draft, "id = ?", "migration-draft").Error)
	require.Equal(t, 3, draft.Revision)
	require.Equal(t, `{"license":"CC0-1.0"}`, draft.MetadataJSON)
	var review SkillHubReview
	require.NoError(t, db.First(&review, "id = ?", "migration-review").Error)
	require.Equal(t, "Needs example", review.Reason)
	require.Equal(t, 1, review.OwnerID)
	require.Empty(t, review.EvidenceJSON)
	require.Zero(t, review.ReadAt)
	for _, field := range []string{"owner_id", "evidence_json", "read_at"} {
		require.True(t, db.Migrator().HasColumn(&SkillHubReview{}, field))
	}
	var user User
	require.NoError(t, db.First(&user, "username = ?", "skillhub-migration").Error)
	require.Equal(t, 42, user.Quota)
	require.True(t, db.Migrator().HasIndex(&SkillHubRelease{}, "idx_skillhub_version"))
}
