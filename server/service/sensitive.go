package service

import (
	"errors"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting"
	"golang.org/x/text/unicode/norm"
)

const SensitiveWordsUserMessage = "请求内容触发安全策略，请调整后重试。"

func CheckSensitiveMessages(messages []dto.Message) ([]string, error) {
	if len(messages) == 0 {
		return nil, nil
	}

	for _, message := range messages {
		arrayContent := message.ParseContent()
		for _, m := range arrayContent {
			if m.Type == "image_url" {
				// TODO: check image url
				continue
			}
			// 检查 text 是否为空
			if m.Text == "" {
				continue
			}
			if ok, words := SensitiveWordContains(m.Text); ok {
				return words, errors.New(SensitiveWordsUserMessage)
			}
		}
	}
	return nil, nil
}

func CheckSensitiveText(text string) (bool, []string) {
	return SensitiveWordContains(text)
}

func CheckSensitiveTextForRole(text string, role int) (bool, []string) {
	return SensitiveWordContainsWithWords(text, setting.SensitiveWordsForRole(role))
}

// SensitiveWordContains 是否包含敏感词，返回是否包含敏感词和敏感词列表
func SensitiveWordContains(text string) (bool, []string) {
	return SensitiveWordContainsWithWords(text, setting.SensitiveWords)
}

func SensitiveWordContainsWithWords(text string, words []string) (bool, []string) {
	if len(words) == 0 {
		return false, nil
	}
	if len(text) == 0 {
		return false, nil
	}
	normalizedText := normalizeSensitiveText(text, false)
	normalizedWords := normalizeSensitiveWords(words, false)
	if ok, words := AcSearch(normalizedText, normalizedWords, true); ok {
		return true, words
	}
	compactText := normalizeSensitiveText(text, true)
	compactWords := normalizeSensitiveWords(words, true)
	return AcSearch(compactText, compactWords, true)
}

func normalizeSensitiveWords(words []string, compact bool) []string {
	normalized := make([]string, 0, len(words))
	seen := make(map[string]struct{}, len(words))
	for _, word := range words {
		word = normalizeSensitiveText(word, compact)
		if word == "" {
			continue
		}
		if _, ok := seen[word]; ok {
			continue
		}
		seen[word] = struct{}{}
		normalized = append(normalized, word)
	}
	return normalized
}

func normalizeSensitiveText(text string, compact bool) string {
	text = norm.NFKC.String(text)
	var builder strings.Builder
	builder.Grow(len(text))
	for _, r := range text {
		if isZeroWidthRune(r) {
			continue
		}
		r = unicode.ToLower(r)
		if compact {
			if isSensitiveCompactSeparator(r) {
				continue
			}
			r = normalizeLeetRune(r)
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

func isZeroWidthRune(r rune) bool {
	switch r {
	case '\u200b', '\u200c', '\u200d', '\ufeff', '\u2060':
		return true
	default:
		return false
	}
}

func isSensitiveCompactSeparator(r rune) bool {
	return unicode.IsSpace(r) || r == '_' || r == '-'
}

func normalizeLeetRune(r rune) rune {
	switch r {
	case '0':
		return 'o'
	case '1', '!':
		return 'i'
	case '3':
		return 'e'
	case '4', '@':
		return 'a'
	case '5', '$':
		return 's'
	case '7':
		return 't'
	case '8':
		return 'b'
	default:
		return r
	}
}

// SensitiveWordReplace 敏感词替换，返回是否包含敏感词和替换后的文本
func SensitiveWordReplace(text string, returnImmediately bool) (bool, []string, string) {
	if len(setting.SensitiveWords) == 0 {
		return false, nil, text
	}
	checkText := strings.ToLower(text)
	m := getOrBuildAC(setting.SensitiveWords)
	hits := m.MultiPatternSearch([]rune(checkText), returnImmediately)
	if len(hits) > 0 {
		words := make([]string, 0, len(hits))
		var builder strings.Builder
		builder.Grow(len(text))
		lastPos := 0

		for _, hit := range hits {
			pos := hit.Pos
			word := string(hit.Word)
			builder.WriteString(text[lastPos:pos])
			builder.WriteString("**###**")
			lastPos = pos + len(word)
			words = append(words, word)
		}
		builder.WriteString(text[lastPos:])
		return true, words, builder.String()
	}
	return false, nil, text
}
