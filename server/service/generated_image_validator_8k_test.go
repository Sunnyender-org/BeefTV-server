package service

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestGeneratedImageValidatorAccepts8KAndRejectsAboveCap(t *testing.T) {
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)

	// An 8192x8192 solid RGBA PNG compresses tightly in zlib while testing full
	// 67,108,864-pixel streaming validation under MaxGeneratedImagePixels (72 Mi).
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	require.NoError(t, enc.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8192, 8192))))
	png8K := buf.Bytes()

	t.Run("accepts 8192x8192 PNG", func(t *testing.T) {
		job := generatedImageTestJob(png8K)
		generatedImageTestTransport(t, func(*http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			w.Write(png8K)
			return w.Result(), nil
		})
		req, _ := validatorTestRequest(t, job, key)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		var receipt referenceValidationReceipt
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &receipt))
		require.Empty(t, receipt.Error)
		require.Equal(t, "image/png", receipt.Mime)
		require.Equal(t, int64(len(png8K)), receipt.Bytes)
	})

	t.Run("rejects >72MP image before full decode", func(t *testing.T) {
		over := append([]byte(nil), tinyPNG(t)...)
		binary.BigEndian.PutUint32(over[16:20], 9000)
		binary.BigEndian.PutUint32(over[20:24], 9000)
		binary.BigEndian.PutUint32(over[29:33], crc32.ChecksumIEEE(over[12:29]))
		job := generatedImageTestJob(over)
		generatedImageTestTransport(t, func(*http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			w.Write(over)
			return w.Result(), nil
		})
		req, _ := validatorTestRequest(t, job, key)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		var receipt referenceValidationReceipt
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &receipt))
		require.Equal(t, "format", receipt.Error)
	})
}
