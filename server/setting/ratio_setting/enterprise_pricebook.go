package ratio_setting

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/QuantumNous/new-api/constant"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

const EnterpriseCNYPricebookOptionKey = "EnterpriseCNYPricebook"
const EnterpriseCNYPricebookID = "enterprise_cny_v1"

// Exact enterprise sell prices. Channel membership and domestic ratios do not
// determine these values; the enterprise wallet selects this pricebook.
type EnterpriseCNYModelPrice struct {
	WorkBuddyCNYModelPrice
	LongContextTier *LongContextPriceTier `json:"long_context_tier,omitempty"`
	VideoPricing    *VideoPricing         `json:"video_pricing,omitempty"`
}

var enterpriseCNYPricebook = types.NewRWMap[string, EnterpriseCNYModelPrice]()

func validateVideoPricing(name string, video *VideoPricing) error {
	if invoice := video.FalReference; invoice != nil {
		if IsFalH3BaseModel(name) {
			return fmt.Errorf("该模型不支持参考生成美元账单预留: %s", name)
		}
		if !validVideoPrice(invoice.USDCNY, true) || invoice.USDCNY < 5 || invoice.USDCNY > 10 || !validVideoPrice(invoice.ReserveUSD, true) || invoice.ReserveUSD > 100 {
			return fmt.Errorf("参考生成汇率须为 5–10，美元预留金额须大于 0 且不超过 100: %s", name)
		}
	}
	if video.Mode != "tokens" && video.Mode != "seconds" && video.Mode != "combined_seconds" && video.Mode != "kling_v4_seconds" {
		return fmt.Errorf("视频计价模式无效: %s", name)
	}
	if len(video.Rates) == 0 || len(video.Rates) > 16 || !validVideoPrice(video.ReferenceImage, false) || video.FreeReferenceImages < 0 || video.FreeReferenceImages > 12 || video.MinReferenceSeconds < 0 || video.MinReferenceSeconds > 30 {
		return fmt.Errorf("视频价格配置无效: %s", name)
	}
	for resolution, rate := range video.Rates {
		if resolution == "" || strings.TrimSpace(resolution) != resolution || len(resolution) > 32 || !validVideoPrice(rate.Output, true) || !validVideoPrice(rate.Input, false) || !validVideoPrice(rate.HDR, false) {
			return fmt.Errorf("视频分辨率价格无效: %s", name)
		}
		if rate.HDR > 0 && (video.Mode != "kling_v4_seconds" || IsKlingV4FlashModel(name) || IsKlingV45PreviewModel(name) || (resolution != "1080p" && resolution != "4k")) {
			return fmt.Errorf("视频 HDR 附加费仅支持 kling-4.0 的 1080p 与 4k: %s", name)
		}
	}
	return nil
}

func validateEnterpriseCNYModelPrice(name string, p EnterpriseCNYModelPrice) error {
	if name == "" || strings.TrimSpace(name) != name || len(name) > 191 {
		return fmt.Errorf("企业模型名称无效")
	}
	if p.LongContextTier != nil {
		if p.VideoPricing != nil || p.FixedCNY != nil {
			return fmt.Errorf("长上下文加价仅适用于文本模型: %s", name)
		}
		if err := validateLongContextPriceTier(name, *p.LongContextTier); err != nil {
			return err
		}
	}
	if p.VideoPricing == nil {
		if err := validateWorkBuddyCNYModelPrice(name, p.WorkBuddyCNYModelPrice); err != nil {
			return fmt.Errorf("企业价格 %s 无效: %w", name, err)
		}
		return nil
	}
	if p.InputCNY != 0 || p.OutputCNY != 0 || p.AudioInputCNY != nil || p.FixedCNY != nil || p.CacheReadCNY != nil || p.CacheWriteCNY != nil {
		return fmt.Errorf("视频价格不能同时设置文本或按次价格: %s", name)
	}
	return validateVideoPricing(name, p.VideoPricing)
}

func ParseEnterpriseCNYPricebook(raw string) (map[string]EnterpriseCNYModelPrice, error) {
	var prices map[string]EnterpriseCNYModelPrice
	if err := common.UnmarshalJsonStr(raw, &prices); err != nil {
		return nil, err
	}
	if prices == nil || len(prices) > 512 {
		return nil, fmt.Errorf("企业价目表必须是最多包含 512 个模型的对象")
	}
	for name, p := range prices {
		if err := validateEnterpriseCNYModelPrice(name, p); err != nil {
			return nil, err
		}
	}
	return prices, nil
}

// ParseEnterpriseCNYPricebookResilient validates each model entry independently
// so a single malformed entry persisted in the database cannot wipe out the
// rest of the catalog on startup. Admin write APIs still use strict
// ParseEnterpriseCNYPricebook validation.
func ParseEnterpriseCNYPricebookResilient(raw string) (map[string]EnterpriseCNYModelPrice, map[string]error, error) {
	var entries map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(raw, &entries); err != nil {
		return nil, nil, err
	}
	if entries == nil || len(entries) > 512 {
		return nil, nil, fmt.Errorf("企业价目表必须是最多包含 512 个模型的对象")
	}
	valid := make(map[string]EnterpriseCNYModelPrice, len(entries))
	skipped := make(map[string]error)
	for name, entryRaw := range entries {
		var p EnterpriseCNYModelPrice
		if err := common.UnmarshalJsonStr(string(entryRaw), &p); err != nil {
			skipped[name] = err
			continue
		}
		if err := validateEnterpriseCNYModelPrice(name, p); err != nil {
			skipped[name] = err
			continue
		}
		valid[name] = p
	}
	return valid, skipped, nil
}

// UpdateEnterpriseCNYPricebookResilient loads all valid entries while
// reporting skipped invalid entries. If the input contains zero valid entries
// when at least one entry was skipped, the previous in-memory pricebook is kept.
func UpdateEnterpriseCNYPricebookResilient(raw string) (map[string]error, error) {
	valid, skipped, err := ParseEnterpriseCNYPricebookResilient(raw)
	if err != nil {
		return nil, err
	}
	if len(valid) == 0 && len(skipped) > 0 {
		return skipped, fmt.Errorf("enterprise pricebook contains no valid entries (%d skipped)", len(skipped))
	}
	encoded, err := common.Marshal(valid)
	if err != nil {
		return skipped, err
	}
	return skipped, enterpriseCNYPricebook.UnmarshalJSON(encoded)
}

func UpdateEnterpriseCNYPricebook(raw string) error {
	if _, err := ParseEnterpriseCNYPricebook(raw); err != nil {
		return err
	}
	return enterpriseCNYPricebook.UnmarshalJSON([]byte(raw))
}
func EnterpriseCNYPricebookJSON() string { return enterpriseCNYPricebook.MarshalJSONString() }
func EnterpriseCNYPricebookCopy() map[string]EnterpriseCNYModelPrice {
	return enterpriseCNYPricebook.ReadAll()
}
func EnterpriseCNYPricebookEnabled() bool { return enterpriseCNYPricebook.Len() > 0 }
func EnterpriseCNYModelPriceFor(model string) (EnterpriseCNYModelPrice, bool) {
	if model == constant.MidjourneyV82Model {
		if p, ok := enterpriseCNYPricebook.Get(model + "/standard/1K"); ok {
			return p, true
		}
	}
	return enterpriseCNYPricebook.Get(constant.ImageDefaultPriceKey(model))
}
func EnterpriseCNYPricebookVersionForJSON(raw string) string {
	var parsed map[string]EnterpriseCNYModelPrice
	if common.UnmarshalJsonStr(raw, &parsed) != nil || parsed == nil {
		return ""
	}
	canonical, err := common.Marshal(parsed)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(canonical))
}

// EnterpriseCNYPricebookRawVersionForJSON computes a stable CAS version hash
// over raw stored JSON when a persisted entry cannot be decoded into the
// typed pricebook struct, allowing admins to read and repair the row via API.
func EnterpriseCNYPricebookRawVersionForJSON(raw string) string {
	if v := EnterpriseCNYPricebookVersionForJSON(raw); v != "" {
		return v
	}
	return fmt.Sprintf("raw-sha256:%x", sha256.Sum256([]byte(raw)))
}
func EnterpriseCNYPricebookVersion() string {
	return EnterpriseCNYPricebookVersionForJSON(EnterpriseCNYPricebookJSON())
}
func ResolveEnterpriseCNYModelPrice(name string) (WorkBuddyCNYResolvedPrice, bool) {
	p, ok := EnterpriseCNYModelPriceFor(name)
	if !ok || p.VideoPricing != nil {
		return WorkBuddyCNYResolvedPrice{}, false
	}
	return resolveCNYModelPrice(p.WorkBuddyCNYModelPrice), true
}
func ResolveEnterpriseVideoModel(name string) (VideoModelSpec, bool) {
	p, ok := enterpriseCNYPricebook.Get(name)
	if !ok || p.VideoPricing == nil {
		return VideoModelSpec{}, false
	}
	return ResolveEnterpriseVideoModelFromPrice(name, p)
}
func ResolveEnterpriseVideoModelFromPrice(name string, p EnterpriseCNYModelPrice) (VideoModelSpec, bool) {
	return resolveVideoModelFromPricing(name, p.VideoPricing)
}

func resolveVideoModelFromPricing(name string, videoPricing *VideoPricing) (VideoModelSpec, bool) {
	if videoPricing == nil {
		return VideoModelSpec{}, false
	}
	spec, inCatalog := EffectiveVideoCatalog()[name]
	ok := inCatalog
	if !ok {
		switch name {
		case Seedance20FastModel:
			spec = seedanceFastVideoSpec()
			ok = true
		case WhatsTokenSeedanceMiniModel:
			spec = seedanceMiniVideoSpec()
			ok = true
		case KlingV4Model:
			spec = VideoTemplate(PayloadKlingV4)
			ok = true
		case KlingV4FlashModel:
			spec = KlingV4FlashTemplate()
			ok = true
		case KlingV45PreviewModel:
			spec = KlingV45PreviewTemplate()
			ok = true
		case PixVerseV7Model:
			spec = PixVerseV7Template()
			ok = true
		case WandVegaVideo15LiteModel:
			spec = WandVegaVideo15LiteTemplate()
			ok = true
		case WandVegaPrevisProModel, WandVegaPrevisFlashModel, WandVegaPrevisLiteModel:
			spec = WandVegaPrevisTemplate(name)
			ok = true
		}
	}
	if !ok {
		return VideoModelSpec{}, false
	}
	if spec.Pricing.Mode != videoPricing.Mode {
		return VideoModelSpec{}, false
	}
	if IsFalH3BaseModel(name) && videoPricing.FalReference != nil {
		return VideoModelSpec{}, false
	}
	for _, resolution := range spec.Resolutions {
		if _, ok := videoPricing.Rates[resolution]; !ok {
			return VideoModelSpec{}, false
		}
	}
	if !inCatalog && IsKlingV4Payload(spec.Payload) {
		candidates := []string{"720p", "1080p", "2k", "4k"}
		if IsKlingV45PreviewModel(name) {
			candidates = []string{"1080p", "480p"}
		}
		for _, extra := range candidates {
			if _, priced := videoPricing.Rates[extra]; priced && !common.StringsContains(spec.Resolutions, extra) {
				spec.Resolutions = append(spec.Resolutions, extra)
			}
		}
	}
	spec.Pricing = *videoPricing
	return spec, true
}

func ResolveEnterpriseCNYPriceSnapshot(name string) (WorkBuddyCNYResolvedPrice, bool, string, *LongContextPriceTier) {
	prices := EnterpriseCNYPricebookCopy()
	canonical, _ := common.Marshal(prices)
	version := fmt.Sprintf("sha256:%x", sha256.Sum256(canonical))
	p, ok := prices[constant.ImageDefaultPriceKey(name)]
	if name == constant.MidjourneyV82Model {
		if tiered, hasTiered := prices[name+"/standard/1K"]; hasTiered {
			p, ok = tiered, true
		}
	}
	if !ok || p.VideoPricing != nil {
		return WorkBuddyCNYResolvedPrice{}, false, version, nil
	}
	return resolveCNYModelPrice(p.WorkBuddyCNYModelPrice), true, version, p.LongContextTier
}
