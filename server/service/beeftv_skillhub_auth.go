package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func (h *SkillHub) StartAuthorization(client string) (map[string]any, error) {
	client = strings.TrimSpace(client)
	if client == "" || len(client) > 80 {
		return nil, hubError(400, "invalid_client", "请填写有效客户端名称")
	}
	// Opportunistic retention cleanup never touches a still-valid bearer.
	cutoff := h.now() - 86400
	if e := h.DB.Where("expires_at < ? AND token_expires_at < ?", cutoff, cutoff).Delete(&model.SkillHubAuthorization{}).Error; e != nil {
		return nil, e
	}
	device := hubID("")
	code := strings.ToUpper(hubID("")[:10])
	now := h.now()
	row := model.SkillHubAuthorization{ID: hubID("a_"), DeviceHash: hubHash([]byte(device)), UserCode: code, ClientName: client, Status: "pending", ExpiresAt: now + 600}
	if err := h.DB.Create(&row).Error; err != nil {
		return nil, err
	}
	return map[string]any{"deviceCode": device, "userCode": code, "verificationUrl": strings.TrimRight(h.WebURL, "/") + "/skills/authorize?user_code=" + code, "expiresIn": 600, "interval": 5}, nil
}
func (h *SkillHub) Authorization(code string) (map[string]any, error) {
	var a model.SkillHubAuthorization
	if err := h.DB.Where("user_code = ?", strings.ToUpper(code)).First(&a).Error; err != nil {
		return nil, hubDBError(err)
	}
	if a.ExpiresAt <= h.now() {
		return nil, hubError(401, "authorization_expired", "授权请求已过期")
	}
	return map[string]any{"userCode": a.UserCode, "clientName": a.ClientName, "status": a.Status, "expiresAt": hubTime(a.ExpiresAt), "scopes": strings.Fields(skillHubScope)}, nil
}
func (h *SkillHub) ApproveAuthorization(code string, owner int) error {
	now := h.now()
	r := h.DB.Model(&model.SkillHubAuthorization{}).Where("user_code = ? AND status = ? AND expires_at > ?", strings.ToUpper(code), "pending", now).Updates(map[string]any{"status": "approved", "user_id": owner, "approved_at": now, "token_expires_at": now + 1800})
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected == 1 {
		return nil
	}
	var a model.SkillHubAuthorization
	if h.DB.Where("user_code = ? AND user_id = ? AND status = ? AND expires_at > ?", strings.ToUpper(code), owner, "approved", now).First(&a).Error == nil {
		return nil
	}
	return hubError(409, "authorization_unavailable", "授权已过期或已由其他账号处理")
}

// The device secret is the HMAC key. Stored rows cannot recover bearer material.
func publishingToken(device string, a model.SkillHubAuthorization) string {
	m := hmac.New(sha256.New, []byte(device))
	m.Write([]byte(a.ID + ":" + hubTime(a.ApprovedAt)))
	return "btvpub_" + hex.EncodeToString(m.Sum(nil))
}
func (h *SkillHub) PollAuthorization(device string) (map[string]any, error) {
	var a model.SkillHubAuthorization
	if err := h.DB.Where("device_hash = ?", hubHash([]byte(device))).First(&a).Error; err != nil {
		return nil, hubError(401, "authorization_invalid", "授权请求无效")
	}
	now := h.now()
	if a.ExpiresAt <= now || a.Revoked {
		return nil, hubError(401, "authorization_expired", "授权已过期或撤销")
	}
	if a.LastPolledAt > now-5 {
		return nil, hubError(429, "slow_down", "请在5秒后查询")
	}
	r := h.DB.Model(&a).Where("last_polled_at = ?", a.LastPolledAt).Update("last_polled_at", now)
	if r.Error != nil {
		return nil, r.Error
	}
	if r.RowsAffected != 1 {
		return nil, hubError(429, "slow_down", "请稍后查询")
	}
	if a.Status != "approved" {
		return nil, hubError(409, "authorization_pending", "请在浏览器中确认投稿授权")
	}
	token := publishingToken(device, a)
	if err := h.DB.Model(&a).Update("token_hash", hubHash([]byte(token))).Error; err != nil {
		return nil, err
	}
	return map[string]any{"accessToken": token, "expiresIn": a.TokenExpiresAt - now, "scope": skillHubScope}, nil
}
func (h *SkillHub) PublishingUser(token string) (*model.User, error) {
	if !strings.HasPrefix(token, "btvpub_") {
		return nil, hubError(401, "invalid_publishing_token", "请授权投稿，模型API Key不能用于投稿")
	}
	var a model.SkillHubAuthorization
	if err := h.DB.Where("token_hash = ? AND status = ? AND revoked = ? AND token_expires_at > ?", hubHash([]byte(token)), "approved", false, h.now()).First(&a).Error; err != nil {
		if err != gorm.ErrRecordNotFound {
			return nil, err
		}
		return nil, hubError(401, "invalid_publishing_token", "投稿授权已过期或撤销")
	}
	var u model.User
	if err := h.DB.First(&u, a.UserID).Error; err != nil {
		return nil, hubError(401, "invalid_publishing_token", "账号不存在")
	}
	if u.Status != common.UserStatusEnabled {
		return nil, hubError(403, "account_disabled", "账号已停用")
	}
	return &u, nil
}
func (h *SkillHub) Revoke(token string) error {
	return h.DB.Model(&model.SkillHubAuthorization{}).Where("token_hash = ?", hubHash([]byte(token))).Update("revoked", true).Error
}
