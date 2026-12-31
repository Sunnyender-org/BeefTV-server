package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

const (
	TokenHub3DBillingMode     = "tokenhub_3d_credit"
	ArkSeed3DBillingMode      = "ark_seed3d_tokens"
	TokenHubPrevisBillingMode = "tokenhub_previs_tokens_render"
)

type ArkSeed3DStoredResponse struct {
	ID      string `json:"id,omitempty"`
	Model   string `json:"model,omitempty"`
	Status  string `json:"status,omitempty"`
	Content struct {
		FileURL string `json:"file_url,omitempty"`
	} `json:"content,omitempty"`
	FileFormat        string `json:"file_format,omitempty"`
	GeometryQuality   string `json:"geometry_quality,omitempty"`
	TextureResolution string `json:"texture_resolution,omitempty"`
	Usage             *struct {
		CompletionTokens        int `json:"completion_tokens,omitempty"`
		TotalTokens             int `json:"total_tokens,omitempty"`
		CompletionTokensDetails *struct {
			GeometryTokens int `json:"geometry_tokens,omitempty"`
			TextureTokens  int `json:"texture_tokens,omitempty"`
		} `json:"completion_tokens_details,omitempty"`
	} `json:"usage,omitempty"`
	Error *struct {
		Code    string `json:"code,omitempty"`
		Message string `json:"message,omitempty"`
	} `json:"error,omitempty"`
}

func (r ArkSeed3DStoredResponse) BillableTokens() int {
	if r.Usage == nil {
		return 0
	}
	if r.Usage.TotalTokens < 0 || r.Usage.CompletionTokens < 0 {
		return -1
	}
	detailsSum := 0
	if d := r.Usage.CompletionTokensDetails; d != nil {
		if d.GeometryTokens < 0 || d.TextureTokens < 0 {
			return -1
		}
		detailsSum = d.GeometryTokens + d.TextureTokens
	}
	if detailsSum > 0 && r.Usage.TotalTokens > 0 && detailsSum != r.Usage.TotalTokens {
		return -1
	}
	if detailsSum > 0 {
		return detailsSum
	}
	if r.Usage.TotalTokens > 0 {
		return r.Usage.TotalTokens
	}
	return r.Usage.CompletionTokens
}

type TokenHub3DArtifact struct {
	Type            string `json:"type"`
	URL             string `json:"url"`
	PreviewImageURL string `json:"preview_image_url,omitempty"`
}

type tokenHub3DStoredResponse struct {
	ID                   string               `json:"id,omitempty"`
	Model                string               `json:"model,omitempty"`
	Status               string               `json:"status,omitempty"`
	Data                 []TokenHub3DArtifact `json:"data,omitempty"`
	ResultCreditConsumed *int                 `json:"result_credit_consumed,omitempty"`
	ResultCreditDetails  string               `json:"result_credit_details,omitempty"`
}

type tokenHubPrevisStoredResponse struct {
	VideoURL       string  `json:"video_url,omitempty"`
	BlenderURL     string  `json:"blender_url,omitempty"`
	BriefURL       string  `json:"brief_url,omitempty"`
	RenderDuration float64 `json:"render_duration,omitempty"`
	Usage          *struct {
		InputTokens      int `json:"input_tokens"`
		CachedReadTokens int `json:"cached_read_tokens"`
		CacheWriteTokens int `json:"cache_write_tokens"`
		OutputTokens     int `json:"output_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage,omitempty"`
}

// TokenHubPrevisProjectionMeta carries WAND Previs deliverables and usage for
// unified GET /v1/media/tasks/{task_ref} projection.
type TokenHubPrevisProjectionMeta struct {
	BlenderURL     string
	BriefURL       string
	RenderDuration float64
	Usage          map[string]any
}

// ResolveOwnedPrevisPreviousTask resolves a caller-owned WAND Previs task by
// either its public task_id or its managed task_ref / Idempotency-Key.
func ResolveOwnedPrevisPreviousTask(c *gin.Context, publicOrRefID string) (*model.Task, error) {
	if c == nil || c.Request == nil {
		return nil, errors.New("previous_task_id requires an authenticated request")
	}
	caller := MediaTaskCallerFromContext(c)
	if caller.UserID <= 0 {
		return nil, errors.New("previous_task_id requires an authenticated caller")
	}
	lookupID := strings.TrimSpace(publicOrRefID)
	task, exists, err := GetOwnedTaskForCaller(caller, lookupID)
	if err != nil {
		return nil, err
	}
	if !exists {
		if row, _, subErr := FindManagedVideoSubmission(c.Request.Context(), caller, lookupID); subErr == nil && row != nil && strings.TrimSpace(row.PublicTaskID) != "" {
			task, exists, err = GetOwnedTaskForCaller(caller, strings.TrimSpace(row.PublicTaskID))
			if err != nil {
				return nil, err
			}
		}
	}
	if !exists || task == nil || task.ResultHidden() ||
		!model.TaskMatchesEnterpriseBoundary(task, ResolveSiteContext(c.Request.Host).Market) ||
		(caller.ModelLimited && !caller.AllowedModels[task.Properties.OriginModelName]) {
		return nil, nil
	}
	return task, nil
}

func tokenHubURLContainsSecret(rawURL, taskKey string) bool {
	key := strings.TrimSpace(taskKey)
	if key == "" {
		return false
	}
	return strings.Contains(rawURL, key)
}

func GetTokenHubPrevisProjectionMeta(ctx context.Context, task *model.Task) (*TokenHubPrevisProjectionMeta, bool) {
	if task == nil || !isTokenHubPrevisTask(task) || task.Status != model.TaskStatusSuccess || task.ResultHidden() {
		return nil, false
	}
	raw := task.Data
	if len(raw) == 0 && model.DB != nil && task.ID > 0 {
		var row struct {
			Data []byte `gorm:"column:data"`
		}
		if err := model.DB.WithContext(ctx).Model(&model.Task{}).Select("data").Where("id = ?", task.ID).First(&row).Error; err == nil {
			raw = row.Data
		}
	}
	if len(raw) == 0 {
		return nil, false
	}
	var q tokenHubPrevisStoredResponse
	if err := common.Unmarshal(raw, &q); err != nil {
		return nil, false
	}
	meta := &TokenHubPrevisProjectionMeta{}
	if isValidTokenHubHTTPSURL(q.BlenderURL) && !tokenHubURLContainsSecret(q.BlenderURL, task.PrivateData.Key) {
		meta.BlenderURL = strings.TrimSpace(q.BlenderURL)
	}
	if isValidTokenHubHTTPSURL(q.BriefURL) && !tokenHubURLContainsSecret(q.BriefURL, task.PrivateData.Key) {
		meta.BriefURL = strings.TrimSpace(q.BriefURL)
	}
	if !math.IsNaN(q.RenderDuration) && !math.IsInf(q.RenderDuration, 0) && q.RenderDuration > 0 {
		meta.RenderDuration = q.RenderDuration
	}
	if q.Usage != nil || meta.RenderDuration > 0 {
		u := map[string]any{"billing_mode": "previs_tokens_and_render"}
		if q.Usage != nil {
			u["input_tokens"] = q.Usage.InputTokens
			u["cached_read_tokens"] = q.Usage.CachedReadTokens
			u["cache_write_tokens"] = q.Usage.CacheWriteTokens
			u["output_tokens"] = q.Usage.OutputTokens
			total := q.Usage.TotalTokens
			if total <= 0 {
				total = max(q.Usage.InputTokens, q.Usage.CachedReadTokens+q.Usage.CacheWriteTokens) + q.Usage.OutputTokens
			}
			u["total_tokens"] = total
		}
		if meta.RenderDuration > 0 {
			u["render_duration"] = meta.RenderDuration
		}
		meta.Usage = u
	}
	if meta.BlenderURL == "" && meta.BriefURL == "" && meta.RenderDuration == 0 && len(meta.Usage) == 0 {
		return nil, false
	}
	return meta, true
}

func isValidTokenHubHTTPSURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil
}

func billingFloat(m map[string]any, key string) (float64, bool) {
	if len(m) == 0 {
		return 0, false
	}
	raw, exists := m[key]
	if !exists || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func tokenHub3DPublicBillingStatus(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case model.TaskBillingSettled:
		return "settled"
	case model.TaskBillingRefunded:
		return "refunded"
	case "":
		return "settled"
	default:
		return "pending"
	}
}

// TokenHub3DReceipt formats the public JSON receipt and polling projection for /v1/3d/tasks.
func TokenHub3DReceipt(task *model.Task) map[string]any {
	if task == nil {
		return map[string]any{"object": "3d.task", "status": "failed"}
	}
	out := map[string]any{
		"id":         task.TaskID,
		"task_id":    task.TaskID,
		"object":     "3d.task",
		"model":      task.Properties.OriginModelName,
		"status":     task.Status.ToVideoStatus(),
		"created_at": task.SubmitTime,
		"poll_url":   "/v1/3d/tasks/" + task.TaskID,
	}
	if task.Status == model.TaskStatusSubmitting {
		out["status"] = "queued"
	}
	if task.Status == model.TaskStatusSuccess && !task.ResultHidden() {
		if task.Platform == constant.TaskPlatformArkSeed3D {
			var q ArkSeed3DStoredResponse
			_ = common.Unmarshal(task.Data, &q)
			primaryFmt := strings.ToLower(strings.TrimSpace(q.FileFormat))
			if primaryFmt == "" {
				if bc := task.PrivateData.BillingContext; bc != nil && bc.VideoSecondBilling != nil {
					if savedFmt, ok := bc.VideoSecondBilling["file_format"].(string); ok && strings.TrimSpace(savedFmt) != "" {
						primaryFmt = strings.ToLower(strings.TrimSpace(savedFmt))
					}
				}
			}
			if primaryFmt == "" {
				primaryFmt = "glb"
			}
			out["status"] = "completed"
			out["content_url"] = "/v1/3d/tasks/" + task.TaskID + "/content"
			if isValidTokenHubHTTPSURL(q.Content.FileURL) {
				formats := []string{primaryFmt}
				artifacts := []map[string]string{
					{
						"type": primaryFmt,
						"url":  "/v1/3d/tasks/" + task.TaskID + "/content?format=" + url.QueryEscape(primaryFmt),
					},
				}
				if primaryFmt != "zip" {
					formats = append(formats, "zip")
					artifacts = append(artifacts, map[string]string{
						"type": "zip",
						"url":  "/v1/3d/tasks/" + task.TaskID + "/content?format=zip",
					})
				}
				out["formats"] = formats
				out["artifacts"] = artifacts
			}
			if gq := strings.ToLower(strings.TrimSpace(q.GeometryQuality)); gq != "" {
				out["geometry_quality"] = gq
			}
			if tr := strings.ToLower(strings.TrimSpace(q.TextureResolution)); tr != "" {
				out["texture_resolution"] = tr
			}
			if q.Usage != nil && q.Usage.CompletionTokensDetails != nil {
				out["geometry_tokens"] = q.Usage.CompletionTokensDetails.GeometryTokens
				out["texture_tokens"] = q.Usage.CompletionTokensDetails.TextureTokens
			}
			if tokens := q.BillableTokens(); tokens > 0 {
				out["total_tokens"] = tokens
				currency := "CNY"
				if task.PrivateData.BillingContext != nil && task.PrivateData.BillingContext.BillingCurrency == "USD" {
					currency = "USD"
				}
				out["currency"] = currency
				if currency == "USD" {
					if frozenPrice, ok := billingFloat(task.PrivateData.BillingContext.VideoSecondBilling, "token_price_per_k_usd"); ok && frozenPrice > 0 {
						out["token_price_per_k_usd"] = frozenPrice
						out["cost_usd"] = ratio_setting.ArkSeed3DTokenCost(tokens, frozenPrice)
					}
				} else {
					pricePerK := ratio_setting.ArkSeed3DTokenPricePerKCNY
					if task.PrivateData.BillingContext != nil {
						if frozenPrice, ok := billingFloat(task.PrivateData.BillingContext.VideoSecondBilling, "token_price_per_k_cny"); ok && frozenPrice > 0 {
							pricePerK = frozenPrice
						}
					}
					out["token_price_per_k_cny"] = pricePerK
					out["cost_cny"] = ratio_setting.ArkSeed3DTokenCost(tokens, pricePerK)
				}
			}
			out["billing_status"] = tokenHub3DPublicBillingStatus(task.PrivateData.BillingState)
			return out
		}
		var q tokenHub3DStoredResponse
		_ = common.Unmarshal(task.Data, &q)
		artifacts := make([]map[string]string, 0, len(q.Data))
		var formats []string
		var previewPath string
		for _, item := range q.Data {
			t := strings.ToLower(strings.TrimSpace(item.Type))
			if t == "image" {
				if isValidTokenHubHTTPSURL(item.URL) && previewPath == "" {
					previewPath = "/v1/3d/tasks/" + task.TaskID + "/content?format=preview"
				}
				continue
			}
			if isValidTokenHubHTTPSURL(item.URL) && t != "" {
				formats = append(formats, t)
				entry := map[string]string{
					"type": t,
					"url":  "/v1/3d/tasks/" + task.TaskID + "/content?format=" + url.QueryEscape(t),
				}
				if isValidTokenHubHTTPSURL(item.PreviewImageURL) {
					previewPath = "/v1/3d/tasks/" + task.TaskID + "/content?format=preview"
					entry["preview_url"] = previewPath
				}
				artifacts = append(artifacts, entry)
			}
		}
		out["status"] = "completed"
		out["content_url"] = "/v1/3d/tasks/" + task.TaskID + "/content"
		if previewPath != "" {
			out["preview_url"] = previewPath
		}
		if len(formats) > 0 {
			out["formats"] = formats
		}
		if len(artifacts) > 0 {
			out["artifacts"] = artifacts
		}
		if q.ResultCreditConsumed != nil && *q.ResultCreditConsumed >= 0 {
			credits := *q.ResultCreditConsumed
			out["credits_consumed"] = credits
			currency := "CNY"
			if task.PrivateData.BillingContext != nil && task.PrivateData.BillingContext.BillingCurrency == "USD" {
				currency = "USD"
			}
			out["currency"] = currency
			if currency == "USD" {
				if frozenPrice, ok := billingFloat(task.PrivateData.BillingContext.VideoSecondBilling, "credit_price_usd"); ok && frozenPrice > 0 {
					out["credit_price_usd"] = frozenPrice
					out["cost_usd"] = math.Round(float64(credits)*frozenPrice*10000) / 10000
				}
			} else {
				creditPrice := ratio_setting.Hy3DCreditPriceCNY
				if task.PrivateData.BillingContext != nil {
					if frozenPrice, ok := billingFloat(task.PrivateData.BillingContext.VideoSecondBilling, "credit_price_cny"); ok && frozenPrice > 0 {
						creditPrice = frozenPrice
					}
				}
				out["cost_cny"] = math.Round(float64(credits)*creditPrice*10000) / 10000
			}
		}
		out["billing_status"] = tokenHub3DPublicBillingStatus(task.PrivateData.BillingState)
	}
	if task.Status == model.TaskStatusFailure {
		code := strings.TrimSpace(task.PrivateData.FailureErrorCode)
		if code == "" {
			code = "generation_failed"
		}
		out["error"] = map[string]string{"code": code, "message": task.PublicFailReason()}
	}
	return out
}

// ResolveTokenHub3DUpstreamContentURL returns the upstream HTTPS asset URL for
// the requested format ("glb", "obj", "fbx", "stl", "usdz", "usd", "zip", "preview", or empty for primary mesh).
func ResolveTokenHub3DUpstreamContentURL(task *model.Task, format string) (string, string, error) {
	if task == nil || !constant.Is3DTaskPlatform(task.Platform) || task.Status != model.TaskStatusSuccess {
		return "", "", errors.New("3D task result is unavailable")
	}
	if task.Platform == constant.TaskPlatformArkSeed3D {
		var q ArkSeed3DStoredResponse
		if err := common.Unmarshal(task.Data, &q); err != nil {
			return "", "", errors.New("3D task payload is unreadable")
		}
		fileURL := strings.TrimSpace(q.Content.FileURL)
		if !isValidTokenHubHTTPSURL(fileURL) {
			return "", "", errors.New("3D task artifact is unavailable")
		}
		primaryFmt := strings.ToLower(strings.TrimSpace(q.FileFormat))
		if primaryFmt == "" {
			if bc := task.PrivateData.BillingContext; bc != nil && bc.VideoSecondBilling != nil {
				if savedFmt, ok := bc.VideoSecondBilling["file_format"].(string); ok && strings.TrimSpace(savedFmt) != "" {
					primaryFmt = strings.ToLower(strings.TrimSpace(savedFmt))
				}
			}
		}
		if primaryFmt == "" {
			primaryFmt = "glb"
		}
		pref := strings.ToLower(strings.TrimSpace(format))
		switch {
		case pref == "" || pref == primaryFmt:
			return fileURL, primaryFmt, nil
		case pref == "zip":
			return fileURL, "zip", nil
		case pref == "preview":
			return "", "", errors.New("3D task preview is unavailable")
		default:
			return "", "", errors.New("requested 3D artifact format is unavailable")
		}
	}
	var q tokenHub3DStoredResponse
	if err := common.Unmarshal(task.Data, &q); err != nil {
		return "", "", errors.New("3D task payload is unreadable")
	}
	pref := strings.ToLower(strings.TrimSpace(format))
	if pref == "preview" {
		for _, item := range q.Data {
			if isValidTokenHubHTTPSURL(item.PreviewImageURL) {
				return strings.TrimSpace(item.PreviewImageURL), "preview", nil
			}
		}
		for _, item := range q.Data {
			if strings.EqualFold(strings.TrimSpace(item.Type), "image") && isValidTokenHubHTTPSURL(item.URL) {
				return strings.TrimSpace(item.URL), "preview", nil
			}
		}
		return "", "", errors.New("3D task preview is unavailable")
	}
	order := []string{pref}
	if pref == "" {
		order = []string{"glb", "obj", "fbx", "usdz", "stl", "zip"}
	}
	for _, want := range order {
		for _, item := range q.Data {
			itemType := strings.ToLower(strings.TrimSpace(item.Type))
			if itemType == "image" {
				continue
			}
			if (want == "" || itemType == want) && isValidTokenHubHTTPSURL(item.URL) {
				return strings.TrimSpace(item.URL), itemType, nil
			}
		}
	}
	return "", "", errors.New("requested 3D artifact format is unavailable")
}

// ValidateTokenHub3DRedirect enforces strict HTTPS-only, hop-limited,
// SSRF-checked redirect validation and strips Authorization headers across hops.
func ValidateTokenHub3DRedirect(validateRedirect func(*http.Request, []*http.Request) error, next *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if next == nil || next.URL == nil || next.URL.Scheme != "https" || next.URL.Host == "" || next.URL.User != nil || next.URL.Fragment != "" {
		return errors.New("unsafe redirect location")
	}
	if validateRedirect != nil {
		if err := validateRedirect(next, via); err != nil {
			return err
		}
	}
	next.Header.Del("Authorization")
	return nil
}

// OpenProtectedTokenHub3DContent downloads a TokenHub 3D artifact URL through SSRF-protected
// DNS/IP validation on the initial hop and all redirects, always blocking private IPs.
func OpenProtectedTokenHub3DContent(ctx context.Context, targetURL string) (*http.Response, error) {
	if !isValidTokenHubHTTPSURL(targetURL) {
		return nil, errors.New("3D artifact location blocked")
	}
	settings := system_setting.GetFetchSetting()
	protection, err := common.NewSSRFProtection(false, settings.DomainFilterMode, settings.IpFilterMode, settings.DomainList, settings.IpList, settings.AllowedPorts, true)
	if err != nil {
		return nil, errors.New("3D download policy unavailable")
	}
	u, err := url.Parse(targetURL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || protection.ValidateURL(targetURL) != nil {
		return nil, errors.New("3D artifact location blocked")
	}
	client, err := newProtectedVideoDownloadClient(protection, "")
	if err != nil {
		return nil, errors.New("3D protected transport unavailable")
	}
	client.Jar = nil
	validateRedirect := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		return ValidateTokenHub3DRedirect(validateRedirect, next, via)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, errors.New("3D artifact request invalid")
	}
	return client.Do(req)
}

func isTokenHub3DTask(task *model.Task) bool {
	return task != nil && task.Platform == constant.TaskPlatformTokenHub3D
}

func isArkSeed3DTask(task *model.Task) bool {
	return task != nil && task.Platform == constant.TaskPlatformArkSeed3D
}

// TokenHub3DFinalQuota is the single billing owner for Hunyuan 3D final credit settlement.
func TokenHub3DFinalQuota(task *model.Task) (int, error) {
	return tokenHub3DFinalQuota(task)
}

// ArkSeed3DFinalQuota is the single billing owner for Doubao Seed3D 3.0 final token settlement.
func ArkSeed3DFinalQuota(task *model.Task) (int, error) {
	return arkSeed3DFinalQuota(task)
}

func arkSeed3DFinalQuota(task *model.Task) (int, error) {
	if task == nil || !isArkSeed3DTask(task) {
		return 0, errors.New("3D task is missing")
	}
	bc := task.PrivateData.BillingContext
	if bc == nil || (bc.BillingCurrency != "CNY" && bc.BillingCurrency != "USD") || bc.VideoSecondBilling == nil || bc.VideoSecondBilling["billing_mode"] != ArkSeed3DBillingMode {
		return 0, errors.New("Ark Seed3D task is missing its frozen billing snapshot")
	}
	var pricePerK float64
	var ok bool
	priceKey := "output_price_cny"
	if bc.BillingCurrency == "USD" {
		priceKey = "output_price_usd"
		pricePerK, ok = billingFloat(bc.VideoSecondBilling, "token_price_per_k_usd")
	} else {
		pricePerK, ok = billingFloat(bc.VideoSecondBilling, "token_price_per_k_cny")
	}
	if !ok || pricePerK <= 0 {
		return 0, errors.New("Ark Seed3D task billing snapshot has invalid token unit price")
	}
	var q ArkSeed3DStoredResponse
	if err := common.Unmarshal(task.Data, &q); err != nil {
		return 0, fmt.Errorf("ark seed3d response unreadable: %w", err)
	}
	tokens := q.BillableTokens()
	if tokens <= 0 {
		return 0, errors.New("successful Ark Seed3D task is missing billable token usage")
	}
	cost := ratio_setting.ArkSeed3DTokenCost(tokens, pricePerK)
	quota := common.QuotaFromFloat(cost * common.QuotaPerUnit)
	if cost > 0 && quota < 1 {
		quota = 1
	}
	if q.Usage != nil && q.Usage.CompletionTokensDetails != nil {
		bc.VideoSecondBilling["geometry_tokens"] = q.Usage.CompletionTokensDetails.GeometryTokens
		bc.VideoSecondBilling["texture_tokens"] = q.Usage.CompletionTokensDetails.TextureTokens
	}
	bc.VideoSecondBilling["total_tokens"] = tokens
	bc.VideoSecondBilling[priceKey] = cost
	return quota, nil
}

// TokenHubPrevisFinalQuota is the single billing owner for WAND Previs token+render settlement.
func TokenHubPrevisFinalQuota(task *model.Task, taskResult *relaycommon.TaskInfo) (int, error) {
	return tokenHubPrevisFinalQuota(task, taskResult)
}

func tokenHub3DFinalQuota(task *model.Task) (int, error) {
	if task == nil || !isTokenHub3DTask(task) {
		return 0, errors.New("3D task is missing")
	}
	bc := task.PrivateData.BillingContext
	if bc == nil || (bc.BillingCurrency != "CNY" && bc.BillingCurrency != "USD") || bc.VideoSecondBilling == nil || bc.VideoSecondBilling["billing_mode"] != TokenHub3DBillingMode {
		return 0, errors.New("TokenHub 3D task is missing its frozen billing snapshot")
	}
	var creditPrice float64
	var ok bool
	priceKey := "output_price_cny"
	if bc.BillingCurrency == "USD" {
		priceKey = "output_price_usd"
		creditPrice, ok = billingFloat(bc.VideoSecondBilling, "credit_price_usd")
	} else {
		creditPrice, ok = billingFloat(bc.VideoSecondBilling, "credit_price_cny")
	}
	if !ok || creditPrice <= 0 {
		return 0, errors.New("TokenHub 3D task billing snapshot has invalid credit unit price")
	}
	var q tokenHub3DStoredResponse
	if err := common.Unmarshal(task.Data, &q); err != nil {
		return 0, fmt.Errorf("tokenhub 3d response unreadable: %w", err)
	}
	if q.ResultCreditConsumed == nil {
		return 0, errors.New("successful TokenHub 3D task is missing result_credit_consumed")
	}
	credits := *q.ResultCreditConsumed
	if credits < 0 {
		return 0, errors.New("successful TokenHub 3D task has negative result_credit_consumed")
	}
	costCNY := math.Round(float64(credits)*creditPrice*10000) / 10000
	quota := common.QuotaFromFloat(costCNY * common.QuotaPerUnit)
	if costCNY > 0 && quota < 1 {
		quota = 1
	}
	bc.VideoSecondBilling["credits_consumed"] = credits
	bc.VideoSecondBilling[priceKey] = costCNY
	return quota, nil
}

func isTokenHubPrevisTask(task *model.Task) bool {
	if task == nil {
		return false
	}
	return ratio_setting.IsTokenHubPrevisModel("", taskModelName(task), task.Properties.UpstreamModelName)
}

func tokenHubPrevisFinalQuota(task *model.Task, _ *relaycommon.TaskInfo) (int, error) {
	if task == nil || !isTokenHubPrevisTask(task) {
		return 0, errors.New("TokenHub Previs task is missing")
	}
	bc := task.PrivateData.BillingContext
	if bc == nil || (bc.BillingCurrency != "CNY" && bc.BillingCurrency != "USD") || bc.VideoSecondBilling == nil || bc.VideoSecondBilling["billing_mode"] != TokenHubPrevisBillingMode {
		return 0, errors.New("TokenHub Previs task is missing its frozen billing snapshot")
	}
	billing := bc.VideoSecondBilling
	var inRate, cwRate, chRate, outRate, renderRate float64
	var okIn, okCW, okCH, okOut, okRender bool
	priceKey := "output_price_cny"
	if bc.BillingCurrency == "USD" {
		priceKey = "output_price_usd"
		inRate, okIn = billingFloat(billing, "input_usd_per_m")
		cwRate, okCW = billingFloat(billing, "cache_write_usd_per_m")
		chRate, okCH = billingFloat(billing, "cache_hit_usd_per_m")
		outRate, okOut = billingFloat(billing, "output_usd_per_m")
		renderRate, okRender = billingFloat(billing, "render_usd_per_min")
	} else {
		inRate, okIn = billingFloat(billing, "input_cny_per_m")
		cwRate, okCW = billingFloat(billing, "cache_write_cny_per_m")
		chRate, okCH = billingFloat(billing, "cache_hit_cny_per_m")
		outRate, okOut = billingFloat(billing, "output_cny_per_m")
		renderRate, okRender = billingFloat(billing, "render_cny_per_min")
	}
	if !okIn || !okCW || !okCH || !okOut || !okRender || inRate < 0 || cwRate < 0 || chRate < 0 || outRate < 0 || renderRate < 0 || (inRate == 0 && outRate == 0) {
		return 0, errors.New("TokenHub Previs task billing snapshot has invalid rates")
	}
	var q tokenHubPrevisStoredResponse
	if err := common.Unmarshal(task.Data, &q); err != nil {
		return 0, fmt.Errorf("tokenhub previs response unreadable: %w", err)
	}
	if q.Usage == nil {
		return 0, errors.New("successful TokenHub Previs task is missing billable 4-bucket token usage")
	}
	if q.Usage.InputTokens < 0 || q.Usage.CachedReadTokens < 0 || q.Usage.CacheWriteTokens < 0 || q.Usage.OutputTokens < 0 {
		return 0, errors.New("successful TokenHub Previs task has negative token usage")
	}
	bucketSum := q.Usage.InputTokens + q.Usage.CachedReadTokens + q.Usage.CacheWriteTokens + q.Usage.OutputTokens
	if bucketSum <= 0 {
		return 0, errors.New("successful TokenHub Previs task is missing billable 4-bucket token usage")
	}
	if math.IsNaN(q.RenderDuration) || math.IsInf(q.RenderDuration, 0) || q.RenderDuration < 0 {
		return 0, errors.New("successful TokenHub Previs task has invalid render_duration")
	}
	frozenPricing := ratio_setting.TokenHubPrevisPricing{
		InputCNYPerM:    inRate,
		CacheWritePerM:  cwRate,
		CacheHitPerM:    chRate,
		OutputCNYPerM:   outRate,
		RenderCNYPerMin: renderRate,
	}
	usage := ratio_setting.TokenHubPrevisUsage{
		InputTokens:      q.Usage.InputTokens,
		CachedReadTokens: q.Usage.CachedReadTokens,
		CacheWriteTokens: q.Usage.CacheWriteTokens,
		OutputTokens:     q.Usage.OutputTokens,
		TotalTokens:      q.Usage.TotalTokens,
		RenderDuration:   q.RenderDuration,
	}
	costCNY := frozenPricing.ComputeCostCNY(usage)
	quota := common.QuotaFromFloat(costCNY * common.QuotaPerUnit)
	if costCNY > 0 && quota < 1 {
		quota = 1
	}
	billing["render_duration"] = q.RenderDuration
	billing[priceKey] = costCNY
	return quota, nil
}
