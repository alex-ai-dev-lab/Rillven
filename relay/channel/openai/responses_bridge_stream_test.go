package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/responsebridge"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestResponsesBridgeScannedChatTerminal(t *testing.T) {
	frame := func(raw string) string { return "data: " + raw + "\n\n" }
	first := frame(`{"id":"chatcmpl-source","model":"fixture","choices":[{"delta":{"content":"visible"}}]}`)
	finish := frame(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
	usage := frame(`{"error":null,"choices":[],"usage":{"prompt_tokens":13,"completion_tokens":7,"total_tokens":20}}`)
	done := frame("[DONE]")
	failed := frame(`{"error":{"message":"private upstream detail"}}`)
	for _, mode := range []string{"atomic_turn", "realtime"} {
		for _, tc := range []struct {
			name, tail, terminal string
			lost                 bool
		}{
			{"done", done, "completed", false},
			{"finish then usage", finish + usage, "completed", false},
			{"trailing frames ignored", finish + usage + done + failed, "completed", false},
			{"length", frame(`{"choices":[{"finish_reason":"length"}]}`) + usage, "incomplete", false},
			{"filtered", frame(`{"choices":[{"finish_reason":"content_filter"}]}`) + done, "incomplete", false},
			{"eof", usage, "", false},
			{"read error", finish + usage, "", true},
			{"bad json before done", finish + frame("{") + done, "", false},
			{"error before done", finish + failed + done, "", false},
			{"named error", "event: error\n" + frame(`{"message":"private upstream detail"}`) + done, "", false},
			{"response failed", frame(`{"response":{"status":"failed"}}`) + done, "", false},
			{"error finish", frame(`{"choices":[{"finish_reason":"error"}]}`) + done, "", false},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				var reader io.Reader = strings.NewReader(first + tc.tail)
				if tc.lost {
					reader = io.MultiReader(reader, iotest.ErrReader(io.ErrUnexpectedEOF))
				}
				resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(reader), Header: make(http.Header)}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
				info := &relaycommon.RelayInfo{
					IsStream: true, DisablePing: true, RelayMode: relayconstant.RelayModeChatCompletions,
					RelayFormat: types.RelayFormatOpenAIResponses, FinalRequestRelayFormat: types.RelayFormatOpenAI,
					ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "fixture", ChannelSetting: dto.ChannelSettings{StreamCommitMode: mode}},
				}
				err := helper.WithStreamStaging(c, info, func() *types.NewAPIError {
					if _, e := OaiStreamHandler(c, info, resp); e != nil {
						return e
					}
					return helper.ValidateStreamStaging(c)
				})
				body := rec.Body.String()
				require.NotContains(t, body, "private upstream detail")
				if tc.terminal == "" {
					require.NotNil(t, err)
					require.NotContains(t, err.Error(), "private upstream detail")
					require.NotContains(t, body, "event: response.completed")
					require.NotContains(t, body, "event: response.incomplete")
					require.NotContains(t, body, "event: response.output_item.done")
					return
				}
				require.Nil(t, err)
				require.Equal(t, 1, strings.Count(body, "event: response."+tc.terminal))
				require.Equal(t, 1, strings.Count(body, "event: response.output_item.done"))
				if strings.Contains(tc.tail, usage) {
					require.Contains(t, body, `"total_tokens":20`)
				}
			})
		}
	}
}

func TestResponsesBridgeSyntheticChatIgnoresScannerStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	info := &relaycommon.RelayInfo{IsStream: true, RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAIResponses, StreamStatus: relaycommon.NewStreamStatus()}
	info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonEOF, nil)
	msg := dto.Message{Role: "assistant"}
	msg.SetStringContent("synthetic")
	response := &dto.OpenAITextResponse{Id: "chatcmpl-synthetic", Model: "fixture", Choices: []dto.OpenAITextResponseChoice{{Message: msg}}}
	require.NoError(t, responsebridge.EmitChatResponseAsStream(c, info, response))
	require.Contains(t, rec.Body.String(), "event: response.completed")
}
