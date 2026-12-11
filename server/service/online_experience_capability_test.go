package service_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOnlineExperienceCapabilitiesUseServerSideEligibility(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	const userID = 42
	require.NoError(t, db.Create(&model.User{
		Id:       userID,
		Username: "online-capability-user",
		Password: "password",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "member",
	}).Error)

	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:           1,
		ChannelType:  constant.ChannelTypeOpenAI,
		Model:        "image-openai-declared",
		Group:        "member",
		Ability:      true,
		Status:       common.ChannelStatusEnabled,
		Declarations: []string{" generate ", "unknown", "generate"},
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          2,
		ChannelType: constant.ChannelTypeOpenAI,
		Model:       "image-openai-undeclared",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          3,
		ChannelType: constant.ChannelTypeChatGPTWeb,
		Model:       "gpt-image-58-default",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:           4,
		ChannelType:  constant.ChannelTypeChatGPTWeb,
		Model:        "dall-e-58-declared",
		Group:        "member",
		Ability:      true,
		Status:       common.ChannelStatusEnabled,
		Declarations: []string{"edit"},
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          5,
		ChannelType: constant.ChannelTypeGptImage,
		Model:       "gpt-image-2",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:               6,
		ChannelType:      constant.ChannelTypeGptImage,
		Model:            "type59-killed-alias",
		Group:            "member",
		Ability:          true,
		Status:           common.ChannelStatusEnabled,
		ModelMapping:     `{"type59-killed-alias":"gpt-image-2"}`,
		GptImageDisabled: true,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          7,
		ChannelType: constant.ChannelTypeChatGPTWeb,
		Model:       "gpt-image-disabled-ability",
		Group:       "member",
		Ability:     false,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:            8,
		ChannelType:   constant.ChannelTypeChatGPTWeb,
		Model:         "gpt-image-cooling-down",
		Group:         "member",
		Ability:       true,
		Status:        common.ChannelStatusEnabled,
		CooldownUntil: common.GetTimestamp() + 3600,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          9,
		ChannelType: constant.ChannelTypeChatGPTWeb,
		Model:       "gpt-image-disabled-channel",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusManuallyDisabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          10,
		ChannelType: constant.ChannelTypeChatGPTWeb,
		Model:       "gpt-image-foreign-group",
		Group:       "staff-only",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:           11,
		ChannelType:  constant.ChannelTypeChatGPTWeb,
		Model:        "gpt-image-invalid-declaration",
		Group:        "member",
		Ability:      true,
		Status:       common.ChannelStatusEnabled,
		Declarations: []string{"not-an-operation"},
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:                12,
		ChannelType:       constant.ChannelTypeChatGPTWeb,
		Model:             "gpt-image-explicit-empty",
		Group:             "member",
		Ability:           true,
		Status:            common.ChannelStatusEnabled,
		DeclareOperations: true,
		Declarations:      []string{},
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          13,
		ChannelType: constant.ChannelTypeOpenAI,
		Model:       "gpt-image-2-firefly",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:                14,
		ChannelType:       constant.ChannelTypeOpenAI,
		Model:             "nano-banana-2",
		Group:             "member",
		Ability:           true,
		Status:            common.ChannelStatusEnabled,
		DeclareOperations: true,
		Declarations:      []string{"generate", "edit"},
	})

	capabilities, err := service.ResolveOnlineExperienceCapabilities(userID)

	require.NoError(t, err)
	require.Equal(t, []dto.OnlineExperienceCapability{
		{Model: "dall-e-58-declared", Group: "member", Operations: []string{"edit"}, MaxReferenceImages: common.GetPointer(4)},
		{Model: "gpt-image-2", Group: "member", Operations: []string{"generate", "edit"}, MaxReferenceImages: common.GetPointer(16)},
		{Model: "gpt-image-2-firefly", Group: "member", Operations: []string{"generate", "edit"}, MaxReferenceImages: common.GetPointer(16)},
		{Model: "gpt-image-58-default", Group: "member", Operations: []string{"generate", "edit"}, MaxReferenceImages: common.GetPointer(4)},
		{Model: "image-openai-declared", Group: "member", Operations: []string{"generate"}, MaxReferenceImages: common.GetPointer(1)},
		{Model: "nano-banana-2", Group: "member", Operations: []string{"generate", "edit"}, MaxReferenceImages: common.GetPointer(1)},
	}, capabilities)
}

func TestOnlineExperienceCapabilitiesPreserveGroupAndResolveModelMapping(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"member":"member","member-extra":"extra"}`))
	const userID = 77
	require.NoError(t, db.Create(&model.User{
		Id:       userID,
		Username: "online-mapping-user",
		Password: "password",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "member",
	}).Error)

	seeds := []onlineExperienceChannelSeed{
		{
			ID: 101, ChannelType: constant.ChannelTypeOpenAI, Model: "shared-image-alias", Group: "member",
			Ability: true, Status: common.ChannelStatusEnabled, Declarations: []string{"generate"},
		},
		{
			ID: 102, ChannelType: constant.ChannelTypeOpenAI, Model: "shared-image-alias", Group: "member-extra",
			Ability: true, Status: common.ChannelStatusEnabled, Declarations: []string{"edit"},
		},
		{
			ID: 103, ChannelType: constant.ChannelTypeChatGPTWeb, Model: "friendly-image-alias", Group: "member",
			Ability: true, Status: common.ChannelStatusEnabled,
			ModelMapping: `{"friendly-image-alias":"gpt-image-2"}`,
		},
		{
			ID: 104, ChannelType: constant.ChannelTypeGptImage, Model: "type59-friendly", Group: "member",
			Ability: true, Status: common.ChannelStatusEnabled,
			ModelMapping: `{"type59-friendly":"gpt-image-2"}`,
		},
		{
			ID: 105, ChannelType: constant.ChannelTypeChatGPTWeb, Model: "invalid-image-alias", Group: "member",
			Ability: true, Status: common.ChannelStatusEnabled,
			ModelMapping: `{"invalid-image-alias":"gpt-5"}`,
		},
		{
			ID: 106, ChannelType: constant.ChannelTypeChatGPTWeb, Model: "gpt-image-invalid-json", Group: "member",
			Ability: true, Status: common.ChannelStatusEnabled, ModelMapping: `{`,
		},
		{
			ID: 107, ChannelType: constant.ChannelTypeChatGPTWeb, Model: "cycle-a", Group: "member",
			Ability: true, Status: common.ChannelStatusEnabled,
			ModelMapping: `{"cycle-a":"cycle-b","cycle-b":"cycle-a"}`,
		},
		{
			ID: 108, ChannelType: constant.ChannelTypeGptImage, Model: "type59-unsupported", Group: "member",
			Ability: true, Status: common.ChannelStatusEnabled,
			ModelMapping: `{"type59-unsupported":"dall-e-3"}`,
		},
	}
	for _, seed := range seeds {
		seedOnlineExperienceChannel(t, db, seed)
	}

	capabilities, err := service.ResolveOnlineExperienceCapabilities(userID)

	require.NoError(t, err)
	require.Equal(t, []dto.OnlineExperienceCapability{
		{Model: "friendly-image-alias", Group: "member", Operations: []string{"generate", "edit"}, MaxReferenceImages: common.GetPointer(4)},
		{Model: "shared-image-alias", Group: "member", Operations: []string{"generate"}, MaxReferenceImages: common.GetPointer(1)},
		{Model: "shared-image-alias", Group: "member-extra", Operations: []string{"edit"}, MaxReferenceImages: common.GetPointer(1)},
		{Model: "type59-friendly", Group: "member", Operations: []string{"generate", "edit"}, MaxReferenceImages: common.GetPointer(16)},
	}, capabilities)
}

func TestOnlineExperienceCapabilitiesRejectUnknownUser(t *testing.T) {
	setupOnlineExperienceCapabilityDB(t)

	capabilities, err := service.ResolveOnlineExperienceCapabilities(999999)

	require.Error(t, err)
	require.Empty(t, capabilities)
}

func TestOnlineExperienceCapabilitiesAdminCanUseConfiguredInternalGroups(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	const userID = 78
	require.NoError(t, db.Create(&model.User{
		Id:       userID,
		Username: "online-admin-capability-user",
		Password: "password",
		Role:     common.RoleAdminUser,
		Status:   common.UserStatusEnabled,
		Group:    "member",
	}).Error)

	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:           109,
		ChannelType:  constant.ChannelTypeOpenAI,
		Model:        "internal-image-model",
		Group:        "vip",
		Ability:      true,
		Status:       common.ChannelStatusEnabled,
		Declarations: []string{"generate", "edit"},
	})

	capabilities, err := service.ResolveOnlineExperienceCapabilities(userID)

	require.NoError(t, err)
	require.Equal(t, []dto.OnlineExperienceCapability{
		{Model: "internal-image-model", Group: "vip", Operations: []string{"generate", "edit"}, MaxReferenceImages: common.GetPointer(1)},
	}, capabilities)
}

func TestOnlineExperienceTaskCapabilitySelectionCannotBroadenServerTruth(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"member":"member","member-extra":"extra"}`))
	const userID = 91
	require.NoError(t, db.Create(&model.User{
		Id:       userID,
		Username: "online-submit-capability-user",
		Password: "password",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "member",
	}).Error)

	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID: 201, ChannelType: constant.ChannelTypeChatGPTWeb, Model: "shared-submit-model", Group: "member",
		Ability: true, Status: common.ChannelStatusEnabled, Declarations: []string{"generate"},
		ModelMapping: `{"shared-submit-model":"gpt-image-2"}`,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID: 202, ChannelType: constant.ChannelTypeChatGPTWeb, Model: "shared-submit-model", Group: "member-extra",
		Ability: true, Status: common.ChannelStatusEnabled, Declarations: []string{"edit"},
		ModelMapping: `{"shared-submit-model":"gpt-image-2"}`,
	})

	group, err := service.ResolveOnlineExperienceTaskGroup(userID, "shared-submit-model", "", "generate")
	require.NoError(t, err)
	require.Equal(t, "member", group)

	group, err = service.ResolveOnlineExperienceTaskGroup(userID, "shared-submit-model", "member-extra", "edit")
	require.NoError(t, err)
	require.Equal(t, "member-extra", group)

	_, err = service.ResolveOnlineExperienceTaskGroup(userID, "shared-submit-model", "member-extra", "generate")
	require.ErrorIs(t, err, service.ErrOnlineExperienceCapabilityUnavailable)

	_, err = service.ResolveOnlineExperienceTaskGroup(userID, "shared-submit-model", "staff-only", "edit")
	require.ErrorIs(t, err, service.ErrOnlineExperienceCapabilityUnavailable)
}

func TestOnlineExperienceCapabilitiesPublishVideoModelsSeparately(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	const userID = 88
	require.NoError(t, db.Create(&model.User{
		Id:       userID,
		Username: "online-video-capability-user",
		Password: "password",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "member",
	}).Error)

	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })
	require.NoError(t, ratio_setting.UpdateVideoCatalog(onlineExperienceVideoCatalogJSON(t)))

	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          301,
		ChannelType: constant.ChannelTypeGptImage,
		Model:       "gpt-image-2",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          302,
		ChannelType: constant.ChannelTypeOpenAI,
		Model:       "online-ws-video",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          303,
		ChannelType: constant.ChannelTypeDoubaoVideo,
		Model:       "online-ws-token-video",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          304,
		ChannelType: constant.ChannelTypeGrokBuild,
		Model:       "online-ws-grok-edit",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          305,
		ChannelType: constant.ChannelTypeOpenAI,
		Model:       "online-ws-required-image",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID:          306,
		ChannelType: constant.ChannelTypeGrokBuild,
		Model:       "online-ws-video",
		Group:       "member",
		Ability:     true,
		Status:      common.ChannelStatusEnabled,
	})

	capabilities, err := service.ResolveOnlineExperienceCapabilities(userID)
	require.NoError(t, err)
	byModel := map[string]dto.OnlineExperienceCapability{}
	for _, capability := range capabilities {
		byModel[capability.Model] = capability
	}
	require.Equal(t, []string{"generate", "edit"}, byModel["gpt-image-2"].Operations)
	require.Empty(t, byModel["gpt-image-2"].Seconds)
	require.Empty(t, byModel["gpt-image-2"].Resolutions)
	require.Equal(t, []string{"image2video"}, byModel["online-ws-required-image"].Operations)
	require.Equal(t, []string{"text2video", "image2video"}, byModel["online-ws-token-video"].Operations)
	require.Equal(t, []string{"text2video", "image2video"}, byModel["online-ws-video"].Operations)
	require.NotContains(t, byModel["gpt-image-2"].Operations, "text2video")
	require.NotContains(t, byModel["online-ws-video"].Operations, "generate")
	require.Equal(t, []int{4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}, byModel["online-ws-video"].Seconds)
	require.Equal(t, []string{"720p", "1080p"}, byModel["online-ws-video"].Resolutions)
	require.Equal(t, []string{"16:9", "9:16", "1:1", "4:3", "3:4"}, byModel["online-ws-video"].Ratios)
	require.NotNil(t, byModel["online-ws-video"].DefaultSeconds)
	require.Equal(t, 4, *byModel["online-ws-video"].DefaultSeconds)
	require.NotNil(t, byModel["online-ws-video"].DefaultResolution)
	require.Equal(t, "720p", *byModel["online-ws-video"].DefaultResolution)
	require.NotNil(t, byModel["online-ws-video"].DefaultRatio)
	require.Equal(t, "16:9", *byModel["online-ws-video"].DefaultRatio)
	require.NotNil(t, byModel["online-ws-video"].MaxReferenceImages)
	require.Equal(t, 9, *byModel["online-ws-video"].MaxReferenceImages)
	require.NotNil(t, byModel["online-ws-required-image"].MaxReferenceImages)
	require.Equal(t, 2, *byModel["online-ws-required-image"].MaxReferenceImages)
	require.Equal(t, byModel["online-ws-video"].Seconds, byModel["online-ws-token-video"].Seconds)
}

func onlineExperienceVideoCatalogJSON(t *testing.T) string {
	t.Helper()
	seconds := ratio_setting.VideoTemplate("seedance")
	s := seconds
	s.ID = "online-ws-video"
	s.Label = "在线视频"
	s.SourceGroup = "member"
	s.Pricing = ratio_setting.VideoPricing{
		Mode:                "combined_seconds",
		MinReferenceSeconds: 4,
		Rates:               map[string]ratio_setting.VideoRate{"720p": {Output: 0.02, Input: 0.01}, "1080p": {Output: 0.04, Input: 0.02}},
	}

	token := ratio_setting.VideoTemplate("seedance")
	token.ID = "online-ws-token-video"
	token.Label = "Token 视频"
	token.SourceGroup = "member"
	token.Pricing = ratio_setting.VideoPricing{
		Mode:           "tokens",
		ReferenceImage: 0,
		Rates:          map[string]ratio_setting.VideoRate{"720p": {Output: 0.02, Input: 0.01}, "1080p": {Output: 0.04, Input: 0.02}},
	}

	required := ratio_setting.VideoTemplate("seedance")
	required.ID = "online-ws-required-image"
	required.Label = "图生视频"
	required.SourceGroup = "member"
	required.Images.Min = 1
	required.Images.Max = 2
	required.Pricing = ratio_setting.VideoPricing{
		Mode:                "combined_seconds",
		MinReferenceSeconds: 4,
		Rates:               map[string]ratio_setting.VideoRate{"720p": {Output: 0.02, Input: 0.01}, "1080p": {Output: 0.04, Input: 0.02}},
	}

	edit := ratio_setting.VideoTemplate("grok-edit")
	edit.ID = "online-ws-grok-edit"
	edit.Label = "编辑"
	edit.SourceGroup = "member"
	edit.Pricing.Rates = map[string]ratio_setting.VideoRate{"720p": {Output: 1, Input: 0.5}}

	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{
		s.ID:        s,
		token.ID:    token,
		required.ID: required,
		edit.ID:     edit,
	})
	require.NoError(t, err)
	return string(raw)
}

type onlineExperienceChannelSeed struct {
	ID                int
	ChannelType       int
	Model             string
	Group             string
	Ability           bool
	Status            int
	CooldownUntil     int64
	Declarations      []string
	DeclareOperations bool
	ModelMapping      string
	GptImageDisabled  bool
}

func setupOnlineExperienceCapabilityDB(t *testing.T) *gorm.DB {
	t.Helper()

	previousDB := model.DB
	previousUsingSQLite := common.UsingSQLite
	previousUsingMySQL := common.UsingMySQL
	previousUsingPostgreSQL := common.UsingPostgreSQL
	previousRedisEnabled := common.RedisEnabled
	previousMemoryCacheEnabled := common.MemoryCacheEnabled
	previousGroups := setting.UserUsableGroups2JSONString()

	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"member":"member"}`))

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Ability{}))

	t.Cleanup(func() {
		model.DB = previousDB
		common.UsingSQLite = previousUsingSQLite
		common.UsingMySQL = previousUsingMySQL
		common.UsingPostgreSQL = previousUsingPostgreSQL
		common.RedisEnabled = previousRedisEnabled
		common.MemoryCacheEnabled = previousMemoryCacheEnabled
		_ = setting.UpdateUserUsableGroupsByJSONString(previousGroups)
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	return db
}

func seedOnlineExperienceChannel(t *testing.T, db *gorm.DB, seed onlineExperienceChannelSeed) {
	t.Helper()
	channel := &model.Channel{
		Id:            seed.ID,
		Type:          seed.ChannelType,
		Key:           "test-key",
		Name:          seed.Model,
		Status:        seed.Status,
		Models:        seed.Model,
		Group:         seed.Group,
		CooldownUntil: seed.CooldownUntil,
	}
	if seed.ModelMapping != "" {
		channel.ModelMapping = common.GetPointer(seed.ModelMapping)
	}
	operations := append([]string(nil), seed.Declarations...)
	if seed.DeclareOperations {
		operations = append([]string{}, seed.Declarations...)
	}
	channel.SetSetting(dto.ChannelSettings{
		OnlineImageOperations: operations,
		GptImageDisabled:      seed.GptImageDisabled,
	})
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     seed.Group,
		Model:     seed.Model,
		ChannelId: seed.ID,
		Enabled:   seed.Ability,
	}).Error)
}

func TestMixedImageChannelsAdvertiseTheHighestVerifiedLimit(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	require.NoError(t, db.Create(&model.User{Id: 42, Username: "mix", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "member"}).Error)
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID: 1, ChannelType: constant.ChannelTypeChatGPTWeb, Model: "gpt-image-2", Group: "member",
		Ability: true, Status: common.ChannelStatusEnabled,
	})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{
		ID: 2, ChannelType: constant.ChannelTypeGptImage, Model: "gpt-image-2", Group: "member",
		Ability: true, Status: common.ChannelStatusEnabled,
	})
	capabilities, err := service.ResolveOnlineExperienceCapabilities(42)
	require.NoError(t, err)
	require.Len(t, capabilities, 1)
	require.NotNil(t, capabilities[0].MaxReferenceImages)
	require.Equal(t, 16, *capabilities[0].MaxReferenceImages)
}

func TestOnlineImage25CatalogRespectsEnabledChannelAndExplicitOperations(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	require.NoError(t, db.Create(&model.User{Id: 42, Username: "image25-user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "member"}).Error)
	for i, name := range []string{"gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "gpt-image-2.5"} {
		seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: i + 1, ChannelType: constant.ChannelTypeOpenAI, Model: name, Group: "member", Ability: true, Status: common.ChannelStatusEnabled})
	}
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: 10, ChannelType: constant.ChannelTypeOpenAI, Model: "gpt-image-2.5-disabled", Group: "member", Ability: true, Status: common.ChannelStatusEnabled, DeclareOperations: true, Declarations: []string{}})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: 11, ChannelType: constant.ChannelTypeGptImage, Model: "gpt-image-2.5-sunburst-2026-09-08", Group: "member", Ability: true, Status: common.ChannelStatusEnabled})
	caps, err := service.ResolveOnlineExperienceCapabilities(42)
	require.NoError(t, err)
	require.Len(t, caps, 4)
	for _, cap := range caps {
		require.Contains(t, []string{"gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "gpt-image-2.5", "gpt-image-2.5-sunburst-2026-09-08"}, cap.Model)
		require.ElementsMatch(t, []string{"generate", "edit"}, cap.Operations)
		require.NotNil(t, cap.MaxReferenceImages)
		require.Equal(t, 16, *cap.MaxReferenceImages)
	}
}

func TestOnlineMiniDiscoveryQuoteAndPayloadWithoutStoredCatalog(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"seedance":"Seedance"}`))
	old := ratio_setting.VideoCatalogJSON()
	book := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(old))
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(book))
	})
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString("{}"))
	require.NoError(t, db.Create(&model.User{Id: 42, Username: "mini-user", Group: "seedance", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeDoubaoVideo} {
		seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: channelType, ChannelType: channelType, Model: ratio_setting.WhatsTokenSeedanceMiniModel, Group: "seedance", Ability: true, Status: common.ChannelStatusEnabled})
	}
	capabilities, err := service.ResolveOnlineMediaCapabilities(42, model.WalletMarketDomestic)
	require.NoError(t, err)
	require.Len(t, capabilities, 1)
	require.Equal(t, ratio_setting.WhatsTokenSeedanceMiniModel, capabilities[0].Model)
	require.Equal(t, []string{"480p", "720p"}, capabilities[0].Resolutions)
	request, spec, err := service.PrepareOnlineExperienceVideoQuoteRequest(42, dto.OnlineExperienceVideoQuoteRequest{Operation: constant.TaskActionText2Video, Model: ratio_setting.WhatsTokenSeedanceMiniModel, Seconds: common.GetPointer(4), Resolution: common.GetPointer("480p")}, model.WalletMarketDomestic)
	require.NoError(t, err)
	require.Equal(t, "seedance", *request.Group)
	body, err := service.BuildOnlineExperienceVideoUpstreamBody(context.Background(), 42, request, spec)
	require.NoError(t, err)
	require.Contains(t, string(body), `"seedance-2.0-mini"`)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", constant.ChannelTypeDoubaoVideo).Update("status", 2).Error)
	capabilities, err = service.ResolveOnlineMediaCapabilities(42, model.WalletMarketDomestic)
	require.NoError(t, err)
	require.Empty(t, capabilities, "OpenAI channel must not advertise token Mini")
}

func TestOnlineExperienceDiscoverSeedance25FlashOnlyOnEnterpriseVODChannel(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"企业":"企业","member":"member"}`))
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })

	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.Family, spec.SourceGroup = "seedance-2.5-flash", "Seedance 2.5 Flash", "seedance", "企业"
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"480p": {Output: 46, Input: 28}, "720p": {Output: 46, Input: 28}}}
	spec.Resolutions = []string{"720p", "480p"}
	spec.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 30, Default: 5, Auto: true}
	rawCatalog, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{"seedance-2.5-flash": spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(rawCatalog)))

	require.NoError(t, db.Create(&model.User{Id: 42, Username: "ent-user", Group: "企业", AffCode: "aff-ent-42", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 43, Username: "member-user", Group: "member", AffCode: "aff-mem-43", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)

	mapped := `{"seedance-2.5-flash":"vod/wand-vega-video/1.5-flash"}`
	// Non-vod TokenHub key with mapping must not advertise WAND video route.
	require.NoError(t, db.Create(&model.Channel{Id: 1, Type: constant.ChannelTypeTencent, Key: "sk-tokenhub", Name: "th", Status: common.ChannelStatusEnabled, Models: "seedance-2.5-flash", Group: "企业", ModelMapping: common.GetPointer(mapped)}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "seedance-2.5-flash", ChannelId: 1, Enabled: true}).Error)
	caps, err := service.ResolveOnlineExperienceCapabilities(42)
	require.NoError(t, err)
	require.Empty(t, caps)

	// Non-enterprise group with vod| key and mapping must not advertise WAND video route.
	require.NoError(t, db.Create(&model.Channel{Id: 2, Type: constant.ChannelTypeTencent, Key: "vod|1|a|b", Name: "vod-member", Status: common.ChannelStatusEnabled, Models: "seedance-2.5-flash", Group: "member", ModelMapping: common.GetPointer(mapped)}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "member", Model: "seedance-2.5-flash", ChannelId: 2, Enabled: true}).Error)
	caps, err = service.ResolveOnlineExperienceCapabilities(43)
	require.NoError(t, err)
	require.Empty(t, caps)

	// Enterprise Tencent vod| channel with valid mapping advertises seedance-2.5-flash video capabilities.
	require.NoError(t, db.Create(&model.Channel{Id: 3, Type: constant.ChannelTypeTencent, Key: "vod|1|a|b", Name: "vod-ent", Status: common.ChannelStatusEnabled, Models: "seedance-2.5-flash", Group: "企业", ModelMapping: common.GetPointer(mapped)}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "企业", Model: "seedance-2.5-flash", ChannelId: 3, Enabled: true}).Error)
	caps, err = service.ResolveOnlineExperienceCapabilities(42)
	require.NoError(t, err)
	require.Len(t, caps, 1)
	require.Equal(t, "seedance-2.5-flash", caps[0].Model)
	require.ElementsMatch(t, []string{constant.TaskActionText2Video, constant.TaskActionImage2Video}, caps[0].Operations)
}
