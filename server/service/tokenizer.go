package service

import (
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/tiktoken-go/tokenizer"
	"github.com/tiktoken-go/tokenizer/codec"
)

// defaultTokenEncoder is the shared cl100k_base codec reused for fallback and
// cl100k_base models so callers never allocate duplicate BPE tables.
var defaultTokenEncoder tokenizer.Codec

// encodingCodecMap caches at most one Codec instance per tokenizer.Encoding
// (never keyed by raw model name, preventing both duplicate ~50-100MB BPE heaps
// and unbounded map growth for unknown model strings).
var encodingCodecMap = make(map[tokenizer.Encoding]tokenizer.Codec)

// tokenEncoderMutex protects defaultTokenEncoder and encodingCodecMap.
var tokenEncoderMutex sync.RWMutex

type tokenPrefixEncoding struct {
	prefix   string
	encoding tokenizer.Encoding
}

// Ordered deterministically to mirror tiktoken-go/tokenizer@v0.6.2
// modelPrefixToEncoding (gpt-4o- checked before gpt-4-).
var tokenPrefixEncodings = []tokenPrefixEncoding{
	{prefix: "o1-", encoding: tokenizer.O200kBase},
	{prefix: "chatgpt-4o-", encoding: tokenizer.O200kBase},
	{prefix: "gpt-4o-", encoding: tokenizer.O200kBase},
	{prefix: "gpt-4-", encoding: tokenizer.Cl100kBase},
	{prefix: "gpt-3.5-turbo-", encoding: tokenizer.Cl100kBase},
	{prefix: "gpt-35-turbo-", encoding: tokenizer.Cl100kBase},
	{prefix: "ft:gpt-4", encoding: tokenizer.Cl100kBase},
	{prefix: "ft:gpt-3.5-turbo", encoding: tokenizer.Cl100kBase},
	{prefix: "ft:davinci-002", encoding: tokenizer.Cl100kBase},
	{prefix: "ft:babbage-002", encoding: tokenizer.Cl100kBase},
}

// resolveTokenEncoding mirrors tiktoken-go/tokenizer@v0.6.2 ForModel without
// allocating a Codec. gpt2 is intentionally unmapped because tokenizer.Get
// rejects GPT2Enc with ErrEncodingNotSupported, falling back to default.
func resolveTokenEncoding(model string) (tokenizer.Encoding, bool) {
	switch tokenizer.Model(model) {
	case tokenizer.O1Preview, tokenizer.O1Mini, tokenizer.GPT4o, tokenizer.O3Mini:
		return tokenizer.O200kBase, true
	case tokenizer.GPT4, tokenizer.GPT35, tokenizer.GPT35Turbo, tokenizer.TextEmbeddingAda002:
		return tokenizer.Cl100kBase, true
	case tokenizer.TextDavinci003, tokenizer.TextDavinci002, tokenizer.CodeDavinci001,
		tokenizer.CodeDavinci002, tokenizer.CodeCushman002, tokenizer.CodeCushman001,
		tokenizer.DavinciCodex, tokenizer.CushmanCodex:
		return tokenizer.P50kBase, true
	case tokenizer.TextDavinci001, tokenizer.TextCurie001, tokenizer.TextBabbage001, tokenizer.TextAda001, tokenizer.Davinci,
		tokenizer.Curie, tokenizer.Babbage, tokenizer.Ada, tokenizer.TextSimilarityDavinci001, tokenizer.TextSimilarityCurie001,
		tokenizer.TextSimilarityBabbage001, tokenizer.TextSimilarityAda001, tokenizer.TextSearchDavinciDoc001,
		tokenizer.TextSearchCurieDoc001, tokenizer.TextSearchAdaDoc001, tokenizer.TextSearchBabbageDoc001,
		tokenizer.CodeSearchBabbageCode001, tokenizer.CodeSearchAdaCode001:
		return tokenizer.R50kBase, true
	case tokenizer.TextDavinciEdit001, tokenizer.CodeDavinciEdit001:
		return tokenizer.P50kEdit, true
	default:
		for _, entry := range tokenPrefixEncodings {
			if strings.HasPrefix(model, entry.prefix) {
				return entry.encoding, true
			}
		}
		return "", false
	}
}

func InitTokenEncoders() {
	common.SysLog("initializing token encoders")
	tokenEncoderMutex.Lock()
	if defaultTokenEncoder == nil {
		defaultTokenEncoder = codec.NewCl100kBase()
	}
	encodingCodecMap[tokenizer.Cl100kBase] = defaultTokenEncoder
	tokenEncoderMutex.Unlock()
	common.SysLog("token encoders initialized")
}

func ensureDefaultTokenEncoder() tokenizer.Codec {
	tokenEncoderMutex.RLock()
	enc := defaultTokenEncoder
	tokenEncoderMutex.RUnlock()
	if enc != nil {
		return enc
	}
	tokenEncoderMutex.Lock()
	defer tokenEncoderMutex.Unlock()
	if defaultTokenEncoder == nil {
		defaultTokenEncoder = codec.NewCl100kBase()
		encodingCodecMap[tokenizer.Cl100kBase] = defaultTokenEncoder
	}
	return defaultTokenEncoder
}

func getTokenEncoder(model string) tokenizer.Codec {
	enc, ok := resolveTokenEncoding(model)
	if !ok {
		return ensureDefaultTokenEncoder()
	}

	tokenEncoderMutex.RLock()
	if encoder, exists := encodingCodecMap[enc]; exists && encoder != nil {
		tokenEncoderMutex.RUnlock()
		return encoder
	}
	tokenEncoderMutex.RUnlock()

	tokenEncoderMutex.Lock()
	defer tokenEncoderMutex.Unlock()

	if encoder, exists := encodingCodecMap[enc]; exists && encoder != nil {
		return encoder
	}

	if defaultTokenEncoder == nil {
		defaultTokenEncoder = codec.NewCl100kBase()
		encodingCodecMap[tokenizer.Cl100kBase] = defaultTokenEncoder
	}
	if enc == tokenizer.Cl100kBase {
		return defaultTokenEncoder
	}

	modelCodec, err := tokenizer.Get(enc)
	if err != nil {
		return defaultTokenEncoder
	}

	encodingCodecMap[enc] = modelCodec
	return modelCodec
}

func getTokenNum(tokenEncoder tokenizer.Codec, text string) int {
	if text == "" {
		return 0
	}
	tkm, _ := tokenEncoder.Count(text)
	return tkm
}
