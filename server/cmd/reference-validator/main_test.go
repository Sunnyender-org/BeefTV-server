package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWrapValidatorHandlerHealthz(t *testing.T) {
	innerCalled := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerCalled = true
		w.WriteHeader(http.StatusAccepted)
	})
	h := wrapValidatorHandler(inner, "abc1234", 1796470000)

	// GET /healthz returns 200 JSON with commit and start_time without calling inner handler.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "abc1234", rec.Header().Get("X-Reference-Validator-Commit"))
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.False(t, innerCalled)

	var body struct {
		OK        bool   `json:"ok"`
		Commit    string `json:"commit"`
		StartTime int64  `json:"start_time"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.True(t, body.OK)
	require.Equal(t, "abc1234", body.Commit)
	require.Equal(t, int64(1796470000), body.StartTime)

	// Non-GET on /healthz returns 405.
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	require.Equal(t, http.StatusMethodNotAllowed, postRec.Code)
	require.False(t, innerCalled)

	// Other paths still forward to inner handler with commit header.
	otherRec := httptest.NewRecorder()
	h.ServeHTTP(otherRec, httptest.NewRequest(http.MethodPost, "/internal/cos-image-transfer", nil))
	require.Equal(t, http.StatusAccepted, otherRec.Code)
	require.Equal(t, "abc1234", otherRec.Header().Get("X-Reference-Validator-Commit"))
	require.True(t, innerCalled)
}
