package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func weComTestEnvelope(t *testing.T, text, corp string) (string, string, string) {
	key := []byte(strings.Repeat("k", 32))
	data := append([]byte(strings.Repeat("r", 16)), 0, 0, 0, 0)
	binary.BigEndian.PutUint32(data[16:20], uint32(len(text)))
	data = append(data, []byte(text+corp)...)
	pad := 32 - len(data)%32
	data = append(data, []byte(strings.Repeat(string(byte(pad)), pad))...)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	cipher.NewCBCEncrypter(block, key[:16]).CryptBlocks(data, data)
	encrypted := base64.StdEncoding.EncodeToString(data)
	parts := []string{"token", "1", "nonce", encrypted}
	sort.Strings(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "")))
	return strings.TrimSuffix(base64.StdEncoding.EncodeToString(key), "="), encrypted, hex.EncodeToString(sum[:])
}

func TestWeComCallbackValidation(t *testing.T) {
	key, encrypted, sig := weComTestEnvelope(t, "hello", "corp")
	body, err := DecryptWeComCallback("token", key, "corp", sig, "1", "nonce", encrypted)
	require.NoError(t, err)
	require.Equal(t, "hello", string(body))
	for _, tc := range []struct{ corp, sig, encrypted string }{
		{"other", sig, encrypted},
		{"corp", "wrong", encrypted},
		{"corp", sig, encrypted + "A"},
	} {
		_, err := DecryptWeComCallback("token", key, tc.corp, tc.sig, "1", "nonce", tc.encrypted)
		require.Error(t, err)
	}
	for _, text := range []string{"", strings.Repeat("x", 12), strings.Repeat("x", 100)} {
		key, e, s := weComTestEnvelope(t, text, "corp")
		b, err := DecryptWeComCallback("token", key, "corp", s, "1", "nonce", e)
		require.NoError(t, err)
		require.Equal(t, text, string(b))
	}
}

type weComTestTransport func(*http.Request) (*http.Response, error)

func (f weComTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func weComTestDB(t *testing.T) {
	t.Helper()
	invalidateWeComKFAccessToken()
	t.Cleanup(invalidateWeComKFAccessToken)
	old := model.DB
	t.Cleanup(func() { model.DB = old })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sql.Close() })
	require.NoError(t, db.AutoMigrate(&model.WeComKFMessage{}, &model.WeComKFInbox{}))
	model.DB = db
}

func TestWeComKFResumeAndDeduplicate(t *testing.T) {
	weComTestDB(t)
	cfg := WeComKFConfig{CorpID: "corp", Secret: "secret", AccountID: "account"}
	require.NoError(t, model.NotifyWeComKF("account", "", 0))
	calls := 0
	failed := false
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "qyapi.weixin.qq.com", r.URL.Host)
		body := `{"access_token":"test"}`
		if r.URL.Path != "/cgi-bin/gettoken" {
			calls++
			if calls == 2 {
				failed = true
				return nil, errors.New("network")
			}
			body = `{"next_cursor":"page1","has_more":1,"msg_list":[{"msgid":"one","open_kfid":"account","external_userid":"cust-1","origin":3,"send_time":1700000001,"msgtype":"text","text":{"content":"hello"}}]}`
			if failed {
				b, _ := io.ReadAll(r.Body)
				require.Contains(t, string(b), `"cursor":"page1"`)
				body = `{"next_cursor":"page2","has_more":0,"msg_list":[{"msgid":"one","open_kfid":"account","external_userid":"cust-1","origin":3,"send_time":1700000001},{"msgid":"two","msgtype":"event","origin":4,"send_time":1700000002}]}`
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	require.Error(t, SyncWeComKF(context.Background(), cfg, client))
	var state model.WeComKFInbox
	require.NoError(t, model.DB.First(&state).Error)
	require.Equal(t, "page1", state.Cursor)
	require.True(t, state.Pending)
	require.NoError(t, SyncWeComKF(context.Background(), cfg, client))
	messages, err := model.ListWeComKFMessages("account", 0)
	require.NoError(t, err)
	require.Len(t, messages, 2)
	require.Equal(t, "cust-1", messages[1].CustomerID)
	require.Equal(t, model.WeComKFOriginCustomer, messages[1].Origin)
	require.Equal(t, int64(1700000001), messages[1].SendTime)
	require.NoError(t, model.DB.First(&state).Error)
	require.Equal(t, "page2", state.Cursor)
	require.False(t, state.Pending)
	// Another callback during a sync must not be cleared by that sync finishing.
	require.NoError(t, model.NotifyWeComKF("account", "", 0))
	row, err := model.ClaimWeComKF("account", "lease")
	require.NoError(t, err)
	require.NotNil(t, row)
	require.NoError(t, model.NotifyWeComKF("account", "", 0))
	require.NoError(t, model.SaveWeComKFPage(row, nil, "page3", true))
	require.NoError(t, model.DB.First(&state).Error)
	require.True(t, state.Pending)
	// A second worker cannot claim or advance this account while the lease is held.
	second, err := model.ClaimWeComKF("account", "other")
	require.NoError(t, err)
	require.Nil(t, second)
	row.Lease = "other"
	require.Error(t, model.SaveWeComKFPage(row, nil, "bad", true))
}

func TestWeComKFRejectsCrossAccount(t *testing.T) {
	weComTestDB(t)
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		b := `{"access_token":"test"}`
		if r.Method == "POST" {
			b = `{"next_cursor":"x","msg_list":[{"msgid":"one","open_kfid":"another-account"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(b))}, nil
	})}
	require.NoError(t, SyncWeComKF(context.Background(), WeComKFConfig{AccountID: "account"}, client))
	msgs, err := model.ListWeComKFMessages("account", 0)
	require.NoError(t, err)
	require.Empty(t, msgs)
}

func TestWeComKFQuarantineTokenAndLeaseExpiry(t *testing.T) {
	weComTestDB(t)
	require.NoError(t, model.NotifyWeComKF("account", "short-lived-token", time.Now().Unix()))
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		b := `{"access_token":"test"}`
		if r.Method == "POST" {
			body, _ := io.ReadAll(r.Body)
			require.Contains(t, string(body), `"token":"short-lived-token"`)
			require.NotContains(t, string(body), `"cursor":""`)
			b = `{"next_cursor":"next","msg_list":[{"open_kfid":"account","msgtype":"text","text":{"content":"missing id"}},{"msgid":"good","open_kfid":"account"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(b))}, nil
	})}
	require.NoError(t, SyncWeComKF(context.Background(), WeComKFConfig{AccountID: "account"}, client))
	messages, err := model.ListWeComKFMessages("account", 0)
	require.NoError(t, err)
	require.Len(t, messages, 2)
	require.True(t, messages[1].Quarantined)
	require.Contains(t, messages[1].Payload, "missing id")
	var state model.WeComKFInbox
	require.NoError(t, model.DB.First(&state).Error)
	require.Equal(t, "next", state.Cursor)
	require.Empty(t, state.CallbackToken)
	require.NoError(t, model.NotifyWeComKF("account", "", 0))
	old, err := model.ClaimWeComKF("account", "old")
	require.NoError(t, err)
	require.NotNil(t, old)
	require.NoError(t, model.DB.Model(&model.WeComKFInbox{}).Where("account_id = ?", "account").Update("lease_until", time.Now().Unix()-1).Error)
	newer, err := model.ClaimWeComKF("account", "new")
	require.NoError(t, err)
	require.NotNil(t, newer)
	model.ReleaseWeComKF(old)
	require.Error(t, model.SaveWeComKFPage(old, nil, "bad", true))
	require.NoError(t, model.DB.First(&state).Error)
	require.Equal(t, "new", state.Lease)
	require.NoError(t, model.DB.Create(&model.WeComKFMessage{MessageID: "other", AccountID: "other"}).Error)
	scoped, err := model.ListWeComKFMessages("account", 0)
	require.NoError(t, err)
	require.Len(t, scoped, 2)
}

func TestWeComKFRateLimitBackoff(t *testing.T) {
	weComTestDB(t)
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		b := `{"access_token":"test"}`
		if r.Method == "POST" {
			b = `{"errcode":45009}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(b))}, nil
	})}
	require.Error(t, SyncWeComKF(context.Background(), WeComKFConfig{AccountID: "account"}, client))
	row, err := model.ClaimWeComKF("account", "new")
	require.NoError(t, err)
	require.Nil(t, row)
}

func TestWeComKFNotifyPreservesBackoffAndNewerToken(t *testing.T) {
	weComTestDB(t)
	now := time.Now().Unix()
	require.NoError(t, model.NotifyWeComKF("account", "newer-token", now-10))
	lease, err := model.ClaimWeComKF("account", "worker")
	require.NoError(t, err)
	require.NotNil(t, lease)
	model.BackoffWeComKF(lease)
	model.ReleaseWeComKF(lease)
	require.NoError(t, model.NotifyWeComKF("account", "replayed-token", now-100))
	var inbox model.WeComKFInbox
	require.NoError(t, model.DB.First(&inbox).Error)
	require.Equal(t, "newer-token", inbox.CallbackToken)
	require.Equal(t, now-10+600, inbox.TokenExpiresAt)
	require.Greater(t, inbox.NextAttempt, now)
	pausedUntil := inbox.NextAttempt
	require.NoError(t, model.NotifyWeComKF("account", "fresh-token", now))
	require.NoError(t, model.DB.First(&inbox).Error)
	require.Equal(t, "fresh-token", inbox.CallbackToken)
	require.Equal(t, pausedUntil, inbox.NextAttempt)
	row, err := model.ClaimWeComKF("account", "too-soon")
	require.NoError(t, err)
	require.Nil(t, row)
}

func TestWeComKFEmptyNextCursorOnFreshAndIdleAccount(t *testing.T) {
	weComTestDB(t)
	cfg := WeComKFConfig{CorpID: "corp", Secret: "secret", AccountID: "account"}
	require.NoError(t, model.NotifyWeComKF("account", "", 0))
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"access_token":"test"}`
		if r.Method == "POST" {
			body = `{"errcode":0,"next_cursor":"","has_more":0,"msg_list":[]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	require.NoError(t, SyncWeComKF(context.Background(), cfg, client))
	var state model.WeComKFInbox
	require.NoError(t, model.DB.First(&state).Error)
	require.False(t, state.Pending)
	require.Greater(t, state.LastSync, int64(0))

	// Idle account with an existing cursor must preserve cursor when WeCom returns empty next_cursor + empty msg_list.
	require.NoError(t, model.DB.Model(&model.WeComKFInbox{}).Where("account_id = ?", "account").Updates(map[string]interface{}{"cursor": "existing-cursor", "pending": true}).Error)
	require.NoError(t, SyncWeComKF(context.Background(), cfg, client))
	require.NoError(t, model.DB.First(&state).Error)
	require.Equal(t, "existing-cursor", state.Cursor)
	require.False(t, state.Pending)
}

func TestWeComKFSavePageNoOpUpdatePreservesLease(t *testing.T) {
	weComTestDB(t)
	require.NoError(t, model.NotifyWeComKF("account", "", 0))
	lease, err := model.ClaimWeComKF("account", "lease-1")
	require.NoError(t, err)
	require.NotNil(t, lease)
	require.NoError(t, model.SaveWeComKFPage(lease, nil, "same-cursor", true))
	require.NoError(t, model.SaveWeComKFPage(lease, nil, "same-cursor", true))
}

func TestWeComKFAsyncMsgSendFailReopensPending(t *testing.T) {
	weComTestDB(t)
	now := time.Now().Unix()
	dbMsgID, wechatMsgID := weComKFReplyMessageIDs("account", "cron-async-fail-1")
	require.NoError(t, model.DB.Create(&[]model.WeComKFMessage{
		{AccountID: "account", MessageID: "cust-1-m1", CustomerID: "cust-1", Origin: model.WeComKFOriginCustomer, SendTime: now - 300, Payload: `{"msgtype":"text","text":{"content":"need help"}}`, Processed: true},
		{AccountID: "account", MessageID: dbMsgID, CustomerID: "cust-1", Origin: model.WeComKFOriginAgentReply, SendTime: now - 200, Payload: `{"msgid":"` + wechatMsgID + `","text":{"content":"hello"}}`, Processed: true},
	}).Error)

	cfg := weComKFAgentTestConfig()
	require.NoError(t, model.NotifyWeComKF("account", "", 0))
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"errcode":0,"access_token":"test"}`
		if r.URL.Path == "/cgi-bin/kf/sync_msg" {
			body = `{"errcode":0,"next_cursor":"cur-fail","has_more":0,"msg_list":[{"msgid":"ev-1","open_kfid":"account","origin":4,"send_time":` +
				strings.TrimSpace(time.Now().Format("2006")) + `,"msgtype":"event","event":{"event_type":"msg_send_fail","open_kfid":"account","external_userid":"cust-1","fail_msgid":"` + wechatMsgID + `","fail_type":10}}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	require.NoError(t, SyncWeComKF(context.Background(), cfg, client))

	report, err := ListPendingWeComKFSessions(context.Background(), cfg, client, WeComKFPendingOptions{
		MinIdleSeconds: 60,
		Limit:          10,
		CheckLiveState: false,
	})
	require.NoError(t, err)
	require.Len(t, report.Sessions, 1)
	require.Equal(t, "cust-1", report.Sessions[0].CustomerID)
	require.Equal(t, "send_failed:10", report.Sessions[0].LastReplyError)
}
