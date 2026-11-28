package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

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
	// NopCloser preserves the spool descriptor for reconciliation and recovery.
	// No GetBody or idempotency headers: net/http must not replay a sent POST.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(delivery.deliveryBaseURL, "/")+"/internal/cos-receipt-upload", io.NopCloser(input.Body))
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
