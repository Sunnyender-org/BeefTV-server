package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/tidwall/gjson"
)

// Query replies may contain a full base64 video. Admit one retained inline
// reply at a time; ordinary URL transfers never hold this slot while streaming.
var videoContentQueryAdmission = make(chan struct{}, 1)

func admitVideoContentQuery(ctx context.Context) (func(), error) {
	select {
	case videoContentQueryAdmission <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-videoContentQueryAdmission }) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type admittedVideoContentBody struct {
	io.ReadCloser
	release func()
	once    sync.Once
	err     error
}

func (b *admittedVideoContentBody) Close() error {
	b.once.Do(func() {
		b.err = b.ReadCloser.Close()
		b.release()
	})
	return b.err
}

// OpenVideoTaskContent reads only an existing successful task. Provider query
// methods may use POST (Vertex operations); generation submission is never used.
// The caller owns cancellation and closes the returned, bounded response body.
func OpenVideoTaskContent(ctx context.Context, task *model.Task) (*http.Response, error) {
	return OpenVideoTaskContentRange(ctx, task, "")
}

// OpenVideoTaskContentRange preserves a caller's range request for provider
// media. Archive workers use the full-content wrapper above.
func OpenVideoTaskContentRange(ctx context.Context, task *model.Task, rangeHeader string) (*http.Response, error) {
	return openVideoTaskContent(ctx, task, rangeHeader, openVideoMedia)
}

type videoMediaOpener func(context.Context, string, string, string, bool, string, string) (*http.Response, error)

// Reuse original-task refresh and inline admission for archival without forcing
// its public media through the API download transport.
func openVideoTaskContent(ctx context.Context, task *model.Task, rangeHeader string, openMedia videoMediaOpener) (*http.Response, error) {
	var releaseQuery func()
	defer func() {
		if releaseQuery != nil {
			releaseQuery()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if task == nil || task.Status != model.TaskStatusSuccess || task.ResultHidden() || task.PrivateData.ExternalVideoOutput || (task.PrivateData.DirectVideoDelivery && strings.TrimSpace(task.PrivateData.ResultObjectKey) == "") {
		return nil, model.ErrVideoDeliveryUnavailable
	}
	if key := strings.TrimSpace(task.PrivateData.ResultObjectKey); key != "" {
		meta, err := ValidateManagedVideoObject(ctx, key)
		if err != nil {
			return nil, errors.New("owned video object unavailable")
		}
		store, err := managedVideoDataStore(key)
		if err != nil {
			return nil, err
		}
		body, got, err := store.Get(ctx, key)
		if err != nil {
			return nil, errors.New("owned video object read failed")
		}
		if got.SizeBytes != meta.SizeBytes {
			_ = body.Close()
			return nil, errors.New("owned video object size changed")
		}
		return videoContentResponse(ctx, body, meta.SizeBytes, meta.ContentType), nil
	}
	channel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil || channel == nil {
		return nil, errors.New("video content channel unavailable")
	}
	base := strings.TrimRight(channel.GetBaseURL(), "/")
	if task.PrivateData.VideoProviderBaseURL != "" {
		base = strings.TrimRight(task.PrivateData.VideoProviderBaseURL, "/")
	}
	if base == "" {
		if channel.Type < 0 || channel.Type >= len(constant.ChannelBaseURLs) {
			return nil, errors.New("video content provider unavailable")
		}
		base = constant.ChannelBaseURLs[channel.Type]
	}
	key := task.PrivateData.Key
	if key == "" {
		if channel.ChannelInfo.IsMultiKey {
			return nil, errors.New("video content pinned credential unavailable")
		}
		key = channel.Key
	}
	if task.GetUpstreamTaskID() == "" {
		return nil, errors.New("video content original task identity unavailable")
	}
	// A completed task's saved media remains usable independently of the status
	// API. Try it through the same protected downloader before refreshing the
	// original task; an expired URL must never cause a new generation request.
	storedSource := strings.TrimSpace(task.PrivateData.ResultURL)
	if storedSource == "" {
		storedSource = strings.TrimSpace(task.FailReason) // Legacy successful rows.
	}
	if !isVideoContentHTTPSource(storedSource, task.TaskID) && channel.Type == constant.ChannelTypeGemini {
		storedSource = geminiVideoContentURI(task.Data)
	}
	var storedErr error
	if isVideoContentHTTPSource(storedSource, task.TaskID) {
		var response *http.Response
		response, storedErr = openMedia(ctx, storedSource, base, key, channel.Type == constant.ChannelTypeGemini, channel.GetSetting().Proxy, rangeHeader)
		if storedErr == nil {
			return response, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if channel.Type == constant.ChannelTypeOpenAI || channel.Type == constant.ChannelTypeSora {
		path := "/content"
		if task.Properties.VideoProvider == "laoli" {
			path = "/download"
		}
		if key == "" {
			return nil, errors.New("video content credential unavailable")
		}
		return openMedia(ctx, base+"/v1/videos/"+url.PathEscape(task.GetUpstreamTaskID())+path, base, key, false, channel.GetSetting().Proxy, rangeHeader)
	}
	// Retained inline video.url replies (including Fal) remain readable when
	// ResultURL is the gateway's own content route, without another queue query.
	source := strings.TrimSpace(gjson.GetBytes(task.Data, "video.url").String())
	if !strings.HasPrefix(source, "data:video/mp4;base64,") {
		source = ""
	}
	if source == "" && strings.HasPrefix(storedSource, "data:") {
		source = storedSource
	}
	if source == "" && GetTaskAdaptorFunc != nil {
		adaptor := GetTaskAdaptorFunc(task.Platform)
		if adaptor != nil {
			adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: channel.Type, ChannelBaseUrl: base, ApiKey: key, ChannelSetting: channel.GetSetting()}})
			query := map[string]any{"task_id": task.GetUpstreamTaskID(), "action": task.Action, "channel_id": task.ChannelId, "model": task.Properties.UpstreamModelName, "origin_model": task.Properties.OriginModelName,
				"tokenbox_video": ratio_setting.IsTokenBoxVideoRoute(task.Group, task.Properties.OriginModelName), "laoli_video": task.Properties.VideoProvider == "laoli"}
			if query["model"] == "" {
				query["model"] = task.Properties.OriginModelName
			}
			if channel.Type == constant.ChannelTypeFal && task.PrivateData.BillingContext != nil {
				query["fal_billing"] = task.PrivateData.BillingContext.VideoSecondBilling
				query["submit_time"] = task.SubmitTime
			}
			var response *http.Response
			if contextual, ok := adaptor.(ContextTaskPollingAdaptor); ok {
				response, err = contextual.FetchTaskWithContext(ctx, base, key, query, channel.GetSetting().Proxy)
			} else {
				response, err = adaptor.FetchTask(base, key, query, channel.GetSetting().Proxy)
			}
			if err == nil && response != nil && response.Body != nil {
				if response.StatusCode == http.StatusOK {
					releaseQuery, err = admitVideoContentQuery(ctx)
					// Inline operation responses need base64's encoded-size allowance.
					limit := int64(base64.StdEncoding.EncodedLen(int(MaxInlineVideoBytes))) + (1 << 20)
					if task.PrivateData.MediaProtocol == ManagedMediaProtocolV1 {
						limit = MaxDirectImageResponseBytes
					}
					var payload []byte
					if err == nil {
						payload, err = io.ReadAll(&contextReader{ctx: ctx, r: io.LimitReader(response.Body, limit+1)})
					}
					if err == nil && int64(len(payload)) <= limit {
						var result *relaycommon.TaskInfo
						result, err = parsePolledTaskResult(ctx, adaptor, payload)
						if err == nil && result != nil && result.TaskID != "" && result.TaskID != task.GetUpstreamTaskID() {
							err = errors.New("original video query identity mismatch")
						}
						if err == nil && result != nil && result.Status == string(model.TaskStatusSuccess) {
							source = strings.TrimSpace(result.Url)
							if source == "" {
								source = strings.TrimSpace(result.RemoteUrl)
							}
							if source == "" && channel.Type == constant.ChannelTypeGemini {
								source = geminiVideoContentURI(payload)
							}
							if source == "" {
								err = errors.New("original video query has no content")
							}
						} else if err == nil {
							err = errors.New("original video query did not confirm success")
						}
					} else if err == nil {
						err = errors.New("video query response exceeds size limit")
					}
				} else {
					err = fmt.Errorf("video content query HTTP %d", response.StatusCode)
				}
				_ = response.Body.Close()
			} else if err == nil {
				err = errors.New("empty video content query response")
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				return nil, errors.New("original video content query failed")
			}
		}
	}
	if source == "" && storedErr != nil {
		return nil, storedErr
	}
	if strings.HasPrefix(source, "data:") {
		if task.PrivateData.MediaProtocol == ManagedMediaProtocolV1 {
			return nil, errors.New("managed media requires a public URL result")
		}
		if releaseQuery == nil {
			releaseQuery, err = admitVideoContentQuery(ctx)
			if err != nil {
				return nil, err
			}
		}
		response, err := openInlineVideoContent(ctx, source)
		if err == nil {
			response.Body = &admittedVideoContentBody{ReadCloser: response.Body, release: releaseQuery}
			releaseQuery = nil // Ownership follows the retained base64 response body.
		}
		return response, err
	}
	if releaseQuery != nil {
		releaseQuery()
		releaseQuery = nil
	}
	if !isVideoContentHTTPSource(source, task.TaskID) {
		return nil, errors.New("original video content unavailable")
	}
	return openMedia(ctx, source, base, key, channel.Type == constant.ChannelTypeGemini, channel.GetSetting().Proxy, rangeHeader)
}

func isVideoContentHTTPSource(source, taskID string) bool {
	u, err := url.Parse(source)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && !strings.Contains(u.Path, "/v1/videos/"+taskID+"/content")
}

func geminiVideoContentURI(payload []byte) string {
	for _, path := range []string{"uri", "response.generateVideoResponse.generatedVideos.0.video.uri", "response.generateVideoResponse.generatedSamples.0.video.uri", "response.videos.0.uri", "response.uri", "response.video"} {
		if value := strings.TrimSpace(gjson.GetBytes(payload, path).String()); strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://") {
			return value
		}
	}
	return ""
}

func sameVideoContentOrigin(a, b string) bool {
	x, err := url.Parse(a)
	y, otherErr := url.Parse(b)
	if err != nil || otherErr != nil || x.Host == "" || y.Host == "" || !strings.EqualFold(x.Scheme, y.Scheme) || !strings.EqualFold(x.Hostname(), y.Hostname()) {
		return false
	}
	port := func(u *url.URL) string {
		if u.Port() != "" {
			return u.Port()
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return port(x) == port(y)
}

func videoLocationContainsCredential(u *url.URL, key string) bool {
	if key == "" || u == nil {
		return false
	}
	if strings.Contains(u.Path, key) || (u.User != nil && strings.Contains(u.User.String(), key)) {
		return true
	}
	for _, values := range u.Query() {
		for _, value := range values {
			if strings.Contains(value, key) {
				return true
			}
		}
	}
	return false
}

func openVideoMedia(ctx context.Context, source, provider, key string, google bool, proxy, rangeHeader string) (*http.Response, error) {
	settings := system_setting.GetFetchSetting()
	protection, err := common.NewSSRFProtection(settings.AllowPrivateIp, settings.DomainFilterMode, settings.IpFilterMode, settings.DomainList, settings.IpList, settings.AllowedPorts, settings.ApplyIPFilterForDomain)
	if err != nil {
		return nil, errors.New("video download policy unavailable")
	}
	u, err := url.Parse(source)
	if err != nil || u.User != nil || u.Fragment != "" || protection.ValidateURL(source) != nil {
		return nil, errors.New("video content location blocked")
	}
	if !sameVideoContentOrigin(source, provider) && videoLocationContainsCredential(u, key) {
		return nil, errors.New("video content location contains provider credential")
	}
	client, err := newProtectedVideoDownloadClient(protection, proxy)
	if err != nil {
		return nil, errors.New("video protected transport unavailable")
	}
	client.Jar = nil
	validateRedirect := client.CheckRedirect
	crossedOrigin := !sameVideoContentOrigin(source, provider)
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL.User != nil || next.URL.Fragment != "" {
			return errors.New("video redirect location blocked")
		}
		if !sameVideoContentOrigin(next.URL.String(), provider) && videoLocationContainsCredential(next.URL, key) {
			return errors.New("video redirect contains provider credential")
		}
		if err := validateRedirect(next, via); err != nil {
			return err
		}
		if len(via) > 0 && !sameVideoContentOrigin(next.URL.String(), via[len(via)-1].URL.String()) {
			crossedOrigin = true
		}
		// Go can copy headers from the initial request again on a later hop.
		// Once the chain crosses an origin, it stays anonymous even on return.
		if crossedOrigin {
			clear(next.Header)
			next.Header.Set("Accept", "video/*")
			next.Header.Set("Accept-Encoding", "identity")
			if rangeHeader != "" {
				next.Header.Set("Range", rangeHeader)
			}
		}
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, errors.New("video content request invalid")
	}
	request.Header.Set("Accept", "video/*")
	request.Header.Set("Accept-Encoding", "identity")
	if rangeHeader != "" {
		request.Header.Set("Range", rangeHeader)
	}
	if key != "" && sameVideoContentOrigin(source, provider) {
		if google {
			request.Header.Set("x-goog-api-key", key)
		} else {
			request.Header.Set("Authorization", "Bearer "+key)
		}
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("video content download failed")
	}
	statusOK := response.StatusCode == http.StatusOK || (rangeHeader != "" && response.StatusCode == http.StatusPartialContent)
	if !statusOK || response.ContentLength > MaxManagedVideoBytes || !validVideoContentType(response.Header.Get("Content-Type")) {
		_ = response.Body.Close()
		return nil, fmt.Errorf("video content response rejected (HTTP %d)", response.StatusCode)
	}
	response.Body = &videoContentReader{ReadCloser: response.Body, ctx: ctx, remaining: MaxManagedVideoBytes}
	return response, nil
}

func validVideoContentType(value string) bool {
	mime := strings.ToLower(strings.TrimSpace(strings.Split(value, ";")[0]))
	return mime == "" || mime == "application/octet-stream" || strings.HasPrefix(mime, "video/")
}

type videoContentReader struct {
	io.ReadCloser
	ctx       context.Context
	remaining int64
}

func (r *videoContentReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.remaining < 0 {
		return 0, errors.New("video content exceeds size limit")
	}
	if int64(len(p)) > r.remaining+1 {
		p = p[:r.remaining+1]
	}
	n, err := r.ReadCloser.Read(p)
	r.remaining -= int64(n)
	if r.remaining < 0 {
		return 0, errors.New("video content exceeds size limit")
	}
	return n, err
}

func videoContentResponse(ctx context.Context, body io.ReadCloser, size int64, mime string) *http.Response {
	if mime == "" || mime == "application/octet-stream" {
		mime = "video/mp4"
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{mime}, "Content-Length": []string{strconv.FormatInt(size, 10)}}, ContentLength: size, Body: &videoContentReader{ReadCloser: body, ctx: ctx, remaining: MaxManagedVideoBytes}}
}

func openInlineVideoContent(ctx context.Context, source string) (*http.Response, error) {
	header, payload, ok := strings.Cut(source, ",")
	if !ok || !strings.HasSuffix(header, ";base64") {
		return nil, errors.New("inline video format invalid")
	}
	mime := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
	if !strings.HasPrefix(strings.ToLower(mime), "video/") || len(payload) == 0 || int64(len(payload)) > int64(base64.StdEncoding.EncodedLen(int(MaxInlineVideoBytes))) {
		return nil, errors.New("inline video exceeds size or type limit")
	}
	encoding := base64.StdEncoding
	if len(payload)%4 != 0 {
		encoding = base64.RawStdEncoding
	}
	size := int64(len(payload))*3/4 - int64(len(payload)-len(strings.TrimRight(payload, "=")))
	if size <= 0 || size > MaxInlineVideoBytes {
		return nil, errors.New("inline video size invalid")
	}
	return videoContentResponse(ctx, &inlineVideoContentBody{reader: base64.NewDecoder(encoding, strings.NewReader(payload))}, size, mime), nil
}

type inlineVideoContentBody struct{ reader io.Reader }

func (b *inlineVideoContentBody) Read(p []byte) (int, error) {
	if b.reader == nil {
		return 0, errors.New("inline video content closed")
	}
	return b.reader.Read(p)
}

func (b *inlineVideoContentBody) Close() error {
	b.reader = nil // Release the decoder's retained base64 before storage upload.
	return nil
}
