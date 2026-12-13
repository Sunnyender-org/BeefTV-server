package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
)

const (
	VoicePreviewFamilySeedAudio     = "seed-audio"
	VoicePreviewFamilyMinimaxSpeech = "minimax-speech"
	VoicePreviewFamilyQwen3TTS      = "qwen3-tts"

	voicePreviewObjectPrefix = "static/voice-previews/v1/"
	voicePreviewPathPrefix   = "/audio/voice-previews/"
	voicePreviewSignTTL      = 15 * time.Minute
	defaultVoicePreviewBase  = constant.BeefTVCNOrigin + "/v1"
)

var ErrVoicePreviewNotFound = errors.New("voice preview not found")

// cosStaticCDNSigner preserves a standalone COS CDN signer if configured
// without a COS bucket (CDN-only mode).
var cosStaticCDNSigner *cosCDNSigner

// voicePreviewSignOverride is a test-only hook to substitute COS signing.
var voicePreviewSignOverride func(ctx context.Context, objectKey string, ttl time.Duration) (string, error)

// SetVoicePreviewSignerForTest installs a temporary voice preview signer and
// returns a restore function.
func SetVoicePreviewSignerForTest(fn func(ctx context.Context, objectKey string, ttl time.Duration) (string, error)) func() {
	prev := voicePreviewSignOverride
	voicePreviewSignOverride = fn
	return func() {
		voicePreviewSignOverride = prev
	}
}

func voicePreviewCatalogOptions(family string) []mediaLabeledOption {
	switch strings.ToLower(strings.TrimSpace(family)) {
	case VoicePreviewFamilySeedAudio:
		return seedAudio10VoiceOptions
	case VoicePreviewFamilyMinimaxSpeech:
		return minimaxSpeechVoiceOptions
	case VoicePreviewFamilyQwen3TTS:
		return qwen3TTSVoiceOptions
	default:
		return nil
	}
}

func isAllowedStaticVoicePreviewObjectKey(key string) bool {
	if !strings.HasPrefix(key, voicePreviewObjectPrefix) || !strings.HasSuffix(key, ".mp3") {
		return false
	}
	rest := strings.TrimPrefix(key, voicePreviewObjectPrefix)
	if strings.Contains(rest, "..") || strings.Contains(rest, "\\") {
		return false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		return false
	}
	canonical, ok := VoicePreviewObjectKey(parts[0], parts[1])
	return ok && canonical == key
}

// VoicePreviewObjectKey resolves an allowlisted (family, voiceOrFilename) pair
// to its permanent COS object key. Dynamic modes like "auto" are excluded so
// clients never advertise or request fake previews.
func VoicePreviewObjectKey(family, voiceOrFilename string) (string, bool) {
	cleanFamily := strings.ToLower(strings.TrimSpace(family))
	options := voicePreviewCatalogOptions(cleanFamily)
	if len(options) == 0 {
		return "", false
	}
	voice := strings.TrimSpace(voiceOrFilename)
	voice = strings.TrimSuffix(voice, ".mp3")
	if voice == "" || strings.EqualFold(voice, "auto") || strings.ContainsAny(voice, "/\\.") {
		return "", false
	}
	for _, opt := range options {
		if opt.Value == voice {
			return voicePreviewObjectPrefix + cleanFamily + "/" + voice + ".mp3", true
		}
	}
	return "", false
}

func formatLoopbackVoicePreviewBase(rawHost string) (string, bool) {
	trimmed := strings.TrimSpace(rawHost)
	if trimmed == "" || strings.ContainsAny(trimmed, "/\\?#@ ") {
		return "", false
	}
	host := trimmed
	port := ""
	if h, p, err := net.SplitHostPort(trimmed); err == nil {
		if p == "" {
			return "", false
		}
		if portNum, convErr := strconv.Atoi(p); convErr != nil || portNum <= 0 || portNum > 65535 {
			return "", false
		}
		host = h
		port = p
	} else {
		host = strings.TrimPrefix(strings.TrimSuffix(trimmed, "]"), "[")
	}
	lowerHost := strings.ToLower(host)
	if lowerHost != "127.0.0.1" && lowerHost != "localhost" && lowerHost != "::1" {
		return "", false
	}
	if port != "" {
		return "http://" + net.JoinHostPort(lowerHost, port) + "/v1", true
	}
	if lowerHost == "::1" {
		return "http://[::1]/v1", true
	}
	return "http://" + lowerHost + "/v1", true
}

// ResolveVoicePreviewAPIBase returns the canonical public /v1 base URL used to
// build stable voice preview links in GET /v1/models.
// Recognized BeefTV domains (including legacy forwarding aliases) always emit
// the canonical https://beeftv.cn/v1 origin; explicit VOICE_PREVIEW_BASE_URL
// overrides and loopback dev hosts remain supported.
func ResolveVoicePreviewAPIBase(rawHost string) string {
	if override := strings.TrimRight(strings.TrimSpace(os.Getenv("VOICE_PREVIEW_BASE_URL")), "/"); override != "" {
		if parsed, err := url.Parse(override); err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Host != "" {
			return override
		}
	}
	if loopbackBase, ok := formatLoopbackVoicePreviewBase(rawHost); ok {
		return loopbackBase
	}
	return defaultVoicePreviewBase
}

// VoicePreviewURLsForOptions builds preview_urls for every concrete preset
// voice in a family, omitting dynamic entries like "auto".
func VoicePreviewURLsForOptions(apiBase, family string, options []mediaLabeledOption) map[string]string {
	cleanBase := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if cleanBase == "" {
		cleanBase = defaultVoicePreviewBase
	}
	cleanFamily := strings.ToLower(strings.TrimSpace(family))
	out := make(map[string]string, len(options))
	for _, opt := range options {
		if _, ok := VoicePreviewObjectKey(cleanFamily, opt.Value); !ok {
			continue
		}
		out[opt.Value] = cleanBase + voicePreviewPathPrefix + cleanFamily + "/" + opt.Value + ".mp3"
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func voicePreviewControl(apiBase, family string, options []mediaLabeledOption, defaultValue string, required bool) dto.MediaTaskControl {
	ctrl := labeledStringControl(options, defaultValue, required)
	ctrl.PreviewURLs = VoicePreviewURLsForOptions(apiBase, family, options)
	return ctrl
}

// SignVoicePreviewURL signs a short-lived direct COS/CDN download URL for one
// of the allowlisted static voice preview MP3 files.
func SignVoicePreviewURL(ctx context.Context, family, filename string) (string, error) {
	if !strings.HasSuffix(strings.TrimSpace(filename), ".mp3") {
		return "", ErrVoicePreviewNotFound
	}
	objectKey, ok := VoicePreviewObjectKey(family, filename)
	if !ok {
		return "", ErrVoicePreviewNotFound
	}
	if voicePreviewSignOverride != nil {
		return voicePreviewSignOverride(ctx, objectKey, voicePreviewSignTTL)
	}
	if cosObjectStore != nil {
		return cosObjectStore.SignStaticReadURL(ctx, objectKey, voicePreviewSignTTL)
	}
	if cosStaticCDNSigner != nil {
		if cdnURL, matched, err := cosStaticCDNSigner.Sign(objectKey, voicePreviewSignTTL); matched {
			return cdnURL, err
		}
	}
	return "", fmt.Errorf("COS object storage unavailable")
}
