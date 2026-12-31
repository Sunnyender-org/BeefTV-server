package i18n

import (
	"embed"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"golang.org/x/text/language"
	"gopkg.in/yaml.v3"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
)

const (
	LangZhCN             = "zh-CN"
	LangZhTW             = "zh-TW"
	LangEn               = "en"
	DefaultLang          = LangEn // Fallback to English if language not supported
	ExplicitLocaleHeader = "X-BeefTV-Locale"
)

//go:embed locales/*.yaml
var localeFS embed.FS

var (
	bundle     *i18n.Bundle
	localizers = make(map[string]*i18n.Localizer)
	mu         sync.RWMutex
	initOnce   sync.Once
)

// Init initializes the i18n bundle and loads all translation files
func Init() error {
	var initErr error
	initOnce.Do(func() {
		bundle = i18n.NewBundle(language.Chinese)
		bundle.RegisterUnmarshalFunc("yaml", yaml.Unmarshal)

		// Load embedded translation files
		files := []string{"locales/zh-CN.yaml", "locales/zh-TW.yaml", "locales/en.yaml"}
		for _, file := range files {
			_, err := bundle.LoadMessageFileFS(localeFS, file)
			if err != nil {
				initErr = err
				return
			}
		}

		// Pre-create localizers for supported languages
		localizers[LangZhCN] = i18n.NewLocalizer(bundle, LangZhCN)
		localizers[LangZhTW] = i18n.NewLocalizer(bundle, LangZhTW)
		localizers[LangEn] = i18n.NewLocalizer(bundle, LangEn)

		// Set the TranslateMessage function in common package
		common.TranslateMessage = T
	})
	return initErr
}

// GetLocalizer returns a localizer for the specified language
func GetLocalizer(lang string) *i18n.Localizer {
	lang = normalizeLang(lang)

	mu.RLock()
	loc, ok := localizers[lang]
	mu.RUnlock()

	if ok {
		return loc
	}

	// Create new localizer for unknown language (fallback to default)
	mu.Lock()
	defer mu.Unlock()

	// Double-check after acquiring write lock
	if loc, ok = localizers[lang]; ok {
		return loc
	}

	loc = i18n.NewLocalizer(bundle, lang, DefaultLang)
	localizers[lang] = loc
	return loc
}

// T translates a message key using the language from gin context
func T(c *gin.Context, key string, args ...map[string]any) string {
	lang := GetLangFromContext(c)
	return Translate(lang, key, args...)
}

// TForSite selects authored BeefTV display copy only for an identified entry.
// T and Translate remain unchanged for internal diagnostics and other brands.
func TForSite(c *gin.Context, key string, args ...map[string]any) string {
	if c != nil && c.GetString("site_brand") == "beeftv" {
		siteKey := "beeftv." + key
		if message := Translate(GetLangFromContext(c), siteKey, args...); message != siteKey {
			return message
		}
	}
	return T(c, key, args...)
}

// Translate translates a message key for the specified language
func Translate(lang, key string, args ...map[string]any) string {
	// Billing and relay helpers call Translate from unit tests that never run
	// main(); load the embedded bundle on demand so a missing Init() degrades
	// to a translated message instead of a nil-bundle panic.
	if err := Init(); err != nil || bundle == nil {
		return key
	}
	loc := GetLocalizer(lang)

	config := &i18n.LocalizeConfig{
		MessageID: key,
	}

	if len(args) > 0 && args[0] != nil {
		config.TemplateData = args[0]
	}

	msg, err := loc.Localize(config)
	if err != nil {
		// Return key as fallback if translation not found
		return key
	}
	return msg
}

// userLangLoaderFunc is a function that loads user language from database/cache
// It's set by the model package to avoid circular imports
var userLangLoaderFunc func(userId int) string

// SetUserLangLoader sets the function to load user language (called from model package)
func SetUserLangLoader(loader func(userId int) string) {
	userLangLoaderFunc = loader
}

// siteLangResolverFunc maps a request Host to the locale that site must speak.
// Returning "" means "this host does not pin a language". It is set from main
// to avoid importing the service package here.
var siteLangResolverFunc func(host string) string

// SetSiteLangResolver installs the host-to-locale resolver used as the first
// step of GetLangFromContext.
func SetSiteLangResolver(resolver func(host string) string) {
	siteLangResolverFunc = resolver
}

// ginKeyPinnedLang carries a locale decided before the request was rebuilt, for
// contexts that no longer have the original Host (background sends). It is read
// before user preferences because the site that served the request already chose
// the language, exactly like the Host does for a live request.
const ginKeyPinnedLang = "i18n_pinned_lang"

// PinLang records the locale for a context that has no original Host. It
// outranks user and browser preferences; an unsupported value is ignored.
func PinLang(c *gin.Context, lang string) {
	if c == nil || strings.TrimSpace(lang) == "" {
		return
	}
	if normalized := normalizeLang(lang); IsSupported(normalized) {
		c.Set(ginKeyPinnedLang, normalized)
	}
}

// PinnedLangFromContext returns the locale recorded by PinLang, or "".
func PinnedLangFromContext(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if lang := c.GetString(ginKeyPinnedLang); lang != "" {
		if normalized := normalizeLang(lang); IsSupported(normalized) {
			return normalized
		}
	}
	return ""
}

// ParseExplicitLocale validates an explicit UI locale token (such as from
// X-BeefTV-Locale) into a supported server language, returning "" for empty,
// unknown, or malformed tags so callers fall back to host-pinned defaults.
func ParseExplicitLocale(raw string) string {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" {
		return ""
	}
	normalized = strings.ReplaceAll(normalized, "_", "-")
	parts := strings.Split(normalized, "-")
	for _, part := range parts {
		if part == "" {
			return ""
		}
		for i := 0; i < len(part); i++ {
			ch := part[i]
			if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')) {
				return ""
			}
		}
	}
	switch parts[0] {
	case "zh":
		if len(parts) == 1 {
			return LangZhCN
		}
		for _, sub := range parts[1:] {
			switch sub {
			case "tw", "hk", "mo", "hant":
				return LangZhTW
			case "cn", "sg", "hans":
				return LangZhCN
			default:
				return ""
			}
		}
		return LangZhCN
	case "en":
		if len(parts) == 1 {
			return LangEn
		}
		if len(parts) == 2 && (len(parts[1]) == 2 || len(parts[1]) == 3) {
			return LangEn
		}
		return ""
	default:
		return ""
	}
}

// ExplicitLocaleFromContext returns a validated supported locale explicitly
// requested by a BeefTV desktop/web client via X-BeefTV-Locale, or "" when
// absent or unrecognized so callers fall back to host-pinned site defaults.
func ExplicitLocaleFromContext(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	return ParseExplicitLocale(c.GetHeader(ExplicitLocaleHeader))
}

// SiteLangFromContext returns the locale pinned by the request Host, or "".
func SiteLangFromContext(c *gin.Context) string {
	if c == nil || c.Request == nil || siteLangResolverFunc == nil {
		return ""
	}
	raw := strings.TrimSpace(siteLangResolverFunc(c.Request.Host))
	if raw == "" {
		return ""
	}
	if lang := normalizeLang(raw); IsSupported(lang) {
		return lang
	}
	return ""
}

// GetLangFromContext extracts the language setting from gin context
// It checks multiple sources in priority order:
//  0. Locale pinned for a rebuilt context (PinLang), explicit UI locale header
//     (X-BeefTV-Locale), or site default pinned by the request Host
//     (domestic site => zh-CN, global site => en)
//  1. User settings (ContextKeyUserSetting) - if already loaded (e.g., by TokenAuth)
//  2. Lazy load user language from cache/DB using user ID
//  3. Language set by middleware (ContextKeyLanguage) - from Accept-Language header
//  4. Default language (English)
func GetLangFromContext(c *gin.Context) string {
	if c == nil {
		return DefaultLang
	}

	// 0. A context pin (rebuilt async context) wins first, followed by an
	// explicit UI locale header (X-BeefTV-Locale) from BeefTV desktop/web
	// clients, then the public entry host default (domestic => zh-CN,
	// global => en). Generic browser Accept-Language still ranks below the
	// host default so domestic users on English-OS browsers stay in Chinese.
	if lang := PinnedLangFromContext(c); lang != "" {
		return lang
	}
	if lang := ExplicitLocaleFromContext(c); lang != "" {
		return lang
	}
	if lang := SiteLangFromContext(c); lang != "" {
		return lang
	}

	// 1. Try to get language from user settings (if already loaded by TokenAuth or other middleware)
	if userSetting, ok := common.GetContextKeyType[dto.UserSetting](c, constant.ContextKeyUserSetting); ok {
		if userSetting.Language != "" {
			normalized := normalizeLang(userSetting.Language)
			if IsSupported(normalized) {
				return normalized
			}
		}
	}

	// 2. Lazy load user language using user ID (for session-based auth where full settings aren't loaded)
	if userLangLoaderFunc != nil {
		if userId, exists := c.Get("id"); exists {
			if uid, ok := userId.(int); ok && uid > 0 {
				lang := userLangLoaderFunc(uid)
				if lang != "" {
					normalized := normalizeLang(lang)
					if IsSupported(normalized) {
						return normalized
					}
				}
			}
		}
	}

	// 3. Try to get language from context (set by I18n middleware from Accept-Language)
	if lang := c.GetString(string(constant.ContextKeyLanguage)); lang != "" {
		normalized := normalizeLang(lang)
		if IsSupported(normalized) {
			return normalized
		}
	}

	// 4. Try Accept-Language header directly (fallback if middleware didn't run)
	if c.Request != nil {
		if acceptLang := c.GetHeader("Accept-Language"); acceptLang != "" {
			lang := ParseAcceptLanguage(acceptLang)
			if IsSupported(lang) {
				return lang
			}
		}
	}

	return DefaultLang
}

// ParseAcceptLanguage parses the Accept-Language header and returns the preferred language
func ParseAcceptLanguage(header string) string {
	if header == "" {
		return DefaultLang
	}

	// Simple parsing: take the first language tag
	parts := strings.Split(header, ",")
	if len(parts) == 0 {
		return DefaultLang
	}

	// Get the first language and remove quality value
	firstLang := strings.TrimSpace(parts[0])
	if idx := strings.Index(firstLang, ";"); idx > 0 {
		firstLang = firstLang[:idx]
	}

	return normalizeLang(firstLang)
}

// normalizeLang normalizes language code to supported format
func normalizeLang(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))

	// Handle common variations
	switch {
	case strings.HasPrefix(lang, "zh-tw"):
		return LangZhTW
	case strings.HasPrefix(lang, "zh"):
		return LangZhCN
	case strings.HasPrefix(lang, "en"):
		return LangEn
	default:
		return DefaultLang
	}
}

// SupportedLanguages returns a list of supported language codes
func SupportedLanguages() []string {
	return []string{LangZhCN, LangZhTW, LangEn}
}

// IsSupported checks if a language code is supported
func IsSupported(lang string) bool {
	lang = normalizeLang(lang)
	for _, supported := range SupportedLanguages() {
		if lang == supported {
			return true
		}
	}
	return false
}
