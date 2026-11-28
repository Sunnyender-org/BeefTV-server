package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

const (
	volcengineBillingService = "billing"
	volcengineBillingRegion  = "cn-north-1"
)

var (
	volcengineBalanceEndpoint = "https://billing.volcengineapi.com/"
	volcengineBillingNow      = time.Now
)

type volcengineBalanceResponse struct {
	ResponseMetadata struct {
		Error *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error,omitempty"`
	} `json:"ResponseMetadata"`
	Result struct {
		AvailableBalance string `json:"AvailableBalance"`
	} `json:"Result"`
}

func updateChannelVolcengineBalance(channel *model.Channel) (float64, error) {
	accessKeyID, secretAccessKey, err := resolveVolcengineBalanceCredentials(channel)
	if err != nil {
		return 0, err
	}
	if accessKeyID == "" || secretAccessKey == "" {
		return 0, errors.New("未配置火山费用中心 Access Key ID 和 Secret Access Key")
	}

	endpoint, err := url.Parse(volcengineBalanceEndpoint)
	if err != nil {
		return 0, fmt.Errorf("火山费用中心地址无效: %w", err)
	}
	query := endpoint.Query()
	query.Set("Action", "QueryBalanceAcct")
	query.Set("Version", "2022-01-01")
	endpoint.RawQuery = query.Encode()

	req, err := http.NewRequest(http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return 0, err
	}
	if err := signVolcengineRequest(req, accessKeyID, secretAccessKey, volcengineBillingService, volcengineBillingRegion, volcengineBillingNow().UTC()); err != nil {
		return 0, err
	}
	body, err := GetResponseBody(req.Method, req.URL.String(), channel, req.Header)
	if err != nil {
		return 0, fmt.Errorf("查询火山账户余额失败: %w", err)
	}

	response := volcengineBalanceResponse{}
	if err := common.Unmarshal(body, &response); err != nil {
		return 0, fmt.Errorf("解析火山账户余额失败: %w", err)
	}
	if response.ResponseMetadata.Error != nil {
		code := strings.TrimSpace(response.ResponseMetadata.Error.Code)
		if code == "" {
			code = "UnknownError"
		}
		return 0, fmt.Errorf("火山费用中心返回错误: %s", code)
	}
	if strings.TrimSpace(response.Result.AvailableBalance) == "" {
		return 0, errors.New("火山费用中心响应缺少 AvailableBalance")
	}
	balance, err := strconv.ParseFloat(response.Result.AvailableBalance, 64)
	if err != nil {
		return 0, fmt.Errorf("火山可用余额格式无效: %w", err)
	}
	channel.UpdateBalance(balance)
	return balance, nil
}

func resolveVolcengineBalanceCredentials(channel *model.Channel) (string, string, error) {
	settings := channel.GetOtherSettings()
	accessKeyID := strings.TrimSpace(settings.VolcengineAccessKeyID)
	secretAccessKey := strings.TrimSpace(settings.VolcengineSecretAccessKey)
	if accessKeyID != "" && secretAccessKey != "" {
		return accessKeyID, secretAccessKey, nil
	}
	if model.DB == nil || strings.TrimSpace(channel.Key) == "" {
		return "", "", nil
	}

	var siblings []struct {
		OtherSettings string `gorm:"column:settings"`
	}
	err := model.DB.Model(&model.Channel{}).
		Select("settings").
		Where("type = ? AND key = ? AND id <> ?", channel.Type, channel.Key, channel.Id).
		Find(&siblings).Error
	if err != nil {
		return "", "", fmt.Errorf("查找同账户火山余额凭据失败: %w", err)
	}
	for _, sibling := range siblings {
		if strings.TrimSpace(sibling.OtherSettings) == "" {
			continue
		}
		candidate := dto.ChannelOtherSettings{}
		if err := common.UnmarshalJsonStr(sibling.OtherSettings, &candidate); err != nil {
			continue
		}
		candidateAccessKeyID := strings.TrimSpace(candidate.VolcengineAccessKeyID)
		candidateSecretAccessKey := strings.TrimSpace(candidate.VolcengineSecretAccessKey)
		if candidateAccessKeyID != "" && candidateSecretAccessKey != "" {
			return candidateAccessKeyID, candidateSecretAccessKey, nil
		}
	}
	return "", "", nil
}

func signVolcengineRequest(req *http.Request, accessKeyID, secretAccessKey, serviceName, region string, now time.Time) error {
	if req == nil || req.URL == nil {
		return errors.New("火山签名请求为空")
	}
	if strings.TrimSpace(accessKeyID) == "" || strings.TrimSpace(secretAccessKey) == "" {
		return errors.New("火山签名凭据为空")
	}

	xDate := now.UTC().Format("20060102T150405Z")
	shortDate := now.UTC().Format("20060102")
	payloadHash := sha256.Sum256(nil)
	hexPayloadHash := hex.EncodeToString(payloadHash[:])
	host := req.URL.Host
	req.Host = host
	req.Header.Set("X-Date", xDate)

	canonicalHeaders := "host:" + host + "\n" + "x-date:" + xDate + "\n"
	signedHeaders := "host;x-date"
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalPath(req.URL.Path),
		canonicalVolcengineQuery(req.URL.Query()),
		canonicalHeaders,
		signedHeaders,
		hexPayloadHash,
	}, "\n")
	canonicalRequestHash := sha256.Sum256([]byte(canonicalRequest))

	credentialScope := fmt.Sprintf("%s/%s/%s/request", shortDate, region, serviceName)
	stringToSign := fmt.Sprintf("HMAC-SHA256\n%s\n%s\n%s", xDate, credentialScope, hex.EncodeToString(canonicalRequestHash[:]))
	kDate := volcengineHMAC([]byte(secretAccessKey), shortDate)
	kRegion := volcengineHMAC(kDate, region)
	kService := volcengineHMAC(kRegion, serviceName)
	kSigning := volcengineHMAC(kService, "request")
	signature := hex.EncodeToString(volcengineHMAC(kSigning, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf(
		"HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKeyID,
		credentialScope,
		signedHeaders,
		signature,
	))
	return nil
}

func canonicalPath(path string) string {
	if path == "" {
		return "/"
	}
	return path
}

func canonicalVolcengineQuery(values url.Values) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		items := append([]string(nil), values[key]...)
		sort.Strings(items)
		for _, value := range items {
			parts = append(parts, volcengineQueryEscape(key)+"="+volcengineQueryEscape(value))
		}
	}
	return strings.Join(parts, "&")
}

func volcengineQueryEscape(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}

func volcengineHMAC(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}
