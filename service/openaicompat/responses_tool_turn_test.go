package openaicompat

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestResponsesToChatReplayToolTurn(t *testing.T) {
	type item = map[string]any
	const args = `{"q":"索引", "n":9007199254740993}`
	a := item{"type": "function_call", "call_id": "a", "namespace": "team", "name": "find", "arguments": args, "status": "completed"}
	b := item{"type": "function_call", "call_id": "b", "name": "find", "arguments": "{}", "status": "completed"}
	text := item{"type": "message", "role": "assistant", "status": "completed", "content": []item{{"type": "output_text", "text": "checking"}}}
	resultA := item{"type": "function_call_output", "call_id": "a", "output": "first"}
	resultB := item{"type": "function_call_output", "call_id": "b", "output": "second"}
	fn := item{"type": "function", "name": "find", "parameters": item{"type": "object"}}
	tools, err := common.Marshal([]item{fn, {"type": "namespace", "name": "team", "tools": []item{fn}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name           string
		group, results []item
		wantText       bool
	}{
		{"tool first", []item{a, text}, []item{resultA}, true},
		{"message first", []item{text, a}, []item{resultA}, true},
		{"parallel", []item{a, b}, []item{resultB, resultA}, false},
		{"interleaved", []item{a, text, b}, []item{resultB, resultA}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := append([]item{{"role": "user", "content": "start"}}, tc.group...)
			items = append(items, tc.results...)
			items = append(items, item{"type": "message", "role": "assistant", "content": "after"})
			input, err := common.Marshal(items)
			require.NoError(t, err)
			chat, err := ResponsesRequestToChatCompletionsRequest(&dto.OpenAIResponsesRequest{Model: "fixture", Input: input, Tools: tools})
			require.NoError(t, err)
			require.Len(t, chat.Messages, 3+len(tc.results))
			msg := chat.Messages[1]
			require.Equal(t, "assistant", msg.Role)
			if tc.wantText {
				require.Equal(t, "checking", msg.StringContent())
			} else {
				require.Nil(t, msg.Content)
			}
			calls := msg.ParseToolCalls()
			require.Len(t, calls, len(tc.results))
			require.Equal(t, "a", calls[0].ID)
			require.Equal(t, "team__find", calls[0].Function.Name)
			require.Equal(t, args, calls[0].Function.Arguments)
			if len(calls) > 1 {
				require.Equal(t, "b", calls[1].ID)
			}
			for i, result := range tc.results {
				m := chat.Messages[2+i]
				require.Equal(t, "tool", m.Role)
				require.Equal(t, result["call_id"], m.ToolCallId)
				require.Equal(t, result["output"], m.StringContent())
			}
			after := chat.Messages[len(chat.Messages)-1]
			require.Equal(t, "after", after.StringContent())
			require.Empty(t, after.ToolCalls)
		})
	}
}

func TestResponsesToChatKeepsAmbiguousToolTurnsSeparate(t *testing.T) {
	type item = map[string]any
	a := item{"type": "function_call", "name": "f", "arguments": "{}", "call_id": "a"}
	b := item{"type": "function_call", "name": "g", "arguments": "{}", "call_id": "b"}
	text := item{"type": "message", "role": "assistant", "content": "note"}
	resultA := item{"type": "function_call_output", "call_id": "a", "output": "value"}
	resultB := item{"type": "function_call_output", "call_id": "b", "output": "value"}
	for name, items := range map[string][]item{
		"missing":             {a, text},
		"wrong id":            {a, text, resultB},
		"duplicate id":        {a, a, resultA, resultA},
		"missing output":      {a, b, text, resultA},
		"duplicate result":    {a, b, resultA, resultA},
		"extra result":        {a, text, resultA, resultB},
		"interrupted results": {a, b, resultA, text, resultB},
		"user":                {a, {"role": "user", "content": "break"}, text, resultA},
		"reasoning":           {a, {"type": "reasoning"}, text, resultA},
		"custom":              {a, {"type": "custom_tool_call"}, text, resultA},
		"unknown":             {a, {"type": "unknown"}, text, resultA},
		"two messages":        {a, text, text, resultA},
		"refusal":             {a, {"type": "message", "role": "assistant", "content": []any{item{"type": "refusal", "refusal": "no"}}}, resultA},
		"status mismatch":     {a, {"type": "message", "role": "assistant", "content": "note", "status": "incomplete"}, resultA},
		"pending result":      {a, text, {"type": "function_call_output", "call_id": "a", "output": "value", "status": "in_progress"}},
		"invalid result":      {a, text, {"type": "function_call_output", "call_id": "a", "output": false}},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := common.Marshal(items)
			require.NoError(t, err)
			var want []dto.Message
			for _, it := range items {
				want = append(want, responsesInputItemToChatMessages(it)...)
			}
			require.Equal(t, want, responsesInputToChatMessages(raw))
		})
	}
}

func TestResponsesToChatOptionalToolTurnStatus(t *testing.T) {
	type item = map[string]any
	for _, tc := range []struct {
		name, callStatus, messageStatus string
		merge                           bool
	}{
		{"call omitted", "-", "completed", true},
		{"message omitted", "completed", "-", true},
		{"empty call", "", "completed", true},
		{"null call", "null", "completed", true},
		{"all incomplete", "incomplete", "incomplete", true},
		{"incomplete call", "incomplete", "-", false},
		{"incomplete message", "-", "incomplete", false},
		{"conflict", "incomplete", "completed", false},
		{"pending", "in_progress", "completed", false},
		{"failed", "-", "failed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := item{"type": "function_call", "call_id": "a", "name": "look", "arguments": "{ }"}
			text := item{"type": "message", "role": "assistant", "content": []item{{"type": "output_text", "text": "now"}}}
			result := item{"type": "function_call_output", "call_id": "a", "output": "result"}
			after := item{"type": "message", "role": "assistant", "content": "later"}
			if tc.callStatus == "null" {
				call["status"] = nil
			} else if tc.callStatus != "-" {
				call["status"] = tc.callStatus
			}
			if tc.messageStatus != "-" {
				text["status"] = tc.messageStatus
			}
			for _, group := range [][]item{{call, text}, {text, call}} {
				raw, err := common.Marshal(append(group, result, after))
				require.NoError(t, err)
				got := responsesInputToChatMessages(raw)
				if !tc.merge {
					require.Len(t, got, 4)
					continue
				}
				require.Len(t, got, 3)
				require.Equal(t, "now", got[0].StringContent())
				calls := got[0].ParseToolCalls()
				require.Len(t, calls, 1)
				require.Equal(t, "a", calls[0].ID)
				require.Equal(t, "{ }", calls[0].Function.Arguments)
				require.Equal(t, "a", got[1].ToolCallId)
				require.Equal(t, "later", got[2].StringContent())
				require.Empty(t, got[2].ToolCalls)
			}
		})
	}
}
