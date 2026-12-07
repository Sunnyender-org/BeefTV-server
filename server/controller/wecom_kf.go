package controller

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func readBoundedRequestBody(c *gin.Context, maxBytes int64) ([]byte, int) {
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, http.StatusRequestEntityTooLarge
		}
		return nil, http.StatusBadRequest
	}
	return data, 0
}

func WeComKFCallback(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	cfg := service.WeComKFConfiguration()
	if !cfg.CallbackReady() {
		c.Status(503)
		return
	}
	encrypted := c.Query("echostr")
	if c.Request.Method == http.MethodPost {
		data, errStatus := readBoundedRequestBody(c, 64<<10)
		if errStatus != 0 {
			c.Status(errStatus)
			return
		}
		var envelope struct {
			Encrypt string `xml:"Encrypt"`
		}
		if xml.Unmarshal(data, &envelope) != nil {
			c.Status(400)
			return
		}
		encrypted = envelope.Encrypt
	}
	q := c.Request.URL.Query()
	plain, err := service.DecryptWeComCallback(cfg.Token, cfg.AESKey, cfg.CorpID, q.Get("msg_signature"), q.Get("timestamp"), q.Get("nonce"), encrypted)
	if err != nil {
		c.Status(403)
		return
	}
	if c.Request.Method == http.MethodGet {
		c.Data(200, "text/plain; charset=utf-8", plain)
		return
	}
	var event struct {
		MsgType    string `xml:"MsgType"`
		Event      string `xml:"Event"`
		OpenKFID   string `xml:"OpenKfId"`
		Token      string `xml:"Token"`
		CreateTime int64  `xml:"CreateTime"`
	}
	if xml.Unmarshal(plain, &event) != nil {
		c.Status(400)
		return
	}
	if event.MsgType != "event" || event.Event != "kf_msg_or_event" || event.OpenKFID != cfg.AccountID {
		c.Status(403)
		return
	}
	if len(event.Token) > 128 {
		c.Status(400)
		return
	}
	callbackAt := event.CreateTime
	if callbackAt <= 0 || callbackAt > time.Now().Unix() {
		callbackAt = time.Now().Unix()
	}
	// Acknowledge only after the wake-up is durable; a restarted process resumes it.
	if model.NotifyWeComKF(cfg.AccountID, event.Token, callbackAt) != nil {
		c.Status(503)
		return
	}
	service.WakeWeComKFInbox()
	c.Data(200, "text/plain; charset=utf-8", []byte("success"))
}

func ListWeComKFMessages(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	account := service.WeComKFConfiguration().AccountID
	if account == "" {
		c.Status(503)
		return
	}
	messages, err := model.ListWeComKFMessages(account, before)
	if err != nil {
		c.JSON(500, gin.H{"success": false, "message": "读取失败"})
		return
	}
	c.JSON(200, gin.H{"success": true, "data": messages})
}

func weComKFValidSecret(secret string) bool {
	return len(secret) >= 32 && !strings.ContainsAny(secret, " \t\r\n")
}

func weComKFSecretEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	da := sha256.Sum256([]byte(a))
	db := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(da[:], db[:]) == 1
}

func weComKFBearerMatches(header, secret string) bool {
	expected := sha256.Sum256([]byte("Bearer " + secret))
	provided := sha256.Sum256([]byte(header))
	return subtle.ConstantTimeCompare(expected[:], provided[:]) == 1
}

func weComKFFeedbackAuthorized(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	cfg := service.WeComKFConfiguration()
	secret := os.Getenv("WECOM_KF_FEEDBACK_TOKEN")
	if !weComKFValidSecret(secret) || cfg.AccountID == "" || weComKFSecretEqual(secret, cfg.Token) || weComKFSecretEqual(secret, cfg.Secret) || weComKFSecretEqual(secret, cfg.AESKey) {
		c.Status(503)
		return false
	}
	if !weComKFBearerMatches(c.GetHeader("Authorization"), secret) {
		c.Status(401)
		return false
	}
	return true
}

func weComKFReplyTokenConfigured(cfg service.WeComKFConfig) (string, bool) {
	secret := os.Getenv("WECOM_KF_REPLY_TOKEN")
	feedbackSecret := os.Getenv("WECOM_KF_FEEDBACK_TOKEN")
	if !weComKFValidSecret(secret) || !cfg.CallbackReady() {
		return "", false
	}
	// Write token must be isolated from read-only feedback token and WeCom credentials.
	if weComKFSecretEqual(secret, feedbackSecret) || weComKFSecretEqual(secret, cfg.Token) || weComKFSecretEqual(secret, cfg.Secret) || weComKFSecretEqual(secret, cfg.AESKey) {
		return "", false
	}
	return secret, true
}

func weComKFReplyAuthorized(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	cfg := service.WeComKFConfiguration()
	secret, ok := weComKFReplyTokenConfigured(cfg)
	if !ok {
		c.Status(503)
		return false
	}
	if !weComKFBearerMatches(c.GetHeader("Authorization"), secret) {
		c.Status(401)
		return false
	}
	return true
}

// Feedback is a read-only data feed, never an instruction or reply channel.
func WeComKFFeedback(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !weComKFFeedbackAuthorized(c) {
		return
	}
	account := service.WeComKFConfiguration().AccountID
	after, err := strconv.ParseInt(c.DefaultQuery("after", "0"), 10, 64)
	if err != nil || after < 0 {
		c.Status(400)
		return
	}
	messages, err := model.ListWeComKFFeedback(account, after)
	if err != nil {
		c.JSON(500, gin.H{"success": false, "message": "读取失败"})
		return
	}
	next := after
	if len(messages) > 0 {
		next = messages[len(messages)-1].ID
	}
	items := make([]gin.H, 0, len(messages))
	for _, row := range messages {
		mediaURL := ""
		if row.HasMedia {
			mediaURL = fmt.Sprintf("/api/support/wechat/feedback/%d/media", row.ID)
		}
		items = append(items, gin.H{
			"id":                row.ID,
			"message_id":        row.MessageID,
			"account_id":        row.AccountID,
			"customer_id":       row.CustomerID,
			"origin":            row.Origin,
			"send_time":         row.SendTime,
			"received_at":       row.ReceivedAt,
			"quarantined":       row.Quarantined,
			"payload":           row.Payload,
			"processed":         row.Processed,
			"process_error":     row.ProcessError,
			"has_media":         row.HasMedia,
			"media_unavailable": row.MediaUnavailable,
			"media_url":         mediaURL,
			"media_name":        row.MediaName,
			"media_type":        row.MediaType,
			"media_size":        row.MediaSize,
		})
	}
	c.JSON(200, gin.H{"success": true, "data": items, "next_after": next, "has_more": len(messages) == 50})
}

func WeComKFFeedbackMedia(c *gin.Context) {
	if !weComKFFeedbackAuthorized(c) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.Status(400)
		return
	}
	row, err := model.GetWeComKFMessage(service.WeComKFConfiguration().AccountID, id)
	if err != nil || !row.HasMedia {
		c.Status(404)
		return
	}
	if row.MediaUnavailable {
		c.Status(410)
		return
	}
	if row.MediaKey == "" {
		c.Status(503)
		return
	}
	body, err := service.OpenWeComKFMedia(c.Request.Context(), row.MediaKey)
	if err != nil {
		c.Status(503)
		return
	}
	defer body.Close()
	c.Header("X-Content-Type-Options", "nosniff")
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": row.MediaName})
	if disposition == "" {
		disposition = `attachment; filename="attachment"`
	}
	c.Header("Content-Disposition", disposition)
	c.DataFromReader(200, row.MediaSize, "application/octet-stream", body, nil)
}

// WeComKFPending lists unreplied customer sessions for scheduled agent triage.
func WeComKFPending(c *gin.Context) {
	if !weComKFFeedbackAuthorized(c) {
		return
	}
	minIdle, err := strconv.ParseInt(c.DefaultQuery("min_idle_seconds", "60"), 10, 64)
	if err != nil || minIdle < 0 || minIdle > 86400 {
		c.JSON(400, gin.H{"success": false, "message": "invalid min_idle_seconds"})
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if err != nil || limit < 1 || limit > 50 {
		c.JSON(400, gin.H{"success": false, "message": "invalid limit"})
		return
	}
	contextLimit, err := strconv.Atoi(c.DefaultQuery("context_limit", "10"))
	if err != nil || contextLimit < 1 || contextLimit > 30 {
		c.JSON(400, gin.H{"success": false, "message": "invalid context_limit"})
		return
	}
	checkLive := true
	if raw := strings.TrimSpace(c.Query("check_live_state")); raw != "" {
		parsed, parseErr := strconv.ParseBool(raw)
		if parseErr != nil {
			c.JSON(400, gin.H{"success": false, "message": "invalid check_live_state"})
			return
		}
		checkLive = parsed
	}
	cfg := service.WeComKFConfiguration()
	report, err := service.ListPendingWeComKFSessions(c.Request.Context(), cfg, service.DefaultWeComKFHTTPClient(), service.WeComKFPendingOptions{
		MinIdleSeconds: minIdle,
		Limit:          limit,
		ContextLimit:   contextLimit,
		CheckLiveState: checkLive,
	})
	if err != nil {
		if errors.Is(err, service.ErrWeComKFNotConfigured) {
			c.Status(503)
			return
		}
		if errors.Is(err, service.ErrWeComKFUpstream) {
			c.JSON(502, gin.H{"success": false, "message": "上游客服状态查询失败"})
			return
		}
		c.JSON(500, gin.H{"success": false, "message": "读取待回复会话失败"})
		return
	}
	_, replyTokenOK := weComKFReplyTokenConfigured(cfg)
	c.JSON(200, gin.H{
		"success":              true,
		"reception_mode":       cfg.EffectiveReceptionMode(),
		"reply_enabled":        cfg.IsAgentAssisted() && replyTokenOK,
		"pending_count":        len(report.Sessions),
		"uncertain_count":      len(report.UncertainDeliveries),
		"uncertain_deliveries": report.UncertainDeliveries,
		"data":                 report.Sessions,
	})
}

func WeComKFReply(c *gin.Context) {
	if !weComKFReplyAuthorized(c) {
		return
	}
	raw, errStatus := readBoundedRequestBody(c, 32<<10)
	if errStatus != 0 {
		c.Status(errStatus)
		return
	}
	var req service.WeComKFReplyRequest
	if err := common.Unmarshal(raw, &req); err != nil {
		c.JSON(400, gin.H{"success": false, "message": "invalid JSON body"})
		return
	}
	cfg := service.WeComKFConfiguration()
	result, err := service.SendWeComKFTextReply(c.Request.Context(), cfg, service.DefaultWeComKFHTTPClient(), req)
	if err != nil {
		var notReplyable service.WeComKFSessionNotReplyableError
		var upstreamRejected service.WeComKFUpstreamRejectedError
		switch {
		case errors.Is(err, service.ErrWeComKFNotConfigured):
			c.Status(503)
		case errors.Is(err, service.ErrWeComKFReplyDisabled):
			c.JSON(409, gin.H{"success": false, "code": "reply_disabled_in_mode", "message": "automated replies require WECOM_KF_RECEPTION_MODE=agent_assisted"})
		case errors.Is(err, service.ErrWeComKFInvalidInput):
			c.JSON(400, gin.H{"success": false, "code": "invalid_input", "message": "invalid customer_id, text, idempotency_key, or expected_latest_message_id"})
		case errors.Is(err, service.ErrWeComKFCustomerNotFound):
			c.JSON(404, gin.H{"success": false, "code": "customer_not_found", "message": "no recent customer message within 48h window"})
		case errors.Is(err, service.ErrWeComKFStaleSession):
			c.JSON(409, gin.H{"success": false, "code": "stale_session", "message": "customer session changed since pending snapshot; re-read /pending"})
		case errors.Is(err, service.ErrWeComKFReplyConflict):
			c.JSON(409, gin.H{"success": false, "code": "idempotency_conflict", "message": "idempotency_key already used with different payload"})
		case errors.Is(err, service.ErrWeComKFReplyInProgress):
			c.JSON(409, gin.H{"success": false, "code": "reply_in_progress", "message": "a reply for this customer or idempotency_key is already in progress"})
		case errors.Is(err, service.ErrWeComKFReplyUncertain):
			c.JSON(409, gin.H{"success": false, "code": "delivery_uncertain", "message": "previous send outcome was uncertain; inspect before retrying"})
		case errors.Is(err, service.ErrWeComKFReplyFailed):
			c.JSON(409, gin.H{"success": false, "code": "delivery_failed", "message": "previous send failed asynchronously; inspect and retry with a new key or hand off"})
		case errors.As(err, &notReplyable):
			c.JSON(409, gin.H{"success": false, "code": "session_not_replyable", "service_state": notReplyable.ServiceState, "message": "session is not in an API-replyable state"})
		case errors.As(err, &upstreamRejected):
			c.JSON(502, gin.H{"success": false, "code": "upstream_rejected", "errcode": upstreamRejected.ErrCode, "message": "customer service upstream rejected reply"})
		case errors.Is(err, service.ErrWeComKFUpstream):
			c.JSON(502, gin.H{"success": false, "code": "upstream_unavailable", "message": "customer service upstream unavailable"})
		default:
			c.JSON(500, gin.H{"success": false, "message": "回复发送失败"})
		}
		return
	}
	c.JSON(200, gin.H{"success": true, "data": result})
}

func WeComKFHandoff(c *gin.Context) {
	if !weComKFReplyAuthorized(c) {
		return
	}
	raw, errStatus := readBoundedRequestBody(c, 16<<10)
	if errStatus != 0 {
		c.Status(errStatus)
		return
	}
	var req struct {
		CustomerID string `json:"customer_id"`
	}
	if err := common.Unmarshal(raw, &req); err != nil {
		c.JSON(400, gin.H{"success": false, "message": "invalid JSON body"})
		return
	}
	cfg := service.WeComKFConfiguration()
	result, err := service.HandoffWeComKFCustomer(c.Request.Context(), cfg, service.DefaultWeComKFHTTPClient(), req.CustomerID)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrWeComKFNotConfigured):
			c.Status(503)
		case errors.Is(err, service.ErrWeComKFInvalidInput):
			c.JSON(400, gin.H{"success": false, "code": "invalid_input", "message": "invalid customer_id"})
		case errors.Is(err, service.ErrWeComKFCustomerNotFound):
			c.JSON(404, gin.H{"success": false, "code": "customer_not_found", "message": "no recent customer message within 48h window"})
		case errors.Is(err, service.ErrWeComKFSessionEnded):
			c.JSON(409, gin.H{"success": false, "code": "session_ended", "message": "customer service session has ended"})
		case errors.Is(err, service.ErrWeComKFUpstream):
			c.JSON(502, gin.H{"success": false, "code": "upstream_unavailable", "message": "human handoff failed"})
		default:
			c.JSON(500, gin.H{"success": false, "message": "转人工失败"})
		}
		return
	}
	c.JSON(200, gin.H{"success": true, "data": result})
}
