package service

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func makeRelease(r model.SkillHubSubmission, author, releaseID string, now int64) SkillHubReleaseView {
	d := draftView(r)
	return SkillHubReleaseView{SkillID: r.SkillID, ReleaseID: releaseID, VersionLabel: d.Metadata.VersionLabel, Name: d.Metadata.Name, Description: d.Metadata.Description, Author: author, License: d.Metadata.License, SourceURL: d.Metadata.SourceURL, ContentHash: r.ContentHash, ArchiveSHA256: r.ArchiveSHA256, ArchiveBytes: r.ArchiveBytes, Files: d.Files, Requirements: d.Metadata.Requirements, RequirementNotes: d.Metadata.RequirementNotes, Showcase: d.Metadata.Showcase, MinClientVersion: d.Metadata.MinClientVersion, DownloadURL: fmt.Sprintf("%s/skills/%s/releases/%s/archive", SkillHubPrefix, r.SkillID, releaseID), PublishedAt: hubTime(now), Tags: d.Metadata.Tags, Aliases: d.Metadata.Aliases}
}
func (h *SkillHub) Catalog(q string, page, pageSize int) (map[string]any, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	if page > 100000 {
		page = 100000
	}
	q = strings.ToLower(strings.TrimSpace(q))
	if len(q) > 200 {
		return nil, hubError(400, "query_too_long", "搜索词过长")
	}
	sub := h.DB.Model(&model.SkillHubRelease{}).Select("MAX(sequence)").Where("unlisted = ?", false).Group("skill_id")
	query := h.DB.Model(&model.SkillHubRelease{}).Where("sequence IN (?)", sub)
	if q != "" {
		like := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(q) + "%"
		query = query.Where("LOWER(name) LIKE ? ESCAPE '!' OR LOWER(description) LIKE ? ESCAPE '!' OR LOWER(author) LIKE ? ESCAPE '!' OR LOWER(search_text) LIKE ? ESCAPE '!'", like, like, like, like)
	}
	var databaseTotal int64
	if e := query.Count(&databaseTotal).Error; e != nil {
		return nil, e
	}
	official := []SkillHubReleaseView{}
	for _, v := range officialSkillHubReleases() {
		text := strings.Join(append(append([]string{v.Name, v.Description, v.Author}, v.Tags...), skillHubSearchAliases(v)...), " ")
		if q == "" || strings.Contains(strings.ToLower(text), q) {
			official = append(official, v)
		}
	}
	// Reviewed uploads precede starter packages. Pagination is bounded in SQL;
	// embedded starters do not require inserting privileged author rows.
	start := (page - 1) * pageSize
	items := []SkillHubReleaseView{}
	if int64(start) < databaseTotal {
		var rows []model.SkillHubRelease
		if e := query.Order("sequence DESC").Offset(start).Limit(pageSize).Find(&rows).Error; e != nil {
			return nil, e
		}
		for _, r := range rows {
			var v SkillHubReleaseView
			if e := common.UnmarshalJsonStr(r.PayloadJSON, &v); e != nil {
				return nil, e
			}
			items = append(items, v)
		}
	}
	officialStart := start - int(databaseTotal)
	if officialStart < 0 {
		officialStart = 0
	}
	for i := officialStart; i < len(official) && len(items) < pageSize; i++ {
		items = append(items, official[i])
	}
	for i := range items {
		signed, e := h.Attest(items[i])
		if e != nil {
			return nil, e
		}
		items[i] = signed
	}
	return map[string]any{"items": items, "total": int(databaseTotal) + len(official), "page": page, "pageSize": pageSize}, nil
}
func (h *SkillHub) Release(skillID, releaseID string) (SkillHubReleaseView, error) {
	for _, v := range officialSkillHubReleases() {
		if v.SkillID == skillID && v.ReleaseID == releaseID {
			return h.Attest(v)
		}
	}
	var r model.SkillHubRelease
	if e := h.DB.Where("skill_id = ? AND id = ? AND unlisted = ?", skillID, releaseID, false).First(&r).Error; e != nil {
		return SkillHubReleaseView{}, hubDBError(e)
	}
	var v SkillHubReleaseView
	e := common.UnmarshalJsonStr(r.PayloadJSON, &v)
	if e != nil {
		return v, e
	}
	return h.Attest(v)
}
func (h *SkillHub) Skill(skillID string) (map[string]any, error) {
	releases := []SkillHubReleaseView{}
	for _, v := range officialSkillHubReleases() {
		if v.SkillID == skillID {
			releases = append(releases, v)
		}
	}
	var rows []model.SkillHubRelease
	if e := h.DB.Where("skill_id = ? AND unlisted = ?", skillID, false).Order("sequence DESC").Find(&rows).Error; e != nil {
		return nil, e
	}
	for _, r := range rows {
		var v SkillHubReleaseView
		if e := common.UnmarshalJsonStr(r.PayloadJSON, &v); e != nil {
			return nil, e
		}
		releases = append(releases, v)
	}
	if len(releases) == 0 {
		return nil, hubNotFound()
	}
	for i := range releases {
		signed, e := h.Attest(releases[i])
		if e != nil {
			return nil, e
		}
		releases[i] = signed
	}
	v := releases[0]
	return map[string]any{"skill": map[string]any{"skillId": v.SkillID, "name": v.Name, "description": v.Description, "author": v.Author}, "releases": releases}, nil
}
func (h *SkillHub) Archive(ctx context.Context, skillID, releaseID string) ([]byte, SkillHubReleaseView, error) {
	v, e := h.Release(skillID, releaseID)
	if e != nil {
		return nil, v, e
	}
	if b, ok := officialSkillHubArchive(skillID, releaseID); ok {
		return b, v, nil
	}
	var r model.SkillHubRelease
	if e = h.DB.Where("skill_id = ? AND id = ? AND unlisted = ?", skillID, releaseID, false).First(&r).Error; e != nil {
		return nil, v, hubDBError(e)
	}
	if h.Store == nil {
		return nil, v, hubError(503, "storage_unavailable", "发布存储尚未配置")
	}
	reader, _, e := h.Store.Get(ctx, r.ObjectKey)
	if e != nil {
		return nil, v, e
	}
	defer reader.Close()
	b, e := io.ReadAll(io.LimitReader(reader, SkillHubMaxArchiveBytes+1))
	if e != nil {
		return nil, v, e
	}
	if int64(len(b)) != v.ArchiveBytes || hubHash(b) != v.ArchiveSHA256 {
		return nil, v, hubError(503, "archive_integrity", "发布包校验失败，已停止分发")
	}
	return b, v, nil
}
func (h *SkillHub) PrivateArchive(ctx context.Context, id string, owner int, admin bool) ([]byte, error) {
	var r model.SkillHubSubmission
	q := h.DB.Where("id = ?", id)
	if !admin {
		q = q.Where("owner_id = ?", owner)
	}
	if e := q.First(&r).Error; e != nil {
		return nil, hubDBError(e)
	}
	return h.readPackage(ctx, r)
}
func (h *SkillHub) Unlist(skillID, releaseID, reason string, admin int) error {
	if strings.TrimSpace(reason) == "" || len(reason) > 2000 {
		return hubError(400, "review_reason_required", "请填写下架原因")
	}
	for _, v := range officialSkillHubReleases() {
		if v.SkillID == skillID {
			return hubError(409, "embedded_release", "内置官方版本需通过应用版本更新撤下")
		}
	}
	return h.DB.Transaction(func(tx *gorm.DB) error {
		var release model.SkillHubRelease
		if e := tx.Where("skill_id = ? AND id = ?", skillID, releaseID).First(&release).Error; e != nil {
			return hubDBError(e)
		}
		if release.Unlisted {
			return nil
		}
		q := tx.Model(&model.SkillHubRelease{}).Where("skill_id = ? AND id = ? AND unlisted = ?", skillID, releaseID, false).Update("unlisted", true)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return hubNotFound()
		}
		return tx.Create(&model.SkillHubReview{ID: hubID("v_"), SubmissionID: release.SubmissionID, ReleaseID: releaseID, ReviewerID: admin, OwnerID: release.OwnerID, Decision: "unlist", Reason: reason, CreatedAt: h.now()}).Error
	})
}
