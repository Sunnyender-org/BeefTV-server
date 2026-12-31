package common

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	appcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	_ "golang.org/x/image/webp"
)

// ReferenceAssetPrepError attributes a pre-send reference media failure to its
// 1-based media slot (e.g. image #5 -> @图片5, video #1 -> @视频1, audio #1 -> @音频1)
// across any video/task channel (Doubao Ark, Tencent VOD, Kling, Hailuo, Fal, etc.).
type ReferenceAssetPrepError struct {
	Kind    string
	Ordinal int
	Role    string
	Err     error
}

func (e *ReferenceAssetPrepError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	if e.Kind != "" && e.Ordinal > 0 {
		return fmt.Sprintf("reference %s #%d: %s", e.Kind, e.Ordinal, e.Err.Error())
	}
	return e.Err.Error()
}

func (e *ReferenceAssetPrepError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

var (
	refDimensionRangePattern          = regexp.MustCompile(`(?i)\b(height|width)\s+must\s+be\s+between\s+(\d{1,6})\s*px\s+and\s+(\d{1,6})\s*px(?:.*?\bactual\s+(\d{1,6}x\d{1,6})\s*px)?`)
	refDimensionSingleBoundPattern    = regexp.MustCompile(`(?i)\b(height|width)\s+must\s+be\s+at\s+(least|most)\s+(\d{1,6})\s*px(?:.*?\bactual\s+(\d{1,6}x\d{1,6})\s*px)?`)
	refMaxResolutionPattern           = regexp.MustCompile(`(?i)resolution\s+must\s+be\s+at\s+most\s+(\d{1,6})\s*[x×]\s*(\d{1,6})(?:.*?\bactual\s+(\d{1,6}[x×]\d{1,6})\s*px)?`)
	refAspectRatioRangePattern        = regexp.MustCompile(`(?i)aspect\s+ratio\s+must\s+be\s+between\s+([0-9]+(?:\.[0-9]+)?)\s+and\s+([0-9]+(?:\.[0-9]+)?)(?:.*?\bactual\s+(\d{1,6}x\d{1,6})\s*px)?`)
	refAspectSingleBoundPattern       = regexp.MustCompile(`(?i)aspect\s+ratio\s+must\s+be\s+at\s+(least|most)\s+([0-9]+(?:\.[0-9]+)?)(?:.*?\bactual\s+(\d{1,6}x\d{1,6})\s*px)?`)
	refDurationRangePattern           = regexp.MustCompile(`(?i)duration\s+must\s+be\s+between\s+([0-9]+(?:\.[0-9]+)?)\s*s\s+and\s+([0-9]+(?:\.[0-9]+)?)\s*s`)
	refRequestIDParenPattern          = regexp.MustCompile(`(?i)\s*[（(]\s*(?:(?:upstream_)?(?:task|request)[_\s-]*id|请求编号|请求[ _-]*ID)\s*[:：=]\s*([A-Za-z0-9_-]*)\s*[）)]`)
	refLiteralHTTPWordPattern         = regexp.MustCompile(`(?i)https?`)
	requestIDAskPattern               = regexp.MustCompile(`(?i)(?:请.{0,8}(?:提供|携带|附上|告知)|(?:联系|反馈).{0,16}(?:提供|携带|附上|告知|使用)|(?:please\s+)?(?:provide|quote|share|attach)|contact\s+support\s+(?:with|and\s+provide))[^。;；\n]{0,28}(?:请求编号|request[_\s-]*id)`)
	refSlotPrefixPattern              = regexp.MustCompile(`(?i)^reference\s+(image|video|audio)\s+#?(\d+)\s*:\s*`)
	refAnchoredSlotLabelPattern       = regexp.MustCompile(`(?i)^(?:第\s*(\d+)\s*张参考图（@图片\d+）|reference\s+image\s+#(\d+)\s*\(@image\d+\))`)
	vodAssetUploadPrefixPattern       = regexp.MustCompile(`(?i)^(?:reference\s+\w+\s+registration\s+failed[^:]*:\s*)?(?:asset\s+upload\s+failed,\s*assetid:\s*[A-Za-z0-9_-]+,\s*message:\s*)+`)
	bareRegistrationCodePattern       = regexp.MustCompile(`(?i)^(?:reference\s+\w+\s+registration\s+failed\s*)?\(?code=\d+(?:\s+ext=[A-Za-z0-9_.-]*)?\)?$`)
	upstreamReqIDBracketPattern       = regexp.MustCompile(`(?i)\s*[（(\[]\s*(?:\b(?:x-)?request[_\s-]*id|请求编号|请求[ _-]*id)\s*[:：=]\s*([A-Za-z0-9_-]*)\s*[）)\]]`)
	upstreamReqIDSpanPattern          = regexp.MustCompile(`(?i)(^|(?:[.,;，；。:：/]|\s)+(?:\bwith\s+)?)(?:\b(?:x-)?request[_\s-]*id|请求编号|请求[ _-]*id)\s*[:：=]\s*(?:([A-Za-z0-9_-]+)(?:\s*,\s*ec\s*[:=]\s*[A-Za-z0-9_-]*)*(\s*[,;，；。.:：/]\s*|\s+|$)|(\s*$))`)
	upstreamTrailingECPattern         = regexp.MustCompile(`(?i)(?:[,;，；]|\s)+ec\s*[:=]\s*[A-Za-z0-9_-]+\s*$`)
	urlClauseNoisePattern             = regexp.MustCompile(`(?i)\burl\s*[:=]\s*`)
	taskFailedStatusPrefixPattern     = regexp.MustCompile(`(?i)^task\s+failed\s+with\s+status\s*:\s*[a-z0-9_-]+\s*,\s*message\s*:\s*`)
	draftTaskResolutionPattern        = regexp.MustCompile(`(?i)\bdraft_task_id\b[^;\n]*?\b(?:requires?|only\s+supports?)\b[^;\n]*?\bResolution\s+"?([0-9]+[pPkK])"?`)
	inputPlusDurationLimitPattern     = regexp.MustCompile(`(?i)input_video_duration\([^)]*\)\s*\+\s*duration\([^)]*\)\s*=\s*([0-9]+(?:\.[0-9]+)?)s\s+exceeds\s+([0-9]+(?:\.[0-9]+)?)s\s+limit`)
	unsupportedImageFormatTaskPattern = regexp.MustCompile(`(?i)\bimage\s+format\s+([a-z0-9_+-]+)\s+is\s+not\s+supported\b`)
	moderationStageTokenPattern       = regexp.MustCompile(`(?i)\bstage=([a-z0-9_+]+)`)
	moderationRoleTokenPattern        = regexp.MustCompile(`(?i)\brole=([a-z0-9_]+)`)
	moderationSlotsTokenPattern       = regexp.MustCompile(`(?i)\bslots?=([0-9]+(?:,[0-9]+)*)`)
)

func blamesOutputDelivery(lower string) bool {
	if !strings.Contains(lower, "download") {
		return false
	}
	return strings.Contains(lower, "result") ||
		strings.Contains(lower, "output") ||
		strings.Contains(lower, "video content") ||
		strings.Contains(lower, "content download")
}

// ReferenceImageBounds describes pixel and aspect-ratio bounds for reference
// image header validation. Zero fields are unchecked.
type ReferenceImageBounds struct {
	MinWidth  int
	MaxWidth  int
	MinHeight int
	MaxHeight int
	MinAspect float64
	MaxAspect float64
}

// ReferenceImageBoundsForSpec derives canonical reference image bounds directly
// from a VideoModelSpec's EffectiveImageDimensionBounds().
func ReferenceImageBoundsForSpec(spec ratio_setting.VideoModelSpec) (ReferenceImageBounds, bool) {
	minW, maxW, minH, maxH, minA, maxA, ok := spec.EffectiveImageDimensionBounds()
	if !ok {
		return ReferenceImageBounds{}, false
	}
	return ReferenceImageBounds{
		MinWidth:  minW,
		MaxWidth:  maxW,
		MinHeight: minH,
		MaxHeight: maxH,
		MinAspect: minA,
		MaxAspect: maxA,
	}, true
}

func templateReferenceImageBounds(payload string) ReferenceImageBounds {
	bounds, _ := ReferenceImageBoundsForSpec(ratio_setting.VideoTemplate(payload))
	return bounds
}

var (
	// SeedanceReferenceImageBounds is derived from the canonical Seedance video template.
	SeedanceReferenceImageBounds = templateReferenceImageBounds("seedance")

	// referenceImageProbeClientOverride is nil in production and may be set by
	// unit tests to probe httptest servers without weakening SSRF checks.
	referenceImageProbeMu             sync.RWMutex
	referenceImageProbeClientOverride *http.Client
)

// SetReferenceImageProbeClientForTest injects a test HTTP client for
// DecodeReferenceImageConfig and returns a cleanup callback.
func SetReferenceImageProbeClientForTest(client *http.Client) func() {
	referenceImageProbeMu.Lock()
	prev := referenceImageProbeClientOverride
	referenceImageProbeClientOverride = client
	referenceImageProbeMu.Unlock()
	return func() {
		referenceImageProbeMu.Lock()
		referenceImageProbeClientOverride = prev
		referenceImageProbeMu.Unlock()
	}
}

func getReferenceImageProbeClientOverride() *http.Client {
	referenceImageProbeMu.RLock()
	client := referenceImageProbeClientOverride
	referenceImageProbeMu.RUnlock()
	return client
}

func buildReferenceProbeSSRFPolicy() (*appcommon.SSRFProtection, error) {
	s := system_setting.GetFetchSetting()
	allowedPorts := s.AllowedPorts
	if len(allowedPorts) == 0 {
		allowedPorts = []string{"80", "443"}
	}
	// ApplyIPFilterForDomain=false keeps preflight URL validation strictly offline
	// (scheme, ports, domain lists, literal IP checks); per-IP enforcement runs
	// inside the context-bounded IP-pinned dialer so slow DNS cannot bypass the timeout.
	return appcommon.NewSSRFProtection(false, s.DomainFilterMode, s.IpFilterMode, s.DomainList, s.IpList, allowedPorts, false)
}

func validateReferenceProbeURL(rawURL string, policy *appcommon.SSRFProtection) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("probe URL must be http or https")
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" || host == "localhost" || host == "localhost.localdomain" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".invalid") {
		return errors.New("probe host rejected by SSRF policy")
	}
	bareHost, _, _ := strings.Cut(host, "%")
	if ip := appcommon.ParseIP(bareHost); ip != nil && appcommon.IsSSRFBlockedIP(ip) {
		return errors.New("probe IP rejected by SSRF policy")
	}
	if policy != nil {
		if err := policy.ValidateURL(rawURL); err != nil {
			return err
		}
	}
	return nil
}

// ValidateReferenceProbeURL verifies that rawURL complies with the active SSRF
// fetch policy (scheme, ports, domain/IP filters, and reserved address blocks).
func ValidateReferenceProbeURL(rawURL string) error {
	policy, err := buildReferenceProbeSSRFPolicy()
	if err != nil {
		return err
	}
	return validateReferenceProbeURL(rawURL, policy)
}

// NewSafeReferenceImageProbeClient constructs an SSRF-protected HTTP client
// backed by system_setting.GetFetchSetting() and common.NewSSRFSafeDialContext,
// returning a cleanup function to close idle connections after probing finishes.
func NewSafeReferenceImageProbeClient() (*http.Client, *appcommon.SSRFProtection, func(), error) {
	if override := getReferenceImageProbeClientOverride(); override != nil {
		return override, nil, func() {}, nil
	}
	policy, err := buildReferenceProbeSSRFPolicy()
	if err != nil {
		return nil, nil, func() {}, err
	}
	dialer := &net.Dialer{Timeout: 1500 * time.Millisecond}
	safeDial := appcommon.NewSSRFSafeDialContext(appcommon.SSRFDialOptions{
		Dialer:      dialer,
		AllowHostIP: appcommon.IsAllowedGuangzhouInternalCOS,
	})
	transport := &http.Transport{
		// Never dial through environment proxies for user-supplied media URLs;
		// proxies bypass IP-pinned dialing and allow DNS-rebinding SSRF.
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			conn, err := safeDial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if policy != nil {
				if tcpAddr, ok := conn.RemoteAddr().(*net.TCPAddr); ok && tcpAddr != nil && tcpAddr.IP != nil {
					if !policy.IsHostIPAllowed(host, tcpAddr.IP) || (appcommon.IsSSRFBlockedIP(tcpAddr.IP) && !appcommon.IsAllowedGuangzhouInternalCOS(host, tcpAddr.IP)) {
						_ = conn.Close()
						return nil, fmt.Errorf("probe host %s resolved to disallowed IP", host)
					}
				}
			}
			return conn, nil
		},
	}
	client := &http.Client{
		Timeout:   1500 * time.Millisecond,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL == nil {
				return errors.New("empty redirect URL")
			}
			return validateReferenceProbeURL(req.URL.String(), policy)
		},
	}
	return client, policy, transport.CloseIdleConnections, nil
}

// DecodeReferenceImageConfigWithClient decodes image dimensions from an inline
// data URL or the first 64 KiB of a public HTTP(S) URL using the provided client.
func DecodeReferenceImageConfigWithClient(ctx context.Context, rawSource string, client *http.Client, policy *appcommon.SSRFProtection) (image.Config, bool) {
	trimmed := strings.TrimSpace(rawSource)
	if trimmed == "" {
		return image.Config{}, false
	}
	if strings.HasPrefix(trimmed, "data:image/") {
		header, data, ok := strings.Cut(trimmed, ",")
		if !ok || !strings.HasSuffix(header, ";base64") {
			return image.Config{}, false
		}
		cfg, _, err := image.DecodeConfig(io.LimitReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)), 1<<20))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			return image.Config{}, false
		}
		return cfg, true
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return image.Config{}, false
	}
	if policy != nil {
		if err := validateReferenceProbeURL(trimmed, policy); err != nil {
			return image.Config{}, false
		}
	}
	if client == nil {
		return image.Config{}, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, trimmed, nil)
	if err != nil {
		return image.Config{}, false
	}
	req.Header.Set("Range", "bytes=0-65535")
	resp, err := client.Do(req)
	if err != nil || resp == nil {
		return image.Config{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return image.Config{}, false
	}
	cfg, _, err := image.DecodeConfig(io.LimitReader(resp.Body, 65536))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return image.Config{}, false
	}
	return cfg, true
}

// DecodeReferenceImageConfig decodes image dimensions from an inline data URL
// or the first 64 KiB of a public HTTP(S) image URL without decoding full pixels.
func DecodeReferenceImageConfig(ctx context.Context, rawSource string) (image.Config, bool) {
	trimmed := strings.TrimSpace(rawSource)
	if strings.HasPrefix(trimmed, "data:image/") {
		return DecodeReferenceImageConfigWithClient(ctx, trimmed, nil, nil)
	}
	client, policy, cleanup, err := NewSafeReferenceImageProbeClient()
	if err != nil {
		return image.Config{}, false
	}
	defer cleanup()
	return DecodeReferenceImageConfigWithClient(ctx, trimmed, client, policy)
}

// CheckReferenceImageDimensions returns a machine-parseable dimension error
// string when cfg violates bounds, or "" when within bounds.
func CheckReferenceImageDimensions(cfg image.Config, bounds ReferenceImageBounds) string {
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return ""
	}
	if bounds.MinWidth == 0 && bounds.MinHeight == 0 && bounds.MaxWidth > 0 && bounds.MaxHeight > 0 {
		if cfg.Width > bounds.MaxWidth || cfg.Height > bounds.MaxHeight {
			return fmt.Sprintf("resolution must be at most %dx%d (actual %dx%d px)", bounds.MaxWidth, bounds.MaxHeight, cfg.Width, cfg.Height)
		}
	} else {
		if (bounds.MinHeight > 0 && cfg.Height < bounds.MinHeight) || (bounds.MaxHeight > 0 && cfg.Height > bounds.MaxHeight) {
			if bounds.MinHeight > 0 && bounds.MaxHeight > 0 {
				return fmt.Sprintf("Height must be between %dpx and %dpx (actual %dx%d px)", bounds.MinHeight, bounds.MaxHeight, cfg.Width, cfg.Height)
			}
			if bounds.MinHeight > 0 {
				return fmt.Sprintf("Height must be at least %dpx (actual %dx%d px)", bounds.MinHeight, cfg.Width, cfg.Height)
			}
			return fmt.Sprintf("Height must be at most %dpx (actual %dx%d px)", bounds.MaxHeight, cfg.Width, cfg.Height)
		}
		if (bounds.MinWidth > 0 && cfg.Width < bounds.MinWidth) || (bounds.MaxWidth > 0 && cfg.Width > bounds.MaxWidth) {
			if bounds.MinWidth > 0 && bounds.MaxWidth > 0 {
				return fmt.Sprintf("Width must be between %dpx and %dpx (actual %dx%d px)", bounds.MinWidth, bounds.MaxWidth, cfg.Width, cfg.Height)
			}
			if bounds.MinWidth > 0 {
				return fmt.Sprintf("Width must be at least %dpx (actual %dx%d px)", bounds.MinWidth, cfg.Width, cfg.Height)
			}
			return fmt.Sprintf("Width must be at most %dpx (actual %dx%d px)", bounds.MaxWidth, cfg.Width, cfg.Height)
		}
	}
	if bounds.MinAspect > 0 || bounds.MaxAspect > 0 {
		ratio := float64(cfg.Width) / float64(cfg.Height)
		if (bounds.MinAspect > 0 && ratio < bounds.MinAspect) || (bounds.MaxAspect > 0 && ratio > bounds.MaxAspect) {
			if bounds.MinAspect > 0 && bounds.MaxAspect > 0 {
				return fmt.Sprintf("Aspect ratio must be between %g and %g (actual %dx%d px)", bounds.MinAspect, bounds.MaxAspect, cfg.Width, cfg.Height)
			}
			if bounds.MinAspect > 0 {
				return fmt.Sprintf("Aspect ratio must be at least %g (actual %dx%d px)", bounds.MinAspect, cfg.Width, cfg.Height)
			}
			return fmt.Sprintf("Aspect ratio must be at most %g (actual %dx%d px)", bounds.MaxAspect, cfg.Width, cfg.Height)
		}
	}
	return ""
}

// ProbeReferenceImageDimensionsWithBounds decodes the image header from an
// inline data URL or public HTTP(S) URL and validates it against bounds.
func ProbeReferenceImageDimensionsWithBounds(ctx context.Context, rawSource string, bounds ReferenceImageBounds) string {
	cfg, ok := DecodeReferenceImageConfig(ctx, rawSource)
	if !ok {
		return ""
	}
	return CheckReferenceImageDimensions(cfg, bounds)
}

// ReferenceAssetUsesChinese resolves whether user-facing reference media
// errors should be rendered in Chinese or English based on context/market.
func ReferenceAssetUsesChinese(c *gin.Context, info *RelayInfo) bool {
	if lang := i18n.PinnedLangFromContext(c); lang != "" {
		return strings.HasPrefix(strings.ToLower(lang), "zh")
	}
	if lang := i18n.ExplicitLocaleFromContext(c); lang != "" {
		return strings.HasPrefix(strings.ToLower(lang), "zh")
	}
	if info != nil && len(info.RequestHeaders) > 0 {
		for k, v := range info.RequestHeaders {
			if strings.EqualFold(strings.TrimSpace(k), i18n.ExplicitLocaleHeader) {
				if lang := i18n.ParseExplicitLocale(v); lang != "" {
					return strings.HasPrefix(strings.ToLower(lang), "zh")
				}
				break
			}
		}
	}
	if lang := i18n.SiteLangFromContext(c); lang != "" {
		return strings.HasPrefix(strings.ToLower(lang), "zh")
	}
	if info != nil {
		switch strings.ToLower(strings.TrimSpace(info.WalletMarket)) {
		case "global":
			return false
		case "domestic", "enterprise":
			return true
		}
	}
	if c != nil && c.Request != nil {
		if accept := strings.TrimSpace(c.GetHeader("Accept-Language")); accept != "" {
			return strings.HasPrefix(strings.ToLower(i18n.ParseAcceptLanguage(accept)), "zh")
		}
	}
	return true
}

// ReferenceAssetSlotLabel returns the localized 1-based media tag (e.g.
// "第 5 张参考图（@图片5）" or "Reference image #5 (@image5)").
func ReferenceAssetSlotLabel(kind string, ordinal int, zh bool) string {
	if ordinal > 0 {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "image":
			if zh {
				return fmt.Sprintf("第 %d 张参考图（@图片%d）", ordinal, ordinal)
			}
			return fmt.Sprintf("Reference image #%d (@image%d)", ordinal, ordinal)
		case "video":
			if zh {
				return fmt.Sprintf("第 %d 个参考视频（@视频%d）", ordinal, ordinal)
			}
			return fmt.Sprintf("Reference video #%d (@video%d)", ordinal, ordinal)
		case "audio":
			if zh {
				return fmt.Sprintf("第 %d 段参考音频（@音频%d）", ordinal, ordinal)
			}
			return fmt.Sprintf("Reference audio #%d (@audio%d)", ordinal, ordinal)
		}
	}
	if zh {
		return "参考素材"
	}
	return "Reference media"
}

func asksForRequestID(msg string) bool { return requestIDAskPattern.MatchString(msg) }

const (
	CrowdedTaskPublicMessage                = "当前视频生成通道繁忙，本次未扣费，请稍后重试"
	CrowdedTaskPublicMessageEN              = "The generation channel is currently busy; no charge was incurred, please retry later"
	InternalTaskPublicMessage               = "上游生成服务内部异常，本次未扣费，请稍后重试"
	InternalTaskPublicMessageEN             = "Upstream generation service encountered an internal error; no charge was incurred, please retry later"
	ManagedAudioInternalTaskPublicMessage   = "音频生成服务内部异常，本次未扣费，请稍后重试"
	ManagedAudioInternalTaskPublicMessageEN = "Audio generation service encountered an internal error; no charge was incurred, please retry later"
	NeutralCrowdedTaskPublicMessage         = "当前生成通道繁忙，本次未扣费，请稍后重试"
	NeutralInternalTaskPublicMessage        = "上游服务内部异常，请稍后重试"
	NeutralInternalTaskPublicMessageEN      = "Upstream service encountered an internal error; no charge was incurred, please retry later"
)

func isLikelyRequestIDToken(tok string) bool {
	tok = strings.TrimSpace(tok)
	if len(tok) < 3 {
		return false
	}
	hasDigit := false
	hasSep := false
	for i := 0; i < len(tok); i++ {
		ch := tok[i]
		switch {
		case ch >= '0' && ch <= '9':
			hasDigit = true
		case ch == '-' || ch == '_':
			hasSep = true
		case (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z'):
		default:
			return false
		}
	}
	return hasDigit || hasSep || len(tok) >= 16
}

// ContainsUpstreamRequestID reports whether msg carries an upstream RequestId /
// request_id / 请求编号 token (excluding explicit support-contact copy and sync
// VOD image "(upstream_task_id: ...)" / "(upstream_request_id: ...)" diagnostics).
func ContainsUpstreamRequestID(msg string) bool {
	if asksForRequestID(msg) {
		return false
	}
	return StripUpstreamRequestID(msg) != msg
}

// ContainsTaskPublicRequestID reports whether an async task error carries any
// gateway, upstream, or VOD diagnostic request/task ID that StripGatewayRequestID removes.
func ContainsTaskPublicRequestID(msg string) bool {
	if asksForRequestID(msg) {
		return false
	}
	return StripGatewayRequestID(msg) != msg
}

func isReqIDBoundaryBefore(s string, idx int) bool {
	if idx <= 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:idx])
	switch r {
	case ' ', '\t', '\n', '\r', '.', ',', ';', ':', '/', '(', '[',
		'。', '，', '；', '：', '！', '？', '（', '【':
		return true
	default:
		return false
	}
}

func endsWithClausePunct(s string) (bool, bool) {
	if s == "" {
		return false, false
	}
	r, _ := utf8.DecodeLastRuneInString(s)
	switch r {
	case '。', '，', '；', '：', '！', '？':
		return true, true
	case '.', ',', ';', ':', '!', '?':
		return true, false
	default:
		return false, false
	}
}

func startsWithClausePunct(s string) bool {
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s)
	switch r {
	case '.', ',', ';', ':', '!', '?', '。', '，', '；', '：', '！', '？':
		return true
	default:
		return false
	}
}

func inlineReqIDSepFrom(lead, trail string) string {
	for _, src := range []string{lead, trail} {
		switch {
		case strings.ContainsRune(src, ':'):
			return ": "
		case strings.ContainsRune(src, '：'):
			return "："
		case strings.ContainsRune(src, ';'):
			return "; "
		case strings.ContainsRune(src, '；'):
			return "；"
		case strings.ContainsRune(src, '.'):
			return ". "
		case strings.ContainsRune(src, '。'):
			return "。"
		case strings.ContainsRune(src, ','):
			return ", "
		case strings.ContainsRune(src, '，'):
			return "，"
		}
	}
	return " "
}

func stripBracketedReqIDs(s string, re *regexp.Regexp) string {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	removed := false
	for _, m := range matches {
		tok := s[m[2]:m[3]]
		if tok != "" && !isLikelyRequestIDToken(tok) {
			continue
		}
		chunk := s[last:m[0]]
		end := m[1]
		beforeTrimmed := strings.TrimRight(b.String()+chunk, " \t")
		if strings.TrimSpace(beforeTrimmed) == "" {
			chunk = ""
			for end < len(s) {
				r, sz := utf8.DecodeRuneInString(s[end:])
				if r == ' ' || r == '\t' || r == ',' || r == ';' || r == ':' || r == '，' || r == '；' || r == '：' {
					end += sz
					continue
				}
				break
			}
		} else if hasPunct, _ := endsWithClausePunct(beforeTrimmed); hasPunct {
			chunk = strings.TrimRight(chunk, " \t")
			cur := end
			for cur < len(s) && (s[cur] == ' ' || s[cur] == '\t') {
				cur++
			}
			if cur < len(s) {
				r, sz := utf8.DecodeRuneInString(s[cur:])
				if r == ',' || r == ';' || r == '，' || r == '；' {
					end = cur + sz
				}
			}
		}
		b.WriteString(chunk)
		last = end
		removed = true
	}
	if !removed {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func stripInlineReqIDSpans(s string) string {
	var out strings.Builder
	last := 0
	pos := 0
	removed := false
	hasPendingSep := false
	pendingSep := " "

	emitChunk := func(rawChunk string, trimRightSpaces bool) {
		chunk := rawChunk
		if trimRightSpaces {
			chunk = strings.TrimRight(chunk, " \t")
		}
		if out.Len() == 0 {
			trimmed := strings.TrimLeft(chunk, " \t")
			if trimmed != "" {
				out.WriteString(trimmed)
				hasPendingSep = false
			}
			return
		}
		if hasPendingSep {
			trimmed := strings.TrimLeft(chunk, " \t")
			if trimmed == "" {
				return
			}
			curOut := out.String()
			hasPunct, cjkPunct := endsWithClausePunct(curOut)
			switch {
			case hasPunct && cjkPunct:
				// Fullwidth punctuation needs no ASCII space.
			case hasPunct:
				out.WriteString(" ")
			case startsWithClausePunct(trimmed):
				// Next chunk already begins with clause punctuation.
			default:
				out.WriteString(pendingSep)
			}
			out.WriteString(trimmed)
			hasPendingSep = false
			return
		}
		out.WriteString(chunk)
	}

	for pos < len(s) {
		m := upstreamReqIDSpanPattern.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		spanStart := pos + m[0]
		spanEnd := pos + m[1]
		lead := s[pos+m[2] : pos+m[3]]
		if spanStart > 0 && lead == "" && !isReqIDBoundaryBefore(s, spanStart) {
			_, sz := utf8.DecodeRuneInString(s[spanStart:])
			if sz <= 0 {
				sz = 1
			}
			pos = spanStart + sz
			continue
		}
		if m[4] != -1 {
			tok := s[pos+m[4] : pos+m[5]]
			if !isLikelyRequestIDToken(tok) {
				pos = pos + m[5]
				continue
			}
		}
		trail := ""
		if m[6] != -1 {
			trail = s[pos+m[6] : pos+m[7]]
		}
		emitChunk(s[last:spanStart], true)
		if out.Len() > 0 {
			sep := inlineReqIDSepFrom(lead, trail)
			if !hasPendingSep {
				pendingSep = sep
				hasPendingSep = true
			} else if pendingSep == " " && sep != " " {
				pendingSep = sep
			}
		}
		last = spanEnd
		pos = spanEnd
		removed = true
	}
	if !removed {
		return s
	}
	emitChunk(s[last:], false)
	return out.String()
}

// StripUpstreamRequestID removes upstream RequestId / request_id tokens across
// leading, mid-sentence, bracketed, "with Request id:", and trailing forms while
// preserving legitimate field validation copy (e.g. "request_id: must be 32 characters")
// and sync image diagnostic suffixes ("(upstream_task_id: ...)", "(upstream_request_id: ...)").
func StripUpstreamRequestID(msg string) string {
	if asksForRequestID(msg) {
		return msg
	}
	cleaned := stripBracketedReqIDs(msg, upstreamReqIDBracketPattern)
	cleaned = stripInlineReqIDSpans(cleaned)
	if cleaned == msg {
		return msg
	}
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(cleaned), ",;，；:："))
}

// StripTrailingUpstreamRequestID preserves backward compatibility as an alias for StripUpstreamRequestID.
func StripTrailingUpstreamRequestID(msg string) string {
	return StripUpstreamRequestID(msg)
}

// StripGatewayRequestID drops gateway, upstream, and VOD diagnostic request/task id tokens from async task errors.
// Copy that explicitly asks the caller to quote the id to support keeps it.
func StripGatewayRequestID(msg string) string {
	if asksForRequestID(msg) {
		return msg
	}
	cleaned := stripBracketedReqIDs(msg, refRequestIDParenPattern)
	cleaned = StripUpstreamRequestID(cleaned)
	cleaned = upstreamTrailingECPattern.ReplaceAllString(cleaned, "")
	if cleaned == msg {
		return msg
	}
	return strings.TrimSpace(cleaned)
}

// SanitizeReferenceAssetDetail strips URLs, request IDs, and internal asset IDs
// from an upstream asset error detail so it is safe to display to users and
// never triggers ToPublicOpenAIVideo's "http" filter.
func SanitizeReferenceAssetDetail(raw string) string {
	cleaned := SanitizePollFailureReason(strings.TrimSpace(raw))
	cleaned = vodAssetUploadPrefixPattern.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimPrefix(cleaned, "ark asset registration failed:")
	cleaned = StripGatewayRequestID(cleaned)
	cleaned = refLiteralHTTPWordPattern.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimSpace(strings.Trim(cleaned, ".:;,[]() "))
	if bareRegistrationCodePattern.MatchString(cleaned) {
		return ""
	}
	if len([]rune(cleaned)) > 160 {
		cleaned = string([]rune(cleaned)[:160]) + "…"
	}
	return cleaned
}

func isSupplierInternalMaterialError(rawLower string) bool {
	for _, marker := range []string{
		"material api rejected:",
		"material registration omitted task",
		"completed material query omitted task",
		"material query omitted original task",
		"unknown material registration status",
		"invalid material market",
		"missing material owner",
		"invalid material source",
		"material api transport failed",
		"invalid material api response",
		"unauthorizedoperation",
		"authfailure",
	} {
		if strings.Contains(rawLower, marker) {
			return true
		}
	}
	return false
}

func isReferenceAssetDownloadError(rawLower string) bool {
	return strings.Contains(rawLower, "downloadfailed") ||
		strings.Contains(rawLower, "failed to download media") ||
		strings.Contains(rawLower, "failed to download image") ||
		strings.Contains(rawLower, "failed to download mask") ||
		strings.Contains(rawLower, "failed to download reference")
}

func isArkAssetQuotaOrRateLimitReason(lower string) bool {
	for _, marker := range []string{
		"quotawriteqpmexceeded",
		"quotareadqpmexceeded",
		"quotasharedpoolexceeded",
		"assetquotaexceeded",
		"asset quota exceeded",
		"shared pool for projects",
		"create asset rate limit",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isUpstreamAssetCapacityOrRateLimitError(rawLower string) bool {
	if isReferenceAssetDownloadError(rawLower) {
		return false
	}
	if isArkAssetQuotaOrRateLimitReason(rawLower) {
		return true
	}
	for _, marker := range []string{
		"ratelimitexceeded",
		"rate_limit_exceeded",
		"rate limit exceeded",
		"requestlimitexceeded",
		"toomanyrequests",
		"too many requests",
		"concurrencylimit",
		"concurrency_limit",
		"account_queue_full",
		"ark asset api status 429",
	} {
		if strings.Contains(rawLower, marker) {
			return true
		}
	}
	return false
}

func isUpstreamAssetInternalError(rawLower string) bool {
	if isReferenceAssetDownloadError(rawLower) {
		return false
	}
	for _, marker := range []string{
		"ark asset api status 500",
		"ark asset api status 502",
		"ark asset api status 503",
		"ark asset api status 504",
		"internalserviceerror",
		"serviceunavailable",
	} {
		if strings.Contains(rawLower, marker) {
			return true
		}
	}
	return false
}

// FormatReferenceAssetPrepError converts a pre-send reference media preparation
// error from ANY channel into a localized, actionable message that names the
// exact 1-based media slot (@图片N / @视频N / @音频N) and real failure reason.
func FormatReferenceAssetPrepError(c *gin.Context, info *RelayInfo, err error) string {
	zh := ReferenceAssetUsesChinese(c, info)
	if err == nil {
		if zh {
			return "参考素材准备失败，本次未扣费，请检查素材后重试"
		}
		return "reference image could not be prepared; no video generation was submitted"
	}

	var refErr *ReferenceAssetPrepError
	kind, ordinal := "", 0
	coreErr := err
	hasRefSlot := false
	if errors.As(err, &refErr) && refErr != nil {
		hasRefSlot = true
		kind = refErr.Kind
		ordinal = refErr.Ordinal
		if refErr.Err != nil {
			coreErr = refErr.Err
		}
	}

	raw := strings.TrimSpace(coreErr.Error())
	if !hasRefSlot {
		if m := refSlotPrefixPattern.FindStringSubmatch(raw); m != nil {
			hasRefSlot = true
			kind = strings.ToLower(m[1])
			ordinal, _ = strconv.Atoi(m[2])
			raw = strings.TrimSpace(raw[len(m[0]):])
		}
	}
	rawLower := strings.ToLower(raw)

	// Supplier credential, configuration, or protocol errors without an attributed
	// media slot stay neutral so channel internals never leak to end users.
	if !hasRefSlot && isSupplierInternalMaterialError(rawLower) {
		return "reference image could not be prepared; no video generation was submitted"
	}

	if isUpstreamAssetCapacityOrRateLimitError(rawLower) {
		if zh {
			return CrowdedTaskPublicMessage
		}
		return "The video generation channel is currently busy; no video generation was submitted, please retry later"
	}

	if isUpstreamAssetInternalError(rawLower) {
		if zh {
			return InternalTaskPublicMessage
		}
		return "Upstream generation service encountered an internal error; no video generation was submitted, please retry later"
	}

	subject := ReferenceAssetSlotLabel(kind, ordinal, zh)

	if strings.Contains(rawLower, "client asset:// reference is not allowed") {
		if zh {
			return fmt.Sprintf("%s不支持直接传入外部 asset:// 引用，本次未扣费，请重新上传参考素材后重试", subject)
		}
		return fmt.Sprintf("%s cannot use an external asset:// reference; no video generation was submitted", subject)
	}

	if match := refMaxResolutionPattern.FindStringSubmatch(raw); match != nil {
		actual := strings.ReplaceAll(strings.TrimSpace(match[3]), "x", "×")
		actual = strings.ReplaceAll(actual, "X", "×")
		if zh {
			if actual != "" {
				return fmt.Sprintf("%s分辨率超出上限（当前为 %s 像素，最大支持 %s×%s 像素），本次未扣费，请压缩或更换该素材后重试", subject, actual, match[1], match[2])
			}
			return fmt.Sprintf("%s分辨率超出上限（最大支持 %s×%s 像素），本次未扣费，请压缩或更换该素材后重试", subject, match[1], match[2])
		}
		if match[3] != "" {
			return fmt.Sprintf("%s resolution exceeds the allowed maximum (current %s px, max %sx%s px); no video generation was submitted", subject, match[3], match[1], match[2])
		}
		return fmt.Sprintf("%s resolution must be at most %sx%s px; no video generation was submitted", subject, match[1], match[2])
	}

	if match := refDimensionRangePattern.FindStringSubmatch(raw); match != nil {
		actual := strings.ReplaceAll(strings.TrimSpace(match[4]), "x", "×")
		if strings.EqualFold(match[1], "height") {
			if zh {
				if actual != "" {
					return fmt.Sprintf("%s高度不符合要求（当前为 %s 像素，高度需在 %s–%s 像素之间），本次未扣费，请调整该素材尺寸或更换后重试", subject, actual, match[2], match[3])
				}
				return fmt.Sprintf("%s高度不符合要求（需在 %s–%s 像素之间），本次未扣费，请调整该素材尺寸或更换后重试", subject, match[2], match[3])
			}
			if match[4] != "" {
				return fmt.Sprintf("%s height is outside the allowed range (current %s px, required %s–%s px); no video generation was submitted", subject, match[4], match[2], match[3])
			}
			return fmt.Sprintf("%s height must be between %s px and %s px; no video generation was submitted", subject, match[2], match[3])
		}
		if zh {
			if actual != "" {
				return fmt.Sprintf("%s宽度不符合要求（当前为 %s 像素，宽度需在 %s–%s 像素之间），本次未扣费，请调整该素材尺寸或更换后重试", subject, actual, match[2], match[3])
			}
			return fmt.Sprintf("%s宽度不符合要求（需在 %s–%s 像素之间），本次未扣费，请调整该素材尺寸或更换后重试", subject, match[2], match[3])
		}
		if match[4] != "" {
			return fmt.Sprintf("%s width is outside the allowed range (current %s px, required %s–%s px); no video generation was submitted", subject, match[4], match[2], match[3])
		}
		return fmt.Sprintf("%s width must be between %s px and %s px; no video generation was submitted", subject, match[2], match[3])
	}

	if match := refDimensionSingleBoundPattern.FindStringSubmatch(raw); match != nil {
		actual := strings.ReplaceAll(strings.TrimSpace(match[4]), "x", "×")
		isHeight := strings.EqualFold(match[1], "height")
		isLeast := strings.EqualFold(match[2], "least")
		axisZH, axisEN := "宽度", "width"
		if isHeight {
			axisZH, axisEN = "高度", "height"
		}
		cmpZH, cmpEN := "不超过", "at most"
		if isLeast {
			cmpZH, cmpEN = "不低于", "at least"
		}
		if zh {
			if actual != "" {
				return fmt.Sprintf("%s%s不符合要求（当前为 %s 像素，%s需%s %s 像素），本次未扣费，请调整该素材尺寸或更换后重试", subject, axisZH, actual, axisZH, cmpZH, match[3])
			}
			return fmt.Sprintf("%s%s不符合要求（需%s %s 像素），本次未扣费，请调整该素材尺寸或更换后重试", subject, axisZH, cmpZH, match[3])
		}
		if match[4] != "" {
			return fmt.Sprintf("%s %s must be %s %s px (current %s px); no video generation was submitted", subject, axisEN, cmpEN, match[3], match[4])
		}
		return fmt.Sprintf("%s %s must be %s %s px; no video generation was submitted", subject, axisEN, cmpEN, match[3])
	}

	if strings.Contains(rawLower, "heighttoosmall") || strings.Contains(rawLower, "widthtoosmall") ||
		strings.Contains(rawLower, "imagesizetoosmall") || strings.Contains(rawLower, "imagetoosmall") ||
		strings.Contains(rawLower, "resolutiontoolow") {
		if zh {
			return fmt.Sprintf("%s分辨率或尺寸过小（宽高均需不低于 300 像素），本次未扣费，请调整该素材尺寸或更换后重试", subject)
		}
		return fmt.Sprintf("%s resolution is too small (minimum 300 px); no video generation was submitted", subject)
	}

	if match := refAspectRatioRangePattern.FindStringSubmatch(raw); match != nil {
		actual := strings.ReplaceAll(strings.TrimSpace(match[3]), "x", "×")
		if zh {
			if actual != "" {
				return fmt.Sprintf("%s宽高比不符合要求（当前为 %s 像素，宽高比需在 %s–%s 之间），本次未扣费，请裁剪或更换该素材后重试", subject, actual, match[1], match[2])
			}
			return fmt.Sprintf("%s宽高比不符合要求（需在 %s–%s 之间），本次未扣费，请裁剪或更换该素材后重试", subject, match[1], match[2])
		}
		if match[3] != "" {
			return fmt.Sprintf("%s aspect ratio is outside the allowed range (current %s px, required %s–%s); no video generation was submitted", subject, match[3], match[1], match[2])
		}
		return fmt.Sprintf("%s aspect ratio must be between %s and %s; no video generation was submitted", subject, match[1], match[2])
	}

	if match := refAspectSingleBoundPattern.FindStringSubmatch(raw); match != nil {
		actual := strings.ReplaceAll(strings.TrimSpace(match[3]), "x", "×")
		cmpZH, cmpEN := "不超过", "at most"
		if strings.EqualFold(match[1], "least") {
			cmpZH, cmpEN = "不低于", "at least"
		}
		if zh {
			if actual != "" {
				return fmt.Sprintf("%s宽高比不符合要求（当前为 %s 像素，宽高比需%s %s），本次未扣费，请裁剪或更换该素材后重试", subject, actual, cmpZH, match[2])
			}
			return fmt.Sprintf("%s宽高比不符合要求（需%s %s），本次未扣费，请裁剪或更换该素材后重试", subject, cmpZH, match[2])
		}
		if match[3] != "" {
			return fmt.Sprintf("%s aspect ratio must be %s %s (current %s px); no video generation was submitted", subject, cmpEN, match[2], match[3])
		}
		return fmt.Sprintf("%s aspect ratio must be %s %s; no video generation was submitted", subject, cmpEN, match[2])
	}

	if match := refDurationRangePattern.FindStringSubmatch(raw); match != nil {
		if zh {
			return fmt.Sprintf("%s时长不符合要求（需在 %s–%s 秒之间），本次未扣费，请裁剪或更换该素材后重试", subject, match[1], match[2])
		}
		return fmt.Sprintf("%s duration must be between %s s and %s s; no video generation was submitted", subject, match[1], match[2])
	}

	if strings.Contains(rawLower, "unsupported media format") || strings.Contains(rawLower, "corrupted") ||
		strings.Contains(rawLower, "invalid image") || strings.Contains(rawLower, "format not supported") ||
		strings.Contains(rawLower, "not a png file") {
		if zh {
			return fmt.Sprintf("%s格式不受支持或文件已损坏，本次未扣费，请重新导出（推荐 PNG/JPG/MP4）或更换该素材后重试", subject)
		}
		return fmt.Sprintf("%s has an unsupported format or corrupted file; no video generation was submitted", subject)
	}

	if strings.Contains(rawLower, "copyright") || strings.Contains(rawLower, "ipinfringement") ||
		strings.Contains(rawLower, "intellectual property") {
		if zh {
			return fmt.Sprintf("%s触发版权或肖像限制，本次未扣费，请更换该素材后重试", subject)
		}
		return fmt.Sprintf("%s triggered copyright or portrait restrictions; no video generation was submitted, please replace it and retry", subject)
	}

	if strings.Contains(rawLower, "face") || strings.Contains(rawLower, "real person") ||
		strings.Contains(rawLower, "portrait") || strings.Contains(rawLower, "sensitive") ||
		strings.Contains(rawLower, "safety") || strings.Contains(rawLower, "policy") ||
		strings.Contains(rawLower, "moderation") || strings.Contains(rawLower, "contentmoderationfailed") {
		if zh {
			return fmt.Sprintf("%s未通过上游安全或人脸合规校验，本次未扣费，请更换该素材后重试", subject)
		}
		return fmt.Sprintf("%s was rejected by upstream safety or face compliance check; no video generation was submitted", subject)
	}

	if strings.Contains(rawLower, "timed out") || strings.Contains(rawLower, "deadline exceeded") ||
		(strings.Contains(rawLower, "timeout") && !strings.Contains(rawLower, "quota")) ||
		strings.Contains(rawLower, "ark asset api transport failed") ||
		strings.Contains(rawLower, "could not store reference media") ||
		strings.Contains(rawLower, "could not store reference video") ||
		strings.Contains(rawLower, "storage unavailable") ||
		strings.Contains(rawLower, "storage is unavailable") {
		if zh {
			return fmt.Sprintf("%s同步到上游超时，本次未扣费，请直接重试", subject)
		}
		return fmt.Sprintf("%s timed out while syncing to upstream; no video generation was submitted, please retry", subject)
	}

	if strings.Contains(rawLower, "downloadfailed") || strings.Contains(rawLower, "failed to download media") ||
		strings.Contains(rawLower, "invalidmediaurl") || strings.Contains(rawLower, "invalid reference media url") {
		if zh {
			return fmt.Sprintf("%s无法被上游读取或链接已失效，本次未扣费，请重新上传该素材后重试", subject)
		}
		return fmt.Sprintf("%s could not be fetched by upstream; no video generation was submitted, please re-upload and retry", subject)
	}

	if detail := SanitizeReferenceAssetDetail(raw); detail != "" && !strings.EqualFold(detail, "internalerror") && !strings.EqualFold(detail, "invalidparametervalue") {
		if zh {
			return fmt.Sprintf("%s未通过上游素材校验（%s），本次未扣费，请检查或更换该素材后重试", subject, detail)
		}
		return fmt.Sprintf("%s was rejected by upstream asset check (%s); no video generation was submitted", subject, detail)
	}

	if zh {
		return fmt.Sprintf("%s未通过上游素材异步校验（请确认宽高均不低于 300 像素、宽高比在 0.4–2.5 之间且格式正常），本次未扣费，请调整或更换该素材后重试", subject)
	}
	return fmt.Sprintf("%s failed upstream asset verification (ensure width and height are at least 300 px and aspect ratio is 0.4–2.5); no video generation was submitted", subject)
}

func isBareSupplierFailureReason(lower string) bool {
	switch strings.TrimRight(strings.TrimSpace(lower), ".") {
	case "fal video generation failed",
		"higgsfield video generation failed",
		"sand ai video generation failed",
		"tokenhub kling task failed",
		"topaz upscaling failed":
		return true
	default:
		return false
	}
}

// ShouldNormalizeTaskPublicError reports whether rawReason (with optional
// errCode) matches a known upstream error envelope, policy/safety rejection,
// supplier-specific failure, or parameter pattern handled by
// NormalizeTaskPublicError. Keeping the gate next to NormalizeTaskPublicError
// prevents model.Task.PublicFailReason from drifting behind new normalizations.
func shouldNormalizeTaskErrorCodeOnly(errCode string) bool {
	lowerCode := strings.ToLower(strings.TrimSpace(errCode))
	if lowerCode == "" {
		return false
	}
	return IsCapacityErrorCode(lowerCode) ||
		IsUpstreamMediaPolicyError(errCode, "") ||
		isArkAssetQuotaOrRateLimitReason(lowerCode) ||
		strings.Contains(lowerCode, "downloadfailed") ||
		lowerCode == "internalserviceerror" ||
		lowerCode == "content_moderation_rejected" ||
		lowerCode == "video_canceled" ||
		lowerCode == UpstreamEmptyOutputErrorCode
}

func ShouldNormalizeTaskPublicError(errCode, rawReason string) bool {
	trimmed := strings.TrimSpace(rawReason)
	if trimmed == "" {
		return shouldNormalizeTaskErrorCodeOnly(errCode)
	}
	if ShouldNormalizeExtraTaskPublicError(errCode, trimmed) {
		return true
	}
	if strings.HasPrefix(trimmed, "{") ||
		ContainsTaskPublicRequestID(trimmed) ||
		IsUpstreamMediaPolicyError(errCode, trimmed) ||
		IsTokenHubBusinessPolicyRejection(trimmed) ||
		HasExplicitImageConstraintError(trimmed) {
		return true
	}
	if trimmed == CrowdedTaskPublicMessage ||
		trimmed == CrowdedTaskPublicMessageEN ||
		trimmed == InternalTaskPublicMessage ||
		trimmed == InternalTaskPublicMessageEN ||
		trimmed == ManagedAudioInternalTaskPublicMessage ||
		trimmed == ManagedAudioInternalTaskPublicMessageEN ||
		trimmed == NeutralCrowdedTaskPublicMessage ||
		trimmed == NeutralInternalTaskPublicMessage ||
		trimmed == NeutralInternalTaskPublicMessageEN ||
		trimmed == UpstreamEmptyOutputPublicMessage {
		return true
	}
	lower := strings.ToLower(trimmed)
	if taskFailedStatusPrefixPattern.MatchString(trimmed) ||
		isBareSupplierFailureReason(lower) ||
		strings.EqualFold(trimmed, "http error 400: bad request") ||
		draftTaskResolutionPattern.MatchString(trimmed) ||
		inputPlusDurationLimitPattern.MatchString(trimmed) ||
		unsupportedImageFormatTaskPattern.MatchString(trimmed) ||
		isReferenceImageDimensionText(trimmed) {
		return true
	}
	for _, needle := range []string{
		"copyright restrictions",
		"contain sensitive information",
		"timeout while downloading",
		"failed to download media",
		"failed to download image",
		"failed to download mask",
		"downloadfailed",
		"api status 5",
		", body: {",
		"unexpected internal error",
		"internalserviceerror",
		"request or generated output did not pass content moderation",
		"failure to pass the risk control system",
		"green net check rejected",
		"check input text security failed",
		"video generation request was canceled",
		"first/last frame content cannot be mixed with reference media content",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	if !isReferenceAssetDownloadError(lower) && (IsCapacityErrorMessage(lower) || isArkAssetQuotaOrRateLimitReason(lower)) {
		return true
	}
	return shouldNormalizeTaskErrorCodeOnly(errCode)
}

// IsCapacityErrorCode is the single source of truth for upstream rate-limit,
// concurrency, queue-full, and supplier-balance error codes across canonical
// classification and public task error normalization.
func IsCapacityErrorCode(lowerCode string) bool {
	if lowerCode == "" {
		return false
	}
	switch lowerCode {
	case "429005",
		"rate_limit_exceeded",
		"request_limit_exceeded",
		"too_many_requests",
		"throttling",
		"credit_balance_exhausted",
		"requestlimitexceeded",
		"ratelimitexceeded",
		"resource_exhausted",
		"insufficientbalance",
		"insufficient_balance",
		"insufficient_credits",
		"account_queue_full",
		"queue_full",
		"concurrent_requests_limit",
		"resourceinsufficient",
		"model_temporarily_unavailable":
		return true
	}
	return strings.Contains(lowerCode, "requestlimitexceeded") ||
		strings.Contains(lowerCode, "request_limit_exceeded") ||
		strings.Contains(lowerCode, "ratelimitexceeded") ||
		strings.Contains(lowerCode, "rate_limit_exceeded") ||
		strings.Contains(lowerCode, "insufficientbalance") ||
		strings.Contains(lowerCode, "insufficient_balance") ||
		strings.HasPrefix(lowerCode, "limitexceeded")
}

// IsCapacityErrorMessage is the single source of truth for upstream rate-limit,
// concurrency, queue-full, and supplier-balance message needles.
func IsCapacityErrorMessage(lowerMsg string) bool {
	if lowerMsg == "" {
		return false
	}
	for _, needle := range []string{
		"当前余额较低",
		"请充值",
		"cannot access application",
		"not authorized to access application",
		"exhausted balance",
		"locked balance",
		"account_queue_full",
		"queue_full",
		"not enough credits",
		"insufficient credits",
		"insufficientbalance",
		"insufficient_balance",
		"insufficient balance",
		"account balance not enough",
		"balance not enough",
		"credit_balance_exhausted",
		"ratelimitexceeded",
		"rate_limit_exceeded",
		"rate limit exceeded",
		"requestlimitexceeded",
		"request_limit_exceeded",
		"request limit exceeded",
		"too_many_requests",
		"too many requests",
		"concurrency limit reached",
		"concurrent_requests_limit",
		"resource_exhausted",
		"reached the maximum concurrency",
		"reached the account concurrency limit",
	} {
		if strings.Contains(lowerMsg, needle) {
			return true
		}
	}
	return strings.Contains(lowerMsg, "queue for partition") && strings.Contains(lowerMsg, "is full")
}

func isPlaceholderTaskErrorCode(code string) bool {
	return code == "" || code == "0" || code == "failed" || code == "video_generation_failed" || code == "image_generation_failed"
}

// NormalizeTaskPublicError unwraps JSON error envelopes, translates common
// upstream failure reasons, strips request IDs, and removes embedded URLs across
// all task channels.
func NormalizeTaskPublicError(rawReason, fallbackCode string) (string, string) {
	return NormalizeTaskPublicErrorForLang(rawReason, fallbackCode, nil, true)
}

// NormalizeTaskPublicErrorWithMediaKinds is like NormalizeTaskPublicError but
// uses the ordered input media kinds saved on the task (e.g. Wan 3.0's
// input.media array) so mixed-index errors like media[2] resolve to the exact
// per-kind reference slot (@图片N / @视频N / @音频N).
func NormalizeTaskPublicErrorWithMediaKinds(rawReason, fallbackCode string, mediaKinds []string) (string, string) {
	return NormalizeTaskPublicErrorForLang(rawReason, fallbackCode, mediaKinds, true)
}

// NormalizeTaskPublicErrorForLang normalizes an upstream task failure reason
// into Chinese (zh=true) or English (zh=false) while preserving exact reference
// slot attribution when mediaKinds is provided.
func NormalizeTaskPublicErrorForLang(rawReason, fallbackCode string, mediaKinds []string, zh bool) (string, string) {
	env := UnwrapUpstreamEnvelope(rawReason)
	msg, envelopeCode := env.PrimaryMessage, env.Code
	strippedMsg, wrapperCode, hadStatusWrapper := stripTaskFailureWrappers(msg)
	msg = strippedMsg
	code := strings.TrimSpace(fallbackCode)
	if isPlaceholderTaskErrorCode(code) && wrapperCode != "" {
		code = wrapperCode
	}
	if isPlaceholderTaskErrorCode(code) && envelopeCode != "" {
		code = envelopeCode
	} else if strings.EqualFold(envelopeCode, "InternalServiceError") {
		code = envelopeCode
	}
	lowerMsg := strings.ToLower(msg)
	lowerCode := strings.ToLower(code)
	if msg == NeutralCrowdedTaskPublicMessage || msg == "当前服务通道繁忙，请稍后重试" {
		if !zh {
			return CrowdedTaskPublicMessageEN, "upstream_crowded"
		}
		return NeutralCrowdedTaskPublicMessage, "upstream_crowded"
	}
	if msg == NeutralInternalTaskPublicMessage || msg == NeutralInternalTaskPublicMessageEN {
		if !zh {
			return NeutralInternalTaskPublicMessageEN, "upstream_error"
		}
		return NeutralInternalTaskPublicMessage, "upstream_error"
	}
	if policyDetail, ok := ParseTokenHubBusinessPolicy(rawReason); ok {
		k := mediaPolicyKey{direction: policyDetail.Direction, media: policyDetail.Media, cause: policyDetail.Cause}
		return formatMediaPolicyMessage(k, zh), canonicalMediaPolicyCode(k)
	}
	isRefDownload := isReferenceAssetDownloadError(lowerMsg)
	if msg == CrowdedTaskPublicMessage || msg == CrowdedTaskPublicMessageEN ||
		(!isRefDownload && (IsCapacityErrorCode(lowerCode) ||
			IsCapacityErrorCode(strings.ToLower(envelopeCode)) ||
			isArkAssetQuotaOrRateLimitReason(lowerCode) ||
			IsCapacityErrorMessage(lowerMsg) ||
			isArkAssetQuotaOrRateLimitReason(lowerMsg))) {
		if !zh {
			return CrowdedTaskPublicMessageEN, "upstream_crowded"
		}
		return CrowdedTaskPublicMessage, "upstream_crowded"
	}
	if msg == InternalTaskPublicMessage || msg == InternalTaskPublicMessageEN || isBareSupplierFailureReason(lowerMsg) {
		if !zh {
			return InternalTaskPublicMessageEN, "upstream_error"
		}
		return InternalTaskPublicMessage, "upstream_error"
	}
	if msg == ManagedAudioInternalTaskPublicMessage || msg == ManagedAudioInternalTaskPublicMessageEN ||
		(strings.Contains(lowerMsg, "seedaudi") && (strings.Contains(lowerMsg, "api status 5") || strings.Contains(lowerMsg, "internal server error"))) ||
		(strings.HasPrefix(msg, "音频服务拒绝了这次请求") && (strings.Contains(lowerMsg, "api status 5") || strings.Contains(lowerMsg, ", body: {") || strings.Contains(lowerMsg, "internal server error"))) {
		if !zh {
			return ManagedAudioInternalTaskPublicMessageEN, "upstream_error"
		}
		return ManagedAudioInternalTaskPublicMessage, "upstream_error"
	}
	if strings.EqualFold(code, "content_moderation_rejected") ||
		strings.Contains(lowerMsg, "request or generated output did not pass content moderation") ||
		strings.Contains(lowerMsg, "failure to pass the risk control system") {
		return formatContentModerationPublicError(msg, zh), "content_moderation_rejected"
	}
	if strings.EqualFold(code, "video_canceled") ||
		strings.Contains(lowerMsg, "video generation request was canceled") {
		if !zh {
			return "The video generation task was canceled; no charge was incurred", "video_canceled"
		}
		return "视频生成任务已取消，本次未扣费", "video_canceled"
	}
	if strings.EqualFold(code, UpstreamEmptyOutputErrorCode) ||
		msg == UpstreamEmptyOutputPublicMessage {
		if !zh {
			return "Upstream finished the task without returning a usable media file; no charge was incurred, please retry", UpstreamEmptyOutputErrorCode
		}
		return UpstreamEmptyOutputPublicMessage, UpstreamEmptyOutputErrorCode
	}
	policyInputCode := code
	if isPlaceholderTaskErrorCode(policyInputCode) && !isPlaceholderTaskErrorCode(envelopeCode) {
		policyInputCode = envelopeCode
	}
	if policyMsg, policyCode, ok := TranslateUpstreamMediaPolicyErrorWithCode(policyInputCode, msg, zh); ok {
		if isPlaceholderTaskErrorCode(code) || strings.EqualFold(code, "invalid_request") {
			if !isPlaceholderTaskErrorCode(policyInputCode) && !strings.EqualFold(policyInputCode, "invalid_request") {
				code = policyInputCode
			} else {
				code = policyCode
			}
		}
		return policyMsg, code
	}
	if strings.Contains(lowerMsg, "green net check rejected") {
		return formatContentModerationPublicError(msg, zh), "content_moderation_rejected"
	}
	if hadStatusWrapper && msg == "" {
		if !zh {
			return "Upstream generation service encountered an internal error; no charge was incurred, please retry later", "upstream_error"
		}
		return InternalTaskPublicMessage, "upstream_error"
	}
	if wanMsg, wanCode, ok := NormalizeWan3MediaError(msg, code, mediaKinds, zh); ok {
		return wanMsg, wanCode
	}
	if imgMsg, imgCode, ok := NormalizeImageConstraintUpstreamError(msg, code, "", zh); ok {
		return imgMsg, imgCode
	}
	if provMsg, provCode, ok := NormalizeProviderOrLifecycleTaskError(msg, code, zh); ok {
		return provMsg, provCode
	}
	// Specific business/policy/constraint matchers always win over generic InternalServiceError wrappers.
	if strings.EqualFold(code, "InternalServiceError") || strings.Contains(lowerMsg, "internalserviceerror") || strings.Contains(lowerMsg, "unexpected internal error") {
		if !zh {
			return "Upstream generation service encountered an internal error; no charge was incurred, please retry later", "upstream_error"
		}
		return InternalTaskPublicMessage, "upstream_error"
	}
	if !blamesOutputDelivery(lowerMsg) && (strings.Contains(lowerMsg, "failed to download media") || strings.Contains(lowerCode, "downloadfailed") || strings.Contains(lowerMsg, "timeout while downloading")) &&
		(strings.Contains(lowerMsg, "context deadline exceeded") || strings.Contains(lowerMsg, "timeout")) {
		if !zh {
			return "Upstream timed out while downloading reference media; no charge was incurred, please retry", "media_download_timeout"
		}
		return "上游拉取参考素材超时，本次未扣费，请直接重试", "media_download_timeout"
	}
	if !blamesOutputDelivery(lowerMsg) && (strings.Contains(lowerMsg, "failed to download media") || strings.Contains(lowerMsg, "failed to download image") || strings.Contains(lowerMsg, "failed to download mask") || strings.Contains(lowerCode, "downloadfailed")) {
		if !zh {
			return "Reference media could not be fetched by upstream or its link expired; no charge was incurred, please re-upload and retry", "media_download_failed"
		}
		return "参考素材无法被上游读取或链接已失效，本次未扣费，请重新上传后重试", "media_download_failed"
	}
	if match := draftTaskResolutionPattern.FindStringSubmatch(msg); len(match) == 2 {
		if !zh {
			return fmt.Sprintf("Draft-to-final generation (draft_task_id) only supports %s resolution; no charge was incurred, please change resolution and retry", strings.ToLower(match[1])), "InvalidParameter"
		}
		return fmt.Sprintf("基于样片精修（draft_task_id）仅支持 %s 分辨率，本次未扣费，请调整分辨率后重试", strings.ToLower(match[1])), "InvalidParameter"
	}
	if match := inputPlusDurationLimitPattern.FindStringSubmatch(msg); len(match) == 3 {
		if !zh {
			return fmt.Sprintf("Combined reference video and output duration exceeds the limit (current %ss, max %ss); no charge was incurred, please shorten the reference video or output duration", match[1], match[2]), "InvalidParameter"
		}
		return fmt.Sprintf("参考视频与生成总时长超出上限（当前共 %s 秒，上限 %s 秒），本次未扣费，请缩短参考视频或生成时长后重试", match[1], match[2]), "InvalidParameter"
	}
	if strings.EqualFold(msg, "http error 400: bad request") {
		if !zh {
			return "Upstream rejected the request parameters; no charge was incurred, please check your prompt or reference media and retry", "InvalidParameter"
		}
		return "上游拒绝了此次请求参数，本次未扣费，请检查提示词或参考素材后重试", "InvalidParameter"
	}
	if isReferenceImageDimensionText(msg) {
		if b, ok := parseDimensionBounds(msg, true); ok && b.MinWidth == 0 && b.MinHeight == 0 && b.MaxWidth > 0 && b.MaxHeight > 0 {
			actual := ""
			if match := refMaxResolutionPattern.FindStringSubmatch(msg); match != nil {
				actual = strings.ReplaceAll(strings.TrimSpace(match[3]), "x", "×")
				actual = strings.ReplaceAll(actual, "X", "×")
			}
			if !zh {
				if actual != "" {
					return fmt.Sprintf("Reference image resolution exceeds the limit (current %s px, max %dx%d px); please resize and retry", actual, b.MaxWidth, b.MaxHeight), "invalid_reference_media"
				}
				return fmt.Sprintf("Reference image resolution exceeds the limit (max %dx%d px); please resize and retry", b.MaxWidth, b.MaxHeight), "invalid_reference_media"
			}
			if actual != "" {
				return fmt.Sprintf("参考图分辨率超出上限（当前为 %s 像素，最大支持 %d×%d 像素），请压缩或更换该素材后重试", actual, b.MaxWidth, b.MaxHeight), "invalid_reference_media"
			}
			return fmt.Sprintf("参考图分辨率超出上限（最大支持 %d×%d 像素），请检查并压缩超大参考图后重试", b.MaxWidth, b.MaxHeight), "invalid_reference_media"
		}
	}
	if strings.Contains(lowerMsg, "first/last frame content cannot be mixed with reference media content") {
		if !zh {
			return "First/last frame mode cannot be mixed with reference media; no charge was incurred, please use either frame mode or multi-reference mode and retry", "InvalidParameter"
		}
		return "首尾帧模式不能与参考图、参考视频或参考音频同时混用，本次未扣费，请切换为纯首尾帧或纯多模态参考后重试（建议将客户端更新至最新版）", "InvalidParameter"
	}
	if h3FallbackMsg, h3FallbackCode, ok := NormalizeH3GatewayHTTPFallbackError(rawReason, true, zh); ok {
		return h3FallbackMsg, h3FallbackCode
	}
	if h3FallbackMsg, h3FallbackCode, ok := NormalizeH3GatewayHTTPFallbackError(msg, true, zh); ok {
		return h3FallbackMsg, h3FallbackCode
	}
	msg = StripGatewayRequestID(msg)
	msg = urlClauseNoisePattern.ReplaceAllString(msg, "")
	msg = strings.TrimRight(strings.TrimSpace(msg), ".")
	msg = SanitizePollFailureReason(msg)
	if hadStatusWrapper && msg == "" {
		if !zh {
			return "Upstream generation service encountered an internal error; no charge was incurred, please retry later", "upstream_error"
		}
		return InternalTaskPublicMessage, "upstream_error"
	}
	if code == "" {
		code = "failed"
	}
	return msg, code
}

func parseModerationSlots(msg string) []int {
	m := moderationSlotsTokenPattern.FindStringSubmatch(msg)
	if len(m) < 2 {
		return nil
	}
	parts := strings.Split(m[1], ",")
	seen := make(map[int]struct{}, len(parts))
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n <= 0 || n > 20 {
			continue
		}
		if _, dup := seen[n]; dup {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

func lowerFirstASCII(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func formatModerationSlotSubject(kind, role string, slots []int, zh bool) (subject string, plural bool) {
	if kind == "image" {
		switch strings.ToLower(strings.TrimSpace(role)) {
		case "first_frame":
			if zh {
				return "首帧参考图", false
			}
			return "First-frame reference image", false
		case "last_frame":
			if zh {
				return "尾帧参考图", false
			}
			return "Last-frame reference image", false
		case "first_and_last_frame":
			if zh {
				return "首尾帧参考图", true
			}
			return "First- and last-frame reference images", true
		}
	}
	if len(slots) == 1 {
		return ReferenceAssetSlotLabel(kind, slots[0], zh), false
	}
	if len(slots) > 1 {
		nums := make([]string, len(slots))
		enNums := make([]string, len(slots))
		zhTags := make([]string, len(slots))
		enTags := make([]string, len(slots))
		tagZH, tagEN, nounZH, unitZH, nounEN := "图片", "image", "参考图", "张", "Reference images"
		if kind == "video" {
			tagZH, tagEN, nounZH, unitZH, nounEN = "视频", "video", "参考视频", "个", "Reference videos"
		}
		for i, n := range slots {
			s := strconv.Itoa(n)
			nums[i] = s
			enNums[i] = "#" + s
			zhTags[i] = "@" + tagZH + s
			enTags[i] = "@" + tagEN + s
		}
		if zh {
			return fmt.Sprintf("第 %s %s%s（%s）", strings.Join(nums, "、"), unitZH, nounZH, strings.Join(zhTags, "、")), true
		}
		return fmt.Sprintf("%s %s (%s)", nounEN, strings.Join(enNums, ", "), strings.Join(enTags, ", ")), true
	}
	if kind == "video" {
		if zh {
			return "上传的参考视频", false
		}
		return "Uploaded reference video", false
	}
	if zh {
		return "上传的参考图", false
	}
	return "Uploaded reference image", false
}

func formatContentModerationPublicError(msg string, zh bool) string {
	trimmed := strings.TrimSpace(msg)
	lower := strings.ToLower(trimmed)
	// Preserve already-localized moderation messages idempotently without downgrading to generic copy.
	hasRawTokens := moderationStageTokenPattern.MatchString(trimmed) || strings.Contains(lower, "label=")
	if !hasRawTokens {
		if zh && strings.Contains(trimmed, "未通过内容安全审核") && strings.Contains(trimmed, "本次未扣费") {
			return trimmed
		}
		if !zh && strings.Contains(lower, "did not pass content moderation") && strings.Contains(lower, "no charge was incurred") {
			return trimmed
		}
	}

	stage := ""
	if m := moderationStageTokenPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		stage = strings.ToLower(strings.TrimSpace(m[1]))
	}
	role := ""
	if m := moderationRoleTokenPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		role = strings.ToLower(strings.TrimSpace(m[1]))
	}
	slots := parseModerationSlots(trimmed)

	switch stage {
	case "input_text+input_ref_image":
		subject, _ := formatModerationSlotSubject("image", role, slots, zh)
		if zh {
			return fmt.Sprintf("输入提示词及%s未通过内容安全审核，本次未扣费，请调整提示词并更换对应参考图后重试", subject)
		}
		return fmt.Sprintf("Input prompt and %s did not pass content moderation; no charge was incurred, please adjust your prompt and replace the flagged reference image(s) before retrying", lowerFirstASCII(subject))
	case "input_text+input_ref_video":
		subject, _ := formatModerationSlotSubject("video", role, slots, zh)
		if zh {
			return fmt.Sprintf("输入提示词及%s未通过内容安全审核，本次未扣费，请调整提示词并更换对应参考视频后重试", subject)
		}
		return fmt.Sprintf("Input prompt and %s did not pass content moderation; no charge was incurred, please adjust your prompt and replace the flagged reference video(s) before retrying", lowerFirstASCII(subject))
	case "input_ref_image":
		subject, plural := formatModerationSlotSubject("image", role, slots, zh)
		if zh {
			switch role {
			case "first_frame":
				return fmt.Sprintf("%s未通过内容安全审核，本次未扣费，请更换首帧图片后重试", subject)
			case "last_frame":
				return fmt.Sprintf("%s未通过内容安全审核，本次未扣费，请更换尾帧图片后重试", subject)
			case "first_and_last_frame":
				return fmt.Sprintf("%s未通过内容安全审核，本次未扣费，请更换首尾帧图片后重试", subject)
			}
			if plural {
				return fmt.Sprintf("%s未通过内容安全审核，本次未扣费，请更换这些参考图后重试", subject)
			}
			if len(slots) == 1 {
				return fmt.Sprintf("%s未通过内容安全审核，本次未扣费，请更换该参考图后重试", subject)
			}
			return fmt.Sprintf("%s未通过内容安全审核，本次未扣费，请更换参考图后重试", subject)
		}
		if plural {
			return fmt.Sprintf("%s did not pass content moderation; no charge was incurred, please replace those reference images and retry", subject)
		}
		if len(slots) == 1 || role == "first_frame" || role == "last_frame" {
			return fmt.Sprintf("%s did not pass content moderation; no charge was incurred, please replace that reference image and retry", subject)
		}
		return fmt.Sprintf("%s did not pass content moderation; no charge was incurred, please replace the reference image and retry", subject)
	case "input_ref_video":
		subject, plural := formatModerationSlotSubject("video", role, slots, zh)
		if zh {
			if plural {
				return fmt.Sprintf("%s未通过内容安全审核，本次未扣费，请更换这些参考视频后重试", subject)
			}
			if len(slots) == 1 {
				return fmt.Sprintf("%s未通过内容安全审核，本次未扣费，请更换该参考视频后重试", subject)
			}
			return fmt.Sprintf("%s未通过内容安全审核，本次未扣费，请更换参考视频后重试", subject)
		}
		if plural {
			return fmt.Sprintf("%s did not pass content moderation; no charge was incurred, please replace those reference videos and retry", subject)
		}
		if len(slots) == 1 {
			return fmt.Sprintf("%s did not pass content moderation; no charge was incurred, please replace that reference video and retry", subject)
		}
		return fmt.Sprintf("%s did not pass content moderation; no charge was incurred, please replace the reference video and retry", subject)
	case "input_image_upscale", "input_matting":
		if zh {
			return "上传的图片未通过内容安全审核，本次未扣费，请更换图片后重试"
		}
		return "Uploaded image did not pass content moderation; no charge was incurred, please replace the image and retry"
	case "input_video_upscale", "input_video_depth":
		if zh {
			return "上传的视频未通过内容安全审核，本次未扣费，请更换视频后重试"
		}
		return "Uploaded video did not pass content moderation; no charge was incurred, please replace the video and retry"
	case "input_tts", "input_tts_ref":
		if zh {
			return "输入文本未通过内容安全审核，本次未扣费，请调整文本内容后重试"
		}
		return "Input text did not pass content moderation; no charge was incurred, please adjust your text and retry"
	case "input_text", "prompt_expander":
		if zh {
			return "输入提示词未通过内容安全审核，本次未扣费，请调整提示词后重试"
		}
		return "Input prompt did not pass content moderation; no charge was incurred, please adjust your prompt and retry"
	case "output_video", "output_image":
		if zh {
			return "生成结果未通过内容安全审核，本次未扣费，请调整提示词或参考素材后重试"
		}
		return "Generated output did not pass content moderation; no charge was incurred, please adjust your prompt or reference media and retry"
	default:
		if zh {
			return "输入内容或生成结果未通过内容安全审核，本次未扣费，请调整提示词或参考素材后重试"
		}
		return "Input or generated output did not pass content moderation; no charge was incurred, please adjust your prompt or reference media and retry"
	}
}
