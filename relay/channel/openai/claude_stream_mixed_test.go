package openai

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestClaudeStreamFormatKeepsThinkingAndTextInOneChunk(t *testing.T) {
	for _, test := range []struct {
		name         string
		chunks       []string
		wantThinking string
		wantText     string
	}{
		{
			name: "first chunk contains terminal",
			chunks: []string{
				`{"choices":[{"delta":{"reasoning_content":"think","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`,
			},
			wantThinking: "think",
			wantText:     "answer",
		},
		{
			name: "mixed chunk continues open thinking block",
			chunks: []string{
				`{"choices":[{"delta":{"reasoning_content":"","content":""}}]}`,
				`{"choices":[{"delta":{"reasoning_content":"think"}}]}`,
				`{"choices":[{"delta":{"reasoning_content":" more","content":"answer"}}]}`,
				`{"choices":[{"delta":{"content":" here"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`,
			},
			wantThinking: "think more",
			wantText:     "answer here",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			info := &relaycommon.RelayInfo{
				RelayFormat: types.RelayFormatClaude,
				ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{
					LastMessagesType: relaycommon.LastMessageTypeNone,
				},
			}
			for _, chunk := range test.chunks {
				require.NoError(t, HandleStreamFormat(c, info, chunk, false, false))
			}

			var lifecycle []string
			var reasoning, answer strings.Builder
			var openBlock string
			for _, event := range readClaudeStreamEvents(t, recorder.Body.String()) {
				switch event.Type {
				case "content_block_start":
					require.Empty(t, openBlock)
					openBlock = event.ContentBlock.Type
					lifecycle = append(lifecycle, "start "+openBlock)
				case "content_block_delta":
					switch event.Delta.Type {
					case "thinking_delta":
						require.Equal(t, "thinking", openBlock)
						require.Equal(t, 0, *event.Index)
						reasoning.WriteString(*event.Delta.Thinking)
					case "text_delta":
						require.Equal(t, "text", openBlock)
						require.Equal(t, 1, *event.Index)
						answer.WriteString(*event.Delta.Text)
					}
				case "content_block_stop":
					lifecycle = append(lifecycle, "stop "+openBlock)
					openBlock = ""
				case "message_delta":
					require.Equal(t, "end_turn", *event.Delta.StopReason)
					require.Equal(t, 2, event.Usage.OutputTokens)
					lifecycle = append(lifecycle, event.Type)
				default:
					lifecycle = append(lifecycle, event.Type)
				}
			}
			require.Equal(t, []string{"message_start", "start thinking", "stop thinking", "start text", "stop text", "message_delta", "message_stop"}, lifecycle)
			require.Equal(t, test.wantThinking, reasoning.String())
			require.Equal(t, test.wantText, answer.String())
		})
	}
}

func TestClaudeStreamFormatKeepsParallelToolIndicesAfterThinkingAndText(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{
			LastMessagesType: relaycommon.LastMessageTypeNone,
		},
	}
	for _, chunk := range []string{
		`{"choices":[{"delta":{"reasoning_content":"thinking","content":"checking"}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"first","arguments":"{\"a\":"}},{"index":1,"id":"b","function":{"name":"second","arguments":"{\"b\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"2}"}},{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":"tool_calls"}]}`,
	} {
		require.NoError(t, HandleStreamFormat(c, info, chunk, false, false))
	}

	toolIDs := make(map[int]string)
	arguments := make(map[int]string)
	var stoppedTools []int
	for _, event := range readClaudeStreamEvents(t, recorder.Body.String()) {
		if event.Type == "content_block_start" && event.ContentBlock.Type == "tool_use" {
			toolIDs[*event.Index] = event.ContentBlock.Id
		}
		if event.Type == "content_block_delta" && event.Delta.Type == "input_json_delta" {
			arguments[*event.Index] += *event.Delta.PartialJson
		}
		if event.Type == "content_block_stop" && *event.Index >= 2 {
			stoppedTools = append(stoppedTools, *event.Index)
		}
	}
	require.Equal(t, map[int]string{2: "a", 3: "b"}, toolIDs)
	require.Equal(t, map[int]string{2: `{"a":1}`, 3: `{"b":2}`}, arguments)
	require.Equal(t, []int{2, 3}, stoppedTools)
}

func readClaudeStreamEvents(t *testing.T, sse string) []dto.ClaudeResponse {
	t.Helper()
	var events []dto.ClaudeResponse
	for _, line := range strings.Split(sse, "\n") {
		payload, ok := strings.CutPrefix(line, "data: ")
		if ok {
			var event dto.ClaudeResponse
			require.NoError(t, common.UnmarshalJsonStr(payload, &event))
			events = append(events, event)
		}
	}
	return events
}
