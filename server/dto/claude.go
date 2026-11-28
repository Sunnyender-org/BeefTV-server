package dto

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

type ClaudeMetadata struct {
	UserId string `json:"user_id"`
}

type ClaudeMediaMessage struct {
	Type         string               `json:"type,omitempty"`
	Text         *string              `json:"text,omitempty"`
	Model        string               `json:"model,omitempty"`
	Source       *ClaudeMessageSource `json:"source,omitempty"`
	Usage        *ClaudeUsage         `json:"usage,omitempty"`
	StopReason   *string              `json:"stop_reason,omitempty"`
	PartialJson  *string              `json:"partial_json,omitempty"`
	Role         string               `json:"role,omitempty"`
	Thinking     *string              `json:"thinking,omitempty"`
	Signature    string               `json:"signature,omitempty"`
	Delta        string               `json:"delta,omitempty"`
	CacheControl json.RawMessage      `json:"cache_control,omitempty"`
	// tool_calls
	Id        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Input     any    `json:"input,omitempty"`
	Content   any    `json:"content,omitempty"`
	ToolUseId string `json:"tool_use_id,omitempty"`
}

func (c *ClaudeMediaMessage) SetText(s string) {
	c.Text = &s
}

func (c *ClaudeMediaMessage) GetText() string {
	if c.Text == nil {
		return ""
	}
	return *c.Text
}

func (c *ClaudeMediaMessage) IsStringContent() bool {
	if c.Content == nil {
		return false
	}
	_, ok := c.Content.(string)
	if ok {
		return true
	}
	return false
}

func (c *ClaudeMediaMessage) GetStringContent() string {
	if c.Content == nil {
		return ""
	}
	switch c.Content.(type) {
	case string:
		return c.Content.(string)
	case []any:
		var contentStr string
		for _, contentItem := range c.Content.([]any) {
			contentMap, ok := contentItem.(map[string]any)
			if !ok {
				continue
			}
			if contentMap["type"] == ContentTypeText {
				if subStr, ok := contentMap["text"].(string); ok {
					contentStr += subStr
				}
			}
		}
		return contentStr
	}

	return ""
}

func (c *ClaudeMediaMessage) GetJsonRowString() string {
	jsonContent, _ := common.Marshal(c)
	return string(jsonContent)
}

func (c *ClaudeMediaMessage) SetContent(content any) {
	c.Content = content
}

func (c *ClaudeMediaMessage) ParseMediaContent() []ClaudeMediaMessage {
	mediaContent, _ := common.Any2Type[[]ClaudeMediaMessage](c.Content)
	return mediaContent
}

func (m *ClaudeMediaMessage) ToFileSource() types.FileSource {
	if m.Source == nil {
		return nil
	}
	data := m.Source.Url
	if data == "" {
		data = common.Interface2String(m.Source.Data)
	}
	if data == "" {
		return nil
	}
	return types.NewFileSourceFromData(data, m.Source.MediaType)
}

type ClaudeMessageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type,omitempty"`
	Data      any    `json:"data,omitempty"`
	Url       string `json:"url,omitempty"`
	// Content holds nested content blocks for document source type=content.
	Content any `json:"content,omitempty"`
	// FileId is the Anthropic Files API id for source type=file.
	FileId string `json:"file_id,omitempty"`
}

type ClaudeMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func (c *ClaudeMessage) IsStringContent() bool {
	if c.Content == nil {
		return false
	}
	_, ok := c.Content.(string)
	return ok
}

func (c *ClaudeMessage) GetStringContent() string {
	if c.Content == nil {
		return ""
	}
	switch c.Content.(type) {
	case string:
		return c.Content.(string)
	case []any:
		var contentStr string
		for _, contentItem := range c.Content.([]any) {
			contentMap, ok := contentItem.(map[string]any)
			if !ok {
				continue
			}
			if contentMap["type"] == ContentTypeText {
				if subStr, ok := contentMap["text"].(string); ok {
					contentStr += subStr
				}
			}
		}
		return contentStr
	}

	return ""
}

func (c *ClaudeMessage) SetStringContent(content string) {
	c.Content = content
}

func (c *ClaudeMessage) SetContent(content any) {
	c.Content = content
}

func (c *ClaudeMessage) ParseContent() ([]ClaudeMediaMessage, error) {
	return common.Any2Type[[]ClaudeMediaMessage](c.Content)
}

type Tool struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description,omitempty"`
	InputSchema map[string]interface{} `json:"input_schema"`
}

type InputSchema struct {
	Type       string `json:"type"`
	Properties any    `json:"properties,omitempty"`
	Required   any    `json:"required,omitempty"`
}

type ClaudeWebSearchTool struct {
	Type         string                       `json:"type"`
	Name         string                       `json:"name"`
	MaxUses      int                          `json:"max_uses,omitempty"`
	UserLocation *ClaudeWebSearchUserLocation `json:"user_location,omitempty"`
}

type ClaudeWebSearchUserLocation struct {
	Type     string `json:"type"`
	Timezone string `json:"timezone,omitempty"`
	Country  string `json:"country,omitempty"`
	Region   string `json:"region,omitempty"`
	City     string `json:"city,omitempty"`
}

type ClaudeToolChoice struct {
	Type                   string `json:"type"`
	Name                   string `json:"name,omitempty"`
	DisableParallelToolUse bool   `json:"disable_parallel_tool_use,omitempty"`
}

type ClaudeRequest struct {
	Model    string          `json:"model"`
	Prompt   string          `json:"prompt,omitempty"`
	System   any             `json:"system,omitempty"`
	Messages []ClaudeMessage `json:"messages,omitempty"`
	// InferenceGeo controls Claude data residency region.
	// This field is filtered by default and can be enabled via channel setting allow_inference_geo.
	InferenceGeo      string          `json:"inference_geo,omitempty"`
	MaxTokens         *uint           `json:"max_tokens,omitempty"`
	MaxTokensToSample *uint           `json:"max_tokens_to_sample,omitempty"`
	StopSequences     []string        `json:"stop_sequences,omitempty"`
	Temperature       *float64        `json:"temperature,omitempty"`
	TopP              *float64        `json:"top_p,omitempty"`
	TopK              *int            `json:"top_k,omitempty"`
	Stream            *bool           `json:"stream,omitempty"`
	Tools             any             `json:"tools,omitempty"`
	Safeguards        json.RawMessage `json:"safeguards,omitempty"`
	ContextManagement json.RawMessage `json:"context_management,omitempty"`
	OutputConfig      json.RawMessage `json:"output_config,omitempty"`
	OutputFormat      json.RawMessage `json:"output_format,omitempty"`
	Container         json.RawMessage `json:"container,omitempty"`
	ToolChoice        any             `json:"tool_choice,omitempty"`
	Thinking          *Thinking       `json:"thinking,omitempty"`
	McpServers        json.RawMessage `json:"mcp_servers,omitempty"`
	Metadata          json.RawMessage `json:"metadata,omitempty"`
	// ServiceTier specifies upstream service level and may affect billing.
	// This field is filtered by default and can be enabled via channel setting allow_service_tier.
	ServiceTier string `json:"service_tier,omitempty"`
}

// OutputConfigForEffort just for extract effort
type OutputConfigForEffort struct {
	Effort string `json:"effort,omitempty"`
}

func (c *ClaudeRequest) GetTokenCountMeta() *types.TokenCountMeta {
	maxTokens := 0
	if c.MaxTokens != nil {
		maxTokens = int(*c.MaxTokens)
	}
	var tokenCountMeta = types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
		MaxTokens: maxTokens,
	}

	var texts = make([]string, 0)
	var fileMeta = make([]*types.FileMeta, 0)

	// system
	if c.System != nil {
		if c.IsStringSystem() {
			sys := c.GetStringSystem()
			if sys != "" {
				texts = append(texts, sys)
			}
		} else {
			systemMedia := c.ParseSystem()
			for _, media := range systemMedia {
				switch media.Type {
				case "text":
					texts = append(texts, media.GetText())
				case "image":
					if source := media.ToFileSource(); source != nil {
						fileMeta = append(fileMeta, &types.FileMeta{
							FileType: types.FileTypeImage,
							Source:   source,
						})
					}
				}
			}
		}
	}

	// messages
	for _, message := range c.Messages {
		tokenCountMeta.MessagesCount++
		texts = append(texts, message.Role)
		if message.IsStringContent() {
			content := message.GetStringContent()
			if content != "" {
				texts = append(texts, content)
			}
			continue
		}

		content, _ := message.ParseContent()
		for _, media := range content {
			switch media.Type {
			case "text":
				texts = append(texts, media.GetText())
			case "image", "document":
				defaultFT := types.FileTypeImage
				if media.Type == "document" {
					defaultFT = types.FileTypeFile
				}
				appendClaudeTypedMediaSource(media.Source, defaultFT, &texts, &fileMeta)
			case "tool_use":
				if media.Name != "" {
					texts = append(texts, media.Name)
				}
				if media.Input != nil {
					b, _ := common.Marshal(media.Input)
					texts = append(texts, string(b))
				}
			case "tool_result":
				// Classify tool_result content recursively so image/base64 blocks
				// become FileMeta (media-token path) instead of CombineText tokens.
				appendClaudeTokenCountContent(media.Content, &texts, &fileMeta)
			}
		}
	}

	// tools
	if c.Tools != nil {
		tools := c.GetTools()
		normalTools, webSearchTools := ProcessTools(tools)
		if normalTools != nil {
			for _, t := range normalTools {
				tokenCountMeta.ToolsCount++
				if t.Name != "" {
					texts = append(texts, t.Name)
				}
				if t.Description != "" {
					texts = append(texts, t.Description)
				}
				if t.InputSchema != nil {
					b, _ := common.Marshal(t.InputSchema)
					texts = append(texts, string(b))
				}
			}
		}
		if webSearchTools != nil {
			for _, t := range webSearchTools {
				tokenCountMeta.ToolsCount++
				if t.Name != "" {
					texts = append(texts, t.Name)
				}
				if t.UserLocation != nil {
					b, _ := common.Marshal(t.UserLocation)
					texts = append(texts, string(b))
				}
			}
		}
	}

	tokenCountMeta.CombineText = strings.Join(texts, "\n")
	tokenCountMeta.Files = fileMeta
	return &tokenCountMeta
}

// appendClaudeTokenCountContent recursively classifies Claude content for token
// pre-consume: text → CombineText; media sources → FileMeta or text by variant;
// nested content is walked so binary payload bytes never enter CombineText.
func appendClaudeTokenCountContent(content any, texts *[]string, fileMeta *[]*types.FileMeta) {
	if content == nil {
		return
	}
	switch v := content.(type) {
	case string:
		if v != "" {
			*texts = append(*texts, v)
		}
	case []byte:
		if len(v) > 0 {
			*texts = append(*texts, string(v))
		}
	case ClaudeMediaMessage:
		appendClaudeMediaTokenCount(v, texts, fileMeta)
	case *ClaudeMediaMessage:
		if v != nil {
			appendClaudeMediaTokenCount(*v, texts, fileMeta)
		}
	case []ClaudeMediaMessage:
		for i := range v {
			appendClaudeMediaTokenCount(v[i], texts, fileMeta)
		}
	case []any:
		for _, item := range v {
			appendClaudeTokenCountContent(item, texts, fileMeta)
		}
	case map[string]any:
		appendClaudeMapTokenCount(v, texts, fileMeta)
	default:
		appendClaudeTokenCountJSON(content, texts)
	}
}

func appendClaudeMapTokenCount(m map[string]any, texts *[]string, fileMeta *[]*types.FileMeta) {
	if m == nil {
		return
	}
	switch m["type"] {
	case "text":
		if text, ok := m["text"].(string); ok && text != "" {
			*texts = append(*texts, text)
		}
	case "image":
		appendClaudeTypedMediaSource(m["source"], types.FileTypeImage, texts, fileMeta)
	case "document":
		appendClaudeTypedMediaSource(m["source"], types.FileTypeFile, texts, fileMeta)
	case "tool_result":
		appendClaudeTokenCountContent(m["content"], texts, fileMeta)
	case "tool_use":
		if name, ok := m["name"].(string); ok && name != "" {
			*texts = append(*texts, name)
		}
		if input := m["input"]; input != nil {
			appendClaudeTokenCountJSON(input, texts)
		}
	default:
		appendClaudeObjectFieldsTokenCount(m, texts, fileMeta)
	}
}

func appendClaudeMediaTokenCount(media ClaudeMediaMessage, texts *[]string, fileMeta *[]*types.FileMeta) {
	switch media.Type {
	case "text":
		if text := media.GetText(); text != "" {
			*texts = append(*texts, text)
		}
	case "image":
		appendClaudeTypedMediaSource(media.Source, types.FileTypeImage, texts, fileMeta)
	case "document":
		appendClaudeTypedMediaSource(media.Source, types.FileTypeFile, texts, fileMeta)
	case "tool_result":
		appendClaudeTokenCountContent(media.Content, texts, fileMeta)
	case "tool_use":
		if media.Name != "" {
			*texts = append(*texts, media.Name)
		}
		if media.Input != nil {
			appendClaudeTokenCountJSON(media.Input, texts)
		}
	default:
		if media.Source != nil {
			appendClaudeTypedMediaSource(media.Source, types.FileTypeFile, texts, fileMeta)
		}
		if text := media.GetText(); text != "" {
			*texts = append(*texts, text)
		}
		if media.Name != "" {
			*texts = append(*texts, media.Name)
		}
		if media.Input != nil {
			appendClaudeTokenCountJSON(media.Input, texts)
		}
		if media.Content != nil {
			appendClaudeTokenCountContent(media.Content, texts, fileMeta)
		} else if media.Source == nil && media.Text == nil && media.Name == "" && media.Input == nil &&
			(media.Type != "" || media.ToolUseId != "" || media.Id != "") {
			appendClaudeTokenCountJSON(media, texts)
		}
	}
}

// appendClaudeObjectFieldsTokenCount preserves ordinary fields, peels only
// recognized Claude media sources, and recurses nested content.
func appendClaudeObjectFieldsTokenCount(m map[string]any, texts *[]string, fileMeta *[]*types.FileMeta) {
	rest := make(map[string]any, len(m))
	var nested any
	hasNested := false
	for k, v := range m {
		switch k {
		case "source":
			// Strip only recognized Claude media source shapes (type base64/url/text/content/file).
			// Business objects with url/data/id keys must remain intact.
			if v != nil && isRecognizedClaudeMediaSource(v) &&
				appendClaudeMediaBlockSource(v, types.FileTypeFile, texts, fileMeta) {
				continue
			}
			rest[k] = v
		case "content":
			hasNested = true
			nested = v
		default:
			rest[k] = v
		}
	}
	if len(rest) > 0 {
		appendClaudeTokenCountJSON(rest, texts)
	}
	if hasNested {
		appendClaudeTokenCountContent(nested, texts, fileMeta)
	}
}

// appendClaudeTypedMediaSource handles image/document sources. On extraction
// failure for a present source, conservatively appends source JSON (never silent zero).
func appendClaudeTypedMediaSource(sourceRaw any, defaultFT types.FileType, texts *[]string, fileMeta *[]*types.FileMeta) {
	if sourceRaw == nil {
		return
	}
	if appendClaudeMediaBlockSource(sourceRaw, defaultFT, texts, fileMeta) {
		return
	}
	appendClaudeTokenCountJSON(sourceRaw, texts)
}

// appendClaudeMediaBlockSource classifies one Claude document/image source variant.
// Returns true when the source was recognized and accounted for.
func appendClaudeMediaBlockSource(sourceRaw any, defaultFT types.FileType, texts *[]string, fileMeta *[]*types.FileMeta) bool {
	if sourceRaw == nil || !isRecognizedClaudeMediaSource(sourceRaw) {
		return false
	}

	srcType, mediaType, data, url, fileID, content := claudeMediaSourceFields(sourceRaw)
	switch {
	case srcType == "content":
		appendClaudeTokenCountContent(content, texts, fileMeta)
		return true
	case srcType == "text" || strings.EqualFold(mediaType, "text/plain"):
		// Plain-text document source counts as text tokens, never FileMeta.
		if data != "" {
			*texts = append(*texts, data)
			return true
		}
		appendClaudeTokenCountJSON(sourceRaw, texts)
		return true
	case srcType == "file" || srcType == "file_id":
		// Files API: identifier-only FileMeta so estimator applies non-zero file tokens
		// without putting file bytes into CombineText.
		id := fileID
		if id == "" {
			id = data
		}
		if id == "" {
			id = url
		}
		if id != "" {
			*fileMeta = append(*fileMeta, &types.FileMeta{
				FileType: types.FileTypeFile,
				Source:   types.NewFileSourceFromData("claude-file:"+id, "application/octet-stream"),
			})
			return true
		}
		appendClaudeTokenCountJSON(sourceRaw, texts)
		return true
	case srcType == "base64", srcType == "url":
		payload := url
		if payload == "" {
			payload = data
		}
		if payload != "" {
			ft := claudeFileTypeFromMediaType(mediaType, defaultFT)
			*fileMeta = append(*fileMeta, &types.FileMeta{
				FileType: ft,
				Source:   types.NewFileSourceFromData(payload, mediaType),
			})
			return true
		}
		appendClaudeTokenCountJSON(sourceRaw, texts)
		return true
	default:
		return false
	}
}

func isRecognizedClaudeMediaSource(sourceRaw any) bool {
	srcType, _, _, _, _, _ := claudeMediaSourceFields(sourceRaw)
	switch srcType {
	case "base64", "url", "text", "content", "file", "file_id":
		return true
	default:
		return false
	}
}

func claudeMediaSourceFields(sourceRaw any) (srcType, mediaType, data, url, fileID string, content any) {
	switch s := sourceRaw.(type) {
	case map[string]any:
		srcType, _ = s["type"].(string)
		mediaType, _ = s["media_type"].(string)
		url, _ = s["url"].(string)
		fileID, _ = s["file_id"].(string)
		if fileID == "" {
			fileID, _ = s["id"].(string)
		}
		data = common.Interface2String(s["data"])
		content = s["content"]
	case *ClaudeMessageSource:
		if s == nil {
			return
		}
		srcType, mediaType, data, url, fileID, content = s.Type, s.MediaType, common.Interface2String(s.Data), s.Url, s.FileId, s.Content
	case ClaudeMessageSource:
		srcType, mediaType, data, url, fileID, content = s.Type, s.MediaType, common.Interface2String(s.Data), s.Url, s.FileId, s.Content
	default:
		if converted, err := common.Any2Type[ClaudeMessageSource](sourceRaw); err == nil {
			srcType, mediaType, data, url, fileID, content = converted.Type, converted.MediaType, common.Interface2String(converted.Data), converted.Url, converted.FileId, converted.Content
		}
	}
	srcType = strings.ToLower(strings.TrimSpace(srcType))
	return
}

func claudeFileTypeFromMediaType(mediaType string, defaultType types.FileType) types.FileType {
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	switch {
	case mt == "":
		return defaultType
	case strings.HasPrefix(mt, "image/"):
		return types.FileTypeImage
	case strings.HasPrefix(mt, "audio/"):
		return types.FileTypeAudio
	case strings.HasPrefix(mt, "video/"):
		return types.FileTypeVideo
	default:
		return types.FileTypeFile
	}
}

func appendClaudeTokenCountJSON(v any, texts *[]string) {
	if v == nil {
		return
	}
	b, err := common.Marshal(v)
	if err != nil || len(b) == 0 {
		return
	}
	if s := string(b); s != "null" {
		*texts = append(*texts, s)
	}
}

func (c *ClaudeRequest) IsStream(ctx *gin.Context) bool {
	if c.Stream == nil {
		return false
	}
	return *c.Stream
}

func (c *ClaudeRequest) SetModelName(modelName string) {
	if modelName != "" {
		c.Model = modelName
	}
}

func (c *ClaudeRequest) SearchToolNameByToolCallId(toolCallId string) string {
	for _, message := range c.Messages {
		content, _ := message.ParseContent()
		for _, mediaMessage := range content {
			if mediaMessage.Id == toolCallId {
				return mediaMessage.Name
			}
		}
	}
	return ""
}

// AddTool 添加工具到请求中
func (c *ClaudeRequest) AddTool(tool any) {
	if c.Tools == nil {
		c.Tools = make([]any, 0)
	}

	switch tools := c.Tools.(type) {
	case []any:
		c.Tools = append(tools, tool)
	default:
		// 如果Tools不是[]any类型，重新初始化为[]any
		c.Tools = []any{tool}
	}
}

// GetTools 获取工具列表
func (c *ClaudeRequest) GetTools() []any {
	if c.Tools == nil {
		return nil
	}

	switch tools := c.Tools.(type) {
	case []any:
		return tools
	default:
		return nil
	}
}

func (c *ClaudeRequest) GetEfforts() string {
	var OutputConfig OutputConfigForEffort
	if err := common.Unmarshal(c.OutputConfig, &OutputConfig); err == nil {
		effort := OutputConfig.Effort
		return effort
	}
	return ""
}

// ProcessTools 处理工具列表，支持类型断言
func ProcessTools(tools []any) ([]*Tool, []*ClaudeWebSearchTool) {
	var normalTools []*Tool
	var webSearchTools []*ClaudeWebSearchTool

	for _, tool := range tools {
		switch t := tool.(type) {
		case *Tool:
			normalTools = append(normalTools, t)
		case *ClaudeWebSearchTool:
			webSearchTools = append(webSearchTools, t)
		case Tool:
			normalTools = append(normalTools, &t)
		case ClaudeWebSearchTool:
			webSearchTools = append(webSearchTools, &t)
		default:
			// 未知类型，跳过
			continue
		}
	}

	return normalTools, webSearchTools
}

type Thinking struct {
	Type         string `json:"type,omitempty"`
	BudgetTokens *int   `json:"budget_tokens,omitempty"`
	Display      string `json:"display,omitempty"`
}

func (c *Thinking) GetBudgetTokens() int {
	if c.BudgetTokens == nil {
		return 0
	}
	return *c.BudgetTokens
}

func (c *ClaudeRequest) IsStringSystem() bool {
	_, ok := c.System.(string)
	return ok
}

func (c *ClaudeRequest) GetStringSystem() string {
	if c.IsStringSystem() {
		return c.System.(string)
	}
	return ""
}

func (c *ClaudeRequest) SetStringSystem(system string) {
	c.System = system
}

func (c *ClaudeRequest) ParseSystem() []ClaudeMediaMessage {
	mediaContent, _ := common.Any2Type[[]ClaudeMediaMessage](c.System)
	return mediaContent
}

type ClaudeErrorWithStatusCode struct {
	Error      types.ClaudeError `json:"error"`
	StatusCode int               `json:"status_code"`
	LocalError bool
}

type ClaudeResponse struct {
	Id           string               `json:"id,omitempty"`
	Type         string               `json:"type"`
	Role         string               `json:"role,omitempty"`
	Content      []ClaudeMediaMessage `json:"content,omitempty"`
	Completion   string               `json:"completion,omitempty"`
	StopReason   string               `json:"stop_reason,omitempty"`
	Model        string               `json:"model,omitempty"`
	Error        any                  `json:"error,omitempty"`
	Usage        *ClaudeUsage         `json:"usage,omitempty"`
	Index        *int                 `json:"index,omitempty"`
	ContentBlock *ClaudeMediaMessage  `json:"content_block,omitempty"`
	Delta        *ClaudeMediaMessage  `json:"delta,omitempty"`
	Message      *ClaudeMediaMessage  `json:"message,omitempty"`
}

// set index
func (c *ClaudeResponse) SetIndex(i int) {
	c.Index = &i
}

// get index
func (c *ClaudeResponse) GetIndex() int {
	if c.Index == nil {
		return 0
	}
	return *c.Index
}

// GetClaudeError 从动态错误类型中提取ClaudeError结构
func (c *ClaudeResponse) GetClaudeError() *types.ClaudeError {
	if c.Error == nil {
		return nil
	}

	switch err := c.Error.(type) {
	case types.ClaudeError:
		return &err
	case *types.ClaudeError:
		return err
	case map[string]interface{}:
		// 处理从JSON解析来的map结构
		claudeErr := &types.ClaudeError{}
		if errType, ok := err["type"].(string); ok {
			claudeErr.Type = errType
		}
		if errMsg, ok := err["message"].(string); ok {
			claudeErr.Message = errMsg
		}
		return claudeErr
	case string:
		// 处理简单字符串错误
		return &types.ClaudeError{
			Type:    "upstream_error",
			Message: err,
		}
	default:
		// 未知类型，尝试转换为字符串
		return &types.ClaudeError{
			Type:    "unknown_upstream_error",
			Message: fmt.Sprintf("unknown_error: %v", err),
		}
	}
}

type ClaudeUsage struct {
	InputTokens              int                       `json:"input_tokens"`
	CacheCreationInputTokens int                       `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int                       `json:"cache_read_input_tokens"`
	OutputTokens             int                       `json:"output_tokens"`
	CacheCreation            *ClaudeCacheCreationUsage `json:"cache_creation,omitempty"`
	// claude cache 1h
	ClaudeCacheCreation5mTokens int                  `json:"claude_cache_creation_5_m_tokens"`
	ClaudeCacheCreation1hTokens int                  `json:"claude_cache_creation_1_h_tokens"`
	ServerToolUse               *ClaudeServerToolUse `json:"server_tool_use,omitempty"`
}

type ClaudeCacheCreationUsage struct {
	Ephemeral5mInputTokens int `json:"ephemeral_5m_input_tokens,omitempty"`
	Ephemeral1hInputTokens int `json:"ephemeral_1h_input_tokens,omitempty"`
}

func (u *ClaudeUsage) GetCacheCreation5mTokens() int {
	if u == nil || u.CacheCreation == nil {
		return 0
	}
	return u.CacheCreation.Ephemeral5mInputTokens
}

func (u *ClaudeUsage) GetCacheCreation1hTokens() int {
	if u == nil || u.CacheCreation == nil {
		return 0
	}
	return u.CacheCreation.Ephemeral1hInputTokens
}

func (u *ClaudeUsage) GetCacheCreationTotalTokens() int {
	if u == nil {
		return 0
	}
	if u.CacheCreationInputTokens > 0 {
		return u.CacheCreationInputTokens
	}
	return u.GetCacheCreation5mTokens() + u.GetCacheCreation1hTokens()
}

type ClaudeServerToolUse struct {
	WebSearchRequests int `json:"web_search_requests"`
}
