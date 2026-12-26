package controller

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDecodeBeefTVSandboxJSONBodyLimits(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// >1 MiB valid JSON payload must be accepted (fits novel-to-manju-agent & up to 4 MiB raw skill zips).
	payloadBytes := bytes.Repeat([]byte("a"), 1100*1024)
	body, err := json.Marshal(service.BeefTVSandboxRunRequest{
		Interpreter: "python3",
		ScriptPath:  "scripts/big.py",
		Files: []service.BeefTVSandboxFileInput{{
			Path:          "scripts/big.py",
			ContentBase64: base64.StdEncoding.EncodeToString(payloadBytes),
		}},
	})
	require.NoError(t, err)
	require.Greater(t, int64(len(body)), cloudSyncSmallJSONBodyLimit)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/beeftv/sandbox/skill-script/run", bytes.NewReader(body))
	var dst service.BeefTVSandboxRunRequest
	require.True(t, decodeBeefTVSandboxJSON(c, &dst))
	require.Equal(t, "scripts/big.py", dst.ScriptPath)

	// >6 MiB payload must fail closed with HTTP 413.
	tooBig := `{"interpreter":"python3","script_path":"scripts/a.py","files":[{"path":"scripts/a.py","content_base64":"` + strings.Repeat("A", int(beeftvSandboxMaxJSONBodyBytes)+1024) + `"}]}`
	recBig := httptest.NewRecorder()
	cBig, _ := gin.CreateTestContext(recBig)
	cBig.Request = httptest.NewRequest(http.MethodPost, "/v1/beeftv/sandbox/skill-script/run", strings.NewReader(tooBig))
	var dstBig service.BeefTVSandboxRunRequest
	require.False(t, decodeBeefTVSandboxJSON(cBig, &dstBig))
	require.Equal(t, http.StatusRequestEntityTooLarge, recBig.Code)
}
