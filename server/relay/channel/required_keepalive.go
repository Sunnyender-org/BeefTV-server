package channel

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/gin-gonic/gin"
)

// StartRequiredDownstreamKeepAlive is for SSE facades over slow unary providers.
// Their heartbeats are part of the transport contract, independent of optional
// model-stream pings. The caller must stop and join it before writing a result.
func StartRequiredDownstreamKeepAlive(c *gin.Context, interval time.Duration) (context.CancelFunc, error) {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	helper.SetEventStreamHeaders(c)
	ping := func() error {
		_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(10 * time.Second))
		defer helper.ClearWriteDeadline(c)
		return helper.PingData(c)
	}
	if err := ping(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(c.Request.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if ctx.Err() != nil {
					return
				}
				// This goroutine owns the actual write. Stop joins the write itself,
				// including its deadline, before the caller emits result events.
				if ping() != nil {
					return
				}
			}
		}
	}()
	return func() { cancel(); <-done }, nil
}
