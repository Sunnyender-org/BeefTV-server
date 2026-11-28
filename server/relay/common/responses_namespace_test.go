package common

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const namespaceLiteFixture = `{"model":"gpt-6.1-sol","large":9007199254740993,"input":[{"type":"additional_tools","tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent","parameters":{"type":"object","properties":{}}},{"type":"function","name":"send_message"}]},{"type":"namespace","name":"mcp__cua_repl","tools":[{"type":"function","name":"js"}]}]},{"type":"function_call","name":"spawn_agent","namespace":"collaboration","call_id":"call_1","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":"ok"}],"tool_choice":{"type":"function","namespace":"collaboration","name":"send_message"}}`

func namespaceContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	return c
}

func TestResponsesNamespaceFlattenRoundtrip(t *testing.T) {
	c := namespaceContext()
	fixture := strings.Replace(namespaceLiteFixture, `"name":"spawn_agent","parameters"`, `"name":"spawn_agent","namespace":"collaboration","parameters"`, 1)
	body, err := PrepareResponsesNamespaces(c, []byte(fixture), true)
	require.NoError(t, err)
	require.Equal(t, "9007199254740993", gjson.GetBytes(body, "large").Raw)
	require.Equal(t, "collaboration__spawn_agent", gjson.GetBytes(body, "tools.0.name").String())
	require.False(t, gjson.GetBytes(body, "tools.0.namespace").Exists())
	require.Equal(t, "mcp__cua_repl__js", gjson.GetBytes(body, "tools.2.name").String())
	require.Equal(t, "collaboration__spawn_agent", gjson.GetBytes(body, "input.0.name").String())
	require.False(t, gjson.GetBytes(body, "input.0.namespace").Exists())
	require.Equal(t, "collaboration__send_message", gjson.GetBytes(body, "tool_choice.name").String())
	require.Equal(t, "call_1", gjson.GetBytes(body, "input.1.call_id").String())
	response := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"output":[{"type":"function_call","name":"collaboration__spawn_agent","call_id":"call_2","arguments":"{}"}],"usage":{"output_tokens":0}}`))}
	require.NoError(t, RestoreResponsesNamespaces(c, response))
	raw, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, "spawn_agent", gjson.GetBytes(raw, "output.0.name").String())
	require.Equal(t, "collaboration", gjson.GetBytes(raw, "output.0.namespace").String())
	require.Equal(t, "0", gjson.GetBytes(raw, "usage.output_tokens").Raw)
}

func TestResponsesNamespaceNativeRecoveryAndAmbiguity(t *testing.T) {
	for _, test := range []struct{ name, tools, call, expected string }{
		{"Lite unique", `[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}]`, `{"type":"function_call","name":"spawn_agent","namespace":null}`, "collaboration"},
		{"qualified", `[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}]`, `{"type":"function_call","name":"collaboration.spawn_agent"}`, "collaboration"},
		{"wire alias", `[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}]`, `{"type":"function_call","name":"collaboration__spawn_agent"}`, "collaboration"},
		{"explicit is authoritative", `[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}]`, `{"type":"function_call","name":"spawn_agent","namespace":"other"}`, "other"},
		{"two namespaces", `[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]},{"type":"namespace","name":"other","tools":[{"type":"function","name":"spawn_agent"}]}]`, `{"type":"function_call","name":"spawn_agent"}`, ""},
		{"default name collision", `[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]},{"type":"function","name":"spawn_agent"}]`, `{"type":"function_call","name":"spawn_agent"}`, ""},
		{"default alias collision", `[{"type":"function","name":"collaboration__spawn_agent"},{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}]`, `{"type":"function_call","name":"collaboration__spawn_agent"}`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, lite := range []bool{false, true} {
				body := `{"tools":` + test.tools + `,"input":[` + test.call + `]}`
				callPath := "input.0"
				if lite {
					body = `{"input":[{"type":"additional_tools","tools":` + test.tools + `},` + test.call + `]}`
					callPath = "input.1"
				}
				c := namespaceContext()
				got, err := PrepareResponsesNamespaces(c, []byte(body), false)
				require.NoError(t, err)
				require.Equal(t, test.expected, gjson.GetBytes(got, callPath+".namespace").String())
				if test.expected == "collaboration" {
					require.Equal(t, "spawn_agent", gjson.GetBytes(got, callPath+".name").String())
				}
				response := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"output":[` + test.call + `]}`))}
				require.NoError(t, RestoreResponsesNamespaces(c, response))
				raw, err := io.ReadAll(response.Body)
				require.NoError(t, err)
				require.Equal(t, test.expected, gjson.GetBytes(raw, "output.0.namespace").String())
				if test.expected == "collaboration" {
					require.Equal(t, "spawn_agent", gjson.GetBytes(raw, "output.0.name").String())
				}
			}
		})
	}
}

func TestResponsesNamespaceWireCollisionRejected(t *testing.T) {
	for _, tools := range []string{
		`[{"type":"namespace","name":"a","tools":[{"type":"function","name":"b__c"}]},{"type":"namespace","name":"a__b","tools":[{"type":"function","name":"c"}]}]`,
		`[{"type":"function","name":"collaboration__spawn_agent"},{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}]`,
	} {
		_, err := PrepareResponsesNamespaces(namespaceContext(), []byte(`{"tools":`+tools+`}`), true)
		require.ErrorContains(t, err, "collision")
		_, err = PrepareResponsesNamespaces(namespaceContext(), []byte(`{"tools":`+tools+`}`), false)
		require.NoError(t, err, "native namespaces do not need flattened aliases")
	}
}

func TestResponsesNamespaceAllowedToolsAndLongNames(t *testing.T) {
	body := strings.Replace(namespaceLiteFixture, `"tool_choice":{"type":"function","namespace":"collaboration","name":"send_message"}`, `"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","namespace":"collaboration","name":"send_message"}]}`, 1)
	got, err := PrepareResponsesNamespaces(namespaceContext(), []byte(body), true)
	require.NoError(t, err)
	require.Equal(t, "collaboration__send_message", gjson.GetBytes(got, "tool_choice.tools.0.name").String())
	require.False(t, gjson.GetBytes(got, "tool_choice.tools.0.namespace").Exists())
	body = strings.ReplaceAll(namespaceLiteFixture, "collaboration", strings.Repeat("long_namespace", 8))
	c := namespaceContext()
	got, err = PrepareResponsesNamespaces(c, []byte(body), true)
	require.NoError(t, err)
	alias := gjson.GetBytes(got, "tools.0.name").String()
	require.LessOrEqual(t, len(alias), 64)
	require.Equal(t, alias, gjson.GetBytes(got, "input.0.name").String())
}

func TestResponsesNamespaceNoDeclarationIsBytePreservingAndResetsAttempt(t *testing.T) {
	c := namespaceContext()
	_, err := PrepareResponsesNamespaces(c, []byte(namespaceLiteFixture), true)
	require.NoError(t, err)
	body := []byte(`{ "input": [{"type":"function_call","name":"spawn_agent"}], "number":9007199254740993 }`)
	got, err := PrepareResponsesNamespaces(c, body, false)
	require.NoError(t, err)
	require.Equal(t, body, got)
	response := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"output":[{"type":"function_call","name":"collaboration__spawn_agent"}]}`))}
	original := response.Body
	require.NoError(t, RestoreResponsesNamespaces(c, response))
	require.Equal(t, original, response.Body, "retry must not reuse the previous provider's namespace index")
}

func TestResponsesNamespaceSSERestoresAllCallEvents(t *testing.T) {
	c := namespaceContext()
	_, err := PrepareResponsesNamespaces(c, []byte(namespaceLiteFixture), true)
	require.NoError(t, err)
	sse := "event: response.output_item.added\n" +
		"data: " + `{"type":"response.output_item.added","item":{"type":"function_call","name":"collaboration__spawn_agent","arguments":"{}"}}` + "\n\n" +
		"data: " + `{"type":"response.output_item.done","item":{"type":"function_call","name":"mcp__cua_repl__js"}}` + "\n\n" +
		"data: " + `{"type":"response.completed","response":{"output":[{"type":"function_call","name":"collaboration__send_message"}],"usage":{"input_tokens":10}}}` + "\n\n" + "data: [DONE]\n\n"
	closed := false
	response := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: &namespaceCloseReader{Reader: strings.NewReader(sse), closed: &closed}}
	require.NoError(t, RestoreResponsesNamespaces(c, response))
	raw, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"name":"spawn_agent","arguments":"{}","namespace":"collaboration"`)
	require.Contains(t, string(raw), `"name":"js","namespace":"mcp__cua_repl"`)
	require.Contains(t, string(raw), `"name":"send_message","namespace":"collaboration"`)
	require.Contains(t, string(raw), "data: [DONE]\n\n")
	require.NoError(t, response.Body.Close())
	require.True(t, closed)
}

type namespaceCloseReader struct {
	io.Reader
	closed *bool
}

func (reader *namespaceCloseReader) Close() error { *reader.closed = true; return nil }
