package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

func TelegramBind(c *gin.Context) {
	if !common.TelegramOAuthEnabled {
		c.JSON(200, gin.H{
			"message": "管理员未开启通过 Telegram 登录以及注册",
			"success": false,
		})
		return
	}
	params := c.Request.URL.Query()
	if !checkTelegramAuthorization(params, common.TelegramBotToken) {
		c.JSON(200, gin.H{
			"message": "无效的请求",
			"success": false,
		})
		return
	}
	telegramId := params["id"][0]
	if model.IsTelegramIdAlreadyTaken(telegramId) {
		c.JSON(200, gin.H{
			"message": "该 Telegram 账户已被绑定",
			"success": false,
		})
		return
	}

	// Verified identity from UserAuth (cookie session or access token) rather
	// than an unchecked session type assertion.
	userId := c.GetInt("id")
	if userId <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "未登录",
		})
		return
	}
	// Narrow, claiming write: only telegram_id moves, and the value is reserved
	// through the same unique key every other identity writer uses. The previous
	// whole-row Update also rewrote email/wechat/github from a snapshot it had
	// read before the request, which could undo a concurrent bind.
	if err := model.BindUserTelegramId(userId, telegramId); err != nil {
		switch {
		case errors.Is(err, model.ErrTelegramAlreadyBound):
			c.JSON(200, gin.H{
				"message": "该 Telegram 账户已被绑定",
				"success": false,
			})
		case errors.Is(err, model.ErrBindTargetMissing):
			c.JSON(200, gin.H{
				"message": "用户已注销",
				"success": false,
			})
		default:
			c.JSON(200, gin.H{
				"message": err.Error(),
				"success": false,
			})
		}
		return
	}
	if err := model.RefreshUserCacheFields(userId); err != nil {
		common.SysLog("failed to refresh user cache after telegram bind: " + err.Error())
	}

	c.Redirect(302, "/console/personal")
}

func TelegramLogin(c *gin.Context) {
	if !common.TelegramOAuthEnabled {
		c.JSON(200, gin.H{
			"message": "管理员未开启通过 Telegram 登录以及注册",
			"success": false,
		})
		return
	}
	params := c.Request.URL.Query()
	if !checkTelegramAuthorization(params, common.TelegramBotToken) {
		c.JSON(200, gin.H{
			"message": "无效的请求",
			"success": false,
		})
		return
	}

	telegramId := params["id"][0]
	user := model.User{TelegramId: telegramId}
	if err := user.FillUserByTelegramId(); err != nil {
		c.JSON(200, gin.H{
			"message": err.Error(),
			"success": false,
		})
		return
	}
	setupLogin(&user, c)
}

func checkTelegramAuthorization(params map[string][]string, token string) bool {
	strs := []string{}
	var hash = ""
	for k, v := range params {
		if k == "hash" {
			hash = v[0]
			continue
		}
		strs = append(strs, k+"="+v[0])
	}
	sort.Strings(strs)
	var imploded = ""
	for _, s := range strs {
		if imploded != "" {
			imploded += "\n"
		}
		imploded += s
	}
	sha256hash := sha256.New()
	if _, err := io.WriteString(sha256hash, token); err != nil {
		return false
	}
	hmachash := hmac.New(sha256.New, sha256hash.Sum(nil))
	if _, err := io.WriteString(hmachash, imploded); err != nil {
		return false
	}
	ss := hex.EncodeToString(hmachash.Sum(nil))
	return hash == ss
}
