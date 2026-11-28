package controller

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type wechatLoginResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    string `json:"data"`
}

// getWeChatIdByCode is a seam: tests replace it to drive WeChatBind past the
// upstream code exchange and reach the handler's own identity check without
// contacting WeChat.
var getWeChatIdByCode = func(code string) (string, error) {
	return exchangeWeChatCodeForOpenId(code)
}

func exchangeWeChatCodeForOpenId(code string) (string, error) {
	if code == "" {
		return "", errors.New("无效的参数")
	}
	req, err := http.NewRequest("GET", fmt.Sprintf("%s/api/wechat/user?code=%s", common.WeChatServerAddress, url.QueryEscape(code)), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", common.WeChatServerToken)
	client := http.Client{
		Timeout: 5 * time.Second,
	}
	httpResponse, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer httpResponse.Body.Close()
	var res wechatLoginResponse
	err = common.DecodeJson(httpResponse.Body, &res)
	if err != nil {
		return "", err
	}
	if !res.Success {
		return "", errors.New(res.Message)
	}
	if res.Data == "" {
		return "", errors.New("验证码错误或已过期")
	}
	return res.Data, nil
}

func WeChatAuth(c *gin.Context) {
	if !common.WeChatAuthEnabled {
		c.JSON(http.StatusOK, gin.H{
			"message": "管理员未开启通过微信登录以及注册",
			"success": false,
		})
		return
	}
	code := c.Query("code")
	wechatId, err := getWeChatIdByCode(code)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"message": err.Error(),
			"success": false,
		})
		return
	}
	user := model.User{
		WeChatId: wechatId,
	}
	if model.IsWeChatIdAlreadyTaken(wechatId) {
		err := user.FillUserByWeChatId()
		if err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
		if user.Id == 0 {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "用户已注销",
			})
			return
		}
	} else {
		if common.RegisterEnabled {
			registerIP := c.ClientIP()
			// IP one-account-only gate — see comment in controller/user.go Register.
			if common.RegisterIPLimitEnabled {
				registerIPKey := common.NormalizeRegisterIPKey(registerIP)
				unlock := acquireRegisterIPLock(registerIPKey)
				defer unlock()
				ipUsed, err := model.IsRegisterIPAlreadyUsed(registerIP)
				if err != nil {
					c.JSON(http.StatusOK, gin.H{
						"success": false,
						"message": err.Error(),
					})
					return
				}
				if ipUsed {
					c.JSON(http.StatusOK, gin.H{
						"success": false,
						"message": "当前IP已注册过账号",
					})
					return
				}
			}
			user.Username = "wechat_" + strconv.Itoa(model.GetMaxUserId()+1)
			user.DisplayName = "WeChat User"
			user.Role = common.RoleCommonUser
			user.Status = common.UserStatusEnabled
			user.RegisterIp = registerIP
			registrationSite := service.ResolveSiteContext(c.Request.Host)
			user.RegistrationMarket = registrationSite.Market
			if g := service.RegistrationGroupForSite(registrationSite, common.RegisterDefaultGroup); g != "" {
				user.Group = g
			}
			inviterId, err := resolveRegistrationInviterID(c.Query("aff"))
			if err != nil {
				common.ApiErrorI18n(c, i18n.MsgDatabaseError)
				common.SysLog(fmt.Sprintf("GetUserIdByAffCode error: %v", err))
				return
			}

			if err := user.Insert(inviterId); err != nil {
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"message": err.Error(),
				})
				return
			}
			RecordAnalyticsRegistration(c, user.Id)
		} else {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "管理员关闭了新用户注册",
			})
			return
		}
	}

	if user.Status != common.UserStatusEnabled {
		c.JSON(http.StatusOK, gin.H{
			"message": "用户已被封禁",
			"success": false,
		})
		return
	}
	setupLogin(&user, c)
}

type wechatBindRequest struct {
	Code string `json:"code"`
}

func WeChatBind(c *gin.Context) {
	if !common.WeChatAuthEnabled {
		c.JSON(http.StatusOK, gin.H{
			"message": "管理员未开启通过微信登录以及注册",
			"success": false,
		})
		return
	}
	var req wechatBindRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "无效的请求",
		})
		return
	}
	code := req.Code
	wechatId, err := getWeChatIdByCode(code)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"message": err.Error(),
			"success": false,
		})
		return
	}
	if model.IsWeChatIdAlreadyTaken(wechatId) {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "该微信账号已被绑定",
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
	if err := model.BindUserWeChatId(userId, wechatId); err != nil {
		// Map the known outcomes to their existing copy instead of echoing an
		// internal error string back to the caller.
		switch {
		case errors.Is(err, model.ErrWeChatAlreadyBound):
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "该微信账号已被绑定",
			})
		case errors.Is(err, model.ErrBindTargetMissing):
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "用户不存在",
			})
		default:
			common.ApiError(c, err)
		}
		return
	}
	if err := model.RefreshUserCacheFields(userId); err != nil {
		common.SysLog("failed to refresh user cache after wechat bind: " + err.Error())
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}
