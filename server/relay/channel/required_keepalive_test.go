package channel

import (
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRequiredDownstreamKeepAliveStopsBeforeResult(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/audio/speech", nil)
	stop, err := StartRequiredDownstreamKeepAlive(c, 5*time.Millisecond)
	require.NoError(t, err)
	time.Sleep(25 * time.Millisecond)
	stop()
	before := recorder.Body.Len()
	time.Sleep(15 * time.Millisecond)
	require.Equal(t, before, recorder.Body.Len(), "the writer must be idle before emitting result events")
	require.GreaterOrEqual(t, strings.Count(recorder.Body.String(), ": PING"), 2)
}

type blockingMusicPingWriter struct {
	*httptest.ResponseRecorder
	writes  atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (w *blockingMusicPingWriter) Write(b []byte) (int, error) {
	if w.writes.Add(1) == 2 {
		close(w.entered)
		<-w.release
	}
	return w.ResponseRecorder.Write(b)
}
func TestRequiredDownstreamKeepAliveJoinsBlockedWriter(t *testing.T) {
	w := &blockingMusicPingWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), release: make(chan struct{})}
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/audio/speech", nil)
	stop, err := StartRequiredDownstreamKeepAlive(c, time.Millisecond)
	require.NoError(t, err)
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("heartbeat did not start")
	}
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("stop returned while writer was still blocked")
	case <-time.After(20 * time.Millisecond):
	}
	close(w.release)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("stop did not join released writer")
	}
	require.EqualValues(t, 2, w.writes.Load())
}
