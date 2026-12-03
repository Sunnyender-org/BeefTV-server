package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// isLocalInlineTransferURL reports whether rawURL targets a co-located or
// same-VPC transfer validator (loopback, private IP, or local hostname), so
// inline COS uploads stay local without pushing large inline payloads from an
// overseas API host to a remote public domestic relay.
func isLocalInlineTransferURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return false
}

// cosInlineUploadBaseURL selects the endpoint for inline API-to-COS uploads
// (/internal/cos-receipt-upload and /internal/cos-image-upload).
// Prefer a co-located COS_DOMESTIC_TRANSFER_URL so receipts and inline
// references write directly over regional storage instead of round-tripping
// through the overseas Worker; otherwise use deliveryBaseURL (or fall back to
// domesticTransferURL when deliveryBaseURL is unset).
func cosInlineUploadBaseURL(d *ImageDelivery) string {
	if d == nil {
		return ""
	}
	domestic := strings.TrimRight(strings.TrimSpace(d.domesticTransferURL), "/")
	overseas := strings.TrimRight(strings.TrimSpace(d.deliveryBaseURL), "/")
	if domestic != "" && (overseas == "" || isLocalInlineTransferURL(domestic)) {
		return domestic
	}
	return overseas
}

// Send the original spool once. Publication retains ownership of independent
// HEAD reconciliation, submission fencing, cleanup and future recovery attempts.
func uploadCOSReceipt(ctx context.Context, store *COSObjectStore, input *s3.PutObjectInput) error {
	key := aws.ToString(input.Key)
	kind, id, err := ParseObjectKey(key)
	canonical, _ := BuildCOSObjectKey(ObjectKindImageReceipt, id)
	if err != nil || kind != ObjectKindImageReceipt || key != canonical || input.Body == nil ||
		aws.ToString(input.ContentType) != imageReceiptStorageType || aws.ToInt64(input.ContentLength) <= 0 || aws.ToInt64(input.ContentLength) > MaxImageReceiptBytes {
		return fmt.Errorf("COS receipt upload metadata invalid")
	}
	target, err := presignCOSPut(ctx, store.getPresigner, input)
	if err != nil {
		return err
	}
	metadata, err := common.Marshal(map[string]any{
		"object_key": key, "target_url": target, "size": aws.ToInt64(input.ContentLength),
		"content_type": imageReceiptStorageType, "content_md5": aws.ToString(input.ContentMD5),
		"expires_at": time.Now().Unix() + 90,
	})
	if err != nil {
		return fmt.Errorf("COS receipt upload metadata invalid")
	}
	delivery := getImageDelivery()
	baseURL := cosInlineUploadBaseURL(delivery)
	if delivery.keyring == nil || baseURL == "" {
		return &videoTransferError{Code: "worker_unconfigured"}
	}
	// NopCloser preserves the spool descriptor for reconciliation and recovery.
	// No GetBody or idempotency headers: net/http must not replay a sent POST.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/internal/cos-receipt-upload", io.NopCloser(input.Body))
	if err != nil {
		return fmt.Errorf("COS receipt upload endpoint invalid")
	}
	req.ContentLength = aws.ToInt64(input.ContentLength)
	req.Header.Set("Content-Type", imageReceiptStorageType)
	req.Header.Set("X-Transfer-Metadata", base64.RawURLEncoding.EncodeToString(metadata))
	size, err := sendMediaTransfer(req, delivery.keyring, "cos-receipt-upload-v1", metadata)
	if err != nil {
		return err
	}
	if size != req.ContentLength {
		return fmt.Errorf("COS receipt upload size mismatch")
	}
	return nil
}
