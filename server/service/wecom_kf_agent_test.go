package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func weComKFAgentTestConfig() WeComKFConfig {
	return WeComKFConfig{
		CorpID:        "corp",
		Secret:        "secret",
		Token:         "token",
		AESKey:        strings.Repeat("k", 43),
		AccountID:     "account",
		ServicerID:    "servicer-1",
		ReceptionMode: WeComKFReceptionModeAgentAssisted,
	}
}

func TestWeComKFPendingSessionsFilterOrderAndZeroUpstreamWhenEmpty(t *testing.T) {
	weComTestDB(t)
	cfg := weComKFAgentTestConfig()

	// Zero local candidates must not hit WeCom API at all.
	emptyClient := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected upstream request %s when no local candidates exist", r.URL.Path)
		return nil, nil
	})}
	emptyReport, err := ListPendingWeComKFSessions(context.Background(), cfg, emptyClient, WeComKFPendingOptions{
		MinIdleSeconds: 60,
		Limit:          10,
		ContextLimit:   5,
		CheckLiveState: true,
	})
	require.NoError(t, err)
	require.Empty(t, emptyReport.Sessions)
	require.Empty(t, emptyReport.UncertainDeliveries)

	now := time.Now().Unix()
	rows := []model.WeComKFMessage{
		// cust-oldest: two unreplied messages, oldest waiting, state 0 -> SHOULD APPEAR FIRST.
		{AccountID: "account", MessageID: "m1", CustomerID: "cust-oldest", Origin: model.WeComKFOriginCustomer, SendTime: now - 400, Payload: `{"msgtype":"text","text":{"content":"first"}}`, Processed: true},
		{AccountID: "account", MessageID: "m2", CustomerID: "cust-oldest", Origin: model.WeComKFOriginCustomer, SendTime: now - 300, HasMedia: true, Payload: `{"msgtype":"image"}`, Processed: false},
		// cust-second: agent replied earlier, customer followed up 120s ago, state 1 -> SHOULD APPEAR SECOND.
		{AccountID: "account", MessageID: "m3", CustomerID: "cust-second", Origin: model.WeComKFOriginCustomer, SendTime: now - 600, Payload: `{"msgtype":"text","text":{"content":"hi"}}`, Processed: true},
		{AccountID: "account", MessageID: "reply:old", CustomerID: "cust-second", Origin: model.WeComKFOriginAgentReply, SendTime: now - 500, Payload: `{"msgtype":"text","text":{"content":"reply"}}`, Processed: true},
		{AccountID: "account", MessageID: "m4", CustomerID: "cust-second", Origin: model.WeComKFOriginCustomer, SendTime: now - 120, Payload: `{"msgtype":"text","text":{"content":"follow up"}}`, Processed: true},
		// cust-too-fresh: sent 10s ago (< minIdle=60) -> EXCLUDED.
		{AccountID: "account", MessageID: "m5", CustomerID: "cust-too-fresh", Origin: model.WeComKFOriginCustomer, SendTime: now - 10, Payload: `{"msgtype":"text","text":{"content":"typing"}}`, Processed: true},
		// cust-replied: already answered by human -> EXCLUDED.
		{AccountID: "account", MessageID: "m6", CustomerID: "cust-replied", Origin: model.WeComKFOriginCustomer, SendTime: now - 200, Payload: `{"msgtype":"text","text":{"content":"q"}}`, Processed: true},
		{AccountID: "account", MessageID: "m7", CustomerID: "cust-replied", Origin: model.WeComKFOriginHumanReply, SendTime: now - 150, Payload: `{"msgtype":"text","text":{"content":"a"}}`, Processed: true},
		// cust-uncertain: previous reply had uncertain delivery -> SURFACED in uncertain_deliveries, NOT auto-replied.
		{AccountID: "account", MessageID: "m8", CustomerID: "cust-uncertain", Origin: model.WeComKFOriginCustomer, SendTime: now - 250, Payload: `{"msgtype":"text","text":{"content":"q"}}`, Processed: true},
		{AccountID: "account", MessageID: "reply:unc", CustomerID: "cust-uncertain", Origin: model.WeComKFOriginAgentReply, SendTime: now - 240, ReceivedAt: now - 240, Payload: `{}`, Processed: false, ProcessError: "send_uncertain"},
		// cust-stale-sending: crashed worker left sending:<nonce> > 60s ago, followed by a newer customer message ->
		// BOTH surfaced in uncertain_deliveries AND visible in session messages (with normalized send_uncertain)!
		{AccountID: "account", MessageID: "m8b", CustomerID: "cust-stale-sending", Origin: model.WeComKFOriginCustomer, SendTime: now - 220, Payload: `{}`, Processed: true},
		{AccountID: "account", MessageID: "reply:stale", CustomerID: "cust-stale-sending", Origin: model.WeComKFOriginAgentReply, SendTime: now - 210, ReceivedAt: now - 210, Payload: `{}`, Processed: false, ProcessError: "sending:oldnonce"},
		{AccountID: "account", MessageID: "m8c", CustomerID: "cust-stale-sending", Origin: model.WeComKFOriginCustomer, SendTime: now - 90, Payload: `{"msgtype":"text","text":{"content":"ping?"}}`, Processed: true},
		// cust-human-owned: live service_state == 3 -> EXCLUDED by live check.
		{AccountID: "account", MessageID: "m9", CustomerID: "cust-human-owned", Origin: model.WeComKFOriginCustomer, SendTime: now - 500, Payload: `{"msgtype":"text","text":{"content":"need human"}}`, Processed: true},
		// cust-expired: older than 48h minus safety margin -> EXCLUDED.
		{AccountID: "account", MessageID: "m10", CustomerID: "cust-expired", Origin: model.WeComKFOriginCustomer, SendTime: now - (48*3600 - 120), Payload: `{"msgtype":"text","text":{"content":"old"}}`, Processed: true},
		// other-account -> EXCLUDED.
		{AccountID: "other", MessageID: "m11", CustomerID: "cust-other", Origin: model.WeComKFOriginCustomer, SendTime: now - 200, Payload: `{}`, Processed: true},
	}
	require.NoError(t, model.DB.Create(&rows).Error)

	states := map[string]int{
		"cust-oldest":        0,
		"cust-second":        1,
		"cust-stale-sending": 0,
		"cust-human-owned":   3,
	}
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/cgi-bin/gettoken" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"access_token":"tok","expires_in":7200}`))}, nil
		}
		require.Equal(t, "/cgi-bin/kf/service_state/get", r.URL.Path)
		var req struct {
			ExternalUserID string `json:"external_userid"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		st, ok := states[req.ExternalUserID]
		require.True(t, ok, "unexpected state lookup for %s", req.ExternalUserID)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"service_state":` + string(rune('0'+st)) + `}`))}, nil
	})}

	report, err := ListPendingWeComKFSessions(context.Background(), cfg, client, WeComKFPendingOptions{
		MinIdleSeconds: 60,
		Limit:          10,
		ContextLimit:   5,
		CheckLiveState: true,
	})
	require.NoError(t, err)
	require.Len(t, report.Sessions, 3)
	require.Len(t, report.UncertainDeliveries, 2)
	require.Equal(t, "cust-uncertain", report.UncertainDeliveries[0].CustomerID)
	require.Equal(t, "cust-stale-sending", report.UncertainDeliveries[1].CustomerID)
	require.Equal(t, "send_uncertain", report.UncertainDeliveries[1].ProcessError)

	require.Equal(t, "cust-oldest", report.Sessions[0].CustomerID)
	require.NotNil(t, report.Sessions[0].ServiceState)
	require.Equal(t, 0, *report.Sessions[0].ServiceState)
	require.Equal(t, 2, report.Sessions[0].UnrepliedCustomerMessages)
	require.True(t, report.Sessions[0].HasPendingMedia)
	require.Len(t, report.Sessions[0].Messages, 2)

	require.Equal(t, "cust-second", report.Sessions[1].CustomerID)
	require.NotNil(t, report.Sessions[1].ServiceState)
	require.Equal(t, 1, *report.Sessions[1].ServiceState)
	require.Equal(t, 1, report.Sessions[1].UnrepliedCustomerMessages)
	require.False(t, report.Sessions[1].HasPendingMedia)
	require.Len(t, report.Sessions[1].Messages, 3)

	require.Equal(t, "cust-stale-sending", report.Sessions[2].CustomerID)
	require.Len(t, report.Sessions[2].Messages, 3)
	require.Equal(t, "send_uncertain", report.Sessions[2].Messages[1].ProcessError)
}

func TestWeComKFSendTextReplyModeGateIdempotencyAndSnapshotGuard(t *testing.T) {
	weComTestDB(t)
	cfg := weComKFAgentTestConfig()
	now := time.Now().Unix()
	custRows := []model.WeComKFMessage{
		{AccountID: "account", MessageID: "c1", CustomerID: "cust-1", Origin: model.WeComKFOriginCustomer, SendTime: now - 120, Payload: `{"msgtype":"text","text":{"content":"hello"}}`, Processed: true},
		{AccountID: "account", MessageID: "c2", CustomerID: "cust-2", Origin: model.WeComKFOriginCustomer, SendTime: now - 120, Payload: `{"msgtype":"text","text":{"content":"hello 2"}}`, Processed: true},
	}
	require.NoError(t, model.DB.Create(&custRows).Error)

	// Default human_handoff mode must refuse automated replies without hitting upstream.
	humanCfg := cfg
	humanCfg.ReceptionMode = WeComKFReceptionModeHumanHandoff
	_, err := SendWeComKFTextReply(context.Background(), humanCfg, nil, WeComKFReplyRequest{
		CustomerID:     "cust-1",
		Text:           "blocked in human mode",
		IdempotencyKey: "triage-human-mode-block",
	})
	require.ErrorIs(t, err, ErrWeComKFReplyDisabled)

	sends := 0
	var lastSentMsgID string
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"access_token":"tok","expires_in":7200}`))}, nil
		case "/cgi-bin/kf/service_state/get":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"service_state":0}`))}, nil
		case "/cgi-bin/kf/send_msg":
			sends++
			var body struct {
				ToUser   string `json:"touser"`
				OpenKFID string `json:"open_kfid"`
				MsgID    string `json:"msgid"`
				MsgType  string `json:"msgtype"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "cust-1", body.ToUser)
			require.Equal(t, "account", body.OpenKFID)
			require.Equal(t, "text", body.MsgType)
			require.Len(t, body.MsgID, 32)
			lastSentMsgID = body.MsgID
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"msgid":"` + body.MsgID + `"}`))}, nil
		}
		t.Fatalf("unexpected path %s", r.URL.Path)
		return nil, nil
	})}

	// 1. Happy path send with matching expected_latest_message_id succeeds.
	res, err := SendWeComKFTextReply(context.Background(), cfg, client, WeComKFReplyRequest{
		CustomerID:              "cust-1",
		Text:                    "您好，这边帮您查一下。",
		IdempotencyKey:          "triage-20261202-cust1-1",
		ExpectedLatestMessageID: custRows[0].ID,
	})
	require.NoError(t, err)
	require.False(t, res.Duplicate)
	require.Equal(t, lastSentMsgID, res.WeChatMsgID)
	require.Equal(t, 1, sends)

	// 2. Exact duplicate retry with same key + same expected_latest_message_id STILL returns duplicate=true.
	dup, err := SendWeComKFTextReply(context.Background(), cfg, client, WeComKFReplyRequest{
		CustomerID:              "cust-1",
		Text:                    "您好，这边帮您查一下。",
		IdempotencyKey:          "triage-20261202-cust1-1",
		ExpectedLatestMessageID: custRows[0].ID,
	})
	require.NoError(t, err)
	require.True(t, dup.Duplicate)
	require.Equal(t, res.ID, dup.ID)
	require.Equal(t, 1, sends)

	// 3. Second overlapping worker with DIFFERENT key and stale expected_latest_message_id is rejected as stale_session.
	_, err = SendWeComKFTextReply(context.Background(), cfg, client, WeComKFReplyRequest{
		CustomerID:              "cust-1",
		Text:                    "second worker reply",
		IdempotencyKey:          "triage-20261202-cust1-other-worker",
		ExpectedLatestMessageID: custRows[0].ID,
	})
	require.ErrorIs(t, err, ErrWeComKFStaleSession)
	require.Equal(t, 1, sends)

	// 4. Reusing the same idempotency_key with different text OR different customer returns conflict.
	_, err = SendWeComKFTextReply(context.Background(), cfg, client, WeComKFReplyRequest{
		CustomerID:     "cust-1",
		Text:           "different text",
		IdempotencyKey: "triage-20261202-cust1-1",
	})
	require.ErrorIs(t, err, ErrWeComKFReplyConflict)

	_, err = SendWeComKFTextReply(context.Background(), cfg, client, WeComKFReplyRequest{
		CustomerID:     "cust-2",
		Text:           "您好，这边帮您查一下。",
		IdempotencyKey: "triage-20261202-cust1-1",
	})
	require.ErrorIs(t, err, ErrWeComKFReplyConflict)

	// 5. Active in-flight claim for cust-2 blocks a different idempotency_key for cust-2.
	require.NoError(t, model.DB.Create(&model.WeComKFMessage{
		AccountID: "account", MessageID: "reply:otherworker", CustomerID: "cust-2", Origin: model.WeComKFOriginAgentReply,
		SendTime: now, ReceivedAt: now, Processed: false, ProcessError: "sending:other-nonce", Payload: `{}`,
	}).Error)
	_, err = SendWeComKFTextReply(context.Background(), cfg, client, WeComKFReplyRequest{
		CustomerID:     "cust-2",
		Text:           "concurrent reply",
		IdempotencyKey: "triage-20261202-cust2-new",
	})
	require.ErrorIs(t, err, ErrWeComKFReplyInProgress)

	// 6. Input validation & 48h window check.
	_, err = SendWeComKFTextReply(context.Background(), cfg, client, WeComKFReplyRequest{
		CustomerID:     "cust-1",
		Text:           strings.Repeat("a", 2049),
		IdempotencyKey: "triage-20261202-oversize",
	})
	require.ErrorIs(t, err, ErrWeComKFInvalidInput)

	_, err = SendWeComKFTextReply(context.Background(), cfg, client, WeComKFReplyRequest{
		CustomerID:     "unknown-cust",
		Text:           "hello",
		IdempotencyKey: "triage-20261202-unknown",
	})
	require.ErrorIs(t, err, ErrWeComKFCustomerNotFound)
}

func TestWeComKFSendTextReplyHumanCollisionStaleClaimAndUncertainFencing(t *testing.T) {
	weComTestDB(t)
	cfg := weComKFAgentTestConfig()
	now := time.Now().Unix()
	require.NoError(t, model.DB.Create(&model.WeComKFMessage{
		AccountID: "account", MessageID: "c1", CustomerID: "cust-1", Origin: model.WeComKFOriginCustomer, SendTime: now - 120, Payload: `{}`, Processed: true,
	}).Error)

	// Human takeover (state=3) must refuse without calling send_msg and clean up claim.
	humanClient := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"access_token":"tok","expires_in":7200}`))}, nil
		case "/cgi-bin/kf/service_state/get":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"service_state":3}`))}, nil
		default:
			t.Fatalf("send_msg must not be called when human owns session")
			return nil, nil
		}
	})}
	_, err := SendWeComKFTextReply(context.Background(), cfg, humanClient, WeComKFReplyRequest{
		CustomerID:     "cust-1",
		Text:           "hello",
		IdempotencyKey: "triage-human-guard-1",
	})
	var notReplyable WeComKFSessionNotReplyableError
	require.ErrorAs(t, err, &notReplyable)
	require.Equal(t, 3, notReplyable.ServiceState)

	// Stale sending claim (>60s old) transitions to send_uncertain on retry instead of hanging forever.
	staleDBID, _ := weComKFReplyMessageIDs("account", "triage-stale-sending-1")
	require.NoError(t, model.DB.Create(&model.WeComKFMessage{
		AccountID: "account", MessageID: staleDBID, CustomerID: "cust-1", Origin: model.WeComKFOriginAgentReply,
		SendTime: now - 90, ReceivedAt: now - 90, Processed: false, ProcessError: "sending:crashednonce",
		Payload: `{"text":{"content":"hello"}}`,
	}).Error)
	_, err = SendWeComKFTextReply(context.Background(), cfg, humanClient, WeComKFReplyRequest{
		CustomerID:     "cust-1",
		Text:           "hello",
		IdempotencyKey: "triage-stale-sending-1",
	})
	require.ErrorIs(t, err, ErrWeComKFReplyUncertain)

	// Network timeout during send_msg fences the claim as send_uncertain.
	timeoutClient := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"access_token":"tok","expires_in":7200}`))}, nil
		case "/cgi-bin/kf/service_state/get":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"service_state":0}`))}, nil
		case "/cgi-bin/kf/send_msg":
			return nil, errors.New("connection reset by peer")
		}
		return nil, nil
	})}
	_, err = SendWeComKFTextReply(context.Background(), cfg, timeoutClient, WeComKFReplyRequest{
		CustomerID:     "cust-1",
		Text:           "hello",
		IdempotencyKey: "triage-timeout-fence-1",
	})
	require.ErrorIs(t, err, ErrWeComKFUpstream)

	_, err = SendWeComKFTextReply(context.Background(), cfg, timeoutClient, WeComKFReplyRequest{
		CustomerID:     "cust-1",
		Text:           "hello",
		IdempotencyKey: "triage-timeout-fence-1",
	})
	require.ErrorIs(t, err, ErrWeComKFReplyUncertain)

	// Explicit upstream errcode rejection cleans up claim.
	rejectClient := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"access_token":"tok","expires_in":7200}`))}, nil
		case "/cgi-bin/kf/service_state/get":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"service_state":0}`))}, nil
		case "/cgi-bin/kf/send_msg":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":95018}`))}, nil
		}
		return nil, nil
	})}
	_, err = SendWeComKFTextReply(context.Background(), cfg, rejectClient, WeComKFReplyRequest{
		CustomerID:     "cust-1",
		Text:           "hello",
		IdempotencyKey: "triage-reject-cleanup-1",
	})
	var rejected WeComKFUpstreamRejectedError
	require.ErrorAs(t, err, &rejected)
	require.Equal(t, 95018, rejected.ErrCode)
	var remaining int64
	dbID, _ := weComKFReplyMessageIDs("account", "triage-reject-cleanup-1")
	require.NoError(t, model.DB.Model(&model.WeComKFMessage{}).Where("message_id = ?", dbID).Count(&remaining).Error)
	require.Equal(t, int64(0), remaining)
}

func TestWeComKFHandoffCustomerStatesSingleLookupAndActualServicer(t *testing.T) {
	weComTestDB(t)
	cfg := weComKFAgentTestConfig()
	now := time.Now().Unix()
	require.NoError(t, model.DB.Create(&model.WeComKFMessage{
		AccountID: "account", MessageID: "c1", CustomerID: "cust-1", Origin: model.WeComKFOriginCustomer, SendTime: now - 100, Payload: `{}`, Processed: true,
	}).Error)

	currentState := 0
	currentServicer := ""
	stateLookups := 0
	transCalls := 0
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"access_token":"tok","expires_in":7200}`))}, nil
		case "/cgi-bin/kf/service_state/get":
			stateLookups++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"service_state":` + string(rune('0'+currentState)) + `,"servicer_userid":"` + currentServicer + `"}`))}, nil
		case "/cgi-bin/kf/servicer/list":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"servicer_list":[{"department_id":2},{"userid":"servicer-2","status":0},{"userid":"servicer-1","status":0}]}`))}, nil
		case "/cgi-bin/kf/service_state/trans":
			transCalls++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
		}
		return nil, nil
	})}

	res, err := HandoffWeComKFCustomer(context.Background(), cfg, client, "cust-1")
	require.NoError(t, err)
	require.Equal(t, "transferred", res.Status)
	require.Equal(t, 3, res.ServiceState)
	require.Equal(t, "servicer-1", res.ServicerID)
	require.Equal(t, 1, stateLookups, "HandoffWeComKFCustomer must query service_state/get only once")
	require.Equal(t, 1, transCalls)

	currentState = 3
	currentServicer = "servicer-2"
	res, err = HandoffWeComKFCustomer(context.Background(), cfg, client, "cust-1")
	require.NoError(t, err)
	require.Equal(t, "already_human", res.Status)
	require.Equal(t, "servicer-2", res.ServicerID)
	require.Equal(t, 1, transCalls)

	currentState = 4
	_, err = HandoffWeComKFCustomer(context.Background(), cfg, client, "cust-1")
	require.ErrorIs(t, err, ErrWeComKFSessionEnded)

	_, err = HandoffWeComKFCustomer(context.Background(), cfg, client, "unknown")
	require.ErrorIs(t, err, ErrWeComKFCustomerNotFound)
}
