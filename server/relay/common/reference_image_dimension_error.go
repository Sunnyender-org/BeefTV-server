package common

import (
	"strconv"
	"strings"

	appcommon "github.com/QuantumNous/new-api/common"
)

type upstreamErrorCandidate struct {
	Text          string
	LocIsImage    bool
	LocIsExcluded bool
	LocField      string
	LocSlot       int
	LocFromArray  bool
}

// ReferenceImageDimensionError describes a parsed upstream reference-image
// dimension/aspect rejection.
type ReferenceImageDimensionError struct {
	Bounds          ReferenceImageBounds
	Message         string
	SlotOrdinal     int
	HasImageContext bool
	SlotFromArray   bool
	SlotArrayField  string
}

func classifyFastAPILoc(rawLoc any) (isImage, isExcluded bool, field string, slot int, fromArray bool) {
	items, ok := rawLoc.([]any)
	if !ok || len(items) == 0 {
		return false, false, "", 0, false
	}
	tokens := make([]string, 0, len(items))
	for _, seg := range items {
		switch v := seg.(type) {
		case string:
			tokens = append(tokens, strings.ToLower(strings.TrimSpace(v)))
		case float64:
			if v >= 0 && v == float64(int(v)) {
				tokens = append(tokens, strconv.Itoa(int(v)))
			}
		}
	}
	for i, tok := range tokens {
		switch {
		case strings.Contains(tok, "video") || strings.Contains(tok, "audio") ||
			strings.Contains(tok, "output") || strings.Contains(tok, "generated") ||
			strings.Contains(tok, "duration") || strings.Contains(tok, "fps") ||
			strings.Contains(tok, "cover") || strings.Contains(tok, "thumbnail") ||
			strings.Contains(tok, "mask"):
			return false, true, "", 0, false
		case tok == "reference_image_urls" || tok == "reference_images" || tok == "image_urls" || tok == "images":
			isImage = true
			if i+1 < len(tokens) {
				if idx, err := strconv.Atoi(tokens[i+1]); err == nil && idx >= 0 {
					field = tok
					slot = idx + 1
					fromArray = true
				}
			}
		case tok == "frame_images" || tok == "image_list" || tok == "image_with_roles" || tok == "images_list" ||
			tok == "image_url" || tok == "image" || tok == "first_frame_url" || tok == "last_frame_url" ||
			tok == "first_frame" || tok == "last_frame" || tok == "middle_image_url" || tok == "input_reference":
			isImage = true
		}
	}
	if !isImage {
		for _, tok := range tokens {
			if tok == "resolution" || tok == "size" || tok == "aspect_ratio" || tok == "width" || tok == "height" {
				return false, true, "", 0, false
			}
		}
	}
	return isImage, false, field, slot, fromArray
}

func unwrapUpstreamErrorEnvelope(raw string) (primaryMsg, envelopeCode string, candidates []upstreamErrorCandidate) {
	msg := strings.TrimSpace(raw)
	if msg == "" {
		return "", "", nil
	}
	if !strings.HasPrefix(msg, "{") {
		return msg, "", []upstreamErrorCandidate{{Text: msg}}
	}
	var envelope struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			MessageZH string `json:"message_zh"`
		} `json:"error"`
		BaseResp struct {
			StatusMsg string `json:"status_msg"`
		} `json:"base_resp"`
		Response struct {
			Error struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
		Code    string `json:"code"`
		Message string `json:"message"`
		Detail  any    `json:"detail"`
	}
	if appcommon.UnmarshalJsonStr(msg, &envelope) != nil {
		return msg, "", []upstreamErrorCandidate{{Text: msg}}
	}
	for _, c := range []string{envelope.Error.Code, envelope.Code, envelope.Response.Error.Code} {
		if trimmed := strings.TrimSpace(c); trimmed != "" {
			envelopeCode = trimmed
			break
		}
	}
	var detailStr string
	switch d := envelope.Detail.(type) {
	case string:
		detailStr = strings.TrimSpace(d)
	case []any:
		for _, item := range d {
			if m, ok := item.(map[string]any); ok {
				if s, _ := m["msg"].(string); strings.TrimSpace(s) != "" {
					isImg, isExcl, field, slot, fromArr := classifyFastAPILoc(m["loc"])
					candidates = append(candidates, upstreamErrorCandidate{
						Text:          strings.TrimSpace(s),
						LocIsImage:    isImg,
						LocIsExcluded: isExcl,
						LocField:      field,
						LocSlot:       slot,
						LocFromArray:  fromArr,
					})
				}
			} else if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				candidates = append(candidates, upstreamErrorCandidate{Text: strings.TrimSpace(s)})
			}
		}
	}
	for _, field := range []string{
		envelope.Error.Message,
		envelope.Error.MessageZH,
		envelope.Message,
		detailStr,
		envelope.BaseResp.StatusMsg,
		envelope.Response.Error.Message,
	} {
		if trimmed := strings.TrimSpace(field); trimmed != "" {
			if primaryMsg == "" {
				primaryMsg = trimmed
			}
			candidates = append(candidates, upstreamErrorCandidate{Text: trimmed})
		}
	}
	if primaryMsg == "" {
		if len(candidates) > 0 {
			primaryMsg = candidates[0].Text
		} else {
			primaryMsg = msg
		}
	}
	if len(candidates) == 0 {
		candidates = []upstreamErrorCandidate{{Text: msg}}
	}
	return primaryMsg, envelopeCode, candidates
}

func isNonRefImageMediaText(msg string) bool {
	lowerMsg := strings.ToLower(msg)
	return strings.Contains(lowerMsg, "video") || strings.Contains(lowerMsg, "audio") ||
		strings.Contains(lowerMsg, "output") || strings.Contains(lowerMsg, "generated") ||
		strings.Contains(msg, "视频") || strings.Contains(msg, "音频") || strings.Contains(msg, "输出")
}

func isReferenceImageDimensionText(msg string) bool {
	if isNonRefImageMediaText(msg) {
		return false
	}
	lowerMsg := strings.ToLower(msg)
	return strings.Contains(msg, "参考图") ||
		((strings.Contains(lowerMsg, "image") || strings.Contains(msg, "图片")) &&
			(strings.Contains(lowerMsg, "validat") || strings.Contains(lowerMsg, "reference") || strings.Contains(lowerMsg, "input") || strings.Contains(msg, "参考") || strings.Contains(msg, "素材")))
}

func hasExplicitImageCue(msg string) bool {
	if isNonRefImageMediaText(msg) {
		return false
	}
	lowerMsg := strings.ToLower(msg)
	return strings.Contains(msg, "参考图") || strings.Contains(lowerMsg, "image") || strings.Contains(msg, "图片")
}

func hasGenericReferenceMediaCue(msg string) bool {
	if isNonRefImageMediaText(msg) {
		return false
	}
	lowerMsg := strings.ToLower(msg)
	return strings.Contains(msg, "素材") || strings.Contains(msg, "参考") ||
		strings.Contains(lowerMsg, "reference") || strings.Contains(lowerMsg, "input media")
}

func parseDimensionBounds(msg string, allowMaxResolution bool) (ReferenceImageBounds, bool) {
	var bounds ReferenceImageBounds
	matched := false
	if allowMaxResolution {
		if m := refMaxResolutionPattern.FindStringSubmatch(msg); m != nil {
			w, errW := strconv.Atoi(m[1])
			h, errH := strconv.Atoi(m[2])
			if errW == nil && errH == nil && w > 0 && h > 0 {
				bounds.MaxWidth, bounds.MaxHeight = w, h
				matched = true
			}
		}
	}
	for _, m := range refDimensionRangePattern.FindAllStringSubmatch(msg, -1) {
		lo, errLo := strconv.Atoi(m[2])
		hi, errHi := strconv.Atoi(m[3])
		if errLo == nil && errHi == nil && lo > 0 && hi >= lo {
			if strings.EqualFold(m[1], "width") {
				bounds.MinWidth, bounds.MaxWidth = lo, hi
			} else {
				bounds.MinHeight, bounds.MaxHeight = lo, hi
			}
			matched = true
		}
	}
	for _, m := range refDimensionSingleBoundPattern.FindAllStringSubmatch(msg, -1) {
		v, errV := strconv.Atoi(m[3])
		if errV == nil && v > 0 {
			isWidth := strings.EqualFold(m[1], "width")
			isMin := strings.EqualFold(m[2], "least")
			switch {
			case isWidth && isMin:
				bounds.MinWidth = v
			case isWidth && !isMin:
				bounds.MaxWidth = v
			case !isWidth && isMin:
				bounds.MinHeight = v
			default:
				bounds.MaxHeight = v
			}
			matched = true
		}
	}
	if m := refAspectRatioRangePattern.FindStringSubmatch(msg); m != nil {
		lo, errLo := strconv.ParseFloat(m[1], 64)
		hi, errHi := strconv.ParseFloat(m[2], 64)
		if errLo == nil && errHi == nil && lo > 0 && hi >= lo {
			bounds.MinAspect, bounds.MaxAspect = lo, hi
			matched = true
		}
	}
	if m := refAspectSingleBoundPattern.FindStringSubmatch(msg); m != nil {
		v, errV := strconv.ParseFloat(m[2], 64)
		if errV == nil && v > 0 {
			if strings.EqualFold(m[1], "least") {
				bounds.MinAspect = v
			} else {
				bounds.MaxAspect = v
			}
			matched = true
		}
	}
	return bounds, matched
}

// ParseReferenceImageDimensionError inspects all upstream error envelope
// candidates (including FastAPI detail[].loc) for a reference-image dimension
// or aspect-ratio rejection. Every pattern requires either an image field loc,
// an explicit image slot/cue, or a generic reference-media cue (e.g. "素材").
func ParseReferenceImageDimensionError(raw string) (ReferenceImageDimensionError, bool) {
	_, _, candidates := unwrapUpstreamErrorEnvelope(raw)
	for _, cand := range candidates {
		if cand.LocIsExcluded {
			continue
		}
		text := strings.TrimSpace(cand.Text)
		if text == "" {
			continue
		}
		textSlot := 0
		if m := refSlotPrefixPattern.FindStringSubmatch(text); m != nil {
			if !strings.EqualFold(m[1], "image") {
				continue
			}
			textSlot, _ = strconv.Atoi(m[2])
			text = strings.TrimSpace(text[len(m[0]):])
		} else if m := refAnchoredSlotLabelPattern.FindStringSubmatch(text); m != nil {
			if m[1] != "" {
				textSlot, _ = strconv.Atoi(m[1])
			} else if m[2] != "" {
				textSlot, _ = strconv.Atoi(m[2])
			}
		}
		if !cand.LocIsImage && textSlot == 0 && isNonRefImageMediaText(text) {
			continue
		}
		hasImgCtx := cand.LocIsImage || textSlot > 0 || hasExplicitImageCue(text)
		hasGenericRef := hasGenericReferenceMediaCue(text)
		if !hasImgCtx && !hasGenericRef {
			continue
		}
		bounds, ok := parseDimensionBounds(text, true)
		if !ok {
			continue
		}
		slotOrdinal, slotFromArray, slotArrayField := textSlot, false, ""
		if textSlot > 0 && cand.LocSlot > 0 && textSlot != cand.LocSlot {
			// Disagreeing prose ordinal and machine-readable loc index: defer to reactive probing.
			slotOrdinal = 0
		} else if slotOrdinal == 0 && cand.LocSlot > 0 {
			slotOrdinal, slotFromArray, slotArrayField = cand.LocSlot, cand.LocFromArray, cand.LocField
		}
		return ReferenceImageDimensionError{
			Bounds:          bounds,
			Message:         text,
			SlotOrdinal:     slotOrdinal,
			HasImageContext: hasImgCtx,
			SlotFromArray:   slotFromArray,
			SlotArrayField:  slotArrayField,
		}, true
	}
	return ReferenceImageDimensionError{}, false
}
