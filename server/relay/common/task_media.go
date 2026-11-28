package common

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	core "github.com/QuantumNous/new-api/common"
)

var firstFrameKeys = []string{
	"image", "image_url", "imageUrl", "input_image", "input_reference",
	"first_frame", "first_frame_url", "first_frame_image",
	"firstFrame", "firstFrameUrl", "firstFrameImage", "firstImageUrl",
}

var lastFrameKeys = []string{
	"last_frame", "last_frame_url", "last_frame_image", "image_tail",
	"lastFrame", "lastFrameUrl", "lastFrameImage", "lastImageUrl",
	"end_image", "end_image_url", "endImageUrl",
}

var referenceImageKeys = []string{
	"reference_images", "reference_image_urls", "input_references",
}

var imageArrayKeys = []string{
	"images", "image_urls",
}

var roleArrayKeys = []string{
	"frame_images", "image_list", "image_with_roles",
}

func mediaURLsFromAny(value any) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	switch typed := value.(type) {
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			url, err := mediaURLFromAny(item)
			if err != nil {
				return nil, err
			}
			if url != "" {
				out = append(out, url)
			}
		}
		return out, nil
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			url, err := normalizeMediaURL(item)
			if err != nil {
				return nil, err
			}
			if url != "" {
				out = append(out, url)
			}
		}
		return out, nil
	default:
		url, err := mediaURLFromAny(value)
		if err != nil || url == "" {
			return nil, err
		}
		return []string{url}, nil
	}
}

func mediaURLFromAny(value any) (string, error) {
	switch typed := value.(type) {
	case nil:
		return "", nil
	case string:
		return normalizeMediaURL(typed)
	case map[string]any:
		return mediaURLFromObject(typed)
	default:
		return "", fmt.Errorf("image must be a URL string or object")
	}
}

func mediaURLFromObject(obj map[string]any) (string, error) {
	if obj == nil {
		return "", nil
	}
	if hasUnsupportedLocalMedia(obj) {
		return "", unsupportedMediaErr()
	}
	if url := firstString(obj, "url", "src", "href", "uri", "dataUrl", "data_url", "inputImage"); url != "" {
		return normalizeMediaURL(url)
	}
	if nested := firstPresentValue(obj, "image_url", "image"); nested != nil {
		switch image := nested.(type) {
		case string:
			if url, err := normalizeMediaURL(image); err != nil || url != "" {
				return url, err
			}
		case map[string]any:
			if hasUnsupportedLocalMedia(image) {
				return "", unsupportedMediaErr()
			}
			if url := firstString(image, "url", "src", "href", "uri"); url != "" {
				return normalizeMediaURL(url)
			}
		}
	}
	if data := firstString(obj, "data", "b64_json"); data != "" {
		if strings.HasPrefix(data, "data:") {
			return data, nil
		}
		mime := firstString(obj, "mime", "media_type", "mime_type", "mimeType")
		if mime == "" {
			mime = "image/png"
		}
		return "data:" + mime + ";base64," + data, nil
	}
	return "", fmt.Errorf("image object has no URL")
}

func firstPresentValue(obj map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := obj[key]; ok && value != nil {
			return value
		}
	}
	return nil
}

func normalizeMediaURL(value string) (string, error) {
	url := strings.TrimSpace(value)
	if url == "" {
		return "", nil
	}
	if isUnfetchableMedia(url) {
		return "", unsupportedMediaErr()
	}
	return url, nil
}

func unsupportedMediaErr() error {
	return fmt.Errorf("image file_id, filename, local path, blob, and asset URLs are not supported; send a public URL or data URI")
}

func isUnfetchableMedia(url string) bool {
	lower := strings.ToLower(url)
	if strings.HasPrefix(lower, "blob:") || strings.HasPrefix(lower, "asset://") || strings.HasPrefix(lower, "file:") {
		return true
	}
	for _, prefix := range []string{"/Users/", "/home/", "/tmp/", "~/", "./", "../"} {
		if strings.HasPrefix(url, prefix) {
			return true
		}
	}
	if len(url) >= 3 && unicode.IsLetter(rune(url[0])) && url[1] == ':' && (url[2] == '\\' || url[2] == '/') {
		return true
	}
	return false
}

func hasUnsupportedLocalMedia(obj map[string]any) bool {
	for _, key := range []string{"file_id", "filename", "file", "path", "upload_file_id"} {
		if firstString(obj, key) != "" {
			return true
		}
	}
	return false
}

func firstString(obj map[string]any, keys ...string) string {
	for _, key := range keys {
		switch typed := obj[key].(type) {
		case string:
			if url := strings.TrimSpace(typed); url != "" {
				return url
			}
		}
	}
	return ""
}

func firstMediaURL(raw map[string]any, keys ...string) (string, error) {
	if raw == nil {
		return "", nil
	}
	for _, key := range keys {
		if value, ok := raw[key]; ok && value != nil {
			url, err := mediaURLFromAny(value)
			if err != nil || url != "" {
				return url, err
			}
		}
	}
	return "", nil
}

func flexibleScalarString(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	switch core.GetJsonType(raw) {
	case "string":
		var value string
		if err := core.Unmarshal(raw, &value); err != nil {
			return "", err
		}
		return strings.TrimSpace(value), nil
	case "number":
		var number json.Number
		if err := core.Unmarshal(raw, &number); err != nil {
			return "", err
		}
		return number.String(), nil
	default:
		return "", fmt.Errorf("must be a string or number")
	}
}

func flexibleSizeString(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if core.GetJsonType(raw) != "object" {
		return flexibleScalarString(raw)
	}
	var obj map[string]any
	if err := core.Unmarshal(raw, &obj); err != nil {
		return "", err
	}
	width := numericString(obj["width"])
	if width == "" {
		width = numericString(obj["w"])
	}
	height := numericString(obj["height"])
	if height == "" {
		height = numericString(obj["h"])
	}
	if width == "" || height == "" {
		return "", fmt.Errorf("size object requires width and height")
	}
	return width + "x" + height, nil
}

func numericString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return typed.String()
	case float64:
		if typed == float64(int64(typed)) {
			return fmt.Sprintf("%d", int64(typed))
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return ""
	}
}

func roleImageItem(url, role string) map[string]any {
	item := imageItem(url)
	if role != "" {
		item["role"] = role
	}
	return item
}

func collectLegacySeedanceItems(raw map[string]any) ([]map[string]any, string, []string, error) {
	first, last, images, refs, err := collectRoleMedia(raw)
	if err != nil {
		return nil, "", nil, err
	}
	return synthesizeTaskContent(first, last, images, refs)
}

func collectRoleMedia(raw map[string]any) (first, last string, images, refs []string, err error) {
	if first, err = firstMediaURL(raw, firstFrameKeys...); err != nil {
		return "", "", nil, nil, err
	}
	if last, err = firstMediaURL(raw, lastFrameKeys...); err != nil {
		return "", "", nil, nil, err
	}
	for _, key := range referenceImageKeys {
		part, err := mediaURLsFromAny(raw[key])
		if err != nil {
			return "", "", nil, nil, err
		}
		refs = append(refs, part...)
	}
	for _, key := range imageArrayKeys {
		part, err := mediaURLsFromAny(raw[key])
		if err != nil {
			return "", "", nil, nil, err
		}
		images = append(images, part...)
	}
	if list, err := mediaURLsFromAny(raw["images_list"]); err != nil {
		return "", "", nil, nil, err
	} else {
		first, last = fillPair(first, last, list)
	}
	promptFirst, promptLast, promptRefs, err := framesFromPromptImage(raw["prompt_image"])
	if err != nil {
		return "", "", nil, nil, err
	}
	first = firstNonEmpty(first, promptFirst)
	last = firstNonEmpty(last, promptLast)
	refs = append(refs, promptRefs...)
	for _, key := range roleArrayKeys {
		roleFirst, roleLast, roleRefs, unlabeled, err := framesFromRoleArray(raw[key])
		if err != nil {
			return "", "", nil, nil, err
		}
		first = firstNonEmpty(first, roleFirst)
		last = firstNonEmpty(last, roleLast)
		refs = append(refs, roleRefs...)
		images = append(images, unlabeled...)
	}
	return first, last, images, refs, nil
}

func fillPair(first, last string, list []string) (string, string) {
	if len(list) == 0 {
		return first, last
	}
	if first == "" {
		first = list[0]
	}
	if len(list) >= 2 && last == "" {
		last = list[1]
	}
	return first, last
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func framesFromPromptImage(value any) (first, last string, refs []string, err error) {
	if value == nil {
		return "", "", nil, nil
	}
	switch typed := value.(type) {
	case string:
		url, err := normalizeMediaURL(typed)
		return url, "", nil, err
	case []any:
		first, last, refs, unlabeled, err := framesFromRoleArray(typed)
		if err != nil {
			return "", "", nil, err
		}
		if first == "" && last == "" && len(refs) == 0 && len(unlabeled) == 1 {
			return unlabeled[0], "", nil, nil
		}
		return first, last, append(refs, unlabeled...), nil
	case map[string]any:
		url, err := mediaURLFromObject(typed)
		if err != nil {
			return "", "", nil, err
		}
		switch frameRole(typed) {
		case "last_frame":
			return "", url, nil, nil
		case "reference_image":
			if url != "" {
				return "", "", []string{url}, nil
			}
		default:
			return url, "", nil, nil
		}
	}
	return "", "", nil, fmt.Errorf("image must be a URL string or object")
}

func framesFromRoleArray(value any) (first, last string, refs, unlabeled []string, err error) {
	items, ok := value.([]any)
	if !ok || len(items) == 0 {
		return "", "", nil, nil, nil
	}
	for _, item := range items {
		url, err := mediaURLFromAny(item)
		if err != nil {
			return "", "", nil, nil, err
		}
		if url == "" {
			continue
		}
		obj, _ := item.(map[string]any)
		switch frameRole(obj) {
		case "first_frame":
			if first == "" {
				first = url
			}
		case "last_frame":
			if last == "" {
				last = url
			}
		case "reference_image":
			refs = append(refs, url)
		default:
			unlabeled = append(unlabeled, url)
		}
	}
	return first, last, refs, unlabeled, nil
}

func frameRole(obj map[string]any) string {
	if obj == nil {
		return ""
	}
	for _, key := range []string{"role", "frame_type", "position", "frame"} {
		if role := normalizeFrameRole(firstString(obj, key)); role != "" {
			return role
		}
	}
	if typed := firstString(obj, "type"); typed != "" && typed != "image_url" && typed != "image" {
		return normalizeFrameRole(typed)
	}
	return ""
}

func normalizeFrameRole(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "first", "first_frame", "start", "start_frame", "start_image":
		return "first_frame"
	case "last", "last_frame", "end", "end_frame", "end_image":
		return "last_frame"
	case "reference", "reference_image":
		return "reference_image"
	default:
		return ""
	}
}

func synthesizeTaskContent(first, last string, images, refs []string) ([]map[string]any, string, []string, error) {
	extra := images
	if last != "" && first == "" && len(extra) > 0 {
		first = extra[0]
		extra = extra[1:]
	}
	if last != "" {
		if first == "" {
			return nil, "", nil, fmt.Errorf("last_frame requires a first frame image")
		}
		items := []map[string]any{
			roleImageItem(first, "first_frame"),
			roleImageItem(last, "last_frame"),
		}
		for _, url := range refs {
			items = append(items, roleImageItem(url, "reference_image"))
		}
		for _, url := range extra {
			items = append(items, roleImageItem(url, "reference_image"))
		}
		return items, first, []string{first, last}, nil
	}
	if len(refs) > 0 {
		items := make([]map[string]any, 0, len(refs)+len(extra)+1)
		urls := make([]string, 0, len(refs)+len(extra)+1)
		if first != "" {
			items = append(items, roleImageItem(first, "reference_image"))
			urls = append(urls, first)
		}
		for _, url := range refs {
			items = append(items, roleImageItem(url, "reference_image"))
			urls = append(urls, url)
		}
		for _, url := range extra {
			items = append(items, roleImageItem(url, "reference_image"))
			urls = append(urls, url)
		}
		if first == "" {
			first = urls[0]
		}
		return items, first, urls, nil
	}
	if len(images) > 0 {
		items := make([]map[string]any, 0, len(images))
		for _, url := range images {
			items = append(items, imageItem(url))
		}
		if first == "" {
			first = images[0]
		}
		return items, first, images, nil
	}
	if first != "" {
		return []map[string]any{imageItem(first)}, first, []string{first}, nil
	}
	return nil, "", nil, nil
}

func contentKeyPresent(raw json.RawMessage) bool {
	return len(bytes.TrimSpace(raw)) > 0
}

func (t *TaskSubmitReq) adoptFlexibleMedia(raw map[string]any) error {
	if raw == nil {
		return nil
	}
	first, last, images, refs, err := collectRoleMedia(raw)
	if err != nil {
		return err
	}
	if inputRef, err := firstMediaURL(raw, "input_reference"); err != nil {
		return err
	} else if inputRef != "" {
		t.InputReference = inputRef
	}
	items, image, imageList, err := synthesizeTaskContent(first, last, images, refs)
	if err != nil {
		return err
	}
	if image != "" {
		t.Image = image
	}
	if len(imageList) > 0 {
		t.Images = imageList
	} else if t.Image != "" && len(t.Images) == 0 && !contentKeyPresent(t.Content) && last == "" && len(refs) == 0 {
		t.Images = []string{t.Image}
	}
	if first != "" || last != "" {
		if t.Metadata == nil {
			t.Metadata = map[string]interface{}{}
		}
	}
	if first != "" {
		if _, exists := t.Metadata["first_frame_image"]; !exists {
			t.Metadata["first_frame_image"] = first
		}
	}
	if last != "" {
		if _, exists := t.Metadata["image_tail"]; !exists {
			t.Metadata["image_tail"] = last
		}
		if _, exists := t.Metadata["last_frame_url"]; !exists {
			t.Metadata["last_frame_url"] = last
		}
		if _, exists := t.Metadata["last_frame_image"]; !exists {
			t.Metadata["last_frame_image"] = last
		}
	}
	if contentKeyPresent(t.Content) || len(items) == 0 {
		return nil
	}
	if last == "" && len(refs) == 0 {
		return nil
	}
	encoded, err := core.Marshal(items)
	if err != nil {
		return err
	}
	t.Content = encoded
	return nil
}

// OrderedVideoReferenceImages extracts ordered image inputs from a video task
// request using the canonical ParseVideoContent and collectRoleMedia/synthesizeTaskContent
// rules, preserving frame roles and 1-based slot ordering without mutating raw.
func OrderedVideoReferenceImages(raw map[string]any) []VideoContentItem {
	if len(raw) == 0 {
		return nil
	}
	if items, present, err := ParseVideoContent(raw); present && err == nil {
		images := make([]VideoContentItem, 0, len(items))
		for _, item := range items {
			if item.Kind == "image_url" && strings.TrimSpace(item.URL) != "" {
				images = append(images, item)
			}
		}
		// Canonical content presence (including content:[] or content:null)
		// replaces legacy image/reference fields, matching Seedance semantics.
		return images
	}
	meta, _ := raw["metadata"].(map[string]any)
	first, last, images, refs, err := collectRoleMedia(raw)
	if err != nil {
		return nil
	}
	if len(meta) > 0 {
		metaFirst, metaLast, metaImages, metaRefs, metaErr := collectRoleMedia(meta)
		if metaErr == nil {
			first = firstNonEmpty(first, metaFirst)
			last = firstNonEmpty(last, metaLast)
			if len(images) == 0 {
				images = append(images, metaImages...)
			}
			if len(refs) == 0 {
				refs = append(refs, metaRefs...)
			}
		}
	}
	for _, container := range []map[string]any{raw, meta} {
		if conds, ok := container["reference_conditions"].([]any); ok {
			for _, entry := range conds {
				item, ok := entry.(map[string]any)
				if !ok || item["type"] != "image" {
					continue
				}
				if u, uErr := mediaURLFromAny(item["url"]); uErr == nil && u != "" {
					refs = append(refs, u)
				}
			}
		}
	}
	middle := ""
	for _, container := range []map[string]any{raw, meta} {
		if len(container) == 0 {
			continue
		}
		if u, uErr := firstMediaURL(container, "middle_image_url"); uErr == nil && u != "" {
			middle = u
			break
		}
	}
	var out []VideoContentItem
	if items, _, _, synthErr := synthesizeTaskContent(first, last, images, refs); synthErr == nil && len(items) > 0 {
		middleInserted := false
		for _, item := range items {
			if item["type"] != "image_url" {
				continue
			}
			u, _ := mediaURLFromAny(item["image_url"])
			if u == "" {
				continue
			}
			role, _ := item["role"].(string)
			if middle != "" && !middleInserted && role != "first_frame" && role != "last_frame" {
				out = append(out, VideoContentItem{Kind: "image_url", Role: "middle_frame", URL: middle})
				middleInserted = true
			}
			out = append(out, VideoContentItem{Kind: "image_url", Role: role, URL: u})
		}
		if middle != "" && !middleInserted {
			out = append(out, VideoContentItem{Kind: "image_url", Role: "middle_frame", URL: middle})
		}
	} else {
		if last != "" && first == "" {
			out = append(out, VideoContentItem{Kind: "image_url", Role: "last_frame", URL: last})
		}
		if middle != "" {
			out = append(out, VideoContentItem{Kind: "image_url", Role: "middle_frame", URL: middle})
		}
		if last != "" && first == "" {
			for _, u := range refs {
				out = append(out, VideoContentItem{Kind: "image_url", Role: "reference_image", URL: u})
			}
		}
	}
	return out
}

// OrderedSeedanceReferenceImages extracts ordered image inputs for Seedance
// using ParseSeedanceEffective, guaranteeing 1-to-1 parity with seedanceContentItems
// so ignored metadata fields are never validated or misattributed.
func OrderedSeedanceReferenceImages(raw map[string]any) []VideoContentItem {
	eff, err := ParseSeedanceEffective(raw)
	if err != nil {
		return nil
	}
	var out []VideoContentItem
	for _, item := range eff.Items {
		if kind, _ := item["type"].(string); kind != "image_url" {
			continue
		}
		media, _ := item["image_url"].(map[string]any)
		u := ""
		if media != nil {
			u, _ = media["url"].(string)
		}
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		role, _ := item["role"].(string)
		out = append(out, VideoContentItem{Kind: "image_url", Role: role, URL: u})
	}
	return out
}
