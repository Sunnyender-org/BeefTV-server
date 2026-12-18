package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBeefTVShowcaseModelTest(t *testing.T) *gorm.DB {
	t.Helper()
	prevDB := DB
	prevSQLite, prevMySQL, prevPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)

	DB = db
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = true, false, false
	t.Cleanup(func() {
		DB = prevDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = prevSQLite, prevMySQL, prevPostgres
	})

	require.NoError(t, db.AutoMigrate(&BeefTVShowcaseCase{}))
	return db
}

func strPtr(v string) *string { return &v }
func intPtr(v int) *int       { return &v }
func boolPtr(v bool) *bool    { return &v }

func TestBeefTVShowcaseSeedIdempotencyAndListing(t *testing.T) {
	setupBeefTVShowcaseModelTest(t)

	require.NoError(t, EnsureDefaultBeefTVShowcaseCases())
	cases, err := ListBeefTVShowcaseCases(true)
	require.NoError(t, err)
	require.Len(t, cases, 7)
	for i, c := range cases {
		require.Equal(t, (i+1)*10, c.SortOrder)
		require.True(t, c.Enabled)
		require.NotEmpty(t, c.ReplacementHints())
		require.NotEmpty(t, c.FeaturedModels())
	}
	require.Equal(t, "showcase-director3d-titan-45s", cases[0].ID)
	require.Contains(t, cases[0].TemplateBundleURL, "/templates/director3d-titan-45s.zip")

	// Operator edits one row and deletes another; subsequent seed runs must not overwrite or re-seed.
	_, err = UpdateBeefTVShowcaseCase(cases[0].ID, BeefTVShowcaseCaseInput{
		Title:   strPtr("运营定制标题"),
		Enabled: boolPtr(false),
	})
	require.NoError(t, err)
	require.NoError(t, DeleteBeefTVShowcaseCase(cases[6].ID))

	require.NoError(t, EnsureDefaultBeefTVShowcaseCases())

	allAfter, err := ListBeefTVShowcaseCases(true)
	require.NoError(t, err)
	require.Len(t, allAfter, 6)
	require.Equal(t, "运营定制标题", allAfter[0].Title)
	require.False(t, allAfter[0].Enabled)

	enabledOnly, err := ListBeefTVShowcaseCases(false)
	require.NoError(t, err)
	require.Len(t, enabledOnly, 5)
}

func TestBeefTVShowcaseValidationAndCRUD(t *testing.T) {
	setupBeefTVShowcaseModelTest(t)

	invalidInputs := []BeefTVShowcaseCaseInput{
		{
			ID:              strPtr("Bad_Slug!"),
			Category:        strPtr("爆款复刻"),
			Title:           strPtr("测试"),
			PosterURL:       strPtr("/showcase/a.webp"),
			PreviewVideoURL: strPtr("https://cdn.example.com/a.mp4"),
		},
		{
			ID:              strPtr("valid-slug"),
			Category:        strPtr("不存在的分类"),
			Title:           strPtr("测试"),
			PosterURL:       strPtr("/showcase/a.webp"),
			PreviewVideoURL: strPtr("https://cdn.example.com/a.mp4"),
		},
		{
			ID:              strPtr("valid-slug"),
			Category:        strPtr("爆款复刻"),
			Title:           strPtr("测试"),
			Aspect:          strPtr("4:3"),
			PosterURL:       strPtr("/showcase/a.webp"),
			PreviewVideoURL: strPtr("https://cdn.example.com/a.mp4"),
		},
		{
			ID:              strPtr("valid-slug"),
			Category:        strPtr("爆款复刻"),
			Title:           strPtr("测试"),
			SlotMediaKind:   strPtr("executable"),
			PosterURL:       strPtr("/showcase/a.webp"),
			PreviewVideoURL: strPtr("https://cdn.example.com/a.mp4"),
		},
		{
			ID:              strPtr("valid-slug"),
			Category:        strPtr("爆款复刻"),
			Title:           strPtr("测试"),
			PosterURL:       strPtr("javascript:alert(1)"),
			PreviewVideoURL: strPtr("https://cdn.example.com/a.mp4"),
		},
		{
			ID:              strPtr("valid-slug"),
			Category:        strPtr("爆款复刻"),
			Title:           strPtr("测试"),
			PosterURL:       strPtr("/showcase/a.webp"),
			PreviewVideoURL: strPtr("data:text/html,<script>alert(1)</script>"),
		},
		{
			ID:              strPtr("valid-slug"),
			Category:        strPtr("爆款复刻"),
			Title:           strPtr("测试"),
			PosterURL:       strPtr("/showcase/a.webp"),
			PreviewVideoURL: strPtr("http://evil.example.com/a.mp4"),
		},
		{
			ID:              strPtr("valid-slug"),
			Category:        strPtr("爆款复刻"),
			Title:           strPtr("测试"),
			PosterURL:       strPtr("/etc/passwd"),
			PreviewVideoURL: strPtr("https://cdn.example.com/a.mp4"),
		},
		{
			ID:                strPtr("valid-slug"),
			Category:          strPtr("爆款复刻"),
			Title:             strPtr("测试"),
			PosterURL:         strPtr("/showcase/a.webp"),
			PreviewVideoURL:   strPtr("https://cdn.example.com/a.mp4"),
			TemplateBundleURL: strPtr("javascript:alert(1)"),
		},
	}
	for idx, bad := range invalidInputs {
		_, err := CreateBeefTVShowcaseCase(bad)
		require.ErrorIs(t, err, ErrBeefTVShowcaseInvalidInput, "case %d should fail validation", idx)
	}

	hints := []BeefTVShowcaseReplacementHint{
		{ID: "h1", Label: "测试替换", Value: "替换为测试主体"},
	}
	featured := []string{"minimax-h3-beeftv", "gpt-image-2.6"}
	created, err := CreateBeefTVShowcaseCase(BeefTVShowcaseCaseInput{
		ID:                 strPtr("custom-case-1"),
		Category:           strPtr("模型直出"),
		Mode:               strPtr("reference_media"),
		Badge:              strPtr("新模型直出"),
		Title:              strPtr("自定义商品演示"),
		Subtitle:           strPtr("测试副标题"),
		DurationLabel:      strPtr("20s"),
		Aspect:             strPtr("1:1"),
		CoverVariant:       strPtr("ugc-3beat"),
		PosterURL:          strPtr("/showcase/custom.webp"),
		PreviewVideoURL:    strPtr("https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/v2/custom.mp4"),
		TemplateBundleURL:  strPtr("https://cdn.beeftv.cn/static/showcase/templates/custom.zip"),
		FeaturedModels:     &featured,
		SeedReferenceVideo: OptionalBool(true),
		HasAudio:           OptionalBool(true),
		WorkflowSummary:    strPtr("单步参考图生有声视频"),
		SlotMediaKind:      strPtr("image_or_audio"),
		SlotLabel:          strPtr("上传商品图或音频"),
		PromptTemplate:     strPtr("生成【商品】带货片"),
		ReplacementHints:   &hints,
	})
	require.NoError(t, err)
	require.Equal(t, 10, created.SortOrder)
	require.True(t, created.Enabled)
	require.Equal(t, "reference_media", created.Mode)
	require.Equal(t, []string{"minimax-h3-beeftv", "gpt-image-2.6"}, created.FeaturedModels())
	require.NotNil(t, created.HasAudio)
	require.True(t, *created.HasAudio)
	require.NotNil(t, created.SeedReferenceVideo)
	require.True(t, *created.SeedReferenceVideo)
	require.Equal(t, "https://cdn.beeftv.cn/static/showcase/templates/custom.zip", created.TemplateBundleURL)

	updatedKeep, err := UpdateBeefTVShowcaseCase(created.ID, BeefTVShowcaseCaseInput{Title: strPtr("保留模板地址")})
	require.NoError(t, err)
	require.Equal(t, "https://cdn.beeftv.cn/static/showcase/templates/custom.zip", updatedKeep.TemplateBundleURL)

	updatedClear, err := UpdateBeefTVShowcaseCase(created.ID, BeefTVShowcaseCaseInput{TemplateBundleURL: strPtr("")})
	require.NoError(t, err)
	require.Empty(t, updatedClear.TemplateBundleURL)

	_, err = CreateBeefTVShowcaseCase(BeefTVShowcaseCaseInput{
		ID:              strPtr("custom-case-1"),
		Category:        strPtr("电商带货"),
		Title:           strPtr("重复 ID"),
		PosterURL:       strPtr("/showcase/custom.webp"),
		PreviewVideoURL: strPtr("https://cdn.example.com/a.mp4"),
	})
	require.ErrorIs(t, err, ErrBeefTVShowcaseConflict)

	created2, err := CreateBeefTVShowcaseCase(BeefTVShowcaseCaseInput{
		ID:              strPtr("custom-case-2"),
		Category:        strPtr("口播剪辑"),
		Title:           strPtr("自定义口播"),
		PosterURL:       strPtr("/showcase/custom2.webp"),
		PreviewVideoURL: strPtr("https://cdn.example.com/b.mp4"),
	})
	require.NoError(t, err)
	require.Equal(t, 20, created2.SortOrder)

	// Verify creating a disabled case persists enabled=false rather than falling back to DB DEFAULT true.
	draftDisabled, err := CreateBeefTVShowcaseCase(BeefTVShowcaseCaseInput{
		ID:              strPtr("custom-case-disabled"),
		Category:        strPtr("口播剪辑"),
		Title:           strPtr("草稿下架案例"),
		PosterURL:       strPtr("/showcase/custom-draft.webp"),
		PreviewVideoURL: strPtr("https://cdn.example.com/draft.mp4"),
		HasAudio:        OptionalBool(true),
		Enabled:         boolPtr(false),
	})
	require.NoError(t, err)
	require.False(t, draftDisabled.Enabled)
	enabledRows, err := ListBeefTVShowcaseCases(false)
	require.NoError(t, err)
	for _, r := range enabledRows {
		require.NotEqual(t, "custom-case-disabled", r.ID)
	}
	// Verify explicit null clears hasAudio back to nil in DB.
	cleared, err := UpdateBeefTVShowcaseCase("custom-case-disabled", BeefTVShowcaseCaseInput{
		HasAudio: OptionalNullBool(),
	})
	require.NoError(t, err)
	require.Nil(t, cleared.HasAudio)
	var persisted BeefTVShowcaseCase
	require.NoError(t, DB.Where("id = ?", "custom-case-disabled").First(&persisted).Error)
	require.False(t, persisted.Enabled)
	require.Nil(t, persisted.HasAudio)

	reordered, err := ReorderBeefTVShowcaseCases([]string{"custom-case-2", "custom-case-disabled", "custom-case-1"})
	require.NoError(t, err)
	require.Equal(t, []string{"custom-case-2", "custom-case-disabled", "custom-case-1"}, []string{reordered[0].ID, reordered[1].ID, reordered[2].ID})
	require.Equal(t, 10, reordered[0].SortOrder)
	require.Equal(t, 20, reordered[1].SortOrder)
	require.Equal(t, 30, reordered[2].SortOrder)
}

func TestShowcaseMediaRootURLResolution(t *testing.T) {
	t.Setenv("BEEFTV_SHOWCASE_MEDIA_BASE_URL", "")
	t.Setenv("COS_OBJECT_BUCKET", "")
	t.Setenv("COS_VIDEO_BUCKET", "")
	t.Setenv("COS_REGION", "")
	t.Setenv("TENCENT_COS_REGION", "")
	require.Equal(t, "https://cdn.beeftv.cn/static/showcase", showcaseMediaRootURL())

	t.Setenv("COS_OBJECT_BUCKET", "beeftv-prod-1234567890")
	require.Equal(t, "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase", showcaseMediaRootURL())

	t.Setenv("BEEFTV_SHOWCASE_MEDIA_BASE_URL", "https://media.example.com/showcase/")
	require.Equal(t, "https://media.example.com/showcase", showcaseMediaRootURL())
}

func TestShowcaseToPublicViewRewritesLegacyCOSDirectURLsToCDN(t *testing.T) {
	t.Setenv("COS_OBJECT_BUCKET", "beeftv-prod-1234567890")
	t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")
	t.Setenv("COS_VIDEO_BUCKET", "beeftv-vid-9876543210")
	t.Setenv("COS_VIDEO_REGION", "ap-shanghai")
	t.Setenv("COS_REGION", "")
	t.Setenv("TENCENT_COS_REGION", "")
	t.Setenv("BEEFTV_SHOWCASE_MEDIA_BASE_URL", "https://cdn.beeftv.cn/static/showcase/")

	item := BeefTVShowcaseCase{
		ID:                "showcase-rewrite-test",
		PosterURL:         "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/v2/demo.webp",
		PreviewVideoURL:   "https://BEEFTV-VID-9876543210.cos.ap-shanghai.myqcloud.com/static/showcase/v2/demo.mp4",
		ReferenceVideoURL: "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/v1/ref.mp4",
		TemplateBundleURL: "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/templates/director3d-titan-45s.zip",
		StarterAssetsJSON: `[{"kind":"image","label":"示例图","url":"https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/v2/starter.webp"}]`,
	}

	// Admin view preserves raw DB URLs so unrelated edits never lock rows to a transient CDN domain.
	adminView := item.ToView()
	require.Equal(t, item.PosterURL, adminView.PosterURL)
	require.Equal(t, item.PreviewVideoURL, adminView.PreviewVideoURL)
	require.Equal(t, item.ReferenceVideoURL, adminView.ReferenceVideoURL)
	require.Equal(t, item.TemplateBundleURL, adminView.TemplateBundleURL)
	require.Equal(t, "https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/v2/starter.webp", adminView.StarterAssets[0].URL)

	// Public view rewrites both object and video COS buckets to the CDN root.
	pubView := item.ToPublicView()
	require.Equal(t, "https://cdn.beeftv.cn/static/showcase/v2/demo.webp", pubView.PosterURL)
	require.Equal(t, "https://cdn.beeftv.cn/static/showcase/v2/demo.mp4", pubView.PreviewVideoURL)
	require.Equal(t, "https://cdn.beeftv.cn/static/showcase/v1/ref.mp4", pubView.ReferenceVideoURL)
	require.Equal(t, "https://cdn.beeftv.cn/static/showcase/templates/director3d-titan-45s.zip", pubView.TemplateBundleURL)
	require.Len(t, pubView.StarterAssets, 1)
	require.Equal(t, "https://cdn.beeftv.cn/static/showcase/v2/starter.webp", pubView.StarterAssets[0].URL)

	// Boundary checks: sibling prefixes, private paths, relative paths, third-party URLs, and already-CDN URLs stay untouched.
	for _, untouched := range []string{
		"https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase2/demo.mp4",
		"https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase-other/demo.mp4",
		"https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/private/demo.mp4",
		"/showcase/a.webp",
		"https://external.example.com/other/ref.mp4",
		"https://cdn.beeftv.cn/static/showcase/v2/demo.mp4",
	} {
		require.Equal(t, untouched, rewriteShowcaseMediaURL(untouched))
	}

	// Malformed or insecure BEEFTV_SHOWCASE_MEDIA_BASE_URL falls back safely to the raw URL.
	t.Setenv("BEEFTV_SHOWCASE_MEDIA_BASE_URL", "http://cdn.beeftv.cn/static/showcase")
	require.Equal(t, item.PosterURL, item.ToPublicView().PosterURL)
	t.Setenv("BEEFTV_SHOWCASE_MEDIA_BASE_URL", "cdn.beeftv.cn/static/showcase")
	require.Equal(t, item.PosterURL, item.ToPublicView().PosterURL)

	// Without BEEFTV_SHOWCASE_MEDIA_BASE_URL, persisted URLs remain untouched.
	t.Setenv("BEEFTV_SHOWCASE_MEDIA_BASE_URL", "")
	require.Equal(t, item.PreviewVideoURL, item.ToPublicView().PreviewVideoURL)
}
