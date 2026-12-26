package service

import (
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/tencentags"
	"github.com/stretchr/testify/require"
)

type fakeSandboxRunner struct {
	uploaded map[string][]byte
	stopped  bool
	cmdRes   tencentags.CommandResult
}

func (f *fakeSandboxRunner) Stop(_ context.Context) error {
	f.stopped = true
	return nil
}

func (f *fakeSandboxRunner) UploadFile(_ context.Context, remotePath string, data []byte) error {
	if f.uploaded == nil {
		f.uploaded = map[string][]byte{}
	}
	f.uploaded[remotePath] = append([]byte(nil), data...)
	return nil
}

func (f *fakeSandboxRunner) DownloadFile(_ context.Context, _ string, _ int64) ([]byte, error) {
	return nil, http.ErrNoLocation
}

func (f *fakeSandboxRunner) RunCommand(_ context.Context, _ string, _ []string, _ string, _ map[string]string, _ time.Duration, _ int) (tencentags.CommandResult, error) {
	return f.cmdRes, nil
}

func TestValidateSandboxRunRequest(t *testing.T) {
	scriptB64 := base64.StdEncoding.EncodeToString([]byte("print('ok')"))
	_, sp, to, err := validateSandboxRunRequest(BeefTVSandboxRunRequest{
		Interpreter: "python3",
		ScriptPath:  "scripts/hello.py",
		Files:       []BeefTVSandboxFileInput{{Path: "scripts/hello.py", ContentBase64: scriptB64}},
		TimeoutSec:  999,
	})
	require.NoError(t, err)
	require.Equal(t, "scripts/hello.py", sp)
	require.Equal(t, maxSandboxTimeoutSec, to)

	for _, bad := range []BeefTVSandboxRunRequest{
		{Interpreter: "ruby", ScriptPath: "scripts/a.rb", Files: []BeefTVSandboxFileInput{{Path: "scripts/a.rb", ContentBase64: scriptB64}}},
		{Interpreter: "python3", ScriptPath: "../evil.py", Files: []BeefTVSandboxFileInput{{Path: "../evil.py", ContentBase64: scriptB64}}},
		{Interpreter: "python3", ScriptPath: "refs/a.py", Files: []BeefTVSandboxFileInput{{Path: "refs/a.py", ContentBase64: scriptB64}}},
		{Interpreter: "python3", ScriptPath: "scripts/missing.py", Files: []BeefTVSandboxFileInput{{Path: "scripts/a.py", ContentBase64: scriptB64}}},
	} {
		_, _, _, err := validateSandboxRunRequest(bad)
		require.Error(t, err)
	}
}

func setTestAGSXSecretFiles(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	sidP := dir + "/sid"
	skeyP := dir + "/skey"
	require.NoError(t, os.WriteFile(sidP, []byte("AKIDagsxsecretid0123456789abcdef0123\n"), 0o600))
	require.NoError(t, os.WriteFile(skeyP, []byte("agsxsecretkey0123456789abcdef0123456\n"), 0o600))
	t.Setenv("BEEFTV_AGSX_SECRET_ID", "")
	t.Setenv("BEEFTV_AGSX_SECRET_KEY", "")
	t.Setenv("BEEFTV_AGSX_SECRET_ID_FILE", sidP)
	t.Setenv("BEEFTV_AGSX_SECRET_KEY_FILE", skeyP)
}

func TestRunBeefTVSkillScriptInSandboxLifecycleAndAuth(t *testing.T) {
	setupBeefTVMediaTestEnv(t)
	t.Setenv("BEEFTV_AGSX_ENABLED", "true")
	setTestAGSXSecretFiles(t)

	fake := &fakeSandboxRunner{
		cmdRes: tencentags.CommandResult{ExitCode: 0, Stdout: "hello-sandbox\n"},
	}
	prev := sandboxStartFn
	sandboxStartFn = func(_ context.Context, _ tencentags.Config, _ int) (sandboxRunner, error) {
		return fake, nil
	}
	t.Cleanup(func() { sandboxStartFn = prev })

	scriptB64 := base64.StdEncoding.EncodeToString([]byte("print('hello-sandbox')"))

	// Free user (id=1) rejected with web_membership_required.
	_, err := RunBeefTVSkillScriptInSandbox(context.Background(), 1, "", BeefTVSandboxRunRequest{
		Interpreter: "python3",
		ScriptPath:  "scripts/hello.py",
		Files:       []BeefTVSandboxFileInput{{Path: "scripts/hello.py", ContentBase64: scriptB64}},
	})
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)
	require.False(t, fake.stopped)

	// Pro user (id=2) succeeds and always stops sandbox.
	res, err := RunBeefTVSkillScriptInSandbox(context.Background(), 2, "", BeefTVSandboxRunRequest{
		Interpreter: "python3",
		ScriptPath:  "scripts/hello.py",
		Files:       []BeefTVSandboxFileInput{{Path: "scripts/hello.py", ContentBase64: scriptB64}},
		Args:        []string{"--flag", "val"},
		Stdin:       "stdin-data",
	})
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode)
	require.Equal(t, "hello-sandbox\n", res.Stdout)
	require.True(t, fake.stopped)
	require.Equal(t, "stdin-data", string(fake.uploaded["/tmp/beeftv-skill/stdin.bin"]))
	require.NotEmpty(t, fake.uploaded["/tmp/beeftv-skill/skill/scripts/hello.py"])
	// Verify run.json normalizes nil args to [] (never JSON null).
	resNilArgs, err := RunBeefTVSkillScriptInSandbox(context.Background(), 2, "", BeefTVSandboxRunRequest{
		Interpreter: "python3",
		ScriptPath:  "scripts/hello.py",
		Files:       []BeefTVSandboxFileInput{{Path: "scripts/hello.py", ContentBase64: scriptB64}},
		Args:        nil,
	})
	require.NoError(t, err)
	require.Equal(t, 0, resNilArgs.ExitCode)
	require.Contains(t, string(fake.uploaded["/tmp/beeftv-skill/run.json"]), `"args":[]`)
	require.True(t, strings.Contains(string(fake.uploaded["/tmp/beeftv-skill/runner.py"]), "start_new_session=True"))
	require.True(t, strings.Contains(string(fake.uploaded["/tmp/beeftv-skill/runner.py"]), "os.path.realpath"))
}

func TestSandboxOutputMimeTypeAndConcurrencyCap(t *testing.T) {
	require.Equal(t, "application/json", sandboxOutputMimeType("report.json", []byte("{}")))
	require.Equal(t, "text/markdown; charset=utf-8", sandboxOutputMimeType("notes.md", []byte("# hi")))
	require.Equal(t, "text/csv; charset=utf-8", sandboxOutputMimeType("data.csv", []byte("a,b\n1,2\n")))
	require.Equal(t, "text/plain; charset=utf-8", sandboxOutputMimeType("out.txt", []byte("hello")))
	require.Equal(t, "image/png", sandboxOutputMimeType("img.bin", []byte("\x89PNG\r\n\x1a\n")))
	require.Equal(t, "application/octet-stream", sandboxOutputMimeType("evil.html", []byte("<script>alert(1)</script>")))
	require.Equal(t, "application/octet-stream", sandboxOutputMimeType("evil.js", []byte("alert(1)")))

	setupBeefTVMediaTestEnv(t)
	t.Setenv("BEEFTV_AGSX_ENABLED", "true")
	setTestAGSXSecretFiles(t)

	// Plaintext env var must be rejected.
	t.Setenv("BEEFTV_AGSX_SECRET_ID", "plaintext-forbidden-value-0123456789")
	_, cfgErr := resolveBeefTVSandboxConfig()
	require.Error(t, cfgErr)
	t.Setenv("BEEFTV_AGSX_SECRET_ID", "")

	sem := getSandboxSemaphore()
	for i := 0; i < cap(sem); i++ {
		sem <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(sem); i++ {
			<-sem
		}
	}()

	scriptB64 := base64.StdEncoding.EncodeToString([]byte("print(1)"))
	_, err := RunBeefTVSkillScriptInSandbox(context.Background(), 2, "", BeefTVSandboxRunRequest{
		Interpreter: "python3",
		ScriptPath:  "scripts/hello.py",
		Files:       []BeefTVSandboxFileInput{{Path: "scripts/hello.py", ContentBase64: scriptB64}},
	})
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusTooManyRequests, syncErr.HTTPStatus)
}
