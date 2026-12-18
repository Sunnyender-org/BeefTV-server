package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
)

var (
	ErrBeefTVShowcaseNotFound     = errors.New("案例不存在")
	ErrBeefTVShowcaseConflict     = errors.New("案例 ID 已存在")
	ErrBeefTVShowcaseInvalidInput = errors.New("案例参数不合法")

	showcaseSlugPattern         = regexp.MustCompile(`^[a-z0-9-]+$`)
	showcaseCoverVariantPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

	BeefTVShowcaseCategories = []string{
		"模型直出",
		"爆款复刻",
		"漫剧短剧",
		"电商带货",
		"口播剪辑",
	}

	validShowcaseCategories = map[string]struct{}{
		"模型直出": {},
		"爆款复刻": {},
		"漫剧短剧": {},
		"电商带货": {},
		"口播剪辑": {},
	}
	validShowcaseAspects = map[string]struct{}{
		"9:16": {},
		"16:9": {},
		"1:1":  {},
	}
	validShowcaseSlotMediaKinds = map[string]struct{}{
		"image":          {},
		"video":          {},
		"audio":          {},
		"image_or_audio": {},
		"none":           {},
	}
	validShowcaseModes = map[string]struct{}{
		"":                {},
		"prompt_direct":   {},
		"reference_media": {},
		"video_clone":     {},
		"multi_step":      {},
	}
	validShowcaseStarterKinds = map[string]struct{}{
		"image": {},
		"video": {},
		"audio": {},
	}
)

func encodeJSONCompact(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// BeefTVShowcaseStarterAsset represents an optional official starter asset preloaded into canvas.
type BeefTVShowcaseStarterAsset struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	URL   string `json:"url"`
	Role  string `json:"role,omitempty"`
}

// BeefTVShowcaseReplacementHint represents a quick replacement suggestion pill for a showcase template.
type BeefTVShowcaseReplacementHint struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value string `json:"value"`
}

// BeefTVShowcaseCase stores an admin-curated case shown on the Desktop & Web Create launchpad.
type BeefTVShowcaseCase struct {
	ID                   string    `json:"id" gorm:"primaryKey;type:varchar(64)"`
	Category             string    `json:"category" gorm:"type:varchar(32);not null"`
	Mode                 string    `json:"mode" gorm:"type:varchar(32);default:''"`
	Badge                string    `json:"badge" gorm:"type:varchar(64);default:''"`
	Title                string    `json:"title" gorm:"type:varchar(120);not null"`
	Subtitle             string    `json:"subtitle" gorm:"type:varchar(255);default:''"`
	DurationLabel        string    `json:"durationLabel" gorm:"type:varchar(32);default:''"`
	Aspect               string    `json:"aspect" gorm:"type:varchar(16);default:'9:16'"`
	CoverVariant         string    `json:"coverVariant" gorm:"type:varchar(48);default:'viral-swap'"`
	PosterURL            string    `json:"posterUrl" gorm:"type:varchar(512);not null"`
	PreviewVideoURL      string    `json:"previewVideoUrl" gorm:"type:varchar(512);not null"`
	ReferenceVideoURL    string    `json:"referenceVideoUrl" gorm:"type:varchar(512);default:''"`
	TemplateBundleURL    string    `json:"templateBundleUrl" gorm:"type:varchar(512);default:''"`
	DefaultImageModel    string    `json:"defaultImageModel" gorm:"type:varchar(64);default:''"`
	DefaultVideoModel    string    `json:"defaultVideoModel" gorm:"type:varchar(64);default:''"`
	FeaturedModelsJSON   string    `json:"-" gorm:"type:text"`
	SeedReferenceVideo   *bool     `json:"seedReferenceVideo"`
	HasAudio             *bool     `json:"hasAudio"`
	WorkflowSummary      string    `json:"workflowSummary" gorm:"type:text"`
	StarterAssetsJSON    string    `json:"-" gorm:"type:text"`
	SkillID              string    `json:"skillId" gorm:"type:varchar(64);default:''"`
	SlotPlaceholder      string    `json:"slotPlaceholder" gorm:"type:varchar(255);default:''"`
	SlotMediaKind        string    `json:"slotMediaKind" gorm:"type:varchar(24);default:'image'"`
	SlotLabel            string    `json:"slotLabel" gorm:"type:varchar(120);default:''"`
	PromptTemplate       string    `json:"promptTemplate" gorm:"type:text"`
	ReplacementHintsJSON string    `json:"-" gorm:"type:text"`
	SortOrder            int       `json:"sortOrder" gorm:"default:0;index"`
	Enabled              bool      `json:"enabled" gorm:"not null;index"`
	CreatedAt            time.Time `json:"createdAt"`
	UpdatedAt            time.Time `json:"updatedAt"`
}

func (BeefTVShowcaseCase) TableName() string {
	return "beeftv_showcase_cases"
}

// ReplacementHints parses ReplacementHintsJSON into a non-nil slice.
func (c BeefTVShowcaseCase) ReplacementHints() []BeefTVShowcaseReplacementHint {
	if strings.TrimSpace(c.ReplacementHintsJSON) == "" {
		return []BeefTVShowcaseReplacementHint{}
	}
	var out []BeefTVShowcaseReplacementHint
	if err := json.Unmarshal([]byte(c.ReplacementHintsJSON), &out); err != nil || out == nil {
		return []BeefTVShowcaseReplacementHint{}
	}
	return out
}

func (c BeefTVShowcaseCase) FeaturedModels() []string {
	if strings.TrimSpace(c.FeaturedModelsJSON) == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(c.FeaturedModelsJSON), &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

func (c BeefTVShowcaseCase) StarterAssets() []BeefTVShowcaseStarterAsset {
	if strings.TrimSpace(c.StarterAssetsJSON) == "" {
		return nil
	}
	var out []BeefTVShowcaseStarterAsset
	if err := json.Unmarshal([]byte(c.StarterAssetsJSON), &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}

// BeefTVShowcaseCaseView is the API response DTO with parsed fields.
type BeefTVShowcaseCaseView struct {
	ID                 string                          `json:"id"`
	Category           string                          `json:"category"`
	Mode               string                          `json:"mode,omitempty"`
	Badge              string                          `json:"badge,omitempty"`
	Title              string                          `json:"title"`
	Subtitle           string                          `json:"subtitle"`
	DurationLabel      string                          `json:"durationLabel"`
	Aspect             string                          `json:"aspect"`
	CoverVariant       string                          `json:"coverVariant"`
	PosterURL          string                          `json:"posterUrl"`
	PreviewVideoURL    string                          `json:"previewVideoUrl"`
	ReferenceVideoURL  string                          `json:"referenceVideoUrl"`
	TemplateBundleURL  string                          `json:"templateBundleUrl,omitempty"`
	DefaultImageModel  string                          `json:"defaultImageModel"`
	DefaultVideoModel  string                          `json:"defaultVideoModel"`
	FeaturedModels     []string                        `json:"featuredModels,omitempty"`
	SeedReferenceVideo *bool                           `json:"seedReferenceVideo,omitempty"`
	HasAudio           *bool                           `json:"hasAudio,omitempty"`
	WorkflowSummary    string                          `json:"workflowSummary,omitempty"`
	StarterAssets      []BeefTVShowcaseStarterAsset    `json:"starterAssets,omitempty"`
	SkillID            string                          `json:"skillId"`
	SlotPlaceholder    string                          `json:"slotPlaceholder"`
	SlotMediaKind      string                          `json:"slotMediaKind"`
	SlotLabel          string                          `json:"slotLabel"`
	PromptTemplate     string                          `json:"promptTemplate"`
	ReplacementHints   []BeefTVShowcaseReplacementHint `json:"replacementHints"`
	SortOrder          int                             `json:"sortOrder"`
	Enabled            bool                            `json:"enabled"`
	CreatedAt          time.Time                       `json:"createdAt"`
	UpdatedAt          time.Time                       `json:"updatedAt"`
}

// ToView returns the persisted showcase record fields for admin management
// without applying runtime CDN URL rewriting.
func (c BeefTVShowcaseCase) ToView() BeefTVShowcaseCaseView {
	return BeefTVShowcaseCaseView{
		ID:                 c.ID,
		Category:           c.Category,
		Mode:               c.Mode,
		Badge:              c.Badge,
		Title:              c.Title,
		Subtitle:           c.Subtitle,
		DurationLabel:      c.DurationLabel,
		Aspect:             c.Aspect,
		CoverVariant:       c.CoverVariant,
		PosterURL:          c.PosterURL,
		PreviewVideoURL:    c.PreviewVideoURL,
		ReferenceVideoURL:  c.ReferenceVideoURL,
		TemplateBundleURL:  c.TemplateBundleURL,
		DefaultImageModel:  c.DefaultImageModel,
		DefaultVideoModel:  c.DefaultVideoModel,
		FeaturedModels:     c.FeaturedModels(),
		SeedReferenceVideo: c.SeedReferenceVideo,
		HasAudio:           c.HasAudio,
		WorkflowSummary:    c.WorkflowSummary,
		StarterAssets:      c.StarterAssets(),
		SkillID:            c.SkillID,
		SlotPlaceholder:    c.SlotPlaceholder,
		SlotMediaKind:      c.SlotMediaKind,
		SlotLabel:          c.SlotLabel,
		PromptTemplate:     c.PromptTemplate,
		ReplacementHints:   c.ReplacementHints(),
		SortOrder:          c.SortOrder,
		Enabled:            c.Enabled,
		CreatedAt:          c.CreatedAt,
		UpdatedAt:          c.UpdatedAt,
	}
}

// ToPublicView returns the public catalog DTO with legacy COS direct URLs
// rewritten to BEEFTV_SHOWCASE_MEDIA_BASE_URL when configured.
func (c BeefTVShowcaseCase) ToPublicView() BeefTVShowcaseCaseView {
	view := c.ToView()
	view.PosterURL = rewriteShowcaseMediaURL(view.PosterURL)
	view.PreviewVideoURL = rewriteShowcaseMediaURL(view.PreviewVideoURL)
	view.ReferenceVideoURL = rewriteShowcaseMediaURL(view.ReferenceVideoURL)
	view.TemplateBundleURL = rewriteShowcaseMediaURL(view.TemplateBundleURL)
	if len(view.StarterAssets) > 0 {
		rewritten := make([]BeefTVShowcaseStarterAsset, len(view.StarterAssets))
		for i, asset := range view.StarterAssets {
			asset.URL = rewriteShowcaseMediaURL(asset.URL)
			rewritten[i] = asset
		}
		view.StarterAssets = rewritten
	}
	return view
}

// OptionalNullableBool distinguishes omitted JSON fields from explicit null or boolean values.
type OptionalNullableBool struct {
	Set   bool
	Valid bool
	Value bool
}

// OptionalBool constructs a present, non-null OptionalNullableBool for Go callers.
func OptionalBool(v bool) OptionalNullableBool {
	return OptionalNullableBool{Set: true, Valid: true, Value: v}
}

// OptionalNullBool constructs a present, explicit-null OptionalNullableBool.
func OptionalNullBool() OptionalNullableBool {
	return OptionalNullableBool{Set: true, Valid: false}
}

func (o *OptionalNullableBool) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		o.Valid = false
		o.Value = false
		return nil
	}
	var b bool
	if err := json.Unmarshal(data, &b); err != nil {
		return err
	}
	o.Valid = true
	o.Value = b
	return nil
}

func (o OptionalNullableBool) Pointer() *bool {
	if !o.Set || !o.Valid {
		return nil
	}
	v := o.Value
	return &v
}

// BeefTVShowcaseCaseInput carries optional/full fields for create and update requests.
type BeefTVShowcaseCaseInput struct {
	ID                 *string                          `json:"id"`
	Category           *string                          `json:"category"`
	Mode               *string                          `json:"mode"`
	Badge              *string                          `json:"badge"`
	Title              *string                          `json:"title"`
	Subtitle           *string                          `json:"subtitle"`
	DurationLabel      *string                          `json:"durationLabel"`
	Aspect             *string                          `json:"aspect"`
	CoverVariant       *string                          `json:"coverVariant"`
	PosterURL          *string                          `json:"posterUrl"`
	PreviewVideoURL    *string                          `json:"previewVideoUrl"`
	ReferenceVideoURL  *string                          `json:"referenceVideoUrl"`
	TemplateBundleURL  *string                          `json:"templateBundleUrl"`
	DefaultImageModel  *string                          `json:"defaultImageModel"`
	DefaultVideoModel  *string                          `json:"defaultVideoModel"`
	FeaturedModels     *[]string                        `json:"featuredModels"`
	SeedReferenceVideo OptionalNullableBool             `json:"seedReferenceVideo"`
	HasAudio           OptionalNullableBool             `json:"hasAudio"`
	WorkflowSummary    *string                          `json:"workflowSummary"`
	StarterAssets      *[]BeefTVShowcaseStarterAsset    `json:"starterAssets"`
	SkillID            *string                          `json:"skillId"`
	SlotPlaceholder    *string                          `json:"slotPlaceholder"`
	SlotMediaKind      *string                          `json:"slotMediaKind"`
	SlotLabel          *string                          `json:"slotLabel"`
	PromptTemplate     *string                          `json:"promptTemplate"`
	ReplacementHints   *[]BeefTVShowcaseReplacementHint `json:"replacementHints"`
	SortOrder          *int                             `json:"sortOrder"`
	Enabled            *bool                            `json:"enabled"`
}

func ValidateBeefTVShowcaseURL(raw string, allowEmpty bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if allowEmpty {
			return "", nil
		}
		return "", fmt.Errorf("%w: URL 不能为空", ErrBeefTVShowcaseInvalidInput)
	}
	if len(trimmed) > 512 {
		return "", fmt.Errorf("%w: URL 长度不能超过 512 字符", ErrBeefTVShowcaseInvalidInput)
	}
	if strings.ContainsAny(trimmed, "\r\n\t ") {
		return "", fmt.Errorf("%w: URL 不能包含空白或控制字符", ErrBeefTVShowcaseInvalidInput)
	}
	if strings.HasPrefix(trimmed, "/") {
		if strings.HasPrefix(trimmed, "//") {
			return "", fmt.Errorf("%w: 不允许使用协议相对路径 URL", ErrBeefTVShowcaseInvalidInput)
		}
		if !strings.HasPrefix(trimmed, "/showcase/") || len(trimmed) <= len("/showcase/") {
			return "", fmt.Errorf("%w: 相对路径必须位于 /showcase/ 目录下", ErrBeefTVShowcaseInvalidInput)
		}
		if strings.Contains(trimmed, "..") || strings.Contains(trimmed, "\\") {
			return "", fmt.Errorf("%w: URL 包含非法路径片段", ErrBeefTVShowcaseInvalidInput)
		}
		return trimmed, nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: URL 格式不合法", ErrBeefTVShowcaseInvalidInput)
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "https":
		if strings.TrimSpace(parsed.Host) == "" {
			return "", fmt.Errorf("%w: HTTPS URL 缺少主机名", ErrBeefTVShowcaseInvalidInput)
		}
		return trimmed, nil
	case "http":
		host := strings.ToLower(parsed.Hostname())
		if host == "localhost" || host == "127.0.0.1" {
			return trimmed, nil
		}
		return "", fmt.Errorf("%w: 仅允许 https:// 或 /showcase/ 路径（本地开发仅限 localhost/127.0.0.1）", ErrBeefTVShowcaseInvalidInput)
	default:
		return "", fmt.Errorf("%w: 不支持的 URL 协议 %q", ErrBeefTVShowcaseInvalidInput, scheme)
	}
}

func normalizeAndValidateShowcaseHints(hints []BeefTVShowcaseReplacementHint) (string, error) {
	if len(hints) > 20 {
		return "", fmt.Errorf("%w: 替换提示最多支持 20 条", ErrBeefTVShowcaseInvalidInput)
	}
	normalized := make([]BeefTVShowcaseReplacementHint, 0, len(hints))
	seenIDs := make(map[string]struct{}, len(hints))
	for i, h := range hints {
		id := strings.TrimSpace(h.ID)
		label := strings.TrimSpace(h.Label)
		value := strings.TrimSpace(h.Value)
		if id == "" || label == "" || value == "" {
			return "", fmt.Errorf("%w: 第 %d 条替换提示的 id、label、value 均不能为空", ErrBeefTVShowcaseInvalidInput, i+1)
		}
		if len(id) > 64 || !showcaseCoverVariantPattern.MatchString(id) {
			return "", fmt.Errorf("%w: 替换提示 id %q 格式不合法", ErrBeefTVShowcaseInvalidInput, id)
		}
		if utf8.RuneCountInString(label) > 64 {
			return "", fmt.Errorf("%w: 替换提示 label 长度不能超过 64 字", ErrBeefTVShowcaseInvalidInput)
		}
		if utf8.RuneCountInString(value) > 500 {
			return "", fmt.Errorf("%w: 替换提示 value 长度不能超过 500 字", ErrBeefTVShowcaseInvalidInput)
		}
		if _, exists := seenIDs[id]; exists {
			return "", fmt.Errorf("%w: 替换提示 id %q 重复", ErrBeefTVShowcaseInvalidInput, id)
		}
		seenIDs[id] = struct{}{}
		normalized = append(normalized, BeefTVShowcaseReplacementHint{
			ID:    id,
			Label: label,
			Value: value,
		})
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func normalizeAndValidateFeaturedModels(models []string) (string, error) {
	if len(models) > 8 {
		return "", fmt.Errorf("%w: 推荐模型最多支持 8 个", ErrBeefTVShowcaseInvalidInput)
	}
	out := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, raw := range models {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if len(m) > 64 {
			return "", fmt.Errorf("%w: 模型 ID 长度不能超过 64 字符", ErrBeefTVShowcaseInvalidInput)
		}
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	return encodeJSONCompact(out)
}

func normalizeAndValidateShowcaseStarterAssets(assets []BeefTVShowcaseStarterAsset) (string, error) {
	if len(assets) > 8 {
		return "", fmt.Errorf("%w: 示例素材最多支持 8 个", ErrBeefTVShowcaseInvalidInput)
	}
	out := make([]BeefTVShowcaseStarterAsset, 0, len(assets))
	for i, asset := range assets {
		kind := strings.ToLower(strings.TrimSpace(asset.Kind))
		if _, ok := validShowcaseStarterKinds[kind]; !ok {
			return "", fmt.Errorf("%w: 第 %d 个示例素材类型 %q 不受支持", ErrBeefTVShowcaseInvalidInput, i+1, asset.Kind)
		}
		label := strings.TrimSpace(asset.Label)
		if label == "" || utf8.RuneCountInString(label) > 80 {
			return "", fmt.Errorf("%w: 第 %d 个示例素材名称不能为空且不能超过 80 字", ErrBeefTVShowcaseInvalidInput, i+1)
		}
		safeURL, err := ValidateBeefTVShowcaseURL(asset.URL, false)
		if err != nil {
			return "", fmt.Errorf("%w: 第 %d 个示例素材 %v", ErrBeefTVShowcaseInvalidInput, i+1, err)
		}
		out = append(out, BeefTVShowcaseStarterAsset{
			Kind:  kind,
			Label: label,
			URL:   safeURL,
			Role:  strings.TrimSpace(asset.Role),
		})
	}
	return encodeJSONCompact(out)
}

func validateBeefTVShowcaseCase(item *BeefTVShowcaseCase) error {
	item.ID = strings.TrimSpace(item.ID)
	if item.ID == "" || len(item.ID) > 64 || !showcaseSlugPattern.MatchString(item.ID) {
		return fmt.Errorf("%w: 案例 ID 必须为 1-64 位小写字母、数字或连字符 [a-z0-9-]+", ErrBeefTVShowcaseInvalidInput)
	}

	item.Category = strings.TrimSpace(item.Category)
	if _, ok := validShowcaseCategories[item.Category]; !ok {
		return fmt.Errorf("%w: 不支持的案例分类 %q", ErrBeefTVShowcaseInvalidInput, item.Category)
	}

	item.Title = strings.TrimSpace(item.Title)
	if item.Title == "" || utf8.RuneCountInString(item.Title) > 120 {
		return fmt.Errorf("%w: 案例标题不能为空且不能超过 120 字", ErrBeefTVShowcaseInvalidInput)
	}

	item.Subtitle = strings.TrimSpace(item.Subtitle)
	if utf8.RuneCountInString(item.Subtitle) > 255 {
		return fmt.Errorf("%w: 案例副标题不能超过 255 字", ErrBeefTVShowcaseInvalidInput)
	}

	item.DurationLabel = strings.TrimSpace(item.DurationLabel)
	if utf8.RuneCountInString(item.DurationLabel) > 32 {
		return fmt.Errorf("%w: 时长标签不能超过 32 字", ErrBeefTVShowcaseInvalidInput)
	}

	item.Aspect = strings.TrimSpace(item.Aspect)
	if item.Aspect == "" {
		item.Aspect = "9:16"
	}
	if _, ok := validShowcaseAspects[item.Aspect]; !ok {
		return fmt.Errorf("%w: 不支持的画幅比例 %q（仅支持 9:16、16:9、1:1）", ErrBeefTVShowcaseInvalidInput, item.Aspect)
	}

	item.CoverVariant = strings.TrimSpace(item.CoverVariant)
	if item.CoverVariant == "" {
		item.CoverVariant = "viral-swap"
	}
	if len(item.CoverVariant) > 48 || !showcaseCoverVariantPattern.MatchString(item.CoverVariant) {
		return fmt.Errorf("%w: 封面变体标识不合法", ErrBeefTVShowcaseInvalidInput)
	}

	posterURL, err := ValidateBeefTVShowcaseURL(item.PosterURL, false)
	if err != nil {
		return fmt.Errorf("%w: 封面图 %v", ErrBeefTVShowcaseInvalidInput, err)
	}
	item.PosterURL = posterURL

	previewVideoURL, err := ValidateBeefTVShowcaseURL(item.PreviewVideoURL, false)
	if err != nil {
		return fmt.Errorf("%w: 预览视频 %v", ErrBeefTVShowcaseInvalidInput, err)
	}
	item.PreviewVideoURL = previewVideoURL

	referenceVideoURL, err := ValidateBeefTVShowcaseURL(item.ReferenceVideoURL, true)
	if err != nil {
		return fmt.Errorf("%w: 参考视频 %v", ErrBeefTVShowcaseInvalidInput, err)
	}
	item.ReferenceVideoURL = referenceVideoURL

	templateBundleURL, err := ValidateBeefTVShowcaseURL(item.TemplateBundleURL, true)
	if err != nil {
		return fmt.Errorf("%w: 同款画布包 %v", ErrBeefTVShowcaseInvalidInput, err)
	}
	item.TemplateBundleURL = templateBundleURL

	item.DefaultImageModel = strings.TrimSpace(item.DefaultImageModel)
	if utf8.RuneCountInString(item.DefaultImageModel) > 64 {
		return fmt.Errorf("%w: 默认图像模型不能超过 64 字符", ErrBeefTVShowcaseInvalidInput)
	}

	item.DefaultVideoModel = strings.TrimSpace(item.DefaultVideoModel)
	if utf8.RuneCountInString(item.DefaultVideoModel) > 64 {
		return fmt.Errorf("%w: 默认视频模型不能超过 64 字符", ErrBeefTVShowcaseInvalidInput)
	}

	item.SkillID = strings.TrimSpace(item.SkillID)
	if utf8.RuneCountInString(item.SkillID) > 64 {
		return fmt.Errorf("%w: Skill ID 不能超过 64 字符", ErrBeefTVShowcaseInvalidInput)
	}

	item.SlotPlaceholder = strings.TrimSpace(item.SlotPlaceholder)
	if utf8.RuneCountInString(item.SlotPlaceholder) > 255 {
		return fmt.Errorf("%w: 槽位占位提示不能超过 255 字", ErrBeefTVShowcaseInvalidInput)
	}

	item.SlotMediaKind = strings.TrimSpace(item.SlotMediaKind)
	if item.SlotMediaKind == "" {
		item.SlotMediaKind = "image"
	}
	if _, ok := validShowcaseSlotMediaKinds[item.SlotMediaKind]; !ok {
		return fmt.Errorf("%w: 不支持的槽位素材类型 %q（仅支持 image、video、audio、image_or_audio、none）", ErrBeefTVShowcaseInvalidInput, item.SlotMediaKind)
	}

	item.Mode = strings.TrimSpace(item.Mode)
	if _, ok := validShowcaseModes[item.Mode]; !ok {
		return fmt.Errorf("%w: 不支持的案例模式 %q", ErrBeefTVShowcaseInvalidInput, item.Mode)
	}

	item.Badge = strings.TrimSpace(item.Badge)
	if utf8.RuneCountInString(item.Badge) > 64 {
		return fmt.Errorf("%w: 徽章文案不能超过 64 字", ErrBeefTVShowcaseInvalidInput)
	}

	item.WorkflowSummary = strings.TrimSpace(item.WorkflowSummary)
	if utf8.RuneCountInString(item.WorkflowSummary) > 500 {
		return fmt.Errorf("%w: 流程说明不能超过 500 字", ErrBeefTVShowcaseInvalidInput)
	}

	item.SlotLabel = strings.TrimSpace(item.SlotLabel)
	if utf8.RuneCountInString(item.SlotLabel) > 120 {
		return fmt.Errorf("%w: 槽位标签不能超过 120 字", ErrBeefTVShowcaseInvalidInput)
	}

	item.PromptTemplate = strings.TrimSpace(item.PromptTemplate)
	if strings.TrimSpace(item.ReplacementHintsJSON) == "" {
		item.ReplacementHintsJSON = "[]"
	}
	return nil
}

// EnsureDefaultBeefTVShowcaseCases seeds the 7 curated showcase cases only when the table is empty.
// Never overwrites or re-inserts rows once operators have existing data.
func EnsureDefaultBeefTVShowcaseCases() error {
	return ensureDefaultBeefTVShowcaseCasesWithDB(DB)
}

func ensureDefaultBeefTVShowcaseCasesWithDB(db *gorm.DB) error {
	if db == nil {
		return errors.New("database is nil")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&BeefTVShowcaseCase{}).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
		now := time.Now().UTC()
		defaults := defaultBeefTVShowcaseCases(now)
		return tx.Create(&defaults).Error
	})
}

// ListBeefTVShowcaseCases returns showcase cases ordered by sort_order ASC, id ASC.
func ListBeefTVShowcaseCases(includeDisabled bool) ([]BeefTVShowcaseCase, error) {
	if DB == nil {
		return nil, errors.New("database is nil")
	}
	query := DB.Model(&BeefTVShowcaseCase{}).Order("sort_order ASC, id ASC")
	if !includeDisabled {
		query = query.Where("enabled = ?", true)
	}
	var items []BeefTVShowcaseCase
	if err := query.Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// CreateBeefTVShowcaseCase validates and inserts a new showcase case.
func CreateBeefTVShowcaseCase(input BeefTVShowcaseCaseInput) (*BeefTVShowcaseCase, error) {
	if DB == nil {
		return nil, errors.New("database is nil")
	}
	strVal := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	hints := []BeefTVShowcaseReplacementHint{}
	if input.ReplacementHints != nil {
		hints = *input.ReplacementHints
	}
	hintsJSON, err := normalizeAndValidateShowcaseHints(hints)
	if err != nil {
		return nil, err
	}
	featuredModelsJSON := "[]"
	if input.FeaturedModels != nil {
		featuredModelsJSON, err = normalizeAndValidateFeaturedModels(*input.FeaturedModels)
		if err != nil {
			return nil, err
		}
	}
	starterAssetsJSON := "[]"
	if input.StarterAssets != nil {
		starterAssetsJSON, err = normalizeAndValidateShowcaseStarterAssets(*input.StarterAssets)
		if err != nil {
			return nil, err
		}
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}

	item := BeefTVShowcaseCase{
		ID:                   strVal(input.ID),
		Category:             strVal(input.Category),
		Mode:                 strVal(input.Mode),
		Badge:                strVal(input.Badge),
		Title:                strVal(input.Title),
		Subtitle:             strVal(input.Subtitle),
		DurationLabel:        strVal(input.DurationLabel),
		Aspect:               strVal(input.Aspect),
		CoverVariant:         strVal(input.CoverVariant),
		PosterURL:            strVal(input.PosterURL),
		PreviewVideoURL:      strVal(input.PreviewVideoURL),
		ReferenceVideoURL:    strVal(input.ReferenceVideoURL),
		TemplateBundleURL:    strVal(input.TemplateBundleURL),
		DefaultImageModel:    strVal(input.DefaultImageModel),
		DefaultVideoModel:    strVal(input.DefaultVideoModel),
		FeaturedModelsJSON:   featuredModelsJSON,
		SeedReferenceVideo:   input.SeedReferenceVideo.Pointer(),
		HasAudio:             input.HasAudio.Pointer(),
		WorkflowSummary:      strVal(input.WorkflowSummary),
		StarterAssetsJSON:    starterAssetsJSON,
		SkillID:              strVal(input.SkillID),
		SlotPlaceholder:      strVal(input.SlotPlaceholder),
		SlotMediaKind:        strVal(input.SlotMediaKind),
		SlotLabel:            strVal(input.SlotLabel),
		PromptTemplate:       strVal(input.PromptTemplate),
		ReplacementHintsJSON: hintsJSON,
		Enabled:              enabled,
	}
	if err := validateBeefTVShowcaseCase(&item); err != nil {
		return nil, err
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		var existingCount int64
		if err := tx.Model(&BeefTVShowcaseCase{}).Where("id = ?", item.ID).Count(&existingCount).Error; err != nil {
			return err
		}
		if existingCount > 0 {
			return fmt.Errorf("%w: %s", ErrBeefTVShowcaseConflict, item.ID)
		}
		if input.SortOrder != nil {
			item.SortOrder = *input.SortOrder
		} else {
			var maxOrder struct {
				MaxOrder int
			}
			if err := tx.Model(&BeefTVShowcaseCase{}).Select("COALESCE(MAX(sort_order), 0) AS max_order").Scan(&maxOrder).Error; err != nil {
				return err
			}
			item.SortOrder = maxOrder.MaxOrder + 10
		}
		// Select("*") ensures explicit false values (e.g. enabled=false) override DB DEFAULT true.
		return tx.Select("*").Create(&item).Error
	})
	if err != nil {
		return nil, err
	}
	return &item, nil
}

// UpdateBeefTVShowcaseCase applies partial or full updates to an existing showcase case.
func UpdateBeefTVShowcaseCase(id string, input BeefTVShowcaseCaseInput) (*BeefTVShowcaseCase, error) {
	if DB == nil {
		return nil, errors.New("database is nil")
	}
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 64 || !showcaseSlugPattern.MatchString(id) {
		return nil, fmt.Errorf("%w: 无效的案例 ID", ErrBeefTVShowcaseInvalidInput)
	}

	var updated BeefTVShowcaseCase
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing BeefTVShowcaseCase
		if err := tx.Where("id = ?", id).First(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVShowcaseNotFound
			}
			return err
		}

		if input.Category != nil {
			existing.Category = *input.Category
		}
		if input.Mode != nil {
			existing.Mode = *input.Mode
		}
		if input.Badge != nil {
			existing.Badge = *input.Badge
		}
		if input.Title != nil {
			existing.Title = *input.Title
		}
		if input.Subtitle != nil {
			existing.Subtitle = *input.Subtitle
		}
		if input.DurationLabel != nil {
			existing.DurationLabel = *input.DurationLabel
		}
		if input.Aspect != nil {
			existing.Aspect = *input.Aspect
		}
		if input.CoverVariant != nil {
			existing.CoverVariant = *input.CoverVariant
		}
		if input.PosterURL != nil {
			existing.PosterURL = *input.PosterURL
		}
		if input.PreviewVideoURL != nil {
			existing.PreviewVideoURL = *input.PreviewVideoURL
		}
		if input.ReferenceVideoURL != nil {
			existing.ReferenceVideoURL = *input.ReferenceVideoURL
		}
		if input.TemplateBundleURL != nil {
			existing.TemplateBundleURL = *input.TemplateBundleURL
		}
		if input.DefaultImageModel != nil {
			existing.DefaultImageModel = *input.DefaultImageModel
		}
		if input.DefaultVideoModel != nil {
			existing.DefaultVideoModel = *input.DefaultVideoModel
		}
		if input.FeaturedModels != nil {
			fmJSON, err := normalizeAndValidateFeaturedModels(*input.FeaturedModels)
			if err != nil {
				return err
			}
			existing.FeaturedModelsJSON = fmJSON
		}
		if input.SeedReferenceVideo.Set {
			existing.SeedReferenceVideo = input.SeedReferenceVideo.Pointer()
		}
		if input.HasAudio.Set {
			existing.HasAudio = input.HasAudio.Pointer()
		}
		if input.WorkflowSummary != nil {
			existing.WorkflowSummary = *input.WorkflowSummary
		}
		if input.StarterAssets != nil {
			saJSON, err := normalizeAndValidateShowcaseStarterAssets(*input.StarterAssets)
			if err != nil {
				return err
			}
			existing.StarterAssetsJSON = saJSON
		}
		if input.SkillID != nil {
			existing.SkillID = *input.SkillID
		}
		if input.SlotPlaceholder != nil {
			existing.SlotPlaceholder = *input.SlotPlaceholder
		}
		if input.SlotMediaKind != nil {
			existing.SlotMediaKind = *input.SlotMediaKind
		}
		if input.SlotLabel != nil {
			existing.SlotLabel = *input.SlotLabel
		}
		if input.PromptTemplate != nil {
			existing.PromptTemplate = *input.PromptTemplate
		}
		if input.ReplacementHints != nil {
			hintsJSON, err := normalizeAndValidateShowcaseHints(*input.ReplacementHints)
			if err != nil {
				return err
			}
			existing.ReplacementHintsJSON = hintsJSON
		}
		if input.SortOrder != nil {
			existing.SortOrder = *input.SortOrder
		}
		if input.Enabled != nil {
			existing.Enabled = *input.Enabled
		}

		if err := validateBeefTVShowcaseCase(&existing); err != nil {
			return err
		}
		if err := tx.Save(&existing).Error; err != nil {
			return err
		}
		updated = existing
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// DeleteBeefTVShowcaseCase deletes a showcase case by ID.
func DeleteBeefTVShowcaseCase(id string) error {
	if DB == nil {
		return errors.New("database is nil")
	}
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 64 || !showcaseSlugPattern.MatchString(id) {
		return fmt.Errorf("%w: 无效的案例 ID", ErrBeefTVShowcaseInvalidInput)
	}
	res := DB.Where("id = ?", id).Delete(&BeefTVShowcaseCase{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrBeefTVShowcaseNotFound
	}
	return nil
}

// ReorderBeefTVShowcaseCases updates sort_order (10, 20, ...) matching the given ID sequence.
func ReorderBeefTVShowcaseCases(ids []string) ([]BeefTVShowcaseCase, error) {
	if DB == nil {
		return nil, errors.New("database is nil")
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: 排序 ID 列表不能为空", ErrBeefTVShowcaseInvalidInput)
	}

	cleaned := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || !showcaseSlugPattern.MatchString(id) {
			return nil, fmt.Errorf("%w: 无效的案例 ID %q", ErrBeefTVShowcaseInvalidInput, raw)
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("%w: 排序列表包含重复 ID %q", ErrBeefTVShowcaseInvalidInput, id)
		}
		seen[id] = struct{}{}
		cleaned = append(cleaned, id)
	}

	var result []BeefTVShowcaseCase
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing []BeefTVShowcaseCase
		if err := tx.Order("sort_order ASC, id ASC").Find(&existing).Error; err != nil {
			return err
		}
		byID := make(map[string]BeefTVShowcaseCase, len(existing))
		for _, item := range existing {
			byID[item.ID] = item
		}
		for _, id := range cleaned {
			if _, ok := byID[id]; !ok {
				return fmt.Errorf("%w: %s", ErrBeefTVShowcaseNotFound, id)
			}
		}

		orderedIDs := make([]string, 0, len(existing))
		orderedIDs = append(orderedIDs, cleaned...)
		for _, item := range existing {
			if _, listed := seen[item.ID]; !listed {
				orderedIDs = append(orderedIDs, item.ID)
			}
		}

		now := time.Now().UTC()
		for idx, id := range orderedIDs {
			nextOrder := (idx + 1) * 10
			if err := tx.Model(&BeefTVShowcaseCase{}).
				Where("id = ?", id).
				Updates(map[string]interface{}{
					"sort_order": nextOrder,
					"updated_at": now,
				}).Error; err != nil {
				return err
			}
		}

		if err := tx.Order("sort_order ASC, id ASC").Find(&result).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
