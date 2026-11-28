package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestCOSImageReferenceUploadAndDurableCleanup(t *testing.T) {
	db := setupOnlineExperienceVideoSubmitDB(t)
	previous := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previous })
	require.NoError(t, db.AutoMigrate(&model.COSImageReference{}))
	store := primaryCOSFixture(t)
	api := store.api.(*fakeS3)
	configureImageUploadTest(t, api, false)
	// Signature is enough for MIME detection; content is passed unchanged.
	data := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 1024)...)
	value, err := UploadCOSImageReference(context.Background(), data)
	require.NoError(t, err)
	signed, parseErr := url.Parse(value)
	require.NoError(t, parseErr)
	require.Equal(t, "3600", signed.Query().Get("X-Amz-Expires"))
	var rows []model.COSImageReference
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Contains(t, rows[0].ObjectKey, cosImageReferencePrefix)
	require.Equal(t, data, api.objects[rows[0].ObjectKey].Body)
	require.Equal(t, "image/png", api.objects[rows[0].ObjectKey].ContentType)
	require.NoError(t, CleanupCOSImageReferences(context.Background(), time.Now()))
	require.Len(t, api.objects, 1)
	api.deleteErr = errors.New("temporary failure")
	require.Error(t, CleanupCOSImageReferences(context.Background(), time.Now().Add(3*time.Hour)))
	var count int64
	require.NoError(t, db.Model(&model.COSImageReference{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	api.deleteErr = nil
	require.NoError(t, CleanupCOSImageReferences(context.Background(), time.Now().Add(3*time.Hour)))
	require.Empty(t, api.objects)
	require.NoError(t, db.Model(&model.COSImageReference{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCOSImageReferenceFailedPutRetainsReceiptAndRedactsError(t *testing.T) {
	db := setupOnlineExperienceVideoSubmitDB(t)
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	require.NoError(t, db.AutoMigrate(&model.COSImageReference{}))
	store := primaryCOSFixture(t)
	api := store.api.(*fakeS3)
	api.putErr = errors.New("direct PUT must not be used")
	configureImageUploadTest(t, api, true)
	url, err := UploadCOSImageReference(context.Background(), []byte("\x89PNG\r\n\x1a\nimage"))
	require.Empty(t, url)
	require.ErrorContains(t, err, "upload failed")
	require.NotContains(t, err.Error(), "secret")
	var count int64
	require.NoError(t, db.Model(&model.COSImageReference{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, CleanupCOSImageReferences(context.Background(), time.Now().Add(3*time.Hour)))
	require.NoError(t, db.Model(&model.COSImageReference{}).Count(&count).Error)
	require.Zero(t, count)
}

// A real presigner signs the capability; only the transport is substituted. The
// fake storage never receives PutObject from the API under test.
func configureImageUploadTest(t *testing.T, api *fakeS3, fail bool) {
	t.Helper()
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/internal/cos-image-upload", r.URL.Path)
		raw, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Transfer-Metadata"))
		require.NoError(t, err)
		mac := hmac.New(sha256.New, []byte(strings.Repeat("K", 32)))
		mac.Write([]byte("cos-image-upload-v1\n"))
		mac.Write(raw)
		require.Equal(t, base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), r.Header.Get("X-Transfer-Signature"))
		var job struct {
			ObjectKey  string `json:"object_key"`
			TargetURL  string `json:"target_url"`
			ContentMD5 string `json:"content_md5"`
			Size       int    `json:"size"`
		}
		require.NoError(t, common.Unmarshal(raw, &job))
		target, err := url.Parse(job.TargetURL)
		require.NoError(t, err)
		require.Contains(t, target.Query().Get("X-Amz-SignedHeaders"), "content-md5")
		require.Contains(t, target.Query().Get("X-Amz-SignedHeaders"), "x-cos-forbid-overwrite")
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Len(t, body, job.Size)
		require.EqualValues(t, len(body), r.ContentLength)
		if fail {
			w.WriteHeader(502)
			io.WriteString(w, `{"error":"credential=secret and signed-url"}`)
			return
		}
		api.mu.Lock()
		api.objects[job.ObjectKey] = memoryStoredObject{Body: body, ContentType: r.Header.Get("Content-Type")}
		api.mu.Unlock()
		io.WriteString(w, fmt.Sprintf(`{"size":%d}`, len(body)))
	})
}
