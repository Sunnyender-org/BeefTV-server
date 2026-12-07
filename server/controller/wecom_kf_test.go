package controller

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type controllerTestTransport func(*http.Request) (*http.Response, error)

func (f controllerTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWeComKFUnconfiguredIsClosed(t *testing.T) {
	t.Setenv("WECOM_KF_SECRET", "")
	t.Setenv("WECOM_KF_FEEDBACK_TOKEN", "")
	t.Setenv("WECOM_KF_REPLY_TOKEN", "")
	for _, tc := range []struct {
		method  string
		handler gin.HandlerFunc
	}{
		{"GET", WeComKFCallback},
		{"GET", WeComKFFeedback},
		{"GET", WeComKFPending},
		{"POST", WeComKFReply},
		{"POST", WeComKFHandoff},
	} {
		r := gin.New()
		r.Handle(tc.method, "/api/support/wechat", tc.handler)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/support/wechat", strings.NewReader("{}")))
		require.Equal(t, 503, w.Code)
	}
}

func TestWeComKFCallbackRequiresReceptionConfiguration(t *testing.T) {
	for name, value := range map[string]string{
		"WECOM_KF_CORP_ID":     "corp",
		"WECOM_KF_SECRET":      "synthetic-secret",
		"WECOM_KF_TOKEN":       "token",
		"WECOM_KF_AES_KEY":     strings.Repeat("k", 43),
		"WECOM_KF_ACCOUNT_ID":  "account",
		"WECOM_KF_SERVICER_ID": "",
	} {
		t.Setenv(name, value)
	}
	r := gin.New()
	r.GET("/callback", WeComKFCallback)
	r.POST("/callback", WeComKFCallback)
	for _, method := range []string{"GET", "POST"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/callback", strings.NewReader("<xml/>")))
		require.Equal(t, 503, w.Code)
	}
}

func TestWeComKFCallbackHandshakeAndDurability(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.WeComKFInbox{}))
	key := []byte(strings.Repeat("k", 32))
	for name, value := range map[string]string{
		"WECOM_KF_CORP_ID":     "corp",
		"WECOM_KF_SECRET":      "synthetic-secret",
		"WECOM_KF_TOKEN":       "token",
		"WECOM_KF_AES_KEY":     strings.TrimSuffix(base64.StdEncoding.EncodeToString(key), "="),
		"WECOM_KF_ACCOUNT_ID":  "account",
		"WECOM_KF_SERVICER_ID": "servicer-1",
	} {
		t.Setenv(name, value)
	}
	signed := func(plain string) (string, string) {
		data := append([]byte(strings.Repeat("r", 16)), 0, 0, 0, 0)
		binary.BigEndian.PutUint32(data[16:20], uint32(len(plain)))
		data = append(data, []byte(plain+"corp")...)
		pad := 32 - len(data)%32
		data = append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
		block, _ := aes.NewCipher(key)
		cipher.NewCBCEncrypter(block, key[:16]).CryptBlocks(data, data)
		encrypted := base64.StdEncoding.EncodeToString(data)
		parts := []string{"token", "1", "nonce", encrypted}
		sort.Strings(parts)
		hash := sha1.Sum([]byte(strings.Join(parts, "")))
		query := url.Values{
			"msg_signature": {hex.EncodeToString(hash[:])},
			"timestamp":     {"1"},
			"nonce":         {"nonce"},
			"echostr":       {encrypted},
		}
		return query.Encode(), encrypted
	}
	r := gin.New()
	r.GET("/callback", WeComKFCallback)
	r.POST("/callback", WeComKFCallback)
	query, _ := signed("verified")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/callback?"+query, nil))
	require.Equal(t, 200, w.Code)
	require.Equal(t, "verified", w.Body.String())
	query, encrypted := signed("<xml><MsgType>event</MsgType><Event>kf_msg_or_event</Event><OpenKfId>account</OpenKfId></xml>")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/callback?"+query, strings.NewReader("<xml><Encrypt>"+encrypted+"</Encrypt></xml>")))
	require.Equal(t, 200, w.Code)
	require.Equal(t, "success", w.Body.String())
	var inbox model.WeComKFInbox
	require.NoError(t, db.First(&inbox).Error)
	require.True(t, inbox.Pending)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/callback?"+query+"x", nil))
	require.Equal(t, 403, w.Code)
}

func TestWeComKFFeedbackAuthAndIncrementalIsolation(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.WeComKFMessage{}))
	secret := strings.Repeat("s", 32)
	t.Setenv("WECOM_KF_FEEDBACK_TOKEN", secret)
	t.Setenv("WECOM_KF_ACCOUNT_ID", "account")
	rows := []model.WeComKFMessage{
		{MessageID: "one", AccountID: "account", Payload: `{"text":{"content":"bug"}}`},
		{MessageID: "other", AccountID: "other", Payload: "private"},
	}
	for i := 0; i < 51; i++ {
		rows = append(rows, model.WeComKFMessage{MessageID: fmt.Sprintf("m%d", i), AccountID: "account", Payload: "{}"})
	}
	require.NoError(t, db.Create(&rows).Error)
	r := gin.New()
	r.GET("/feedback", WeComKFFeedback)
	request := func(query, auth string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/feedback"+query, nil)
		req.Header.Set("Authorization", auth)
		r.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, 401, request("", "").Code)
	require.Equal(t, 401, request("", "Bearer wrong").Code)
	require.Equal(t, 400, request("?after=-1", "Bearer "+secret).Code)
	require.Equal(t, 400, request("?after=abc", "Bearer "+secret).Code)
	var page struct {
		Data []model.WeComKFMessage `json:"data"`
		Next int64                  `json:"next_after"`
		More bool                   `json:"has_more"`
	}
	w := request("", "Bearer "+secret)
	require.Equal(t, 200, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &page))
	require.Len(t, page.Data, 50)
	require.True(t, page.More)
	for _, row := range page.Data {
		require.Equal(t, "account", row.AccountID)
	}
	firstNext := page.Next
	w = request(fmt.Sprintf("?after=%d", firstNext), "Bearer "+secret)
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &page))
	require.Len(t, page.Data, 2)
	require.False(t, page.More)
	require.Greater(t, page.Data[0].ID, firstNext)
	w = request(fmt.Sprintf("?after=%d", page.Next), "Bearer "+secret)
	lastNext := page.Next
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &page))
	require.Empty(t, page.Data)
	require.Equal(t, lastNext, page.Next)
	t.Setenv("WECOM_KF_FEEDBACK_TOKEN", "short")
	require.Equal(t, 503, request("", "Bearer short").Code)
}

func TestWeComKFFeedbackMediaPrivateAndAccountScoped(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.WeComKFMessage{}))
	dir := t.TempDir()
	t.Setenv("WECOM_KF_MEDIA_DIR", dir)
	t.Setenv("WECOM_KF_ACCOUNT_ID", "account")
	secret := strings.Repeat("s", 32)
	t.Setenv("WECOM_KF_FEEDBACK_TOKEN", secret)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "saved"), []byte("image-bytes"), 0600))
	rows := []model.WeComKFMessage{
		{MessageID: "mine", AccountID: "account", HasMedia: true, MediaKey: "saved", MediaName: "bug.png", MediaSize: 11},
		{MessageID: "private", AccountID: "other", HasMedia: true, MediaKey: "saved", MediaSize: 11},
		{MessageID: "pending", AccountID: "account", HasMedia: true},
		{MessageID: "expired", AccountID: "account", HasMedia: true, MediaUnavailable: true},
	}
	require.NoError(t, db.Create(&rows).Error)
	r := gin.New()
	r.GET("/feedback/:id/media", WeComKFFeedbackMedia)
	get := func(id int64, auth bool) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", fmt.Sprintf("/feedback/%d/media", id), nil)
		if auth {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		r.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, 401, get(rows[0].ID, false).Code)
	require.Equal(t, 404, get(rows[1].ID, true).Code)
	require.Equal(t, 503, get(rows[2].ID, true).Code)
	require.Equal(t, 410, get(rows[3].ID, true).Code)
	w := get(rows[0].ID, true)
	require.Equal(t, 200, w.Code)
	require.Equal(t, "image-bytes", w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	require.Contains(t, w.Header().Get("Content-Disposition"), "attachment")
}

func TestWeComKFPendingReplyAndHandoffTokenIsolationAndFlow(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.WeComKFMessage{}, &model.WeComKFInbox{}))

	readToken := strings.Repeat("r", 32)
	writeToken := strings.Repeat("w", 32)
	for k, v := range map[string]string{
		"WECOM_KF_CORP_ID":        "corp",
		"WECOM_KF_SECRET":         "synthetic-secret",
		"WECOM_KF_TOKEN":          "callback-token",
		"WECOM_KF_AES_KEY":        strings.Repeat("k", 43),
		"WECOM_KF_ACCOUNT_ID":     "account",
		"WECOM_KF_SERVICER_ID":    "servicer-1",
		"WECOM_KF_RECEPTION_MODE": service.WeComKFReceptionModeAgentAssisted,
		"WECOM_KF_FEEDBACK_TOKEN": readToken,
		"WECOM_KF_REPLY_TOKEN":    writeToken,
	} {
		t.Setenv(k, v)
	}

	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.WeComKFMessage{
		AccountID:  "account",
		MessageID:  "cust-msg-1",
		CustomerID: "cust-1",
		Origin:     model.WeComKFOriginCustomer,
		SendTime:   now - 120,
		Payload:    `{"msgtype":"text","text":{"content":"发票怎么开"}}`,
		Processed:  true,
	}).Error)

	state := 0
	mockClient := &http.Client{Transport: controllerTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"access_token":"tok","expires_in":7200}`))}, nil
		case "/cgi-bin/kf/service_state/get":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"errcode":0,"service_state":%d}`, state)))}, nil
		case "/cgi-bin/kf/send_msg":
			var req struct {
				MsgID string `json:"msgid"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"msgid":"` + req.MsgID + `"}`))}, nil
		case "/cgi-bin/kf/servicer/list":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"servicer_list":[{"userid":"servicer-1","status":0}]}`))}, nil
		case "/cgi-bin/kf/service_state/trans":
			state = 3
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
		}
		t.Fatalf("unexpected upstream path: %s", r.URL.Path)
		return nil, nil
	})}
	t.Cleanup(service.SetWeComKFHTTPClientForTest(mockClient))

	r := gin.New()
	r.GET("/api/support/wechat/pending", WeComKFPending)
	r.POST("/api/support/wechat/reply", WeComKFReply)
	r.POST("/api/support/wechat/handoff", WeComKFHandoff)

	// 1. Read-only token accesses /pending, NOT /reply or /handoff.
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/support/wechat/pending?min_idle_seconds=60", nil)
	req.Header.Set("Authorization", "Bearer "+readToken)
	r.ServeHTTP(w, req)
	require.Equal(t, 200, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	var pendingResp struct {
		Success       bool                            `json:"success"`
		ReceptionMode string                          `json:"reception_mode"`
		ReplyEnabled  bool                            `json:"reply_enabled"`
		PendingCount  int                             `json:"pending_count"`
		Data          []service.WeComKFPendingSession `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &pendingResp))
	require.True(t, pendingResp.Success)
	require.Equal(t, service.WeComKFReceptionModeAgentAssisted, pendingResp.ReceptionMode)
	require.True(t, pendingResp.ReplyEnabled)
	require.Equal(t, 1, pendingResp.PendingCount)
	require.Equal(t, "cust-1", pendingResp.Data[0].CustomerID)

	// Read-only token must be rejected on write endpoints (401).
	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/support/wechat/reply", strings.NewReader(`{"customer_id":"cust-1","text":"hi","idempotency_key":"key-12345678"}`))
	req.Header.Set("Authorization", "Bearer "+readToken)
	r.ServeHTTP(w, req)
	require.Equal(t, 401, w.Code)

	// Write token must NOT be accepted on read-only /pending (401).
	w = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/support/wechat/pending", nil)
	req.Header.Set("Authorization", "Bearer "+writeToken)
	r.ServeHTTP(w, req)
	require.Equal(t, 401, w.Code)

	// 2. Write token sends reply via /reply.
	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/support/wechat/reply", strings.NewReader(`{"customer_id":"cust-1","text":"请前往控制台开票","idempotency_key":"cron-20261202-1"}`))
	req.Header.Set("Authorization", "Bearer "+writeToken)
	r.ServeHTTP(w, req)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"duplicate":false`)

	// Conflict on same idempotency key with different text -> 409.
	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/support/wechat/reply", strings.NewReader(`{"customer_id":"cust-1","text":"other","idempotency_key":"cron-20261202-1"}`))
	req.Header.Set("Authorization", "Bearer "+writeToken)
	r.ServeHTTP(w, req)
	require.Equal(t, 409, w.Code)
	require.Contains(t, w.Body.String(), `"idempotency_conflict"`)

	// 3. Handoff transfers to human (200), then subsequent reply returns 409 session_not_replyable.
	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/support/wechat/handoff", strings.NewReader(`{"customer_id":"cust-1"}`))
	req.Header.Set("Authorization", "Bearer "+writeToken)
	r.ServeHTTP(w, req)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"transferred"`)

	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/support/wechat/reply", strings.NewReader(`{"customer_id":"cust-1","text":"after handoff","idempotency_key":"cron-20261202-2"}`))
	req.Header.Set("Authorization", "Bearer "+writeToken)
	r.ServeHTTP(w, req)
	require.Equal(t, 409, w.Code)
	require.Contains(t, w.Body.String(), `"session_not_replyable"`)

	// 4. Setting WECOM_KF_REPLY_TOKEN equal to WECOM_KF_FEEDBACK_TOKEN or WECOM_KF_AES_KEY disables write endpoints (503).
	t.Setenv("WECOM_KF_REPLY_TOKEN", readToken)
	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/support/wechat/handoff", strings.NewReader(`{"customer_id":"cust-1"}`))
	req.Header.Set("Authorization", "Bearer "+readToken)
	r.ServeHTTP(w, req)
	require.Equal(t, 503, w.Code)

	t.Setenv("WECOM_KF_REPLY_TOKEN", strings.Repeat("k", 43))
	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/support/wechat/handoff", strings.NewReader(`{"customer_id":"cust-1"}`))
	req.Header.Set("Authorization", "Bearer "+strings.Repeat("k", 43))
	r.ServeHTTP(w, req)
	require.Equal(t, 503, w.Code)

	// 5. Default human_handoff mode advertises reply_enabled=false and blocks /reply with 409 while still allowing /handoff.
	t.Setenv("WECOM_KF_REPLY_TOKEN", writeToken)
	t.Setenv("WECOM_KF_RECEPTION_MODE", service.WeComKFReceptionModeHumanHandoff)
	w = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/support/wechat/pending?min_idle_seconds=60", nil)
	req.Header.Set("Authorization", "Bearer "+readToken)
	r.ServeHTTP(w, req)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"reply_enabled":false`)

	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/support/wechat/reply", strings.NewReader(`{"customer_id":"cust-1","text":"blocked","idempotency_key":"cron-20261202-blocked"}`))
	req.Header.Set("Authorization", "Bearer "+writeToken)
	r.ServeHTTP(w, req)
	require.Equal(t, 409, w.Code)
	require.Contains(t, w.Body.String(), `"reply_disabled_in_mode"`)
}
