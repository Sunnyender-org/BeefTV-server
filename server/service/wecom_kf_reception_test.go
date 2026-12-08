package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWeComKFHumanConversationAndMediaRetry(t *testing.T) {
	weComTestDB(t)
	t.Setenv("WECOM_KF_MEDIA_DIR", t.TempDir())
	cfg := WeComKFConfig{AccountID: "account", ServicerID: "servicer-1"}
	downloads, transitions := 0, 0
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "qyapi.weixin.qq.com", r.URL.Host)
		body := `{"errcode":0,"access_token":"test"}`
		headers := make(http.Header)
		switch r.URL.Path {
		case "/cgi-bin/kf/sync_msg":
			body = fmt.Sprintf(`{"errcode":0,"next_cursor":"done","has_more":0,"msg_list":[{"msgid":"customer","open_kfid":"account","external_userid":"customer","origin":3,"send_time":%d,"msgtype":"image","image":{"media_id":"image"}},{"msgid":"human","open_kfid":"account","external_userid":"customer","servicer_userid":"servicer-1","origin":5,"send_time":%d,"msgtype":"text","text":{"content":"I can help"}}]}`, time.Now().Unix(), time.Now().Unix())
		case "/cgi-bin/kf/servicer/list":
			body = `{"errcode":0,"servicer_list":[{"userid":"servicer-1","status":0}]}`
		case "/cgi-bin/kf/service_state/get":
			body = `{"errcode":0,"service_state":0}`
		case "/cgi-bin/kf/service_state/trans":
			b, _ := io.ReadAll(r.Body)
			require.Contains(t, string(b), `"servicer_userid":"servicer-1"`)
			require.Contains(t, string(b), `"service_state":3`)
			transitions++
			body = `{"errcode":0}`
			if transitions == 1 {
				body = `{"errcode":95015}`
			}
		case "/cgi-bin/media/get":
			downloads++
			body = "\x89PNG\r\n\x1a\nsynthetic"
			headers.Set("Content-Type", "image/png")
			headers.Set("Content-Disposition", `attachment; filename="bug.png"`)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: headers}, nil
	})}
	require.NoError(t, SyncWeComKF(context.Background(), cfg, client))
	rows, err := model.ListWeComKFFeedback("account", 0)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.False(t, rows[0].Processed)
	require.True(t, rows[0].HasMedia)
	require.NotEmpty(t, rows[0].MediaKey)
	require.Equal(t, "reception_pending", rows[0].ProcessError)
	require.True(t, rows[1].Processed)
	require.Contains(t, rows[1].Payload, "I can help")
	require.NoError(t, model.DB.Model(&model.WeComKFMessage{}).Where("id = ?", rows[0].ID).Update("process_after", 0).Error)
	require.NoError(t, SyncWeComKF(context.Background(), cfg, client))
	row, err := model.GetWeComKFMessage("account", rows[0].ID)
	require.NoError(t, err)
	require.True(t, row.Processed)
	require.Equal(t, 1, downloads)
	require.Equal(t, 2, transitions)
	data, err := OpenWeComKFMedia(context.Background(), row.MediaKey)
	require.NoError(t, err)
	defer data.Close()
	b, err := io.ReadAll(data)
	require.NoError(t, err)
	require.Equal(t, "\x89PNG\r\n\x1a\nsynthetic", string(b))
}

func TestWeComKFAgentAssistedSkipsAutoHandoffButDownloadsMedia(t *testing.T) {
	weComTestDB(t)
	t.Setenv("WECOM_KF_MEDIA_DIR", t.TempDir())
	cfg := WeComKFConfig{
		AccountID:     "account",
		ServicerID:    "servicer-1",
		ReceptionMode: WeComKFReceptionModeAgentAssisted,
	}
	downloads := 0
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"errcode":0,"access_token":"test"}`
		headers := make(http.Header)
		switch r.URL.Path {
		case "/cgi-bin/kf/sync_msg":
			body = fmt.Sprintf(`{"errcode":0,"next_cursor":"done","has_more":0,"msg_list":[{"msgid":"cust-img","open_kfid":"account","external_userid":"customer-1","origin":3,"send_time":%d,"msgtype":"image","image":{"media_id":"img-1"}}]}`, time.Now().Unix())
		case "/cgi-bin/media/get":
			downloads++
			body = "\x89PNG\r\n\x1a\nsynthetic"
			headers.Set("Content-Type", "image/png")
			headers.Set("Content-Disposition", `attachment; filename="shot.png"`)
		case "/cgi-bin/kf/service_state/get", "/cgi-bin/kf/servicer/list", "/cgi-bin/kf/service_state/trans":
			t.Fatalf("agent_assisted mode must not auto-transfer session via %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: headers}, nil
	})}
	require.NoError(t, SyncWeComKF(context.Background(), cfg, client))
	require.Equal(t, 1, downloads)
	rows, err := model.ListWeComKFFeedback("account", 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.True(t, rows[0].Processed)
	require.NotEmpty(t, rows[0].MediaKey)
	require.Equal(t, "customer-1", rows[0].CustomerID)
	require.Equal(t, model.WeComKFOriginCustomer, rows[0].Origin)
}

func TestWeComKFHumanDoesNotStealOrReopen(t *testing.T) {
	for _, state := range []int{3, 4} {
		client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
			require.True(t, strings.HasSuffix(r.URL.Path, "/get"))
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"errcode":0,"service_state":%d}`, state)))}, nil
		})}
		require.NoError(t, assignWeComKFHuman(context.Background(), WeComKFConfig{AccountID: "account", ServicerID: "servicer-1"}, client, "token", "customer"))
	}
}

func TestWeComKFMediaRejectsRedirectErrorAndOversize(t *testing.T) {
	t.Setenv("WECOM_KF_MEDIA_DIR", t.TempDir())
	for _, body := range []string{`{"errcode":40007}`, strings.Repeat("x", 11)} {
		client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		_, err := downloadWeComKFMedia(context.Background(), client, "token", "account", "message", "media", 10)
		require.Error(t, err)
	}
	hits := 0
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		hits++
		require.Equal(t, "qyapi.weixin.qq.com", r.URL.Host)
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://evil.invalid/"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	_, err := downloadWeComKFMedia(context.Background(), client, "token", "account", "message", "media", 10)
	require.Error(t, err)
	require.Equal(t, 1, hits)
}

func TestWeComKFWorkerMetadataLeaseFence(t *testing.T) {
	weComTestDB(t)
	require.NoError(t, model.DB.Create(&model.WeComKFMessage{AccountID: "account", MessageID: "one"}).Error)
	lease, err := model.ClaimWeComKF("account", "first")
	require.NoError(t, err)
	require.NotNil(t, lease)
	require.NoError(t, model.DB.Model(&model.WeComKFInbox{}).Where("account_id = ?", "account").Update("lease_until", time.Now().Unix()-1).Error)
	newer, err := model.ClaimWeComKF("account", "newer")
	require.NoError(t, err)
	require.NotNil(t, newer)
	require.Error(t, model.UpdateWeComKFWork(lease, 1, map[string]interface{}{"processed": true}))
	row, err := model.GetWeComKFMessage("account", 1)
	require.NoError(t, err)
	require.False(t, row.Processed)
}

func TestWeComKFPendingWorkDoesNotStarveNewMessagesAndSkipsAgentReplies(t *testing.T) {
	weComTestDB(t)
	rows := []model.WeComKFMessage{}
	for i := 0; i < 50; i++ {
		rows = append(rows, model.WeComKFMessage{AccountID: "account", MessageID: fmt.Sprintf("retry-%d", i), ProcessAfter: time.Now().Unix() - 1})
	}
	rows = append(rows, model.WeComKFMessage{AccountID: "account", MessageID: "new", ProcessAfter: 0})
	rows = append(rows, model.WeComKFMessage{AccountID: "account", MessageID: "reply:deadbeef", Origin: model.WeComKFOriginAgentReply, ProcessError: "send_uncertain", ProcessAfter: 0})
	require.NoError(t, model.DB.Create(&rows).Error)
	due, err := model.PendingWeComKFMessages("account")
	require.NoError(t, err)
	require.Len(t, due, 50)
	require.Equal(t, "new", due[0].MessageID)
	for _, r := range due {
		require.NotEqual(t, model.WeComKFOriginAgentReply, r.Origin)
	}
}

func TestWeComKFMediaRangesRequiredFilesAndRejectsInvalidChunks(t *testing.T) {
	t.Setenv("WECOM_KF_MEDIA_DIR", t.TempDir())
	content := strings.Repeat("x", (1<<20)+16)
	requests := 0
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		rangeHeader := r.Header.Get("Range")
		if rangeHeader == "" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":830002}`))}, nil
		}
		var start, end int
		_, err := fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end)
		require.NoError(t, err)
		require.Equal(t, 0, (end-start+1)%16)
		require.LessOrEqual(t, end-start+1, 1<<20)
		if end >= len(content) {
			end = len(content) - 1
		}
		requests++
		header := http.Header{"Content-Range": {fmt.Sprintf("bytes %d-%d/%d", start, end, len(content))}, "Content-Disposition": {`attachment; filename="bug.bin"`}}
		return &http.Response{StatusCode: 206, Header: header, Body: io.NopCloser(strings.NewReader(content[start : end+1]))}, nil
	})}
	asset, err := downloadWeComKFMedia(context.Background(), client, "token", "account", "ranged", "media", 20<<20)
	require.NoError(t, err)
	require.Equal(t, 2, requests)
	file, err := OpenWeComKFMedia(context.Background(), asset.Key)
	require.NoError(t, err)
	defer file.Close()
	data, err := io.ReadAll(file)
	require.NoError(t, err)
	require.Equal(t, content, string(data))
	for _, header := range []string{"", "bytes 1-2/3", "bytes 0-2/3", "bytes 0-1/100"} {
		client.Transport = weComTestTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": {header}}, Body: io.NopCloser(strings.NewReader("ab"))}, nil
		})
		_, err := downloadWeComKFMedia(context.Background(), client, "token", "account", "bad", "media", 10)
		require.Error(t, err)
	}
}

func TestWeComKFSavedFeedbackProcessedAfterSyncRateLimit(t *testing.T) {
	weComTestDB(t)
	t.Setenv("WECOM_KF_MEDIA_DIR", t.TempDir())
	payload := fmt.Sprintf(`{"open_kfid":"account","external_userid":"customer","origin":3,"send_time":%d,"msgtype":"image","image":{"media_id":"image"}}`, time.Now().Unix())
	require.NoError(t, model.DB.Create(&model.WeComKFMessage{AccountID: "account", MessageID: "saved", CustomerID: "customer", Origin: model.WeComKFOriginCustomer, SendTime: time.Now().Unix(), HasMedia: true, Payload: payload}).Error)
	assigned := 0
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"access_token":"test"}`
		switch r.URL.Path {
		case "/cgi-bin/kf/sync_msg":
			body = `{"errcode":45009}`
		case "/cgi-bin/media/get":
			body = "\x89PNG\r\n\x1a\nsynthetic"
		case "/cgi-bin/kf/service_state/get":
			body = `{"service_state":0}`
		case "/cgi-bin/kf/servicer/list":
			body = `{"servicer_list":[{"userid":"servicer-1","status":0}]}`
		case "/cgi-bin/kf/service_state/trans":
			assigned++
			body = `{"errcode":0}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	require.Error(t, SyncWeComKF(context.Background(), WeComKFConfig{AccountID: "account", ServicerID: "servicer-1"}, client))
	row, err := model.GetWeComKFMessage("account", 1)
	require.NoError(t, err)
	require.True(t, row.Processed)
	require.NotEmpty(t, row.MediaKey)
	require.Equal(t, 1, assigned)
}

func TestWeComKFWorkLeaseReplacedImmediatelyBeforeWrite(t *testing.T) {
	weComTestDB(t)
	require.NoError(t, model.DB.Create(&model.WeComKFMessage{AccountID: "account", MessageID: "one"}).Error)
	lease, err := model.ClaimWeComKF("account", "first")
	require.NoError(t, err)
	require.NotNil(t, lease)
	replaced := false
	const hook = "test:wecom-lease-replacement"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
		if replaced || tx.Statement.Schema == nil || tx.Statement.Schema.Name != "WeComKFMessage" {
			return
		}
		replaced = true
		require.NoError(t, tx.Session(&gorm.Session{NewDB: true, SkipHooks: true}).Model(&model.WeComKFInbox{}).Where("account_id = ?", "account").Update("lease", "newer").Error)
	}))
	t.Cleanup(func() { _ = model.DB.Callback().Update().Remove(hook) })
	require.Error(t, model.UpdateWeComKFWork(lease, 1, map[string]interface{}{"processed": true}))
	require.True(t, replaced)
	row, err := model.GetWeComKFMessage("account", 1)
	require.NoError(t, err)
	require.False(t, row.Processed)
}

func TestWeComKFOversizedMediaFailsPermanentlyWithoutRetry(t *testing.T) {
	weComTestDB(t)
	t.Setenv("WECOM_KF_MEDIA_DIR", t.TempDir())
	now := time.Now().Unix()
	payload := fmt.Sprintf(`{"open_kfid":"account","external_userid":"cust-big","origin":3,"send_time":%d,"msgtype":"voice","voice":{"media_id":"huge-voice"}}`, now)
	require.NoError(t, model.DB.Create(&model.WeComKFMessage{
		AccountID:  "account",
		MessageID:  "big-msg",
		CustomerID: "cust-big",
		Origin:     model.WeComKFOriginCustomer,
		SendTime:   now,
		HasMedia:   true,
		Payload:    payload,
	}).Error)

	downloads := 0
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"access_token":"tok"}`))}, nil
		case "/cgi-bin/kf/sync_msg":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"next_cursor":"","has_more":0,"msg_list":[]}`))}, nil
		case "/cgi-bin/media/get":
			downloads++
			// Report a 5 MiB file (> 2 MiB voice cap) in Content-Range.
			header := http.Header{"Content-Range": {fmt.Sprintf("bytes 0-15/%d", 5<<20)}}
			return &http.Response{StatusCode: 206, Header: header, Body: io.NopCloser(strings.NewReader(strings.Repeat("a", 16)))}, nil
		}
		return nil, nil
	})}
	cfg := WeComKFConfig{AccountID: "account", ServicerID: "servicer-1", ReceptionMode: WeComKFReceptionModeAgentAssisted}
	require.NoError(t, SyncWeComKF(context.Background(), cfg, client))
	require.Equal(t, 1, downloads)
	row, err := model.GetWeComKFMessage("account", 1)
	require.NoError(t, err)
	require.True(t, row.Processed)
	require.True(t, row.MediaUnavailable)
	require.Equal(t, "media_too_large", row.ProcessError)
	due, err := model.PendingWeComKFMessages("account")
	require.NoError(t, err)
	require.Empty(t, due)
}

func TestWeComKFMultiServicerAndDepartmentListHandoff(t *testing.T) {
	transCalls := 0
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/cgi-bin/kf/service_state/get":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"service_state":0}`))}, nil
		case "/cgi-bin/kf/servicer/list":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"servicer_list":[{"department_id":1},{"userid":"servicer-2","status":1},{"userid":"servicer-1","status":0}]}`))}, nil
		case "/cgi-bin/kf/service_state/trans":
			transCalls++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
		}
		return nil, nil
	})}
	require.NoError(t, assignWeComKFHuman(context.Background(), WeComKFConfig{AccountID: "account", ServicerID: "servicer-1"}, client, "token", "customer"))
	require.Equal(t, 1, transCalls)
}

func TestWeComKFMediaAcceptsHTTP200WithFullContentRange(t *testing.T) {
	t.Setenv("WECOM_KF_MEDIA_DIR", t.TempDir())
	body := "\x89PNG\r\n\x1a\nwecom-full-range-payload"
	requests := 0
	client := &http.Client{Transport: weComTestTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		require.Equal(t, "bytes=0-1048575", r.Header.Get("Range"))
		header := http.Header{
			"Content-Type":        {"image/png"},
			"Content-Range":       {fmt.Sprintf("bytes 0-%d/%d", len(body)-1, len(body))},
			"Content-Disposition": {`attachment; filename*=utf-8''shot.png; filename="shot.png"`},
		}
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	asset, err := downloadWeComKFMedia(context.Background(), client, "token", "account", "full-200", "media", 10<<20)
	require.NoError(t, err)
	require.Equal(t, 1, requests)
	require.Equal(t, "image/png", asset.Type)
	require.Equal(t, "shot.png", asset.Name)
	require.EqualValues(t, len(body), asset.Size)
	file, err := OpenWeComKFMedia(context.Background(), asset.Key)
	require.NoError(t, err)
	defer file.Close()
	got, err := io.ReadAll(file)
	require.NoError(t, err)
	require.Equal(t, body, string(got))

	// HTTP 200 with partial or inconsistent Content-Range must be rejected.
	for _, badRange := range []string{"bytes 0-3/10", "bytes 0-4/5", "bytes 1-4/5", "invalid"} {
		badClient := &http.Client{Transport: weComTestTransport(func(*http.Request) (*http.Response, error) {
			header := http.Header{"Content-Range": {badRange}}
			return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("abcd"))}, nil
		})}
		_, err := downloadWeComKFMedia(context.Background(), badClient, "token", "account", "bad-200", "media", 10<<20)
		require.Error(t, err)
	}

	// HTTP 200 on a continuation chunk (offset > 0) must still be rejected.
	chunkCalls := 0
	contClient := &http.Client{Transport: weComTestTransport(func(*http.Request) (*http.Response, error) {
		chunkCalls++
		if chunkCalls == 1 {
			header := http.Header{"Content-Range": {"bytes 0-15/32"}}
			return &http.Response{StatusCode: http.StatusPartialContent, Header: header, Body: io.NopCloser(strings.NewReader(strings.Repeat("a", 16)))}, nil
		}
		header := http.Header{"Content-Range": {"bytes 16-31/32"}}
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(strings.Repeat("b", 16)))}, nil
	})}
	_, err = downloadWeComKFMedia(context.Background(), contClient, "token", "account", "bad-cont", "media", 10<<20)
	require.Error(t, err)
	require.Equal(t, 2, chunkCalls)
}
