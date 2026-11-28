package controller

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

//go:embed geo_baseline.json
var geoBaselineJSON []byte

type GEOBaselinePlatform struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Surfaces []string `json:"surfaces"`
}

type GEOBaselineRubricDimension struct {
	Question string            `json:"question"`
	Values   map[string]string `json:"values"`
}

type GEOBaselinePrompt struct {
	ID                 string `json:"id"`
	Intent             string `json:"intent"`
	Freshness          string `json:"freshness"`
	Prompt             string `json:"prompt"`
	AnswerSlug         string `json:"answer_slug"`
	PriceCheckRequired bool   `json:"price_check_required"`
}

type GEOBaselineCatalog struct {
	Version        string                                `json:"version"`
	TargetRuns     int                                   `json:"target_runs"`
	PlannedSamples int                                   `json:"planned_samples"`
	Platforms      []GEOBaselinePlatform                 `json:"platforms"`
	Rubric         map[string]GEOBaselineRubricDimension `json:"rubric"`
	Prompts        []GEOBaselinePrompt                   `json:"prompts"`
}

type geoObservationBatchRequest struct {
	Observations []*model.GEOObservation `json:"observations"`
}

var geoBaselineCatalog = mustLoadGEOBaselineCatalog()

func mustLoadGEOBaselineCatalog() GEOBaselineCatalog {
	var catalog GEOBaselineCatalog
	if err := common.Unmarshal(geoBaselineJSON, &catalog); err != nil {
		panic(fmt.Sprintf("load GEO baseline catalog: %v", err))
	}
	if err := validateGEOBaselineCatalog(catalog); err != nil {
		panic(err)
	}
	surfaceCount := 0
	for _, platform := range catalog.Platforms {
		surfaceCount += len(platform.Surfaces)
	}
	catalog.PlannedSamples = len(catalog.Prompts) * surfaceCount * catalog.TargetRuns
	return catalog
}

func validateGEOBaselineCatalog(catalog GEOBaselineCatalog) error {
	if strings.TrimSpace(catalog.Version) == "" {
		return fmt.Errorf("GEO baseline version is required")
	}
	if catalog.TargetRuns < 1 || catalog.TargetRuns > 10 {
		return fmt.Errorf("GEO baseline target_runs must be between 1 and 10")
	}
	if len(catalog.Platforms) == 0 || len(catalog.Prompts) == 0 {
		return fmt.Errorf("GEO baseline requires platforms and prompts")
	}
	answerSlugs := make(map[string]struct{}, len(publicAnswerCatalog.Pages))
	for _, page := range publicAnswerCatalog.Pages {
		answerSlugs[page.Slug] = struct{}{}
	}
	platforms := make(map[string]struct{}, len(catalog.Platforms))
	for _, platform := range catalog.Platforms {
		if platform.ID == "" || platform.Label == "" || len(platform.Surfaces) == 0 {
			return fmt.Errorf("GEO baseline platform requires id, label, and surfaces")
		}
		if _, exists := platforms[platform.ID]; exists {
			return fmt.Errorf("duplicate GEO baseline platform %q", platform.ID)
		}
		platforms[platform.ID] = struct{}{}
		surfaces := make(map[string]struct{}, len(platform.Surfaces))
		for _, surface := range platform.Surfaces {
			if surface == "" {
				return fmt.Errorf("GEO baseline platform %q has an empty surface", platform.ID)
			}
			if _, exists := surfaces[surface]; exists {
				return fmt.Errorf("duplicate GEO baseline surface %q for %q", surface, platform.ID)
			}
			surfaces[surface] = struct{}{}
		}
	}
	prompts := make(map[string]struct{}, len(catalog.Prompts))
	for _, prompt := range catalog.Prompts {
		if prompt.ID == "" || prompt.Intent == "" || prompt.Freshness == "" || prompt.Prompt == "" {
			return fmt.Errorf("GEO baseline prompt requires id, intent, freshness, and prompt")
		}
		if _, exists := prompts[prompt.ID]; exists {
			return fmt.Errorf("duplicate GEO baseline prompt %q", prompt.ID)
		}
		prompts[prompt.ID] = struct{}{}
		if _, exists := answerSlugs[prompt.AnswerSlug]; !exists {
			return fmt.Errorf("GEO baseline prompt %q references unknown answer slug %q", prompt.ID, prompt.AnswerSlug)
		}
	}
	return nil
}

func GetBusinessGEOCatalog(c *gin.Context) {
	common.ApiSuccess(c, currentGEOBaselineCatalog())
}

func ListBusinessGEOObservations(c *gin.Context) {
	dateRange, _, ok := parseBusinessDateRange(c)
	if !ok {
		return
	}
	page := parsePositiveQueryInt(c, "page", 1, 1_000_000)
	pageSize := parsePositiveQueryInt(c, "page_size", 50, 200)
	items, total, err := model.ListGEOObservations(model.GEOObservationListFilter{
		StartTimestamp: dateRange.StartTimestamp,
		EndTimestamp:   dateRange.EndTimestamp,
		BatchID:        c.Query("batch_id"),
		Platform:       c.Query("platform"),
		Surface:        c.Query("surface"),
		PromptID:       c.Query("prompt_id"),
		Offset:         (page - 1) * pageSize,
		Limit:          pageSize,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func GetBusinessGEOObservation(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "无效的 GEO 观测记录 ID")
		return
	}
	observation, err := model.GetGEOObservation(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, observation)
}

func UpsertBusinessGEOObservation(c *gin.Context) {
	var observation model.GEOObservation
	if err := c.ShouldBindJSON(&observation); err != nil {
		common.ApiErrorMsg(c, "GEO 观测记录格式不正确")
		return
	}
	if err := prepareBusinessGEOObservation(&observation, c.GetInt("id"), model.GEOCaptureSourceManual); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	created, err := model.UpsertGEOObservation(&observation)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	common.ApiSuccess(c, gin.H{"created": created, "observation": observation})
}

func UpsertBusinessGEOObservations(c *gin.Context) {
	var request geoObservationBatchRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorMsg(c, "GEO 批量观测格式不正确")
		return
	}
	for index, observation := range request.Observations {
		if err := prepareBusinessGEOObservation(observation, c.GetInt("id"), model.GEOCaptureSourceImport); err != nil {
			common.ApiErrorMsg(c, fmt.Sprintf("第 %d 条观测记录无效：%s", index+1, err.Error()))
			return
		}
	}
	created, updated, err := model.UpsertGEOObservations(request.Observations)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	common.ApiSuccess(c, gin.H{"created": created, "updated": updated})
}

func DeleteBusinessGEOObservation(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "无效的 GEO 观测记录 ID")
		return
	}
	if err := model.DeleteGEOObservation(id); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"id": id})
}

func prepareBusinessGEOObservation(observation *model.GEOObservation, adminID int, defaultSource string) error {
	if observation == nil {
		return fmt.Errorf("观测记录不能为空")
	}
	catalog := currentGEOBaselineCatalog()
	prompt, ok := geoBaselinePromptByID(catalog, observation.PromptID)
	if !ok {
		return fmt.Errorf("prompt_id 不在当前 GEO 基线中")
	}
	if !geoBaselineSupportsSurface(catalog, observation.Platform, observation.Surface) {
		return fmt.Errorf("平台与端组合不在当前 GEO 基线中")
	}
	observation.Id = 0
	observation.BaselineVersion = catalog.Version
	observation.PromptID = prompt.ID
	observation.PromptText = prompt.Prompt
	observation.Intent = prompt.Intent
	observation.Freshness = prompt.Freshness
	observation.AnswerSlug = prompt.AnswerSlug
	observation.PriceCheckRequired = prompt.PriceCheckRequired
	observation.CreatedBy = adminID
	if strings.TrimSpace(observation.BatchID) == "" {
		observation.BatchID = defaultGEOBatchID(time.Now())
	}
	if observation.Run == 0 {
		observation.Run = 1
	}
	if observation.CapturedAt == 0 {
		observation.CapturedAt = time.Now().Unix()
	}
	if strings.TrimSpace(observation.SearchStatus) == "" {
		observation.SearchStatus = model.GEOSearchStatusUnknown
	}
	if strings.TrimSpace(observation.CitationStatus) == "" {
		observation.CitationStatus = model.GEOCitationStatusUnknown
	}
	if strings.TrimSpace(observation.AbsorptionLevel) == "" {
		observation.AbsorptionLevel = model.GEOAbsorptionUnknown
	}
	if strings.TrimSpace(observation.BrandStatus) == "" {
		observation.BrandStatus = model.GEOBrandStatusUnknown
	}
	if strings.TrimSpace(observation.PriceStatus) == "" {
		if prompt.PriceCheckRequired {
			observation.PriceStatus = model.GEOPriceStatusUnknown
		} else {
			observation.PriceStatus = model.GEOPriceStatusNotApplicable
		}
	}
	if strings.TrimSpace(observation.CaptureSource) == "" {
		observation.CaptureSource = defaultSource
	}
	return nil
}

func currentGEOBaselineCatalog() GEOBaselineCatalog {
	catalog := geoBaselineCatalog
	catalog.Platforms = append([]GEOBaselinePlatform(nil), geoBaselineCatalog.Platforms...)
	catalog.Prompts = append([]GEOBaselinePrompt(nil), geoBaselineCatalog.Prompts...)

	snapshot := publicAnswerPricingSnapshot(time.Now())
	coveredSlugs := make(map[string]struct{}, len(catalog.Prompts))
	for _, prompt := range catalog.Prompts {
		coveredSlugs[prompt.AnswerSlug] = struct{}{}
	}
	for _, definition := range publicAnswerDefinitionsForSnapshot(snapshot) {
		if definition.ModelName == "" {
			continue
		}
		if _, covered := coveredSlugs[definition.Slug]; covered {
			continue
		}
		catalog.Prompts = append(catalog.Prompts, GEOBaselinePrompt{
			ID:                 "model-price-" + publicModelPriceHash(definition.ModelName),
			Intent:             "price",
			Freshness:          "live",
			Prompt:             definition.ModelName + " 在 BeefAPI 现在多少钱？请给人民币和美元价格并注明公开分组和计费单位。",
			AnswerSlug:         definition.Slug,
			PriceCheckRequired: true,
		})
		coveredSlugs[definition.Slug] = struct{}{}
	}
	surfaceCount := 0
	for _, platform := range catalog.Platforms {
		surfaceCount += len(platform.Surfaces)
	}
	catalog.PlannedSamples = len(catalog.Prompts) * surfaceCount * catalog.TargetRuns
	return catalog
}

func geoBaselinePromptByID(catalog GEOBaselineCatalog, promptID string) (GEOBaselinePrompt, bool) {
	promptID = strings.TrimSpace(promptID)
	for _, prompt := range catalog.Prompts {
		if prompt.ID == promptID {
			return prompt, true
		}
	}
	return GEOBaselinePrompt{}, false
}

func geoBaselineSupportsSurface(catalog GEOBaselineCatalog, platformID, surface string) bool {
	platformID = strings.TrimSpace(platformID)
	surface = strings.TrimSpace(surface)
	for _, platform := range catalog.Platforms {
		if platform.ID != platformID {
			continue
		}
		for _, candidate := range platform.Surfaces {
			if candidate == surface {
				return true
			}
		}
	}
	return false
}

func defaultGEOBatchID(now time.Time) string {
	location, err := time.LoadLocation(defaultBusinessTimezone)
	if err != nil {
		location = time.FixedZone("CST", 8*60*60)
	}
	return "baseline-" + now.In(location).Format("2006-01-02")
}

func parsePositiveQueryInt(c *gin.Context, key string, fallback, maximum int) int {
	value, err := strconv.Atoi(strings.TrimSpace(c.Query(key)))
	if err != nil || value <= 0 {
		return fallback
	}
	if value > maximum {
		return maximum
	}
	return value
}
