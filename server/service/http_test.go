package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIOCopyBytesPreservesHostHeaders(t *testing.T) {
	for _, casing := range []struct {
		name string
		key  func(string) string
	}{
		{"canonical", http.CanonicalHeaderKey},
		{"lowercase", strings.ToLower},
		{"uppercase", strings.ToUpper},
	} {
		t.Run(casing.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			host := http.Header{
				common.RequestIdKey:      {"host-request-id"},
				"X-New-Api-Version":      {"host-version"},
				"X-New-Api-Commit":       {"host-commit"},
				"X-New-Api-Build-Source": {""}, // Middleware may own an empty value.
			}
			upstream := http.Header{}
			for key, values := range host {
				c.Writer.Header().Set(key, values[0])
				upstream[casing.key(key)] = []string{"upstream-override"}
			}
			upstream[casing.key("Content-Length")] = []string{"999"}
			upstream["Content-Type"] = []string{"application/json"}
			upstream["X-Upstream-Trace"] = []string{"provider-trace"}
			upstream["X-Empty-Values"] = nil
			upstream["X-Empty-Slice"] = []string{}
			data := []byte(`{"answer":"fixture"}`)
			err := IOCopyBytes(c, &http.Response{StatusCode: http.StatusCreated, Header: upstream}, data)
			require.NoError(t, err)
			response := recorder.Result()
			for key, values := range host {
				require.Equal(t, values, response.Header.Values(key), key)
			}
			require.Equal(t, "application/json", response.Header.Get("Content-Type"))
			require.Equal(t, "provider-trace", response.Header.Get("X-Upstream-Trace"))
			require.EqualValues(t, len(data), response.ContentLength)
			require.Equal(t, http.StatusCreated, response.StatusCode)
			require.Equal(t, data, recorder.Body.Bytes())
		})
	}
}

func TestIOCopyBytesWithoutHostBuildHeaders(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	upstream := http.Header{
		"x-oneapi-request-id":    {"upstream-request-id"},
		"x-new-api-version":      {"upstream-version"},
		"x-new-api-commit":       {"upstream-commit"},
		"x-new-api-build-source": {"upstream-build"},
		"X-Legal-Empty-Value":    {""},
	}
	require.NoError(t, IOCopyBytes(c, &http.Response{StatusCode: http.StatusOK, Header: upstream}, []byte("fixture")))
	response := recorder.Result()
	require.Empty(t, response.Header.Get(common.RequestIdKey), "upstream cannot supply the host request ID")
	require.Equal(t, "upstream-version", response.Header.Get("X-New-Api-Version"))
	require.Equal(t, "upstream-commit", response.Header.Get("X-New-Api-Commit"))
	require.Equal(t, "upstream-build", response.Header.Get("X-New-Api-Build-Source"))
	require.Equal(t, []string{""}, response.Header.Values("X-Legal-Empty-Value"))
}
