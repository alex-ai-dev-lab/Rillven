package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newClaudeStreamTestContext(body string) (*gin.Context, *httptest.ResponseRecorder, *http.Response, *relaycommon.RelayInfo) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
		IsStream:           true,
		RelayFormat:        types.RelayFormatOpenAI,
		ShouldIncludeUsage: true,
		DisablePing:        true,
	}
	return c, recorder, resp, info
}

func incompleteClaudeStreamBody() string {
	return strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
		``,
	}, "\n")
}

func claudeStreamWithProviderErrorBody() string {
	return strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
		`data: {"type":"error","error":{"type":"overloaded_error","message":"upstream overloaded"}}`,
		``,
	}, "\n")
}

func completeClaudeStreamWithoutMessageStopBody() string {
	return strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"complete"}}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		``,
	}, "\n")
}

func TestClaudeStreamHandlerRejectsMissingMessageDelta(t *testing.T) {
	c, recorder, resp, info := newClaudeStreamTestContext(incompleteClaudeStreamBody())

	usage, relayErr := claudeStreamHandlerWithCompletionGuard(c, resp, info)
	require.Nil(t, usage)
	require.NotNil(t, relayErr)
	require.Equal(t, http.StatusBadGateway, relayErr.StatusCode)
	require.Contains(t, relayErr.Error(), "missing message_delta")
	require.True(t, types.IsSkipRetryError(relayErr))
	require.True(t, info.ClientResponseCommitted())
	require.Contains(t, recorder.Body.String(), "partial")
	require.NotContains(t, recorder.Body.String(), "data: [DONE]")
}

func TestRawClaudeStreamRejectsMissingMessageDeltaWithoutRetry(t *testing.T) {
	c, recorder, resp, info := newClaudeStreamTestContext(incompleteClaudeStreamBody())
	info.RelayFormat = types.RelayFormatClaude

	usage, relayErr := claudeStreamHandlerWithCompletionGuard(c, resp, info)
	require.Nil(t, usage)
	require.NotNil(t, relayErr)
	require.Equal(t, http.StatusBadGateway, relayErr.StatusCode)
	require.True(t, types.IsSkipRetryError(relayErr))
	require.True(t, c.Writer.Written())
	require.True(t, info.ClientResponseCommitted())
	require.Contains(t, recorder.Body.String(), "partial")
}

func TestRawClaudeProviderErrorAfterPartialOutputMarksCommitted(t *testing.T) {
	c, recorder, resp, info := newClaudeStreamTestContext(claudeStreamWithProviderErrorBody())
	info.RelayFormat = types.RelayFormatClaude

	usage, relayErr := claudeStreamHandlerWithCompletionGuard(c, resp, info)
	require.Nil(t, usage)
	require.NotNil(t, relayErr)
	require.True(t, c.Writer.Written())
	require.True(t, info.ClientResponseCommitted())
	require.Contains(t, recorder.Body.String(), "partial")
	require.NotContains(t, recorder.Body.String(), "upstream overloaded")
}

func TestClaudeAggregateStreamRejectsMissingMessageDeltaBeforeReplay(t *testing.T) {
	c, recorder, resp, info := newClaudeStreamTestContext(incompleteClaudeStreamBody())

	usage, relayErr := claudeAggregateStreamThenReplayWithCompletionGuard(c, resp, info)
	require.Nil(t, usage)
	require.NotNil(t, relayErr)
	require.Equal(t, http.StatusBadGateway, relayErr.StatusCode)
	require.Contains(t, relayErr.Error(), "missing message_delta")
	require.False(t, types.IsSkipRetryError(relayErr))
	require.Empty(t, recorder.Body.String())
}

func TestClaudeStreamHandlerAcceptsMessageDeltaWithoutMessageStop(t *testing.T) {
	c, recorder, resp, info := newClaudeStreamTestContext(completeClaudeStreamWithoutMessageStopBody())

	usage, relayErr := claudeStreamHandlerWithCompletionGuard(c, resp, info)
	require.Nil(t, relayErr)
	require.NotNil(t, usage)
	require.Equal(t, 3, usage.TotalTokens)
	require.Contains(t, recorder.Body.String(), "complete")
	require.Contains(t, recorder.Body.String(), "data: [DONE]")
}

func TestClaudeStreamCacheOnlyPromptUsage(t *testing.T) {
	for _, test := range []struct {
		name       string
		inputUsage string
		cached     int
		cache5m    int
		cache1h    int
	}{
		{name: "cache read", inputUsage: `"cache_read_input_tokens":50`, cached: 50},
		{name: "split cache writes", inputUsage: `"cache_creation":{"ephemeral_5m_input_tokens":20,"ephemeral_1h_input_tokens":30}`, cache5m: 20, cache1h: 30},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := `data: {"type":"message_start","message":{"id":"msg_test","model":"claude-test","usage":{"input_tokens":0,` + test.inputUsage + `}}}` + "\n\n" +
				`data: {"type":"message_delta","delta":{"stop_reason":"refusal"},"usage":{"output_tokens":0}}` + "\n\n"

			for _, mode := range []string{"normal", "aggregate"} {
				t.Run(mode, func(t *testing.T) {
					c, recorder, resp, info := newClaudeStreamTestContext(body)
					info.SetEstimatePromptTokens(1200)
					var usage *dto.Usage
					if mode == "aggregate" {
						result, err := claudeAggregateStreamThenReplayWithCompletionGuard(c, resp, info)
						require.Nil(t, err)
						usage = result
					} else {
						result, err := (&Adaptor{}).DoResponse(c, resp, info)
						require.Nil(t, err)
						usage = result.(*dto.Usage)
					}
					require.Zero(t, usage.PromptTokens)
					require.Zero(t, usage.CompletionTokens)
					require.Equal(t, test.cached, usage.PromptTokensDetails.CachedTokens)
					require.Equal(t, test.cache5m, usage.ClaudeCacheCreation5mTokens)
					require.Equal(t, test.cache1h, usage.ClaudeCacheCreation1hTokens)
					require.Contains(t, recorder.Body.String(), `"prompt_tokens":50`)
					require.Contains(t, recorder.Body.String(), "data: [DONE]")
				})
			}
		})
	}
}

func TestClaudeFinalUsageKeepsPartialStreamCompletionEstimate(t *testing.T) {
	c, _, _, info := newClaudeStreamTestContext("")
	info.RelayFormat = types.RelayFormatClaude
	info.SetEstimatePromptTokens(1200)
	for _, done := range []bool{false, true} {
		stream := &ClaudeResponseInfo{
			Done: done,
			Usage: &dto.Usage{
				CompletionTokens:    1,
				PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 50},
			},
		}
		stream.ResponseText.WriteString(strings.Repeat("observed output ", 30))
		HandleStreamFinalResponse(c, info, stream)
		require.Zero(t, stream.Usage.PromptTokens)
		require.Equal(t, 50, stream.Usage.PromptTokensDetails.CachedTokens)
		if done {
			require.Equal(t, 1, stream.Usage.CompletionTokens)
		} else {
			require.Greater(t, stream.Usage.CompletionTokens, 1)
		}
	}
}
