package model

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const (
	EnterprisePricingDisplayOptionKey      = "EnterprisePricingDisplay"
	EnterprisePricingSectionOrderOptionKey = "EnterprisePricingSectionOrder"
)

const (
	enterprisePricingDisplayMaxEntries = 512
	enterprisePricingDisplayMaxTextLen = 80
	enterprisePricingDisplayMinOrder   = -10000
	enterprisePricingDisplayMaxOrder   = 10000
)

// EnterprisePricingDisplayOverride stores administrator display overrides for
// the enterprise pricing page (/console/pricing) and /v1/models display_name.
// Display-only: it never alters billing, channel routing, or canonical model IDs.
type EnterprisePricingDisplayOverride struct {
	DisplayKind    string `json:"display_kind,omitempty"`
	SortOrder      *int   `json:"sort_order,omitempty"`
	DisplayName    string `json:"display_name,omitempty"`
	FeatureProject string `json:"feature_project,omitempty"`
}

func ValidEnterprisePricingDisplayKind(kind string) bool {
	switch kind {
	case "video", "image", "audio", "text", "3d", "upscale", "media_processing", "web_tools":
		return true
	default:
		return false
	}
}

func hasDisplayControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func ParseEnterprisePricingDisplay(raw string) (map[string]EnterprisePricingDisplayOverride, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]EnterprisePricingDisplayOverride{}, nil
	}
	var parsed map[string]EnterprisePricingDisplayOverride
	if err := common.UnmarshalJsonStr(trimmed, &parsed); err != nil {
		return nil, fmt.Errorf("价格页模型分类配置必须是合法的 JSON 对象: %v", err)
	}
	if parsed == nil {
		return map[string]EnterprisePricingDisplayOverride{}, nil
	}
	if len(parsed) > enterprisePricingDisplayMaxEntries {
		return nil, fmt.Errorf("价格页模型分类配置最多支持 %d 个模型", enterprisePricingDisplayMaxEntries)
	}

	out := make(map[string]EnterprisePricingDisplayOverride, len(parsed))
	for rawName, entry := range parsed {
		if rawName == "" || strings.TrimSpace(rawName) != rawName || len(rawName) > 191 || hasDisplayControlChar(rawName) {
			return nil, fmt.Errorf("价格页模型分类配置包含无效模型名: %q", rawName)
		}
		normalized := normalizeOfficialModelName(rawName)
		if _, dup := out[normalized]; dup {
			return nil, fmt.Errorf("价格页模型分类配置存在重复模型名: %s", rawName)
		}

		kind := strings.ToLower(strings.TrimSpace(entry.DisplayKind))
		if kind != "" && !ValidEnterprisePricingDisplayKind(kind) {
			return nil, fmt.Errorf("模型 %s 的展示分类无效: %q", rawName, entry.DisplayKind)
		}

		var sortOrder *int
		if entry.SortOrder != nil {
			v := *entry.SortOrder
			if v < enterprisePricingDisplayMinOrder || v > enterprisePricingDisplayMaxOrder {
				return nil, fmt.Errorf("模型 %s 的排序权重必须在 %d 到 %d 之间", rawName, enterprisePricingDisplayMinOrder, enterprisePricingDisplayMaxOrder)
			}
			sortOrder = &v
		}

		displayName := strings.TrimSpace(entry.DisplayName)
		if utf8.RuneCountInString(displayName) > enterprisePricingDisplayMaxTextLen || hasDisplayControlChar(displayName) {
			return nil, fmt.Errorf("模型 %s 的展示名称无效或过长（最多 %d 字）", rawName, enterprisePricingDisplayMaxTextLen)
		}

		featureProject := strings.TrimSpace(entry.FeatureProject)
		if utf8.RuneCountInString(featureProject) > enterprisePricingDisplayMaxTextLen || hasDisplayControlChar(featureProject) {
			return nil, fmt.Errorf("模型 %s 的计费项目文案无效或过长（最多 %d 字）", rawName, enterprisePricingDisplayMaxTextLen)
		}

		if kind == "" && sortOrder == nil && displayName == "" && featureProject == "" {
			return nil, fmt.Errorf("模型 %s 至少需要设置分类、排序、展示名称或计费项目中的一项", rawName)
		}

		out[normalized] = EnterprisePricingDisplayOverride{
			DisplayKind:    kind,
			SortOrder:      sortOrder,
			DisplayName:    displayName,
			FeatureProject: featureProject,
		}
	}
	return out, nil
}

func ValidateEnterprisePricingDisplayJSON(raw string) error {
	_, err := ParseEnterprisePricingDisplay(raw)
	return err
}

func GetEnterprisePricingDisplayOverrides() map[string]EnterprisePricingDisplayOverride {
	raw := strings.TrimSpace(common.Interface2String(optionMapValue(EnterprisePricingDisplayOptionKey)))
	if raw == "" {
		return map[string]EnterprisePricingDisplayOverride{}
	}
	parsed, err := ParseEnterprisePricingDisplay(raw)
	if err != nil {
		common.SysLog("parse EnterprisePricingDisplay error: " + err.Error())
		return map[string]EnterprisePricingDisplayOverride{}
	}
	return parsed
}

func ParseEnterprisePricingSectionOrder(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}, nil
	}
	var parsed []string
	if err := common.UnmarshalJsonStr(trimmed, &parsed); err != nil {
		return nil, fmt.Errorf("价格页分类排序配置必须是合法的 JSON 字符串数组: %v", err)
	}
	out := make([]string, 0, len(parsed))
	seen := make(map[string]struct{}, len(parsed))
	for _, entry := range parsed {
		kind := strings.ToLower(strings.TrimSpace(entry))
		if kind == "" {
			return nil, fmt.Errorf("价格页分类排序配置包含空分类名")
		}
		if !ValidEnterprisePricingDisplayKind(kind) {
			return nil, fmt.Errorf("价格页分类排序配置包含无效分类: %q", entry)
		}
		if _, dup := seen[kind]; dup {
			return nil, fmt.Errorf("价格页分类排序配置存在重复分类: %s", kind)
		}
		seen[kind] = struct{}{}
		out = append(out, kind)
	}
	return out, nil
}

func ValidateEnterprisePricingSectionOrderJSON(raw string) error {
	_, err := ParseEnterprisePricingSectionOrder(raw)
	return err
}

func GetEnterprisePricingSectionOrder() []string {
	raw := strings.TrimSpace(common.Interface2String(optionMapValue(EnterprisePricingSectionOrderOptionKey)))
	if raw == "" {
		return nil
	}
	parsed, err := ParseEnterprisePricingSectionOrder(raw)
	if err != nil {
		common.SysLog("parse EnterprisePricingSectionOrder error: " + err.Error())
		return nil
	}
	if len(parsed) == 0 {
		return nil
	}
	return parsed
}
