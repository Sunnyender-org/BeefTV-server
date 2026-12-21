package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/model"
)

const (
	EcosystemPrefix                = "/api/beeftv/ecosystem/v1"
	EcosystemKindPlugin            = "plugin"
	EcosystemKindShowcase          = "showcase"
	EcosystemMaxPluginArchiveBytes = 50 << 20
	EcosystemMaxPluginExpandBytes  = 100 << 20
	// Fits safely inside ops/beeftv.nginx.conf client_max_body_size 100m + multipart overhead.
	EcosystemMaxShowArchiveBytes = 95 << 20
	EcosystemMaxShowExpandBytes  = 500 << 20
	EcosystemMaxManifestBytes    = 2 << 20
	EcosystemMaxTextScanBytes    = 2 << 20
	EcosystemMaxEntryCount       = 10000
	EcosystemMaxSearchLen        = 200
	EcosystemMaxPage             = 100000
)

var ecosystemSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)

type EcosystemDraftInput struct {
	Kind     string         `json:"kind"`
	Slug     string         `json:"slug"`
	Title    string         `json:"title"`
	Summary  string         `json:"summary"`
	Category string         `json:"category"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

type EcosystemReviewInput struct {
	Decision string `json:"decision"` // "approve" | "reject"
	Reason   string `json:"reason"`
}

type EcosystemUnlistInput struct {
	Reason string `json:"reason"`
}

type EcosystemValidation struct {
	EntryCount     int    `json:"entryCount"`
	ExpandedBytes  int64  `json:"expandedBytes"`
	PluginID       string `json:"pluginId,omitempty"`
	PluginName     string `json:"pluginName,omitempty"`
	PluginVersion  string `json:"pluginVersion,omitempty"`
	ProjectCount   int    `json:"projectCount,omitempty"`
	TotalNodeCount int    `json:"totalNodeCount,omitempty"`
}

type EcosystemSubmissionView struct {
	ID            string               `json:"id"`
	OwnerID       int                  `json:"ownerId,omitempty"`
	Author        string               `json:"author"`
	Kind          string               `json:"kind"`
	Slug          string               `json:"slug"`
	Title         string               `json:"title"`
	Summary       string               `json:"summary"`
	Category      string               `json:"category,omitempty"`
	Metadata      map[string]any       `json:"metadata,omitempty"`
	Status        string               `json:"status"`
	ArchiveSHA256 string               `json:"archiveSha256,omitempty"`
	ArchiveBytes  int64                `json:"archiveBytes,omitempty"`
	Validation    *EcosystemValidation `json:"validation,omitempty"`
	ReviewReason  string               `json:"reviewReason,omitempty"`
	ArchiveURL    string               `json:"archiveUrl,omitempty"`
	CreatedAt     string               `json:"createdAt"`
	UpdatedAt     string               `json:"updatedAt"`
	PublishedAt   string               `json:"publishedAt,omitempty"`
}

type EcosystemListResult struct {
	Items    []EcosystemSubmissionView `json:"items"`
	Total    int64                     `json:"total"`
	Page     int                       `json:"page"`
	PageSize int                       `json:"pageSize"`
}

func ecosystemMaxBytes(kind string) (archiveMax, expandedMax int64, ok bool) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case EcosystemKindPlugin:
		return EcosystemMaxPluginArchiveBytes, EcosystemMaxPluginExpandBytes, true
	case EcosystemKindShowcase:
		return EcosystemMaxShowArchiveBytes, EcosystemMaxShowExpandBytes, true
	default:
		return 0, 0, false
	}
}

func ecosystemView(row model.BeefTVEcosystemSubmission, includeOwner, includePublicURL bool) EcosystemSubmissionView {
	v := EcosystemSubmissionView{
		ID:            row.ID,
		Author:        row.Author,
		Kind:          row.Kind,
		Slug:          row.Slug,
		Title:         row.Title,
		Summary:       row.Summary,
		Category:      row.Category,
		Status:        row.Status,
		ArchiveSHA256: strings.TrimSpace(row.ArchiveSHA256),
		ArchiveBytes:  row.ArchiveBytes,
		ReviewReason:  row.ReviewReason,
		CreatedAt:     hubTime(row.CreatedAt),
		UpdatedAt:     hubTime(row.UpdatedAt),
	}
	if includeOwner {
		v.OwnerID = row.OwnerID
	}
	if row.PublishedAt > 0 {
		v.PublishedAt = hubTime(row.PublishedAt)
	}
	if strings.TrimSpace(row.MetadataJSON) != "" {
		var meta map[string]any
		if json.Unmarshal([]byte(row.MetadataJSON), &meta) == nil && len(meta) > 0 {
			v.Metadata = meta
		}
	}
	if strings.TrimSpace(row.ValidationJSON) != "" {
		var val EcosystemValidation
		if json.Unmarshal([]byte(row.ValidationJSON), &val) == nil {
			v.Validation = &val
		}
	}
	if includePublicURL && row.Status == "approved" {
		plural := "plugins"
		if row.Kind == EcosystemKindShowcase {
			plural = "showcases"
		}
		v.ArchiveURL = fmt.Sprintf("%s/%s/%s/archive", EcosystemPrefix, plural, row.ID)
	}
	return v
}

func validateEcosystemArchive(kind string, raw []byte) (EcosystemValidation, error) {
	fail := func(msg string) (EcosystemValidation, error) {
		return EcosystemValidation{}, hubError(422, "invalid_package", msg)
	}
	archiveMax, expandedMax, ok := ecosystemMaxBytes(kind)
	if !ok {
		return fail("不支持的投稿类型，仅支持 plugin 或 showcase")
	}
	if len(raw) == 0 || int64(len(raw)) > archiveMax {
		return fail(fmt.Sprintf("ZIP 体积无效或超过 %d MiB", archiveMax>>20))
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return fail("请上传有效的 ZIP 压缩包")
	}
	if zr.Comment != "" {
		return fail("ZIP 不能包含注释字段")
	}
	if len(zr.File) > EcosystemMaxEntryCount {
		return fail("ZIP 文件条目数量超出上限")
	}
	seen := map[string]bool{}
	var total int64
	var manifestRaw, projectsRaw []byte
	manifestCount := 0
	projectsCount := 0
	entryCount := 0

	for _, f := range zr.File {
		name := f.Name
		if (!f.Mode().IsRegular() && !f.FileInfo().IsDir()) || f.Flags&1 != 0 {
			return fail("不支持加密文件或符号链接")
		}
		if !utf8.ValidString(name) || len(name) > 512 || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || strings.Contains(name, ":") || strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return fail("ZIP 文件路径不安全")
		}
		parts := strings.Split(strings.TrimSuffix(name, "/"), "/")
		for _, p := range parts {
			if p == ".." || p == "." || p == "" {
				return fail("ZIP 文件路径越界")
			}
		}
		if f.FileInfo().IsDir() {
			continue
		}
		base := parts[len(parts)-1]
		if skillHubSecretFileName(base) {
			return fail("包内疑似包含私密配置文件，请先移除")
		}
		low := strings.ToLower(name)
		if seen[low] {
			return fail("ZIP 含重复或大小写冲突文件")
		}
		seen[low] = true
		entryCount++

		rc, err := f.Open()
		if err != nil {
			return fail("无法读取 ZIP 条目")
		}
		remaining := expandedMax - total
		if remaining < 0 {
			_ = rc.Close()
			return fail("ZIP 解压总体积超出上限")
		}

		isManifest := kind == EcosystemKindPlugin && (name == "manifest.json" || (len(parts) == 2 && parts[1] == "manifest.json"))
		isProjects := kind == EcosystemKindShowcase && name == "projects.json"

		if isManifest || isProjects {
			limit := int64(EcosystemMaxManifestBytes)
			if remaining < limit {
				limit = remaining
			}
			data, readErr := io.ReadAll(io.LimitReader(rc, limit+1))
			_ = rc.Close()
			if readErr != nil {
				return fail("读取 ZIP 条目失败")
			}
			if int64(len(data)) > remaining {
				return fail("ZIP 解压总体积超出上限")
			}
			if int64(len(data)) > EcosystemMaxManifestBytes {
				return fail("元数据文件超过 2 MiB 大小限制")
			}
			if skillHubCredentialLiteral(string(data)) {
				return fail("包内疑似包含私钥或敏感凭据，请先移除")
			}
			total += int64(len(data))
			if isManifest {
				manifestCount++
				if manifestCount > 1 {
					return fail("插件包不能包含多个 manifest.json")
				}
				manifestRaw = data
			} else {
				projectsCount++
				if projectsCount > 1 {
					return fail("画布案例包不能包含多个 projects.json")
				}
				projectsRaw = data
			}
			continue
		}

		// Scan up to the first 2 MiB of every non-metadata entry for credential literals,
		// then stream any remainder straight to io.Discard to keep memory bounded.
		prefixLimit := int64(EcosystemMaxTextScanBytes)
		if remaining < prefixLimit {
			prefixLimit = remaining
		}
		prefix, readErr := io.ReadAll(io.LimitReader(rc, prefixLimit+1))
		if readErr != nil {
			_ = rc.Close()
			return fail("读取 ZIP 条目失败")
		}
		if int64(len(prefix)) > remaining {
			_ = rc.Close()
			return fail("ZIP 解压总体积超出上限")
		}
		if skillHubCredentialLiteral(string(prefix)) {
			_ = rc.Close()
			return fail("包内疑似包含私钥或敏感凭据，请先移除")
		}
		total += int64(len(prefix))
		if int64(len(prefix)) > prefixLimit {
			rest := expandedMax - total
			n, copyErr := io.Copy(io.Discard, io.LimitReader(rc, rest+1))
			_ = rc.Close()
			if copyErr != nil {
				return fail("读取 ZIP 条目失败")
			}
			if n > rest {
				return fail("ZIP 解压总体积超出上限")
			}
			total += n
		} else {
			_ = rc.Close()
		}
	}

	val := EcosystemValidation{EntryCount: entryCount, ExpandedBytes: total}
	if kind == EcosystemKindPlugin {
		if len(manifestRaw) == 0 {
			return fail("插件包缺少 manifest.json")
		}
		var mf struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(manifestRaw, &mf); err != nil {
			return fail("插件 manifest.json 格式无效")
		}
		mf.ID = strings.TrimSpace(mf.ID)
		mf.Name = strings.TrimSpace(mf.Name)
		mf.Version = strings.TrimSpace(mf.Version)
		if !ecosystemSlugPattern.MatchString(mf.ID) || mf.Name == "" || mf.Version == "" ||
			utf8.RuneCountInString(mf.Name) > 120 || utf8.RuneCountInString(mf.Version) > 64 {
			return fail("插件 manifest.json 必须包含合法 id（小写字母/数字/短横线）、name（≤120字）与 version（≤64字）")
		}
		val.PluginID = mf.ID
		val.PluginName = mf.Name
		val.PluginVersion = mf.Version
	} else {
		if len(projectsRaw) == 0 {
			return fail("画布案例包缺少 projects.json")
		}
		var pj struct {
			App      string `json:"app"`
			Version  int    `json:"version"`
			Projects []struct {
				Project struct {
					Nodes []any `json:"nodes"`
				} `json:"project"`
			} `json:"projects"`
		}
		if err := json.Unmarshal(projectsRaw, &pj); err != nil {
			return fail("projects.json 格式无效")
		}
		if pj.App != "infinite-canvas" || pj.Version != 4 || len(pj.Projects) == 0 {
			return fail("projects.json 必须为 infinite-canvas v4 工程包且至少包含一个画布")
		}
		totalNodes := 0
		for _, p := range pj.Projects {
			totalNodes += len(p.Project.Nodes)
		}
		val.ProjectCount = len(pj.Projects)
		val.TotalNodeCount = totalNodes
	}
	return val, nil
}

func (h *SkillHub) newEcosystemObjectKey() (string, error) {
	key, err := BuildOpaqueObjectKey(ObjectKindEcosystemPackage, mustDecodeHex16(hubID("")))
	if err != nil {
		return "", err
	}
	if hybrid, ok := h.Store.(*HybridObjectStore); ok && hybrid.cos != nil {
		_, id, parseErr := ParseObjectKey(key)
		if parseErr != nil {
			return "", parseErr
		}
		return BuildCOSObjectKey(ObjectKindEcosystemPackage, id)
	}
	return key, nil
}

func mustDecodeHex16(s string) []byte {
	if len(s) != 32 {
		return nil
	}
	out := make([]byte, 16)
	for i := 0; i < 16; i++ {
		hi := hexVal(s[i*2])
		lo := hexVal(s[i*2+1])
		if hi < 0 || lo < 0 {
			return nil
		}
		out[i] = byte(hi<<4 | lo)
	}
	return out
}

func hexVal(b byte) int {
	switch {
	case b >= '0' && b <= '9':
		return int(b - '0')
	case b >= 'a' && b <= 'f':
		return int(b-'a') + 10
	case b >= 'A' && b <= 'F':
		return int(b-'A') + 10
	default:
		return -1
	}
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "duplicate entry") || strings.Contains(msg, "duplicate key")
}

func (h *SkillHub) CreateEcosystemDraft(ownerID int, input EcosystemDraftInput) (EcosystemSubmissionView, error) {
	kind := strings.ToLower(strings.TrimSpace(input.Kind))
	if _, _, ok := ecosystemMaxBytes(kind); !ok {
		return EcosystemSubmissionView{}, hubError(400, "invalid_kind", "kind 必须为 plugin 或 showcase")
	}
	slug := strings.ToLower(strings.TrimSpace(input.Slug))
	if !ecosystemSlugPattern.MatchString(slug) {
		return EcosystemSubmissionView{}, hubError(400, "invalid_slug", "slug 须为 2-64 位小写字母、数字或短横线，且以字母或数字开头")
	}
	title := strings.TrimSpace(input.Title)
	if title == "" || utf8.RuneCountInString(title) > 120 {
		return EcosystemSubmissionView{}, hubError(400, "invalid_title", "title 必填且不超过 120 字")
	}
	summary := strings.TrimSpace(input.Summary)
	if utf8.RuneCountInString(summary) > 1024 {
		return EcosystemSubmissionView{}, hubError(400, "invalid_summary", "summary 不得超过 1024 字")
	}
	category := strings.TrimSpace(input.Category)
	if utf8.RuneCountInString(category) > 64 {
		return EcosystemSubmissionView{}, hubError(400, "invalid_category", "category 不得超过 64 字")
	}
	metaJSON := ""
	if len(input.Metadata) > 0 {
		metaJSON = hubJSON(input.Metadata)
		if len(metaJSON) > 16<<10 {
			return EcosystemSubmissionView{}, hubError(400, "invalid_metadata", "metadata 过大")
		}
	}
	if skillHubCredentialLiteral(title) || skillHubCredentialLiteral(summary) || skillHubCredentialLiteral(category) || skillHubCredentialLiteral(metaJSON) {
		return EcosystemSubmissionView{}, hubError(422, "credential_detected", "元数据疑似包含私钥或敏感凭据，请先移除")
	}
	var author string
	var u model.User
	if err := h.DB.Select("id, display_name, username").First(&u, ownerID).Error; err == nil {
		author = strings.TrimSpace(u.DisplayName)
		if author == "" {
			author = u.Username
		}
	}
	now := h.Now().Unix()
	row := model.BeefTVEcosystemSubmission{
		ID:           hubID("eco_"),
		OwnerID:      ownerID,
		Author:       author,
		Kind:         kind,
		Slug:         slug,
		Title:        title,
		Summary:      summary,
		Category:     category,
		MetadataJSON: metaJSON,
		Status:       "draft",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := h.DB.Create(&row).Error; err != nil {
		if isUniqueConstraintErr(err) {
			return EcosystemSubmissionView{}, hubError(409, "slug_taken", "同类型下已存在相同 slug，请更换 slug 或更新已有稿件")
		}
		return EcosystemSubmissionView{}, err
	}
	return ecosystemView(row, true, false), nil
}

func (h *SkillHub) EcosystemUploadPreflight(id string, ownerID int) (string, error) {
	var row model.BeefTVEcosystemSubmission
	if err := h.DB.Select("id, kind, status").Where("id = ? AND owner_id = ?", id, ownerID).First(&row).Error; err != nil {
		return "", hubDBError(err)
	}
	if row.Status != "draft" && row.Status != "rejected" && row.Status != "withdrawn" {
		return "", hubError(409, "draft_locked", "仅草稿、已退回或已撤回稿件可重新上传压缩包")
	}
	return row.Kind, nil
}

func (h *SkillHub) UploadEcosystemArchive(ctx context.Context, id string, ownerID int, raw []byte) (EcosystemSubmissionView, error) {
	if h.Store == nil {
		return EcosystemSubmissionView{}, hubError(503, "storage_unavailable", "投稿存储尚未配置")
	}
	var row model.BeefTVEcosystemSubmission
	if err := h.DB.Where("id = ? AND owner_id = ?", id, ownerID).First(&row).Error; err != nil {
		return EcosystemSubmissionView{}, hubDBError(err)
	}
	if row.Status != "draft" && row.Status != "rejected" && row.Status != "withdrawn" {
		return EcosystemSubmissionView{}, hubError(409, "draft_locked", "仅草稿、已退回或已撤回稿件可重新上传压缩包")
	}
	val, err := validateEcosystemArchive(row.Kind, raw)
	if err != nil {
		return EcosystemSubmissionView{}, err
	}
	objKey, err := h.newEcosystemObjectKey()
	if err != nil {
		return EcosystemSubmissionView{}, err
	}
	if _, err := h.Store.Put(ctx, objKey, bytes.NewReader(raw), "application/zip"); err != nil {
		return EcosystemSubmissionView{}, err
	}
	oldKey := row.ObjectKey
	sha := hubHash(raw)
	now := h.Now().Unix()
	updates := map[string]any{
		"object_key":      objKey,
		"archive_sha256":  sha,
		"archive_bytes":   int64(len(raw)),
		"validation_json": hubJSON(val),
		"status":          "draft",
		"review_reason":   "",
		"updated_at":      now,
	}
	res := h.DB.Model(&model.BeefTVEcosystemSubmission{}).
		Where("id = ? AND owner_id = ? AND status IN ? AND object_key = ?", row.ID, ownerID, []string{"draft", "rejected", "withdrawn"}, oldKey).
		Updates(updates)
	if res.Error != nil {
		_ = h.Store.Delete(ctx, objKey)
		return EcosystemSubmissionView{}, res.Error
	}
	if res.RowsAffected != 1 {
		_ = h.Store.Delete(ctx, objKey)
		return EcosystemSubmissionView{}, hubError(409, "draft_locked", "稿件状态已变化，请刷新后重试")
	}
	if oldKey != "" && oldKey != objKey {
		_ = h.Store.Delete(ctx, oldKey)
	}
	row.ObjectKey = objKey
	row.ArchiveSHA256 = sha
	row.ArchiveBytes = int64(len(raw))
	row.ValidationJSON = updates["validation_json"].(string)
	row.Status = "draft"
	row.ReviewReason = ""
	row.UpdatedAt = now
	return ecosystemView(row, true, false), nil
}

func (h *SkillHub) SubmitEcosystemSubmission(id string, ownerID int) (EcosystemSubmissionView, error) {
	var row model.BeefTVEcosystemSubmission
	if err := h.DB.Where("id = ? AND owner_id = ?", id, ownerID).First(&row).Error; err != nil {
		return EcosystemSubmissionView{}, hubDBError(err)
	}
	if row.Status != "draft" {
		return EcosystemSubmissionView{}, hubError(409, "invalid_status", "当前状态不可提交审核")
	}
	if row.ObjectKey == "" || strings.TrimSpace(row.ArchiveSHA256) == "" {
		return EcosystemSubmissionView{}, hubError(422, "archive_required", "请先上传并通过压缩包校验后再提交")
	}
	now := h.Now().Unix()
	res := h.DB.Model(&model.BeefTVEcosystemSubmission{}).
		Where("id = ? AND owner_id = ? AND status = ? AND object_key <> ?", row.ID, ownerID, "draft", "").
		Updates(map[string]any{"status": "submitted", "updated_at": now})
	if res.Error != nil {
		return EcosystemSubmissionView{}, res.Error
	}
	if res.RowsAffected != 1 {
		return EcosystemSubmissionView{}, hubError(409, "invalid_status", "稿件状态已变化，请刷新后重试")
	}
	row.Status = "submitted"
	row.UpdatedAt = now
	return ecosystemView(row, true, false), nil
}

func (h *SkillHub) WithdrawEcosystemSubmission(id string, ownerID int) (EcosystemSubmissionView, error) {
	var row model.BeefTVEcosystemSubmission
	if err := h.DB.Where("id = ? AND owner_id = ?", id, ownerID).First(&row).Error; err != nil {
		return EcosystemSubmissionView{}, hubDBError(err)
	}
	if row.Status != "submitted" && row.Status != "draft" {
		return EcosystemSubmissionView{}, hubError(409, "invalid_status", "仅草稿或待审稿件可撤回")
	}
	now := h.Now().Unix()
	res := h.DB.Model(&model.BeefTVEcosystemSubmission{}).
		Where("id = ? AND owner_id = ? AND status IN ?", row.ID, ownerID, []string{"draft", "submitted"}).
		Updates(map[string]any{"status": "withdrawn", "updated_at": now})
	if res.Error != nil {
		return EcosystemSubmissionView{}, res.Error
	}
	if res.RowsAffected != 1 {
		return EcosystemSubmissionView{}, hubError(409, "invalid_status", "稿件状态已变化，请刷新后重试")
	}
	row.Status = "withdrawn"
	row.UpdatedAt = now
	return ecosystemView(row, true, false), nil
}

func (h *SkillHub) GetUserEcosystemSubmission(id string, ownerID int) (EcosystemSubmissionView, error) {
	var row model.BeefTVEcosystemSubmission
	if err := h.DB.Where("id = ? AND owner_id = ?", id, ownerID).First(&row).Error; err != nil {
		return EcosystemSubmissionView{}, hubDBError(err)
	}
	return ecosystemView(row, true, row.Status == "approved"), nil
}

func (h *SkillHub) ListUserEcosystemSubmissions(ownerID int, kind string) ([]EcosystemSubmissionView, error) {
	q := h.DB.Where("owner_id = ?", ownerID)
	if k := strings.ToLower(strings.TrimSpace(kind)); k != "" {
		q = q.Where("kind = ?", k)
	}
	var rows []model.BeefTVEcosystemSubmission
	if err := q.Order("updated_at DESC").Limit(100).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]EcosystemSubmissionView, 0, len(rows))
	for _, r := range rows {
		out = append(out, ecosystemView(r, true, r.Status == "approved"))
	}
	return out, nil
}

func (h *SkillHub) AdminListEcosystemSubmissions(status, kind string) ([]EcosystemSubmissionView, error) {
	q := h.DB.Model(&model.BeefTVEcosystemSubmission{})
	if s := strings.ToLower(strings.TrimSpace(status)); s != "" {
		q = q.Where("status = ?", s)
	}
	if k := strings.ToLower(strings.TrimSpace(kind)); k != "" {
		q = q.Where("kind = ?", k)
	}
	var rows []model.BeefTVEcosystemSubmission
	if err := q.Order("updated_at DESC").Limit(100).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]EcosystemSubmissionView, 0, len(rows))
	for _, r := range rows {
		out = append(out, ecosystemView(r, true, r.Status == "approved"))
	}
	return out, nil
}

func (h *SkillHub) AdminOpenEcosystemArchive(ctx context.Context, id string) (io.ReadCloser, EcosystemSubmissionView, error) {
	if h.Store == nil {
		return nil, EcosystemSubmissionView{}, hubError(503, "storage_unavailable", "投稿存储尚未配置")
	}
	var row model.BeefTVEcosystemSubmission
	if err := h.DB.First(&row, "id = ?", id).Error; err != nil {
		return nil, EcosystemSubmissionView{}, hubDBError(err)
	}
	if row.ObjectKey == "" {
		return nil, EcosystemSubmissionView{}, hubError(404, "archive_missing", "稿件尚未上传压缩包")
	}
	rc, _, err := h.Store.Get(ctx, row.ObjectKey)
	if err != nil {
		return nil, EcosystemSubmissionView{}, err
	}
	return rc, ecosystemView(row, true, row.Status == "approved"), nil
}

func (h *SkillHub) AdminReviewEcosystemSubmission(id string, reviewerID int, input EcosystemReviewInput) (EcosystemSubmissionView, error) {
	decision := strings.ToLower(strings.TrimSpace(input.Decision))
	if decision != "approve" && decision != "reject" {
		return EcosystemSubmissionView{}, hubError(400, "invalid_decision", "decision 必须为 approve 或 reject")
	}
	var row model.BeefTVEcosystemSubmission
	if err := h.DB.First(&row, "id = ?", id).Error; err != nil {
		return EcosystemSubmissionView{}, hubDBError(err)
	}
	if row.Status != "submitted" {
		return EcosystemSubmissionView{}, hubError(409, "invalid_status", "仅待审核稿件可执行审核")
	}
	now := h.Now().Unix()
	status := "rejected"
	publishedAt := row.PublishedAt
	if decision == "approve" {
		status = "approved"
		publishedAt = now
	}
	reason := strings.TrimSpace(input.Reason)
	res := h.DB.Model(&model.BeefTVEcosystemSubmission{}).
		Where("id = ? AND status = ? AND archive_sha256 = ?", row.ID, "submitted", row.ArchiveSHA256).
		Updates(map[string]any{
			"status":        status,
			"review_reason": reason,
			"reviewer_id":   reviewerID,
			"published_at":  publishedAt,
			"updated_at":    now,
		})
	if res.Error != nil {
		return EcosystemSubmissionView{}, res.Error
	}
	if res.RowsAffected != 1 {
		return EcosystemSubmissionView{}, hubError(409, "invalid_status", "稿件状态或内容已变化，请刷新后重新审核")
	}
	row.Status = status
	row.ReviewReason = reason
	row.ReviewerID = reviewerID
	row.PublishedAt = publishedAt
	row.UpdatedAt = now
	return ecosystemView(row, true, status == "approved"), nil
}

func (h *SkillHub) AdminUnlistEcosystemSubmission(id string, reviewerID int, input EcosystemUnlistInput) (EcosystemSubmissionView, error) {
	var row model.BeefTVEcosystemSubmission
	if err := h.DB.First(&row, "id = ?", id).Error; err != nil {
		return EcosystemSubmissionView{}, hubDBError(err)
	}
	if row.Status != "approved" {
		return EcosystemSubmissionView{}, hubError(409, "invalid_status", "仅已上架稿件可执行下架")
	}
	now := h.Now().Unix()
	reason := strings.TrimSpace(input.Reason)
	res := h.DB.Model(&model.BeefTVEcosystemSubmission{}).
		Where("id = ? AND status = ?", row.ID, "approved").
		Updates(map[string]any{
			"status":        "withdrawn",
			"review_reason": reason,
			"reviewer_id":   reviewerID,
			"updated_at":    now,
		})
	if res.Error != nil {
		return EcosystemSubmissionView{}, res.Error
	}
	if res.RowsAffected != 1 {
		return EcosystemSubmissionView{}, hubError(409, "invalid_status", "稿件状态已变化，请刷新后重试")
	}
	row.Status = "withdrawn"
	row.ReviewReason = reason
	row.ReviewerID = reviewerID
	row.UpdatedAt = now
	return ecosystemView(row, true, false), nil
}

func escapeLikePattern(s string) string {
	s = strings.ReplaceAll(s, "!", "!!")
	s = strings.ReplaceAll(s, "%", "!%")
	s = strings.ReplaceAll(s, "_", "!_")
	return s
}

func (h *SkillHub) ListApprovedEcosystemItems(kind, query string, page, pageSize int) (EcosystemListResult, error) {
	if page < 1 {
		page = 1
	}
	if page > EcosystemMaxPage {
		page = EcosystemMaxPage
	}
	if pageSize < 1 || pageSize > 50 {
		pageSize = 20
	}
	q := h.DB.Model(&model.BeefTVEcosystemSubmission{}).Where("kind = ? AND status = ?", kind, "approved")
	if kw := strings.TrimSpace(query); kw != "" {
		if utf8.RuneCountInString(kw) > EcosystemMaxSearchLen {
			kw = string([]rune(kw)[:EcosystemMaxSearchLen])
		}
		like := "%" + escapeLikePattern(strings.ToLower(kw)) + "%"
		q = q.Where("LOWER(title) LIKE ? ESCAPE '!' OR LOWER(summary) LIKE ? ESCAPE '!' OR LOWER(slug) LIKE ? ESCAPE '!' OR LOWER(category) LIKE ? ESCAPE '!'", like, like, like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return EcosystemListResult{}, err
	}
	var rows []model.BeefTVEcosystemSubmission
	if err := q.Order("published_at DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return EcosystemListResult{}, err
	}
	items := make([]EcosystemSubmissionView, 0, len(rows))
	for _, r := range rows {
		items = append(items, ecosystemView(r, false, true))
	}
	return EcosystemListResult{Items: items, Total: total, Page: page, PageSize: pageSize}, nil
}

func (h *SkillHub) OpenApprovedEcosystemArchive(ctx context.Context, kind, id string) (io.ReadCloser, EcosystemSubmissionView, error) {
	if h.Store == nil {
		return nil, EcosystemSubmissionView{}, hubError(503, "storage_unavailable", "投稿存储尚未配置")
	}
	var row model.BeefTVEcosystemSubmission
	if err := h.DB.Where("id = ? AND kind = ? AND status = ?", id, kind, "approved").First(&row).Error; err != nil {
		return nil, EcosystemSubmissionView{}, hubDBError(err)
	}
	rc, _, err := h.Store.Get(ctx, row.ObjectKey)
	if err != nil {
		return nil, EcosystemSubmissionView{}, err
	}
	return rc, ecosystemView(row, false, true), nil
}

func safeArchiveDownloadName(slug, kind string) string {
	cleaned := strings.TrimSpace(slug)
	if !ecosystemSlugPattern.MatchString(cleaned) {
		cleaned = kind
	}
	if kind == EcosystemKindPlugin {
		return cleaned + ".beeftv-plugin.zip"
	}
	return cleaned + ".zip"
}

func EcosystemDownloadFilename(view EcosystemSubmissionView) string {
	return safeArchiveDownloadName(view.Slug, view.Kind)
}

func EcosystemUploadLimit(kind string) int64 {
	if max, _, ok := ecosystemMaxBytes(kind); ok {
		return max
	}
	return 0
}
