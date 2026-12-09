package volcengine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/tidwall/sjson"
)

func seedreamOriginModel(info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	return info.OriginModelName
}

func seedreamUpstreamModel(info *relaycommon.RelayInfo) string {
	if info == nil || info.ChannelMeta == nil {
		return ""
	}
	return info.UpstreamModelName
}

func seedreamRelayFamily(info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	return dto.ResolveSeedreamFamily(seedreamOriginModel(info), seedreamUpstreamModel(info))
}

func seedreamCanonicalModel(info *relaycommon.RelayInfo, fallback string) string {
	if origin := seedreamOriginModel(info); dto.SeedreamFamily(origin) != "" {
		return origin
	}
	return fallback
}

func convertSeedreamImage(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	canonicalModel := seedreamCanonicalModel(info, request.Model)
	if _, ok := dto.SeedreamRouteFamily(canonicalModel, request.Model); !ok {
		return nil, errors.New("Seedream channel model mapping is incompatible with the requested model family")
	}
	s, err := request.NormalizeSeedreamForModel(canonicalModel)
	if err != nil {
		return nil, err
	}
	if info != nil && info.PriceData.ImagePricing != nil {
		priced, ok := info.Request.(*dto.ImageRequest)
		if !ok {
			return nil, errors.New("missing priced Seedream request")
		}
		copy := *priced
		before, e := copy.NormalizeSeedreamForModel(canonicalModel)
		if e != nil || before.Family != s.Family || before.Layers != s.Layers || before.MaxOutputs != s.MaxOutputs || len(before.Images) != len(s.Images) || copy.Size != request.Size {
			return nil, errors.New("Seedream channel must preserve the priced image selection")
		}
	}
	raw, err := common.Marshal(request)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err = common.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, key := range []string{"model", "prompt", "size", "response_format", "output_format", "background", "layer_decomposition", "layer_decomposition_options", "sequential_image_generation", "sequential_image_generation_options", "optimize_prompt_options", "safety_identifier", "watermark", "stream"} {
		if v, ok := fields[key]; ok {
			out[key] = v
		}
	}
	if s.Layers && strings.TrimSpace(request.Prompt) == "" {
		delete(out, "prompt")
	}
	if _, ok := out["watermark"]; !ok {
		out["watermark"] = false
	}
	if len(s.Images) == 1 {
		out["image"] = s.Images[0]
	} else if len(s.Images) > 1 {
		out["image"] = s.Images
	}
	c.Set("seedream_selection", s)
	return out, nil
}

type seedreamImageData struct {
	URL  string `json:"url"`
	B64  string `json:"b64_json"`
	Size string `json:"size"`
}

func validateSeedreamDispatch(info *relaycommon.RelayInfo, body []byte) error {
	upstreamModel := seedreamUpstreamModel(info)
	if info == nil || info.PriceData.ImagePricing == nil || strings.TrimSpace(upstreamModel) == "" {
		return errors.New("Seedream override changed the frozen billable selection")
	}
	p := info.PriceData.ImagePricing
	var request dto.ImageRequest
	if err := common.Unmarshal(body, &request); err != nil {
		return err
	}
	if request.Model != upstreamModel {
		return errors.New("Seedream override changed the frozen billable selection")
	}
	expectedFamily, ok := dto.SeedreamRouteFamily(p.Model, request.Model)
	if !ok {
		return errors.New("Seedream override changed the frozen billable selection")
	}
	actual, err := request.NormalizeSeedreamForModel(p.Model)
	if err != nil {
		return err
	}
	if actual.Family != expectedFamily || actual.MaxOutputs != p.OutputCount || request.Size != p.Size || (actual.Layers != (p.Quality == "layers")) {
		return errors.New("Seedream override changed the frozen billable selection")
	}
	refs := constant.SeedreamBillableReferenceCount(actual.Family, len(actual.Images))
	if refs != p.ReferenceCount {
		return errors.New("Seedream override changed the billable reference count")
	}
	return nil
}

type seedreamImageUsage struct {
	Generated    *int `json:"generated_images"`
	OutputTokens int  `json:"output_tokens"`
	TotalTokens  int  `json:"total_tokens"`
}

func settleSeedreamImages(info *relaycommon.RelayInfo, items []seedreamImageData, usage seedreamImageUsage) (*dto.Usage, error) {
	p := info.PriceData.ImagePricing
	if p == nil {
		return nil, errors.New("missing frozen Seedream image pricing")
	}
	count := 0
	amount := decimal.Zero
	for _, item := range items {
		if strings.TrimSpace(item.URL) == "" && strings.TrimSpace(item.B64) == "" {
			continue
		}
		count++
		price := p.OutputPrice
		if lowTierMax := constant.SeedreamLowTierMaxPixels(dto.SeedreamFamily(p.Model)); lowTierMax > 0 {
			parts := strings.Split(item.Size, "x")
			if len(parts) != 2 {
				return nil, errors.New("Seedream result is missing output dimensions")
			}
			w, e1 := strconv.Atoi(parts[0])
			h, e2 := strconv.Atoi(parts[1])
			if e1 != nil || e2 != nil || w <= 0 || h <= 0 || w > 65536 || h > 65536 {
				return nil, errors.New("invalid Seedream output dimensions")
			}
			tier := "2K"
			if int64(w)*int64(h) <= lowTierMax {
				tier = "1K"
			}
			var ok bool
			price, ok = p.OutputTierPrices[tier]
			if !ok {
				return nil, errors.New("Seedream output exceeds the frozen price tier")
			}
		}
		amount = amount.Add(decimal.NewFromFloat(price))
	}
	if count == 0 || count > p.OutputCount || usage.Generated == nil || *usage.Generated != count {
		return nil, errors.New("Seedream output count and authoritative usage do not agree")
	}
	// Reuse the common per-output settlement and its once-per-request reference
	// charge. Mixed-resolution layers use their frozen, pixel-specific prices.
	average, _ := amount.Div(decimal.NewFromInt(int64(count))).Float64()
	info.PriceData.ModelPrice = average
	info.PriceData.AddOtherRatio("n", float64(count))
	p.OutputPrice = average
	p.OutputCount = count
	return &dto.Usage{PromptTokens: 1, CompletionTokens: usage.OutputTokens, TotalTokens: usage.TotalTokens}, nil
}

var seedreamStabilizeURL = service.StabilizeOpenAIImageURL

// Keep upstream fields and billing authoritative. Delivery failure preserves
// the original URL, just as the ordinary OpenAI-compatible response does.
func stableSeedreamImageURL(c *gin.Context, ctx context.Context, original string) string {
	if !service.COSImageTransferEnabled() || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(original)), "https://") {
		return original
	}
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/"))
	if err != nil || !service.ValidImagePublicBaseSchemeAndHost(base) {
		return original
	}
	ctx, cancel := service.StableOpenAIImageContext(ctx)
	defer cancel()
	token, handled, err := seedreamStabilizeURL(ctx, strings.TrimSpace(original))
	if err != nil || !handled || token == "" {
		return original
	}
	if c.GetString(service.SyncImageAuditResultContextKey) == "" {
		c.Set(service.SyncImageAuditResultContextKey, token)
	}
	return base.String() + "/v1/images/proxy?t=" + url.QueryEscape(token)
}

func seedreamImageContext(c *gin.Context) context.Context {
	if c.Request != nil {
		return c.Request.Context()
	}
	return context.Background()
}

func seedreamImageResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, seedreamResponseError("empty Seedream response")
	}
	defer service.CloseResponseBodyGracefully(resp)
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return seedreamImageStream(c, resp, info)
	}
	service.LimitDirectImageResponse(c, resp)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, seedreamResponseError("could not read Seedream result")
	}
	var response struct {
		Data  []seedreamImageData `json:"data"`
		Usage seedreamImageUsage  `json:"usage"`
	}
	if err = common.Unmarshal(body, &response); err != nil {
		return nil, seedreamResponseError("invalid Seedream response")
	}
	directDelivery := service.ShouldUseSeedreamDirectImageDelivery(c, info) && service.IsDirectImageDeliveryBody(body)
	if service.DirectImageMedia(c) {
		if directDelivery {
			if err = service.ValidateDirectImageResponse(body); err != nil {
				return nil, seedreamResponseError(err.Error())
			}
		} else {
			body, err = service.NormalizeDirectImageResponse(seedreamImageContext(c), info.RequestId, body)
			if err != nil {
				return nil, seedreamResponseError(err.Error())
			}
		}
	}
	service.CaptureDirectImageAudit(c, body)
	usage, err := settleSeedreamImages(info, response.Data, response.Usage)
	if err != nil {
		return nil, seedreamResponseError(err.Error())
	}
	if directDelivery {
		info.DirectImageDelivery = true
		c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceDirect)
	} else {
		if pref, prefErr := service.ImageDeliveryPreference(c); prefErr == nil && pref != "" && !service.DirectImageMedia(c) {
			c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
		}
		if !service.DirectImageMedia(c) && service.COSImageTransferEnabled() {
			base, baseErr := url.Parse(strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/"))
			if baseErr == nil && service.ValidImagePublicBaseSchemeAndHost(base) {
				ctx, cancel := service.StableOpenAIImageContext(seedreamImageContext(c))
				defer cancel()
				urls := make([]string, len(response.Data))
				for index, item := range response.Data {
					urls[index] = item.URL
				}
				results := service.StabilizeOpenAIImageURLs(service.WithImageTransferRequest(ctx, info.RequestId), urls, seedreamStabilizeURL)
				for index, res := range results {
					if res.Err != nil || !res.Handled || res.Token == "" {
						continue
					}
					if c.GetString(service.SyncImageAuditResultContextKey) == "" {
						c.Set(service.SyncImageAuditResultContextKey, res.Token)
					}
					stable := base.String() + "/v1/images/proxy?t=" + url.QueryEscape(res.Token)
					if rewritten, err := sjson.SetBytes(body, fmt.Sprintf("data.%d.url", index), stable); err == nil {
						body = rewritten
					}
				}
			}
		}
	}
	// Preserve every layer's z_index, bounding_box, name and description.
	service.IOCopyBytesGracefully(c, resp, body)
	c.Set("image_pricing", *info.PriceData.ImagePricing)
	return usage, nil
}

func seedreamResponseError(message string) *types.NewAPIError {
	// Dispatch has already happened; replaying an unknown result can bill twice.
	return types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

func seedreamImageStream(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	directDelivery := service.ShouldUseSeedreamDirectImageDelivery(c, info)
	if directDelivery {
		if req, ok := info.Request.(*dto.ImageRequest); ok && strings.EqualFold(strings.TrimSpace(req.ResponseFormat), "b64_json") {
			directDelivery = false
		}
	}
	transferEnabled := !directDelivery && (service.COSImageTransferEnabled() || service.DirectImageMedia(c))
	bufferEvents := transferEnabled || directDelivery
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), seedreamEventLimit(c))
	items := map[int]seedreamImageData{}
	var terminal *seedreamImageUsage
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	if directDelivery {
		info.DirectImageDelivery = true
		c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceDirect)
	} else if pref, prefErr := service.ImageDeliveryPreference(c); prefErr == nil && pref != "" && !service.DirectImageMedia(c) {
		c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
	}
	var data []string
	var eventLines []string
	eventBytes := 0
	finishPartial := func(message string) (*dto.Usage, *types.NewAPIError) {
		if len(items) == 0 {
			if c.Writer != nil && !c.Writer.Written() {
				c.Writer.Header().Del(service.DirectImageDeliveryHeader)
			}
			return nil, seedreamResponseError(message)
		}
		list := make([]seedreamImageData, 0, len(items))
		for _, item := range items {
			list = append(list, item)
		}
		count := len(list)
		usage, err := settleSeedreamImages(info, list, seedreamImageUsage{Generated: &count})
		if err != nil {
			return nil, seedreamResponseError(err.Error())
		}
		c.Set(service.ImageNoRetryKey, true)
		c.Set("seedream_stream_incomplete", true)
		c.Set("image_pricing", *info.PriceData.ImagePricing)
		// Successful image events remain billable if the connection ends before
		// the summary. Tell the client this is partial; never replay the call.
		_, _ = fmt.Fprint(c.Writer, "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"seedream_stream_incomplete\",\"message\":\"The stream ended after delivering images. Only delivered images were charged; do not resubmit this request automatically.\"}}\n\n")
		c.Writer.Flush()
		return usage, nil
	}
	parse := func() error {
		if len(data) == 0 {
			return nil
		}
		payload := strings.Join(data, "\n")
		data = nil
		var event struct {
			Type  string `json:"type"`
			Index int    `json:"image_index"`
			seedreamImageData
			Usage seedreamImageUsage `json:"usage"`
		}
		if err := common.Unmarshal([]byte(payload), &event); err != nil {
			return errors.New("invalid Seedream stream event")
		}
		switch event.Type {
		case "image_generation.partial_succeeded":
			if event.Index < 0 || info.PriceData.ImagePricing == nil || event.Index >= info.PriceData.ImagePricing.OutputCount || (strings.TrimSpace(event.URL) == "" && strings.TrimSpace(event.B64) == "") {
				return errors.New("invalid Seedream image event")
			}
			if _, exists := items[event.Index]; exists {
				return errors.New("duplicate Seedream image index")
			}
			if service.DirectImageMedia(c) && (event.B64 != "" || !service.IsDirectImageHTTPS(event.URL)) {
				return errors.New("image supplier violated direct-media URL contract")
			}
			if directDelivery && (strings.TrimSpace(event.B64) != "" || !service.IsDirectUpstreamImageURL(strings.TrimSpace(event.URL))) {
				return errors.New("image supplier returned unsafe direct image URL")
			}
			items[event.Index] = event.seedreamImageData
			if transferEnabled {
				if stable := stableSeedreamImageURL(c, service.WithImageTransferRequest(seedreamImageContext(c), info.RequestId), event.URL); stable != event.URL {
					if rewritten, err := sjson.Set(payload, "url", stable); err == nil {
						// Replace only the JSON data lines. Event names, IDs, comments,
						// retry fields and every unknown JSON field remain intact.
						lines := make([]string, 0, len(eventLines))
						replaced := false
						for _, line := range eventLines {
							if strings.HasPrefix(line, "data:") {
								if !replaced {
									for _, part := range strings.Split(rewritten, "\n") {
										lines = append(lines, "data: "+part)
									}
									replaced = true
								}
							} else {
								lines = append(lines, line)
							}
						}
						eventLines = lines
					}
				}
			}
		case "image_generation.completed":
			terminal = &event.Usage
		case "image_generation.partial_failed", "error":
		default:
			return fmt.Errorf("unsupported Seedream stream event")
		}
		return nil
	}
	flushEvent := func() {
		// Continue draining upstream usage even if the downstream write fails.
		for _, line := range eventLines {
			_, _ = fmt.Fprintln(c.Writer, line)
		}
		eventLines = nil
		eventBytes = 0
		c.Writer.Flush()
	}
	for scanner.Scan() {
		line := scanner.Text()
		if bufferEvents {
			eventBytes += len(line) + 1
			if eventBytes > seedreamEventLimit(c) {
				return finishPartial("Seedream stream event exceeds size limit")
			}
			eventLines = append(eventLines, line)
		}
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
		if line == "" {
			if err := parse(); err != nil {
				return finishPartial(err.Error())
			}
			if bufferEvents {
				flushEvent()
			}
		}
		if !bufferEvents {
			_, _ = fmt.Fprintln(c.Writer, line)
			if line == "" {
				c.Writer.Flush()
			}
		}
	}
	if err := parse(); err != nil {
		return finishPartial(err.Error())
	}
	if len(eventLines) > 0 {
		flushEvent()
	}
	if scanner.Err() != nil || terminal == nil {
		return finishPartial("Seedream stream ended before authoritative usage")
	}
	list := make([]seedreamImageData, 0, len(items))
	for _, item := range items {
		list = append(list, item)
	}
	usage, err := settleSeedreamImages(info, list, *terminal)
	if err != nil {
		return finishPartial(err.Error())
	}
	c.Set("image_pricing", *info.PriceData.ImagePricing)
	return usage, nil
}

func seedreamEventLimit(c *gin.Context) int {
	if service.DirectImageMedia(c) {
		return int(service.MaxDirectImageResponseBytes)
	}
	return 64 * 1024 * 1024
}
