package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelUpdateTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))

	previousDB := model.DB
	previousCacheEnabled := common.MemoryCacheEnabled
	model.DB = db
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.MemoryCacheEnabled = previousCacheEnabled
		_ = sqlDB.Close()
	})
	return db
}

func invokeUpdateChannel(t *testing.T, payload map[string]any) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/channel/", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	UpdateChannel(c)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return w.Code, resp
}

func TestUpdateChannelPartialUpdatesWithoutType(t *testing.T) {
	db := setupChannelUpdateTestDB(t)

	initialPriority := int64(10)
	initialWeight := uint(5)
	ch := &model.Channel{
		Name:     "Volcengine Seedream CN",
		Type:     constant.ChannelTypeVolcEngine,
		Key:      "ark-test-key",
		Status:   common.ChannelStatusEnabled,
		Models:   "dola-seedream-5-5-261028",
		Group:    "企业",
		Priority: &initialPriority,
		Weight:   &initialWeight,
	}
	require.NoError(t, ch.Insert())

	t.Run("disable without type", func(t *testing.T) {
		code, resp := invokeUpdateChannel(t, map[string]any{
			"id":     ch.Id,
			"status": common.ChannelStatusManuallyDisabled,
		})
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, true, resp["success"], "unexpected response: %v", resp)

		var fresh model.Channel
		require.NoError(t, db.First(&fresh, ch.Id).Error)
		assert.Equal(t, constant.ChannelTypeVolcEngine, fresh.Type)
		assert.Equal(t, common.ChannelStatusManuallyDisabled, fresh.Status)

		var ability model.Ability
		require.NoError(t, db.Where("channel_id = ?", ch.Id).First(&ability).Error)
		assert.False(t, ability.Enabled)
	})

	t.Run("update priority to zero without type", func(t *testing.T) {
		code, resp := invokeUpdateChannel(t, map[string]any{
			"id":       ch.Id,
			"priority": 0,
		})
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, true, resp["success"], "unexpected response: %v", resp)

		var fresh model.Channel
		require.NoError(t, db.First(&fresh, ch.Id).Error)
		assert.Equal(t, constant.ChannelTypeVolcEngine, fresh.Type)
		assert.Equal(t, int64(0), fresh.GetPriority())

		var ability model.Ability
		require.NoError(t, db.Where("channel_id = ?", ch.Id).First(&ability).Error)
		require.NotNil(t, ability.Priority)
		assert.Equal(t, int64(0), *ability.Priority)
	})

	t.Run("update weight to zero without type", func(t *testing.T) {
		code, resp := invokeUpdateChannel(t, map[string]any{
			"id":     ch.Id,
			"weight": 0,
		})
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, true, resp["success"], "unexpected response: %v", resp)

		var fresh model.Channel
		require.NoError(t, db.First(&fresh, ch.Id).Error)
		assert.Equal(t, constant.ChannelTypeVolcEngine, fresh.Type)
		assert.Equal(t, 0, fresh.GetWeight())

		var ability model.Ability
		require.NoError(t, db.Where("channel_id = ?", ch.Id).First(&ability).Error)
		assert.Equal(t, uint(0), ability.Weight)
	})

	t.Run("re-enable without type", func(t *testing.T) {
		code, resp := invokeUpdateChannel(t, map[string]any{
			"id":     ch.Id,
			"status": common.ChannelStatusEnabled,
		})
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, true, resp["success"], "unexpected response: %v", resp)

		var fresh model.Channel
		require.NoError(t, db.First(&fresh, ch.Id).Error)
		assert.Equal(t, common.ChannelStatusEnabled, fresh.Status)

		var ability model.Ability
		require.NoError(t, db.Where("channel_id = ?", ch.Id).First(&ability).Error)
		assert.True(t, ability.Enabled)
	})
}

func TestUpdateChannelPartialDisableVertexAIWithoutTypeOrOther(t *testing.T) {
	db := setupChannelUpdateTestDB(t)

	ch := &model.Channel{
		Name:   "VertexAI Test",
		Type:   constant.ChannelTypeVertexAi,
		Key:    "vertex-key",
		Other:  `{"default":"us-central1"}`,
		Status: common.ChannelStatusEnabled,
		Models: "gemini-2.5-pro",
		Group:  "default",
	}
	require.NoError(t, ch.Insert())

	code, resp := invokeUpdateChannel(t, map[string]any{
		"id":     ch.Id,
		"status": common.ChannelStatusManuallyDisabled,
	})
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, true, resp["success"], "unexpected response: %v", resp)

	var fresh model.Channel
	require.NoError(t, db.First(&fresh, ch.Id).Error)
	assert.Equal(t, constant.ChannelTypeVertexAi, fresh.Type)
	assert.Equal(t, `{"default":"us-central1"}`, fresh.Other)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, fresh.Status)
}

func TestUpdateChannelPartialLegacyUnsupportedChannel(t *testing.T) {
	db := setupChannelUpdateTestDB(t)

	legacy := &model.Channel{
		Name:   "Legacy Kiro",
		Type:   constant.ChannelTypeKiro,
		Key:    "legacy-key",
		Status: common.ChannelStatusManuallyDisabled,
		Models: "claude-opus-4-6",
		Group:  "企业",
	}
	require.NoError(t, db.Create(legacy).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "企业",
		Model:     "claude-opus-4-6",
		ChannelId: legacy.Id,
		Enabled:   true,
	}).Error)

	t.Run("partial enable is rejected", func(t *testing.T) {
		code, resp := invokeUpdateChannel(t, map[string]any{
			"id":     legacy.Id,
			"status": common.ChannelStatusEnabled,
		})
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, false, resp["success"])
		assert.Contains(t, resp["message"], "不支持的渠道类型")

		var fresh model.Channel
		require.NoError(t, db.First(&fresh, legacy.Id).Error)
		assert.Equal(t, common.ChannelStatusManuallyDisabled, fresh.Status)
	})

	t.Run("partial disable succeeds and purges stale abilities", func(t *testing.T) {
		code, resp := invokeUpdateChannel(t, map[string]any{
			"id":     legacy.Id,
			"status": common.ChannelStatusManuallyDisabled,
		})
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, true, resp["success"], "unexpected response: %v", resp)

		var count int64
		require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", legacy.Id).Count(&count).Error)
		assert.Equal(t, int64(0), count)
	})
}

func TestUpdateChannelRejectsExplicitUnsupportedType(t *testing.T) {
	db := setupChannelUpdateTestDB(t)

	ch := &model.Channel{
		Name:   "Volcengine Seedream CN",
		Type:   constant.ChannelTypeVolcEngine,
		Key:    "ark-test-key",
		Status: common.ChannelStatusEnabled,
		Models: "dola-seedream-5-5-261028",
		Group:  "企业",
	}
	require.NoError(t, ch.Insert())

	for _, badType := range []int{constant.ChannelTypeKiro, -1} {
		code, resp := invokeUpdateChannel(t, map[string]any{
			"id":   ch.Id,
			"type": badType,
		})
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, false, resp["success"])
		assert.Contains(t, resp["message"], "不支持的渠道类型")
	}

	var fresh model.Channel
	require.NoError(t, db.First(&fresh, ch.Id).Error)
	assert.Equal(t, constant.ChannelTypeVolcEngine, fresh.Type)
}

func TestValidateChannelAddStillRequiresSupportedType(t *testing.T) {
	for _, badType := range []int{0, constant.ChannelTypeKiro, -1} {
		err := validateChannel(&model.Channel{
			Type: badType,
			Key:  "test-key",
		}, true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "不支持的渠道类型")
	}

	err := validateChannel(&model.Channel{
		Type: constant.ChannelTypeVolcEngine,
		Key:  "test-key",
	}, true)
	require.NoError(t, err)
}
