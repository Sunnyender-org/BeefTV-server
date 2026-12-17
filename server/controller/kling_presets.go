package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const (
	klingPresetsElementsPath = "/v1/general/advanced-presets-elements"
	klingPresetsVoicesPath   = "/v1/general/presets-voices"
	klingPresetsMaxRespBytes = 4 << 20
	klingPresetsTimeout      = 15 * time.Second
)

// ListKlingPresetElements returns Kling official preset elements
// (owned_by == "kling") for authenticated tokens with Kling 4.0 access.
func ListKlingPresetElements(c *gin.Context) {
	handleKlingPresetList(c, "elements")
}

// ListKlingPresetVoices returns Kling official preset voices
// (owned_by == "kling") for authenticated tokens with Kling 4.0 access.
func ListKlingPresetVoices(c *gin.Context) {
	handleKlingPresetList(c, "voices")
}

func handleKlingPresetList(c *gin.Context, kind string) {
	pageNum, pageSize, err := parseKlingPresetPagination(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"message": err.Error(), "type": "invalid_request_error"}})
		return
	}
	ch, key, err := resolveAuthorizedKlingPresetChannel(c, kind)
	if err != nil {
		if errors.Is(err, errKlingPresetExternalAPIBlocked) {
			c.JSON(http.StatusForbidden, gin.H{"error": gin.H{
				"message": service.ExternalAPIBlockedMessage(c, service.ExternalAPIGloballyBlocked(c)),
				"type":    string(types.ErrorCodeAccessDenied),
				"code":    string(types.ErrorCodeAccessDenied),
			}})
			return
		}
		status := http.StatusForbidden
		if errors.Is(err, errKlingPresetChannelUnavailable) {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": gin.H{"message": err.Error(), "type": "invalid_request_error"}})
		return
	}

	base := strings.TrimRight(strings.TrimSpace(ch.GetBaseURL()), "/")
	if base == "" {
		base = constant.ChannelBaseURLs[constant.ChannelTypeKlingV4]
	}
	upstreamPath := klingPresetsElementsPath
	if kind == "voices" {
		upstreamPath = klingPresetsVoicesPath
	}
	uri := fmt.Sprintf("%s%s?pageNum=%d&pageSize=%d", base, upstreamPath, pageNum, pageSize)

	reqCtx, cancel := context.WithTimeout(c.Request.Context(), klingPresetsTimeout)
	defer cancel()
	client, err := service.GetHttpClientWithProxy(ch.GetSetting().Proxy)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": "Kling preset service is temporarily unavailable", "type": "api_error"}})
		return
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, uri, nil)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": "failed to construct Kling preset request", "type": "api_error"}})
		return
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(key))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": "failed to query Kling official presets", "type": "api_error"}})
		return
	}
	defer service.CloseResponseBodyGracefully(resp)

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, klingPresetsMaxRespBytes+1))
	if readErr != nil || len(body) > klingPresetsMaxRespBytes {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": "invalid Kling preset response", "type": "api_error"}})
		return
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": gin.H{"message": "Kling preset query rate limited, please retry shortly", "type": "rate_limit_error"}})
		return
	}
	if resp.StatusCode != http.StatusOK {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": fmt.Sprintf("Kling preset query failed (HTTP %d)", resp.StatusCode), "type": "api_error"}})
		return
	}

	if kind == "voices" {
		items, parseErr := extractOfficialKlingPresetVoices(body)
		if parseErr != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": parseErr.Error(), "type": "api_error"}})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"object":    "list",
			"page_num":  pageNum,
			"page_size": pageSize,
			"data":      items,
		})
		return
	}

	items, parseErr := extractOfficialKlingPresetElements(body)
	if parseErr != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": parseErr.Error(), "type": "api_error"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"object":    "list",
		"page_num":  pageNum,
		"page_size": pageSize,
		"data":      items,
	})
}

var errKlingPresetChannelUnavailable = errors.New("no enabled Kling 4.0 channel is available for this account")
var errKlingPresetExternalAPIBlocked = errors.New("external API access is disabled for Kling 4.0 channels")

func parseKlingPresetPagination(c *gin.Context) (int, int, error) {
	pageNum := 1
	pageSize := 30
	if raw := strings.TrimSpace(c.Query("pageNum")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 1000 {
			return 0, 0, errors.New("pageNum must be an integer between 1 and 1000")
		}
		pageNum = v
	}
	if raw := strings.TrimSpace(c.Query("pageSize")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 500 {
			return 0, 0, errors.New("pageSize must be an integer between 1 and 500")
		}
		pageSize = v
	}
	return pageNum, pageSize, nil
}

func resolveAuthorizedKlingPresetChannel(c *gin.Context, kind string) (*model.Channel, string, error) {
	eligibleModels := []string{constant.KlingV4VideoModel, constant.KlingV4FlashVideoModel, constant.KlingImage40Model}
	if kind == "voices" {
		eligibleModels = []string{constant.KlingV4VideoModel}
	}

	if common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		rawLimit, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
		limitMap, _ := rawLimit.(map[string]bool)
		if !ok || len(limitMap) == 0 {
			return nil, "", errors.New("token does not allow Kling 4.0 models")
		}
		filtered := make([]string, 0, len(eligibleModels))
		for _, m := range eligibleModels {
			if limitMap[m] {
				filtered = append(filtered, m)
			}
		}
		if len(filtered) == 0 {
			return nil, "", errors.New("token does not allow Kling 4.0 models")
		}
		eligibleModels = filtered
	}

	if excluded := common.GetContextKeyStringSlice(c, constant.ContextKeyTeamExcludedModels); len(excluded) > 0 {
		filtered := make([]string, 0, len(eligibleModels))
		for _, m := range eligibleModels {
			if !model.TeamModelExcluded(excluded, m) {
				filtered = append(filtered, m)
			}
		}
		if len(filtered) == 0 {
			return nil, "", model.ErrBeefTVTeamModelExcluded
		}
		eligibleModels = filtered
	}

	if service.ExternalAPIGloballyBlocked(c) {
		return nil, "", errKlingPresetExternalAPIBlocked
	}

	groups := resolveKlingPresetGroups(c, eligibleModels)
	if len(groups) == 0 || model.DB == nil {
		return nil, "", errKlingPresetChannelUnavailable
	}

	seenChannels := map[int]bool{}
	sawRestrictedChannel := false
	for _, group := range groups {
		for _, m := range eligibleModels {
			abilities, err := model.GetEnabledAbilitiesWithChannels(group, m)
			if err != nil {
				continue
			}
			for _, ab := range abilities {
				if ab.ChannelType != constant.ChannelTypeKlingV4 || seenChannels[ab.ChannelId] {
					continue
				}
				seenChannels[ab.ChannelId] = true
				ch := &model.Channel{}
				if err := model.DB.WithContext(c.Request.Context()).First(ch, ab.ChannelId).Error; err != nil {
					continue
				}
				if ch.Type != constant.ChannelTypeKlingV4 || ch.Status != common.ChannelStatusEnabled {
					continue
				}
				if ch.CooldownUntil > common.GetTimestamp() {
					continue
				}
				if !service.ChannelAllowsCaller(c, ch) {
					sawRestrictedChannel = true
					continue
				}
				if key := firstEnabledChannelKey(ch); key != "" {
					return ch, key, nil
				}
			}
		}
	}
	if sawRestrictedChannel {
		return nil, "", errKlingPresetExternalAPIBlocked
	}
	return nil, "", errKlingPresetChannelUnavailable
}

func resolveKlingPresetGroups(c *gin.Context, models []string) []string {
	var groups []string
	appendUnique := func(g string) {
		g = strings.TrimSpace(g)
		if g == "" || common.StringsContains(groups, g) {
			return
		}
		groups = append(groups, g)
	}
	if c.GetString("token_site_scope") == model.WalletMarketEnterprise || middleware.GetSiteContext(c).Market == service.SiteMarketEnterprise {
		for _, m := range models {
			if g, ok := ratio_setting.EnterprisePricedModelSourceGroup(m); ok && ratio_setting.ContainsGroupRatio(g) {
				appendUnique(g)
			}
		}
		return groups
	}

	userGroup := strings.TrimSpace(c.GetString("group"))
	if userGroup == "" {
		userGroup = strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	}
	tokenGroup := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyTokenGroup))
	if tokenGroup == "auto" {
		for _, g := range service.GetUserAutoGroup(userGroup) {
			appendUnique(g)
		}
		return groups
	}
	if tokenGroup != "" {
		appendUnique(tokenGroup)
		return groups
	}
	appendUnique(userGroup)
	return groups
}

func firstEnabledChannelKey(ch *model.Channel) string {
	if ch == nil {
		return ""
	}
	statusList := ch.ChannelInfo.MultiKeyStatusList
	for idx, rawKey := range ch.GetKeys() {
		k := strings.TrimSpace(rawKey)
		if k == "" {
			continue
		}
		if ch.ChannelInfo.IsMultiKey && statusList != nil {
			if st, exists := statusList[idx]; exists && st != common.ChannelStatusEnabled {
				continue
			}
		}
		return k
	}
	return ""
}

type klingPresetElement struct {
	ElementID          string          `json:"element_id"`
	ElementName        string          `json:"element_name,omitempty"`
	ElementDescription string          `json:"element_description,omitempty"`
	ReferenceType      string          `json:"reference_type,omitempty"`
	ElementImageList   json.RawMessage `json:"element_image_list,omitempty"`
	ElementVideoList   json.RawMessage `json:"element_video_list,omitempty"`
	ElementVoiceInfo   json.RawMessage `json:"element_voice_info,omitempty"`
	TagList            json.RawMessage `json:"tag_list,omitempty"`
	OwnedBy            string          `json:"owned_by"`
	Status             string          `json:"status,omitempty"`
}

type klingPresetVoice struct {
	VoiceID   string `json:"voice_id"`
	VoiceName string `json:"voice_name,omitempty"`
	TrialURL  string `json:"trial_url,omitempty"`
	OwnedBy   string `json:"owned_by"`
}

func extractOfficialKlingPresetElements(body []byte) ([]klingPresetElement, error) {
	var parsed struct {
		Code int `json:"code"`
		Data []struct {
			TaskResult struct {
				Elements []struct {
					ElementID          json.RawMessage `json:"element_id"`
					ElementName        string          `json:"element_name"`
					ElementDescription string          `json:"element_description"`
					ReferenceType      string          `json:"reference_type"`
					ElementImageList   json.RawMessage `json:"element_image_list"`
					ElementVideoList   json.RawMessage `json:"element_video_list"`
					ElementVoiceInfo   json.RawMessage `json:"element_voice_info"`
					TagList            json.RawMessage `json:"tag_list"`
					OwnedBy            string          `json:"owned_by"`
					Status             string          `json:"status"`
				} `json:"elements"`
			} `json:"task_result"`
		} `json:"data"`
	}
	if err := common.Unmarshal(body, &parsed); err != nil {
		return nil, errors.New("invalid Kling preset elements response")
	}
	if parsed.Code != 0 {
		return nil, fmt.Errorf("Kling preset elements query rejected (code %d)", parsed.Code)
	}
	out := make([]klingPresetElement, 0)
	for _, entry := range parsed.Data {
		for _, elem := range entry.TaskResult.Elements {
			// Defense-in-depth: strictly expose only official Kling library presets.
			if !strings.EqualFold(strings.TrimSpace(elem.OwnedBy), "kling") {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(elem.Status), "deleted") {
				continue
			}
			id := parseRawScalarID(elem.ElementID)
			if id == "" {
				continue
			}
			out = append(out, klingPresetElement{
				ElementID:          id,
				ElementName:        strings.TrimSpace(elem.ElementName),
				ElementDescription: strings.TrimSpace(elem.ElementDescription),
				ReferenceType:      strings.TrimSpace(elem.ReferenceType),
				ElementImageList:   elem.ElementImageList,
				ElementVideoList:   elem.ElementVideoList,
				ElementVoiceInfo:   elem.ElementVoiceInfo,
				TagList:            elem.TagList,
				OwnedBy:            "kling",
				Status:             strings.TrimSpace(elem.Status),
			})
		}
	}
	return out, nil
}

func extractOfficialKlingPresetVoices(body []byte) ([]klingPresetVoice, error) {
	var parsed struct {
		Code int `json:"code"`
		Data []struct {
			TaskResult struct {
				Voices []struct {
					VoiceID   json.RawMessage `json:"voice_id"`
					VoiceName string          `json:"voice_name"`
					TrialURL  string          `json:"trial_url"`
					OwnedBy   string          `json:"owned_by"`
				} `json:"voices"`
			} `json:"task_result"`
		} `json:"data"`
	}
	if err := common.Unmarshal(body, &parsed); err != nil {
		return nil, errors.New("invalid Kling preset voices response")
	}
	if parsed.Code != 0 {
		return nil, fmt.Errorf("Kling preset voices query rejected (code %d)", parsed.Code)
	}
	out := make([]klingPresetVoice, 0)
	for _, entry := range parsed.Data {
		for _, v := range entry.TaskResult.Voices {
			if !strings.EqualFold(strings.TrimSpace(v.OwnedBy), "kling") {
				continue
			}
			id := parseRawScalarID(v.VoiceID)
			if id == "" {
				continue
			}
			out = append(out, klingPresetVoice{
				VoiceID:   id,
				VoiceName: strings.TrimSpace(v.VoiceName),
				TrialURL:  strings.TrimSpace(v.TrialURL),
				OwnedBy:   "kling",
			})
		}
	}
	return out, nil
}

func parseRawScalarID(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if common.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var n json.Number
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&n); err == nil {
		trimmed := strings.TrimSpace(n.String())
		if trimmed != "" && !strings.ContainsAny(trimmed, ".eE-") {
			return trimmed
		}
	}
	return ""
}
