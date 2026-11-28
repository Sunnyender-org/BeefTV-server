package service

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/logger"
	"github.com/aws/smithy-go"
)

// ReferenceStorageError retains an in-process cause while exposing only safe
// fields to the existing request-correlated admin log. Never format Cause.
type ReferenceStorageError struct {
	Stage     string
	Backend   string
	Code      string
	Status    int
	RequestID string
	ElapsedMS int64
	cause     error
}

func (e *ReferenceStorageError) Error() string {
	return "could not store reference media; please retry"
}

func (e *ReferenceStorageError) diagnostic() string {
	return fmt.Sprintf("could not store reference media; stage=%s backend=%s code=%s http_status=%d storage_request_id=%s elapsed_ms=%d", e.Stage, e.Backend, e.Code, e.Status, e.RequestID, e.ElapsedMS)
}

func (e *ReferenceStorageError) Unwrap() error { return e.cause }

func referenceStorageFailure(ctx context.Context, stage string, started time.Time, store ObjectStore, cause error) error {
	failure := &ReferenceStorageError{Stage: stage, Backend: "r2", Code: storageDiagnosticCode(cause), ElapsedMS: time.Since(started).Milliseconds(), cause: cause}
	if _, ok := store.(*COSObjectStore); ok {
		failure.Backend = "cos"
	}
	var status interface{ HTTPStatusCode() int }
	if errors.As(cause, &status) {
		failure.Status = status.HTTPStatusCode()
	}
	var receipt interface{ ServiceRequestID() string }
	if errors.As(cause, &receipt) {
		failure.RequestID = safeMediaStorageRequestID(receipt.ServiceRequestID())
	}
	var transfer *videoTransferError
	if errors.As(cause, &transfer) {
		failure.Status = transfer.StorageStatus
		if failure.Status == 0 {
			failure.Status = transfer.WorkerStatus
		}
		failure.RequestID = safeMediaStorageRequestID(transfer.StorageRequestID)
	}
	logger.LogError(ctx, failure.diagnostic())
	return failure
}

func storageDiagnosticCode(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	}
	var api smithy.APIError
	if errors.As(err, &api) {
		if code := safeStorageDiagnosticToken(api.ErrorCode(), 64); code != "" {
			return code
		}
	}
	var transfer *videoTransferError
	if errors.As(err, &transfer) {
		if code := safeStorageDiagnosticToken(transfer.StorageCode, 64); code != "" {
			return code
		}
		if code := safeStorageDiagnosticToken(transfer.Code, 64); code != "" {
			return code
		}
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "dns_error"
	}
	var certificate x509.UnknownAuthorityError
	if errors.As(err, &certificate) {
		return "certificate_untrusted"
	}
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if strings.Contains(strings.ToLower(cause.Error()), "tls handshake timeout") {
			return "tls_handshake_timeout"
		}
	}
	var network net.Error
	if errors.As(err, &network) {
		if network.Timeout() {
			return "network_timeout"
		}
		return "network_error"
	}
	return "storage_error"
}

func safeStorageDiagnosticToken(value string, limit int) string {
	if len(value) == 0 || len(value) > limit {
		return ""
	}
	for _, ch := range value {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.') {
			return ""
		}
	}
	return value
}
