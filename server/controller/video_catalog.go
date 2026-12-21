package controller

import (
	"errors"
	"net/http"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

func GetVideoCatalog(c *gin.Context) {
	stored, storage, err := model.GetStoredVideoCatalog()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	rows := ratio_setting.EffectiveVideoCatalog()
	for id, spec := range stored {
		rows[id] = spec
	}
	if stored == nil {
		stored = map[string]ratio_setting.VideoModelSpec{}
	}
	common.ApiSuccess(c, gin.H{"models": rows, "stored_models": stored, "version": ratio_setting.VideoCatalogVersion(), "storage_version": storage, "templates": map[string]ratio_setting.VideoModelSpec{"grok": ratio_setting.VideoTemplate("grok"), "grok-edit": ratio_setting.VideoTemplate("grok-edit"), "seedance": ratio_setting.VideoTemplate("seedance"), ratio_setting.PayloadTokenHubKling: ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubKling), ratio_setting.PayloadTokenHubPrevis: ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubPrevis), ratio_setting.PayloadFalH3: ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3), ratio_setting.PayloadHiggsfieldMagi2: ratio_setting.VideoTemplate(ratio_setting.PayloadHiggsfieldMagi2), ratio_setting.PayloadSandAIMagi2: ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2), ratio_setting.PayloadKlingV4: ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4), "kling-v4-flash": ratio_setting.KlingV4FlashTemplate(), "kling-v4-5-preview": ratio_setting.KlingV45PreviewTemplate(), "pixverse-v7": ratio_setting.PixVerseV7Template(), "wand-vega-video-1.5-lite": ratio_setting.WandVegaVideo15LiteTemplate()}})
}
func SaveVideoCatalog(c *gin.Context) {
	var request struct {
		Models         map[string]ratio_setting.VideoModelSpec `json:"models"`
		StorageVersion string                                  `json:"storage_version"`
		Version        string                                  `json:"version"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiError(c, err)
		return
	}

	raw, err := common.Marshal(request.Models)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if _, err = ratio_setting.ParseVideoCatalog(string(raw)); err != nil {
		common.ApiError(c, err)
		return
	}
	if err = model.SaveVideoCatalogOption(request.StorageVersion, string(raw)); err != nil {
		if errors.Is(err, model.ErrVideoCatalogChanged) {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": err.Error()})
			return
		}
		common.ApiError(c, err)
		return
	}
	GetVideoCatalog(c)
}

// This is a discovery read: never repairs groups, grants models, or changes keys.
// Channel status and source-group policy are checked as well as ability rows.
func availableVideoModels(group string, limits map[string]bool, limited bool) ([]ratio_setting.VideoModelSpec, error) {
	return videoModelsForGroupWithPolicy(group, limits, limited, true, false)
}

func videoModelsForGroup(group string, limits map[string]bool, limited, availableOnly bool) ([]ratio_setting.VideoModelSpec, error) {
	return videoModelsForGroupWithPolicy(group, limits, limited, availableOnly, false)
}

// Permission policy is based on configured routes, not transient channel health.
// Both views use the same catalog/protocol/group gates; only discovery filters
// disabled channels and abilities. Removing a configured route still revokes it.
func videoModelsForGroupWithPolicy(group string, limits map[string]bool, limited, availableOnly, externalAPIOnly bool) ([]ratio_setting.VideoModelSpec, error) {
	rows := []ratio_setting.VideoModelSpec{}
	if group == "global" || group == "auto" || group == "" {
		return rows, nil
	}
	if externalAPIOnly && operation_setting.IsExternalAPIDisabled() {
		return rows, nil
	}
	var abilities []model.Ability
	query := model.DB.Where(videoGroupColumn()+" = ?", group)
	if availableOnly {
		query = query.Where("enabled = ?", true)
	}
	if err := query.Find(&abilities).Error; err != nil {
		return nil, err
	}
	catalog := ratio_setting.EffectiveVideoCatalog()
	seen := map[string]bool{}
	for _, ability := range abilities {
		s, ok := catalog[ability.Model]
		if !ok || seen[s.ID] || (limited && !limits[s.ID]) {
			continue
		}
		ch, err := model.GetChannelById(ability.ChannelId, true)
		if err != nil {
			continue
		}
		if externalAPIOnly && ch.GetSetting().IsExternalAPIDisabled() {
			continue
		}
		wandAllowed := ratio_setting.VideoCatalogApplies(group, s) &&
			relaycommon.WandVideoChannelEligible(group, s.ID, ch.Type, ch.Key, ch.GetModelMapping())
		if (availableOnly && ch.Status != common.ChannelStatusEnabled) || !ratio_setting.WorkBuddyRouteAllowsChannel(group, s.ID, ch.GetGroups()) || (!wandAllowed && !ratio_setting.VideoCatalogAllowsChannel(group, s.ID, ch.Type)) {
			continue
		}
		if !wandAllowed && s.Payload == "seedance" && ((s.Pricing.Mode == "tokens" && ch.Type != constant.ChannelTypeDoubaoVideo) || (s.Pricing.Mode == "combined_seconds" && ch.Type != constant.ChannelTypeOpenAI)) {
			continue
		}
		if (s.Payload == "grok" || s.Payload == "grok-edit") && ch.Type != constant.ChannelTypeGrokBuild {
			continue
		}
		if len(s.Pricing.Rates) == 0 {
			continue
		}
		seen[s.ID] = true
		rows = append(rows, s)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows, nil
}
func videoGroupColumn() string {
	if common.UsingPostgreSQL {
		return `"group"`
	}
	return "`group`"
}
func ListVideoModels(c *gin.Context) {
	group := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
	if group == "" {
		group, _ = model.GetUserGroup(c.GetInt("id"), false)
	}
	limited := common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled)
	limits := map[string]bool{}
	if value, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit); ok {
		limits, _ = value.(map[string]bool)
	}
	rows, err := videoModelsForGroupWithPolicy(group, limits, limited, true, service.IsExternalAPIKeyContext(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if excluded := common.GetContextKeyStringSlice(c, constant.ContextKeyTeamExcludedModels); len(excluded) > 0 {
		filtered := make([]ratio_setting.VideoModelSpec, 0, len(rows))
		for _, row := range rows {
			if !model.TeamModelExcluded(excluded, row.ID) {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{"models": rows, "version": ratio_setting.VideoCatalogVersion(), "currency": "CNY"})
}
