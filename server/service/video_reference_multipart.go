package service

import (
	"context"
	"errors"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

const videoReferencePartBytes int64 = 8 << 20

func abortVideoReferenceMultipart(ctx context.Context, store referenceObjectStore, key string, ticket videoReferenceTicket) {
	if ticket.UploadID == "" {
		return
	}
	if mp, ok := store.(referenceMultipartStore); ok {
		_ = mp.AbortMultipart(ctx, key, ticket.UploadID)
	}
}

type VideoReferenceMultipartPlan struct {
	PartBytes int64                      `json:"part_bytes"`
	Parts     []VideoReferenceUploadPart `json:"parts"`
}

type VideoReferenceUploadPart struct {
	Number          int32             `json:"number"`
	Bytes           int64             `json:"bytes"`
	Received        bool              `json:"received"`
	UploadURL       string            `json:"upload_url,omitempty"`
	RequiredHeaders map[string]string `json:"required_headers,omitempty"`
}

func createVideoReferenceMultipart(ctx context.Context, store referenceObjectStore, keyring *DeliveryKeyring, ticket videoReferenceTicket, key string) (VideoReferenceUploadSession, error) {
	mp, ok := store.(referenceMultipartStore)
	if !ok {
		return VideoReferenceUploadSession{}, errVideoReferenceUploadUnavailable
	}
	id, err := mp.BeginMultipart(ctx, key, ticket.Mime)
	if err != nil {
		return VideoReferenceUploadSession{}, errVideoReferenceUploadUnavailable
	}
	ticket.UploadID = id
	raw, err := encodeVideoReferenceTicket(keyring, ticket)
	if err == nil {
		var session VideoReferenceUploadSession
		session, err = videoReferenceMultipartPlan(ctx, store, key, raw, ticket, nil)
		if err == nil {
			return session, nil
		}
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = mp.AbortMultipart(cleanup, key, id)
	return VideoReferenceUploadSession{}, errVideoReferenceUploadUnavailable
}

// The signed ticket owns user, token, digest, storage backend, upload ID and
// expiry. Storage receipts own progress; no application-local receipt cache.
func ResumeVideoReferenceUpload(ctx context.Context, userID, tokenID int, raw string, abort bool) (VideoReferenceUploadSession, error) {
	legacy, _ := videoReferenceObjectStore()
	ticket, err := decodeVideoReferenceTicket(videoReferenceKeyring(legacy), raw)
	if err != nil {
		return VideoReferenceUploadSession{}, err
	}
	if ticket.UserID != userID || ticket.TokenID != tokenID || ticket.UploadID == "" {
		return VideoReferenceUploadSession{}, errVideoReferenceUploadInvalid
	}
	store, err := referenceStore(ticket.COS, legacy)
	if err != nil {
		return VideoReferenceUploadSession{}, err
	}
	mp, ok := store.(referenceMultipartStore)
	if !ok {
		return VideoReferenceUploadSession{}, errVideoReferenceUploadUnavailable
	}
	key, err := referenceObjectKey(ticket.COS, videoReferenceObjectKind(ticket.Kind), ticket.StagingID)
	if err != nil {
		return VideoReferenceUploadSession{}, err
	}
	if abort || !videoReferenceNow().UTC().Before(ticket.Expiry) {
		abortErr := mp.AbortMultipart(ctx, key, ticket.UploadID)
		if abort {
			var apiErr smithy.APIError
			if abortErr != nil && !(errors.As(abortErr, &apiErr) && apiErr.ErrorCode() == "NoSuchUpload") {
				return VideoReferenceUploadSession{}, errVideoReferenceUploadUnavailable
			}
			return VideoReferenceUploadSession{}, nil
		}
		return VideoReferenceUploadSession{}, errVideoReferenceUploadExpired
	}
	parts, err := mp.MultipartParts(ctx, key, ticket.UploadID)
	if err != nil {
		return VideoReferenceUploadSession{}, errVideoReferenceUploadUnavailable
	}
	return videoReferenceMultipartPlan(ctx, store, key, raw, ticket, parts)
}

func videoReferencePartSize(ticket videoReferenceTicket, number int32) int64 {
	if number < 1 || int64(number-1)*videoReferencePartBytes >= ticket.Bytes {
		return 0
	}
	remaining := ticket.Bytes - int64(number-1)*videoReferencePartBytes
	if remaining > videoReferencePartBytes {
		return videoReferencePartBytes
	}
	return remaining
}

func videoReferenceReceivedParts(ticket videoReferenceTicket, parts []types.Part) (map[int32]string, error) {
	received := make(map[int32]string, len(parts))
	for _, p := range parts {
		n := aws.ToInt32(p.PartNumber)
		size := videoReferencePartSize(ticket, n)
		if size == 0 || aws.ToInt64(p.Size) != size || aws.ToString(p.ETag) == "" || received[n] != "" {
			return nil, errVideoReferenceUploadMismatch
		}
		received[n] = *p.ETag
	}
	return received, nil
}

func videoReferenceMultipartPlan(ctx context.Context, store referenceObjectStore, key, raw string, ticket videoReferenceTicket, parts []types.Part) (VideoReferenceUploadSession, error) {
	received, err := videoReferenceReceivedParts(ticket, parts)
	if err != nil {
		return VideoReferenceUploadSession{}, err
	}
	plan := &VideoReferenceMultipartPlan{PartBytes: videoReferencePartBytes}
	for n := int32(1); videoReferencePartSize(ticket, n) > 0; n++ {
		p := VideoReferenceUploadPart{Number: n, Bytes: videoReferencePartSize(ticket, n), Received: received[n] != ""}
		if !p.Received {
			ttl := ticket.Expiry.Sub(videoReferenceNow().UTC())
			if ttl <= 0 {
				return VideoReferenceUploadSession{}, errVideoReferenceUploadExpired
			}
			signed, err := store.(referenceMultipartStore).SignMultipartPart(ctx, key, ticket.UploadID, n, p.Bytes, ttl)
			if err != nil {
				return VideoReferenceUploadSession{}, errVideoReferenceUploadUnavailable
			}
			p.UploadURL, p.RequiredHeaders = signed.URL, signed.RequiredHeaders
		}
		plan.Parts = append(plan.Parts, p)
	}
	return VideoReferenceUploadSession{Ticket: raw, UploadExpiresAt: ticket.Expiry, ExpiresAt: ticket.Expiry, Multipart: plan}, nil
}

func finishVideoReferenceMultipart(ctx context.Context, store referenceObjectStore, key string, ticket videoReferenceTicket) error {
	// Lost complete acknowledgements must never re-upload a committed object.
	if head, err := store.Head(ctx, key); err == nil {
		if head.SizeBytes != ticket.Bytes {
			return errVideoReferenceUploadMismatch
		}
		return nil
	} else if !isVideoReferenceObjectMissing(err) {
		return errVideoReferenceUploadUnavailable
	}
	mp, ok := store.(referenceMultipartStore)
	if !ok {
		return errVideoReferenceUploadUnavailable
	}
	parts, err := mp.MultipartParts(ctx, key, ticket.UploadID)
	if err != nil {
		return errVideoReferenceUploadUnavailable
	}
	received, err := videoReferenceReceivedParts(ticket, parts)
	if err != nil {
		return err
	}
	var completed []types.CompletedPart
	for n := int32(1); videoReferencePartSize(ticket, n) > 0; n++ {
		if received[n] == "" {
			return errVideoReferenceUploadMissing
		}
		completed = append(completed, types.CompletedPart{PartNumber: aws.Int32(n), ETag: aws.String(received[n])})
	}
	if err := mp.FinishMultipart(ctx, key, ticket.UploadID, completed); err != nil {
		// A concurrent completion can consume the multipart ID first.
		if head, headErr := store.Head(ctx, key); headErr != nil || head.SizeBytes != ticket.Bytes {
			return errVideoReferenceUploadUnavailable
		}
	}
	return nil
}
