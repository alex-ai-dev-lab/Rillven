package responsebridge

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponsesStreamEmitterProducesTerminalEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(common.RequestIdKey, "bridge-test")
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, OriginModelName: "test-model"}

	textChunk := &dto.ChatCompletionsStreamResponse{
		Id:      "chatcmpl-bridge",
		Object:  "chat.completion.chunk",
		Created: 123,
		Model:   "test-model",
		Choices: []dto.ChatCompletionsStreamResponseChoice{{Index: 0, Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Role: "assistant"}}},
	}
	textChunk.Choices[0].Delta.SetContentString("hello")
	require.NoError(t, EmitChatChunk(c, info, textChunk))

	index := 0
	toolChunk := &dto.ChatCompletionsStreamResponse{
		Id:      "chatcmpl-bridge",
		Created: 123,
		Model:   "test-model",
		Choices: []dto.ChatCompletionsStreamResponseChoice{{
			Index: 0,
			Delta: dto.ChatCompletionsStreamResponseChoiceDelta{ToolCalls: []dto.ToolCallResponse{{
				Index: &index,
				ID:    "call_1",
				Type:  "function",
				Function: dto.FunctionResponse{
					Name:      "lookup",
					Arguments: `{"id":`,
				},
			}}},
		}},
	}
	require.NoError(t, EmitChatChunk(c, info, toolChunk))
	toolChunk.Choices[0].Delta.ToolCalls[0].ID = ""
	toolChunk.Choices[0].Delta.ToolCalls[0].Function.Name = ""
	toolChunk.Choices[0].Delta.ToolCalls[0].Function.Arguments = "1}"
	require.NoError(t, EmitChatChunk(c, info, toolChunk))
	require.NoError(t, CompleteChatStream(c, info, &dto.Usage{PromptTokens: 2, CompletionTokens: 3, TotalTokens: 5}, "tool_calls"))

	body := recorder.Body.String()
	require.Contains(t, body, "event: response.created")
	require.Contains(t, body, "event: response.output_text.delta")
	require.Contains(t, body, "event: response.function_call_arguments.delta")
	require.Contains(t, body, "event: response.completed")
	require.Contains(t, body, `"arguments":"{\"id\":1}"`)
	require.False(t, strings.Contains(body, "chat.completion.chunk"))
	requireOutputItemStatuses(t, body, "completed")
}

func TestResponsesStreamEmitterRestoresNamespaceInLifecycleAndTerminal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(common.RequestIdKey, "namespace-bridge-test")
	openaicompat.SetResponsesBridgeToolMapping(c, openaicompat.ResponsesBridgeToolMapping{NamespaceTools: map[string]openaicompat.ResponsesNamespaceToolName{
		"team__send": {Namespace: "team", Name: "send"},
	}})
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, OriginModelName: "test-model"}
	index := 0
	chunk := &dto.ChatCompletionsStreamResponse{Id: "chatcmpl-namespace", Model: "test-model", Choices: []dto.ChatCompletionsStreamResponseChoice{{Index: 0, Delta: dto.ChatCompletionsStreamResponseChoiceDelta{ToolCalls: []dto.ToolCallResponse{{
		Index: &index, ID: "call_1", Type: "function", Function: dto.FunctionResponse{Name: "team__send", Arguments: `{}`},
	}}}}}}
	require.NoError(t, EmitChatChunk(c, info, chunk))
	require.NoError(t, CompleteChatStream(c, info, &dto.Usage{TotalTokens: 1}, "tool_calls"))

	body := recorder.Body.String()
	require.Equal(t, 3, strings.Count(body, `"namespace":"team"`), "added, done, and terminal output must all restore namespace")
	require.NotContains(t, body, `"name":"team__send"`)
}

func TestResponsesStreamEmitterMapsLengthToIncompleteReason(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(common.RequestIdKey, "incomplete-bridge-test")
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, OriginModelName: "test-model"}

	chunk := &dto.ChatCompletionsStreamResponse{
		Id:      "chatcmpl-incomplete",
		Created: 123,
		Model:   "test-model",
		Choices: []dto.ChatCompletionsStreamResponseChoice{{Index: 0, Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Role: "assistant"}}},
	}
	chunk.Choices[0].Delta.SetContentString("partial")
	require.NoError(t, EmitChatChunk(c, info, chunk))
	require.NoError(t, CompleteChatStream(c, info, &dto.Usage{PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3}, "length"))

	body := recorder.Body.String()
	require.Contains(t, body, "event: response.incomplete")
	require.Contains(t, body, `"status":"incomplete"`)
	require.Contains(t, body, `"incomplete_details":{"reason":"max_output_tokens"}`)
	require.NotContains(t, body, `"incomplete_details":{"reasoning":`)
	requireOutputItemStatuses(t, body, "incomplete")
}

func TestResponsesStreamEmitterMapsContentFilterToIncompleteReason(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(common.RequestIdKey, "content-filter-bridge-test")
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, OriginModelName: "test-model"}

	chunk := &dto.ChatCompletionsStreamResponse{
		Id:      "chatcmpl-content-filter",
		Created: 123,
		Model:   "test-model",
		Choices: []dto.ChatCompletionsStreamResponseChoice{{Index: 0, Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Role: "assistant"}}},
	}
	chunk.Choices[0].Delta.SetContentString("filtered")
	require.NoError(t, EmitChatChunk(c, info, chunk))
	require.NoError(t, CompleteChatStream(c, info, &dto.Usage{PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3}, constant.FinishReasonContentFilter))

	body := recorder.Body.String()
	require.Contains(t, body, "event: response.incomplete")
	require.NotContains(t, body, "event: response.failed")
	require.Contains(t, body, `"status":"incomplete"`)
	require.Contains(t, body, `"incomplete_details":{"reason":"content_filter"}`)
	requireOutputItemStatuses(t, body, "incomplete")
}

func requireOutputItemStatuses(t *testing.T, body string, expected string) {
	t.Helper()
	count := 0
	for _, frame := range strings.Split(body, "\n\n") {
		if !strings.Contains(frame, "event: response.output_item.done") {
			continue
		}
		for _, line := range strings.Split(frame, "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var payload struct {
				Item struct {
					Status string `json:"status"`
				} `json:"item"`
			}
			require.NoError(t, common.UnmarshalJsonStr(strings.TrimPrefix(line, "data: "), &payload))
			require.Equal(t, expected, payload.Item.Status)
			count++
		}
	}
	require.Greater(t, count, 0, "response.output_item.done event not found")
}

func bridgeTool(index int, id, name, args string) dto.ToolCallResponse {
	return dto.ToolCallResponse{Index: &index, ID: id, Type: "function", Function: dto.FunctionResponse{Name: name, Arguments: args}}
}

func bridgeChunk(text string, tools ...dto.ToolCallResponse) *dto.ChatCompletionsStreamResponse {
	delta := dto.ChatCompletionsStreamResponseChoiceDelta{ToolCalls: tools}
	delta.SetContentString(text)
	return &dto.ChatCompletionsStreamResponse{Id: "chatcmpl-mixed", Model: "fixture", Choices: []dto.ChatCompletionsStreamResponseChoice{{Delta: delta}}}
}

func TestResponsesStreamEmitterPublishesStableIndexes(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses}
	// Pending calls must not hold back known tools, including in the same frame.
	require.NoError(t, EmitChatChunk(c, info, bridgeChunk("", bridgeTool(9, "", "", `{"q":`), bridgeTool(7, "a", "fetch", "{"))))
	require.Contains(t, rec.Body.String(), `"item_id":"fc_a"`)
	require.NotContains(t, rec.Body.String(), "call_9")
	for _, chunk := range []*dto.ChatCompletionsStreamResponse{
		bridgeChunk("before"),
		bridgeChunk("", bridgeTool(2, "b", "search", "{}")),
		bridgeChunk("", bridgeTool(7, "a", "fetch", "}"), bridgeTool(9, "c", "lookup", `"查"}`)),
		bridgeChunk(" after"),
	} {
		require.NoError(t, EmitChatChunk(c, info, chunk))
	}
	require.NoError(t, CompleteChatStream(c, info, &dto.Usage{TotalTokens: 5}, "tool_calls"))
	require.NoError(t, CompleteChatStream(c, info, nil, "stop"))
	ids := []string{"fc_a", "msg_mixed", "fc_b", "fc_c"}
	deltas := make([]string, len(ids))
	added, done, terminal, parts, sequence := 0, 0, 0, 0, 0
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		event := gjson.Parse(data)
		require.EqualValues(t, sequence, event.Get("sequence_number").Int())
		sequence++
		i := int(event.Get("output_index").Int())
		if event.Get("item_id").Exists() {
			require.Less(t, i, added)
			require.Equal(t, ids[i], event.Get("item_id").String())
		}
		switch event.Get("type").String() {
		case "response.output_item.added":
			require.Equal(t, added, i)
			require.Equal(t, ids[i], event.Get("item.id").String())
			if i == 1 {
				require.Equal(t, "[]", event.Get("item.content").Raw)
			} else {
				require.Equal(t, `""`, event.Get("item.arguments").Raw)
			}
			added++
		case "response.content_part.added":
			require.Equal(t, 1, i)
			require.EqualValues(t, 0, event.Get("content_index").Int())
			parts++
		case "response.output_text.delta", "response.function_call_arguments.delta":
			deltas[i] += event.Get("delta").String()
		case "response.output_item.done":
			require.Equal(t, done, i)
			require.Equal(t, ids[i], event.Get("item.id").String())
			done++
		case "response.completed":
			require.Equal(t, len(ids), done)
			items := event.Get("response.output").Array()
			require.Len(t, items, len(ids))
			for j, item := range items {
				require.Equal(t, ids[j], item.Get("id").String())
				if j == 1 {
					require.Equal(t, deltas[j], item.Get("content.0.text").String())
				} else {
					require.Equal(t, deltas[j], item.Get("arguments").String())
				}
			}
			terminal++
		}
	}
	require.Equal(t, len(ids), added)
	require.Equal(t, 1, terminal)
	require.Equal(t, 1, parts)
	require.Equal(t, []string{"{}", "before after", "{}", `{"q":"查"}`}, deltas)
}

type bridgeTestBudget struct {
	relaycommon.ManagedConversation
}

func (bridgeTestBudget) BufferLimits() (int, int) { return 1024, 16384 }

func TestResponsesStreamEmitterPendingIdentity(t *testing.T) {
	prefix := strings.Repeat("字", 200)
	for _, tc := range []struct {
		name   string
		tools  []dto.ToolCallResponse
		result string
	}{
		{"shared budget", []dto.ToolCallResponse{bridgeTool(1, "", "fetch", prefix), bridgeTool(2, "b", "", prefix)}, "limit"},
		{"releases budget", []dto.ToolCallResponse{bridgeTool(1, "", "fetch", prefix), bridgeTool(1, "a", "", ""), bridgeTool(2, "b", "", prefix), bridgeTool(2, "", "find", "")}, "ok"},
		{"known tool streams", []dto.ToolCallResponse{bridgeTool(1, "a", "find", prefix+prefix)}, "ok"},
		{"missing id", []dto.ToolCallResponse{bridgeTool(7, "", "find", "{}")}, "fallback"},
		{"blank name", []dto.ToolCallResponse{bridgeTool(1, "a", " ", "{}")}, "conflict"},
		{"blank id", []dto.ToolCallResponse{bridgeTool(1, " ", "fetch", "{}")}, "conflict"},
		{"missing name", []dto.ToolCallResponse{bridgeTool(1, "a", "", "{}")}, "conflict"},
		{"id changes", []dto.ToolCallResponse{bridgeTool(1, "a", "fetch", "{"), bridgeTool(1, "b", "", "}")}, "conflict"},
		{"name changes", []dto.ToolCallResponse{bridgeTool(1, "a", "fetch", "{"), bridgeTool(1, "", "find", "}")}, "conflict"},
		{"duplicate", []dto.ToolCallResponse{bridgeTool(1, "a", "fetch", "{}"), bridgeTool(2, "a", "find", "{}")}, "conflict"},
		{"fallback collision", []dto.ToolCallResponse{bridgeTool(7, "", "fetch", "{}"), bridgeTool(2, "call_7", "find", "{}")}, "conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, Conversation: bridgeTestBudget{}, Failover: &relaycommon.ChannelFailoverState{AttemptCount: 1}}
			err := EmitChatChunk(c, info, bridgeChunk("", tc.tools...))
			if tc.result == "fallback" {
				require.NotContains(t, rec.Body.String(), "response.output_item.added")
			}
			if tc.result == "limit" {
				var apiErr *types.NewAPIError
				require.ErrorAs(t, err, &apiErr)
				require.Equal(t, types.ErrorCodeResponseBufferUnavailable, apiErr.GetErrorCode())
			}
			finalErr := CompleteChatStream(c, info, nil, "tool_calls")
			if tc.result == "ok" || tc.result == "fallback" {
				require.NoError(t, err)
				require.NoError(t, finalErr)
				if tc.result == "fallback" {
					require.Contains(t, rec.Body.String(), `"call_id":"call_7"`)
				}
				return
			}
			require.Error(t, finalErr)
			require.NotContains(t, rec.Body.String(), "response.completed")
			require.NotContains(t, rec.Body.String(), "response.output_item.done")
			info.Failover.AttemptCount++
			rec.Body.Reset()
			require.NoError(t, EmitChatChunk(c, info, bridgeChunk("retry")))
			require.NoError(t, CompleteChatStream(c, info, nil, "stop"))
			require.Contains(t, rec.Body.String(), "response.completed")
			require.NotContains(t, rec.Body.String(), "function_call")
		})
	}
}
