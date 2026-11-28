package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestReferenceAudioInlineDataUsesSameMeasuredValidation(t *testing.T) {
	wav := referenceWAV(2)
	audio, err := LoadReferenceAudio(context.Background(), "data:audio/wav;base64,"+base64.StdEncoding.EncodeToString(wav))
	require.NoError(t, err)
	require.Equal(t, 2.0, audio.DurationSeconds)
	require.EqualValues(t, len(wav), audio.SizeBytes)
	for _, invalid := range []string{
		"data:image/png;base64,AAAA", "data:audio/wav,AAAA", "data:audio/wav;base64,!!!!",
		"data:audio/wav;base64," + strings.Repeat("A", base64.StdEncoding.EncodedLen(int(MaxUserAudioUploadBytes))+4),
	} {
		_, err := LoadReferenceAudio(context.Background(), invalid)
		require.Error(t, err)
	}
}

func referenceWAV(seconds float64) []byte {
	const rate = 8000
	size := int(seconds*rate) * 2
	b := make([]byte, 44+size)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], rate)
	binary.LittleEndian.PutUint32(b[28:], rate*2)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(size))
	return b
}

func TestReferenceAudioMeasuresActualBytesAndTrackEdits(t *testing.T) {
	for _, seconds := range []float64{1.2, 1.799, 1.8, 15, 30, 30.2} {
		duration, err := referenceAudioDuration(context.Background(), referenceWAV(seconds), ".wav")
		require.NoError(t, err)
		require.InDelta(t, seconds, duration, 0.00001)
	}
	frame := append([]byte{0xff, 0xfb, 0x90, 0}, make([]byte, 413)...)
	mp3Duration, err := referenceAudioDuration(context.Background(), bytes.Repeat(frame, 80), ".mp3")
	require.NoError(t, err)
	require.InDelta(t, 80.0*1152/44100, mp3Duration, 0.001)
	wav := referenceWAV(4)
	_, err = referenceAudioDuration(context.Background(), wav[:len(wav)/2], ".wav")
	require.ErrorContains(t, err, "truncated")
	data, err := os.ReadFile("testdata/reference-exact-4-seconds-audio.mp4")
	require.NoError(t, err)
	movie := bytes.Index(data, []byte("mvhd"))
	require.Greater(t, movie, 0)
	binary.BigEndian.PutUint32(data[movie+20:], 1)
	duration, err := referenceAudioDuration(context.Background(), data, ".m4a")
	require.NoError(t, err)
	require.InDelta(t, 4, duration, 0.001, "the movie header cannot replace track/edit duration")
	data, err = os.ReadFile("testdata/reference-audio-1.2-video-3.mp4")
	require.NoError(t, err)
	duration, err = referenceAudioDuration(context.Background(), data, ".m4a")
	require.NoError(t, err)
	require.InDelta(t, 1.2, duration, 0.001, "a longer video track must not hide short audio")
	timing := bytes.Index(data, []byte("stts"))
	require.Greater(t, timing, 0)
	binary.BigEndian.PutUint32(data[timing+12:], 0xffffffff)
	_, err = referenceAudioDuration(context.Background(), data, ".m4a")
	require.ErrorContains(t, err, "parsing budget", "reject huge declared samples before Probe can allocate them")
	ogg := make([]byte, 27)
	copy(ogg, "OggS")
	binary.LittleEndian.PutUint64(ogg[6:], 96000)
	_, err = referenceAudioDuration(context.Background(), ogg, ".opus")
	require.Error(t, err, "an empty Ogg page is not two seconds of audio")
	_, err = referenceAudioDuration(context.Background(), []byte("not audio"), ".mp3")
	require.Error(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = referenceAudioDuration(ctx, referenceWAV(2), ".wav")
	require.Error(t, err)
}

func TestReferenceAudioDownloadBoundsAndSignedURLs(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/huge":
			w.Header().Set("Content-Length", "16000000")
		case "/chunked":
			w.(http.Flusher).Flush()
			_, _ = io.Copy(w, io.LimitReader(zeroAudioReader{}, MaxUserAudioUploadBytes+2))
		case "/slow":
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			w.Header().Set("Content-Type", "audio/x-wav; charset=binary")
			_, _ = w.Write(referenceWAV(1.2))
		}
	}))
	defer server.Close()
	for _, path := range []string{"/voice.wav?signature=private-value", "/opaque?signature=private-value"} {
		audio, err := loadReferenceAudio(context.Background(), server.URL+path, server.Client())
		require.NoError(t, err)
		require.InDelta(t, 1.2, audio.DurationSeconds, 0.00001)
	}
	for _, path := range []string{"/huge", "/chunked"} {
		_, err := loadReferenceAudio(context.Background(), server.URL+path, server.Client())
		require.ErrorContains(t, err, "15 MiB")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := loadReferenceAudio(ctx, server.URL+"/slow?signature=private-value", server.Client())
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private-value")
	require.NotContains(t, err.Error(), "15 MiB", "an interrupted download must not be reported as oversized")
}

func TestReferenceAudioAACRejectsNonAdvancingAndTruncatedFrames(t *testing.T) {
	for _, data := range [][]byte{{0xff, 0xf1}, {0xff, 0xf1, 0x50, 0x80, 0, 0, 0}, {0xff, 0xf1, 0x50, 0x83, 0xff, 0xff, 0}} {
		_, err := referenceAudioDuration(context.Background(), data, ".aac")
		require.Error(t, err)
	}
	// Eight-byte ADTS frames: AAC-LC, 44.1 kHz, no CRC, one raw block.
	frame := []byte{0xff, 0xf1, 0x50, 0x80, 0x01, 0x1f, 0xfc, 0}
	duration, err := referenceAudioDuration(context.Background(), bytes.Repeat(frame, 100), ".aac")
	require.NoError(t, err)
	require.InDelta(t, 100.0*1024/44100, duration, 0.00001)
}

func TestReferenceAudioAACSamplingRateBounds(t *testing.T) {
	for _, tc := range []struct {
		index byte
		rate  int
	}{{0, 96000}, {12, 7350}, {13, 0}, {14, 0}, {15, 0}} {
		frame := []byte{0xff, 0xf1, 0x40 | tc.index<<2, 0x80, 0x01, 0x1f, 0xfc, 0}
		duration, err := referenceADTSAudioDuration(context.Background(), frame)
		if tc.rate == 0 {
			require.Error(t, err, "reserved sampling rate index %d", tc.index)
			continue
		}
		require.NoError(t, err)
		require.InDelta(t, 1024.0/float64(tc.rate), duration, 0.000001)
	}
}

func TestReferenceAudioMP4TableLengthBounds(t *testing.T) {
	for _, tc := range []struct {
		kind      string
		entrySize int
	}{{"stts", 8}, {"stsc", 12}} {
		t.Run(tc.kind, func(t *testing.T) {
			for _, payloadSize := range []int{7, 8 + tc.entrySize - 1, 8 + tc.entrySize} {
				box := make([]byte, 8+payloadSize)
				binary.BigEndian.PutUint32(box, uint32(len(box)))
				copy(box[4:], tc.kind)
				if payloadSize >= 8 {
					binary.BigEndian.PutUint32(box[12:], 1)
					binary.BigEndian.PutUint32(box[16:], 1)
				}
				err := validateReferenceAudioMP4Budget(context.Background(), box)
				if payloadSize == 8+tc.entrySize {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, "truncated")
				}
			}
		})
	}
}

func TestReferenceAudioOpaqueSignedMP4URLs(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-exact-4-seconds-audio.mp4")
	require.NoError(t, err)
	for _, contentType := range []string{"video/mp4", "audio/m4a", "application/mp4", "application/octet-stream", "application/x-object"} {
		t.Run(contentType, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", contentType)
				_, _ = w.Write(data)
			}))
			defer server.Close()
			audio, err := loadReferenceAudio(context.Background(), server.URL+"/opaque?signature=private-value", server.Client())
			require.NoError(t, err)
			require.InDelta(t, 4, audio.DurationSeconds, 0.001)
			require.InDelta(t, 4, audio.PresentedDurationSeconds, 0.001)
		})
	}
	require.Empty(t, referenceAudioExtension("/opaque", "application/x-object", []byte("xxxxxxxxftyp")), "a loose ftyp substring is not a container signature")
}

func TestReferenceAudioRejectsHeaderOnlyFLACAndAIFF(t *testing.T) {
	flac := make([]byte, 42)
	copy(flac, "fLaC")
	flac[4], flac[7] = 0x80, 34 // Final STREAMINFO block, no audio frames.
	binary.BigEndian.PutUint16(flac[8:], 4096)
	binary.BigEndian.PutUint16(flac[10:], 4096)
	binary.BigEndian.PutUint64(flac[18:], uint64(44100)<<44|uint64(15)<<36|88200)
	claimed, err := common.GetAudioDuration(context.Background(), bytes.NewReader(flac), ".flac")
	require.NoError(t, err)
	require.Equal(t, 2.0, claimed, "legacy parser only trusts declared sample count")
	_, err = referenceAudioDuration(context.Background(), flac, ".flac")
	require.ErrorContains(t, err, "use MP3, WAV or M4A")
	aiff := make([]byte, 54)
	copy(aiff, "FORM")
	binary.BigEndian.PutUint32(aiff[4:], 46)
	copy(aiff[8:], "AIFFCOMM")
	binary.BigEndian.PutUint32(aiff[16:], 18)
	binary.BigEndian.PutUint16(aiff[20:], 1)
	binary.BigEndian.PutUint32(aiff[22:], 88200)
	binary.BigEndian.PutUint16(aiff[26:], 16)
	copy(aiff[28:], []byte{0x40, 0x0e, 0xac, 0x44, 0, 0, 0, 0, 0, 0})
	copy(aiff[38:], "SSND")
	binary.BigEndian.PutUint32(aiff[42:], 8) // Header only, no PCM bytes.
	claimed, err = common.GetAudioDuration(context.Background(), bytes.NewReader(aiff), ".aiff")
	require.NoError(t, err)
	require.Equal(t, 2.0, claimed)
	for _, ext := range []string{".aiff", ".aif", ".aifc"} {
		_, err = referenceAudioDuration(context.Background(), aiff, ext)
		require.ErrorContains(t, err, "use MP3, WAV or M4A")
	}
}

func TestReferenceAudioMP4RejectsAmplifiedMetadataBeforeProbe(t *testing.T) {
	box := func(kind string, payload []byte) []byte {
		b := make([]byte, len(payload)+8)
		binary.BigEndian.PutUint32(b, uint32(len(b)))
		copy(b[4:], kind)
		copy(b[8:], payload)
		return b
	}
	trun := make([]byte, 8)
	binary.BigEndian.PutUint32(trun[4:], 60000)
	_, err := referenceAudioDuration(context.Background(), bytes.Repeat(box("trun", trun), 2), ".m4a")
	require.ErrorContains(t, err, "parsing budget", "zero-width trun entries must share one file budget")
	esds := append(make([]byte, 4), bytes.Repeat([]byte{5, 0}, 129)...)
	_, err = referenceAudioDuration(context.Background(), box("esds", esds), ".m4a")
	require.ErrorContains(t, err, "descriptor parsing budget")
	_, err = referenceAudioDuration(context.Background(), box("keys", bytes.Repeat([]byte{0xff}, 8)), ".m4a")
	require.ErrorContains(t, err, "unsupported MP4 metadata")
	esds = append(make([]byte, 4), []byte{5, 0x80, 0x80, 0x80, 0x80, 0}...)
	_, err = referenceAudioDuration(context.Background(), box("esds", esds), ".m4a")
	require.ErrorContains(t, err, "descriptor length")
}

type zeroAudioReader struct{}

func (zeroAudioReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestReferenceAudioAlwaysRejectsPrivateDNSAndUnsafeRedirects(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	settings.AllowPrivateIp = true
	settings.ApplyIPFilterForDomain = false
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer server.Close()
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{u.Port(), "443"}
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{127, 0, 0, 1} })
	_, err = LoadReferenceAudio(context.Background(), "https://audio.example:"+u.Port()+"/voice.wav")
	require.Error(t, err)
	require.Zero(t, hits.Load())
	protection, err := common.NewSSRFProtection(false, false, false, nil, nil, nil, true)
	require.NoError(t, err)
	for _, rawURL := range []string{"http://audio.example/a.wav", "https://user:secret@audio.example/a.wav", "https://127.0.0.1/a.wav", "https://169.254.169.254/a.wav", "https://[::1]/a.wav"} {
		require.Error(t, validateReferenceAudioURL(rawURL, protection))
	}
	require.NoError(t, validateReferenceAudioURL("https://audio.example/a.wav", protection))
}

func TestReferenceAudioDNSResolutionHonorsRequestDeadline(t *testing.T) {
	setupProtectedDownloadTest(t)
	oldResolver := net.DefaultResolver
	dnsStarted := make(chan struct{})
	var startedOnce sync.Once
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		startedOnce.Do(func() { close(dnsStarted) })
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	t.Cleanup(func() { net.DefaultResolver = oldResolver })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := LoadReferenceAudio(ctx, "https://deadline.example/voice.wav")
	require.Error(t, err)
	require.Less(t, time.Since(started), time.Second, "a preflight DNS lookup must not escape the request deadline")
	// Transport can return cancellation before its dial goroutine unwinds.
	// Observe the resolver read before restoring the global test-only resolver.
	select {
	case <-dnsStarted:
	case <-time.After(time.Second):
		t.Fatal("protected DNS lookup did not start")
	}
}
