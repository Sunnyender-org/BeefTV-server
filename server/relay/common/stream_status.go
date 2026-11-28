package common

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

type StreamEndReason string

const (
	StreamEndReasonNone        StreamEndReason = ""
	StreamEndReasonDone        StreamEndReason = "done"
	StreamEndReasonTimeout     StreamEndReason = "timeout"
	StreamEndReasonClientGone  StreamEndReason = "client_gone"
	StreamEndReasonScannerErr  StreamEndReason = "scanner_error"
	StreamEndReasonHandlerStop StreamEndReason = "handler_stop"
	StreamEndReasonEOF         StreamEndReason = "eof"
	StreamEndReasonPanic       StreamEndReason = "panic"
	StreamEndReasonPingFail    StreamEndReason = "ping_fail"
)

const maxStreamErrorEntries = 20

type StreamErrorEntry struct {
	Message   string
	Timestamp time.Time
}

type StreamStatus struct {
	EndReason StreamEndReason
	EndError  error
	endOnce   sync.Once

	mu               sync.Mutex
	Errors           []StreamErrorEntry
	ErrorCount       int
	FirstChunkAt     time.Time
	LastChunkAt      time.Time
	CompletedAt      time.Time
	ReceivedChunks   int
	PingEnabled      bool
	PingInterval     time.Duration
	StreamingTimeout time.Duration
}

func NewStreamStatus() *StreamStatus {
	return &StreamStatus{}
}

func (s *StreamStatus) SetEndReason(reason StreamEndReason, err error) {
	if s == nil {
		return
	}
	s.endOnce.Do(func() {
		s.EndReason = reason
		s.EndError = err
		s.CompletedAt = time.Now()
	})
}

func (s *StreamStatus) RecordError(msg string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ErrorCount++
	if len(s.Errors) < maxStreamErrorEntries {
		s.Errors = append(s.Errors, StreamErrorEntry{
			Message:   msg,
			Timestamp: time.Now(),
		})
	}
}

func (s *StreamStatus) RecordChunk(now time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.IsZero() {
		now = time.Now()
	}
	if s.FirstChunkAt.IsZero() {
		s.FirstChunkAt = now
	}
	s.LastChunkAt = now
	s.ReceivedChunks++
}

func (s *StreamStatus) SetRuntime(streamingTimeout, pingInterval time.Duration, pingEnabled bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.StreamingTimeout = streamingTimeout
	s.PingInterval = pingInterval
	s.PingEnabled = pingEnabled
}

func (s *StreamStatus) HasErrors() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ErrorCount > 0
}

func (s *StreamStatus) TotalErrorCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ErrorCount
}

func (s *StreamStatus) IsNormalEnd() bool {
	if s == nil {
		return true
	}
	return s.EndReason == StreamEndReasonDone ||
		s.EndReason == StreamEndReasonEOF ||
		s.EndReason == StreamEndReasonHandlerStop
}

func (s *StreamStatus) Summary() string {
	if s == nil {
		return "StreamStatus<nil>"
	}
	b := &strings.Builder{}
	fmt.Fprintf(b, "reason=%s", s.EndReason)
	if s.EndError != nil {
		fmt.Fprintf(b, " end_error=%q", s.EndError.Error())
	}
	s.mu.Lock()
	if s.ReceivedChunks > 0 {
		fmt.Fprintf(b, " chunks=%d", s.ReceivedChunks)
	}
	if !s.FirstChunkAt.IsZero() {
		fmt.Fprintf(b, " first_chunk_at=%s", s.FirstChunkAt.Format(time.RFC3339Nano))
	}
	if !s.LastChunkAt.IsZero() {
		fmt.Fprintf(b, " last_chunk_at=%s", s.LastChunkAt.Format(time.RFC3339Nano))
	}
	if !s.CompletedAt.IsZero() {
		fmt.Fprintf(b, " completed_at=%s", s.CompletedAt.Format(time.RFC3339Nano))
	}
	if s.StreamingTimeout > 0 {
		fmt.Fprintf(b, " streaming_timeout=%s", s.StreamingTimeout)
	}
	if s.PingEnabled {
		fmt.Fprintf(b, " ping_interval=%s", s.PingInterval)
	} else {
		fmt.Fprintf(b, " ping=disabled")
	}
	if s.ErrorCount > 0 {
		fmt.Fprintf(b, " soft_errors=%d", s.ErrorCount)
	}
	s.mu.Unlock()
	return b.String()
}
