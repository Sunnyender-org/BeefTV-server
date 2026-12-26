package service

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tiktoken-go/tokenizer"
)

func TestTokenizerReusesCodecPerEncodingAndBoundsMap(t *testing.T) {
	InitTokenEncoders()

	// Reset cache to a clean cl100k_base seed so this test checks growth strictly.
	tokenEncoderMutex.Lock()
	encodingCodecMap = map[tokenizer.Encoding]tokenizer.Codec{
		tokenizer.Cl100kBase: defaultTokenEncoder,
	}
	tokenEncoderMutex.Unlock()

	gpt4o := getTokenEncoder("gpt-4o")
	gpt4oMini := getTokenEncoder("gpt-4o-mini")
	o3Mini := getTokenEncoder("o3-mini")
	o1Preview := getTokenEncoder("o1-preview")
	require.Same(t, gpt4o, gpt4oMini)
	require.Same(t, gpt4o, o3Mini)
	require.Same(t, gpt4o, o1Preview)

	gpt4 := getTokenEncoder("gpt-4")
	gpt35 := getTokenEncoder("gpt-3.5-turbo")
	unknown := getTokenEncoder("unknown-model-xyz")
	gpt2 := getTokenEncoder("gpt2")
	require.Same(t, defaultTokenEncoder, gpt4)
	require.Same(t, defaultTokenEncoder, gpt35)
	require.Same(t, defaultTokenEncoder, unknown)
	require.Same(t, defaultTokenEncoder, gpt2)

	for i := 0; i < 1000; i++ {
		enc := getTokenEncoder(fmt.Sprintf("custom-unknown-model-%d", i))
		require.Same(t, defaultTokenEncoder, enc)
	}

	tokenEncoderMutex.RLock()
	cacheLen := len(encodingCodecMap)
	tokenEncoderMutex.RUnlock()
	require.LessOrEqual(t, cacheLen, 2)

	require.Greater(t, getTokenNum(gpt4o, "Hello BeefTV tokenizer test!"), 0)
	require.Greater(t, getTokenNum(gpt4, "Hello BeefTV tokenizer test!"), 0)
}
