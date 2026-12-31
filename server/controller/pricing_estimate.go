package controller

import (
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	maxPricingEstimateTargets         = 2000
	maxPricingEstimateBodyBytes       = 4 << 20
	maxPricingEstimateCount           = 10000
	maxPricingEstimateSeconds         = 86400
	maxPricingEstimateCharacters      = 10_000_000
	maxPricingEstimateReferenceImages = 1000
	maxPricingEstimateReferenceVideos = 1000
	maxPricingEstimateOperationLength = 64
)

type PricingEstimateRequest struct {
	Targets []PricingEstimateTarget `json:"targets"`
}

type PricingEstimateTarget struct {
	Model                 string  `json:"model"`
	Kind                  string  `json:"kind"`
	Size                  string  `json:"size,omitempty"`
	Quality               string  `json:"quality,omitempty"`
	OutputFormat          string  `json:"outputFormat,omitempty"`
	Layers                bool    `json:"layers,omitempty"`
	Count                 int     `json:"count,omitempty"`
	ReferenceImages       int     `json:"referenceImages,omitempty"`
	ReferenceVideos       int     `json:"referenceVideos,omitempty"`
	Resolution            string  `json:"resolution,omitempty"`
	DynamicRange          string  `json:"dynamicRange,omitempty"`
	Seconds               float64 `json:"seconds,omitempty"`
	SourceDurationSeconds float64 `json:"sourceDurationSeconds,omitempty"`
	ReferenceVideoSeconds float64 `json:"referenceVideoSeconds,omitempty"`
	Operation             string  `json:"operation,omitempty"`
	Characters            int     `json:"characters,omitempty"`
	WeightedCharacters    int     `json:"weightedCharacters,omitempty"`
}

type PricingEstimateItem struct {
	Amount   *float64 `json:"amount"`
	Approx   bool     `json:"approx,omitempty"`
	Label    string   `json:"label,omitempty"`
	Variable bool     `json:"variable,omitempty"`
	Basis    string   `json:"basis"`
	Text     string   `json:"text"`
	Reserve  *float64 `json:"reserve,omitempty"`
}

type PricingEstimateSummary struct {
	Amount  float64 `json:"amount"`
	Priced  int     `json:"priced"`
	Unknown int     `json:"unknown"`
	Approx  bool    `json:"approx,omitempty"`
	Text    string  `json:"text"`
}

type PricingEstimateResponse struct {
	Items         []PricingEstimateItem  `json:"items"`
	Summary       PricingEstimateSummary `json:"summary"`
	Currency      string                 `json:"currency,omitempty"`
	DisplayUnit   string                 `json:"display_unit,omitempty"`
	CreditsPerCNY int                    `json:"credits_per_cny,omitempty"`
}

// EstimatePricing handles POST /v1/pricing/estimate.
// Read-only authoritative CNY pricing estimation for a batch of planned targets.
func EstimatePricing(c *gin.Context) {
	if c.Request.Body == nil {
		writePricingEstimateBadRequest(c, "request body is required")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxPricingEstimateBodyBytes)
	var req PricingEstimateRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		writePricingEstimateBadRequest(c, "invalid JSON request body")
		return
	}
	if errMsg := validatePricingEstimateRequest(&req); errMsg != "" {
		writePricingEstimateBadRequest(c, errMsg)
		return
	}

	tables := resolvePricingEstimateTables(c)
	items := make([]PricingEstimateItem, 0, len(req.Targets))
	for _, target := range req.Targets {
		modelName := strings.TrimSpace(target.Model)
		var table *pricingQuoteTable
		if modelName != "" {
			table = tables[modelName]
		}
		items = append(items, quotePricingTarget(table, target))
	}

	resp := PricingEstimateResponse{
		Items:   items,
		Summary: summarizePricingEstimates(items),
	}
	site := middleware.GetSiteContext(c)
	if site.Market == service.SiteMarketGlobal {
		applyUSDPricingEstimate(&resp)
	} else if site.Market == service.SiteMarketEnterprise && common.IsBizCreditsEnabled() {
		applyBizCreditsPricingEstimate(&resp, common.BizCreditsPerCNY())
	}

	c.Header("Cache-Control", "private, no-store")
	setEnterpriseCatalogETagHeader(c)
	c.JSON(http.StatusOK, resp)
}

var pricingYuanTokenRe = regexp.MustCompile(`¥(\d+(?:\.\d+)?)`)

func formatBizCreditsAmount(cny float64, creditsPerCNY int) string {
	if creditsPerCNY <= 0 {
		creditsPerCNY = common.DefaultBizCreditsPerCNY
	}
	credits := math.Round(cny*float64(creditsPerCNY)*100) / 100
	if credits == 0 {
		credits = 0
	}
	return pricingNumber(credits) + " 积分"
}

func replaceYuanTokensWithBizCredits(text string, creditsPerCNY int) string {
	if !strings.Contains(text, "¥") {
		return text
	}
	return pricingYuanTokenRe.ReplaceAllStringFunc(text, func(match string) string {
		raw := strings.TrimPrefix(match, "¥")
		val, err := strconv.ParseFloat(raw, 64)
		if err != nil || !pricingFinite(val) {
			return match
		}
		return formatBizCreditsAmount(val, creditsPerCNY)
	})
}

func applyBizCreditsPricingEstimate(resp *PricingEstimateResponse, creditsPerCNY int) {
	if resp == nil {
		return
	}
	if creditsPerCNY <= 0 {
		creditsPerCNY = common.DefaultBizCreditsPerCNY
	}
	resp.DisplayUnit = common.BizBillingUnitCredits
	resp.CreditsPerCNY = creditsPerCNY
	for i := range resp.Items {
		item := &resp.Items[i]
		item.Basis = replaceYuanTokensWithBizCredits(item.Basis, creditsPerCNY)
		switch {
		case item.Amount != nil:
			prefix := "预计 "
			if item.Approx {
				prefix = "约 "
			}
			item.Label = prefix + formatBizCreditsAmount(*item.Amount, creditsPerCNY)
			item.Text = fmt.Sprintf("%s（%s）", item.Label, item.Basis)
		case item.Reserve != nil:
			item.Label = "先扣 " + formatBizCreditsAmount(*item.Reserve, creditsPerCNY)
			if item.Variable {
				item.Label += " · 多退"
			}
			item.Text = replaceYuanTokensWithBizCredits(item.Text, creditsPerCNY)
		default:
			item.Label = replaceYuanTokensWithBizCredits(item.Label, creditsPerCNY)
			item.Text = replaceYuanTokensWithBizCredits(item.Text, creditsPerCNY)
		}
	}
	if resp.Summary.Priced > 0 {
		prefix := ""
		if resp.Summary.Approx {
			prefix = "约 "
		}
		if resp.Summary.Unknown == 0 {
			resp.Summary.Text = "预计费用：" + prefix + formatBizCreditsAmount(resp.Summary.Amount, creditsPerCNY)
		} else {
			resp.Summary.Text = fmt.Sprintf("预计费用：已知部分%s%s，另有 %d 项暂无价格", prefix, formatBizCreditsAmount(resp.Summary.Amount, creditsPerCNY), resp.Summary.Unknown)
		}
	}
}

func pricingEstimateSecondsValid(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= maxPricingEstimateSeconds
}

func writePricingEstimateBadRequest(c *gin.Context, message string) {
	c.JSON(http.StatusBadRequest, gin.H{
		"error": gin.H{
			"type":    "invalid_request_error",
			"code":    "invalid_request",
			"message": message,
		},
	})
}

func validatePricingEstimateRequest(req *PricingEstimateRequest) string {
	if len(req.Targets) < 1 || len(req.Targets) > maxPricingEstimateTargets {
		return fmt.Sprintf("targets must contain between 1 and %d items", maxPricingEstimateTargets)
	}
	for i, target := range req.Targets {
		if target.Kind != "image" && target.Kind != "video" && target.Kind != "audio" {
			return fmt.Sprintf("targets[%d].kind must be one of image, video, audio", i)
		}
		if target.Count < 0 || target.Count > maxPricingEstimateCount {
			return fmt.Sprintf("targets[%d].count must be between 0 and %d", i, maxPricingEstimateCount)
		}
		if target.ReferenceImages < 0 || target.ReferenceImages > maxPricingEstimateReferenceImages {
			return fmt.Sprintf("targets[%d].referenceImages must be between 0 and %d", i, maxPricingEstimateReferenceImages)
		}
		if target.ReferenceVideos < 0 || target.ReferenceVideos > maxPricingEstimateReferenceVideos {
			return fmt.Sprintf("targets[%d].referenceVideos must be between 0 and %d", i, maxPricingEstimateReferenceVideos)
		}
		if !pricingEstimateSecondsValid(target.Seconds) {
			return fmt.Sprintf("targets[%d].seconds must be finite and between 0 and %d", i, maxPricingEstimateSeconds)
		}
		if !pricingEstimateSecondsValid(target.SourceDurationSeconds) {
			return fmt.Sprintf("targets[%d].sourceDurationSeconds must be finite and between 0 and %d", i, maxPricingEstimateSeconds)
		}
		if !pricingEstimateSecondsValid(target.ReferenceVideoSeconds) {
			return fmt.Sprintf("targets[%d].referenceVideoSeconds must be finite and between 0 and %d", i, maxPricingEstimateSeconds)
		}
		if utf8.RuneCountInString(strings.TrimSpace(target.Operation)) > maxPricingEstimateOperationLength {
			return fmt.Sprintf("targets[%d].operation must be at most %d characters", i, maxPricingEstimateOperationLength)
		}
		if target.Characters < 0 || target.Characters > maxPricingEstimateCharacters {
			return fmt.Sprintf("targets[%d].characters must be between 0 and %d", i, maxPricingEstimateCharacters)
		}
		if target.WeightedCharacters < 0 || target.WeightedCharacters > maxPricingEstimateCharacters*2 {
			return fmt.Sprintf("targets[%d].weightedCharacters must be between 0 and %d", i, maxPricingEstimateCharacters*2)
		}
		if dr := strings.ToLower(strings.TrimSpace(target.DynamicRange)); dr != "" && dr != "sdr" && dr != "hdr" {
			return fmt.Sprintf("targets[%d].dynamicRange must be sdr or hdr", i)
		}
	}
	return ""
}

func applyUSDPricingEstimate(resp *PricingEstimateResponse) {
	if resp == nil {
		return
	}
	resp.Currency = "USD"
	for i := range resp.Items {
		item := &resp.Items[i]
		item.Label = strings.ReplaceAll(item.Label, "¥", "$")
		item.Basis = strings.ReplaceAll(item.Basis, "¥", "$")
		item.Text = strings.ReplaceAll(item.Text, "¥", "$")
	}
	resp.Summary.Text = strings.ReplaceAll(resp.Summary.Text, "¥", "$")
}

func resolveGlobalUSDPricingEstimateTables(limited bool, allow map[string]bool) map[string]*pricingQuoteTable {
	tables := map[string]*pricingQuoteTable{}
	for _, item := range globalUSDPricebookPricing(model.GetPricing()) {
		if limited && !allow[item.ModelName] {
			continue
		}
		price, ok := ratio_setting.GetGlobalUSDModelPrice(item.ModelName)
		if !ok {
			continue
		}
		if table, ok := pricingTableFromGlobalUSD(item.ModelName, price); ok {
			tables[item.ModelName] = table
		}
	}
	return tables
}

func pricingTableFromGlobalUSD(name string, price ratio_setting.GlobalUSDModelPrice) (*pricingQuoteTable, bool) {
	row := buildGlobalUSDPublicPriceRow(name, price)
	table := &pricingQuoteTable{
		Unit:                strings.ToLower(strings.TrimSpace(row.Unit)),
		VideoMode:           strings.ToLower(strings.TrimSpace(row.VideoPricingMode)),
		MinReferenceSeconds: row.MinReferenceSeconds,
	}
	if row.ImagePriceTable != nil {
		normalized, valid := normalizePricingImageTable(row.ImagePriceTable)
		if !valid {
			return nil, false
		}
		table.Image = normalized
	}
	if perSecond, ok := normalizeResolutionPrices(row.PerSecondUSD); ok {
		table.PerSecond = perSecond
	}
	if inputPerSecond, ok := normalizeResolutionPrices(row.VideoInputPerSecondUSD); ok {
		table.VideoInputPerSecond = inputPerSecond
	}
	if hdrPerSecond, ok := normalizeResolutionPrices(row.HDRPerSecondUSD); ok {
		table.HDRPerSecond = hdrPerSecond
	}
	switch price.Mode {
	case ratio_setting.GlobalUSDPriceModeVideo:
		if price.VideoPricing == nil {
			return nil, false
		}
		if price.VideoPricing.ReferenceImage > 0 {
			ref := price.VideoPricing.ReferenceImage
			table.ReferenceImage = &ref
		}
		table.FreeReferenceImages = price.VideoPricing.FreeReferenceImages
		if price.VideoPricing.Mode == "tokens" {
			table.Mode = "video_tokens"
			tps24 := map[string]float64{"480p": 9720, "720p": 21600, "1080p": 48600, "2k": 86400, "4k": 194400}
			for res, rate := range price.VideoPricing.Rates {
				normRes := normalizeVideoResolution(res)
				if normRes == "" || !pricingPositive(rate.Output) || !pricingFinite(rate.Input) || rate.Input < 0 {
					continue
				}
				table.VideoTokens = append(table.VideoTokens, pricingVideoTokenRate{
					Resolution: normRes,
					Output:     rate.Output,
					Input:      rate.Input,
				})
				if tps, ok := tps24[strings.ToLower(normRes)]; ok && tps > 0 {
					table.VideoSeconds = append(table.VideoSeconds, pricingVideoSecondRate{
						Resolution: normRes,
						Output:     math.Round((rate.Output*tps/1_000_000.0)*10000) / 10000,
						Input:      math.Round((rate.Input*tps/1_000_000.0)*10000) / 10000,
					})
				}
			}
		} else {
			table.Mode = "per_request"
			for res, rate := range price.VideoPricing.Rates {
				normRes := normalizeVideoResolution(res)
				if normRes == "" || !pricingPositive(rate.Output) {
					continue
				}
				inputRate := 0.0
				if pricingFinite(rate.Input) && rate.Input >= 0 {
					inputRate = rate.Input
				}
				table.VideoSeconds = append(table.VideoSeconds, pricingVideoSecondRate{
					Resolution: normRes,
					Output:     rate.Output,
					Input:      inputRate,
				})
			}
		}
	case ratio_setting.GlobalUSDPriceModeRequest:
		table.Mode = "per_request"
		if len(table.PerSecond) == 0 && pricingPositive(row.PerRequestUSD) {
			v := row.PerRequestUSD
			table.PerRequest = &v
		}
	case ratio_setting.GlobalUSDPriceModeToken:
		table.Mode = "tokens"
		if pricingPositive(price.InputUSD) {
			v := price.InputUSD
			table.InputPerMillion = &v
		}
	default:
		return nil, false
	}
	if table.PerRequest == nil && len(table.PerSecond) == 0 && len(table.VideoSeconds) == 0 && len(table.VideoTokens) == 0 &&
		table.Image == nil && table.InputPerMillion == nil {
		return nil, false
	}
	return table, true
}

func resolvePricingEstimateTables(c *gin.Context) map[string]*pricingQuoteTable {
	tables := map[string]*pricingQuoteTable{}
	limited, allow := service.TokenModelAllowlist(c)
	site := middleware.GetSiteContext(c)

	if site.Market == service.SiteMarketEnterprise {
		snapshot := getEnterpriseCatalogSnapshot(c)
		for _, row := range snapshot.PriceRows {
			if limited && !allow[row.ModelName] {
				continue
			}
			if table, ok := pricingTableFromEnterpriseRow(row); ok {
				tables[row.ModelName] = table
			}
		}
		return tables
	}

	if site.Market == service.SiteMarketGlobal {
		return resolveGlobalUSDPricingEstimateTables(limited, allow)
	}

	group := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyTokenGroup))
	if group == "" {
		group = strings.TrimSpace(c.GetString("group"))
	}
	userGroup := ""
	if userID := c.GetInt("id"); userID > 0 {
		userGroup, _ = model.GetUserGroup(userID, false)
	}
	if group == "" {
		group = strings.TrimSpace(userGroup)
	}
	if group == "" || group == ratio_setting.GlobalUSDPricebookGroup {
		return tables
	}

	candidateGroups := []string{group}
	if group == "auto" {
		candidateGroups = service.GetUserAutoGroup(userGroup)
	}
	officialPrices := model.OfficialPricesForDisplay()
	for _, item := range model.GetPricing() {
		if isRetiredCatalogModel(item.ModelName) {
			continue
		}
		if limited && !allow[item.ModelName] {
			continue
		}
		effectiveGroup := matchPricingGroup(item.EnableGroup, candidateGroups)
		if effectiveGroup == "" {
			continue
		}
		row, ok := buildGroupPriceRow(item, effectiveGroup, officialPrices, false)
		if !ok {
			continue
		}
		if table, ok := pricingTableFromEnterpriseRow(row); ok {
			tables[item.ModelName] = table
		}
	}
	return tables
}

func matchPricingGroup(enableGroups, candidates []string) string {
	allEnabled := common.StringsContains(enableGroups, "all")
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || candidate == ratio_setting.GlobalUSDPricebookGroup {
			continue
		}
		if allEnabled || common.StringsContains(enableGroups, candidate) {
			return candidate
		}
	}
	return ""
}
