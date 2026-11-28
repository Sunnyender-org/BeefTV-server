package helper

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Opt-in real-client parsing test. No credentials, production traffic, or
// external tool execution: Grok receives only a local terminal error fixture.
func TestGrokCLIParsesResponsesFailure(t *testing.T) {
	bin := os.Getenv("BEEFAPI_TEST_GROK_BIN")
	if bin == "" {
		t.Skip("set BEEFAPI_TEST_GROK_BIN to run the isolated Grok CLI")
	}
	t.Run("legacy_reproduces_missing_created_at", func(t *testing.T) { runGrokFailureFixture(t, bin, true) })
	t.Run("complete_failure_surfaces_error", func(t *testing.T) { runGrokFailureFixture(t, bin, false) })
}

func runGrokFailureFixture(t *testing.T, bin string, legacy bool) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		if legacy {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: response.failed\ndata: " + `{"type":"response.failed","response":{"object":"response","status":"failed","error":{"type":"invalid_request_error","code":"invalid_prompt","message":"beefapi-local-error-fixture"}}}` + "\n\n"))
			return
		}
		c, _ := gin.CreateTestContext(w)
		c.Request = r
		c.Set("original_model", "grok-4.6")
		err := WriteResponsesStreamError(c, types.WithOpenAIError(types.OpenAIError{
			Type: "invalid_request_error", Code: "invalid_prompt", Message: "beefapi-local-error-fixture",
		}, http.StatusBadRequest))
		require.NoError(t, err)
	}))
	defer server.Close()
	home := t.TempDir()
	config := fmt.Sprintf(`[models]
max_retries = 0
[features]
managed_config = false
remote_fetch = false
[model."grok-4.6"]
model = "grok-4.6"
base_url = %q
api_key = "local-fixture-no-secret"
api_backend = "responses"
context_window = 128000
max_retries = 0
inference_idle_timeout_secs = 3
`, server.URL+"/v1")
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0600))
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--debug-file", filepath.Join(home, "debug.log"), "--cwd", home, "--model", "grok-4.6", "--max-turns", "1", "--disable-web-search", "--tools", "", "-p", "hello")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GROK_HOME=" + home, "XDG_CONFIG_HOME=" + home, "TERM=dumb"}
	output, _ := cmd.CombinedOutput()
	if debug, err := os.ReadFile(filepath.Join(home, "debug.log")); err == nil && ctx.Err() != nil {
		t.Log(string(debug))
	}
	require.NoError(t, ctx.Err(), string(output))
	if legacy {
		require.Contains(t, string(output), "missing field `created_at`", string(output))
		return
	}
	require.NotContains(t, string(output), "missing field", string(output))
	require.Contains(t, string(output), "beefapi-local-error-fixture", string(output))
	t.Log(string(output))
}
