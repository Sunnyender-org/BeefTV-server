package controller

import (
	"net/http"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func wantsConsumerPublicGroups(c *gin.Context) bool {
	value := strings.TrimSpace(strings.ToLower(c.Query("consumer")))
	return value == "1" || value == "true"
}

func GetGroups(c *gin.Context) {
	groupNames := make([]string, 0)
	hasGlobalGroup := false
	for groupName := range ratio_setting.GetGroupRatioCopy() {
		groupNames = append(groupNames, groupName)
		if groupName == ratio_setting.GlobalUSDPricebookGroup {
			hasGlobalGroup = true
		}
	}
	// The global routing group is an internal control-plane capability. Older
	// installations can have a persisted GroupRatio option that predates the
	// global site, so expose it explicitly to the admin-only channel editor
	// without making it a user-selectable group.
	if !hasGlobalGroup {
		groupNames = append(groupNames, ratio_setting.GlobalUSDPricebookGroup)
	}
	sort.Strings(groupNames)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    groupNames,
	})
}

// GetUserGroups 返回当前用户在创建/编辑令牌时可绑定的分组列表。
//
// 普通用户：只能看到「用户可选」分组（user_usable_groups）+ 自身分组（fallback）。
// 管理员/Root：能看到全部分组（含未勾选「用户可选」的内部分组），desc 优先取
// 「用户可选」配置里写好的描述，没有就 fallback 到分组名。和后端 validateTokenGroup
// 的 admin bypass（controller/token.go:37）对齐——后端允许 admin 给令牌绑任何
// 分组，前端却因为这里只发 user_selectable 分组导致 UI 没法选，admin 在管理面也
// 用不上 vip / claude-4-7 这种受限分组。
func GetUserGroups(c *gin.Context) {
	usableGroups := make(map[string]map[string]interface{})
	userId := c.GetInt("id")
	userRole := c.GetInt("role")
	userGroup, _ := model.GetUserGroup(userId, false)

	if wantsConsumerPublicGroups(c) {
		writeConsumerEligibleUserGroups(c, userGroup)
		return
	}

	if userRole >= common.RoleAdminUser {
		// admin / root：列出全部 GroupRatio 配过的分组
		for groupName := range ratio_setting.GetGroupRatioCopy() {
			usableGroups[groupName] = map[string]interface{}{
				"ratio": service.GetUserGroupRatio(userGroup, groupName),
				"desc":  setting.GetUsableGroupDescription(groupName),
			}
		}
		// auto 是显式配置在「用户可选」表里才存在，靠 map membership 判断。
		// 不能用 GetUsableGroupDescription("auto") 是否非空来判，因为该 helper
		// 在 key 缺失时会 fallback 返回 group name，永远不会得到空字符串。
		if desc, ok := setting.GetUserUsableGroupsCopy()["auto"]; ok {
			usableGroups["auto"] = map[string]interface{}{
				"ratio": "自动",
				"desc":  desc,
			}
		}
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
			"data":    usableGroups,
		})
		return
	}

	// 普通用户：仍然按 user_usable_groups 过滤
	userUsableGroups := service.GetUserUsableGroups(userGroup)
	for groupName, _ := range ratio_setting.GetGroupRatioCopy() {
		if desc, ok := userUsableGroups[groupName]; ok {
			usableGroups[groupName] = map[string]interface{}{
				"ratio": service.GetUserGroupRatio(userGroup, groupName),
				"desc":  desc,
			}
		}
	}
	if _, ok := userUsableGroups["auto"]; ok {
		usableGroups["auto"] = map[string]interface{}{
			"ratio": "自动",
			"desc":  setting.GetUsableGroupDescription("auto"),
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    usableGroups,
	})
}

func writeConsumerEligibleUserGroups(c *gin.Context, userGroup string) {
	market := service.ResolveSiteContext(c.Request.Host).Market
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    service.ConsumerEligibleGroupPayload(userGroup, market),
	})
}
