package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var hubVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

func validateHubMetadata(m *SkillHubMetadata) error {
	m.Name = strings.TrimSpace(m.Name)
	m.Description = strings.TrimSpace(m.Description)
	m.License = strings.TrimSpace(m.License)
	m.RequirementNotes = strings.TrimSpace(m.RequirementNotes)
	if skillHubCredentialLiteral(hubJSON(m)) {
		return hubError(400, "credential_literal", "公开资料疑似含凭据，请先移除")
	}
	if m.Name == "" || utf8.RuneCountInString(m.Name) > 80 || m.Description == "" || utf8.RuneCountInString(m.Description) > SkillHubMaxDescriptionRunes || m.License == "" || len(m.License) > 80 || !hubVersion.MatchString(m.VersionLabel) {
		return hubError(400, "invalid_metadata", "请填写名称、简介、许可证和有效版本号")
	}
	validURL := func(s string) bool {
		u, e := url.Parse(s)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(s) > 2048 {
			return false
		}
		host := strings.ToLower(u.Hostname())
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return false
		}
		if ip := net.ParseIP(host); ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast()) {
			return false
		}
		for key := range u.Query() {
			switch strings.ToLower(key) {
			case "token", "secret", "api_key", "apikey", "access_token", "x-amz-signature", "x-amz-credential", "signature":
				return false
			}
		}
		return true
	}
	if m.SourceURL != "" && !validURL(m.SourceURL) {
		return hubError(400, "invalid_source", "来源地址必须为HTTPS")
	}
	if len(m.Requirements) > 16 || len(m.Showcase) > 8 || len(m.MinClientVersion) > 32 || utf8.RuneCountInString(m.RequirementNotes) > 1000 {
		return hubError(400, "invalid_metadata", "元信息超出限制")
	}
	for _, values := range []*[]string{&m.Tags, &m.Aliases} {
		if len(*values) > 16 {
			return hubError(400, "invalid_search_metadata", "标签或搜索别名超过16项")
		}
		seen := map[string]bool{}
		normalized := []string{}
		for _, value := range *values {
			value = strings.TrimSpace(value)
			if value == "" || utf8.RuneCountInString(value) > 80 {
				return hubError(400, "invalid_search_metadata", "标签或搜索别名无效")
			}
			key := strings.ToLower(value)
			if !seen[key] {
				normalized = append(normalized, value)
				seen[key] = true
			}
		}
		*values = normalized
	}
	for _, r := range m.Requirements {
		if !validHubCapability(r) {
			return hubError(400, "invalid_requirement", "请选择已支持的能力，将其他使用说明填入使用条件说明")
		}
	}
	for _, s := range m.Showcase {
		if !validURL(s.URL) || (s.Type != "image" && s.Type != "video") || len(s.Caption) > 300 {
			return hubError(400, "invalid_showcase", "展示素材格式无效")
		}
	}
	if m.Requirements == nil {
		m.Requirements = []string{}
	}
	if m.Showcase == nil {
		m.Showcase = []SkillHubShowcase{}
	}
	return nil
}
func draftView(r model.SkillHubSubmission) SkillHubDraft {
	d := SkillHubDraft{Author: r.Author, SubmissionID: r.ID, SkillID: r.SkillID, Revision: r.Revision, Status: r.Status, Files: []SkillHubFile{}, Warnings: []string{}, ContentHash: r.ContentHash, ArchiveSHA256: r.ArchiveSHA256, ArchiveBytes: r.ArchiveBytes, PreviewDigest: r.PreviewDigest, ReleaseID: r.ReleaseID, ReviewReason: r.ReviewReason, CreatedAt: hubTime(r.CreatedAt), UpdatedAt: hubTime(r.UpdatedAt)}
	// PostgreSQL pads empty CHAR(64) values with spaces. Normalize absence
	// only in the response; nonempty digest bytes must keep their exact identity.
	for _, digest := range []*string{&d.ContentHash, &d.ArchiveSHA256, &d.PreviewDigest} {
		if strings.Trim(*digest, " ") == "" {
			*digest = ""
		}
	}
	_ = common.UnmarshalJsonStr(r.MetadataJSON, &d.Metadata)
	_ = common.UnmarshalJsonStr(r.ManifestJSON, &d.Files)
	_ = common.UnmarshalJsonStr(r.WarningsJSON, &d.Warnings)
	return d
}
func (h *SkillHub) submission(id string, owner int) (model.SkillHubSubmission, error) {
	var r model.SkillHubSubmission
	err := h.DB.Where("id = ? AND owner_id = ?", id, owner).First(&r).Error
	return r, hubDBError(err)
}
func (h *SkillHub) Draft(id string, owner int) (SkillHubDraft, error) {
	r, e := h.submission(id, owner)
	return draftView(r), e
}
func (h *SkillHub) Drafts(owner int, status string, admin bool) ([]SkillHubDraft, error) {
	q := h.DB.Model(&model.SkillHubSubmission{})
	if !admin {
		q = q.Where("owner_id = ?", owner)
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var rows []model.SkillHubSubmission
	if e := q.Order("updated_at DESC").Limit(200).Find(&rows).Error; e != nil {
		return nil, e
	}
	out := []SkillHubDraft{}
	for _, r := range rows {
		out = append(out, draftView(r))
	}
	return out, nil
}
func idempotencyID(owner int, scope, key string) string {
	return hubHash([]byte(fmt.Sprintf("%d:%s:%s", owner, scope, key)))
}
func validHubKey(key string) bool { return len(key) >= 8 && len(key) <= 128 }
func hubReceipt(tx *gorm.DB, id, requestHash string) (SkillHubDraft, bool, error) {
	var r model.SkillHubIdempotency
	e := tx.First(&r, "id = ?", id).Error
	if e == gorm.ErrRecordNotFound {
		return SkillHubDraft{}, false, nil
	}
	if e != nil {
		return SkillHubDraft{}, false, e
	}
	if r.RequestHash != requestHash {
		return SkillHubDraft{}, false, hubError(409, "idempotency_conflict", "相同幂等键已用于其他内容")
	}
	var d SkillHubDraft
	e = common.UnmarshalJsonStr(r.ResponseJSON, &d)
	return d, true, e
}
func (h *SkillHub) CreateDraft(owner int, m SkillHubMetadata, key string) (SkillHubDraft, bool, error) {
	if !validHubKey(key) {
		return SkillHubDraft{}, false, hubError(400, "idempotency_required", "请提供8至128字符的Idempotency-Key")
	}
	if e := validateHubMetadata(&m); e != nil {
		return SkillHubDraft{}, false, e
	}
	requestHash := hubHash([]byte(hubJSON(m)))
	id := idempotencyID(owner, "create", key)
	var out SkillHubDraft
	replayed := false
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		var e error
		out, replayed, e = hubReceipt(tx, id, requestHash)
		if e != nil || replayed {
			return e
		}
		if m.SkillID != "" {
			var r model.SkillHubRelease
			if e = tx.Where("skill_id = ? AND owner_id = ?", m.SkillID, owner).First(&r).Error; e != nil {
				return hubNotFound()
			}
		} else {
			m.SkillID = hubID("s_")
		}
		var user model.User
		if e := tx.First(&user, owner).Error; e != nil {
			return e
		}
		author := strings.TrimSpace(user.DisplayName)
		if author == "" {
			author = user.Username
		}
		now := h.now()
		r := model.SkillHubSubmission{Author: author, ID: hubID("d_"), OwnerID: owner, SkillID: m.SkillID, Revision: 1, Status: "draft", MetadataJSON: hubJSON(m), ManifestJSON: "[]", WarningsJSON: "[]", CreatedAt: now, UpdatedAt: now}
		if e = tx.Create(&r).Error; e != nil {
			return e
		}
		out = draftView(r)
		return tx.Create(&model.SkillHubIdempotency{ID: id, OwnerID: owner, RequestHash: requestHash, ResponseJSON: hubJSON(out), CreatedAt: now}).Error
	})
	if err != nil {
		d, replay, recovery := hubReceipt(h.DB, id, requestHash)
		if recovery == nil && replay {
			return d, true, nil
		}
	}
	return out, replayed, err
}
func editable(r model.SkillHubSubmission, revision int) error {
	if r.Revision != revision {
		return hubConflict()
	}
	switch r.Status {
	case "draft", "needs_changes", "ready_to_submit", "rejected", "withdrawn":
		return nil
	}
	return hubError(409, "draft_locked", "送审中的稿件请先撤回再编辑")
}
func (h *SkillHub) update(r model.SkillHubSubmission, updates map[string]any) (SkillHubDraft, error) {
	updates["revision"] = r.Revision + 1
	updates["updated_at"] = h.now()
	updates["preview_digest"] = ""
	if _, ok := updates["status"]; !ok {
		updates["status"] = "draft"
	}
	q := h.DB.Model(&model.SkillHubSubmission{}).Where("id = ? AND revision = ? AND status = ?", r.ID, r.Revision, r.Status).Updates(updates)
	if q.Error != nil {
		return SkillHubDraft{}, q.Error
	}
	if q.RowsAffected != 1 {
		return SkillHubDraft{}, hubConflict()
	}
	return h.Draft(r.ID, r.OwnerID)
}
func (h *SkillHub) EditDraft(id string, owner, revision int, m SkillHubMetadata) (SkillHubDraft, error) {
	r, e := h.submission(id, owner)
	if e != nil {
		return SkillHubDraft{}, e
	}
	if e = editable(r, revision); e != nil {
		return SkillHubDraft{}, e
	}
	if m.SkillID != "" && m.SkillID != r.SkillID {
		return SkillHubDraft{}, hubError(400, "immutable_skill_id", "不能更改稿件所属技能")
	}
	m.SkillID = r.SkillID
	if e = validateHubMetadata(&m); e != nil {
		return SkillHubDraft{}, e
	}
	return h.update(r, map[string]any{"metadata_json": hubJSON(m)})
}
func (h *SkillHub) Upload(ctx context.Context, id string, owner, revision int, raw []byte) (SkillHubDraft, error) {
	r, e := h.submission(id, owner)
	if e != nil {
		return SkillHubDraft{}, e
	}
	if e = editable(r, revision); e != nil {
		return SkillHubDraft{}, e
	}
	p, e := parseSkillHubPackage(raw)
	if e != nil {
		return SkillHubDraft{}, e
	}
	key := "skillhub/package/v1/" + hubID("")
	if hybrid, ok := h.Store.(*HybridObjectStore); ok && hybrid.cos != nil {
		_, id, keyErr := ParseObjectKey(key)
		if keyErr != nil {
			return SkillHubDraft{}, keyErr
		}
		key, e = BuildCOSObjectKey(ObjectKindSkillPackage, id)
		if e != nil {
			return SkillHubDraft{}, e
		}
	}
	if _, e = h.Store.Put(ctx, key, bytes.NewReader(p.Archive), "application/zip"); e != nil {
		return SkillHubDraft{}, e
	}
	out, e := h.update(r, map[string]any{"object_key": key, "manifest_json": hubJSON(p.Files), "content_hash": p.ContentHash, "archive_sha256": p.ArchiveSHA256, "archive_bytes": len(p.Archive), "warnings_json": "[]"})
	if e != nil {
		_ = h.Store.Delete(ctx, key)
		return out, e
	}
	if r.ObjectKey != "" {
		_ = h.Store.Delete(ctx, r.ObjectKey)
	}
	return out, nil
}
func (h *SkillHub) readPackage(ctx context.Context, r model.SkillHubSubmission) ([]byte, error) {
	if h.Store == nil {
		return nil, hubError(503, "storage_unavailable", "投稿存储尚未配置")
	}
	if r.ObjectKey == "" {
		return nil, hubError(422, "package_required", "请先上传Skill ZIP")
	}
	reader, _, e := h.Store.Get(ctx, r.ObjectKey)
	if e != nil {
		return nil, e
	}
	defer reader.Close()
	raw, e := io.ReadAll(io.LimitReader(reader, SkillHubMaxArchiveBytes+1))
	if e != nil {
		return nil, e
	}
	if int64(len(raw)) != r.ArchiveBytes || hubHash(raw) != r.ArchiveSHA256 {
		return nil, hubError(422, "archive_integrity", "稿件文件校验失败，请重新上传")
	}
	return raw, nil
}
func (h *SkillHub) Validate(ctx context.Context, id string, owner, revision int) (SkillHubDraft, error) {
	r, e := h.submission(id, owner)
	if e != nil {
		return SkillHubDraft{}, e
	}
	if e = editable(r, revision); e != nil {
		return SkillHubDraft{}, e
	}
	raw, e := h.readPackage(ctx, r)
	if e != nil {
		return SkillHubDraft{}, e
	}
	p, e := parseSkillHubPackage(raw)
	if e != nil {
		return SkillHubDraft{}, e
	}
	if p.ContentHash != r.ContentHash || hubJSON(p.Files) != r.ManifestJSON {
		return SkillHubDraft{}, hubError(422, "content_integrity", "文件清单校验失败")
	}
	d := draftView(r)
	if e = validateHubMetadata(&d.Metadata); e != nil {
		return SkillHubDraft{}, e
	}
	digest := hubHash([]byte(hubJSON(struct {
		Revision                   int
		Author                     string
		Metadata                   SkillHubMetadata
		Files                      []SkillHubFile
		ContentHash, ArchiveSHA256 string
	}{r.Revision, r.Author, d.Metadata, d.Files, r.ContentHash, r.ArchiveSHA256})))
	q := h.DB.Model(&model.SkillHubSubmission{}).Where("id = ? AND revision = ? AND status = ?", r.ID, r.Revision, r.Status).Updates(map[string]any{"status": "ready_to_submit", "preview_digest": digest, "updated_at": h.now()})
	if q.Error != nil {
		return SkillHubDraft{}, q.Error
	}
	if q.RowsAffected != 1 {
		return SkillHubDraft{}, hubConflict()
	}
	return h.Draft(id, owner)
}
func (h *SkillHub) publishSubmissionTx(tx *gorm.DB, r *model.SkillHubSubmission, d SkillHubDraft) error {
	var user model.User
	if e := tx.First(&user, r.OwnerID).Error; e != nil {
		return hubDBError(e)
	}
	if user.Status != common.UserStatusEnabled {
		return hubError(403, "author_disabled", "作者账号已停用，不能发布")
	}
	author := strings.TrimSpace(r.Author)
	if author == "" {
		author = strings.TrimSpace(user.DisplayName)
		if author == "" {
			author = user.Username
		}
	}
	var existing int64
	if e := tx.Model(&model.SkillHubRelease{}).Where("skill_id = ? AND version_label = ?", r.SkillID, d.Metadata.VersionLabel).Count(&existing).Error; e != nil {
		return e
	}
	if existing > 0 {
		return hubError(409, "version_exists", "该版本已发布，请更改版本号")
	}
	now := h.now()
	releaseID := hubID("r_")
	view := makeRelease(*r, author, releaseID, now)
	row := model.SkillHubRelease{ID: releaseID, SkillID: r.SkillID, VersionLabel: view.VersionLabel, Name: view.Name, Description: view.Description, Author: view.Author, OwnerID: r.OwnerID, SubmissionID: r.ID, PayloadJSON: hubJSON(view), ObjectKey: r.ObjectKey, PublishedAt: now}
	row.SearchText = strings.ToLower(strings.Join(append(append([]string{view.Name, view.Description, view.Author}, view.Tags...), view.Aliases...), " "))
	if e := tx.Create(&row).Error; e != nil {
		return e
	}
	q := tx.Model(r).Where("revision = ? AND status = ?", r.Revision, r.Status).Updates(map[string]any{"status": "published", "release_id": releaseID, "review_reason": "", "updated_at": now})
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 1 {
		return hubConflict()
	}
	r.Status = "published"
	r.ReleaseID = releaseID
	r.ReviewReason = ""
	r.UpdatedAt = now
	return nil
}
func (h *SkillHub) Submit(ctx context.Context, id string, owner, revision int, digest, key string) (SkillHubDraft, error) {
	if !validHubKey(key) {
		return SkillHubDraft{}, hubError(400, "idempotency_required", "发布需要Idempotency-Key")
	}
	requestHash := hubHash([]byte(fmt.Sprintf("%s:%d:%s", id, revision, digest)))
	idem := idempotencyID(owner, "submit:"+id, key)
	if d, replay, e := hubReceipt(h.DB, idem, requestHash); e != nil || replay {
		return d, e
	}
	initial, e := h.submission(id, owner)
	if e != nil {
		return SkillHubDraft{}, e
	}
	if initial.Revision != revision {
		return SkillHubDraft{}, hubConflict()
	}
	if initial.Status != "ready_to_submit" || initial.PreviewDigest == "" || initial.PreviewDigest != digest {
		return SkillHubDraft{}, hubError(409, "preview_changed", "请先验证并确认当前公开预览")
	}
	raw, e := h.readPackage(ctx, initial)
	if e != nil {
		return SkillHubDraft{}, e
	}
	p, e := parseSkillHubPackage(raw)
	if e != nil {
		return SkillHubDraft{}, e
	}
	if p.ContentHash != initial.ContentHash || hubJSON(p.Files) != initial.ManifestJSON {
		return SkillHubDraft{}, hubError(422, "content_integrity", "文件清单校验失败")
	}
	initialDraft := draftView(initial)
	if e = validateHubMetadata(&initialDraft.Metadata); e != nil {
		return SkillHubDraft{}, e
	}
	var out SkillHubDraft
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		d, replay, e := hubReceipt(tx, idem, requestHash)
		if e != nil {
			return e
		}
		if replay {
			out = d
			return nil
		}
		var r model.SkillHubSubmission
		if e = tx.Where("id = ? AND owner_id = ?", id, owner).First(&r).Error; e != nil {
			return hubDBError(e)
		}
		if r.Revision != revision {
			return hubConflict()
		}
		if r.Status != "ready_to_submit" || r.PreviewDigest == "" || r.PreviewDigest != digest || r.ContentHash != initial.ContentHash || r.ArchiveSHA256 != initial.ArchiveSHA256 {
			return hubError(409, "preview_changed", "请先验证并确认当前公开预览")
		}
		if e = h.publishSubmissionTx(tx, &r, initialDraft); e != nil {
			return e
		}
		out = draftView(r)
		return tx.Create(&model.SkillHubIdempotency{ID: idem, OwnerID: owner, RequestHash: requestHash, ResponseJSON: hubJSON(out), CreatedAt: r.UpdatedAt}).Error
	})
	if err != nil {
		d, replay, recovery := hubReceipt(h.DB, idem, requestHash)
		if recovery == nil && replay {
			return d, nil
		}
	}
	return out, err
}
func (h *SkillHub) MigratePendingSubmissions(ctx context.Context) error {
	if h == nil || h.DB == nil || !h.DB.Migrator().HasTable(&model.SkillHubSubmission{}) {
		return nil
	}
	var rows []model.SkillHubSubmission
	if err := h.DB.Where("status = ?", "submitted").Order("created_at ASC, id ASC").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		fallbackToDraft := func(tx *gorm.DB) error {
			return tx.Model(&model.SkillHubSubmission{}).
				Where("id = ? AND revision = ? AND status = ?", row.ID, row.Revision, "submitted").
				Updates(map[string]any{"status": "draft", "preview_digest": "", "updated_at": h.now()}).Error
		}
		raw, err := h.readPackage(ctx, row)
		var p skillHubPackage
		if err == nil {
			p, err = parseSkillHubPackage(raw)
		}
		if err == nil && (p.ContentHash != row.ContentHash || hubJSON(p.Files) != row.ManifestJSON) {
			err = hubError(422, "content_integrity", "文件清单校验失败")
		}
		d := draftView(row)
		if err == nil {
			err = validateHubMetadata(&d.Metadata)
		}
		if err != nil {
			if dbErr := fallbackToDraft(h.DB); dbErr != nil {
				return dbErr
			}
			continue
		}
		if err := h.DB.Transaction(func(tx *gorm.DB) error {
			var current model.SkillHubSubmission
			if e := tx.Where("id = ?", row.ID).First(&current).Error; e != nil {
				if e == gorm.ErrRecordNotFound {
					return nil
				}
				return e
			}
			if current.Status != "submitted" || current.Revision != row.Revision {
				return nil
			}
			if e := h.publishSubmissionTx(tx, &current, d); e != nil {
				if _, ok := e.(*SkillHubError); ok {
					return fallbackToDraft(tx)
				}
				return e
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
func MigratePendingSkillHubSubmissions(ctx context.Context, db *gorm.DB, store ObjectStore) error {
	return NewSkillHub(db, store, "").MigratePendingSubmissions(ctx)
}
func (h *SkillHub) Withdraw(id string, owner, revision int) (SkillHubDraft, error) {
	r, e := h.submission(id, owner)
	if e != nil {
		return SkillHubDraft{}, e
	}
	if r.Revision != revision {
		return SkillHubDraft{}, hubConflict()
	}
	if r.Status == "published" {
		return SkillHubDraft{}, hubError(409, "already_published", "已发布版本不能撤回，如需停用请联系管理员停止分发")
	}
	return h.update(r, map[string]any{"status": "withdrawn"})
}
