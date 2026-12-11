package service

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm/clause"
)

var ErrOnlineExperienceCapabilityUnavailable = errors.New("online experience capability unavailable")

type onlineExperienceAbilityChannel struct {
	model.Ability
	ChannelType         int     `gorm:"column:channel_type"`
	ChannelKey          string  `gorm:"column:channel_key"`
	ChannelSetting      *string `gorm:"column:channel_setting"`
	ChannelModelMapping *string `gorm:"column:channel_model_mapping"`
}

type onlineExperienceOperationSet struct {
	generate              bool
	edit                  bool
	text2video            bool
	image2video           bool
	maxReferenceImages    int
	hasMaxReferenceImages bool
}

type onlineExperienceCapabilityKey struct {
	model string
	group string
	kind  string
}

const (
	onlineExperienceCapabilityKindImage = "image"
	onlineExperienceCapabilityKindVideo = "video"
)

// ResolveOnlineExperienceCapabilities derives capability truth from the
// authenticated user ID and current DB state. Callers cannot supply a group,
// channel, or channel type to broaden the result.
func ResolveOnlineExperienceCapabilities(userID int) ([]dto.OnlineExperienceCapability, error) {
	if userID <= 0 {
		return []dto.OnlineExperienceCapability{}, fmt.Errorf("invalid online experience user")
	}
	if model.DB == nil {
		return []dto.OnlineExperienceCapability{}, fmt.Errorf("online experience database is unavailable")
	}

	user, err := model.GetUserById(userID, false)
	if err != nil {
		return []dto.OnlineExperienceCapability{}, fmt.Errorf("resolve online experience user: %w", err)
	}
	usableGroups := GetUserUsableGroups(user.Group)
	if user.Role >= common.RoleAdminUser {
		usableGroups = make(map[string]string)
		for groupName := range ratio_setting.GetGroupRatioCopy() {
			usableGroups[groupName] = groupName
		}
	}
	groupValues := make([]interface{}, 0, len(usableGroups))
	for groupName := range usableGroups {
		groupValues = append(groupValues, groupName)
	}
	if len(groupValues) == 0 {
		return []dto.OnlineExperienceCapability{}, nil
	}

	var rows []onlineExperienceAbilityChannel
	err = model.DB.Table("abilities").
		Select("abilities.*, channels.type AS channel_type, channels.key AS channel_key, channels.setting AS channel_setting, channels.model_mapping AS channel_model_mapping").
		Joins("JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities.enabled = ?", true).
		Where(clause.IN{
			Column: clause.Column{Table: "abilities", Name: "group"},
			Values: groupValues,
		}).
		Where("channels.status = ?", common.ChannelStatusEnabled).
		Where("channels.cooldown_until <= ?", common.GetTimestamp()).
		Scan(&rows).Error
	if err != nil {
		return []dto.OnlineExperienceCapability{}, fmt.Errorf("resolve online experience abilities: %w", err)
	}

	capabilityOperations := make(map[onlineExperienceCapabilityKey]onlineExperienceOperationSet)
	for _, row := range rows {
		if _, usable := usableGroups[row.Group]; !usable {
			continue
		}
		modelName := strings.TrimSpace(row.Model)
		if modelName == "" {
			continue
		}
		if dto.TencentImageFamily(modelName) != "" && row.ChannelType != constant.ChannelTypeTencent {
			continue
		}
		rawMapping := ""
		if row.ChannelModelMapping != nil {
			rawMapping = *row.ChannelModelMapping
		}
		wandVideoAllowed := relaycommon.WandVideoChannelEligible(row.Group, modelName, row.ChannelType, row.ChannelKey, rawMapping)
		if row.ChannelType == constant.ChannelTypeTencent && !wandVideoAllowed && dto.TencentImageFamily(modelName) == "" && constant.TencentImageFallbackModel(modelName) == "" {
			continue
		}

		channelSetting, ok := parseOnlineExperienceChannelSetting(row.ChannelId, row.ChannelSetting)
		if !ok {
			continue
		}
		finalModelName, err := resolveOnlineExperienceMappedModel(modelName, row.ChannelModelMapping)
		if err != nil {
			common.SysLog(fmt.Sprintf("skip online capability for channel %d: invalid model mapping", row.ChannelId))
			continue
		}
		if onlineImageModelSupportedByChannel(row.ChannelType, finalModelName) {
			operations := onlineImageOperationsForChannel(row.ChannelType, channelSetting, finalModelName)
			if len(operations) > 0 {
				capabilityKey := onlineExperienceCapabilityKey{model: modelName, group: row.Group, kind: onlineExperienceCapabilityKindImage}
				operationSet := capabilityOperations[capabilityKey]
				for _, operation := range operations {
					switch operation {
					case constant.GptImageActionGenerate:
						operationSet.generate = true
					case constant.GptImageActionEdit:
						operationSet.edit = true
					}
				}
				// Only edit-capable routes can consume reference images. A high-limit
				// generate-only channel must not inflate the advertised edit limit.
				if onlineExperienceOperationAllowed(constant.GptImageActionEdit, operations) {
					operationSet.maxReferenceImages, operationSet.hasMaxReferenceImages = mergeOnlineImageMaxReferenceImages(
						operationSet.maxReferenceImages,
						operationSet.hasMaxReferenceImages,
						onlineImageMaxReferenceImages(row.ChannelType, finalModelName),
					)
				}
				capabilityOperations[capabilityKey] = operationSet
			}
		}

		if spec, ok := ratio_setting.ResolveVideoCapability(modelName, row.Group); ok {
			if !wandVideoAllowed && !ratio_setting.VideoSpecAllowsChannel(spec, row.ChannelType) {
				continue
			}
			videoOperations := onlineExperienceVideoOperations(spec)
			if len(videoOperations) == 0 {
				continue
			}
			videoKey := onlineExperienceCapabilityKey{model: modelName, group: row.Group, kind: onlineExperienceCapabilityKindVideo}
			videoSet := capabilityOperations[videoKey]
			for _, operation := range videoOperations {
				switch operation {
				case constant.TaskActionText2Video:
					videoSet.text2video = true
				case constant.TaskActionImage2Video:
					videoSet.image2video = true
				}
			}
			capabilityOperations[videoKey] = videoSet
		}
	}

	capabilityKeys := make([]onlineExperienceCapabilityKey, 0, len(capabilityOperations))
	for capabilityKey := range capabilityOperations {
		capabilityKeys = append(capabilityKeys, capabilityKey)
	}
	sort.Slice(capabilityKeys, func(i, j int) bool {
		if capabilityKeys[i].model == capabilityKeys[j].model {
			if capabilityKeys[i].group == capabilityKeys[j].group {
				return capabilityKeys[i].kind < capabilityKeys[j].kind
			}
			return capabilityKeys[i].group < capabilityKeys[j].group
		}
		return capabilityKeys[i].model < capabilityKeys[j].model
	})

	capabilities := make([]dto.OnlineExperienceCapability, 0, len(capabilityKeys))
	for _, capabilityKey := range capabilityKeys {
		operationSet := capabilityOperations[capabilityKey]
		operations := make([]string, 0, 2)
		if capabilityKey.kind == onlineExperienceCapabilityKindVideo {
			if operationSet.text2video {
				operations = append(operations, constant.TaskActionText2Video)
			}
			if operationSet.image2video {
				operations = append(operations, constant.TaskActionImage2Video)
			}
		} else {
			if operationSet.generate {
				operations = append(operations, constant.GptImageActionGenerate)
			}
			if operationSet.edit {
				operations = append(operations, constant.GptImageActionEdit)
			}
		}
		if len(operations) == 0 {
			continue
		}
		capability := dto.OnlineExperienceCapability{
			Model:      capabilityKey.model,
			Group:      capabilityKey.group,
			Operations: operations,
		}
		if capabilityKey.kind == onlineExperienceCapabilityKindImage {
			value := operationSet.maxReferenceImages
			if !operationSet.hasMaxReferenceImages || value <= 0 {
				value = onlineImageMaxReferenceImagesConservative
			}
			capability.MaxReferenceImages = &value
		}
		if capabilityKey.kind == onlineExperienceCapabilityKindVideo {
			if spec, specErr := ResolveOnlineExperienceVideoSpec(capabilityKey.model, capabilityKey.group); specErr == nil {
				applyOnlineExperienceVideoCatalog(spec, &capability)
			}
		}
		capabilities = append(capabilities, capability)
	}
	return capabilities, nil
}

func applyOnlineExperienceVideoCatalog(spec ratio_setting.VideoModelSpec, capability *dto.OnlineExperienceCapability) {
	if capability == nil {
		return
	}
	capability.Seconds = onlineExperienceVideoSecondsOptions(spec)
	if len(spec.Resolutions) > 0 {
		capability.Resolutions = append([]string(nil), spec.Resolutions...)
	}
	if len(spec.Ratios) > 0 {
		capability.Ratios = append([]string(nil), spec.Ratios...)
		value := spec.Ratios[0]
		capability.DefaultRatio = &value
	}
	if spec.Seconds != nil && spec.Seconds.Default > 0 {
		value := spec.Seconds.Default
		capability.DefaultSeconds = &value
	}
	if resolution := spec.DefaultResolution(); resolution != "" {
		capability.DefaultResolution = &resolution
	}
	if spec.Images.Max > 0 {
		value := spec.Images.Max
		capability.MaxReferenceImages = &value
	}
}

func onlineExperienceVideoSecondsOptions(spec ratio_setting.VideoModelSpec) []int {
	if spec.Seconds == nil {
		return nil
	}
	min := spec.Seconds.Min
	max := spec.Seconds.Max
	if min < 1 || max < min {
		return nil
	}
	if max-min >= 30 {
		options := []int{min}
		if spec.Seconds.Default > min && spec.Seconds.Default < max {
			options = append(options, spec.Seconds.Default)
		}
		options = append(options, max)
		return options
	}
	options := make([]int, 0, max-min+1)
	for value := min; value <= max; value++ {
		options = append(options, value)
	}
	return options
}

// ResolveOnlineExperienceTaskGroup selects one exact server-published
// model/group/operation capability. A browser-provided group can narrow the
// choice but can never create an operation the server did not publish.
func ResolveOnlineExperienceTaskGroup(userID int, modelName string, requestedGroup string, operation string) (string, error) {
	modelName = strings.TrimSpace(modelName)
	requestedGroup = strings.TrimSpace(requestedGroup)
	operation = strings.ToLower(strings.TrimSpace(operation))
	capabilities, err := ResolveOnlineExperienceCapabilities(userID)
	if err != nil {
		return "", err
	}

	matches := make([]dto.OnlineExperienceCapability, 0, 2)
	for _, capability := range capabilities {
		if capability.Model != modelName {
			continue
		}
		if requestedGroup != "" && capability.Group != requestedGroup {
			continue
		}
		for _, supportedOperation := range capability.Operations {
			if supportedOperation == operation {
				matches = append(matches, capability)
				break
			}
		}
	}
	if len(matches) == 0 {
		return "", ErrOnlineExperienceCapabilityUnavailable
	}
	if requestedGroup != "" || len(matches) == 1 {
		return matches[0].Group, nil
	}

	// Prefer the authenticated user's own group when multiple server-owned
	// routing pools publish the same operation, then fall back to the already
	// deterministic capability order.
	userGroup, err := model.GetUserGroup(userID, false)
	if err != nil {
		return "", err
	}
	for _, capability := range matches {
		if capability.Group == userGroup {
			return capability.Group, nil
		}
	}
	return matches[0].Group, nil
}

// resolveOnlineExperienceMappedModel mirrors relay/helper.ModelMappedHelper's
// chain and cycle semantics without importing relay packages back into
// service. The returned name is the model the selected channel adaptor would
// actually receive.
func resolveOnlineExperienceMappedModel(originModel string, rawMapping *string) (string, error) {
	if rawMapping == nil || strings.TrimSpace(*rawMapping) == "" || strings.TrimSpace(*rawMapping) == "{}" {
		return originModel, nil
	}
	modelMapping := make(map[string]string)
	if err := common.Unmarshal([]byte(*rawMapping), &modelMapping); err != nil {
		return "", fmt.Errorf("unmarshal_model_mapping_failed")
	}

	currentModel := originModel
	visitedModels := map[string]bool{currentModel: true}
	for {
		mappedModel, exists := modelMapping[currentModel]
		if !exists || mappedModel == "" {
			return currentModel, nil
		}
		if visitedModels[mappedModel] {
			if mappedModel == currentModel {
				return currentModel, nil
			}
			return "", fmt.Errorf("model_mapping_contains_cycle")
		}
		visitedModels[mappedModel] = true
		currentModel = mappedModel
	}
}

func onlineImageModelSupportedByChannel(channelType int, finalModel string) bool {
	normalizedModel := strings.ToLower(strings.TrimSpace(finalModel))
	if normalizedModel == "" {
		return false
	}
	switch channelType {
	case constant.ChannelTypeOpenAI:
		return true
	case constant.ChannelTypeTencent:
		return strings.HasPrefix(normalizedModel, "vod/og/") || normalizedModel == "custom-model-og-v2" || normalizedModel == "custom-model-og-v2.5-f" || normalizedModel == "custom-model-og-v2.5-s" || normalizedModel == "custom-model-og-v2.6-f" || normalizedModel == "custom-model-og-v2.6-s"
	case constant.ChannelTypeChatGPTWeb:
		return strings.HasPrefix(normalizedModel, "gpt-image-") || strings.HasPrefix(normalizedModel, "dall-e-")
	case constant.ChannelTypeGptImage:
		return constant.IsGptImageToolModel(normalizedModel)
	default:
		return false
	}
}

func parseOnlineExperienceChannelSetting(channelID int, raw *string) (dto.ChannelSettings, bool) {
	channelSetting := dto.ChannelSettings{}
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return channelSetting, true
	}
	if err := common.Unmarshal([]byte(*raw), &channelSetting); err != nil {
		common.SysLog(fmt.Sprintf("skip online capability for channel %d: invalid channel setting", channelID))
		return dto.ChannelSettings{}, false
	}
	return channelSetting, true
}

func onlineImageOperationsForChannel(channelType int, channelSetting dto.ChannelSettings, finalModel string) []string {
	declared := normalizeOnlineImageOperations(channelSetting.OnlineImageOperations)
	hasDeclaration := channelSetting.OnlineImageOperations != nil
	switch channelType {
	case constant.ChannelTypeTencent:
		if !onlineImageModelSupportedByChannel(channelType, finalModel) {
			return nil
		}
		if hasDeclaration {
			return declared
		}
		return []string{constant.GptImageActionGenerate, constant.GptImageActionEdit}
	case constant.ChannelTypeOpenAI:
		if hasDeclaration {
			return declared
		}
		normalizedModel := strings.ToLower(strings.TrimSpace(finalModel))
		if normalizedModel == "gpt-image-2" || strings.HasPrefix(normalizedModel, "gpt-image-2-") || normalizedModel == "gpt-image-2.5" || strings.HasPrefix(normalizedModel, "gpt-image-2.5-") || normalizedModel == "gpt-image-2.6" || strings.HasPrefix(normalizedModel, "gpt-image-2.6-") {
			return []string{constant.GptImageActionGenerate, constant.GptImageActionEdit}
		}
		return nil
	case constant.ChannelTypeChatGPTWeb:
		if hasDeclaration {
			return declared
		}
		return []string{constant.GptImageActionGenerate, constant.GptImageActionEdit}
	case constant.ChannelTypeGptImage:
		if channelSetting.GptImageDisabled {
			return nil
		}
		if hasDeclaration {
			return declared
		}
		return []string{constant.GptImageActionGenerate, constant.GptImageActionEdit}
	default:
		return nil
	}
}

func normalizeOnlineImageOperations(values []string) []string {
	operationSet := onlineExperienceOperationSet{}
	for _, value := range values {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case constant.GptImageActionGenerate:
			operationSet.generate = true
		case constant.GptImageActionEdit:
			operationSet.edit = true
		}
	}
	operations := make([]string, 0, 2)
	if operationSet.generate {
		operations = append(operations, constant.GptImageActionGenerate)
	}
	if operationSet.edit {
		operations = append(operations, constant.GptImageActionEdit)
	}
	return operations
}

func onlineExperienceVideoOperations(spec ratio_setting.VideoModelSpec) []string {
	if spec.Payload == "grok-edit" || spec.InheritsSource {
		return nil
	}
	if spec.Images.Min > 0 {
		return []string{constant.TaskActionImage2Video}
	}
	operations := []string{constant.TaskActionText2Video}
	if spec.Images.Max > 0 {
		operations = append(operations, constant.TaskActionImage2Video)
	}
	return operations
}

// ResolveOnlineMediaCapabilities does not depend on the visual rollout. The
// separate enabled bit in the HTTP response retains the task safety gate.
func ResolveOnlineMediaCapabilities(userID int, walletMarket string) ([]dto.OnlineMediaCapability, error) {
	capabilities, err := ResolveOnlineExperienceCapabilities(userID)
	if err != nil {
		return nil, err
	}
	result := make([]dto.OnlineMediaCapability, 0, len(capabilities))
	groupImageCaps := map[string]map[string]*dto.ImageCapabilityConfig{}
	supportsAdaptiveImageSize := func(group, modelName string) bool {
		caps, ok := groupImageCaps[group]
		if !ok {
			if resolved, err := ResolveImageCatalogCapabilities([]string{group}); err == nil {
				caps = resolved
			}
			groupImageCaps[group] = caps
		}
		capCfg := caps[modelName]
		return capCfg != nil && slices.Contains(capCfg.Size.Values, "auto")
	}
	publicGroups := setting.GetUserUsableGroupsCopy()
	for _, capability := range capabilities {
		// Global API keys are pinned to the global pool. Keep the same boundary
		// here; VideoCatalogApplies owns whether any video route is valid there.
		if walletMarket == model.WalletMarketGlobal && capability.Group != GlobalUserGroup {
			continue
		}
		// Administrative access to a pool does not make it a consumer route.
		// Global keeps its existing market-pinned pool, independently of the
		// domestic public group selector. Existing user eligibility still applies.
		if walletMarket != model.WalletMarketGlobal {
			if _, visible := publicGroups[capability.Group]; !visible {
				continue
			}
		}
		item := dto.OnlineMediaCapability{OnlineExperienceCapability: capability, MediaType: "image"}
		for _, operation := range capability.Operations {
			if IsOnlineExperienceVideoOperation(operation) {
				item.MediaType = "video"
				break
			}
		}
		if item.MediaType == "image" {
			// These are durable online task constraints, not provider claims. There is
			// no canonical size/quality enumeration for operator-declared image aliases.
			item.ImageParameterPolicy = "optional_passthrough"
			item.MaxImages = common.GetPointer(1)
			if capability.Model == "gpt-image-2" {
				item.ImageQualities = []string{"low", "medium", "high"}
				item.DefaultImageQuality = "low"
			}
			if dto.TencentImageFamily(capability.Model) != "" {
				item.ImageParameterPolicy = "priced_tiers"
				item.ImageQualities = dto.TencentImageQualities(capability.Model)
				item.ImageSizes = []string{"1K", "2K", "4K"}
				if supportsAdaptiveImageSize(capability.Group, capability.Model) {
					item.ImageSizes = append(item.ImageSizes, "auto")
				}
				item.DefaultImageQuality = "medium"
				item.DefaultImageSize = "1K"
			}
			book := ratio_setting.PricebookIDForGroup(capability.Group)
			if walletMarket == model.WalletMarketEnterprise {
				book = ratio_setting.EnterpriseCNYPricebookID
			}
			if walletMarket == model.WalletMarketGlobal {
				book = ratio_setting.GlobalUSDPricebookID
			}
			if table := ratio_setting.ImagePrices(capability.Model, book); table != nil {
				item.ImageParameterPolicy = "priced_tiers"
				item.DefaultImageQuality, item.DefaultImageSize = table.DefaultQuality, table.DefaultSize
				item.ImageQualities = nil
				tierSet := map[string]bool{}
				for _, quality := range []string{"standard", "low", "medium", "high", "xhigh", "max"} {
					if len(table.Output[quality]) > 0 {
						item.ImageQualities = append(item.ImageQualities, quality)
						for tier := range table.Output[quality] {
							tierSet[tier] = true
						}
					}
				}
				if table.AutoQuality != "" {
					item.ImageQualities = append(item.ImageQualities, "auto")
				}
				item.ImageSizes = nil
				for _, tier := range []string{"1K", "2K", "4K"} {
					if tierSet[tier] {
						item.ImageSizes = append(item.ImageSizes, tier)
					}
				}
				if len(item.ImageSizes) == 0 {
					item.ImageSizes = []string{"1K", "2K", "4K"}
				}
				if supportsAdaptiveImageSize(capability.Group, capability.Model) && (tierSet["1K"] || len(tierSet) == 0) {
					item.ImageSizes = append(item.ImageSizes, "auto")
				}
			}
			if item.MaxReferenceImages == nil || *item.MaxReferenceImages <= 0 {
				item.MaxReferenceImages = common.GetPointer(onlineImageMaxReferenceImagesConservative)
			}
		}
		result = append(result, item)
	}
	// This order owns the default for both the composer and quote/submit.
	// Fall back through the configured public auto pools only when the model
	// is unavailable in the product default; never use administrator-only pools.
	autoGroups := setting.GetAutoGroups()
	rank := func(item dto.OnlineMediaCapability) int {
		if item.MediaType == "image" && item.Group == "gpt-pro" || item.MediaType == "video" && item.Group == "seedance" {
			return 0
		}
		for i, group := range autoGroups {
			if item.Group == group {
				return i + 1
			}
		}
		return len(autoGroups) + 1
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Model != result[j].Model {
			return result[i].Model < result[j].Model
		}
		if result[i].MediaType != result[j].MediaType {
			return result[i].MediaType < result[j].MediaType
		}
		if rank(result[i]) != rank(result[j]) {
			return rank(result[i]) < rank(result[j])
		}
		return result[i].Group < result[j].Group
	})
	return result, nil
}

// ResolveOnlineExperienceTaskGroupForMarket mirrors global API-key group
// pinning while retaining the existing authenticated capability eligibility.
// Wallet ownership remains the separately supplied, server-derived market.
func ResolveOnlineExperienceTaskGroupForMarket(userID int, modelName, requestedGroup, operation, walletMarket string) (string, error) {
	requestedGroup = strings.TrimSpace(requestedGroup)
	modelName = strings.TrimSpace(modelName)
	operation = strings.ToLower(strings.TrimSpace(operation))
	if walletMarket == model.WalletMarketGlobal {
		if requestedGroup != "" && requestedGroup != GlobalUserGroup {
			return "", ErrOnlineExperienceCapabilityUnavailable
		}
		requestedGroup = GlobalUserGroup
	}
	capabilities, err := ResolveOnlineMediaCapabilities(userID, walletMarket)
	if err != nil {
		return "", err
	}
	for _, capability := range capabilities {
		if capability.Model != modelName || requestedGroup != "" && capability.Group != requestedGroup {
			continue
		}
		for _, supported := range capability.Operations {
			if supported == operation {
				return capability.Group, nil
			}
		}
	}
	return "", ErrOnlineExperienceCapabilityUnavailable
}
