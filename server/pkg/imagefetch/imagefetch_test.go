package imagefetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateRequiresCompleteDecodableImage(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0x21, G: 0x6e, B: 0xa6, A: 0xff})
	var body bytes.Buffer
	require.NoError(t, png.Encode(&body, img))

	contentType, err := Validate(body.Bytes())
	require.NoError(t, err)
	require.Equal(t, "image/png", contentType)

	_, err = Validate([]byte{'\x89', 'P', 'N', 'G', '\r', '\n', '\x1a', '\n'})
	require.ErrorIs(t, err, ErrNotImage)
}

func TestValidateGIFOrSVG(t *testing.T) {
	palette := color.Palette{color.Black, color.White}
	frame1 := image.NewPaletted(image.Rect(0, 0, 4, 4), palette)
	frame2 := image.NewPaletted(image.Rect(0, 0, 4, 4), palette)
	var gifBuf bytes.Buffer
	require.NoError(t, gif.EncodeAll(&gifBuf, &gif.GIF{
		Image: []*image.Paletted{frame1, frame2},
		Delay: []int{20, 20},
	}))
	_, err := Validate(gifBuf.Bytes())
	require.ErrorIs(t, err, ErrNotImage, "raster Validate must remain PNG/JPEG/WebP only")
	mime, err := ValidateGIFOrSVG(gifBuf.Bytes())
	require.NoError(t, err)
	require.Equal(t, "image/gif", mime)

	svgBody := []byte(`<svg viewBox="0 0 1920 1088" xmlns="http://www.w3.org/2000/svg"><rect width="1920" height="1088" fill="#000"/><circle cx="960" cy="544" r="200" fill="#fc0"/></svg>`)
	_, err = Validate(svgBody)
	require.ErrorIs(t, err, ErrNotImage)
	mime, err = ValidateGIFOrSVG(svgBody)
	require.NoError(t, err)
	require.Equal(t, "image/svg+xml", mime)

	for _, bad := range [][]byte{
		[]byte("GIF89a"),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10">`),
	} {
		_, err := ValidateGIFOrSVG(bad)
		require.ErrorIs(t, err, ErrNotImage)
	}
}

func TestResultDownloadRetriesGETOnlyAndHonorsPermanentFailures(t *testing.T) {
	var pngBody bytes.Buffer
	require.NoError(t, png.Encode(&pngBody, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	for _, status := range []int{503, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				require.Equal(t, "GET", r.Method)
				if calls == 1 {
					w.WriteHeader(status)
					return
				}
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(pngBody.Bytes())
			}))
			defer srv.Close()
			dialer := &net.Dialer{}
			network := Network{
				TLSClientConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig,
				LookupIPAddr: func(context.Context, string) ([]net.IPAddr, error) {
					return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
				},
				DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
					return dialer.DialContext(ctx, network, strings.TrimPrefix(srv.URL, "https://"))
				},
			}
			body, _, err := DownloadWithNetwork(context.Background(), "https://example.com/result.png", 1<<20, network)
			if status == 503 {
				require.NoError(t, err)
				require.Equal(t, pngBody.Bytes(), body)
				require.Equal(t, 2, calls)
			} else {
				require.ErrorIs(t, err, ErrDownloadFailed)
				require.Equal(t, 1, calls)
			}
		})
	}
}

func TestValidateStreamHashesCompletePayloadAndClosesBothReads(t *testing.T) {
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 3))))
	// Decoders may finish before the HTTP object does. The receipt still binds
	// every byte, including legal trailing data, without a ReadAll allocation.
	data := append(encoded.Bytes(), bytes.Repeat([]byte{0x7f}, 70<<10)...)
	var opened []*streamTestBody
	result, err := ValidateStream(func() (io.ReadCloser, error) {
		body := &streamTestBody{Reader: bytes.NewReader(data)}
		opened = append(opened, body)
		return body, nil
	})
	require.NoError(t, err)
	require.Len(t, opened, 2)
	for _, body := range opened {
		require.True(t, body.closed)
	}
	require.EqualValues(t, len(data), result.SizeBytes)
	sum := sha256.Sum256(data)
	require.Equal(t, hex.EncodeToString(sum[:]), result.SHA256Hex)
	require.Equal(t, "image/png", result.ContentType)
}

func TestValidateStreamBoundsPixelsBeforeSecondOpen(t *testing.T) {
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	data := encoded.Bytes()
	binary.BigEndian.PutUint32(data[16:20], 1<<31)
	binary.BigEndian.PutUint32(data[20:24], 1<<31)
	binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
	opened := 0
	var body *streamTestBody
	_, err := ValidateStream(func() (io.ReadCloser, error) {
		opened++
		body = &streamTestBody{Reader: bytes.NewReader(data)}
		return body, nil
	})
	require.ErrorIs(t, err, ErrNotImage)
	require.Equal(t, 1, opened)
	require.True(t, body.closed)
}

type streamTestBody struct {
	*bytes.Reader
	closed bool
}

func (b *streamTestBody) Close() error { b.closed = true; return nil }

func TestValidateStreamRejectsDistantTIFFBeforeDecoderRead(t *testing.T) {
	// TIFF's directory points near 4 GiB, but default generated-image policy
	// excludes TIFF. No decoder should attempt to buffer that encoded prefix.
	prefix := []byte{'I', 'I', 42, 0, 0, 0, 0, 0xff}
	body := &streamLimitedProbe{reader: io.MultiReader(bytes.NewReader(prefix), io.LimitReader(streamZeroReader{}, 128<<10))}
	opens := 0
	_, err := ValidateStream(func() (io.ReadCloser, error) { opens++; return body, nil })
	require.ErrorIs(t, err, ErrNotImage)
	require.Equal(t, 1, opens)
	require.LessOrEqual(t, body.bytes, int64(32))
	require.True(t, body.closed)
}

func TestValidateStreamAcceptsJPEGWithLargeMetadata(t *testing.T) {
	var encoded bytes.Buffer
	require.NoError(t, jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil))
	data := append([]byte(nil), encoded.Bytes()[:2]...)
	app := make([]byte, 65537)
	app[0], app[1], app[2], app[3] = 0xff, 0xe1, 0xff, 0xff
	for i := 0; i < 32; i++ {
		data = append(data, app...)
	}
	data = append(data, encoded.Bytes()[2:]...)
	require.Greater(t, len(data), 1<<20)
	var readers []*streamLimitedProbe
	result, err := ValidateStream(func() (io.ReadCloser, error) {
		body := &streamLimitedProbe{reader: bytes.NewReader(data)}
		readers = append(readers, body)
		return body, nil
	})
	require.NoError(t, err)
	require.Equal(t, "image/jpeg", result.ContentType)
	require.EqualValues(t, len(data), result.SizeBytes)
	sum := sha256.Sum256(data)
	require.Equal(t, hex.EncodeToString(sum[:]), result.SHA256Hex)
	require.Greater(t, readers[0].bytes, int64(1<<20), "supported metadata must remain streamed without a header-size cap")
	for _, reader := range readers {
		require.True(t, reader.closed)
	}
}

type streamLimitedProbe struct {
	reader io.Reader
	bytes  int64
	closed bool
}

func (r *streamLimitedProbe) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.bytes += int64(n)
	return n, err
}
func (r *streamLimitedProbe) Close() error { r.closed = true; return nil }

type streamZeroReader struct{}

func (streamZeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestDownloadAllowsGuangzhouInternalCOSOnly(t *testing.T) {
	var pngBody bytes.Buffer
	require.NoError(t, png.Encode(&pngBody, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBody.Bytes())
	}))
	defer srv.Close()
	dialer := &net.Dialer{}
	tlsCfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsCfg.InsecureSkipVerify = true
	network := Network{
		TLSClientConfig: tlsCfg,
		LookupIPAddr: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("169.254.0.47")}}, nil
		},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			require.Equal(t, "169.254.0.47:443", address)
			return dialer.DialContext(ctx, network, strings.TrimPrefix(srv.URL, "https://"))
		},
	}
	body, mime, err := DownloadWithNetwork(context.Background(), "https://bucket-1234567890.cos.ap-guangzhou.myqcloud.com/a.png", 1<<20, network)
	require.NoError(t, err)
	require.Equal(t, "image/png", mime)
	require.Equal(t, pngBody.Bytes(), body)

	_, _, err = DownloadWithNetwork(context.Background(), "https://evil.example/a.png", 1<<20, network)
	require.ErrorIs(t, err, ErrURLBlocked)

	imdsNet := network
	imdsNet.LookupIPAddr = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
	}
	_, _, err = DownloadWithNetwork(context.Background(), "https://bucket-1234567890.cos.ap-guangzhou.myqcloud.com/a.png", 1<<20, imdsNet)
	require.ErrorIs(t, err, ErrURLBlocked)
}

func TestDialPublicHTTPSBlocksGuangzhouInternalCOS(t *testing.T) {
	t.Setenv("COS_ALLOW_GUANGZHOU_INTERNAL_HOST_SSRF", "true")
	dialCalled := false
	netCfg := Network{
		LookupIPAddr: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("169.254.0.47")}}, nil
		},
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			dialCalled = true
			return nil, ErrDownloadFailed
		},
	}
	_, err := DialPublicHTTPS(context.Background(), "tcp", "bucket-1234567890.cos.ap-guangzhou.myqcloud.com:443", netCfg)
	require.ErrorIs(t, err, ErrURLBlocked)
	require.False(t, dialCalled)
	require.False(t, IsPublicIP(net.ParseIP("169.254.0.47")))
	require.True(t, IsPublicIP(net.ParseIP("93.184.216.34")))
}

func TestValidateGIFOrSVGStream(t *testing.T) {
	palette := color.Palette{color.Black, color.White}
	frame1 := image.NewPaletted(image.Rect(0, 0, 4, 4), palette)
	frame2 := image.NewPaletted(image.Rect(0, 0, 4, 4), palette)
	var gifBuf bytes.Buffer
	require.NoError(t, gif.EncodeAll(&gifBuf, &gif.GIF{
		Image: []*image.Paletted{frame1, frame2},
		Delay: []int{20, 20},
	}))
	gifSum := sha256.Sum256(gifBuf.Bytes())
	gifRes, err := ValidateGIFOrSVGStream(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(gifBuf.Bytes())), nil
	}, 1024)
	require.NoError(t, err)
	require.Equal(t, "image/gif", gifRes.ContentType)
	require.EqualValues(t, len(gifBuf.Bytes()), gifRes.SizeBytes)
	require.Equal(t, hex.EncodeToString(gifSum[:]), gifRes.SHA256Hex)
	require.Equal(t, 4, gifRes.Width)
	require.Equal(t, 4, gifRes.Height)

	// Exceeding total frame pixel budget rejects the GIF on the first O(1)
	// pre-scan pass before gif.DecodeAll is ever called.
	openCalls := 0
	_, err = ValidateGIFOrSVGStream(func() (io.ReadCloser, error) {
		openCalls++
		return io.NopCloser(bytes.NewReader(gifBuf.Bytes())), nil
	}, 20)
	require.ErrorIs(t, err, ErrNotImage)
	require.Equal(t, 1, openCalls)

	// Streaming SVG validation handles BOM + large payloads + embedded raster
	// data URIs and safe <style> gradients without copying multi-MB attributes.
	var svgBuf bytes.Buffer
	svgBuf.Write([]byte("\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n"))
	svgBuf.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1920 1088">`)
	svgBuf.WriteString(`<defs><style>.bg{fill:url(#g1)}</style><linearGradient id="g1"/></defs>`)
	svgBuf.WriteString(`<image href="data:image/png;base64,` + strings.Repeat("AAAA", 4096) + `"/>`)
	for i := 0; i < 4000; i++ {
		svgBuf.WriteString(`<rect x="0" y="0" width="10" height="10" class="bg"/>`)
	}
	svgBuf.WriteString(`</svg>`)
	svgBytes := svgBuf.Bytes()
	svgSum := sha256.Sum256(svgBytes)
	svgRes, err := ValidateGIFOrSVGStream(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(svgBytes)), nil
	}, 1024)
	require.NoError(t, err)
	require.Equal(t, "image/svg+xml", svgRes.ContentType)
	require.EqualValues(t, len(svgBytes), svgRes.SizeBytes)
	require.Equal(t, hex.EncodeToString(svgSum[:]), svgRes.SHA256Hex)

	deepSVG := `<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat("<g>", maxSVGDepth+2) + strings.Repeat("</g>", maxSVGDepth+2) + `</svg>`
	for _, bad := range [][]byte{
		[]byte("GIF89a"),
		[]byte(`<html><body><svg></svg></body></html>`),
		[]byte(`<?xml-stylesheet type="text/xsl" href="evil.xsl"?><svg xmlns="http://www.w3.org/2000/svg"/>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><foreignObject><div/></foreignObject></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><iframe src="https://evil.invalid"/></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><object data="https://evil.invalid"/></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><embed src="https://evil.invalid"/></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><handler/></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><a href="javascript:alert(1)"/></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><a href="java&#x09;script:alert(1)"/></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><a href="vbscript:msgbox(1)"/></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><a href="data:text/html,&lt;script&gt;alert(1)&lt;/script&gt;"/></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><image href="data:image/svg+xml;base64,PHN2Zy8+"/></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><style>rect{width:expression(alert(1))}</style></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><style>@import url(https://evil.invalid/a.css);</style></svg>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect style="background:url(javascript:alert(1))"/></svg>`),
		[]byte(`<!DOCTYPE svg [<!ENTITY xxe "evil">]><svg xmlns="http://www.w3.org/2000/svg"/>`),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10">`),
		[]byte(deepSVG),
	} {
		_, err := ValidateGIFOrSVGStream(func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(bad)), nil
		}, 1024)
		require.ErrorIs(t, err, ErrNotImage, "payload=%s", string(bad[:min(len(bad), 120)]))
		_, err = ValidateGIFOrSVG(bad)
		require.ErrorIs(t, err, ErrNotImage, "in-memory payload=%s", string(bad[:min(len(bad), 120)]))
	}
}

func TestValidateGIFDecompressionBombRejectedBeforeDecode(t *testing.T) {
	// Synthesize a tiny GIF claiming 40 frames of 1000x1000 (40M pixels > 32M budget)
	// with minimal empty LZW sub-blocks. Pre-scan must reject before gif.DecodeAll.
	var bomb bytes.Buffer
	bomb.WriteString("GIF89a")
	_ = binary.Write(&bomb, binary.LittleEndian, uint16(1000))
	_ = binary.Write(&bomb, binary.LittleEndian, uint16(1000))
	bomb.Write([]byte{0x80, 0x00, 0x00})       // 2-entry GCT (6 bytes)
	bomb.Write([]byte{0, 0, 0, 255, 255, 255}) // GCT
	for i := 0; i < 40; i++ {
		bomb.WriteByte(0x2C)
		_ = binary.Write(&bomb, binary.LittleEndian, uint16(0))
		_ = binary.Write(&bomb, binary.LittleEndian, uint16(0))
		_ = binary.Write(&bomb, binary.LittleEndian, uint16(1000))
		_ = binary.Write(&bomb, binary.LittleEndian, uint16(1000))
		bomb.WriteByte(0x00)       // no LCT
		bomb.WriteByte(0x02)       // LZW min code size
		bomb.Write([]byte{1, 0x44, 0})
	}
	bomb.WriteByte(0x3B)

	_, err := ValidateGIFOrSVG(bomb.Bytes())
	require.ErrorIs(t, err, ErrNotImage)
	opens := 0
	_, err = ValidateGIFOrSVGStream(func() (io.ReadCloser, error) {
		opens++
		return io.NopCloser(bytes.NewReader(bomb.Bytes())), nil
	}, MaxDecodedImagePixels)
	require.ErrorIs(t, err, ErrNotImage)
	require.Equal(t, 1, opens)
}
