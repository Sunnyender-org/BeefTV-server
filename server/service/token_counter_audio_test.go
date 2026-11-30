package service

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func TestEstimateRequestTokenPreservesUnsupportedAudioFormatError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousCountToken := constant.CountToken
	constant.CountToken = true
	t.Cleanup(func() { constant.CountToken = previousCountToken })

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "clip.pcm")
	if err != nil {
		t.Fatalf("create multipart form file: %v", err)
	}
	if _, err := part.Write([]byte{0x00, 0x01, 0x02, 0x03}); err != nil {
		t.Fatalf("write audio bytes: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	c.Request = req

	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeAudioTranscription,
		RelayFormat:     types.RelayFormatOpenAIAudio,
		ForcePreConsume: true,
	}
	_, err = EstimateRequestToken(c, &types.TokenCountMeta{}, info)
	if err == nil {
		t.Fatal("expected unsupported audio format error for .pcm")
	}
	if !errors.Is(err, common.ErrUnsupportedAudioFormat) {
		t.Fatalf("expected errors.Is(err, common.ErrUnsupportedAudioFormat), got %v", err)
	}
}
