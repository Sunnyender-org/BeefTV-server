// 用于迁移检测的旧键，该文件下个版本会删除

package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// MigrateConsoleSetting 迁移旧的控制台相关配置到 console_setting.*
func MigrateConsoleSetting(c *gin.Context) {
	// 读取全部 option
	opts, err := model.AllOption()
	if err != nil {
		common.SysError("failed to get all options: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "获取配置失败，请稍后重试"})
		return
	}
	// 建立 map
	valMap := map[string]string{}
	for _, o := range opts {
		valMap[o.Key] = o.Value
	}

	// 处理 APIInfo
	if v := valMap["ApiInfo"]; v != "" {
		var arr []map[string]interface{}
		if err := common.Unmarshal([]byte(v), &arr); err == nil {
			if len(arr) > 50 {
				arr = arr[:50]
			}
			bytes, err := common.Marshal(arr)
			if err != nil {
				migrateConsoleSettingError(c, "marshal api info", err)
				return
			}
			if err := model.UpdateOption("console_setting.api_info", string(bytes)); err != nil {
				migrateConsoleSettingError(c, "update api info", err)
				return
			}
		}
		if err := model.UpdateOption("ApiInfo", ""); err != nil {
			migrateConsoleSettingError(c, "clear legacy api info", err)
			return
		}
	}
	// Announcements 直接搬
	if v := valMap["Announcements"]; v != "" {
		if err := model.UpdateOption("console_setting.announcements", v); err != nil {
			migrateConsoleSettingError(c, "update announcements", err)
			return
		}
		if err := model.UpdateOption("Announcements", ""); err != nil {
			migrateConsoleSettingError(c, "clear legacy announcements", err)
			return
		}
	}
	// FAQ 转换
	if v := valMap["FAQ"]; v != "" {
		var arr []map[string]interface{}
		if err := common.Unmarshal([]byte(v), &arr); err == nil {
			out := []map[string]interface{}{}
			for _, item := range arr {
				q, _ := item["question"].(string)
				if q == "" {
					q, _ = item["title"].(string)
				}
				a, _ := item["answer"].(string)
				if a == "" {
					a, _ = item["content"].(string)
				}
				if q != "" && a != "" {
					out = append(out, map[string]interface{}{"question": q, "answer": a})
				}
			}
			if len(out) > 50 {
				out = out[:50]
			}
			bytes, err := common.Marshal(out)
			if err != nil {
				migrateConsoleSettingError(c, "marshal faq", err)
				return
			}
			if err := model.UpdateOption("console_setting.faq", string(bytes)); err != nil {
				migrateConsoleSettingError(c, "update faq", err)
				return
			}
		}
		if err := model.UpdateOption("FAQ", ""); err != nil {
			migrateConsoleSettingError(c, "clear legacy faq", err)
			return
		}
	}
	// Uptime Kuma 迁移到新的 groups 结构（console_setting.uptime_kuma_groups）
	url := valMap["UptimeKumaUrl"]
	slug := valMap["UptimeKumaSlug"]
	if url != "" && slug != "" {
		// 仅当同时存在 URL 与 Slug 时才进行迁移
		groups := []map[string]interface{}{
			{
				"id":           1,
				"categoryName": "old",
				"url":          url,
				"slug":         slug,
				"description":  "",
			},
		}
		bytes, err := common.Marshal(groups)
		if err != nil {
			migrateConsoleSettingError(c, "marshal uptime kuma groups", err)
			return
		}
		if err := model.UpdateOption("console_setting.uptime_kuma_groups", string(bytes)); err != nil {
			migrateConsoleSettingError(c, "update uptime kuma groups", err)
			return
		}
	}
	// 清空旧键内容
	if url != "" {
		if err := model.UpdateOption("UptimeKumaUrl", ""); err != nil {
			migrateConsoleSettingError(c, "clear legacy uptime kuma url", err)
			return
		}
	}
	if slug != "" {
		if err := model.UpdateOption("UptimeKumaSlug", ""); err != nil {
			migrateConsoleSettingError(c, "clear legacy uptime kuma slug", err)
			return
		}
	}

	// 删除旧键记录
	oldKeys := []string{"ApiInfo", "Announcements", "FAQ", "UptimeKumaUrl", "UptimeKumaSlug"}
	if err := model.DB.Where("key IN ?", oldKeys).Delete(&model.Option{}).Error; err != nil {
		migrateConsoleSettingError(c, "delete legacy options", err)
		return
	}

	// 重新加载 OptionMap
	model.InitOptionMap()
	common.SysLog("console setting migrated")
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "migrated"})
}

func migrateConsoleSettingError(c *gin.Context, step string, err error) {
	common.SysError("console setting migration failed at " + step + ": " + err.Error())
	c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "迁移配置失败，请稍后重试"})
}
