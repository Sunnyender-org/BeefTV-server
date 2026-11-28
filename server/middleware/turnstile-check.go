package middleware

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

const (
	captchaProviderTencent   = "tencent"
	captchaProviderTurnstile = "turnstile"
	captchaProviderDual      = "turnstile_with_tencent_fallback"
)

var (
	tencentCaptchaVerifyURL = "https://captcha.tencentcloudapi.com/"
	turnstileVerifyURL      = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
)

func turnstileHTTPClient() *http.Client {
	if strings.TrimSpace(os.Getenv("OVERSEAS_CONTROL_PROXY")) != "" {
		return common.OverseasControlHTTPClient(8 * time.Second)
	}
	return http.DefaultClient
}

type CaptchaStatus struct {
	Provider            string
	TurnstileEnabled    bool
	TurnstileSiteKey    string
	TencentEnabled      bool
	TencentCaptchaAppId string
}

// IsTencentCaptchaReady reports whether Tencent Cloud Captcha is both enabled
// and configured with a valid numeric CaptchaAppId plus server credentials.
func IsTencentCaptchaReady() bool {
	if !common.TencentCaptchaEnabled {
		return false
	}
	appID, err := strconv.ParseUint(strings.TrimSpace(common.TencentCaptchaAppId), 10, 64)
	if err != nil || appID == 0 {
		return false
	}
	return strings.TrimSpace(common.TencentCaptchaAppSecretKey) != "" &&
		strings.TrimSpace(common.TencentCaptchaSecretId) != "" &&
		strings.TrimSpace(common.TencentCaptchaSecretKey) != ""
}

// IsTurnstileCaptchaReady reports whether Cloudflare Turnstile is enabled and
// has both site key and secret key configured.
func IsTurnstileCaptchaReady() bool {
	return common.TurnstileCheckEnabled &&
		strings.TrimSpace(common.TurnstileSiteKey) != "" &&
		strings.TrimSpace(common.TurnstileSecretKey) != ""
}

// ActiveCaptchaStatus resolves the active human-verification configuration for
// a request. Domestic/enterprise surfaces (beefapi.com, enterprise.beefapi.com,
// beeftv.app) advertise Cloudflare Turnstile as primary when enabled and
// Tencent Cloud Captcha as automatic fallback when ready (or Tencent alone if
// Turnstile is disabled). global.beefapi.com uses Cloudflare Turnstile only.
func ActiveCaptchaStatus(c *gin.Context) CaptchaStatus {
	turnstileReady := IsTurnstileCaptchaReady()
	siteKey := strings.TrimSpace(common.TurnstileSiteKey)
	isGlobalSite := c != nil && GetSiteContext(c).SiteVariant == "global"
	if isGlobalSite {
		if turnstileReady {
			return CaptchaStatus{
				Provider:         captchaProviderTurnstile,
				TurnstileEnabled: true,
				TurnstileSiteKey: siteKey,
			}
		}
		return CaptchaStatus{}
	}
	tencentReady := IsTencentCaptchaReady()
	switch {
	case turnstileReady && tencentReady:
		return CaptchaStatus{
			Provider:            captchaProviderDual,
			TurnstileEnabled:    true,
			TurnstileSiteKey:    siteKey,
			TencentEnabled:      true,
			TencentCaptchaAppId: strings.TrimSpace(common.TencentCaptchaAppId),
		}
	case tencentReady:
		return CaptchaStatus{
			Provider:            captchaProviderTencent,
			TencentEnabled:      true,
			TencentCaptchaAppId: strings.TrimSpace(common.TencentCaptchaAppId),
		}
	case turnstileReady:
		return CaptchaStatus{
			Provider:         captchaProviderTurnstile,
			TurnstileEnabled: true,
			TurnstileSiteKey: siteKey,
		}
	default:
		return CaptchaStatus{}
	}
}

type turnstileCheckResponse struct {
	Success bool `json:"success"`
}

type tencentCaptchaVerifyRequest struct {
	CaptchaType  uint64 `json:"CaptchaType"`
	Ticket       string `json:"Ticket"`
	UserIp       string `json:"UserIp"`
	Randstr      string `json:"Randstr"`
	CaptchaAppId uint64 `json:"CaptchaAppId"`
	AppSecretKey string `json:"AppSecretKey"`
}

type tencentCaptchaVerifyResponse struct {
	Response struct {
		CaptchaCode *int64  `json:"CaptchaCode"`
		CaptchaMsg  *string `json:"CaptchaMsg"`
		EvilLevel   *int64  `json:"EvilLevel"`
		RequestId   *string `json:"RequestId"`
		Error       *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error"`
	} `json:"Response"`
}

func captchaSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func captchaHMACSHA256(key, msg []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(msg)
	return mac.Sum(nil)
}

func signTencentCaptchaRequest(secretID, secretKey, host string, body []byte, timestamp int64) string {
	date := time.Unix(timestamp, 0).UTC().Format("2006-01-02")
	scope := date + "/captcha/tc3_request"
	signedHeaders := "content-type;host;x-tc-action"
	canonicalHeaders := "content-type:application/json\nhost:" + host + "\nx-tc-action:describecaptcharesult\n"
	canonicalRequest := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + captchaSHA256Hex(body)
	stringToSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(timestamp, 10) + "\n" + scope + "\n" + captchaSHA256Hex([]byte(canonicalRequest))
	secretDate := captchaHMACSHA256([]byte("TC3"+secretKey), []byte(date))
	secretService := captchaHMACSHA256(secretDate, []byte("captcha"))
	secretSigning := captchaHMACSHA256(secretService, []byte("tc3_request"))
	signature := hex.EncodeToString(captchaHMACSHA256(secretSigning, []byte(stringToSign)))
	return "TC3-HMAC-SHA256 Credential=" + secretID + "/" + scope + ", SignedHeaders=" + signedHeaders + ", Signature=" + signature
}

func verifyTencentCaptchaTicket(parentCtx context.Context, ticket, randstr, userIP string, now time.Time) (bool, error) {
	appID, err := strconv.ParseUint(strings.TrimSpace(common.TencentCaptchaAppId), 10, 64)
	appSecretKey := strings.TrimSpace(common.TencentCaptchaAppSecretKey)
	secretID := strings.TrimSpace(common.TencentCaptchaSecretId)
	secretKey := strings.TrimSpace(common.TencentCaptchaSecretKey)
	if err != nil || appID == 0 || appSecretKey == "" || secretID == "" || secretKey == "" {
		return false, errors.New("tencent captcha credentials are incomplete")
	}
	resolvedIP := strings.TrimSpace(userIP)
	if resolvedIP == "" {
		resolvedIP = "127.0.0.1"
	}
	bodyBytes, err := common.Marshal(tencentCaptchaVerifyRequest{
		CaptchaType:  9,
		Ticket:       ticket,
		UserIp:       resolvedIP,
		Randstr:      randstr,
		CaptchaAppId: appID,
		AppSecretKey: appSecretKey,
	})
	if err != nil {
		return false, err
	}
	parsedURL, err := url.Parse(tencentCaptchaVerifyURL)
	if err != nil || parsedURL.Host == "" {
		return false, errors.New("invalid tencent captcha endpoint")
	}
	ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tencentCaptchaVerifyURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return false, err
	}
	timestamp := now.Unix()
	req.Header.Set("Authorization", signTencentCaptchaRequest(secretID, secretKey, parsedURL.Host, bodyBytes, timestamp))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-TC-Action", "DescribeCaptchaResult")
	req.Header.Set("X-TC-Version", "2019-07-22")
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(timestamp, 10))

	rawRes, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, err
	}
	defer rawRes.Body.Close()
	if rawRes.StatusCode != http.StatusOK {
		return false, fmt.Errorf("tencent captcha http status %d", rawRes.StatusCode)
	}

	var parsed tencentCaptchaVerifyResponse
	if err := common.DecodeJson(rawRes.Body, &parsed); err != nil {
		return false, err
	}
	if parsed.Response.Error != nil {
		return false, fmt.Errorf("tencent captcha api error %s: %s", parsed.Response.Error.Code, parsed.Response.Error.Message)
	}
	if parsed.Response.CaptchaCode == nil || *parsed.Response.CaptchaCode != 1 {
		return false, nil
	}
	if parsed.Response.EvilLevel == nil || *parsed.Response.EvilLevel >= 100 {
		return false, nil
	}
	return true, nil
}

func verifyTurnstileToken(c *gin.Context, response string) bool {
	session := sessions.Default(c)
	if session.Get("turnstile") != nil {
		return true
	}
	form := url.Values{
		"secret":   {strings.TrimSpace(common.TurnstileSecretKey)},
		"response": {response},
		"remoteip": {requestClientIP(c)},
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		turnstileVerifyURL,
		strings.NewReader(form.Encode()),
	)
	if err != nil {
		common.SysLog(err.Error())
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"code":    "turnstile_failed",
			"message": "Turnstile 校验异常，请重试！",
		})
		c.Abort()
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rawRes, err := turnstileHTTPClient().Do(req)
	if err != nil {
		common.SysLog(err.Error())
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"code":    "turnstile_failed",
			"message": "Turnstile 校验服务连接超时，请重试！",
		})
		c.Abort()
		return false
	}
	defer rawRes.Body.Close()
	if rawRes.StatusCode != http.StatusOK {
		common.SysLog(fmt.Sprintf("turnstile siteverify http status %d", rawRes.StatusCode))
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"code":    "turnstile_failed",
			"message": "Turnstile 校验服务异常，请重试！",
		})
		c.Abort()
		return false
	}
	var res turnstileCheckResponse
	if err := common.DecodeJson(rawRes.Body, &res); err != nil {
		common.SysLog(err.Error())
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"code":    "turnstile_failed",
			"message": "Turnstile 校验响应异常，请重试！",
		})
		c.Abort()
		return false
	}
	if !res.Success {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"code":    "turnstile_failed",
			"message": "Turnstile 校验失败，请刷新重试！",
		})
		c.Abort()
		return false
	}
	session.Set("turnstile", true)
	if err := session.Save(); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"message": "无法保存会话信息，请重试",
			"success": false,
		})
		c.Abort()
		return false
	}
	return true
}

func TurnstileCheck() gin.HandlerFunc {
	return func(c *gin.Context) {
		status := ActiveCaptchaStatus(c)
		if status.Provider == "" {
			isGlobalSite := c != nil && GetSiteContext(c).SiteVariant == "global"
			if common.TurnstileCheckEnabled || (!isGlobalSite && common.TencentCaptchaEnabled) {
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"code":    "captcha_required",
					"message": "人机验证服务配置未就绪，请联系管理员",
				})
				c.Abort()
				return
			}
			c.Next()
			return
		}

		// Preserve valid Turnstile session pass when Turnstile is active (never used in Tencent-only mode).
		if status.TurnstileEnabled {
			session := sessions.Default(c)
			if session.Get("turnstile") != nil {
				c.Next()
				return
			}
		}

		ticket := strings.TrimSpace(c.Query("captcha_ticket"))
		randstr := strings.TrimSpace(c.Query("captcha_randstr"))
		turnstileResp := strings.TrimSpace(c.Query("turnstile"))

		// 1. Explicit Tencent Captcha ticket (primary when Turnstile off, or fallback when CF blocked/errored).
		if status.TencentEnabled && (ticket != "" || randstr != "") {
			if ticket == "" || randstr == "" {
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"code":    "captcha_required",
					"message": "请完成人机验证后重试",
				})
				c.Abort()
				return
			}
			ok, err := verifyTencentCaptchaTicket(c.Request.Context(), ticket, randstr, requestClientIP(c), time.Now())
			if err != nil {
				common.SysLog(err.Error())
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"message": "人机验证服务校验异常，请稍后重试",
				})
				c.Abort()
				return
			}
			if !ok {
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"message": "人机验证未通过，请重试！",
				})
				c.Abort()
				return
			}
			c.Next()
			return
		}

		// 2. Cloudflare Turnstile token (primary free path).
		if status.TurnstileEnabled {
			if turnstileResp == "" {
				session := sessions.Default(c)
				if session.Get("turnstile") != nil {
					c.Next()
					return
				}
				msg := "Turnstile token 为空"
				if status.TencentEnabled {
					msg = "请完成人机验证后重试"
				}
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"code":    "captcha_required",
					"message": msg,
				})
				c.Abort()
				return
			}
			if !verifyTurnstileToken(c, turnstileResp) {
				return
			}
			c.Next()
			return
		}

		// 3. Tencent-only mode with missing ticket.
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"code":    "captcha_required",
			"message": "请完成人机验证后重试",
		})
		c.Abort()
	}
}
