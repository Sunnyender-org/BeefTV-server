package router

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func publishedHubHTTPDraft(t *testing.T, f *hubHTTPFixture) service.SkillHubDraft {
	t.Helper()
	d, _, err := f.h.CreateDraft(1, service.SkillHubMetadata{Name: "Workflow publish", Description: "Synthetic test draft", License: "CC0-1.0", VersionLabel: "1.0.0"}, "http-publish-draft")
	require.NoError(t, err)
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	w, err := z.Create("SKILL.md")
	require.NoError(t, err)
	_, err = w.Write([]byte("---\nname: workflow-publish\ndescription: Synthetic fixture only.\n---\nAsk for a topic.\n"))
	require.NoError(t, err)
	require.NoError(t, z.Close())
	d, err = f.h.Upload(context.Background(), d.SubmissionID, 1, d.Revision, archive.Bytes())
	require.NoError(t, err)
	d, err = f.h.Validate(context.Background(), d.SubmissionID, 1, d.Revision)
	require.NoError(t, err)
	d, err = f.h.Submit(context.Background(), d.SubmissionID, 1, d.Revision, d.PreviewDigest, "http-publish-submit")
	require.NoError(t, err)
	return d
}

func TestSkillHubHTTPUnlistNotificationAndAdminBoundary(t *testing.T) {
	f := newHubHTTPFixture(t)
	d := publishedHubHTTPDraft(t, f)
	require.Equal(t, "published", d.Status)
	require.NotEmpty(t, d.ReleaseID)
	path := "/admin/submissions/" + d.SubmissionID
	require.Equal(t, 503, f.request("GET", path+"/review-context", nil, 3, "", "").Code)
	require.Equal(t, 503, f.request("POST", path+"/review", map[string]any{"revision": d.Revision, "decision": "approve"}, 3, "", "").Code)
	require.Equal(t, 503, f.request("GET", "/admin/submissions", nil, 3, "", "").Code)

	unlistPath := "/admin/skills/" + d.SkillID + "/releases/" + d.ReleaseID + "/unlist"
	require.Equal(t, 401, f.request("POST", unlistPath, map[string]any{"reason": "bad"}, 0, "", "").Code)
	require.Equal(t, 403, f.request("POST", unlistPath, map[string]any{"reason": "bad"}, 1, "", "").Code)
	require.Equal(t, 401, f.request("POST", unlistPath, map[string]any{"reason": "bad"}, 0, f.token(), "").Code)
	require.Equal(t, 400, f.request("POST", unlistPath, map[string]any{"reason": ""}, 3, "", "").Code)
	hubData[map[string]any](t, f.request("POST", unlistPath, map[string]any{"reason": "停止分发测试"}, 3, "", ""), 200)

	notices := hubData[service.SkillHubNotifications](t, f.request("GET", "/notifications", nil, 1, "", ""), 200)
	require.EqualValues(t, 1, notices.UnreadCount)
	require.Len(t, notices.Items, 1)
	require.Equal(t, "unlist", notices.Items[0].Decision)
	readPath := "/notifications/" + notices.Items[0].ID + "/read"
	require.Equal(t, 401, f.request("POST", readPath, nil, 0, "", "").Code)
	require.Equal(t, 404, f.request("POST", readPath, nil, 2, "", "").Code)
	csrf := httptest.NewRequest("POST", "https://beeftv.app"+service.SkillHubPrefix+readPath, nil)
	csrf.AddCookie(f.cookies[1])
	csrf.Header.Set("New-Api-User", "1")
	blocked := httptest.NewRecorder()
	f.r.ServeHTTP(blocked, csrf)
	require.Equal(t, 403, blocked.Code)
	t.Setenv("BEEFTV_SKILLHUB_ENABLED", "false")
	hubData[map[string]any](t, f.request("POST", readPath, nil, 1, "", ""), 200)
	notices = hubData[service.SkillHubNotifications](t, f.request("GET", "/notifications", nil, 1, "", ""), 200)
	require.Zero(t, notices.UnreadCount)
}

func TestSkillHubHTTPAvailabilityAndUnknownCapabilities(t *testing.T) {
	f := newHubHTTPFixture(t)
	available := hubData[map[string]any](t, f.request("GET", "/availability", nil, 0, "", ""), 200)
	require.Equal(t, true, available["publishingEnabled"])
	t.Setenv("BEEFTV_SKILLHUB_ENABLED", "false")
	available = hubData[map[string]any](t, f.request("GET", "/availability", nil, 0, "", ""), 200)
	require.Equal(t, false, available["publishingEnabled"])
	require.Equal(t, "skillhub_disabled", available["reason"])
	t.Setenv("BEEFTV_SKILLHUB_ENABLED", "true")
	f.h.Store = nil
	available = hubData[map[string]any](t, f.request("GET", "/availability", nil, 0, "", ""), 200)
	require.Equal(t, "storage_unavailable", available["reason"])
	require.Equal(t, 400, f.request("GET", "/search?target=beeftv&capabilitiesKnown=unknown", nil, 0, "", "").Code)
	result := f.request("GET", "/search?target=beeftv&capabilitiesKnown=false", nil, 0, "", "")
	require.Equal(t, 200, result.Code)
	require.False(t, strings.Contains(result.Body.String(), "internal_error"))
}
