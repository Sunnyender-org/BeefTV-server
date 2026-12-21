package service

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func ecosystemFixture(t *testing.T) *SkillHub {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "eco.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.SkillHubAuthorization{}, &model.BeefTVEcosystemSubmission{}))
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	for _, u := range []model.User{
		{Id: 1, Username: "creator", AffCode: "eco-creator", DisplayName: "Alice", Status: common.UserStatusEnabled, Role: common.RoleCommonUser},
		{Id: 2, Username: "other", AffCode: "eco-other", DisplayName: "Bob", Status: common.UserStatusEnabled, Role: common.RoleCommonUser},
		{Id: 3, Username: "admin", AffCode: "eco-admin", DisplayName: "Admin", Status: common.UserStatusEnabled, Role: common.RoleAdminUser},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	h := NewSkillHub(db, NewLocalObjectStore(t.TempDir()), "https://beeftv.cn")
	h.Now = func() time.Time { return time.Unix(1792160000, 0) }
	return h
}

func TestEcosystemObjectKeyAndSizeCeiling(t *testing.T) {
	h := ecosystemFixture(t)
	key, err := h.newEcosystemObjectKey()
	require.NoError(t, err)
	kind, rawID, err := ParseObjectKey(key)
	require.NoError(t, err)
	require.Equal(t, ObjectKindEcosystemPackage, kind)
	require.Len(t, rawID, 16)
	require.Equal(t, int64(EcosystemMaxShowArchiveBytes), objectPutMaxBytes(key))
	require.Less(t, int64(EcosystemMaxShowArchiveBytes), int64(100<<20))

	cosKey, err := BuildCOSObjectKey(ObjectKindEcosystemPackage, rawID)
	require.NoError(t, err)
	kind2, rawID2, err := ParseObjectKey(cosKey)
	require.NoError(t, err)
	require.Equal(t, ObjectKindEcosystemPackage, kind2)
	require.Equal(t, rawID, rawID2)
}

func TestEcosystemPluginAndShowcaseLifecycle(t *testing.T) {
	h := ecosystemFixture(t)
	ctx := context.Background()

	fakePrivKey := "-----BEGIN " + "PRIVATE KEY-----\nMIIE\n-----END " + "PRIVATE KEY-----"

	// Metadata containing credential literal (including category) must be rejected.
	_, err := h.CreateEcosystemDraft(1, EcosystemDraftInput{
		Kind: "plugin", Slug: "bad-cred-plugin", Title: "Bad", Summary: fakePrivKey,
	})
	requireHubReason(t, err, "credential_detected")
	_, err = h.CreateEcosystemDraft(1, EcosystemDraftInput{
		Kind: "plugin", Slug: "bad-cat-plugin", Title: "Bad", Category: fakePrivKey,
	})
	requireHubReason(t, err, "credential_detected")

	// 1. Plugin: draft -> upload -> submit -> admin preview -> approve -> public list & download -> admin unlist
	pDraft, err := h.CreateEcosystemDraft(1, EcosystemDraftInput{
		Kind: "plugin", Slug: "my-video-plugin", Title: "My Video 100% Plugin", Summary: "Adds custom video API", Category: "video",
	})
	require.NoError(t, err)
	require.Equal(t, "draft", pDraft.Status)

	// Duplicate (kind, slug) must be rejected cleanly with 409 slug_taken.
	_, err = h.CreateEcosystemDraft(2, EcosystemDraftInput{
		Kind: "plugin", Slug: "my-video-plugin", Title: "Dup Plugin",
	})
	requireHubReason(t, err, "slug_taken")

	// Reject non-owner read/upload
	_, err = h.GetUserEcosystemSubmission(pDraft.ID, 2)
	requireHubReason(t, err, "not_found")
	_, err = h.EcosystemUploadPreflight(pDraft.ID, 2)
	requireHubReason(t, err, "not_found")

	// Reject zip-slip, secret file, duplicate manifest, and embedded credential literal
	_, err = h.UploadEcosystemArchive(ctx, pDraft.ID, 1, skillHubTestZIP(t, map[string]string{"../evil.txt": "bad"}))
	requireHubReason(t, err, "invalid_package")
	_, err = h.UploadEcosystemArchive(ctx, pDraft.ID, 1, skillHubTestZIP(t, map[string]string{"manifest.json": `{"id":"my-video-plugin","name":"My Video","version":"1.0.0"}`, ".env": "SECRET=1"}))
	requireHubReason(t, err, "invalid_package")
	_, err = h.UploadEcosystemArchive(ctx, pDraft.ID, 1, skillHubTestZIP(t, map[string]string{
		"manifest.json":     `{"id":"my-video-plugin","name":"A","version":"1.0.0"}`,
		"sub/manifest.json": `{"id":"my-video-plugin","name":"B","version":"2.0.0"}`,
	}))
	requireHubReason(t, err, "invalid_package")
	_, err = h.UploadEcosystemArchive(ctx, pDraft.ID, 1, skillHubTestZIP(t, map[string]string{
		"manifest.json": `{"id":"my-video-plugin","name":"My Video","version":"1.0.0"}`,
		"handler.js":    "const k = `" + fakePrivKey + "`;",
	}))
	requireHubReason(t, err, "invalid_package")
	_, err = h.UploadEcosystemArchive(ctx, pDraft.ID, 1, skillHubTestZIP(t, map[string]string{
		"manifest.json": `{"id":"my-video-plugin","name":"My Video","version":"1.0.0"}`,
		"index.html":    "<!-- " + fakePrivKey + " -->",
	}))
	requireHubReason(t, err, "invalid_package")

	// Valid plugin upload
	pluginZip := skillHubTestZIP(t, map[string]string{
		"manifest.json": `{"id":"my-video-plugin","name":"My Video Plugin","version":"1.0.0"}`,
		"handler.js":    `export default {};`,
	})
	pDraft, err = h.UploadEcosystemArchive(ctx, pDraft.ID, 1, pluginZip)
	require.NoError(t, err)
	require.NotNil(t, pDraft.Validation)
	require.Equal(t, "my-video-plugin", pDraft.Validation.PluginID)

	// Submit & reject locked re-upload
	pDraft, err = h.SubmitEcosystemSubmission(pDraft.ID, 1)
	require.NoError(t, err)
	require.Equal(t, "submitted", pDraft.Status)
	_, err = h.UploadEcosystemArchive(ctx, pDraft.ID, 1, pluginZip)
	requireHubReason(t, err, "draft_locked")

	// Not publicly visible before approval, but admin CAN inspect archive before moderating.
	pub, err := h.ListApprovedEcosystemItems("plugin", "", 1, 20)
	require.NoError(t, err)
	require.Equal(t, int64(0), pub.Total)

	adminRC, adminView, err := h.AdminOpenEcosystemArchive(ctx, pDraft.ID)
	require.NoError(t, err)
	adminBytes, err := io.ReadAll(adminRC)
	_ = adminRC.Close()
	require.NoError(t, err)
	require.Equal(t, pluginZip, adminBytes)
	require.Equal(t, "submitted", adminView.Status)

	// Admin approve
	pApproved, err := h.AdminReviewEcosystemSubmission(pDraft.ID, 3, EcosystemReviewInput{Decision: "approve", Reason: "LGTM"})
	require.NoError(t, err)
	require.Equal(t, "approved", pApproved.Status)
	require.NotEmpty(t, pApproved.ArchiveURL)

	// LIKE wildcard escaping: "%" matches literal "100%", not unrelated entries.
	pub, err = h.ListApprovedEcosystemItems("plugin", "100%", 1, 20)
	require.NoError(t, err)
	require.Equal(t, int64(1), pub.Total)
	pub, err = h.ListApprovedEcosystemItems("plugin", strings.Repeat("!", 1)+"%", 1, 20)
	require.NoError(t, err)
	require.Equal(t, int64(0), pub.Total)

	rc, view, err := h.OpenApprovedEcosystemArchive(ctx, "plugin", pApproved.ID)
	require.NoError(t, err)
	gotBytes, err := io.ReadAll(rc)
	_ = rc.Close()
	require.NoError(t, err)
	require.Equal(t, pluginZip, gotBytes)
	require.Equal(t, pApproved.ArchiveSHA256, view.ArchiveSHA256)

	// Admin unlist removes approved item from public catalog & downloads.
	pUnlisted, err := h.AdminUnlistEcosystemSubmission(pApproved.ID, 3, EcosystemUnlistInput{Reason: "policy check"})
	require.NoError(t, err)
	require.Equal(t, "withdrawn", pUnlisted.Status)
	pub, err = h.ListApprovedEcosystemItems("plugin", "", 1, 20)
	require.NoError(t, err)
	require.Equal(t, int64(0), pub.Total)
	_, _, err = h.OpenApprovedEcosystemArchive(ctx, "plugin", pApproved.ID)
	requireHubReason(t, err, "not_found")

	// 2. Showcase bundle: enforce version==4, reject wrong version, allow withdrawn re-upload.
	sDraft, err := h.CreateEcosystemDraft(1, EcosystemDraftInput{
		Kind: "showcase", Slug: "neon-short-film", Title: "霓虹短片", Summary: "30s 示例工程",
	})
	require.NoError(t, err)
	_, err = h.UploadEcosystemArchive(ctx, sDraft.ID, 1, skillHubTestZIP(t, map[string]string{"projects.json": `{"app":"other","version":4,"projects":[]}`}))
	requireHubReason(t, err, "invalid_package")
	_, err = h.UploadEcosystemArchive(ctx, sDraft.ID, 1, skillHubTestZIP(t, map[string]string{"projects.json": `{"app":"infinite-canvas","version":3,"projects":[{"project":{"id":"c1","nodes":[]},"files":[]}]}`}))
	requireHubReason(t, err, "invalid_package")

	showcaseZip := skillHubTestZIP(t, map[string]string{
		"projects.json": `{"app":"infinite-canvas","version":4,"projects":[{"project":{"id":"c1","nodes":[{"id":"n1"},{"id":"n2"}]},"files":[]}]}`,
	})
	sDraft, err = h.UploadEcosystemArchive(ctx, sDraft.ID, 1, showcaseZip)
	require.NoError(t, err)
	require.Equal(t, 1, sDraft.Validation.ProjectCount)
	require.Equal(t, 2, sDraft.Validation.TotalNodeCount)

	sDraft, err = h.SubmitEcosystemSubmission(sDraft.ID, 1)
	require.NoError(t, err)
	sRejected, err := h.AdminReviewEcosystemSubmission(sDraft.ID, 3, EcosystemReviewInput{Decision: "reject", Reason: "Need cover"})
	require.NoError(t, err)
	require.Equal(t, "rejected", sRejected.Status)

	// Rejected -> re-upload -> withdraw -> re-upload again (no dead end).
	sDraft, err = h.UploadEcosystemArchive(ctx, sDraft.ID, 1, showcaseZip)
	require.NoError(t, err)
	require.Equal(t, "draft", sDraft.Status)
	sWithdrawn, err := h.WithdrawEcosystemSubmission(sDraft.ID, 1)
	require.NoError(t, err)
	require.Equal(t, "withdrawn", sWithdrawn.Status)
	sDraft, err = h.UploadEcosystemArchive(ctx, sDraft.ID, 1, showcaseZip)
	require.NoError(t, err)
	require.Equal(t, "draft", sDraft.Status)
}
