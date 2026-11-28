package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

const (
	// ProviderCallbackPath receives account/SubApp-level webhooks (such as Tencent
	// Cloud VOD NotificationUrl) whose URL cannot vary per request.
	ProviderCallbackPath = constant.ProviderCallbackPath

	// TaskCallbackContextPrefix tags signed correlation tokens carried in
	// provider SessionContext fields.
	TaskCallbackContextPrefix = "beefapi:v1:"

	channelCallbackLivenessWindow = 30 * time.Minute
)

// ProviderCallbackEvent normalizes heterogeneous upstream webhook envelopes
// into the single correlation fact needed to wake or attach the local task.
type ProviderCallbackEvent struct {
	UpstreamID     string
	Status         string
	SessionContext string
	Challenge      string
	EventType      string
}

var (
	videoPollWakeupCh       = make(chan struct{}, 1)
	channelLastCallbackUnix sync.Map
)

// NotifyVideoPollWakeup nudges the poll coordinator so a newly woken task is
// dispatched on the next 20ms tick instead of waiting out the idle 1s gate.
func NotifyVideoPollWakeup() {
	select {
	case videoPollWakeupCh <- struct{}{}:
	default:
	}
}

func MarkChannelCallbackObserved(channelID int, at time.Time) {
	if channelID <= 0 {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	unixSec := at.Unix()
	channelLastCallbackUnix.Store(channelID, unixSec)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = model.RecordVideoPollChannelCallback(ctx, channelID, unixSec)
}

func ChannelHasRecentCallback(channelID int, now time.Time) bool {
	return ChannelHasRecentCallbackWithContext(context.Background(), channelID, now)
}

func ChannelHasRecentCallbackWithContext(parent context.Context, channelID int, now time.Time) bool {
	if channelID <= 0 {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	minUnix := nowUnix - int64(channelCallbackLivenessWindow/time.Second)
	if raw, ok := channelLastCallbackUnix.Load(channelID); ok {
		if lastUnix, ok := raw.(int64); ok && lastUnix >= minUnix && lastUnix <= nowUnix+60 {
			return true
		}
	}
	if parent == nil {
		parent = context.Background()
	}
	qctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	return model.HasRecentVideoPollChannelCallback(qctx, channelID, minUnix, nowUnix+60)
}

func ResetChannelCallbackStateForTest() {
	channelLastCallbackUnix.Range(func(key, _ any) bool {
		channelLastCallbackUnix.Delete(key)
		return true
	})
	for {
		select {
		case <-videoPollWakeupCh:
		default:
			return
		}
	}
}

// providerCallbackEventPayloadKeys maps each SDK-defined Tencent VOD / MPS
// EventType (vod/v20180717 EventContent & mps/v20190612 EventNotification) to
// the sub-object keys carrying TaskId, Status, and SessionContext.
var providerCallbackEventPayloadKeys = map[string][]string{
	"AigcVideoTaskComplete":       {"AigcVideoCompleteEvent", "AigcVideoTask"},
	"AigcImageTaskComplete":       {"AigcImageCompleteEvent", "AigcImageTask"},
	"SceneAigcImageCompleteEvent": {"SceneAigcImageCompleteEvent"},
	"ProcessMediaByMPSComplete":   {"ProcessMediaByMPSCompleteEvent"},
	"ProcedureStateChanged":       {"ProcedureStateChangeEvent"},
	"WorkflowTask":                {"WorkflowTaskEvent", "WorkflowTask"},
	"ScheduleTask":                {"ScheduleTaskEvent", "ScheduleTask"},
}

var untypedProviderCallbackPayloadKeys = deriveUntypedProviderCallbackPayloadKeys()

func deriveUntypedProviderCallbackPayloadKeys() []string {
	eventTypes := make([]string, 0, len(providerCallbackEventPayloadKeys))
	for eventType := range providerCallbackEventPayloadKeys {
		eventTypes = append(eventTypes, eventType)
	}
	sort.Strings(eventTypes)
	seen := make(map[string]struct{}, len(eventTypes)*2)
	out := make([]string, 0, len(eventTypes)*2)
	for _, eventType := range eventTypes {
		for _, payloadKey := range providerCallbackEventPayloadKeys[eventType] {
			if _, exists := seen[payloadKey]; exists {
				continue
			}
			seen[payloadKey] = struct{}{}
			out = append(out, payloadKey)
		}
	}
	return out
}

// ParseProviderCallbackPayload extracts the upstream task identity, status,
// SessionContext, and optional challenge from any supported provider webhook.
func ParseProviderCallbackPayload(body []byte) (ProviderCallbackEvent, error) {
	var raw map[string]any
	if err := common.Unmarshal(body, &raw); err != nil || raw == nil {
		return ProviderCallbackEvent{}, errors.New("invalid callback json")
	}

	ev := ProviderCallbackEvent{
		Challenge:      firstCallbackField(raw, false, "challenge"),
		EventType:      firstCallbackField(raw, false, "EventType", "event_type"),
		SessionContext: firstCallbackField(raw, false, "SessionContext", "session_context"),
	}

	payloadKeys := untypedProviderCallbackPayloadKeys
	if ev.EventType != "" {
		payloadKeys = providerCallbackEventPayloadKeys[ev.EventType]
	}
	for _, eventKey := range payloadKeys {
		if sub, ok := raw[eventKey].(map[string]any); ok && sub != nil {
			ev.UpstreamID = firstNonEmptyStr(ev.UpstreamID, firstCallbackField(sub, true, "TaskId", "task_id"))
			ev.Status = firstNonEmptyStr(ev.Status, firstCallbackField(sub, false, "Status", "status"))
			ev.SessionContext = firstNonEmptyStr(ev.SessionContext, firstCallbackField(sub, false, "SessionContext", "session_context"))
		}
	}

	ev.UpstreamID = firstNonEmptyStr(ev.UpstreamID, firstCallbackField(raw, true, "id", "task_id", "request_id", "TaskId"))
	ev.Status = firstNonEmptyStr(ev.Status, firstCallbackField(raw, false, "status", "task_status", "state", "Status"))

	if dataMap, ok := raw["data"].(map[string]any); ok && dataMap != nil {
		ev.UpstreamID = firstNonEmptyStr(ev.UpstreamID, firstCallbackField(dataMap, true, "task_id", "id", "request_id"))
		ev.Status = firstNonEmptyStr(ev.Status, firstCallbackField(dataMap, false, "task_status", "status", "state"))
	}

	return ev, nil
}

// IsActionableProviderCallbackEventType reports whether a named provider event
// is expected to carry a task ID. Non-task events on shared SubApp webhooks
// (such as VOD material upload/delete notifications) are acknowledged cleanly.
func IsActionableProviderCallbackEventType(eventType string) bool {
	trimmed := strings.TrimSpace(eventType)
	if trimmed == "" {
		return true
	}
	_, ok := providerCallbackEventPayloadKeys[trimmed]
	return ok
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstCallbackField(m map[string]any, allowIntID bool, keys ...string) string {
	for _, k := range keys {
		val, exists := m[k]
		if !exists || val == nil {
			continue
		}
		switch typed := val.(type) {
		case string:
			if trimmed := strings.TrimSpace(typed); trimmed != "" {
				return trimmed
			}
		case float64:
			if allowIntID && typed > 0 && typed == float64(int64(typed)) {
				return strconv.FormatInt(int64(typed), 10)
			}
		}
	}
	return ""
}

// SignedTaskCallbackContext builds a compact signed SessionContext token
// ("beefapi:v1:<taskID>:<attempt>:<sig>") echoed by account-level webhooks.
func SignedTaskCallbackContext(publicTaskID string, attempt int) string {
	publicTaskID = strings.TrimSpace(publicTaskID)
	if publicTaskID == "" || attempt < 0 {
		return ""
	}
	sig := SignVideoCallbackTaskAttempt(publicTaskID, attempt)
	if sig == "" {
		return ""
	}
	token := fmt.Sprintf("%s%s:%d:%s", TaskCallbackContextPrefix, publicTaskID, attempt, sig)
	if len(token) > 1000 {
		return ""
	}
	return token
}

// ParseSignedTaskCallbackContext verifies and unpacks a signed SessionContext token.
func ParseSignedTaskCallbackContext(raw string) (publicTaskID string, attempt int, ok bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, TaskCallbackContextPrefix) {
		return "", 0, false
	}
	rest := strings.TrimPrefix(raw, TaskCallbackContextPrefix)
	lastColon := strings.LastIndexByte(rest, ':')
	if lastColon <= 0 {
		return "", 0, false
	}
	sig := rest[lastColon+1:]
	head := rest[:lastColon]
	midColon := strings.LastIndexByte(head, ':')
	if midColon <= 0 {
		return "", 0, false
	}
	taskID := head[:midColon]
	attemptVal, err := strconv.Atoi(head[midColon+1:])
	if err != nil || attemptVal < 0 || taskID == "" || sig == "" {
		return "", 0, false
	}
	if !VerifyVideoCallbackAttemptSignature(taskID, attemptVal, sig) {
		return "", 0, false
	}
	return taskID, attemptVal, true
}

func SignProviderCallbackRoute(provider string) string {
	provider = strings.ToLower(strings.TrimSpace(provider))
	key := videoCallbackSigningKey()
	if key == "" || provider == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("provider:" + provider))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func VerifyProviderCallbackRouteSignature(provider, signature string) bool {
	expected := SignProviderCallbackRoute(provider)
	if expected == "" || signature == "" {
		return false
	}
	return hmac.Equal([]byte(expected), []byte(signature))
}

func ProviderCallbackURL(provider string) string {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return ""
	}
	base := VideoCallbackBaseURL()
	if base == "" {
		return ""
	}
	sig := SignProviderCallbackRoute(provider)
	if sig == "" {
		return ""
	}
	return base + ProviderCallbackPath + url.PathEscape(provider) + "?sig=" + url.QueryEscape(sig)
}

func WakeProviderCallbackByUpstreamID(ctx context.Context, provider, upstreamTaskID string) (model.Task, bool, error) {
	task, woke, err := model.WakeActivePollByUpstreamTaskID(ctx, provider, upstreamTaskID)
	if err == nil && task.ChannelId > 0 && (woke || model.IsIntermediateProviderCallbackStatus(model.VideoCallbackStatusFromContext(ctx))) {
		MarkChannelCallbackObserved(task.ChannelId, time.Now())
	}
	if err == nil && woke {
		NotifyVideoPollWakeup()
	}
	return task, woke, err
}
