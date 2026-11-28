package service

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type multipartS3API interface {
	CreateMultipartUpload(context.Context, *s3.CreateMultipartUploadInput, ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error)
	ListParts(context.Context, *s3.ListPartsInput, ...func(*s3.Options)) (*s3.ListPartsOutput, error)
	CompleteMultipartUpload(context.Context, *s3.CompleteMultipartUploadInput, ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error)
	AbortMultipartUpload(context.Context, *s3.AbortMultipartUploadInput, ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error)
}

type multipartS3Presigner interface {
	PresignUploadPart(context.Context, *s3.UploadPartInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error)
}

type referenceMultipartStore interface {
	BeginMultipart(context.Context, string, string) (string, error)
	MultipartParts(context.Context, string, string) ([]types.Part, error)
	SignMultipartPart(context.Context, string, string, int32, int64, time.Duration) (ConstrainedPresignedPut, error)
	FinishMultipart(context.Context, string, string, []types.CompletedPart) error
	AbortMultipart(context.Context, string, string) error
}

func (s *R2ObjectStore) BeginMultipart(ctx context.Context, key, mime string) (string, error) {
	api, ok := s.api.(multipartS3API)
	if !ok {
		return "", errVideoReferenceUploadUnavailable
	}
	result, err := api.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(s.bucket), Key: aws.String(key), ContentType: aws.String(mime)})
	if err != nil || result == nil || aws.ToString(result.UploadId) == "" {
		return "", errVideoReferenceUploadUnavailable
	}
	return *result.UploadId, nil
}

func (s *COSObjectStore) BeginMultipart(ctx context.Context, key, mime string) (string, error) {
	if err := s.retain(ctx, key, videoReferenceUploadTTL+time.Hour); err != nil {
		return "", err
	}
	return s.R2ObjectStore.BeginMultipart(ctx, key, mime)
}

func (s *R2ObjectStore) MultipartParts(ctx context.Context, key, id string) ([]types.Part, error) {
	api, ok := s.api.(multipartS3API)
	if !ok {
		return nil, errVideoReferenceUploadUnavailable
	}
	// Tool video uploads are capped at 1 GiB / 8 MiB = 128 parts; MaxParts=1000 fits in one page.
	out, err := api.ListParts(ctx, &s3.ListPartsInput{Bucket: aws.String(s.bucket), Key: aws.String(key), UploadId: aws.String(id), MaxParts: aws.Int32(1000)})
	if err != nil {
		return nil, err
	}
	if out == nil || aws.ToBool(out.IsTruncated) {
		return nil, errVideoReferenceUploadMismatch
	}
	return out.Parts, nil
}

func (s *R2ObjectStore) SignMultipartPart(ctx context.Context, key, id string, number int32, size int64, ttl time.Duration) (ConstrainedPresignedPut, error) {
	signer, ok := s.presigner.(multipartS3Presigner)
	if !ok {
		return ConstrainedPresignedPut{}, errVideoReferenceUploadUnavailable
	}
	out, err := signer.PresignUploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(s.bucket), Key: aws.String(key), UploadId: aws.String(id), PartNumber: aws.Int32(number), ContentLength: aws.Int64(size)}, func(o *s3.PresignOptions) { o.Expires = ttl })
	if err != nil || out == nil || out.URL == "" {
		return ConstrainedPresignedPut{}, errVideoReferenceUploadUnavailable
	}
	return ConstrainedPresignedPut{URL: out.URL, Method: out.Method, RequiredHeaders: map[string]string{"Content-Length": fmt.Sprint(size)}}, nil
}

func (s *R2ObjectStore) FinishMultipart(ctx context.Context, key, id string, parts []types.CompletedPart) error {
	api, ok := s.api.(multipartS3API)
	if !ok {
		return errVideoReferenceUploadUnavailable
	}
	_, err := api.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(s.bucket), Key: aws.String(key), UploadId: aws.String(id), MultipartUpload: &types.CompletedMultipartUpload{Parts: parts}})
	return err
}

func (s *R2ObjectStore) AbortMultipart(ctx context.Context, key, id string) error {
	api, ok := s.api.(multipartS3API)
	if !ok {
		return errVideoReferenceUploadUnavailable
	}
	_, err := api.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: aws.String(s.bucket), Key: aws.String(key), UploadId: aws.String(id)})
	return err
}
