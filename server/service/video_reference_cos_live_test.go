package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// This opt-in probe uses a local lease database and loopback API; only synthetic
// media reaches the real bucket. Credentials arrive on stdin and are never
// written to the repository, environment, command line or test output.
func TestVideoReferenceCOSLiveMultipart(t *testing.T) {
	if os.Getenv("BEEFAPI_RUN_LIVE_COS") != "1" {
		t.Skip("explicit live COS authorization required")
	}
	var input struct {
		ID             string   `json:"id"`
		Secret         string   `json:"secret"`
		Bucket         string   `json:"bucket"`
		Region         string   `json:"region"`
		ClientCommand  []string `json:"client_command"`
		ForwardCommand []string `json:"forward_command"`
		ClientBaseURL  string   `json:"client_base_url"`
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 16<<10))
	if err != nil || common.Unmarshal(raw, &input) != nil {
		t.Fatal("invalid live input")
	}
	raw = nil
	if input.ID == "" || input.Secret == "" || input.Bucket == "" || input.Region == "" || len(input.ClientCommand) == 0 {
		t.Fatal("missing live inputs")
	}
	_, _, _ = setupCOSObjectFixture(t)
	keyring, _ := NewDeliveryKeyringForTest(testKeyMaterial(0x37), nil)
	client := s3.NewFromConfig(aws.Config{Region: input.Region, Credentials: credentials.NewStaticCredentialsProvider(input.ID, input.Secret, ""), HTTPClient: &http.Client{Timeout: 90 * time.Second, Transport: &http.Transport{TLSHandshakeTimeout: 10 * time.Second}}}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos." + input.Region + ".myqcloud.com")
		o.AuthSchemePreference = []string{"sigv4"}
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	observed := &cosLiveS3{Client: client}
	legacy := NewR2ObjectStoreWithClients(client, s3.NewPresignClient(client), ObjectStorageSettings{Bucket: input.Bucket, Keyring: keyring})
	t.Cleanup(SetManagedVideoObjectStoreForTest(legacy))
	store := newCOSObjectStore(observed, s3.NewPresignClient(client), input.Bucket)
	cosObjectStore = store
	var mu sync.Mutex
	var sessions []videoReferenceTicket
	var events []map[string]any
	counts := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer cos-live-fixture" {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{}`)
			return
		}
		counts[r.URL.Path]++
		var result any
		var callErr error
		if r.URL.Path == "/v1/video-references/uploads" {
			var req VideoReferenceUploadRequest
			b, _ := io.ReadAll(io.LimitReader(r.Body, VideoReferenceMaxJSONBytes()))
			if common.Unmarshal(b, &req) != nil {
				w.WriteHeader(400)
				return
			}
			var session VideoReferenceUploadSession
			session, callErr = CreateVideoReferenceUpload(r.Context(), 9000001, 9000002, req)
			if callErr == nil {
				ticket, _ := decodeVideoReferenceTicket(keyring, session.Ticket)
				sessions = append(sessions, ticket)
			}
			result = session
		} else {
			var req VideoReferenceCompleteRequest
			b, _ := io.ReadAll(io.LimitReader(r.Body, VideoReferenceMaxJSONBytes()))
			if common.Unmarshal(b, &req) != nil {
				w.WriteHeader(400)
				return
			}
			switch r.URL.Path {
			case "/v1/video-references/uploads/resume":
				var session VideoReferenceUploadSession
				session, callErr = ResumeVideoReferenceUpload(r.Context(), 9000001, 9000002, req.Ticket, false)
				received := []int32{}
				if callErr == nil && session.Multipart != nil {
					for _, p := range session.Multipart.Parts {
						if p.Received {
							received = append(received, p.Number)
						}
					}
				}
				events = append(events, map[string]any{"event": "cos_resume", "received": received, "ok": callErr == nil})
				result = session
			case "/v1/video-references/uploads/complete":
				result, callErr = CompleteVideoReferenceUpload(r.Context(), 9000001, 9000002, req.Ticket)
			case "/v1/video-references/uploads/abort":
				result, callErr = ResumeVideoReferenceUpload(r.Context(), 9000001, 9000002, req.Ticket, true)
			default:
				callErr = errVideoReferenceUploadInvalid
			}
		}
		if callErr != nil {
			status, code, message := VideoReferenceUploadErrorStatus(callErr)
			w.WriteHeader(status)
			result = map[string]any{"error": map[string]string{"code": code, "message": message}}
			events = append(events, map[string]any{"event": "cos_gateway_error", "status": status, "code": code})
		}
		b, _ := common.Marshal(result)
		_, _ = w.Write(b)
	}))
	defer server.Close()
	if len(input.ForwardCommand) > 0 {
		address := strings.TrimPrefix(server.URL, "http://")
		args := make([]string, len(input.ForwardCommand))
		for i, v := range input.ForwardCommand {
			args[i] = strings.ReplaceAll(v, "{local_address}", address)
		}
		forward := exec.Command(args[0], args[1:]...)
		var stderr bytes.Buffer
		forward.Stderr = &stderr
		if forward.Start() != nil {
			t.Fatal("SSH forward failed to start")
		}
		defer func() { _ = forward.Process.Kill(); _ = forward.Wait() }()
		time.Sleep(time.Second)
	} else {
		input.ClientBaseURL = server.URL
	}
	// Cleanup only keys recorded in this isolated lease DB and upload IDs created
	// by this process. Never enumerate or delete unrelated bucket objects.
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		observed.mu.Lock()
		uploads := append([]cosLiveUpload(nil), observed.uploads...)
		observed.mu.Unlock()
		for _, u := range uploads {
			_ = store.AbortMultipart(ctx, u.Key, u.ID)
		}
		var leases []model.COSObjectLease
		if model.DB.Find(&leases).Error != nil {
			t.Error("cleanup lease read failed")
			return
		}
		failed := 0
		for _, row := range leases {
			if store.Delete(ctx, row.ObjectKey) != nil {
				failed++
				continue
			}
			_, e := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(input.Bucket), Key: aws.String(row.ObjectKey)})
			if e == nil {
				failed++
			}
		}
		for _, u := range uploads {
			_, e := client.ListParts(ctx, &s3.ListPartsInput{Bucket: aws.String(input.Bucket), Key: aws.String(u.Key), UploadId: aws.String(u.ID)})
			var apiErr smithy.APIError
			if !errors.As(e, &apiErr) || apiErr.ErrorCode() != "NoSuchUpload" {
				failed++
			}
		}
		emitCOSLive(map[string]any{"event": "cos_cleanup", "objects": len(leases), "uploads": len(uploads), "failed": failed})
		if failed > 0 {
			t.Error("live cleanup not verified")
		}
	}()
	for _, route := range []string{"direct", "proxy"} {
		for _, fault := range []bool{false, true} {
			request, _ := common.Marshal(map[string]any{"base_url": input.ClientBaseURL, "route": route, "fault": fault, "run": fmt.Sprint(time.Now().UnixNano())})
			ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
			cmd := exec.CommandContext(ctx, input.ClientCommand[0], input.ClientCommand[1:]...)
			cmd.Stdin = bytes.NewReader(request)
			out, e := cmd.Output()
			cancel()
			if len(out) > 0 {
				fmt.Print(string(out))
			}
			if e != nil {
				t.Errorf("live client failed for route=%s fault=%t", route, fault)
				break
			}
		}
	}
	// Prove AbortMultipart permission on a live, uncommitted upload as well.
	idBytes, _ := newObjectID()
	abortKey, _ := BuildCOSObjectKey(ObjectKindTransientImage, idBytes)
	id, e := store.BeginMultipart(context.Background(), abortKey, "image/png")
	if e != nil {
		t.Error("live abort setup failed")
	} else if store.AbortMultipart(context.Background(), abortKey, id) != nil {
		t.Error("live abort failed")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, e := range events {
		emitCOSLive(e)
	}
	emitCOSLive(map[string]any{"event": "cos_gateway_counts", "counts": counts, "sessions": len(sessions)})
	observed.mu.Lock()
	defer observed.mu.Unlock()
	for _, e := range observed.events {
		emitCOSLive(e)
	}
}

func emitCOSLive(v any) { raw, _ := common.Marshal(v); fmt.Println(string(raw)) }

type cosLiveUpload struct{ Key, ID string }
type cosLiveS3 struct {
	*s3.Client
	mu      sync.Mutex
	uploads []cosLiveUpload
	events  []map[string]any
}

func (s *cosLiveS3) record(op string, err error) {
	code := ""
	if err != nil {
		code = fmt.Sprintf("%T", err)
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			code = apiErr.ErrorCode()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, map[string]any{"event": "cos_sdk", "operation": op, "ok": err == nil, "code": code})
}
func (s *cosLiveS3) CreateMultipartUpload(ctx context.Context, in *s3.CreateMultipartUploadInput, opt ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error) {
	out, err := s.Client.CreateMultipartUpload(ctx, in, opt...)
	s.record("CreateMultipartUpload", err)
	if err == nil && out != nil {
		s.mu.Lock()
		s.uploads = append(s.uploads, cosLiveUpload{Key: *in.Key, ID: aws.ToString(out.UploadId)})
		s.mu.Unlock()
	}
	return out, err
}
func (s *cosLiveS3) ListParts(ctx context.Context, in *s3.ListPartsInput, opt ...func(*s3.Options)) (*s3.ListPartsOutput, error) {
	out, err := s.Client.ListParts(ctx, in, opt...)
	s.record("ListParts", err)
	return out, err
}
func (s *cosLiveS3) CompleteMultipartUpload(ctx context.Context, in *s3.CompleteMultipartUploadInput, opt ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error) {
	out, err := s.Client.CompleteMultipartUpload(ctx, in, opt...)
	s.record("CompleteMultipartUpload", err)
	return out, err
}
func (s *cosLiveS3) AbortMultipartUpload(ctx context.Context, in *s3.AbortMultipartUploadInput, opt ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error) {
	out, err := s.Client.AbortMultipartUpload(ctx, in, opt...)
	s.record("AbortMultipartUpload", err)
	return out, err
}
