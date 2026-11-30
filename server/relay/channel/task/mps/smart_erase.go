package mps

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	maxMPSAutoAreas       = 16
	maxMPSCustomTimeAreas = 32
	mpsNormalizedMaxCoord = 0.9999
)

type subtitleEraseRegion struct {
	X      *float64 `json:"x,omitempty"`
	Y      *float64 `json:"y,omitempty"`
	Width  *float64 `json:"width,omitempty"`
	Height *float64 `json:"height,omitempty"`
}

type mpsClientCustomTimeArea struct {
	BeginMs *uint64                `json:"begin_ms,omitempty"`
	EndMs   *uint64                `json:"end_ms,omitempty"`
	Areas   []*subtitleEraseRegion `json:"areas,omitempty"`
	X       *float64               `json:"x,omitempty"`
	Y       *float64               `json:"y,omitempty"`
	Width   *float64               `json:"width,omitempty"`
	Height  *float64               `json:"height,omitempty"`
}

type mpsValidatedRegion struct {
	leftTopX     float64
	leftTopY     float64
	rightBottomX float64
	rightBottomY float64
}

type mpsValidatedTimeArea struct {
	beginMs uint64
	endMs   uint64
	areas   []*mpsValidatedRegion
}

type mpsSmartErasePlan struct {
	eraseType        string
	eraseMethod      string
	subtitleModel    string
	watermarkModel   string
	privacyModel     string
	privacyTargets   []string
	autoAreas        []*mpsValidatedRegion
	customAreas      []*mpsValidatedTimeArea
	ocrExtract       bool
	subtitleLang     string
	subtitleFormat   string
	translate        bool
	translateDstLang string
	subtitleEmbedID  *int64
	useOriginalPos   *int64
	useOriginalSize  *int64
}

func (se *mpsSmartErasePlan) pricingSpec() ratio_setting.MPSSmartErasePricingSpec {
	if se == nil {
		return ratio_setting.MPSSmartErasePricingSpec{}
	}
	return ratio_setting.MPSSmartErasePricingSpec{
		EraseType:      se.eraseType,
		SubtitleModel:  se.subtitleModel,
		WatermarkModel: se.watermarkModel,
		OCRExtract:     se.ocrExtract,
		Translate:      se.translate,
		SubtitleEmbed:  se.subtitleEmbedID != nil,
	}
}

type smartEraseModePolicy struct {
	allowSubtitleModel  bool
	allowWatermarkModel bool
	allowPrivacy        bool
	allowAreas          bool
	allowEraseMethod    bool
	allowOCRAndEmbed    bool
	errMsg              string
}

var smartEraseModePolicies = map[string]smartEraseModePolicy{
	"subtitle": {
		allowSubtitleModel: true,
		allowAreas:         true,
		allowEraseMethod:   true,
		allowOCRAndEmbed:   true,
		errMsg:             "watermark and privacy parameters are not valid for subtitle erase",
	},
	"subtitle_mega": {
		allowSubtitleModel: true,
		allowEraseMethod:   true,
		errMsg:             "mega subtitle_model only supports auto full-frame subtitle erase without OCR, translation, or custom areas",
	},
	"watermark": {
		allowWatermarkModel: true,
		allowAreas:          true,
		allowEraseMethod:    true,
		errMsg:              "subtitle and privacy parameters are not valid for watermark erase",
	},
	"privacy": {
		allowPrivacy: true,
		errMsg:       "subtitle, watermark, and manual region parameters are not valid for privacy protection",
	},
}

func validateSmartEraseModeFields(policyKey string, req *mpsClientRequest) error {
	policy := smartEraseModePolicies[policyKey]
	hasSubtitleModel := strings.TrimSpace(req.SubtitleModel) != ""
	hasWatermarkModel := strings.TrimSpace(req.WatermarkModel) != ""
	hasPrivacy := strings.TrimSpace(req.PrivacyModel) != "" || len(req.PrivacyTargets) > 0
	hasAreas := req.Region != nil || len(req.AutoAreas) > 0 || len(req.CustomAreas) > 0
	hasEraseMethod := strings.TrimSpace(req.EraseMethod) != ""
	hasOCRAndEmbed := (req.OCRExtract != nil && *req.OCRExtract) || (req.Translate != nil && *req.Translate) ||
		strings.TrimSpace(req.SubtitleLang) != "" || strings.TrimSpace(req.SubtitleFormat) != "" ||
		strings.TrimSpace(req.TranslateDstLang) != "" || req.SubtitleEmbedID != nil ||
		req.UseOriginalPos != nil || req.UseOriginalSize != nil

	if (!policy.allowSubtitleModel && hasSubtitleModel) ||
		(!policy.allowWatermarkModel && hasWatermarkModel) ||
		(!policy.allowPrivacy && hasPrivacy) ||
		(!policy.allowAreas && hasAreas) ||
		(!policy.allowEraseMethod && hasEraseMethod) ||
		(!policy.allowOCRAndEmbed && hasOCRAndEmbed) {
		return errors.New(policy.errMsg)
	}
	return nil
}

func populateMPSSmartErasePlan(req *mpsClientRequest, modelName string, durationSeconds float64) (*mpsSmartErasePlan, error) {
	defaultEraseType, defaultSubtitleModel := ratio_setting.DefaultMPSSmartEraseDefaults(modelName)
	dedicatedModel := modelName != ratio_setting.MPSSubtitleErase

	var opEraseType string
	switch strings.ToLower(strings.TrimSpace(req.Operation)) {
	case "", "smart_erase":
	case "subtitle_erase":
		opEraseType = "subtitle"
	case "watermark_erase":
		opEraseType = "watermark"
	case "privacy_protect":
		opEraseType = "privacy"
	default:
		return nil, errors.New("unsupported smart erase operation")
	}

	eraseType := strings.ToLower(strings.TrimSpace(req.EraseType))
	if eraseType != "" && eraseType != "subtitle" && eraseType != "watermark" && eraseType != "privacy" {
		return nil, errors.New("erase_type must be subtitle, watermark, or privacy")
	}
	if opEraseType != "" && eraseType != "" && opEraseType != eraseType {
		return nil, errors.New("operation conflicts with erase_type")
	}
	if eraseType == "" {
		if opEraseType != "" && !dedicatedModel {
			eraseType = opEraseType
		} else {
			eraseType = defaultEraseType
		}
	}
	if dedicatedModel && (eraseType != defaultEraseType || (opEraseType != "" && opEraseType != defaultEraseType)) {
		return nil, fmt.Errorf("model %s only supports erase_type %s", modelName, defaultEraseType)
	}

	se := &mpsSmartErasePlan{eraseType: eraseType}

	switch eraseType {
	case "subtitle":
		if err := validateSmartEraseModeFields("subtitle", req); err != nil {
			return nil, err
		}
		subtitleModel := strings.ToLower(strings.TrimSpace(req.SubtitleModel))
		if subtitleModel == "" {
			subtitleModel = defaultSubtitleModel
		}
		if subtitleModel != "standard" && subtitleModel != "area" && subtitleModel != "mega" {
			return nil, errors.New("subtitle_model must be standard, area, or mega")
		}
		if modelName == ratio_setting.MPSSubtitleEraseMega && subtitleModel != "mega" {
			return nil, errors.New("video-subtitle-erase-mega requires subtitle_model mega")
		}
		se.subtitleModel = subtitleModel

		if subtitleModel == "mega" {
			if em := strings.ToLower(strings.TrimSpace(req.EraseMethod)); em != "" && em != "auto" {
				return nil, errors.New("mega subtitle_model only supports auto erase_method")
			}
			if err := validateSmartEraseModeFields("subtitle_mega", req); err != nil {
				return nil, err
			}
			se.eraseMethod = "auto"
			return se, nil
		}

		eraseMethod, autoAreas, customAreas, areaErr := resolveSmartEraseAreas(req, durationSeconds)
		if areaErr != nil {
			return nil, areaErr
		}
		se.eraseMethod = eraseMethod
		se.autoAreas = autoAreas
		se.customAreas = customAreas

		if err := populateSubtitleOCRAndTranslation(se, req); err != nil {
			return nil, err
		}
		return se, nil

	case "watermark":
		if err := validateSmartEraseModeFields("watermark", req); err != nil {
			return nil, err
		}
		wmModel := strings.ToLower(strings.TrimSpace(req.WatermarkModel))
		if wmModel == "" {
			wmModel = ratio_setting.DefaultMPSWatermarkModel
		}
		if wmModel != "basic" && wmModel != "advanced" {
			return nil, errors.New("watermark_model must be basic or advanced")
		}
		eraseMethod, autoAreas, customAreas, areaErr := resolveSmartEraseAreas(req, durationSeconds)
		if areaErr != nil {
			return nil, areaErr
		}
		se.watermarkModel = wmModel
		se.eraseMethod = eraseMethod
		se.autoAreas = autoAreas
		se.customAreas = customAreas
		return se, nil

	case "privacy":
		if err := validateSmartEraseModeFields("privacy", req); err != nil {
			return nil, err
		}
		privModel := strings.ToLower(strings.TrimSpace(req.PrivacyModel))
		if privModel == "" {
			privModel = "blur"
		}
		if privModel != "blur" && privModel != "mosaic" {
			return nil, errors.New("privacy_model must be blur or mosaic")
		}
		var targets []string
		seen := make(map[string]bool, 2)
		for _, rawTarget := range req.PrivacyTargets {
			norm := strings.ToLower(strings.TrimSpace(rawTarget))
			if norm == "license_plate" {
				norm = "plate"
			}
			if norm != "face" && norm != "plate" {
				return nil, fmt.Errorf("unsupported privacy target %q (expected face or plate)", rawTarget)
			}
			if !seen[norm] {
				seen[norm] = true
				targets = append(targets, norm)
			}
		}
		if len(targets) == 0 {
			targets = []string{"face", "plate"}
		}
		se.privacyModel = privModel
		se.privacyTargets = targets
		return se, nil

	default:
		return nil, errors.New("unsupported erase_type")
	}
}

func validateSubtitleEmbedID(id *int64) error {
	if id != nil && *id <= 0 {
		return errors.New("subtitle_embed_id must be positive")
	}
	return nil
}

func populateSubtitleOCRAndTranslation(se *mpsSmartErasePlan, req *mpsClientRequest) error {
	translate := req.Translate != nil && *req.Translate
	ocrExtract := req.OCRExtract != nil && *req.OCRExtract
	if translate {
		if req.OCRExtract != nil && !*req.OCRExtract {
			return errors.New("translate requires ocr_extract to be enabled")
		}
		ocrExtract = true
	}
	if ocrExtract && se.eraseMethod != "auto" {
		return errors.New("ocr_extract is only supported when erase_method is auto")
	}
	se.ocrExtract = ocrExtract
	se.translate = translate

	subLang := strings.ToLower(strings.TrimSpace(req.SubtitleLang))
	subFormat := strings.ToLower(strings.TrimSpace(req.SubtitleFormat))
	dstLang := strings.ToLower(strings.TrimSpace(req.TranslateDstLang))
	if !ocrExtract {
		if subLang != "" || subFormat != "" {
			return errors.New("subtitle_lang and subtitle_format require ocr_extract")
		}
	} else {
		if subLang == "" {
			subLang = "zh_en"
		}
		if subLang != "zh_en" && subLang != "multi" {
			return errors.New("subtitle_lang must be zh_en or multi")
		}
		if subFormat == "" {
			subFormat = "srt"
		}
		if subFormat != "srt" && subFormat != "vtt" {
			return errors.New("subtitle_format must be srt or vtt")
		}
		se.subtitleLang = subLang
		se.subtitleFormat = subFormat
	}

	if !translate {
		if dstLang != "" {
			return errors.New("translate_dst_lang requires translate to be enabled")
		}
		if req.SubtitleEmbedID != nil || req.UseOriginalPos != nil || req.UseOriginalSize != nil {
			return errors.New("subtitle_embed_id, use_original_pos, and use_original_size require translate to be enabled")
		}
		return nil
	}

	if dstLang == "" {
		dstLang = "en"
	}
	if !ratio_setting.IsMPSSupportedTranslateLang(dstLang) {
		return fmt.Errorf("unsupported translate_dst_lang %q", dstLang)
	}
	se.translateDstLang = dstLang
	if err := validateSubtitleEmbedID(req.SubtitleEmbedID); err != nil {
		return err
	}
	if req.SubtitleEmbedID != nil {
		embedID := *req.SubtitleEmbedID
		se.subtitleEmbedID = &embedID
	}
	if (req.UseOriginalPos != nil || req.UseOriginalSize != nil) && se.subtitleEmbedID == nil {
		return errors.New("use_original_pos and use_original_size require subtitle_embed_id")
	}
	if req.UseOriginalPos != nil {
		v := int64(0)
		if *req.UseOriginalPos {
			v = 1
		}
		se.useOriginalPos = &v
	}
	if req.UseOriginalSize != nil {
		v := int64(0)
		if *req.UseOriginalSize {
			v = 1
		}
		se.useOriginalSize = &v
	}
	return nil
}

func resolveSmartEraseAreas(req *mpsClientRequest, durationSeconds float64) (string, []*mpsValidatedRegion, []*mpsValidatedTimeArea, error) {
	eraseMethod := strings.ToLower(strings.TrimSpace(req.EraseMethod))
	if eraseMethod == "" {
		eraseMethod = "auto"
	}
	if eraseMethod != "auto" && eraseMethod != "custom" {
		return "", nil, nil, errors.New("erase_method must be auto or custom")
	}

	singleRegion, regionErr := validateSubtitleRegion(req.Region)
	if regionErr != nil {
		return "", nil, nil, regionErr
	}

	if len(req.AutoAreas) > maxMPSAutoAreas {
		return "", nil, nil, fmt.Errorf("auto_areas supports at most %d regions", maxMPSAutoAreas)
	}
	var autoAreas []*mpsValidatedRegion
	for _, item := range req.AutoAreas {
		if item == nil {
			return "", nil, nil, errors.New("auto_areas entries must not be null")
		}
		v, err := validateSubtitleRegion(item)
		if err != nil {
			return "", nil, nil, err
		}
		autoAreas = append(autoAreas, v)
	}

	if len(req.CustomAreas) > maxMPSCustomTimeAreas {
		return "", nil, nil, fmt.Errorf("custom_areas supports at most %d time segments", maxMPSCustomTimeAreas)
	}
	maxEndMs := uint64(0)
	if durationSeconds > 0 {
		maxEndMs = uint64(math.Floor(durationSeconds * 1000))
	}
	var customAreas []*mpsValidatedTimeArea
	for _, seg := range req.CustomAreas {
		if seg == nil {
			return "", nil, nil, errors.New("custom_areas entries must not be null")
		}
		var segRegions []*mpsValidatedRegion
		if len(seg.Areas) > 0 {
			if seg.X != nil || seg.Y != nil || seg.Width != nil || seg.Height != nil {
				return "", nil, nil, errors.New("custom_areas entry cannot mix areas array with top-level x/y/width/height")
			}
			if len(seg.Areas) > maxMPSAutoAreas {
				return "", nil, nil, fmt.Errorf("custom_areas segment supports at most %d regions", maxMPSAutoAreas)
			}
			for _, box := range seg.Areas {
				if box == nil {
					return "", nil, nil, errors.New("custom_areas region entry must not be null")
				}
				v, err := validateSubtitleRegion(box)
				if err != nil {
					return "", nil, nil, err
				}
				segRegions = append(segRegions, v)
			}
		} else {
			shorthand := &subtitleEraseRegion{X: seg.X, Y: seg.Y, Width: seg.Width, Height: seg.Height}
			v, err := validateSubtitleRegion(shorthand)
			if err != nil {
				return "", nil, nil, errors.New("custom_areas entry requires areas or x, y, width, and height")
			}
			segRegions = []*mpsValidatedRegion{v}
		}

		beginMs := uint64(0)
		if seg.BeginMs != nil {
			beginMs = *seg.BeginMs
		}
		endMs := uint64(0)
		if seg.EndMs != nil {
			endMs = *seg.EndMs
		}
		if beginMs != 0 || endMs != 0 {
			if maxEndMs > 0 && endMs > maxEndMs {
				endMs = maxEndMs
			}
			if endMs == 0 && maxEndMs > 0 {
				endMs = maxEndMs
			}
			if endMs <= beginMs {
				return "", nil, nil, errors.New("custom_areas end_ms must exceed begin_ms within the video duration")
			}
		}
		customAreas = append(customAreas, &mpsValidatedTimeArea{
			beginMs: beginMs,
			endMs:   endMs,
			areas:   segRegions,
		})
	}

	if eraseMethod == "auto" {
		if singleRegion != nil {
			if len(autoAreas) > 0 {
				return "", nil, nil, errors.New("cannot specify both region and auto_areas")
			}
			autoAreas = []*mpsValidatedRegion{singleRegion}
		}
	} else {
		if len(autoAreas) > 0 {
			return "", nil, nil, errors.New("auto_areas cannot be used when erase_method is custom")
		}
		if singleRegion != nil {
			if len(customAreas) > 0 {
				return "", nil, nil, errors.New("cannot specify both region and custom_areas when erase_method is custom")
			}
			// BeginMs=0, EndMs=0 is Tencent MPS's full-video convention and avoids millisecond
			// rounding overshoot when container header duration slightly exceeds video stream duration.
			customAreas = []*mpsValidatedTimeArea{
				{
					beginMs: 0,
					endMs:   0,
					areas:   []*mpsValidatedRegion{singleRegion},
				},
			}
		}
		if len(customAreas) == 0 {
			return "", nil, nil, errors.New("custom erase_method requires region or custom_areas")
		}
	}
	return eraseMethod, autoAreas, customAreas, nil
}

func validateSubtitleRegion(raw *subtitleEraseRegion) (*mpsValidatedRegion, error) {
	if raw == nil {
		return nil, nil
	}
	if raw.X == nil || raw.Y == nil || raw.Width == nil || raw.Height == nil {
		return nil, errors.New("region requires x, y, width, and height")
	}
	x, y, w, h := *raw.X, *raw.Y, *raw.Width, *raw.Height
	for _, v := range []float64{x, y, w, h} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errors.New("region coordinates must be finite numbers")
		}
	}
	if x < 0 || x >= 1 || y < 0 || y >= 1 || w <= 0.01 || w > 1 || h <= 0.01 || h > 1 || x+w > 1.001 || y+h > 1.001 {
		return nil, errors.New("region must use normalized [0, 1] coordinates within the video frame")
	}
	// Tencent Cloud MPS Unit=1 percentage coordinates enforce right-open [0, 1) bounds:
	// RightBottomX == 1.0 or RightBottomY == 1.0 is rejected with SmartEraseTask.InvalidParameterValue.CustomAreas.
	rbx := math.Min(mpsNormalizedMaxCoord, math.Round((x+w)*1e4)/1e4)
	rby := math.Min(mpsNormalizedMaxCoord, math.Round((y+h)*1e4)/1e4)
	ltx := math.Round(x*1e4) / 1e4
	lty := math.Round(y*1e4) / 1e4
	if rbx <= ltx || rby <= lty {
		return nil, errors.New("region right-bottom coordinates must exceed left-top")
	}
	return &mpsValidatedRegion{leftTopX: ltx, leftTopY: lty, rightBottomX: rbx, rightBottomY: rby}, nil
}

func mpsSmartEraseContainerExt(videoURL, mime string) string {
	if strings.EqualFold(strings.TrimSpace(mime), "video/quicktime") {
		return "mov"
	}
	if u, err := url.Parse(strings.TrimSpace(videoURL)); err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".mov") {
		return "mov"
	}
	return "mp4"
}

// resolveMPSStagedInputExt reads the probed source container extension ("mp4" or "mov")
// from the in-memory plan or the reserved task's persisted BillingContext snapshot.
// Source MIME / source_ext take precedence over outputExt because MPS upscale always
// outputs mp4 even when the source video is a QuickTime mov container.
func resolveMPSStagedInputExt(c *gin.Context, plan *mpsTaskPlan, stageURL string) string {
	if plan != nil {
		if strings.TrimSpace(plan.sourceMeta.Mime) != "" {
			return mpsSmartEraseContainerExt(stageURL, plan.sourceMeta.Mime)
		}
		if plan.platform != constant.TaskPlatformMPSUpscale && plan.outputExt != "" {
			return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(plan.outputExt)), ".")
		}
	}
	if c != nil {
		if reserved := service.ReservedVideoTask(c); reserved != nil && reserved.PrivateData.BillingContext != nil && reserved.PrivateData.BillingContext.VideoSecondBilling != nil {
			keys := []string{"source_ext"}
			if reserved.Platform != constant.TaskPlatformMPSUpscale {
				keys = append(keys, "output_ext")
			}
			for _, key := range keys {
				if ext, ok := reserved.PrivateData.BillingContext.VideoSecondBilling[key].(string); ok {
					clean := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
					if clean == "mov" || clean == "mp4" {
						return clean
					}
				}
			}
		}
	}
	return mpsSmartEraseContainerExt(stageURL, "")
}

type mpsSmartEraseTaskBody struct {
	Definition        int64                      `json:"Definition"`
	RawParameter      *mpsRawSmartEraseParameter `json:"RawParameter,omitempty"`
	OverrideParameter *mpsOverrideEraseParameter `json:"OverrideParameter,omitempty"`
	OutputObjectPath  string                     `json:"OutputObjectPath"`
}

type mpsRawSmartEraseParameter struct {
	EraseType            string                     `json:"EraseType"`
	EraseSubtitleConfig  *mpsRawSubtitleEraseConfig `json:"EraseSubtitleConfig,omitempty"`
	EraseWatermarkConfig *mpsWatermarkEraseConfig   `json:"EraseWatermarkConfig,omitempty"`
	ErasePrivacyConfig   *mpsPrivacyEraseConfig     `json:"ErasePrivacyConfig,omitempty"`
	SubtitleEmbedId      *int64                     `json:"SubtitleEmbedId,omitempty"`
	UseOriginalPos       *int64                     `json:"UseOriginalPos,omitempty"`
	UseOriginalSize      *int64                     `json:"UseOriginalSize,omitempty"`
}

type mpsOverrideEraseParameter struct {
	EraseType            string                    `json:"EraseType"`
	EraseSubtitleConfig  *mpsSubtitleEraseOverride `json:"EraseSubtitleConfig,omitempty"`
	EraseWatermarkConfig *mpsWatermarkEraseConfig  `json:"EraseWatermarkConfig,omitempty"`
	ErasePrivacyConfig   *mpsPrivacyEraseConfig    `json:"ErasePrivacyConfig,omitempty"`
	SubtitleEmbedId      *int64                    `json:"SubtitleEmbedId,omitempty"`
}

type mpsRawSubtitleEraseConfig struct {
	SubtitleEraseMethod string              `json:"SubtitleEraseMethod,omitempty"`
	SubtitleModel       string              `json:"SubtitleModel,omitempty"`
	OcrSwitch           string              `json:"OcrSwitch,omitempty"`
	SubtitleLang        string              `json:"SubtitleLang,omitempty"`
	SubtitleFormat      string              `json:"SubtitleFormat,omitempty"`
	TransSwitch         string              `json:"TransSwitch,omitempty"`
	TransDstLang        string              `json:"TransDstLang,omitempty"`
	AutoAreas           []*mpsEraseArea     `json:"AutoAreas,omitempty"`
	CustomAreas         []*mpsEraseTimeArea `json:"CustomAreas,omitempty"`
	SubtitleEmbedId     *int64              `json:"SubtitleEmbedId,omitempty"`
	UseOriginalPos      *int64              `json:"UseOriginalPos,omitempty"`
	UseOriginalSize     *int64              `json:"UseOriginalSize,omitempty"`
}

type mpsSubtitleEraseOverride struct {
	SubtitleEraseMethod string              `json:"SubtitleEraseMethod,omitempty"`
	SubtitleModel       string              `json:"SubtitleModel,omitempty"`
	OcrSwitch           string              `json:"OcrSwitch,omitempty"`
	SubtitleLang        string              `json:"SubtitleLang,omitempty"`
	SubtitleFormat      string              `json:"SubtitleFormat,omitempty"`
	TransSwitch         string              `json:"TransSwitch,omitempty"`
	TransDstLang        string              `json:"TransDstLang,omitempty"`
	AutoAreas           []*mpsEraseArea     `json:"AutoAreas,omitempty"`
	CustomAreas         []*mpsEraseTimeArea `json:"CustomAreas,omitempty"`
}

type mpsWatermarkEraseConfig struct {
	WatermarkEraseMethod string              `json:"WatermarkEraseMethod,omitempty"`
	WatermarkModel       string              `json:"WatermarkModel,omitempty"`
	AutoAreas            []*mpsEraseArea     `json:"AutoAreas,omitempty"`
	CustomAreas          []*mpsEraseTimeArea `json:"CustomAreas,omitempty"`
}

type mpsPrivacyEraseConfig struct {
	PrivacyModel   string   `json:"PrivacyModel,omitempty"`
	PrivacyTargets []string `json:"PrivacyTargets,omitempty"`
}

type mpsEraseArea struct {
	LeftTopX     *float64 `json:"LeftTopX,omitempty"`
	LeftTopY     *float64 `json:"LeftTopY,omitempty"`
	RightBottomX *float64 `json:"RightBottomX,omitempty"`
	RightBottomY *float64 `json:"RightBottomY,omitempty"`
	Unit         *uint64  `json:"Unit,omitempty"`
}

type mpsEraseTimeArea struct {
	BeginMs *uint64         `json:"BeginMs"`
	EndMs   *uint64         `json:"EndMs"`
	Areas   []*mpsEraseArea `json:"Areas"`
}

func buildWireEraseAreas(regions []*mpsValidatedRegion) []*mpsEraseArea {
	if len(regions) == 0 {
		return nil
	}
	out := make([]*mpsEraseArea, 0, len(regions))
	for _, r := range regions {
		if r == nil {
			continue
		}
		unitOne := uint64(1)
		ltx, lty, rbx, rby := r.leftTopX, r.leftTopY, r.rightBottomX, r.rightBottomY
		out = append(out, &mpsEraseArea{
			LeftTopX:     &ltx,
			LeftTopY:     &lty,
			RightBottomX: &rbx,
			RightBottomY: &rby,
			Unit:         &unitOne,
		})
	}
	return out
}

func buildWireCustomTimeAreas(segments []*mpsValidatedTimeArea) []*mpsEraseTimeArea {
	if len(segments) == 0 {
		return nil
	}
	out := make([]*mpsEraseTimeArea, 0, len(segments))
	for _, seg := range segments {
		if seg == nil {
			continue
		}
		b, e := seg.beginMs, seg.endMs
		out = append(out, &mpsEraseTimeArea{
			BeginMs: &b,
			EndMs:   &e,
			Areas:   buildWireEraseAreas(seg.areas),
		})
	}
	return out
}

func buildSmartEraseTaskBody(se *mpsSmartErasePlan, outputPath string) *mpsSmartEraseTaskBody {
	if se == nil {
		return &mpsSmartEraseTaskBody{
			Definition:       ratio_setting.MPSSubtitleErasePresetID,
			OutputObjectPath: outputPath,
		}
	}
	switch se.eraseType {
	case "watermark":
		smart := &mpsSmartEraseTaskBody{
			Definition:       ratio_setting.MPSWatermarkErasePresetID,
			OutputObjectPath: outputPath,
		}
		// MPS system preset 201 defaults to WatermarkEraseMethod="auto", WatermarkModel="advanced".
		if se.eraseMethod != "auto" || se.watermarkModel != ratio_setting.DefaultMPSWatermarkModel || len(se.autoAreas) > 0 || len(se.customAreas) > 0 {
			smart.OverrideParameter = &mpsOverrideEraseParameter{
				EraseType: "watermark",
				EraseWatermarkConfig: &mpsWatermarkEraseConfig{
					WatermarkEraseMethod: se.eraseMethod,
					WatermarkModel:       se.watermarkModel,
					AutoAreas:            buildWireEraseAreas(se.autoAreas),
					CustomAreas:          buildWireCustomTimeAreas(se.customAreas),
				},
			}
		}
		return smart

	case "privacy":
		return &mpsSmartEraseTaskBody{
			Definition:       ratio_setting.MPSPrivacyBlurFacePresetID,
			OutputObjectPath: outputPath,
			OverrideParameter: &mpsOverrideEraseParameter{
				EraseType: "privacy",
				ErasePrivacyConfig: &mpsPrivacyEraseConfig{
					PrivacyModel:   se.privacyModel,
					PrivacyTargets: append([]string(nil), se.privacyTargets...),
				},
			},
		}

	default:
		if se.subtitleModel == "mega" {
			return &mpsSmartEraseTaskBody{
				Definition:       ratio_setting.MPSSubtitleEraseMegaPresetID,
				OutputObjectPath: outputPath,
			}
		}
		ocrSwitch := "OFF"
		if se.ocrExtract {
			ocrSwitch = "ON"
		}
		transSwitch := "OFF"
		if se.translate {
			transSwitch = "ON"
		}
		autoWire := buildWireEraseAreas(se.autoAreas)
		customWire := buildWireCustomTimeAreas(se.customAreas)

		if se.useOriginalPos != nil || se.useOriginalSize != nil {
			var embedInt64 *int64
			if se.subtitleEmbedID != nil {
				i := *se.subtitleEmbedID
				embedInt64 = &i
			}
			return &mpsSmartEraseTaskBody{
				Definition:       0,
				OutputObjectPath: outputPath,
				RawParameter: &mpsRawSmartEraseParameter{
					EraseType:       "subtitle",
					SubtitleEmbedId: embedInt64,
					UseOriginalPos:  se.useOriginalPos,
					UseOriginalSize: se.useOriginalSize,
					EraseSubtitleConfig: &mpsRawSubtitleEraseConfig{
						SubtitleEraseMethod: se.eraseMethod,
						SubtitleModel:       se.subtitleModel,
						OcrSwitch:           ocrSwitch,
						SubtitleLang:        se.subtitleLang,
						SubtitleFormat:      se.subtitleFormat,
						TransSwitch:         transSwitch,
						TransDstLang:        se.translateDstLang,
						AutoAreas:           autoWire,
						CustomAreas:         customWire,
						SubtitleEmbedId:     embedInt64,
						UseOriginalPos:      se.useOriginalPos,
						UseOriginalSize:     se.useOriginalSize,
					},
				},
			}
		}

		smart := &mpsSmartEraseTaskBody{
			Definition:       ratio_setting.MPSSubtitleErasePresetID,
			OutputObjectPath: outputPath,
		}
		needsOverride := se.eraseMethod != "auto" || se.subtitleModel != "standard" ||
			se.ocrExtract || se.translate || len(autoWire) > 0 || len(customWire) > 0 || se.subtitleEmbedID != nil
		if needsOverride {
			var embedInt64 *int64
			if se.subtitleEmbedID != nil {
				i := *se.subtitleEmbedID
				embedInt64 = &i
			}
			smart.OverrideParameter = &mpsOverrideEraseParameter{
				EraseType:       "subtitle",
				SubtitleEmbedId: embedInt64,
				EraseSubtitleConfig: &mpsSubtitleEraseOverride{
					SubtitleEraseMethod: se.eraseMethod,
					SubtitleModel:       se.subtitleModel,
					OcrSwitch:           ocrSwitch,
					SubtitleLang:        se.subtitleLang,
					SubtitleFormat:      se.subtitleFormat,
					TransSwitch:         transSwitch,
					TransDstLang:        se.translateDstLang,
					AutoAreas:           autoWire,
					CustomAreas:         customWire,
				},
			}
		}
		return smart
	}
}
