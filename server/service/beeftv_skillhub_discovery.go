package service

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"path"
	"strings"
	"unicode/utf8"
)

type SkillHubTarget struct {
	Target            string   `json:"target,omitempty"`
	Capabilities      []string `json:"capabilities,omitempty"`
	CapabilitiesKnown *bool    `json:"capabilitiesKnown,omitempty"`
}

type SkillHubCompatibility struct {
	Status  string   `json:"status"`
	Reasons []string `json:"reasons"`
}

type SkillHubSearchItem struct {
	Kind             string                `json:"kind"`
	SkillID          string                `json:"skillId"`
	ReleaseID        string                `json:"releaseId"`
	VersionLabel     string                `json:"versionLabel"`
	Name             string                `json:"name"`
	Description      string                `json:"description"`
	Author           string                `json:"author"`
	License          string                `json:"license"`
	SourceURL        string                `json:"sourceUrl"`
	Requirements     []string              `json:"requirements"`
	RequirementNotes string                `json:"requirementNotes,omitempty"`
	Compatibility    SkillHubCompatibility `json:"compatibility"`
	Verification     string                `json:"verification"`
	Review           *SkillHubPublicReview `json:"review,omitempty"`
}

type SkillHubSearchResult struct {
	Items    []SkillHubSearchItem `json:"items"`
	Total    int                  `json:"total"`
	Page     int                  `json:"page"`
	PageSize int                  `json:"pageSize"`
	Target   string               `json:"target"`
}

type SkillHubDiscoveryRelease struct {
	Release       SkillHubReleaseView   `json:"release"`
	Compatibility SkillHubCompatibility `json:"compatibility"`
	Verification  string                `json:"verification"`
}

// Search aliases are a mutable index, not part of an immutable release's bytes
// or attestation. Never rewrite an existing official release to add keywords.
func skillHubSearchAliases(v SkillHubReleaseView) []string {
	aliases := map[string][]string{
		"official-storyboard-text":    {"storyboard", "shot list", "分镜脚本", "镜头规划"},
		"official-interview-outline":  {"interview", "采访问题", "访谈", "补拍"},
		"official-material-inventory": {"material inventory", "asset inventory", "素材盘点", "素材授权"},
		"novel-to-manju-agent":        {"manju", "漫剧拆解", "网文改编", "lucky加一"},
		"ai-drama-reference-art":      {"reference art", "参考图", "角色三视图", "lucky加一"},
		"seedance-clip-writer":        {"seedance", "clip writer", "视频提示词", "lucky加一"},
	}
	return append(append([]string{}, v.Aliases...), aliases[v.SkillID]...)
}

func (t *SkillHubTarget) Validate() error {
	if t.Target == "" {
		t.Target = "portable"
	}
	switch t.Target {
	case "portable", "beeftv", "codex", "claude-code":
	default:
		return hubError(400, "invalid_target", "不支持的目标助手")
	}
	if len(t.Capabilities) > 32 {
		return hubError(400, "invalid_capabilities", "能力列表超过限制")
	}
	for _, value := range t.Capabilities {
		if value == "" || len(value) > 120 || strings.TrimSpace(value) != value {
			return hubError(400, "invalid_capabilities", "能力标识无效")
		}
	}
	return nil
}

func SkillHubCheckCompatibility(v SkillHubReleaseView, t SkillHubTarget) SkillHubCompatibility {
	result := SkillHubCompatibility{Status: "supported", Reasons: []string{}}
	provided := map[string]bool{}
	for _, capability := range t.Capabilities {
		provided[capability] = true
	}
	for _, required := range v.Requirements {
		if !provided[required] {
			if !validHubCapability(required) || (t.CapabilitiesKnown != nil && !*t.CapabilitiesKnown) {
				if result.Status != "unsupported" {
					result.Status = "unverified"
				}
				result.Reasons = append(result.Reasons, "capability_not_checked:"+required)
				continue
			}
			result.Status = "unsupported"
			result.Reasons = append(result.Reasons, "missing_capability:"+required)
		}
	}
	if v.MinClientVersion != "" && result.Status != "unsupported" {
		result.Status = "unverified"
		result.Reasons = append(result.Reasons, "client_version_not_checked")
	}
	return result
}

func (h *SkillHub) Search(q string, page, pageSize int, target SkillHubTarget) (SkillHubSearchResult, error) {
	if err := target.Validate(); err != nil {
		return SkillHubSearchResult{}, err
	}
	if pageSize > 20 {
		pageSize = 20
	}
	catalog, err := h.Catalog(q, page, pageSize)
	if err != nil {
		return SkillHubSearchResult{}, err
	}
	result := SkillHubSearchResult{Items: []SkillHubSearchItem{}, Total: catalog["total"].(int), Page: catalog["page"].(int), PageSize: catalog["pageSize"].(int), Target: target.Target}
	for _, v := range catalog["items"].([]SkillHubReleaseView) {
		result.Items = append(result.Items, SkillHubSearchItem{Kind: "skill", SkillID: v.SkillID, ReleaseID: v.ReleaseID, VersionLabel: v.VersionLabel, Name: v.Name, Description: v.Description, Author: v.Author, License: v.License, SourceURL: v.SourceURL, Requirements: v.Requirements, RequirementNotes: v.RequirementNotes, Compatibility: SkillHubCheckCompatibility(v, target), Verification: skillHubVerification(v, target.Target), Review: v.Review})
	}
	return result, nil
}

func (h *SkillHub) DiscoverRelease(skillID, releaseID string, target SkillHubTarget) (SkillHubDiscoveryRelease, error) {
	if err := target.Validate(); err != nil {
		return SkillHubDiscoveryRelease{}, err
	}
	if releaseID == "" {
		return SkillHubDiscoveryRelease{}, hubError(400, "release_required", "请指定发布版本")
	}
	v, err := h.Release(skillID, releaseID)
	if err != nil {
		return SkillHubDiscoveryRelease{}, err
	}
	return SkillHubDiscoveryRelease{Release: v, Compatibility: SkillHubCheckCompatibility(v, target), Verification: skillHubVerification(v, target.Target)}, nil
}

func (h *SkillHub) ReadFile(ctx context.Context, skillID, releaseID, name string) ([]byte, SkillHubFile, error) {
	if name == "" || name == ".." || strings.HasPrefix(name, "../") || !utf8.ValidString(name) || len(name) > 512 || name != path.Clean(name) || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\:\x00") {
		return nil, SkillHubFile{}, hubError(400, "invalid_file_path", "请指定包内规范相对路径")
	}
	archive, release, err := h.Archive(ctx, skillID, releaseID)
	if err != nil {
		return nil, SkillHubFile{}, err
	}
	var entry *SkillHubFile
	for _, file := range release.Files {
		if file.Path == name {
			copy := file
			entry = &copy
			break
		}
	}
	if entry == nil {
		return nil, SkillHubFile{}, hubNotFound()
	}
	if entry.Size < 0 || entry.Size > SkillHubMaxExpandedBytes {
		return nil, SkillHubFile{}, hubError(503, "file_integrity", "文件清单大小无效")
	}
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, SkillHubFile{}, hubError(503, "archive_integrity", "发布包校验失败")
	}
	for _, file := range zr.File {
		if file.Name != name {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			return nil, SkillHubFile{}, hubError(503, "file_integrity", "文件读取失败")
		}
		data, err := io.ReadAll(io.LimitReader(reader, entry.Size+1))
		closeErr := reader.Close()
		if err != nil || closeErr != nil || int64(len(data)) != entry.Size || hubHash(data) != entry.SHA256 {
			return nil, SkillHubFile{}, hubError(503, "file_integrity", "文件校验失败，已停止分发")
		}
		return data, *entry, nil
	}
	return nil, SkillHubFile{}, hubError(503, "file_integrity", "发布包缺少清单文件")
}
