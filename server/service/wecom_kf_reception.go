package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var errWeComKFMediaTooLarge = errors.New("media exceeds size limit")

type weComKFMessagePayload struct {
	AccountID  string `json:"open_kfid"`
	CustomerID string `json:"external_userid"`
	SendTime   int64  `json:"send_time"`
	Origin     int    `json:"origin"`
	Type       string `json:"msgtype"`
	Text       struct {
		Content string `json:"content"`
	} `json:"text"`
	Image struct {
		MediaID string `json:"media_id"`
	} `json:"image"`
	File struct {
		MediaID string `json:"media_id"`
	} `json:"file"`
	Voice struct {
		MediaID string `json:"media_id"`
	} `json:"voice"`
	Video struct {
		MediaID string `json:"media_id"`
	} `json:"video"`
	Event struct {
		EventType string `json:"event_type"`
		OpenKFID  string `json:"open_kfid"`
		FailMsgID string `json:"fail_msgid"`
		FailType  int    `json:"fail_type"`
	} `json:"event"`
}

func (m weComKFMessagePayload) media() (string, int64) {
	switch m.Type {
	case "image":
		return m.Image.MediaID, 10 << 20
	case "voice":
		return m.Voice.MediaID, 2 << 20
	case "video":
		return m.Video.MediaID, 10 << 20
	case "file":
		return m.File.MediaID, 20 << 20
	}
	return "", 0
}

func weComKFMediaStore() *LocalObjectStore {
	dir := os.Getenv("WECOM_KF_MEDIA_DIR")
	if dir == "" {
		dir = filepath.Join("data", "wecom-kf")
	}
	return NewLocalObjectStore(dir)
}

type weComKFMedia struct {
	Key, Type, Name string
	Size            int64
}

func sanitizeWeComKFAttachmentName(raw string) string {
	clean := strings.ReplaceAll(raw, "\\", "/")
	name := filepath.Base(clean)
	if name == "" || name == "." || name == ".." || name == "/" || len(name) > 200 {
		return "attachment"
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] == 0x7f {
			return "attachment"
		}
	}
	return name
}

func downloadWeComKFMedia(ctx context.Context, client *http.Client, token, account, msgID, mediaID string, maxBytes int64) (weComKFMedia, error) {
	query := url.Values{"access_token": {token}, "media_id": {mediaID}}
	// Always request bounded, 16-byte-aligned chunks, including for media requiring Range.
	const chunkSize int64 = 1 << 20
	safeClient := *client
	safeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	safeClient.Timeout = 30 * time.Second // The outer worker context still caps all work at 60 seconds.
	var data []byte
	var headers http.Header
	var total int64
	for offset := int64(0); ; {
		req, err := http.NewRequestWithContext(ctx, "GET", "https://qyapi.weixin.qq.com/cgi-bin/media/get?"+query.Encode(), nil)
		if err != nil {
			return weComKFMedia{}, errors.New("media request failed")
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+chunkSize-1))
		resp, err := safeClient.Do(req)
		if err != nil {
			return weComKFMedia{}, errors.New("media unavailable")
		}
		limit := maxBytes
		if resp.StatusCode == http.StatusPartialContent {
			limit = chunkSize
		}
		part, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		resp.Body.Close()
		if err != nil || len(part) == 0 {
			return weComKFMedia{}, errors.New("invalid media size")
		}
		if int64(len(part)) > limit || int64(len(data))+int64(len(part)) > maxBytes {
			return weComKFMedia{}, errWeComKFMediaTooLarge
		}
		if offset == 0 {
			headers = resp.Header.Clone()
		}
		rangeHeader := resp.Header.Get("Content-Range")
		if resp.StatusCode == http.StatusOK && offset == 0 && rangeHeader == "" {
			// Servers may ignore Range for small files and send the complete object.
			data = part
			break
		}
		// WeCom returns HTTP 200 with a full-object Content-Range when Range covers the entire file.
		fullObjectOK := resp.StatusCode == http.StatusOK && offset == 0 && rangeHeader != ""
		if resp.StatusCode != http.StatusPartialContent && !fullObjectOK {
			return weComKFMedia{}, errors.New("media unavailable")
		}
		var start, end, size int64
		n, scanErr := fmt.Sscanf(rangeHeader, "bytes %d-%d/%d", &start, &end, &size)
		if scanErr != nil || n != 3 || rangeHeader != fmt.Sprintf("bytes %d-%d/%d", start, end, size) || start != offset || end < start || end >= size || size <= 0 || end-start+1 != int64(len(part)) || (total != 0 && total != size) {
			return weComKFMedia{}, errors.New("invalid media range")
		}
		if fullObjectOK && end+1 != size {
			return weComKFMedia{}, errors.New("invalid media range")
		}
		if size > maxBytes {
			return weComKFMedia{}, errWeComKFMediaTooLarge
		}
		data = append(data, part...)
		total = size
		offset = end + 1
		if offset == total {
			break
		}
		if offset%16 != 0 {
			return weComKFMedia{}, errors.New("invalid media range alignment")
		}
	}
	// WeCom errors arrive as JSON with HTTP 200. A customer JSON file is valid.
	var apiError struct {
		ErrCode  *int   `json:"errcode"`
		VideoURL string `json:"video_url"`
	}
	if len(data) <= 64<<10 && common.Unmarshal(data, &apiError) == nil && (apiError.ErrCode != nil || apiError.VideoURL != "") && headers.Get("Content-Disposition") == "" {
		if apiError.ErrCode != nil && (*apiError.ErrCode == 40014 || *apiError.ErrCode == 42001) {
			invalidateWeComKFAccessToken()
		}
		return weComKFMedia{}, errors.New("media unavailable")
	}
	contentType := http.DetectContentType(data)
	if m, _, e := mime.ParseMediaType(headers.Get("Content-Type")); e == nil {
		contentType = m
	}
	_, params, _ := mime.ParseMediaType(headers.Get("Content-Disposition"))
	name := sanitizeWeComKFAttachmentName(params["filename"])
	hash := sha256.Sum256([]byte(account + "\x00" + msgID + "\x00" + mediaID))
	key := "wecom-kf/" + hex.EncodeToString(hash[:])
	object, err := weComKFMediaStore().Put(ctx, key, bytes.NewReader(data), contentType)
	if err != nil {
		return weComKFMedia{}, errors.New("media storage failed")
	}
	return weComKFMedia{Key: key, Type: contentType, Name: name, Size: object.SizeBytes}, nil
}

func getWeComKFServiceState(ctx context.Context, cfg WeComKFConfig, client *http.Client, token, customer string) (int, string, error) {
	body := map[string]interface{}{"open_kfid": cfg.AccountID, "external_userid": customer}
	var state struct {
		ErrCode        int    `json:"errcode"`
		State          *int   `json:"service_state"`
		ServicerUserID string `json:"servicer_userid"`
	}
	if err := weComKFRequest(ctx, client, "POST", "kf/service_state/get", url.Values{"access_token": {token}}, body, &state); err != nil {
		return -1, "", err
	}
	if state.ErrCode == 40014 || state.ErrCode == 42001 {
		invalidateWeComKFAccessToken()
	}
	if state.ErrCode != 0 || state.State == nil {
		return -1, "", errors.New("reception state unavailable")
	}
	if *state.State < 0 || *state.State > 4 {
		return -1, "", errors.New("invalid reception state")
	}
	return *state.State, state.ServicerUserID, nil
}

func transferWeComKFToHuman(ctx context.Context, cfg WeComKFConfig, client *http.Client, token, customer string) error {
	var agents struct {
		ErrCode int `json:"errcode"`
		Agents  []struct {
			UserID string `json:"userid"`
			Status *int   `json:"status"`
		} `json:"servicer_list"`
	}
	if err := weComKFRequest(ctx, client, "GET", "kf/servicer/list", url.Values{"access_token": {token}, "open_kfid": {cfg.AccountID}}, nil, &agents); err != nil {
		return err
	}
	if agents.ErrCode == 40014 || agents.ErrCode == 42001 {
		invalidateWeComKFAccessToken()
	}
	if agents.ErrCode != 0 {
		return errors.New("configured receptionist unavailable")
	}
	foundReady := false
	for _, agent := range agents.Agents {
		if agent.UserID == cfg.ServicerID && agent.Status != nil && *agent.Status == 0 {
			foundReady = true
			break
		}
	}
	if !foundReady {
		return errors.New("configured receptionist unavailable")
	}
	body := map[string]interface{}{
		"open_kfid":       cfg.AccountID,
		"external_userid": customer,
		"service_state":   3,
		"servicer_userid": cfg.ServicerID,
	}
	var result struct {
		ErrCode int `json:"errcode"`
	}
	if err := weComKFRequest(ctx, client, "POST", "kf/service_state/trans", url.Values{"access_token": {token}}, body, &result); err != nil {
		return err
	}
	if result.ErrCode == 40014 || result.ErrCode == 42001 {
		invalidateWeComKFAccessToken()
	}
	if result.ErrCode == 95016 {
		// A simultaneous native acceptance/state change wins; re-check next pass.
		return errors.New("reception changed")
	}
	if result.ErrCode != 0 {
		return errors.New("human reception unavailable")
	}
	return nil
}

func assignWeComKFHuman(ctx context.Context, cfg WeComKFConfig, client *http.Client, token, customer string) error {
	state, _, err := getWeComKFServiceState(ctx, cfg, client, token, customer)
	if err != nil {
		return err
	}
	// Never steal a conversation from another agent or reopen an ended session.
	if state == 3 || state == 4 {
		return nil
	}
	return transferWeComKFToHuman(ctx, cfg, client, token, customer)
}

func processWeComKFMessages(ctx context.Context, cfg WeComKFConfig, client *http.Client, token string, lease *model.WeComKFInbox) error {
	if cfg.ServicerID == "" {
		return nil
	}
	rows, err := model.PendingWeComKFMessages(cfg.AccountID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Re-check lease before each external call; the worker budget is below lease TTL.
		if err := model.UpdateWeComKFWork(lease, row.ID, map[string]interface{}{"process_error": ""}); err != nil {
			return err
		}
		var msg weComKFMessagePayload
		if row.Quarantined || common.UnmarshalJsonStr(row.Payload, &msg) != nil {
			if err := model.UpdateWeComKFWork(lease, row.ID, map[string]interface{}{"processed": true, "process_error": "quarantined"}); err != nil {
				return err
			}
			continue
		}
		updates := map[string]interface{}{"processed": true, "process_after": 0, "process_error": ""}
		mediaID, limit := msg.media()
		updates["has_media"] = mediaID != ""
		// Materialize media even if reception is offline; the three-day media window is finite.
		if mediaID != "" && row.MediaKey == "" && !row.MediaUnavailable {
			asset, e := downloadWeComKFMedia(ctx, client, token, cfg.AccountID, row.MessageID, mediaID, limit)
			if e != nil {
				msgTime := msg.SendTime
				if msgTime <= 0 {
					msgTime = row.ReceivedAt
				}
				if errors.Is(e, errWeComKFMediaTooLarge) {
					updates["media_unavailable"] = true
					updates["process_error"] = "media_too_large"
				} else if msgTime > 0 && msgTime < time.Now().Unix()-3*24*3600 {
					updates["media_unavailable"] = true
					updates["process_error"] = "media_expired"
				} else {
					updates["processed"] = false
					updates["process_error"] = "media_pending"
				}
			} else {
				updates["media_key"] = asset.Key
				updates["media_type"] = asset.Type
				updates["media_name"] = asset.Name
				updates["media_size"] = asset.Size
			}
		}
		// In default human_handoff mode, hand off recent customer messages immediately.
		// In agent_assisted mode, leave sessions in state 0/1 so scheduled agent reply/handoff
		// can inspect and answer before optionally transferring to human reception.
		if !cfg.IsAgentAssisted() && msg.Origin == model.WeComKFOriginCustomer && msg.CustomerID != "" && msg.SendTime > time.Now().Unix()-weComKFReplyWindowSeconds {
			if e := assignWeComKFHuman(ctx, cfg, client, token, msg.CustomerID); e != nil {
				updates["processed"] = false
				updates["process_error"] = "reception_pending"
			}
		}
		if updates["processed"] == false {
			updates["process_after"] = time.Now().Unix() + 30
		}
		if err := model.UpdateWeComKFWork(lease, row.ID, updates); err != nil {
			return err
		}
	}
	return nil
}

func OpenWeComKFMedia(ctx context.Context, key string) (io.ReadCloser, error) {
	body, _, err := weComKFMediaStore().Get(ctx, key)
	return body, err
}
