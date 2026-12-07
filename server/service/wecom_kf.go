package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
)

const (
	WeComKFReceptionModeHumanHandoff  = "human_handoff"
	WeComKFReceptionModeAgentAssisted = "agent_assisted"
)

type WeComKFConfig struct {
	CorpID        string
	Secret        string
	Token         string
	AESKey        string
	AccountID     string
	ServicerID    string
	ReceptionMode string
}

func WeComKFConfiguration() WeComKFConfig {
	return WeComKFConfig{
		CorpID:        os.Getenv("WECOM_KF_CORP_ID"),
		Secret:        os.Getenv("WECOM_KF_SECRET"),
		Token:         os.Getenv("WECOM_KF_TOKEN"),
		AESKey:        os.Getenv("WECOM_KF_AES_KEY"),
		AccountID:     os.Getenv("WECOM_KF_ACCOUNT_ID"),
		ServicerID:    os.Getenv("WECOM_KF_SERVICER_ID"),
		ReceptionMode: os.Getenv("WECOM_KF_RECEPTION_MODE"),
	}
}

func (c WeComKFConfig) CallbackReady() bool {
	return c.CorpID != "" && c.Token != "" && len(c.AESKey) == 43 && c.Secret != "" && c.AccountID != "" && c.ServicerID != ""
}

func (c WeComKFConfig) EffectiveReceptionMode() string {
	if strings.TrimSpace(c.ReceptionMode) == WeComKFReceptionModeAgentAssisted {
		return WeComKFReceptionModeAgentAssisted
	}
	return WeComKFReceptionModeHumanHandoff
}

func (c WeComKFConfig) IsAgentAssisted() bool {
	return c.EffectiveReceptionMode() == WeComKFReceptionModeAgentAssisted
}

func newDefaultWeComKFHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// weComKFHTTPClientFactory is a test seam for controller-initiated WeCom KF calls.
var weComKFHTTPClientFactory = newDefaultWeComKFHTTPClient

// SetWeComKFHTTPClientForTest swaps the HTTP client used by controller-triggered WeCom KF actions.
func SetWeComKFHTTPClientForTest(client *http.Client) func() {
	prev := weComKFHTTPClientFactory
	if client == nil {
		weComKFHTTPClientFactory = newDefaultWeComKFHTTPClient
	} else {
		weComKFHTTPClientFactory = func() *http.Client { return client }
	}
	return func() {
		weComKFHTTPClientFactory = prev
	}
}

func DefaultWeComKFHTTPClient() *http.Client {
	return weComKFHTTPClientFactory()
}

var weComKFWakeCh = make(chan struct{}, 1)

// WakeWeComKFInbox nudges the local sync worker after a durable callback write.
func WakeWeComKFInbox() {
	select {
	case weComKFWakeCh <- struct{}{}:
	default:
	}
}

// API errors must not include request URLs: access_token and Secret occur in query strings.
func weComKFRequest(ctx context.Context, client *http.Client, method, path string, query url.Values, body interface{}, target interface{}) error {
	var reader io.Reader
	if body != nil {
		b, err := common.Marshal(body)
		if err != nil {
			return errors.New("encode failed")
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://qyapi.weixin.qq.com/cgi-bin/"+path+"?"+query.Encode(), reader)
	if err != nil {
		return errors.New("request failed")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("upstream unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errors.New("upstream unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return errors.New("read failed")
	}
	if err := common.Unmarshal(data, target); err != nil {
		return errors.New("invalid upstream response")
	}
	return nil
}

var weComKFAuthCache struct {
	sync.Mutex
	fingerprint [32]byte
	token       string
	expires     time.Time
}

func invalidateWeComKFAccessToken() {
	weComKFAuthCache.Lock()
	weComKFAuthCache.expires = time.Time{}
	weComKFAuthCache.Unlock()
}

func weComKFAccessToken(ctx context.Context, cfg WeComKFConfig, client *http.Client) (string, error) {
	weComKFAuthCache.Lock()
	defer weComKFAuthCache.Unlock()
	fingerprint := sha256.Sum256([]byte(cfg.CorpID + "\x00" + cfg.Secret))
	if weComKFAuthCache.fingerprint == fingerprint && time.Now().Before(weComKFAuthCache.expires) {
		return weComKFAuthCache.token, nil
	}
	var auth struct {
		ErrCode     int    `json:"errcode"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := weComKFRequest(ctx, client, "GET", "gettoken", url.Values{"corpid": {cfg.CorpID}, "corpsecret": {cfg.Secret}}, nil, &auth); err != nil {
		return "", err
	}
	if auth.ErrCode != 0 || auth.AccessToken == "" {
		return "", errors.New("customer service authentication failed")
	}
	ttl := auth.ExpiresIn - 120
	if ttl < 0 {
		ttl = 0
	}
	if ttl > 7000 {
		ttl = 7000
	}
	weComKFAuthCache.fingerprint = fingerprint
	weComKFAuthCache.token = auth.AccessToken
	weComKFAuthCache.expires = time.Now().Add(time.Duration(ttl) * time.Second)
	return auth.AccessToken, nil
}

func SyncWeComKF(ctx context.Context, cfg WeComKFConfig, client *http.Client) (syncErr error) {
	row, err := model.ClaimWeComKF(cfg.AccountID, uuid.NewString())
	if err != nil || row == nil {
		return err
	}
	defer model.ReleaseWeComKF(row)
	accessToken, err := weComKFAccessToken(ctx, cfg, client)
	if err != nil {
		return err
	}
	// Already-saved feedback can be handed off and materialized even if a later sync page fails.
	defer func() {
		if ctx.Err() == nil {
			if err := processWeComKFMessages(ctx, cfg, client, accessToken, row); syncErr == nil {
				syncErr = err
			}
		}
	}()
	if !row.Pending && row.LastSync >= time.Now().Unix()-300 {
		return nil
	}
	cursor := row.Cursor
	for page := 0; page < 10; page++ {
		var result struct {
			ErrCode    int               `json:"errcode"`
			NextCursor string            `json:"next_cursor"`
			HasMore    int               `json:"has_more"`
			Messages   []json.RawMessage `json:"msg_list"`
		}
		// Prefer the callback token within its official ten-minute validity window.
		body := map[string]interface{}{"limit": 100, "open_kfid": cfg.AccountID}
		if cursor != "" {
			body["cursor"] = cursor
		}
		if row.CallbackToken != "" && row.TokenExpiresAt > time.Now().Unix() {
			body["token"] = row.CallbackToken
		}
		if err := weComKFRequest(ctx, client, "POST", "kf/sync_msg", url.Values{"access_token": {accessToken}}, body, &result); err != nil {
			return err
		}
		if result.ErrCode != 0 {
			if result.ErrCode == 45009 {
				model.BackoffWeComKF(row)
			}
			if result.ErrCode == 40014 || result.ErrCode == 42001 {
				invalidateWeComKFAccessToken()
			}
			return errors.New("customer service sync failed")
		}
		// Fresh or >72h idle accounts legitimately return an empty next_cursor with empty msg_list and has_more=0.
		if (result.NextCursor == "" && (result.HasMore != 0 || len(result.Messages) > 0)) || (result.HasMore != 0 && result.NextCursor == cursor) {
			return errors.New("invalid customer service cursor")
		}
		nextCursor := result.NextCursor
		if nextCursor == "" {
			nextCursor = cursor
		}
		messages := make([]model.WeComKFMessage, 0, len(result.Messages))
		var failedSends []model.WeComKFFailedSend
		for _, raw := range result.Messages {
			var identity struct {
				MessageID   string `json:"msgid"`
				AccountID   string `json:"open_kfid"`
				MessageType string `json:"msgtype"`
			}
			parsed := common.Unmarshal(raw, &identity) == nil
			// A conflicting declared account is never imported. Other malformed records
			// are retained in quarantine so a bad item cannot stall the entire cursor.
			if parsed && identity.AccountID != "" && identity.AccountID != cfg.AccountID {
				common.SysError("WeCom inbox rejected a cross-account message")
				continue
			}
			quarantined := !parsed || identity.MessageID == "" || (identity.AccountID == "" && identity.MessageType != "event")
			messageID := identity.MessageID
			if messageID == "" || len(messageID) > 128 {
				source := raw
				if identity.MessageID != "" {
					source = []byte(identity.MessageID)
				}
				hash := sha256.Sum256(append([]byte(cfg.AccountID+"\x00"), source...))
				messageID = "sha256:" + hex.EncodeToString(hash[:])
			}
			var mediaMessage weComKFMessagePayload
			_ = common.Unmarshal(raw, &mediaMessage)
			if !quarantined && identity.MessageType == "event" && mediaMessage.Event.EventType == "msg_send_fail" && mediaMessage.Event.FailMsgID != "" {
				if mediaMessage.Event.OpenKFID == "" || mediaMessage.Event.OpenKFID == cfg.AccountID {
					failedSends = append(failedSends, model.WeComKFFailedSend{
						WeChatMsgID:  mediaMessage.Event.FailMsgID,
						ProcessError: fmt.Sprintf("send_failed:%d", mediaMessage.Event.FailType),
					})
				}
			}
			mediaID, _ := mediaMessage.media()
			messages = append(messages, model.WeComKFMessage{
				HasMedia:    mediaID != "",
				MessageID:   messageID,
				AccountID:   cfg.AccountID,
				CustomerID:  mediaMessage.CustomerID,
				Origin:      mediaMessage.Origin,
				SendTime:    mediaMessage.SendTime,
				ReceivedAt:  time.Now().Unix(),
				Payload:     string(raw),
				Quarantined: quarantined,
			})
		}
		if err := model.SaveWeComKFPage(row, messages, nextCursor, result.HasMore == 0, failedSends...); err != nil {
			return err
		}
		cursor = nextCursor
		if result.HasMore == 0 {
			return nil
		}
	}
	return errors.New("customer service backlog remains")
}

func RunWeComKFInbox() {
	cfg := WeComKFConfiguration()
	if !cfg.CallbackReady() {
		return
	}
	client := newDefaultWeComKFHTTPClient()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		func() {
			defer func() {
				if r := recover(); r != nil {
					common.SysError("WeCom customer service inbox worker recovered from panic")
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			if err := SyncWeComKF(ctx, cfg, client); err != nil {
				common.SysError("WeCom customer service inbox synchronization failed; retrying")
			}
		}()
		select {
		case <-ticker.C:
		case <-weComKFWakeCh:
		}
	}
}
