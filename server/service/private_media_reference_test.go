package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

func TestPrivateMediaReferenceRoundtripAndIsolation(t *testing.T) {
	_, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)

	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	prevNow := videoReferenceNow
	videoReferenceNow = func() time.Time { return now }
	t.Cleanup(func() { videoReferenceNow = prevNow })

	pngBytes := tinyPNG(t)
	session := mustCreateImageUpload(t, 42, 99, pngBytes)
	require.NoError(t, simulateSignedPut(api, session, pngBytes))

	ctx := WithMediaReferencePublicOrigin(context.Background(), "https://beeftv.cn")
	result, err := CompleteVideoReferenceUpload(ctx, 42, 99, session.Ticket)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(result.URL, "https://beeftv.cn"+PrivateMediaReferencePathPrefix))
	require.True(t, IsPrivateMediaReferenceURL(result.URL))
	require.True(t, IsDirectMediaOrPrivateRefHTTPS(result.URL, "image"))
	require.False(t, IsDirectMediaOrPrivateRefHTTPS(result.URL, "video"), "image private ref must not pass a video slot validator")
	require.False(t, IsDirectImageHTTPS(result.URL), "output validators must keep rejecting own host private refs")
	require.False(t, IsPrivateMediaReferenceURL("https://evil.example/v1/media/refs/a.b.c"))
	require.False(t, IsPrivateMediaReferenceURL(strings.Replace(result.URL, "https://", "http://", 1)), "cleartext http on public host must be rejected")
	require.Equal(t, now.Add(24*time.Hour), result.ExpiresAt)

	// Owner resolves to a fresh signed object-storage URL.
	resolved, matched, err := ResolvePrivateMediaReferenceURL(context.Background(), 42, result.URL)
	require.NoError(t, err)
	require.True(t, matched)
	require.True(t, strings.HasPrefix(resolved, "https://images.example.invalid/o/"))
	require.True(t, strings.HasSuffix(resolved, "/file.png"))

	// Cleartext http:// on public host must not match extraction either.
	_, matched, err = ResolvePrivateMediaReferenceURL(context.Background(), 42, strings.Replace(result.URL, "https://", "http://", 1))
	require.NoError(t, err)
	require.False(t, matched)

	// Another user is forbidden from resolving someone else's private reference.
	_, matched, err = ResolvePrivateMediaReferenceURL(context.Background(), 43, result.URL)
	require.True(t, matched)
	require.ErrorIs(t, err, ErrPrivateMediaReferenceOwner)
	status, code, _ := PrivateMediaReferenceErrorStatus(err)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, "media_reference_forbidden", code)

	// Tampered token fails HMAC verification.
	_, matched, err = ResolvePrivateMediaReferenceURL(context.Background(), 42, result.URL+"x")
	require.True(t, matched)
	require.ErrorIs(t, err, ErrPrivateMediaReferenceInvalid)
	status, code, _ = PrivateMediaReferenceErrorStatus(err)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_media_reference", code)

	// Unrelated external URL passes through untouched.
	extURL := "https://cdn.example.com/public/photo.png"
	unchanged, matched, err := ResolvePrivateMediaReferenceURL(context.Background(), 42, extURL)
	require.NoError(t, err)
	require.False(t, matched)
	require.Equal(t, extURL, unchanged)

	// After 24h TTL expires, resolution fails closed.
	now = now.Add(24*time.Hour + time.Second)
	_, matched, err = ResolvePrivateMediaReferenceURL(context.Background(), 42, result.URL)
	require.True(t, matched)
	require.ErrorIs(t, err, ErrPrivateMediaReferenceInvalid)
}

func TestResolvePrivateMediaReferencesInJSONAndMultipart(t *testing.T) {
	_, cosAPI, _ := setupCOSObjectFixture(t)
	legacy, _, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	mediaStorageBackend = mediaStorageBackendCOS

	pngBytes := tinyPNG(t)
	session, err := CreateVideoReferenceUpload(context.Background(), 77, 88, VideoReferenceUploadRequest{
		Kind: "image", Bytes: int64(len(pngBytes)), SHA256: sha256Hex(pngBytes), Mime: "image/png",
	})
	require.NoError(t, err)
	ticket, err := decodeVideoReferenceTicket(legacy.keyring, session.Ticket)
	require.NoError(t, err)
	staging, err := BuildCOSObjectKey(ObjectKindTransientImage, ticket.StagingID)
	require.NoError(t, err)
	_, err = cosAPI.PutObject(context.Background(), &s3.PutObjectInput{
		Key:         aws.String(staging),
		Body:        bytes.NewReader(pngBytes),
		ContentType: aws.String("image/png"),
	})
	require.NoError(t, err)
	completed, err := CompleteVideoReferenceUpload(context.Background(), 77, 88, session.Ticket)
	require.NoError(t, err)

	// Hot-path COS private-ref expansion must NOT touch Postgres (model.DB == nil still succeeds).
	prevDB := model.DB
	model.DB = nil
	t.Cleanup(func() { model.DB = prevDB })

	// JSON rewrite resolves all occurrences without HTML-escaping '&' in COS SigV4 URLs.
	rawJSON, err := json.Marshal(map[string]any{
		"model": "dola-seedream-5-5-261028",
		"image": []string{completed.URL, "https://cdn.example.com/a.png", completed.URL},
	})
	require.NoError(t, err)
	rewritten, changed, err := ResolvePrivateMediaReferencesInJSON(context.Background(), 77, rawJSON)
	require.NoError(t, err)
	require.True(t, changed)
	require.NotContains(t, string(rewritten), PrivateMediaReferencePathPrefix)
	require.NotContains(t, string(rewritten), `\u0026`)
	require.Contains(t, string(rewritten), ".cos.example.invalid/")

	// PHP-style JSON-escaped slashes (\/) and unicode-escaped slashes (\u002f) must also expand.
	phpEscaped := []byte(`{"model":"seedream","image":["` + strings.ReplaceAll(completed.URL, "/", `\/`) + `"]}`)
	rewrittenPHP, changedPHP, err := ResolvePrivateMediaReferencesInJSON(context.Background(), 77, phpEscaped)
	require.NoError(t, err)
	require.True(t, changedPHP)
	require.Contains(t, string(rewrittenPHP), ".cos.example.invalid/")
	require.NotContains(t, string(rewrittenPHP), "media/refs")

	unicodeEscaped := []byte(`{"model":"seedream","image":["` + strings.ReplaceAll(completed.URL, "/", `\u002f`) + `"]}`)
	rewrittenUni, changedUni, err := ResolvePrivateMediaReferencesInJSON(context.Background(), 77, unicodeEscaped)
	require.NoError(t, err)
	require.True(t, changedUni)
	require.Contains(t, string(rewrittenUni), ".cos.example.invalid/")

	var decoded struct {
		Image []string `json:"image"`
	}
	require.NoError(t, json.Unmarshal(rewritten, &decoded))
	require.Len(t, decoded.Image, 3)
	require.Equal(t, decoded.Image[0], decoded.Image[2])
	require.Equal(t, "https://cdn.example.com/a.png", decoded.Image[1])

	// Multipart rewrite expands text fields (plain + JSON) while preserving binary file parts.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	require.NoError(t, mw.WriteField("image_url", completed.URL))
	require.NoError(t, mw.WriteField("meta", `{"ref":"`+strings.ReplaceAll(completed.URL, "/", `\/`)+`"}`))
	fw, err := mw.CreateFormFile("mask", "mask.bin")
	require.NoError(t, err)
	binaryPayload := []byte{0x00, 0x01, 0x02, 0xff}
	_, err = fw.Write(binaryPayload)
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	nextCT, nextBody, mpChanged, err := ResolvePrivateMediaReferencesInMultipart(context.Background(), 77, mw.FormDataContentType(), buf.Bytes())
	require.NoError(t, err)
	require.True(t, mpChanged)
	_, params, err := mime.ParseMediaType(nextCT)
	require.NoError(t, err)

	mr := multipart.NewReader(bytes.NewReader(nextBody), params["boundary"])
	fields := map[string]string{}
	var gotFile []byte
	for {
		part, nextErr := mr.NextPart()
		if nextErr == io.EOF {
			break
		}
		require.NoError(t, nextErr)
		data, readErr := io.ReadAll(part)
		require.NoError(t, readErr)
		if part.FileName() != "" {
			gotFile = data
		} else {
			fields[part.FormName()] = string(data)
		}
	}
	require.Contains(t, fields["image_url"], ".cos.example.invalid/")
	require.Contains(t, fields["meta"], ".cos.example.invalid/")
	require.NotContains(t, fields["meta"], PrivateMediaReferencePathPrefix)
	require.Equal(t, binaryPayload, gotFile)
}
