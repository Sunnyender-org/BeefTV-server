package router

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

// Optional cross-repository acceptance: the real compiled Go CLI talks to the
// registered Gin routes and real SQLite/object storage, without a desktop host.
func TestSkillHubRealCLIWithoutDesktop(t *testing.T) {
	binary := os.Getenv("BEEFTV_SKILL_CLI_TEST_BIN")
	if binary == "" {
		t.Skip("set BEEFTV_SKILL_CLI_TEST_BIN to the compiled beeftv CLI")
	}
	require.True(t, filepath.IsAbs(binary))
	f := newHubHTTPFixture(t)
	server := httptest.NewServer(f.r)
	defer server.Close()
	root := t.TempDir()
	run := func(args ...string) map[string]any {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, binary, append(append([]string{"skills"}, args...), "--market", server.URL+service.SkillHubPrefix, "--json")...)
		command.Dir = root // no workspace/runtime file is present
		output, err := command.CombinedOutput()
		require.NoError(t, err, "%s", output)
		var result map[string]any
		require.NoError(t, common.Unmarshal(output, &result))
		return result
	}
	search := run("search", "storyboard", "--target", "codex")
	require.EqualValues(t, 1, search["total"])
	item := search["items"].([]any)[0].(map[string]any)
	skillID, releaseID := item["skillId"].(string), item["releaseId"].(string)
	release := run("show", skillID, "--release", releaseID)
	require.Equal(t, releaseID, release["release"].(map[string]any)["releaseId"])
	download := filepath.Join(root, "download")
	fetched := run("fetch", skillID, "--release", releaseID, "--output", download)
	require.Equal(t, false, fetched["activated"])
	require.FileExists(t, filepath.Join(download, "SKILL.md"))
	project := filepath.Join(root, "project")
	installed := run("install", skillID, "--release", releaseID, "--agent", "codex", "--scope", "project", "--project", project)
	require.Equal(t, true, installed["installed"])
	require.Equal(t, false, installed["activated"])
	require.FileExists(t, filepath.Join(installed["path"].(string), "SKILL.md"))

	source := filepath.Join(root, "my-skill")
	require.NoError(t, os.Mkdir(source, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("---\nname: cli-storyboard\ndescription: A method prepared by an external Agent.\n---\nAsk for the story, then describe a shot list.\n"), 0600))
	metadata := filepath.Join(root, "metadata.json")
	require.NoError(t, os.WriteFile(metadata, []byte(`{"name":"CLI 分镜方法","description":"外部 Agent 投稿验收","versionLabel":"1.0.0","license":"CC0-1.0","tags":["分镜"],"aliases":["cli storyboard"],"requirements":[],"showcase":[]}`), 0600))
	inspected := run("inspect", source, "--metadata", metadata)
	bundle := inspected["bundle"].(map[string]any)
	require.Equal(t, false, inspected["uploaded"])
	state := filepath.Join(root, "private", "publishing.json")
	authorization := run("authorize", "--state", state)
	require.NotContains(t, authorization, "deviceCode")
	hubData[map[string]any](t, f.request("POST", "/authorizations/"+authorization["userCode"].(string)+"/approve", nil, 1, "", ""), 200)
	require.Equal(t, true, run("poll", "--state", state)["authorized"])
	uploaded := run("upload", source, "--metadata", metadata, "--state", state, "--confirm-upload", "--content-hash", bundle["contentHash"].(string), "--archive-sha256", bundle["archiveSha256"].(string))
	require.Equal(t, false, uploaded["submitted"])
	preview := run("preview", "--state", state)
	revision := int64(preview["revision"].(float64))
	args := []string{"submit", "--state", state, "--confirm-submit", "--revision", strconv.FormatInt(revision, 10), "--preview-digest", preview["previewDigest"].(string)}
	first, retry := run(args...), run(args...)
	require.Equal(t, first, retry)
	require.Equal(t, "published", first["status"])
	submissionID := first["submissionId"].(string)
	current := hubData[service.SkillHubDraft](t, f.request("GET", "/submissions/"+submissionID, nil, 1, "", ""), 200)
	require.Equal(t, "published", current.Status)
	published := run("search", "cli storyboard")
	require.EqualValues(t, 1, published["total"])
	run("fetch", current.SkillID, "--release", current.ReleaseID, "--output", filepath.Join(root, "published"))
	require.Equal(t, true, run("revoke", "--state", state)["revoked"])
}
