package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	weComKFReplyWindowSeconds        int64 = 48 * 3600
	weComKFPendingWindowMarginSecond int64 = 300
	weComKFClaimStaleSeconds         int64 = 60
	weComKFMaxTextBytes                    = 2048
)

var (
	ErrWeComKFNotConfigured    = errors.New("customer service is not configured")
	ErrWeComKFReplyDisabled    = errors.New("automated replies require agent_assisted reception mode")
	ErrWeComKFInvalidInput     = errors.New("invalid customer service request")
	ErrWeComKFCustomerNotFound = errors.New("no recent customer message within 48h window")
	ErrWeComKFStaleSession     = errors.New("customer session changed since pending snapshot")
	ErrWeComKFReplyConflict    = errors.New("idempotency key reused with different payload")
	ErrWeComKFReplyInProgress  = errors.New("reply is already in progress")
	ErrWeComKFReplyUncertain   = errors.New("previous reply delivery status is uncertain")
	ErrWeComKFReplyFailed      = errors.New("previous reply failed asynchronously; inspect and use a new key or hand off")
	ErrWeComKFSessionEnded     = errors.New("customer service session has ended")
	ErrWeComKFUpstream         = errors.New("customer service upstream failed")
)

type WeComKFSessionNotReplyableError struct {
	ServiceState int
}

func (e WeComKFSessionNotReplyableError) Error() string {
	return fmt.Sprintf("customer service session state %d does not accept API replies", e.ServiceState)
}

type WeComKFUpstreamRejectedError struct {
	ErrCode int
}

func (e WeComKFUpstreamRejectedError) Error() string {
	return fmt.Sprintf("customer service rejected request (errcode %d)", e.ErrCode)
}

type weComKFCustomerLockEntry struct {
	mu   sync.Mutex
	refs int
}

var weComKFCustomerLocks = struct {
	mu      sync.Mutex
	entries map[string]*weComKFCustomerLockEntry
}{
	entries: make(map[string]*weComKFCustomerLockEntry),
}

// lockWeComKFCustomer serializes concurrent reply attempts for the same customer in-process.
func lockWeComKFCustomer(accountID, customerID string) func() {
	key := accountID + "\x00" + customerID
	weComKFCustomerLocks.mu.Lock()
	entry, ok := weComKFCustomerLocks.entries[key]
	if !ok {
		entry = &weComKFCustomerLockEntry{}
		weComKFCustomerLocks.entries[key] = entry
	}
	entry.refs++
	weComKFCustomerLocks.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		weComKFCustomerLocks.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(weComKFCustomerLocks.entries, key)
		}
		weComKFCustomerLocks.mu.Unlock()
	}
}

type WeComKFPendingOptions struct {
	MinIdleSeconds int64
	Limit          int
	ContextLimit   int
	CheckLiveState bool
}

type WeComKFPendingMessage struct {
	ID               int64  `json:"id"`
	MessageID        string `json:"message_id"`
	Origin           int    `json:"origin"`
	SendTime         int64  `json:"send_time"`
	ReceivedAt       int64  `json:"received_at"`
	Payload          string `json:"payload"`
	Processed        bool   `json:"processed"`
	ProcessError     string `json:"process_error,omitempty"`
	HasMedia         bool   `json:"has_media"`
	MediaUnavailable bool   `json:"media_unavailable"`
	MediaURL         string `json:"media_url,omitempty"`
	MediaName        string `json:"media_name,omitempty"`
	MediaType        string `json:"media_type,omitempty"`
	MediaSize        int64  `json:"media_size,omitempty"`
}

type WeComKFPendingSession struct {
	CustomerID                string                  `json:"customer_id"`
	ServiceState              *int                    `json:"service_state,omitempty"`
	LatestMessageID           int64                   `json:"latest_message_id"`
	LatestCustomerSendTime    int64                   `json:"latest_customer_send_time"`
	IdleSeconds               int64                   `json:"idle_seconds"`
	UnrepliedCustomerMessages int                     `json:"unreplied_customer_messages"`
	HasPendingMedia           bool                    `json:"has_pending_media"`
	LastReplyError            string                  `json:"last_reply_error,omitempty"`
	Messages                  []WeComKFPendingMessage `json:"messages"`
}

type WeComKFUncertainDelivery struct {
	CustomerID   string `json:"customer_id"`
	ID           int64  `json:"id"`
	MessageID    string `json:"message_id"`
	ProcessError string `json:"process_error"`
	ReceivedAt   int64  `json:"received_at"`
}

type WeComKFPendingReport struct {
	Sessions            []WeComKFPendingSession
	UncertainDeliveries []WeComKFUncertainDelivery
}

func isWeComKFReplyFailed(row model.WeComKFMessage) bool {
	return row.Origin == model.WeComKFOriginAgentReply && strings.HasPrefix(row.ProcessError, "send_failed:")
}

func isWeComKFReplyInFlight(row model.WeComKFMessage) bool {
	return row.Origin == model.WeComKFOriginAgentReply && !row.Processed && strings.HasPrefix(row.ProcessError, "sending:")
}

func isWeComKFReplyUncertain(row model.WeComKFMessage, now int64) bool {
	if row.Origin != model.WeComKFOriginAgentReply || row.Processed {
		return false
	}
	if row.ProcessError == "send_uncertain" {
		return true
	}
	return strings.HasPrefix(row.ProcessError, "sending:") && now-row.ReceivedAt > weComKFClaimStaleSeconds
}

func ListPendingWeComKFSessions(ctx context.Context, cfg WeComKFConfig, client *http.Client, opts WeComKFPendingOptions) (*WeComKFPendingReport, error) {
	if cfg.AccountID == "" {
		return nil, ErrWeComKFNotConfigured
	}
	if opts.MinIdleSeconds < 0 {
		opts.MinIdleSeconds = 0
	}
	if opts.Limit <= 0 || opts.Limit > 50 {
		opts.Limit = 20
	}
	if opts.ContextLimit <= 0 || opts.ContextLimit > 30 {
		opts.ContextLimit = 10
	}
	now := time.Now().Unix()
	since := now - weComKFReplyWindowSeconds
	rows, err := model.ListRecentWeComKFConversationMessages(cfg.AccountID, since, 2000)
	if err != nil {
		return nil, err
	}
	grouped := make(map[string][]model.WeComKFMessage)
	for _, row := range rows {
		if row.CustomerID == "" {
			continue
		}
		grouped[row.CustomerID] = append(grouped[row.CustomerID], row)
	}

	candidates := make([]WeComKFPendingSession, 0, len(grouped))
	uncertain := make([]WeComKFUncertainDelivery, 0)
	for customerID, list := range grouped {
		sort.Slice(list, func(i, j int) bool {
			if list[i].SendTime != list[j].SendTime {
				return list[i].SendTime < list[j].SendTime
			}
			return list[i].ID < list[j].ID
		})
		// Always surface any unresolved uncertain/stale delivery for this customer,
		// even if the customer sent newer messages afterward.
		for _, m := range list {
			if isWeComKFReplyUncertain(m, now) {
				uncertain = append(uncertain, WeComKFUncertainDelivery{
					CustomerID:   customerID,
					ID:           m.ID,
					MessageID:    m.MessageID,
					ProcessError: "send_uncertain",
					ReceivedAt:   m.ReceivedAt,
				})
			}
		}
		// Walk backward past async send_failed:* rows to find the latest effective turn.
		var effectiveLast *model.WeComKFMessage
		lastReplyError := ""
		for i := len(list) - 1; i >= 0; i-- {
			if isWeComKFReplyFailed(list[i]) {
				if lastReplyError == "" {
					lastReplyError = list[i].ProcessError
				}
				continue
			}
			effectiveLast = &list[i]
			break
		}
		if effectiveLast == nil {
			continue
		}
		if effectiveLast.Origin == model.WeComKFOriginHumanReply || effectiveLast.Origin == model.WeComKFOriginAgentReply {
			continue
		}
		if effectiveLast.Origin != model.WeComKFOriginCustomer {
			continue
		}
		idle := now - effectiveLast.SendTime
		if idle < 0 {
			idle = 0
		}
		if idle < opts.MinIdleSeconds {
			continue
		}
		if now-effectiveLast.SendTime >= weComKFReplyWindowSeconds-weComKFPendingWindowMarginSecond {
			continue
		}
		unrepliedCount := 0
		hasPendingMedia := false
		for i := len(list) - 1; i >= 0; i-- {
			if isWeComKFReplyFailed(list[i]) {
				continue
			}
			if list[i].Origin != model.WeComKFOriginCustomer {
				break
			}
			unrepliedCount++
			if list[i].HasMedia && list[i].MediaKey == "" && !list[i].MediaUnavailable {
				hasPendingMedia = true
			}
		}
		visible := make([]model.WeComKFMessage, 0, len(list))
		for _, m := range list {
			// Hide only fresh active (<60s) in-flight sends; keep stale/uncertain claims visible.
			if isWeComKFReplyInFlight(m) && !isWeComKFReplyUncertain(m, now) {
				continue
			}
			if isWeComKFReplyUncertain(m, now) {
				m.ProcessError = "send_uncertain"
			}
			visible = append(visible, m)
		}
		start := 0
		if len(visible) > opts.ContextLimit {
			start = len(visible) - opts.ContextLimit
		}
		window := visible[start:]
		msgs := make([]WeComKFPendingMessage, 0, len(window))
		for _, m := range window {
			mediaURL := ""
			if m.HasMedia {
				mediaURL = fmt.Sprintf("/api/support/wechat/feedback/%d/media", m.ID)
			}
			msgs = append(msgs, WeComKFPendingMessage{
				ID:               m.ID,
				MessageID:        m.MessageID,
				Origin:           m.Origin,
				SendTime:         m.SendTime,
				ReceivedAt:       m.ReceivedAt,
				Payload:          m.Payload,
				Processed:        m.Processed,
				ProcessError:     m.ProcessError,
				HasMedia:         m.HasMedia,
				MediaUnavailable: m.MediaUnavailable,
				MediaURL:         mediaURL,
				MediaName:        m.MediaName,
				MediaType:        m.MediaType,
				MediaSize:        m.MediaSize,
			})
		}
		candidates = append(candidates, WeComKFPendingSession{
			CustomerID:                customerID,
			LatestMessageID:           effectiveLast.ID,
			LatestCustomerSendTime:    effectiveLast.SendTime,
			IdleSeconds:               idle,
			UnrepliedCustomerMessages: unrepliedCount,
			HasPendingMedia:           hasPendingMedia,
			LastReplyError:            lastReplyError,
			Messages:                  msgs,
		})
	}

	sort.Slice(uncertain, func(i, j int) bool {
		if uncertain[i].ReceivedAt != uncertain[j].ReceivedAt {
			return uncertain[i].ReceivedAt < uncertain[j].ReceivedAt
		}
		return uncertain[i].ID < uncertain[j].ID
	})

	// Serve oldest waiting customers first.
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].LatestCustomerSendTime != candidates[j].LatestCustomerSendTime {
			return candidates[i].LatestCustomerSendTime < candidates[j].LatestCustomerSendTime
		}
		return candidates[i].LatestMessageID < candidates[j].LatestMessageID
	})

	if len(candidates) == 0 {
		return &WeComKFPendingReport{
			Sessions:            []WeComKFPendingSession{},
			UncertainDeliveries: uncertain,
		}, nil
	}

	if !opts.CheckLiveState || !cfg.CallbackReady() {
		if len(candidates) > opts.Limit {
			candidates = candidates[:opts.Limit]
		}
		return &WeComKFPendingReport{
			Sessions:            candidates,
			UncertainDeliveries: uncertain,
		}, nil
	}

	token, err := weComKFAccessToken(ctx, cfg, client)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWeComKFUpstream, err)
	}
	filtered := make([]WeComKFPendingSession, 0, opts.Limit)
	maxProbes := opts.Limit * 3
	if maxProbes < 20 {
		maxProbes = 20
	}
	if maxProbes > 60 {
		maxProbes = 60
	}
	probes := 0
	for _, item := range candidates {
		if len(filtered) >= opts.Limit || probes >= maxProbes {
			break
		}
		probes++
		state, _, err := getWeComKFServiceState(ctx, cfg, client, token, item.CustomerID)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrWeComKFUpstream, err)
		}
		// Only state 0 (unhandled) and state 1 (smart assistant) accept API replies.
		if state != 0 && state != 1 {
			continue
		}
		s := state
		item.ServiceState = &s
		filtered = append(filtered, item)
	}
	return &WeComKFPendingReport{
		Sessions:            filtered,
		UncertainDeliveries: uncertain,
	}, nil
}

type WeComKFReplyRequest struct {
	CustomerID              string `json:"customer_id"`
	Text                    string `json:"text"`
	IdempotencyKey          string `json:"idempotency_key"`
	ExpectedLatestMessageID int64  `json:"expected_latest_message_id,omitempty"`
}

type WeComKFReplyResult struct {
	ID          int64  `json:"id"`
	MessageID   string `json:"message_id"`
	WeChatMsgID string `json:"wechat_msgid"`
	Duplicate   bool   `json:"duplicate"`
	SendTime    int64  `json:"send_time"`
}

func isValidWeComKFIdempotencyKey(key string) bool {
	if len(key) < 8 || len(key) > 64 {
		return false
	}
	for i := 0; i < len(key); i++ {
		ch := key[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == ':' || ch == '-' {
			continue
		}
		return false
	}
	return true
}

func weComKFReplyMessageIDs(accountID, idempotencyKey string) (dbMsgID string, wechatMsgID string) {
	sum := sha256.Sum256([]byte(accountID + "\x00" + idempotencyKey))
	// WeCom kf/send_msg msgid must be <= 32 alphanumeric chars.
	wechatMsgID = hex.EncodeToString(sum[:16])
	dbMsgID = "reply:" + wechatMsgID
	return dbMsgID, wechatMsgID
}

type weComKFAgentReplyPayload struct {
	MsgID          string `json:"msgid"`
	OpenKFID       string `json:"open_kfid"`
	ExternalUserID string `json:"external_userid"`
	Origin         int    `json:"origin"`
	Source         string `json:"source"`
	SendTime       int64  `json:"send_time"`
	MsgType        string `json:"msgtype"`
	Text           struct {
		Content string `json:"content"`
	} `json:"text"`
	IdempotencyKey string `json:"idempotency_key"`
}

func SendWeComKFTextReply(ctx context.Context, cfg WeComKFConfig, client *http.Client, req WeComKFReplyRequest) (*WeComKFReplyResult, error) {
	if !cfg.CallbackReady() {
		return nil, ErrWeComKFNotConfigured
	}
	if !cfg.IsAgentAssisted() {
		return nil, ErrWeComKFReplyDisabled
	}
	req.CustomerID = strings.TrimSpace(req.CustomerID)
	req.Text = strings.TrimSpace(req.Text)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	if req.CustomerID == "" || len(req.CustomerID) > 128 || req.Text == "" || len(req.Text) > weComKFMaxTextBytes || !utf8.ValidString(req.Text) || !isValidWeComKFIdempotencyKey(req.IdempotencyKey) || req.ExpectedLatestMessageID < 0 {
		return nil, ErrWeComKFInvalidInput
	}

	unlock := lockWeComKFCustomer(cfg.AccountID, req.CustomerID)
	defer unlock()

	now := time.Now().Unix()
	latestCust, err := model.GetLatestWeComKFCustomerMessage(cfg.AccountID, req.CustomerID, now-weComKFReplyWindowSeconds+60)
	if err != nil {
		return nil, err
	}
	if latestCust == nil {
		return nil, ErrWeComKFCustomerNotFound
	}

	dbMsgID, wechatMsgID := weComKFReplyMessageIDs(cfg.AccountID, req.IdempotencyKey)
	payloadObj := weComKFAgentReplyPayload{
		MsgID:          wechatMsgID,
		OpenKFID:       cfg.AccountID,
		ExternalUserID: req.CustomerID,
		Origin:         model.WeComKFOriginAgentReply,
		Source:         "agent_reply",
		SendTime:       now,
		MsgType:        "text",
		IdempotencyKey: req.IdempotencyKey,
	}
	payloadObj.Text.Content = req.Text
	payloadBytes, err := common.Marshal(payloadObj)
	if err != nil {
		return nil, err
	}

	claim := &model.WeComKFMessage{
		MessageID:  dbMsgID,
		AccountID:  cfg.AccountID,
		CustomerID: req.CustomerID,
		Origin:     model.WeComKFOriginAgentReply,
		SendTime:   now,
		ReceivedAt: now,
		Payload:    string(payloadBytes),
		Processed:  false,
	}
	existing, claimed, err := model.ClaimWeComKFReply(claim)
	if err != nil {
		return nil, err
	}
	if !claimed {
		var existingPayload weComKFAgentReplyPayload
		if existing.Origin != model.WeComKFOriginAgentReply || existing.CustomerID != req.CustomerID || common.UnmarshalJsonStr(existing.Payload, &existingPayload) != nil || existingPayload.Text.Content != req.Text {
			return nil, ErrWeComKFReplyConflict
		}
		if existing.Processed && existing.ProcessError == "" {
			return &WeComKFReplyResult{
				ID:          existing.ID,
				MessageID:   existing.MessageID,
				WeChatMsgID: existingPayload.MsgID,
				Duplicate:   true,
				SendTime:    existing.SendTime,
			}, nil
		}
		if strings.HasPrefix(existing.ProcessError, "send_failed:") {
			return nil, ErrWeComKFReplyFailed
		}
		if existing.ProcessError == "send_uncertain" {
			return nil, ErrWeComKFReplyUncertain
		}
		if strings.HasPrefix(existing.ProcessError, "sending:") && now-existing.ReceivedAt > weComKFClaimStaleSeconds {
			if markErr := model.MarkWeComKFReplyError(cfg.AccountID, existing.ID, "send_uncertain"); markErr != nil {
				common.SysError("WeCom KF failed to fence stale sending claim")
			}
			return nil, ErrWeComKFReplyUncertain
		}
		return nil, ErrWeComKFReplyInProgress
	}

	releaseClaim := func() {
		if delErr := model.DeleteWeComKFReplyClaim(cfg.AccountID, claim.ID); delErr != nil {
			common.SysError("WeCom KF failed to release aborted reply claim")
		}
	}

	// Prevent overlapping workers with distinct idempotency keys from double-replying the same customer.
	inFlight, err := model.HasActiveWeComKFReplyInFlight(cfg.AccountID, req.CustomerID, claim.MessageID, now-weComKFClaimStaleSeconds)
	if err != nil {
		releaseClaim()
		return nil, err
	}
	if inFlight {
		releaseClaim()
		return nil, ErrWeComKFReplyInProgress
	}

	// Optional optimistic concurrency guard against new customer follow-ups or parallel replies.
	if req.ExpectedLatestMessageID > 0 {
		latestConv, convErr := model.GetLatestWeComKFConversationMessageExcluding(cfg.AccountID, req.CustomerID, claim.MessageID, now-weComKFReplyWindowSeconds)
		if convErr != nil {
			releaseClaim()
			return nil, convErr
		}
		if latestConv == nil || latestConv.ID != req.ExpectedLatestMessageID {
			releaseClaim()
			return nil, ErrWeComKFStaleSession
		}
	}

	token, err := weComKFAccessToken(ctx, cfg, client)
	if err != nil {
		releaseClaim()
		return nil, fmt.Errorf("%w: %v", ErrWeComKFUpstream, err)
	}

	// Never collide with human reception or ended/queued sessions.
	state, _, err := getWeComKFServiceState(ctx, cfg, client, token, req.CustomerID)
	if err != nil {
		releaseClaim()
		return nil, fmt.Errorf("%w: %v", ErrWeComKFUpstream, err)
	}
	if state != 0 && state != 1 {
		releaseClaim()
		return nil, WeComKFSessionNotReplyableError{ServiceState: state}
	}

	body := map[string]interface{}{
		"touser":    req.CustomerID,
		"open_kfid": cfg.AccountID,
		"msgid":     wechatMsgID,
		"msgtype":   "text",
		"text":      map[string]string{"content": req.Text},
	}
	var resp struct {
		ErrCode int    `json:"errcode"`
		MsgID   string `json:"msgid"`
	}
	if err := weComKFRequest(ctx, client, "POST", "kf/send_msg", url.Values{"access_token": {token}}, body, &resp); err != nil {
		// Delivery outcome is ambiguous on network/timeout errors; keep reservation fenced.
		if markErr := model.MarkWeComKFReplyError(cfg.AccountID, claim.ID, "send_uncertain"); markErr != nil {
			common.SysError("WeCom KF failed to mark uncertain reply status")
		}
		return nil, fmt.Errorf("%w: %v", ErrWeComKFUpstream, err)
	}
	if resp.ErrCode != 0 {
		if resp.ErrCode == 40014 || resp.ErrCode == 42001 {
			invalidateWeComKFAccessToken()
		}
		releaseClaim()
		return nil, WeComKFUpstreamRejectedError{ErrCode: resp.ErrCode}
	}
	if resp.MsgID != "" {
		payloadObj.MsgID = resp.MsgID
	}
	sentAt := time.Now().Unix()
	if sentAt < latestCust.SendTime {
		sentAt = latestCust.SendTime
	}
	payloadObj.SendTime = sentAt
	finalBytes, err := common.Marshal(payloadObj)
	if err != nil {
		finalBytes = payloadBytes
	}
	if err := model.CompleteWeComKFReply(cfg.AccountID, claim.ID, string(finalBytes), sentAt); err != nil {
		common.SysError("WeCom KF failed to finalize delivered reply; fencing as uncertain")
		if markErr := model.MarkWeComKFReplyError(cfg.AccountID, claim.ID, "send_uncertain"); markErr != nil {
			common.SysError("WeCom KF failed to fence unfinalized reply")
		}
		return nil, err
	}
	return &WeComKFReplyResult{
		ID:          claim.ID,
		MessageID:   claim.MessageID,
		WeChatMsgID: payloadObj.MsgID,
		Duplicate:   false,
		SendTime:    sentAt,
	}, nil
}

type WeComKFHandoffResult struct {
	Status       string `json:"status"`
	ServiceState int    `json:"service_state"`
	ServicerID   string `json:"servicer_id"`
}

func HandoffWeComKFCustomer(ctx context.Context, cfg WeComKFConfig, client *http.Client, customerID string) (*WeComKFHandoffResult, error) {
	if !cfg.CallbackReady() {
		return nil, ErrWeComKFNotConfigured
	}
	customerID = strings.TrimSpace(customerID)
	if customerID == "" || len(customerID) > 128 {
		return nil, ErrWeComKFInvalidInput
	}
	latestCust, err := model.GetLatestWeComKFCustomerMessage(cfg.AccountID, customerID, time.Now().Unix()-weComKFReplyWindowSeconds+60)
	if err != nil {
		return nil, err
	}
	if latestCust == nil {
		return nil, ErrWeComKFCustomerNotFound
	}
	token, err := weComKFAccessToken(ctx, cfg, client)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWeComKFUpstream, err)
	}
	state, currentServicer, err := getWeComKFServiceState(ctx, cfg, client, token, customerID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWeComKFUpstream, err)
	}
	if state == 3 {
		owner := currentServicer
		if owner == "" {
			owner = cfg.ServicerID
		}
		return &WeComKFHandoffResult{Status: "already_human", ServiceState: 3, ServicerID: owner}, nil
	}
	if state == 4 {
		return nil, ErrWeComKFSessionEnded
	}
	if err := transferWeComKFToHuman(ctx, cfg, client, token, customerID); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWeComKFUpstream, err)
	}
	return &WeComKFHandoffResult{Status: "transferred", ServiceState: 3, ServicerID: cfg.ServicerID}, nil
}
