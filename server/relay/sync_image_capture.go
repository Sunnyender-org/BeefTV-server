package relay

import (
	"bytes"
	"io"
)

// syncImageCaptureMaxBytes bounds the audit copy of an upstream image response.
// The artifact byte cap is enforced later, on the decoded image; this bound only
// stops a hostile or accidental huge body from being buffered.
const syncImageCaptureMaxBytes int64 = 32 << 20

// syncImageCapture copies an upstream image response while the adaptor streams
// it to the caller, so a synchronous API image can be recorded in the task log.
type syncImageCapture struct {
	buffer   bytes.Buffer
	overflow bool
}

func tapSyncImageResponse(body io.ReadCloser) (io.ReadCloser, *syncImageCapture) {
	capture := &syncImageCapture{}
	if body == nil {
		return body, capture
	}
	return &tapReadCloser{reader: io.TeeReader(body, captureWriter{capture: capture}), closer: body}, capture
}

type tapReadCloser struct {
	reader io.Reader
	closer io.Closer
}

func (t *tapReadCloser) Read(p []byte) (int, error) { return t.reader.Read(p) }

func (t *tapReadCloser) Close() error { return t.closer.Close() }

type captureWriter struct{ capture *syncImageCapture }

// Write never fails: the caller must receive the provider bytes even when the
// audit copy is dropped for size.
func (w captureWriter) Write(p []byte) (int, error) {
	remaining := syncImageCaptureMaxBytes - int64(w.capture.buffer.Len())
	if remaining <= 0 {
		w.capture.overflow = true
		return len(p), nil
	}
	if int64(len(p)) > remaining {
		_, _ = w.capture.buffer.Write(p[:remaining])
		w.capture.overflow = true
		return len(p), nil
	}
	_, _ = w.capture.buffer.Write(p)
	return len(p), nil
}

// Bytes returns the captured body, or nil when the copy is incomplete.
func (c *syncImageCapture) Bytes() []byte {
	if c == nil || c.overflow || c.buffer.Len() == 0 {
		return nil
	}
	return c.buffer.Bytes()
}
