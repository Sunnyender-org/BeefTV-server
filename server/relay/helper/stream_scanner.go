package helper

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	InitialScannerBufferSize    = 64 << 10 // 64KB (64*1024)
	DefaultMaxScannerBufferSize = 64 << 20 // 64MB (64*1024*1024) default SSE buffer size
	DefaultStreamingTimeout     = 900 * time.Second
	DefaultPingInterval         = 10 * time.Second
	streamWriteTimeout          = 30 * time.Second
)

type streamScanOutcome struct {
	reason relaycommon.StreamEndReason
	err    error
}

type streamHandlerOutcome struct {
	drained bool
	reason  relaycommon.StreamEndReason
	err     error
}

type streamDataFrame struct {
	data      string
	eventType string
}

func getScannerBufferSize() int {
	if constant.StreamScannerMaxBufferMB > 0 {
		return constant.StreamScannerMaxBufferMB << 20
	}
	return DefaultMaxScannerBufferSize
}

// ExtendWriteDeadline prevents an unconditional worker join from hanging
// forever when a connected client stops reading a large stream frame. Writers
// without deadline support (including httptest recorders) are ignored.
func ExtendWriteDeadline(c *gin.Context) {
	if c == nil || c.Writer == nil {
		return
	}
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(streamWriteTimeout))
}

func ClearWriteDeadline(c *gin.Context) {
	if c == nil || c.Writer == nil {
		return
	}
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Time{})
}

func StreamScannerHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, dataHandler func(data string, sr *StreamResult)) {
	if resp == nil || dataHandler == nil {
		return
	}

	if info.StreamStatus == nil {
		info.StreamStatus = relaycommon.NewStreamStatus()
	}

	streamingTimeout := time.Duration(constant.StreamingTimeout) * time.Second
	if streamingTimeout <= 0 {
		streamingTimeout = DefaultStreamingTimeout
	}

	var (
		scanner       = bufio.NewScanner(resp.Body)
		idleTimer     = time.NewTimer(streamingTimeout)
		pingTicker    *time.Ticker
		writeMutex    sync.Mutex
		wg            sync.WaitGroup
		closeBodyOnce sync.Once
		stopPingOnce  sync.Once
		abortOnce     sync.Once
	)
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pingStop := make(chan struct{})
	stopPing := func() {
		stopPingOnce.Do(func() { close(pingStop) })
	}
	closeResponseBody := func() {
		closeBodyOnce.Do(func() {
			if resp.Body == nil {
				return
			}
			if err := resp.Body.Close(); err != nil {
				common.SysLog("stream response body close error: " + err.Error())
			}
		})
	}
	abortWorkers := func() {
		abortOnce.Do(func() {
			cancel()
			stopPing()
			closeResponseBody()
		})
	}
	defer closeResponseBody()

	generalSettings := operation_setting.GetGeneralSetting()
	pingEnabled := generalSettings.PingIntervalEnabled && !info.DisablePing
	pingInterval := time.Duration(generalSettings.PingIntervalSeconds) * time.Second
	if pingInterval <= 0 {
		pingInterval = DefaultPingInterval
	}

	if pingEnabled {
		pingTicker = time.NewTicker(pingInterval)
	}
	info.StreamStatus.SetRuntime(streamingTimeout, pingInterval, pingEnabled)

	if common.DebugEnabled {
		// print timeout and ping interval for debugging
		println("relay timeout seconds:", common.RelayTimeout)
		println("relay max idle conns:", common.RelayMaxIdleConns)
		println("relay max idle conns per host:", common.RelayMaxIdleConnsPerHost)
		println("streaming timeout seconds:", int64(streamingTimeout.Seconds()))
		println("ping interval seconds:", int64(pingInterval.Seconds()))
	}

	scanner.Buffer(make([]byte, InitialScannerBufferSize), getScannerBufferSize())
	scanner.Split(bufio.ScanLines)
	SetEventStreamHeaders(c)

	var clientDone <-chan struct{}
	if c != nil && c.Request != nil {
		clientDone = c.Request.Context().Done()
	}
	if info.ContinueUpstreamAfterClientDisconnect {
		// The upstream transport still cancels a pre-semantic request. Once a
		// semantic frame is seen, ignore downstream cancellation here and keep
		// parsing terminal usage. Output helpers observe the canceled client
		// context and become no-ops.
		clientDone = nil
	}

	dataChan := make(chan streamDataFrame, 10)
	scanDone := make(chan streamScanOutcome, 1)
	handlerDone := make(chan streamHandlerOutcome, 1)
	pingFailure := make(chan error, 1)
	activity := make(chan struct{}, 1)

	if pingEnabled && pingTicker != nil {
		wg.Add(1)
		gopool.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					err := fmt.Errorf("ping panic: %v", r)
					logger.LogError(c, err.Error())
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPingFail, err)
					select {
					case pingFailure <- err:
					default:
					}
					abortWorkers()
				}
				if common.DebugEnabled {
					println("ping goroutine exited")
				}
				wg.Done()
			}()

			maxPingDuration := 30 * time.Minute
			pingTimeout := time.NewTimer(maxPingDuration)
			defer pingTimeout.Stop()

			for {
				select {
				case <-pingTicker.C:
					var (
						err     error
						stopped bool
					)
					func() {
						writeMutex.Lock()
						defer writeMutex.Unlock()
						defer ClearWriteDeadline(c)
						select {
						case <-pingStop:
							stopped = true
							return
						case <-runCtx.Done():
							stopped = true
							return
						default:
						}
						ExtendWriteDeadline(c)
						err = PingData(c)
					}()
					if stopped {
						return
					}
					if err != nil {
						if info.ContinueUpstreamAfterClientDisconnect &&
							c != nil && c.Request != nil && c.Request.Context().Err() != nil &&
							info.HasUpstreamSemanticOutput() {
							stopPing()
							return
						}
						logger.LogError(c, "ping data error: "+err.Error())
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPingFail, err)
						select {
						case pingFailure <- err:
						default:
						}
						abortWorkers()
						return
					}
					if common.DebugEnabled {
						println("ping data sent")
					}
				case <-runCtx.Done():
					return
				case <-pingStop:
					return
				case <-clientDone:
					return
				case <-pingTimeout.C:
					logger.LogError(c, "ping goroutine max duration reached")
					return
				}
			}
		})
	}

	wg.Add(1)
	gopool.Go(func() {
		outcome := streamHandlerOutcome{drained: true}
		defer func() {
			if r := recover(); r != nil {
				outcome.drained = false
				outcome.reason = relaycommon.StreamEndReasonPanic
				outcome.err = fmt.Errorf("handler panic: %v", r)
				logger.LogError(c, outcome.err.Error())
				info.StreamStatus.SetEndReason(outcome.reason, outcome.err)
				abortWorkers()
			}
			handlerDone <- outcome
			wg.Done()
		}()
		sr := newStreamResult(info.StreamStatus)
		for {
			select {
			case <-runCtx.Done():
				outcome.drained = false
				return
			default:
			}

			var frame streamDataFrame
			var ok bool
			select {
			case <-runCtx.Done():
				outcome.drained = false
				return
			case <-clientDone:
				outcome.drained = false
				outcome.reason = relaycommon.StreamEndReasonClientGone
				if c != nil && c.Request != nil {
					outcome.err = c.Request.Context().Err()
				}
				info.StreamStatus.SetEndReason(outcome.reason, outcome.err)
				abortWorkers()
				return
			case frame, ok = <-dataChan:
				if !ok {
					return
				}
			}

			sr.reset()
			sr.setEventType(frame.eventType)
			func() {
				writeMutex.Lock()
				defer writeMutex.Unlock()
				defer ClearWriteDeadline(c)
				ExtendWriteDeadline(c)
				ObserveAnalyticsTerminal(c, frame.data)
				dataHandler(frame.data, sr)
			}()
			if sr.IsStopped() {
				outcome.drained = false
				outcome.reason = info.StreamStatus.EndReason
				outcome.err = info.StreamStatus.EndError
				abortWorkers()
				return
			}
		}
	})

	wg.Add(1)
	gopool.Go(func() {
		outcome := streamScanOutcome{reason: relaycommon.StreamEndReasonEOF}
		defer func() {
			if r := recover(); r != nil {
				outcome.reason = relaycommon.StreamEndReasonPanic
				outcome.err = fmt.Errorf("scanner panic: %v", r)
				logger.LogError(c, outcome.err.Error())
			}
			close(dataChan)
			stopPing()
			scanDone <- outcome
			if common.DebugEnabled {
				println("scanner goroutine exited")
			}
			wg.Done()
		}()

		pendingEventType := ""
		for scanner.Scan() {
			select {
			case <-runCtx.Done():
				outcome.reason = relaycommon.StreamEndReasonNone
				return
			case <-clientDone:
				outcome.reason = relaycommon.StreamEndReasonClientGone
				if c != nil && c.Request != nil {
					outcome.err = c.Request.Context().Err()
				}
				return
			default:
			}

			select {
			case activity <- struct{}{}:
			default:
			}
			line := scanner.Text()
			if common.DebugEnabled {
				println(line)
			}

			if line == "" {
				pendingEventType = ""
				continue
			}
			bpsPing := info.ChannelType == constant.ChannelTypeCodex && info.ChannelSetting.CodexBPSEnabled && strings.HasPrefix(line, "data:") && gjson.Get(strings.TrimSpace(strings.TrimPrefix(line, "data:")), "type").String() == "ping"
			if (strings.HasPrefix(line, ":") && resp.Header.Get("X-Cursor-Agent-Harness") == "cursor-sdk") || bpsPing {
				// Heartbeats keep CDN/client connections alive before any
				// semantic event. Do not treat them as billable output.
				func() {
					writeMutex.Lock()
					defer writeMutex.Unlock()
					defer ClearWriteDeadline(c)
					ExtendWriteDeadline(c)
					_, _ = c.Writer.Write([]byte(line + "\n\n"))
					_ = FlushWriter(c)
				}()
				continue
			}
			if strings.HasPrefix(line, "event:") {
				pendingEventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
				continue
			}
			data := line
			if strings.HasPrefix(data, "data:") {
				data = strings.TrimSpace(strings.TrimPrefix(data, "data:"))
			} else if strings.HasPrefix(data, "[DONE]") {
				data = strings.TrimSpace(data)
			} else {
				continue
			}
			if data == "" {
				continue
			}
			if !strings.HasPrefix(data, "[DONE]") {
				info.SetFirstResponseTime()
				info.ReceivedResponseCount++
				info.StreamStatus.RecordChunk(time.Now())

				select {
				case dataChan <- streamDataFrame{data: data, eventType: pendingEventType}:
				case <-runCtx.Done():
					outcome.reason = relaycommon.StreamEndReasonNone
					return
				case <-clientDone:
					outcome.reason = relaycommon.StreamEndReasonClientGone
					if c != nil && c.Request != nil {
						outcome.err = c.Request.Context().Err()
					}
					return
				}
			} else {
				outcome.reason = relaycommon.StreamEndReasonDone
				if common.DebugEnabled {
					println("received [DONE], stopping scanner")
				}
				return
			}
		}

		if runCtx.Err() != nil {
			outcome.reason = relaycommon.StreamEndReasonNone
			return
		}
		if err := scanner.Err(); err != nil && err != io.EOF {
			if scannerErrorComesFromClientDisconnect(c, err) {
				outcome.reason = relaycommon.StreamEndReasonClientGone
				outcome.err = c.Request.Context().Err()
				return
			}
			logger.LogError(c, "scanner error: "+err.Error())
			outcome.reason = relaycommon.StreamEndReasonScannerErr
			outcome.err = err
			return
		}
		outcome.reason = relaycommon.StreamEndReasonEOF
	})

	var (
		scanResult    *streamScanOutcome
		handlerResult *streamHandlerOutcome
		scanDoneCh    = scanDone
		handlerDoneCh = handlerDone
		pingFailureCh = pingFailure
		idleTimerCh   = idleTimer.C
		clientDoneCh  = clientDone
	)
	stopIdleTimer := func() {
		if idleTimerCh == nil {
			return
		}
		if !idleTimer.Stop() {
			select {
			case <-idleTimer.C:
			default:
			}
		}
		idleTimerCh = nil
	}
	resetIdleTimer := func() {
		if idleTimerCh == nil {
			return
		}
		if !idleTimer.Stop() {
			select {
			case <-idleTimer.C:
			default:
			}
		}
		idleTimer.Reset(streamingTimeout)
	}

	for scanResult == nil || handlerResult == nil {
		select {
		case outcome := <-scanDoneCh:
			scanResult = &outcome
			scanDoneCh = nil
			stopIdleTimer()
			switch outcome.reason {
			case relaycommon.StreamEndReasonDone, relaycommon.StreamEndReasonEOF, relaycommon.StreamEndReasonNone:
				// Normal scanner completion still waits for the handler to drain.
			default:
				info.StreamStatus.SetEndReason(outcome.reason, outcome.err)
				abortWorkers()
			}
		case outcome := <-handlerDoneCh:
			handlerResult = &outcome
			handlerDoneCh = nil
			if !outcome.drained {
				if outcome.reason != relaycommon.StreamEndReasonNone {
					info.StreamStatus.SetEndReason(outcome.reason, outcome.err)
				}
				abortWorkers()
			}
		case <-activity:
			resetIdleTimer()
		case <-idleTimerCh:
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, nil)
			stopIdleTimer()
			abortWorkers()
		case <-clientDoneCh:
			var err error
			if c != nil && c.Request != nil {
				err = c.Request.Context().Err()
			}
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
			clientDoneCh = nil
			abortWorkers()
		case err := <-pingFailureCh:
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPingFail, err)
			pingFailureCh = nil
			abortWorkers()
		}
	}

	if info.StreamStatus.EndReason == relaycommon.StreamEndReasonNone &&
		scanResult != nil && scanResult.reason != relaycommon.StreamEndReasonNone {
		info.StreamStatus.SetEndReason(scanResult.reason, scanResult.err)
	}
	stopIdleTimer()
	stopPing()
	cancel()
	closeResponseBody()
	if pingTicker != nil {
		pingTicker.Stop()
	}
	// Gin may recycle its Context after this function returns, so no stream
	// worker is allowed to outlive this join.
	wg.Wait()

	streamLogPrefix := buildStreamDiagnosticPrefix(c, info)
	if !shouldLogStreamEndAsError(info.StreamStatus) {
		logger.LogInfo(c, fmt.Sprintf("%s stream ended: %s", streamLogPrefix, info.StreamStatus.Summary()))
	} else {
		logger.LogError(c, fmt.Sprintf("%s stream ended: %s, received=%d", streamLogPrefix, info.StreamStatus.Summary(), info.ReceivedResponseCount))
	}
}

func scannerErrorComesFromClientDisconnect(c *gin.Context, scanErr error) bool {
	if c == nil || c.Request == nil || scanErr == nil ||
		!errors.Is(c.Request.Context().Err(), context.Canceled) {
		return false
	}
	if errors.Is(scanErr, context.Canceled) {
		return true
	}
	message := strings.ToLower(scanErr.Error())
	for _, marker := range []string{
		"context canceled",
		"operation canceled",
		"use of closed network connection",
		"response body closed",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func shouldLogStreamEndAsError(status *relaycommon.StreamStatus) bool {
	if status == nil {
		return false
	}
	if status.EndReason == relaycommon.StreamEndReasonClientGone && !status.HasErrors() {
		return false
	}
	return !status.IsNormalEnd() || status.HasErrors()
}

func buildStreamDiagnosticPrefix(c *gin.Context, info *relaycommon.RelayInfo) string {
	parts := make([]string, 0, 8)
	if c != nil && c.Request != nil && c.Request.URL != nil {
		parts = append(parts, fmt.Sprintf("path=%s", c.Request.URL.Path))
	}
	if info == nil {
		return strings.Join(parts, " ")
	}
	if info.OriginModelName != "" {
		parts = append(parts, fmt.Sprintf("model=%s", info.OriginModelName))
	}
	if info.UpstreamModelName != "" && info.UpstreamModelName != info.OriginModelName {
		parts = append(parts, fmt.Sprintf("upstream_model=%s", info.UpstreamModelName))
	}
	if info.ChannelId != 0 {
		parts = append(parts, fmt.Sprintf("channel_id=%d", info.ChannelId))
	}
	if info.ChannelType != 0 {
		parts = append(parts, fmt.Sprintf("channel_type=%d", info.ChannelType))
	}
	if len(info.RequestConversionChain) > 0 {
		parts = append(parts, fmt.Sprintf("conversion=%v", info.RequestConversionChain))
	}
	if finalFormat := info.GetFinalRequestRelayFormat(); finalFormat != "" {
		parts = append(parts, fmt.Sprintf("final_format=%s", finalFormat))
	}
	if info.ReasoningEffort != "" {
		parts = append(parts, fmt.Sprintf("reasoning_effort=%s", info.ReasoningEffort))
	}
	return strings.Join(parts, " ")
}
