package dto

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestClaudeTokenCountMeta_ToolResultStringContent(t *testing.T) {
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{"type":"tool_result","tool_use_id":"call_1","content":"tool string result"}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "tool string result")
	require.Empty(t, meta.Files)
}

func TestClaudeTokenCountMeta_ToolResultTextAndBase64Image(t *testing.T) {
	base64Payload := strings.Repeat("A", 4096)
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{
						"type":"tool_result",
						"tool_use_id":"call_1",
						"content":[
							{"type":"text","text":"tool ok"},
							{
								"type":"image",
								"source":{
									"type":"base64",
									"media_type":"image/png",
									"data":"` + base64Payload + `"
								}
							}
						]
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "tool ok")
	require.NotContains(t, meta.CombineText, base64Payload)
	require.NotContains(t, meta.CombineText, `"type":"image"`)
	require.NotContains(t, meta.CombineText, `"media_type"`)
	require.NotContains(t, meta.CombineText, `"source"`)
	require.Len(t, meta.Files, 1)
	require.Equal(t, types.FileTypeImage, meta.Files[0].FileType)
	require.NotNil(t, meta.Files[0].Source)
	require.Equal(t, base64Payload, meta.Files[0].Source.GetRawData())
}

func TestClaudeTokenCountMeta_ToolResultBase64LengthDoesNotInflateText(t *testing.T) {
	shortB64 := strings.Repeat("B", 64)
	longB64 := strings.Repeat("B", 8192)

	build := func(data string) *types.TokenCountMeta {
		payload := `{
			"model":"claude-3-5-sonnet",
			"max_tokens":16,
			"messages":[
				{
					"role":"user",
					"content":[
						{
							"type":"tool_result",
							"tool_use_id":"call_1",
							"content":[
								{"type":"text","text":"same text"},
								{
									"type":"image",
									"source":{
										"type":"base64",
										"media_type":"image/png",
										"data":"` + data + `"
									}
								}
							]
						}
					]
				}
			]
		}`
		var req ClaudeRequest
		require.NoError(t, common.Unmarshal([]byte(payload), &req))
		return req.GetTokenCountMeta()
	}

	shortMeta := build(shortB64)
	longMeta := build(longB64)

	require.Equal(t, shortMeta.CombineText, longMeta.CombineText)
	require.Equal(t, len(shortMeta.CombineText), len(longMeta.CombineText))
	require.Contains(t, shortMeta.CombineText, "same text")
	require.NotContains(t, shortMeta.CombineText, shortB64)
	require.NotContains(t, longMeta.CombineText, longB64)
	require.Len(t, shortMeta.Files, 1)
	require.Len(t, longMeta.Files, 1)
	require.Equal(t, shortB64, shortMeta.Files[0].Source.GetRawData())
	require.Equal(t, longB64, longMeta.Files[0].Source.GetRawData())
}

func TestClaudeTokenCountMeta_ToolResultUnknownStructuredContent(t *testing.T) {
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{
						"type":"tool_result",
						"tool_use_id":"call_1",
						"content":{"status":"ok","count":3,"nested":{"k":"v"}}
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, `"status"`)
	require.Contains(t, meta.CombineText, `"ok"`)
	require.Contains(t, meta.CombineText, `"count"`)
	require.Contains(t, meta.CombineText, `"nested"`)
	require.Empty(t, meta.Files)
}

func TestClaudeTokenCountMeta_ToolResultOrdinarySourceFieldPreserved(t *testing.T) {
	// Business "source" that is not media must remain in CombineText and not
	// produce Files (regression: previously always dropped key "source").
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{
						"type":"tool_result",
						"tool_use_id":"call_1",
						"content":{"source":"database","status":"ok"}
					},
					{
						"type":"tool_result",
						"tool_use_id":"call_2",
						"content":{"source":{"system":"inventory","id":42},"status":"ok"}
					},
					{
						"type":"tool_result",
						"tool_use_id":"call_3",
						"content":{"source":{"url":"https://biz.example/page","data":"biz-payload","id":"biz-1"},"status":"ok"}
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, `"source":"database"`)
	require.Contains(t, meta.CombineText, `"status"`)
	require.Contains(t, meta.CombineText, `"ok"`)
	require.Contains(t, meta.CombineText, `"system":"inventory"`)
	require.Contains(t, meta.CombineText, `"id":42`)
	// Untyped business object with url/data/id must NOT be treated as media.
	require.Contains(t, meta.CombineText, `"url":"https://biz.example/page"`)
	require.Contains(t, meta.CombineText, `"data":"biz-payload"`)
	require.Contains(t, meta.CombineText, `"id":"biz-1"`)
	require.Empty(t, meta.Files)
}

func TestClaudeTokenCountMeta_DocumentTextSourceCountsAsText(t *testing.T) {
	shortText := "short doc text"
	longText := strings.Repeat("L", 4096)
	build := func(data string) *types.TokenCountMeta {
		payload := `{
			"model":"claude-3-5-sonnet",
			"max_tokens":16,
			"messages":[{
				"role":"user",
				"content":[{
					"type":"tool_result",
					"tool_use_id":"call_1",
					"content":[{
						"type":"document",
						"source":{"type":"text","media_type":"text/plain","data":` + mustJSONString(data) + `}
					}]
				}]
			}]
		}`
		var req ClaudeRequest
		require.NoError(t, common.Unmarshal([]byte(payload), &req))
		return req.GetTokenCountMeta()
	}

	shortMeta := build(shortText)
	longMeta := build(longText)
	require.Contains(t, shortMeta.CombineText, shortText)
	require.Contains(t, longMeta.CombineText, longText)
	require.Greater(t, len(longMeta.CombineText), len(shortMeta.CombineText))
	require.Empty(t, shortMeta.Files)
	require.Empty(t, longMeta.Files)
}

func TestClaudeTokenCountMeta_DocumentContentSourceRecurses(t *testing.T) {
	base64Payload := strings.Repeat("K", 1024)
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[{
			"role":"user",
			"content":[{
				"type":"tool_result",
				"tool_use_id":"call_1",
				"content":[{
					"type":"document",
					"source":{
						"type":"content",
						"content":[
							{"type":"text","text":"doc content text"},
							{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + base64Payload + `"}}
						]
					}
				}]
			}]
		}]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "doc content text")
	require.NotContains(t, meta.CombineText, base64Payload)
	require.Len(t, meta.Files, 1)
	require.Equal(t, types.FileTypeImage, meta.Files[0].FileType)
}

func TestClaudeTokenCountMeta_DocumentFileIdConservativeFileMeta(t *testing.T) {
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[{
			"role":"user",
			"content":[{
				"type":"tool_result",
				"tool_use_id":"call_1",
				"content":[{
					"type":"document",
					"source":{"type":"file","file_id":"file_abc123"}
				}]
			}]
		}]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.NotContains(t, meta.CombineText, "file_abc123")
	require.Len(t, meta.Files, 1)
	require.Equal(t, types.FileTypeFile, meta.Files[0].FileType)
	require.NotNil(t, meta.Files[0].Source)
	require.Contains(t, meta.Files[0].Source.GetRawData(), "file_abc123")
	// Identifier-only — must not dump secret-like payload into CombineText.
	require.NotContains(t, meta.CombineText, `"file_id"`)
}

func TestClaudeTokenCountMeta_KnownMediaSourceExtractionFailureConservativeJSON(t *testing.T) {
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[{
			"role":"user",
			"content":[{
				"type":"tool_result",
				"tool_use_id":"call_1",
				"content":[{
					"type":"image",
					"source":{"type":"base64","media_type":"image/png"}
				}]
			}]
		}]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	// Missing data must not silently zero-count; keep source JSON for pre-consume.
	require.Contains(t, meta.CombineText, `"type":"base64"`)
	require.Contains(t, meta.CombineText, `"media_type":"image/png"`)
	require.Empty(t, meta.Files)
}

func mustJSONString(s string) string {
	b, err := common.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestClaudeTokenCountMeta_ToolResultUntypedObjectNestedImageContent(t *testing.T) {
	// Contract: arrays/objects recursively classify typed blocks — including
	// untyped maps that carry a nested content array with image/base64.
	base64Payload := strings.Repeat("J", 4096)
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{
						"type":"tool_result",
						"tool_use_id":"call_1",
						"content":{
							"status":"ok",
							"content":[
								{
									"type":"image",
									"source":{
										"type":"base64",
										"media_type":"image/png",
										"data":"` + base64Payload + `"
									}
								}
							]
						}
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, `"status"`)
	require.Contains(t, meta.CombineText, `"ok"`)
	require.NotContains(t, meta.CombineText, base64Payload)
	require.NotContains(t, meta.CombineText, `"source"`)
	require.NotContains(t, meta.CombineText, `"type":"image"`)
	require.Len(t, meta.Files, 1)
	require.Equal(t, types.FileTypeImage, meta.Files[0].FileType)
	require.Equal(t, base64Payload, meta.Files[0].Source.GetRawData())
}

func TestClaudeTokenCountMeta_ToolResultUnknownTypedStructuredFieldsPreserved(t *testing.T) {
	// Regression: unknown typed maps must NOT route through ClaudeMediaMessage,
	// which drops custom keys like payload/score during Any2Type conversion.
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{
						"type":"tool_result",
						"tool_use_id":"call_1",
						"content":[
							{
								"type":"custom_result",
								"payload":{"status":"ok"},
								"score":7
							}
						]
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, `"type":"custom_result"`)
	require.Contains(t, meta.CombineText, `"payload"`)
	require.Contains(t, meta.CombineText, `"status"`)
	require.Contains(t, meta.CombineText, `"ok"`)
	require.Contains(t, meta.CombineText, `"score"`)
	require.Contains(t, meta.CombineText, "7")
	require.Empty(t, meta.Files)
}

func TestClaudeTokenCountMeta_ToolResultUnknownTypedWithSourceExcludesBase64(t *testing.T) {
	base64Payload := strings.Repeat("E", 4096)
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{
						"type":"tool_result",
						"tool_use_id":"call_1",
						"content":[
							{
								"type":"custom_media",
								"label":"keep-me",
								"source":{
									"type":"base64",
									"media_type":"image/png",
									"data":"` + base64Payload + `"
								}
							}
						]
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, `"type":"custom_media"`)
	require.Contains(t, meta.CombineText, `"label"`)
	require.Contains(t, meta.CombineText, "keep-me")
	require.NotContains(t, meta.CombineText, base64Payload)
	require.NotContains(t, meta.CombineText, `"source"`)
	require.Len(t, meta.Files, 1)
	require.Equal(t, types.FileTypeImage, meta.Files[0].FileType)
	require.Equal(t, base64Payload, meta.Files[0].Source.GetRawData())
}

func TestClaudeTokenCountMeta_ToolResultUnknownTypedNestedContentImage(t *testing.T) {
	// HIGH: unknown wrapper with nested content image must recurse, not marshal base64.
	base64Payload := strings.Repeat("F", 4096)
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{
						"type":"tool_result",
						"tool_use_id":"call_1",
						"content":[
							{
								"type":"custom_wrapper",
								"label":"wrapper-label",
								"meta":{"k":"v"},
								"content":[
									{"type":"text","text":"nested text"},
									{
										"type":"image",
										"source":{
											"type":"base64",
											"media_type":"image/png",
											"data":"` + base64Payload + `"
										}
									}
								]
							}
						]
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, `"type":"custom_wrapper"`)
	require.Contains(t, meta.CombineText, "wrapper-label")
	require.Contains(t, meta.CombineText, `"meta"`)
	require.Contains(t, meta.CombineText, "nested text")
	require.NotContains(t, meta.CombineText, base64Payload)
	require.NotContains(t, meta.CombineText, `"source"`)
	require.NotContains(t, meta.CombineText, `"type":"image"`)
	require.Len(t, meta.Files, 1)
	require.Equal(t, types.FileTypeImage, meta.Files[0].FileType)
	require.Equal(t, base64Payload, meta.Files[0].Source.GetRawData())
}

func TestClaudeTokenCountMeta_ToolResultDocumentSourceIsFileType(t *testing.T) {
	base64Payload := strings.Repeat("G", 2048)
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{
						"type":"tool_result",
						"tool_use_id":"call_1",
						"content":[
							{"type":"text","text":"see document"},
							{
								"type":"document",
								"source":{
									"type":"base64",
									"media_type":"application/pdf",
									"data":"` + base64Payload + `"
								}
							}
						]
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "see document")
	require.NotContains(t, meta.CombineText, base64Payload)
	require.NotContains(t, meta.CombineText, `"source"`)
	require.Len(t, meta.Files, 1)
	require.Equal(t, types.FileTypeFile, meta.Files[0].FileType)
	require.Equal(t, base64Payload, meta.Files[0].Source.GetRawData())
}

func TestClaudeTokenCountMeta_ToolResultEmptyAndMultiImage(t *testing.T) {
	img1 := strings.Repeat("H", 128)
	img2 := strings.Repeat("I", 256)
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{"type":"tool_result","tool_use_id":"empty","content":""},
					{"type":"tool_result","tool_use_id":"nilish","content":null},
					{
						"type":"tool_result",
						"tool_use_id":"multi",
						"content":[
							{"type":"text","text":"two images"},
							{
								"type":"image",
								"source":{"type":"base64","media_type":"image/png","data":"` + img1 + `"}
							},
							{
								"type":"image",
								"source":{"type":"base64","media_type":"image/jpeg","data":"` + img2 + `"}
							}
						]
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "two images")
	require.NotContains(t, meta.CombineText, img1)
	require.NotContains(t, meta.CombineText, img2)
	require.Len(t, meta.Files, 2)
	require.Equal(t, types.FileTypeImage, meta.Files[0].FileType)
	require.Equal(t, types.FileTypeImage, meta.Files[1].FileType)
	require.Equal(t, img1, meta.Files[0].Source.GetRawData())
	require.Equal(t, img2, meta.Files[1].Source.GetRawData())
}

func TestClaudeTokenCountMeta_ToolResultNestedToolResultAndImage(t *testing.T) {
	base64Payload := strings.Repeat("C", 2048)
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{
						"type":"tool_result",
						"tool_use_id":"outer",
						"content":[
							{"type":"text","text":"outer text"},
							{
								"type":"tool_result",
								"tool_use_id":"inner",
								"content":[
									{"type":"text","text":"inner text"},
									{
										"type":"image",
										"source":{
											"type":"base64",
											"media_type":"image/jpeg",
											"data":"` + base64Payload + `"
										}
									}
								]
							}
						]
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "outer text")
	require.Contains(t, meta.CombineText, "inner text")
	require.NotContains(t, meta.CombineText, base64Payload)
	require.Len(t, meta.Files, 1)
	require.Equal(t, types.FileTypeImage, meta.Files[0].FileType)
}

func TestClaudeTokenCountMeta_DirectTextAndImageRemainIntact(t *testing.T) {
	base64Payload := strings.Repeat("D", 512)
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"system":"system prompt",
		"messages":[
			{
				"role":"user",
				"content":[
					{"type":"text","text":"hello direct"},
					{
						"type":"image",
						"source":{
							"type":"base64",
							"media_type":"image/png",
							"data":"` + base64Payload + `"
						}
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "system prompt")
	require.Contains(t, meta.CombineText, "hello direct")
	require.NotContains(t, meta.CombineText, base64Payload)
	require.Len(t, meta.Files, 1)
	require.Equal(t, types.FileTypeImage, meta.Files[0].FileType)
	require.Equal(t, base64Payload, meta.Files[0].Source.GetRawData())
}

func TestClaudeTokenCountMeta_ToolResultSingleImageObjectContent(t *testing.T) {
	payload := `{
		"model":"claude-3-5-sonnet",
		"max_tokens":16,
		"messages":[
			{
				"role":"user",
				"content":[
					{
						"type":"tool_result",
						"tool_use_id":"call_1",
						"content":{
							"type":"image",
							"source":{
								"type":"url",
								"url":"https://example.com/tool.png"
							}
						}
					}
				]
			}
		]
	}`
	var req ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &req))

	meta := req.GetTokenCountMeta()
	require.NotContains(t, meta.CombineText, "https://example.com/tool.png")
	require.NotContains(t, meta.CombineText, `"type":"image"`)
	require.Len(t, meta.Files, 1)
	require.Equal(t, types.FileTypeImage, meta.Files[0].FileType)
	require.Equal(t, "https://example.com/tool.png", meta.Files[0].Source.GetRawData())
}
