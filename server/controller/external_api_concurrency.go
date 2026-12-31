package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const maxExternalAPIUserOverridesList = 500

type externalAPIModelLimitPatch struct {
	Model         string `json:"model"`
	MaxConcurrent int    `json:"max_concurrent"`
	RequestRPM    int    `json:"request_rpm"`
}

func cloneExternalAPIModelLimitsMap(src map[string]operation_setting.ExternalAPIModelLimit) map[string]operation_setting.ExternalAPIModelLimit {
	out := make(map[string]operation_setting.ExternalAPIModelLimit, len(src))
	for k, v := range src {
		normKey, err := operation_setting.ValidateExternalAPIModelName(k)
		if err != nil || (v.MaxConcurrent <= 0 && v.RequestRPM <= 0) {
			continue
		}
		canon := service.CanonicalExternalAPIModelKey(normKey)
		if canon == "" {
			continue
		}
		// Prefer already-canonical key when both legacy compact and base exist.
		if _, exists := out[canon]; !exists || normKey == canon {
			out[canon] = v
		}
	}
	return out
}

func externalAPIModelLimitsEqual(a, b map[string]operation_setting.ExternalAPIModelLimit) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || va != vb {
			return false
		}
	}
	return true
}

func parseOptionalExternalAPIModelLimitsField(raw map[string]json.RawMessage, key string) (bool, map[string]operation_setting.ExternalAPIModelLimit, error) {
	fieldRaw, ok := raw[key]
	if !ok {
		return false, nil, nil
	}
	trimmed := strings.TrimSpace(string(fieldRaw))
	if trimmed == "null" {
		return true, map[string]operation_setting.ExternalAPIModelLimit{}, nil
	}
	parsed, err := operation_setting.ParseExternalAPIModelLimitsJSON(trimmed)
	if err != nil {
		return true, nil, err
	}
	canonical := make(map[string]operation_setting.ExternalAPIModelLimit, len(parsed))
	for k, v := range parsed {
		canon := service.CanonicalExternalAPIModelKey(k)
		if canon == "" {
			canon = k
		}
		if _, dup := canonical[canon]; dup {
			return true, nil, fmt.Errorf("duplicate canonical model key: %q", canon)
		}
		canonical[canon] = v
	}
	if len(canonical) > operation_setting.MaxExternalAPIModelLimitUserEntries {
		return true, nil, fmt.Errorf("external API model limits exceed maximum of %d entries", operation_setting.MaxExternalAPIModelLimitUserEntries)
	}
	return true, canonical, nil
}

func parseOptionalExternalAPIModelLimitPatchField(raw map[string]json.RawMessage, key string) (bool, externalAPIModelLimitPatch, error) {
	fieldRaw, ok := raw[key]
	if !ok {
		return false, externalAPIModelLimitPatch{}, nil
	}
	trimmed := bytes.TrimSpace(fieldRaw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return true, externalAPIModelLimitPatch{}, errors.New("invalid_params")
	}
	var patch externalAPIModelLimitPatch
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&patch); err != nil {
		return true, externalAPIModelLimitPatch{}, errors.New("invalid_params")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return true, externalAPIModelLimitPatch{}, errors.New("invalid_params")
	}
	normModel, err := operation_setting.ValidateExternalAPIModelName(patch.Model)
	if err != nil {
		return true, externalAPIModelLimitPatch{}, err
	}
	normModel = service.CanonicalExternalAPIModelKey(normModel)
	if err := operation_setting.ValidateExternalAPIModelLimitValues(normModel, operation_setting.ExternalAPIModelLimit{
		MaxConcurrent: patch.MaxConcurrent,
		RequestRPM:    patch.RequestRPM,
	}); err != nil {
		return true, externalAPIModelLimitPatch{}, err
	}
	patch.Model = normModel
	return true, patch, nil
}

type externalAPIConcurrencyModelItem struct {
	Model                      string `json:"model"`
	DisplayName                string `json:"display_name"`
	Category                   string `json:"category"`
	SelfHosted                 bool   `json:"self_hosted"`
	ExternalAPIBlocked         bool   `json:"external_api_blocked"`
	ChannelExternalAPIDisabled bool   `json:"channel_external_api_disabled"`
	MaxConcurrent              int    `json:"max_concurrent"`
	RequestRPM                 int    `json:"request_rpm"`
	EffectiveMaxConcurrent     int    `json:"effective_max_concurrent"`
	EffectiveRequestRPM        int    `json:"effective_request_rpm"`
	UserOverrideCount          int    `json:"user_override_count"`
}

type externalAPIConcurrencyUserOverride struct {
	ID                       int                                                `json:"id"`
	Username                 string                                             `json:"username"`
	DisplayName              string                                             `json:"display_name"`
	Email                    string                                             `json:"email"`
	Role                     int                                                `json:"role"`
	Group                    string                                             `json:"group"`
	Status                   int                                                `json:"status"`
	CanManage                bool                                               `json:"can_manage"`
	RelayMaxConcurrent       int                                                `json:"relay_max_concurrent"`
	ExternalAPIMaxConcurrent int                                                `json:"external_api_max_concurrent"`
	ExternalAPIImageIPM      int                                                `json:"external_api_image_ipm"`
	ExternalAPIRequestRPM    int                                                `json:"external_api_request_rpm"`
	ExternalAPIModelLimits   map[string]operation_setting.ExternalAPIModelLimit `json:"external_api_model_limits,omitempty"`
}

func isSelfHostedModelID(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	return strings.HasSuffix(lower, "-beeftv")
}

func classifyExternalAPIModelCategory(modelID string) string {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	switch {
	case service.IsSelfHostedQwen3TTSModel(lower) || strings.Contains(lower, "tts") || strings.Contains(lower, "audio") || strings.Contains(lower, "music") || strings.Contains(lower, "suno"):
		return "audio"
	case ratio_setting.IsAny3DModel(lower) || strings.Contains(lower, "tripo") || strings.Contains(lower, "hunyuan-3d") || strings.Contains(lower, "wand-previs") || strings.Contains(lower, "previs") || strings.Contains(lower, "-3d"):
		return "3d"
	case common.IsVideoOnlyModel(lower) || strings.Contains(lower, "video") || strings.Contains(lower, "seedance") || strings.Contains(lower, "kling") || strings.Contains(lower, "wan") || strings.Contains(lower, "sora") || strings.Contains(lower, "minimax-h3") || strings.Contains(lower, "flashvsr"):
		return "video"
	case common.IsImageGenerationModel(lower) || service.IsSelfHostedBiRefNetModel(lower) || strings.Contains(lower, "seedvr2") || strings.Contains(lower, "image") || strings.Contains(lower, "flux") || strings.Contains(lower, "midjourney") || strings.Contains(lower, "mj_"):
		return "image"
	case strings.Contains(lower, "web-search") || strings.Contains(lower, "web-fetch"):
		return "other"
	default:
		return "text"
	}
}

func resolveAdminModelDisplayName(modelID string, overrides map[string]model.EnterprisePricingDisplayOverride) string {
	key := strings.ToLower(strings.TrimSpace(modelID))
	if ov, ok := overrides[key]; ok && strings.TrimSpace(ov.DisplayName) != "" {
		return strings.TrimSpace(ov.DisplayName)
	}
	if label, ok := enterpriseModelDisplayNames[key]; ok {
		return label
	}
	switch key {
	case "minimax-h3-beeftv":
		return "MiniMax H3 自部署"
	case "qwen3-tts-beeftv":
		return "Qwen3 TTS 语音"
	case "moss-image-beeftv":
		return "MOSS Image"
	}
	return ""
}

func loadChannelExternalAPIModelState() map[string]bool {
	// Returns map[lowercaseModel] -> true when at least one enabled channel
	// serves the model AND every enabled channel for it blocks external API keys.
	result := map[string]bool{}
	if model.DB == nil {
		return result
	}
	var channels []model.Channel
	if err := model.DB.Select("id", "status", "models", "setting").
		Where("status = ?", common.ChannelStatusEnabled).
		Find(&channels).Error; err != nil {
		return result
	}
	hasEnabled := map[string]bool{}
	hasOpen := map[string]bool{}
	for i := range channels {
		ch := &channels[i]
		blocked := ch.GetSetting().IsExternalAPIDisabled()
		for _, m := range strings.Split(ch.Models, ",") {
			norm := service.CanonicalExternalAPIModelKey(m)
			if norm == "" {
				continue
			}
			hasEnabled[norm] = true
			if !blocked {
				hasOpen[norm] = true
			}
		}
	}
	for m := range hasEnabled {
		if !hasOpen[m] {
			result[m] = true
		}
	}
	return result
}

// GetExternalAPIConcurrency returns global external API controls/defaults,
// per-model concurrency & RPM config, and manageable users with custom overrides.
// Site-wide numeric defaults and global per-model rules are only returned to Root.
//
// GET /api/admin/external-api-concurrency
func GetExternalAPIConcurrency(c *gin.Context) {
	myRole := c.GetInt("role")
	isRoot := myRole >= common.RoleRootUser

	snap := operation_setting.GetTokenSettingSnapshot()
	globalDisabled := operation_setting.IsExternalAPIDisabled()
	globalMaxConc := 0
	globalIPM := 0
	globalRPM := 0
	globalModelLimits := map[string]operation_setting.ExternalAPIModelLimit{}
	if isRoot {
		globalMaxConc = operation_setting.GetExternalAPIMaxConcurrentPerUser()
		globalIPM = operation_setting.GetExternalAPIImageIPMPerUser()
		globalRPM = operation_setting.GetExternalAPIRequestRPMPerUser()
		globalModelLimits = cloneExternalAPIModelLimitsMap(operation_setting.GetExternalAPIModelLimits())
	}

	modelSet := map[string]struct{}{}
	addModel := func(raw string) {
		norm := service.CanonicalExternalAPIModelKey(raw)
		if norm == "" {
			return
		}
		modelSet[norm] = struct{}{}
	}
	if model.DB != nil {
		for _, m := range model.GetEnabledModels() {
			addModel(m)
		}
	}
	for m := range globalModelLimits {
		addModel(m)
	}

	userOverrideCounts := map[string]int{}
	userOverrides := make([]externalAPIConcurrencyUserOverride, 0)
	if model.DB != nil {
		var users []model.User
		// Query only rows whose setting JSON mentions external_api_, never selecting password/access_token.
		if err := model.DB.Select("id", "username", "display_name", "email", "role", "group", "status", "setting").
			Where("setting LIKE ?", "%external_api_%").
			Order("id asc").
			Limit(maxExternalAPIUserOverridesList).
			Find(&users).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		for i := range users {
			u := &users[i]
			canManage := canManageTargetRole(myRole, u.Role)
			if !isRoot && !canManage {
				continue
			}
			us := u.GetSetting()
			modelLimits := cloneExternalAPIModelLimitsMap(us.ExternalAPIModelLimits)
			hasGeneric := us.ExternalAPIMaxConcurrent > 0 || us.ExternalAPIImageIPM > 0 || us.ExternalAPIRequestRPM > 0
			if !hasGeneric && len(modelLimits) == 0 {
				continue
			}
			for m := range modelLimits {
				addModel(m)
				userOverrideCounts[m]++
			}
			userOverrides = append(userOverrides, externalAPIConcurrencyUserOverride{
				ID:                       u.Id,
				Username:                 u.Username,
				DisplayName:              u.DisplayName,
				Email:                    u.Email,
				Role:                     u.Role,
				Group:                    u.Group,
				Status:                   u.Status,
				CanManage:                canManage,
				RelayMaxConcurrent:       max(0, us.RelayMaxConcurrent),
				ExternalAPIMaxConcurrent: max(0, us.ExternalAPIMaxConcurrent),
				ExternalAPIImageIPM:      max(0, us.ExternalAPIImageIPM),
				ExternalAPIRequestRPM:    max(0, us.ExternalAPIRequestRPM),
				ExternalAPIModelLimits:   modelLimits,
			})
		}
	}

	displayOverrides := model.GetEnterprisePricingDisplayOverrides()
	channelBlocked := loadChannelExternalAPIModelState()

	models := make([]externalAPIConcurrencyModelItem, 0, len(modelSet))
	for m := range modelSet {
		cfg := globalModelLimits[m]
		effConc := 0
		effRPM := 0
		if isRoot {
			effConc = cfg.MaxConcurrent
			if effConc <= 0 {
				effConc = globalMaxConc
			}
			effRPM = cfg.RequestRPM
			if effRPM <= 0 {
				effRPM = globalRPM
			}
		}
		chBlocked := channelBlocked[m]
		models = append(models, externalAPIConcurrencyModelItem{
			Model:                      m,
			DisplayName:                resolveAdminModelDisplayName(m, displayOverrides),
			Category:                   classifyExternalAPIModelCategory(m),
			SelfHosted:                 isSelfHostedModelID(m),
			ExternalAPIBlocked:         globalDisabled || chBlocked,
			ChannelExternalAPIDisabled: chBlocked,
			MaxConcurrent:              cfg.MaxConcurrent,
			RequestRPM:                 cfg.RequestRPM,
			EffectiveMaxConcurrent:     effConc,
			EffectiveRequestRPM:        effRPM,
			UserOverrideCount:          userOverrideCounts[m],
		})
	}
	sort.Slice(models, func(i, j int) bool {
		// Self-hosted first, then customized, then alphabetical.
		if models[i].SelfHosted != models[j].SelfHosted {
			return models[i].SelfHosted
		}
		iCustom := models[i].MaxConcurrent > 0 || models[i].RequestRPM > 0
		jCustom := models[j].MaxConcurrent > 0 || models[j].RequestRPM > 0
		if iCustom != jCustom {
			return iCustom
		}
		return models[i].Model < models[j].Model
	})

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"global": gin.H{
				"external_api_disabled":          snap.ExternalAPIDisabled,
				"manual_token_creation_disabled": snap.ManualTokenCreationDisabled,
				"max_concurrent_per_user":        globalMaxConc,
				"image_ipm_per_user":             globalIPM,
				"request_rpm_per_user":           globalRPM,
				"can_edit_global_switches":       isRoot,
				"can_edit_global_limits":         isRoot,
				"can_edit_model_limits":          isRoot,
			},
			"models":         models,
			"user_overrides": userOverrides,
		},
	})
}

// UpsertExternalAPIModelLimit sets, updates, or clears (when both values are 0)
// a single model's global external API concurrency and RPM caps. Root only.
//
// PUT /api/admin/external-api-concurrency/models
func UpsertExternalAPIModelLimit(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"message": i18n.T(c, i18n.MsgUserNoPermissionHigherLevel),
		})
		return
	}
	var body externalAPIModelLimitPatch
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	normModel, err := operation_setting.ValidateExternalAPIModelName(body.Model)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	normModel = service.CanonicalExternalAPIModelKey(normModel)
	entry := operation_setting.ExternalAPIModelLimit{
		MaxConcurrent: body.MaxConcurrent,
		RequestRPM:    body.RequestRPM,
	}
	if err := operation_setting.ValidateExternalAPIModelLimitValues(normModel, entry); err != nil {
		common.ApiError(c, err)
		return
	}

	if _, err := model.MutateExternalAPIModelLimitsOption(func(current map[string]operation_setting.ExternalAPIModelLimit) (map[string]operation_setting.ExternalAPIModelLimit, error) {
		next := make(map[string]operation_setting.ExternalAPIModelLimit, len(current)+1)
		for k, v := range current {
			if service.CanonicalExternalAPIModelKey(k) == normModel {
				// Replace/remove legacy alias entries for the same canonical model.
				continue
			}
			next[k] = v
		}
		if entry.MaxConcurrent > 0 || entry.RequestRPM > 0 {
			if len(next) >= operation_setting.MaxExternalAPIModelLimitEntries {
				return nil, fmt.Errorf("external API model limits exceed maximum of %d entries", operation_setting.MaxExternalAPIModelLimitEntries)
			}
			next[normModel] = entry
		}
		return next, nil
	}); err != nil {
		common.ApiError(c, err)
		return
	}

	auditUserID := c.GetInt("id")
	logMsg := fmt.Sprintf("admin set global external_api_model_limit %s (max_concurrent=%d, request_rpm=%d)", normModel, entry.MaxConcurrent, entry.RequestRPM)
	if entry.MaxConcurrent == 0 && entry.RequestRPM == 0 {
		logMsg = fmt.Sprintf("admin cleared global external_api_model_limit %s", normModel)
	}
	if auditUserID > 0 {
		model.RecordLog(auditUserID, model.LogTypeManage, logMsg)
	}
	common.SysLog(logMsg)

	globalMaxConc := operation_setting.GetExternalAPIMaxConcurrentPerUser()
	globalRPM := operation_setting.GetExternalAPIRequestRPMPerUser()
	effConc := entry.MaxConcurrent
	if effConc <= 0 {
		effConc = globalMaxConc
	}
	effRPM := entry.RequestRPM
	if effRPM <= 0 {
		effRPM = globalRPM
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"model":                    normModel,
			"max_concurrent":           entry.MaxConcurrent,
			"request_rpm":              entry.RequestRPM,
			"effective_max_concurrent": effConc,
			"effective_request_rpm":    effRPM,
		},
	})
}
