package model

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

const (
	GEOSearchStatusUnknown      = "unknown"
	GEOSearchStatusTriggered    = "triggered"
	GEOSearchStatusNotTriggered = "not_triggered"

	GEOCitationStatusUnknown  = "unknown"
	GEOCitationStatusCited    = "cited"
	GEOCitationStatusNotCited = "not_cited"

	GEOAbsorptionUnknown = "unknown"
	GEOAbsorptionNone    = "none"
	GEOAbsorptionNominal = "nominal"
	GEOAbsorptionGeneral = "general"
	GEOAbsorptionDeep    = "deep"

	GEOBrandStatusUnknown      = "unknown"
	GEOBrandStatusNotMentioned = "not_mentioned"
	GEOBrandStatusMentioned    = "mentioned"
	GEOBrandStatusRecommended  = "recommended"

	GEOPriceStatusNotApplicable = "not_applicable"
	GEOPriceStatusUnknown       = "unknown"
	GEOPriceStatusIncorrect     = "incorrect"
	GEOPriceStatusCorrect       = "correct"

	GEOCaptureSourceManual = "manual"
	GEOCaptureSourceCUA    = "cua"
	GEOCaptureSourceImport = "import"
	GEOCaptureSourceAPI    = "api"
)

type GEOObservation struct {
	Id                 int      `json:"id"`
	BaselineVersion    string   `json:"baseline_version" gorm:"type:varchar(32);index"`
	BatchID            string   `json:"batch_id" gorm:"type:varchar(64);not null;uniqueIndex:idx_geo_observation_sample,priority:1"`
	PromptID           string   `json:"prompt_id" gorm:"type:varchar(64);not null;uniqueIndex:idx_geo_observation_sample,priority:2"`
	PromptText         string   `json:"prompt_text" gorm:"type:text;not null"`
	Intent             string   `json:"intent" gorm:"type:varchar(32);index"`
	Freshness          string   `json:"freshness" gorm:"type:varchar(16);index"`
	AnswerSlug         string   `json:"answer_slug" gorm:"type:varchar(128);index"`
	PriceCheckRequired bool     `json:"price_check_required"`
	Platform           string   `json:"platform" gorm:"type:varchar(32);not null;index;uniqueIndex:idx_geo_observation_sample,priority:3"`
	Surface            string   `json:"surface" gorm:"type:varchar(16);not null;index;uniqueIndex:idx_geo_observation_sample,priority:4"`
	Run                int      `json:"run" gorm:"not null;uniqueIndex:idx_geo_observation_sample,priority:5"`
	CapturedAt         int64    `json:"captured_at" gorm:"bigint;index;not null"`
	ModelName          string   `json:"model_name" gorm:"type:varchar(128)"`
	SearchStatus       string   `json:"search_status" gorm:"type:varchar(16);index"`
	CitationStatus     string   `json:"citation_status" gorm:"type:varchar(16);index"`
	AbsorptionLevel    string   `json:"absorption_level" gorm:"type:varchar(16);index"`
	BrandStatus        string   `json:"brand_status" gorm:"type:varchar(16);index"`
	RecommendationRank int      `json:"recommendation_rank"`
	PriceStatus        string   `json:"price_status" gorm:"type:varchar(24);index"`
	AnswerText         string   `json:"answer_text" gorm:"type:text"`
	CitationURLs       []string `json:"citation_urls" gorm:"-"`
	CitationURLsText   string   `json:"-" gorm:"type:text"`
	CitationCount      int      `json:"citation_count"`
	EvidenceURL        string   `json:"evidence_url" gorm:"type:varchar(512)"`
	CaptureSource      string   `json:"capture_source" gorm:"type:varchar(16);index"`
	Notes              string   `json:"notes" gorm:"type:text"`
	CreatedBy          int      `json:"created_by" gorm:"index"`
	UpdatedBy          int      `json:"updated_by" gorm:"index"`
	CreatedAt          int64    `json:"created_at" gorm:"bigint;index"`
	UpdatedAt          int64    `json:"updated_at" gorm:"bigint;index"`
}

type GEOObservationListFilter struct {
	StartTimestamp int64
	EndTimestamp   int64
	BatchID        string
	Platform       string
	Surface        string
	PromptID       string
	Offset         int
	Limit          int
}

func ValidateGEOObservation(observation *GEOObservation) error {
	if observation == nil {
		return errors.New("geo observation is nil")
	}
	observation.BaselineVersion = strings.TrimSpace(observation.BaselineVersion)
	observation.BatchID = strings.TrimSpace(observation.BatchID)
	observation.PromptID = strings.TrimSpace(observation.PromptID)
	observation.PromptText = strings.TrimSpace(observation.PromptText)
	observation.Intent = strings.TrimSpace(observation.Intent)
	observation.Freshness = strings.TrimSpace(observation.Freshness)
	observation.AnswerSlug = strings.TrimSpace(observation.AnswerSlug)
	observation.Platform = strings.TrimSpace(observation.Platform)
	observation.Surface = strings.TrimSpace(observation.Surface)
	observation.ModelName = strings.TrimSpace(observation.ModelName)
	observation.SearchStatus = strings.TrimSpace(observation.SearchStatus)
	observation.CitationStatus = strings.TrimSpace(observation.CitationStatus)
	observation.AbsorptionLevel = strings.TrimSpace(observation.AbsorptionLevel)
	observation.BrandStatus = strings.TrimSpace(observation.BrandStatus)
	observation.PriceStatus = strings.TrimSpace(observation.PriceStatus)
	observation.CaptureSource = strings.TrimSpace(observation.CaptureSource)
	observation.AnswerText = strings.TrimSpace(observation.AnswerText)
	observation.EvidenceURL = strings.TrimSpace(observation.EvidenceURL)
	observation.Notes = strings.TrimSpace(observation.Notes)

	if err := validateGEOASCIIField("baseline_version", observation.BaselineVersion, 32, true); err != nil {
		return err
	}
	if err := validateGEOASCIIField("batch_id", observation.BatchID, 64, true); err != nil {
		return err
	}
	if err := validateGEOASCIIField("prompt_id", observation.PromptID, 64, true); err != nil {
		return err
	}
	if observation.PromptText == "" || utf8.RuneCountInString(observation.PromptText) > 4000 {
		return errors.New("prompt_text is required and must not exceed 4000 characters")
	}
	if err := validateGEOASCIIField("intent", observation.Intent, 32, true); err != nil {
		return err
	}
	if err := validateGEOASCIIField("freshness", observation.Freshness, 16, true); err != nil {
		return err
	}
	if err := validateGEOASCIIField("answer_slug", observation.AnswerSlug, 128, false); err != nil {
		return err
	}
	if err := validateGEOASCIIField("platform", observation.Platform, 32, true); err != nil {
		return err
	}
	if err := validateGEOASCIIField("surface", observation.Surface, 16, true); err != nil {
		return err
	}
	if observation.Run < 1 || observation.Run > 10 {
		return errors.New("run must be between 1 and 10")
	}
	if observation.CapturedAt <= 0 {
		return errors.New("captured_at is required")
	}
	if observation.CapturedAt > time.Now().Add(5*time.Minute).Unix() {
		return errors.New("captured_at must not be in the future")
	}
	if utf8.RuneCountInString(observation.ModelName) > 128 {
		return errors.New("model_name must not exceed 128 characters")
	}
	if len(observation.AnswerText) > 60_000 {
		return errors.New("answer_text must not exceed 60000 bytes")
	}
	if len(observation.Notes) > 16_000 {
		return errors.New("notes must not exceed 16000 bytes")
	}
	if err := validateGEOStatus("search_status", observation.SearchStatus, []string{
		GEOSearchStatusUnknown, GEOSearchStatusTriggered, GEOSearchStatusNotTriggered,
	}); err != nil {
		return err
	}
	if err := validateGEOStatus("citation_status", observation.CitationStatus, []string{
		GEOCitationStatusUnknown, GEOCitationStatusCited, GEOCitationStatusNotCited,
	}); err != nil {
		return err
	}
	if err := validateGEOStatus("absorption_level", observation.AbsorptionLevel, []string{
		GEOAbsorptionUnknown, GEOAbsorptionNone, GEOAbsorptionNominal, GEOAbsorptionGeneral, GEOAbsorptionDeep,
	}); err != nil {
		return err
	}
	if err := validateGEOStatus("brand_status", observation.BrandStatus, []string{
		GEOBrandStatusUnknown, GEOBrandStatusNotMentioned, GEOBrandStatusMentioned, GEOBrandStatusRecommended,
	}); err != nil {
		return err
	}
	if err := validateGEOStatus("price_status", observation.PriceStatus, []string{
		GEOPriceStatusNotApplicable, GEOPriceStatusUnknown, GEOPriceStatusIncorrect, GEOPriceStatusCorrect,
	}); err != nil {
		return err
	}
	if err := validateGEOStatus("capture_source", observation.CaptureSource, []string{
		GEOCaptureSourceManual, GEOCaptureSourceCUA, GEOCaptureSourceImport, GEOCaptureSourceAPI,
	}); err != nil {
		return err
	}
	if observation.BrandStatus != GEOBrandStatusRecommended && observation.RecommendationRank != 0 {
		return errors.New("recommendation_rank must be 0 unless BeefAPI is recommended")
	}
	if observation.RecommendationRank < 0 || observation.RecommendationRank > 100 {
		return errors.New("recommendation_rank must be between 0 and 100")
	}
	if !observation.PriceCheckRequired && observation.PriceStatus != GEOPriceStatusNotApplicable {
		return errors.New("price_status must be not_applicable for non-price prompts")
	}
	if observation.PriceCheckRequired && observation.PriceStatus == GEOPriceStatusNotApplicable {
		observation.PriceStatus = GEOPriceStatusUnknown
	}
	if err := validateGEOHTTPURL("evidence_url", observation.EvidenceURL, false, 512); err != nil {
		return err
	}
	if len(observation.CitationURLs) > 50 {
		return errors.New("citation_urls must not contain more than 50 URLs")
	}
	seenURLs := make(map[string]struct{}, len(observation.CitationURLs))
	cleanURLs := make([]string, 0, len(observation.CitationURLs))
	for _, rawURL := range observation.CitationURLs {
		cleanURL := strings.TrimSpace(rawURL)
		if cleanURL == "" {
			continue
		}
		if err := validateGEOHTTPURL("citation_url", cleanURL, true, 2048); err != nil {
			return err
		}
		if _, ok := seenURLs[cleanURL]; ok {
			continue
		}
		seenURLs[cleanURL] = struct{}{}
		cleanURLs = append(cleanURLs, cleanURL)
	}
	observation.CitationURLs = cleanURLs
	if observation.CitationStatus == GEOCitationStatusCited && len(observation.CitationURLs) == 0 {
		return errors.New("citation_urls is required when BeefAPI is cited")
	}
	citationURLsText, err := common.Marshal(cleanURLs)
	if err != nil {
		return fmt.Errorf("encode citation_urls: %w", err)
	}
	if len(citationURLsText) > 60_000 {
		return errors.New("citation_urls must not exceed 60000 encoded bytes")
	}
	observation.CitationURLsText = string(citationURLsText)
	observation.CitationCount = len(cleanURLs)
	return nil
}

func validateGEOASCIIField(name, value string, maxLength int, required bool) error {
	if required && value == "" {
		return fmt.Errorf("%s is required", name)
	}
	if len(value) > maxLength {
		return fmt.Errorf("%s must not exceed %d bytes", name, maxLength)
	}
	for _, r := range value {
		if r > 127 {
			return fmt.Errorf("%s must use ASCII identifiers", name)
		}
	}
	return nil
}

func validateGEOStatus(name, value string, allowed []string) error {
	value = strings.TrimSpace(value)
	for _, item := range allowed {
		if value == item {
			return nil
		}
	}
	return fmt.Errorf("invalid %s", name)
}

func validateGEOHTTPURL(name, value string, required bool, maxLength int) error {
	if value == "" {
		if required {
			return fmt.Errorf("%s is required", name)
		}
		return nil
	}
	if len(value) > maxLength {
		return fmt.Errorf("%s must not exceed %d bytes", name, maxLength)
	}
	parsed, err := url.ParseRequestURI(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("%s must be an http or https URL", name)
	}
	return nil
}

func UpsertGEOObservation(observation *GEOObservation) (bool, error) {
	if err := ValidateGEOObservation(observation); err != nil {
		return false, err
	}
	now := common.GetTimestamp()
	created, err := upsertGEOObservation(DB, observation, now)
	if err != nil {
		return false, err
	}
	return created, decodeGEOObservationCitationURLs(observation)
}

func UpsertGEOObservations(observations []*GEOObservation) (int, int, error) {
	if len(observations) == 0 {
		return 0, 0, errors.New("observations is required")
	}
	if len(observations) > 200 {
		return 0, 0, errors.New("observations must not contain more than 200 items")
	}
	for _, observation := range observations {
		if err := ValidateGEOObservation(observation); err != nil {
			return 0, 0, err
		}
	}
	now := common.GetTimestamp()
	created := 0
	updated := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		for _, observation := range observations {
			wasCreated, err := upsertGEOObservation(tx, observation, now)
			if err != nil {
				return err
			}
			if wasCreated {
				created++
			} else {
				updated++
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	for _, observation := range observations {
		if err := decodeGEOObservationCitationURLs(observation); err != nil {
			return 0, 0, err
		}
	}
	return created, updated, nil
}

func upsertGEOObservation(db *gorm.DB, observation *GEOObservation, now int64) (bool, error) {
	var existing GEOObservation
	err := db.Where(
		"batch_id = ? AND prompt_id = ? AND platform = ? AND surface = ? AND run = ?",
		observation.BatchID,
		observation.PromptID,
		observation.Platform,
		observation.Surface,
		observation.Run,
	).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		observation.CreatedAt = now
		observation.UpdatedAt = now
		observation.UpdatedBy = observation.CreatedBy
		return true, db.Create(observation).Error
	}
	if err != nil {
		return false, err
	}

	updates := map[string]interface{}{
		"baseline_version":     observation.BaselineVersion,
		"prompt_text":          observation.PromptText,
		"intent":               observation.Intent,
		"freshness":            observation.Freshness,
		"answer_slug":          observation.AnswerSlug,
		"price_check_required": observation.PriceCheckRequired,
		"captured_at":          observation.CapturedAt,
		"model_name":           observation.ModelName,
		"search_status":        observation.SearchStatus,
		"citation_status":      observation.CitationStatus,
		"absorption_level":     observation.AbsorptionLevel,
		"brand_status":         observation.BrandStatus,
		"recommendation_rank":  observation.RecommendationRank,
		"price_status":         observation.PriceStatus,
		"answer_text":          observation.AnswerText,
		"citation_urls_text":   observation.CitationURLsText,
		"citation_count":       observation.CitationCount,
		"evidence_url":         observation.EvidenceURL,
		"capture_source":       observation.CaptureSource,
		"notes":                observation.Notes,
		"updated_by":           observation.CreatedBy,
		"updated_at":           now,
	}
	if err := db.Model(&GEOObservation{}).Where("id = ?", existing.Id).Updates(updates).Error; err != nil {
		return false, err
	}
	observation.Id = existing.Id
	observation.CreatedAt = existing.CreatedAt
	observation.UpdatedAt = now
	observation.UpdatedBy = observation.CreatedBy
	observation.CreatedBy = existing.CreatedBy
	return false, nil
}

func ListGEOObservations(filter GEOObservationListFilter) ([]GEOObservation, int64, error) {
	query := DB.Model(&GEOObservation{})
	if filter.StartTimestamp > 0 {
		query = query.Where("captured_at >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		query = query.Where("captured_at <= ?", filter.EndTimestamp)
	}
	if value := strings.TrimSpace(filter.BatchID); value != "" {
		query = query.Where("batch_id = ?", value)
	}
	if value := strings.TrimSpace(filter.Platform); value != "" {
		query = query.Where("platform = ?", value)
	}
	if value := strings.TrimSpace(filter.Surface); value != "" {
		query = query.Where("surface = ?", value)
	}
	if value := strings.TrimSpace(filter.PromptID); value != "" {
		query = query.Where("prompt_id = ?", value)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	items := make([]GEOObservation, 0, limit)
	if err := query.Order("captured_at DESC").Order("id DESC").Offset(offset).Limit(limit).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	for index := range items {
		if err := decodeGEOObservationCitationURLs(&items[index]); err != nil {
			return nil, 0, err
		}
	}
	return items, total, nil
}

func GetGEOObservation(id int) (GEOObservation, error) {
	if id <= 0 {
		return GEOObservation{}, errors.New("invalid id")
	}
	var observation GEOObservation
	if err := DB.First(&observation, id).Error; err != nil {
		return GEOObservation{}, err
	}
	return observation, decodeGEOObservationCitationURLs(&observation)
}

func DeleteGEOObservation(id int) error {
	if id <= 0 {
		return errors.New("invalid id")
	}
	return DB.Delete(&GEOObservation{}, id).Error
}

func decodeGEOObservationCitationURLs(observation *GEOObservation) error {
	observation.CitationURLs = []string{}
	if strings.TrimSpace(observation.CitationURLsText) == "" {
		return nil
	}
	if err := common.UnmarshalJsonStr(observation.CitationURLsText, &observation.CitationURLs); err != nil {
		return fmt.Errorf("decode citation_urls: %w", err)
	}
	return nil
}
