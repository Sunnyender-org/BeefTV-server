package controller

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
)

type sub2APITokenPair struct {
	AccessToken  string
	RefreshToken string
}

func normalizeUpstreamType(upstreamType string) string {
	switch strings.ToLower(strings.TrimSpace(upstreamType)) {
	case "sub2api":
		return "sub2api"
	case "xpiki":
		return "xpiki"
	case "new-api":
		return "new-api"
	case "portal":
		return "portal"
	default:
		return ""
	}
}

func prepareChannelUpstreamCredentialsForSave(channel *model.Channel, originChannel *model.Channel) error {
	if originChannel != nil && strings.TrimSpace(channel.OtherSettings) == "" {
		channel.OtherSettings = originChannel.OtherSettings
	}

	settings := channel.GetOtherSettings()
	settings.UpstreamType = normalizeUpstreamType(settings.UpstreamType)
	settings.UpstreamAccessToken = strings.TrimSpace(settings.UpstreamAccessToken)
	settings.UpstreamRefreshToken = strings.TrimSpace(settings.UpstreamRefreshToken)
	settings.UpstreamLoginEmail = strings.TrimSpace(settings.UpstreamLoginEmail)
	settings.UpstreamLoginPassword = strings.TrimSpace(settings.UpstreamLoginPassword)
	settings.UpstreamBalanceURL = strings.TrimSpace(settings.UpstreamBalanceURL)
	settings.VolcengineAccessKeyID = strings.TrimSpace(settings.VolcengineAccessKeyID)
	settings.VolcengineSecretAccessKey = strings.TrimSpace(settings.VolcengineSecretAccessKey)

	if originChannel != nil {
		origSettings := originChannel.GetOtherSettings()
		if settings.UpstreamAccessToken == "" {
			settings.UpstreamAccessToken = origSettings.UpstreamAccessToken
		}
		if settings.UpstreamRefreshToken == "" {
			settings.UpstreamRefreshToken = origSettings.UpstreamRefreshToken
		}
		if settings.UpstreamLoginEmail == "" {
			settings.UpstreamLoginEmail = origSettings.UpstreamLoginEmail
		}
		if settings.UpstreamUserID <= 0 && origSettings.UpstreamUserID > 0 {
			settings.UpstreamUserID = origSettings.UpstreamUserID
		}
		if settings.UpstreamType == "" {
			settings.UpstreamType = origSettings.UpstreamType
		}
		if settings.VolcengineAccessKeyID == "" {
			settings.VolcengineAccessKeyID = origSettings.VolcengineAccessKeyID
		}
		if settings.VolcengineSecretAccessKey == "" {
			settings.VolcengineSecretAccessKey = origSettings.VolcengineSecretAccessKey
		}
	}

	password := settings.UpstreamLoginPassword
	settings.UpstreamLoginPassword = ""
	if settings.UpstreamType == "sub2api" && password != "" {
		if settings.UpstreamLoginEmail == "" {
			channel.SetOtherSettings(settings)
			return errors.New("sub2api 登录邮箱不能为空")
		}
		tokenPair, err := loginSub2APIAccount(channel, settings.UpstreamLoginEmail, password)
		if err != nil {
			channel.SetOtherSettings(settings)
			return err
		}
		settings.UpstreamAccessToken = tokenPair.AccessToken
		settings.UpstreamRefreshToken = tokenPair.RefreshToken
	}

	channel.SetOtherSettings(settings)
	return nil
}

func loginSub2APIAccount(channel *model.Channel, email string, password string) (sub2APITokenPair, error) {
	if strings.TrimSpace(email) == "" || strings.TrimSpace(password) == "" {
		return sub2APITokenPair{}, errors.New("sub2api 登录邮箱和密码不能为空")
	}
	return postSub2APIAuthToken(channel, "/api/v1/auth/login", map[string]string{
		"email":    strings.TrimSpace(email),
		"password": password,
	})
}

func refreshSub2APIAccountToken(channel *model.Channel, refreshToken string) (sub2APITokenPair, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return sub2APITokenPair{}, errors.New("sub2api refresh_token 为空")
	}
	return postSub2APIAuthToken(channel, "/api/v1/auth/refresh", map[string]string{
		"refresh_token": strings.TrimSpace(refreshToken),
	})
}

func postSub2APIAuthToken(channel *model.Channel, path string, payload map[string]string) (sub2APITokenPair, error) {
	baseURL := strings.TrimRight(channel.GetBaseURL(), "/")
	if baseURL == "" {
		return sub2APITokenPair{}, errors.New("渠道未配置 base_url")
	}

	bodyBytes, err := common.Marshal(payload)
	if err != nil {
		return sub2APITokenPair{}, err
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+path, bytes.NewReader(bodyBytes))
	if err != nil {
		return sub2APITokenPair{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	client, err := service.NewProxyHttpClient(channel.GetSetting().Proxy)
	if err != nil {
		return sub2APITokenPair{}, err
	}
	res, err := client.Do(req)
	if err != nil {
		return sub2APITokenPair{}, err
	}
	defer func() {
		_ = res.Body.Close()
	}()

	respBody, err := io.ReadAll(res.Body)
	if err != nil {
		return sub2APITokenPair{}, err
	}
	if res.StatusCode != http.StatusOK {
		return sub2APITokenPair{}, fmt.Errorf("sub2api 登录失败，HTTP %d", res.StatusCode)
	}

	var resp struct {
		Code    *int   `json:"code"`
		Message string `json:"message"`
		Data    struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
		} `json:"data"`
	}
	if err := common.Unmarshal(respBody, &resp); err != nil {
		return sub2APITokenPair{}, fmt.Errorf("sub2api 登录响应解析失败: %w", err)
	}
	if resp.Code != nil && *resp.Code != 0 {
		if resp.Message != "" {
			return sub2APITokenPair{}, fmt.Errorf("sub2api 登录失败: %s", resp.Message)
		}
		return sub2APITokenPair{}, errors.New("sub2api 登录失败")
	}
	if strings.TrimSpace(resp.Data.AccessToken) == "" {
		return sub2APITokenPair{}, errors.New("sub2api 登录响应缺少 access_token")
	}
	return sub2APITokenPair{
		AccessToken:  strings.TrimSpace(resp.Data.AccessToken),
		RefreshToken: strings.TrimSpace(resp.Data.RefreshToken),
	}, nil
}
