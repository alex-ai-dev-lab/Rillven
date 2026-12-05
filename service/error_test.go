package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestResetStatusCode(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		statusCode       int
		statusCodeConfig string
		expectedCode     int
	}{
		{
			name:             "map string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"503"}`,
			expectedCode:     503,
		},
		{
			name:             "map int value",
			statusCode:       429,
			statusCodeConfig: `{"429":503}`,
			expectedCode:     503,
		},
		{
			name:             "skip invalid string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"bad-code"}`,
			expectedCode:     429,
		},
		{
			name:             "skip status code 200",
			statusCode:       200,
			statusCodeConfig: `{"200":503}`,
			expectedCode:     200,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			newAPIError := &types.NewAPIError{
				StatusCode: tc.statusCode,
			}
			ResetStatusCode(newAPIError, tc.statusCodeConfig)
			require.Equal(t, tc.expectedCode, newAPIError.StatusCode)
		})
	}
}

func TestRelayErrorHandlerTruncatesInvalidJSONBodyInLog(t *testing.T) {
	withDebugEnabled(t, false)

	body := strings.Repeat("b", common.LocalLogContentLimit+256)
	var logBuffer bytes.Buffer

	common.LogWriterMu.Lock()
	oldWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = oldWriter
		common.LogWriterMu.Unlock()
	})

	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, "bad response status code 500", newAPIError.Error())
	require.Contains(t, logBuffer.String(), "[truncated")
	require.Contains(t, logBuffer.String(), fmt.Sprintf("original_length=%d", len(body)))
	require.NotContains(t, logBuffer.String(), strings.Repeat("b", common.LocalLogContentLimit+1))
}

func TestRelayErrorHandlerKeepsStructuredErrorMessage(t *testing.T) {
	message := strings.Repeat("c", common.LocalLogContentLimit+256)
	body := `{"message":"` + message + `"}`
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, message, newAPIError.Error())
}

func TestRelayErrorHandlerKeepsOpenAIErrorMessage(t *testing.T) {
	message := strings.Repeat("d", common.LocalLogContentLimit+256)
	body := `{"error":{"message":"` + message + `","type":"server_error","code":"server_error"}}`
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, message, newAPIError.Error())
}

func TestRelayErrorHandlerBoundsAndClosesUpstreamBody(t *testing.T) {
	const bodyLimit = 256 << 10
	const payload = `{"error":{"message":"rate limited","type":"rate_limit","code":"rate_limit"}}`

	tests := []struct {
		name             string
		reader           io.Reader
		showBodyWhenFail bool
		wantRead         int
		wantCode         types.ErrorCode
		wantMessage      string
	}{
		{
			name:        "exact limit still decodes structured error",
			reader:      strings.NewReader(payload + strings.Repeat(" ", bodyLimit-len(payload))),
			wantRead:    bodyLimit,
			wantCode:    types.ErrorCode("rate_limit"),
			wantMessage: "rate limited",
		},
		{
			name:             "over limit stops reading before parsing",
			reader:           strings.NewReader(payload + strings.Repeat(" ", 2*bodyLimit)),
			showBodyWhenFail: true,
			wantRead:         bodyLimit + 1,
			wantCode:         types.ErrorCodeBadResponseStatusCode,
			wantMessage:      string(types.ErrorTypeOpenAIError),
		},
		{
			name:        "read failure ignores the incomplete body",
			reader:      io.MultiReader(strings.NewReader(payload), iotest.ErrReader(io.ErrUnexpectedEOF)),
			wantRead:    len(payload),
			wantCode:    types.ErrorCodeBadResponseStatusCode,
			wantMessage: string(types.ErrorTypeOpenAIError),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := &trackedRelayErrorBody{Reader: tt.reader}
			resp := &http.Response{
				StatusCode:    http.StatusTooManyRequests,
				Header:        http.Header{"Retry-After": []string{"120"}},
				ContentLength: -1,
				Body:          body,
			}

			relayError := RelayErrorHandler(context.Background(), resp, tt.showBodyWhenFail)
			require.Equal(t, 1, body.closeCount)
			require.Equal(t, tt.wantRead, body.bytesRead)
			require.Equal(t, http.StatusTooManyRequests, relayError.StatusCode)
			require.Equal(t, 120*time.Second, relayError.RetryHint)
			require.Equal(t, tt.wantCode, relayError.GetErrorCode())
			require.Equal(t, tt.wantMessage, relayError.ToOpenAIError().Message)
		})
	}
}

type trackedRelayErrorBody struct {
	io.Reader
	bytesRead  int
	closeCount int
}

func (body *trackedRelayErrorBody) Read(p []byte) (int, error) {
	n, err := body.Reader.Read(p)
	body.bytesRead += n
	return n, err
}

func (body *trackedRelayErrorBody) Close() error {
	body.closeCount++
	return nil
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, time.August, 14, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name  string
		value string
		want  time.Duration
		ok    bool
	}{
		{name: "seconds", value: "120", want: 120 * time.Second, ok: true},
		{name: "http date", value: now.Add(90 * time.Second).Format(http.TimeFormat), want: 90 * time.Second, ok: true},
		{name: "zero is bounded", value: "0", want: minRetryAfterHint, ok: true},
		{name: "oversized is bounded", value: "999999999", want: maxRetryAfterHint, ok: true},
		{name: "negative", value: "-1", ok: false},
		{name: "past date", value: now.Add(-time.Minute).Format(http.TimeFormat), ok: false},
		{name: "invalid", value: "later", ok: false},
		{name: "missing", value: "", ok: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := parseRetryAfter(test.value, now)
			require.Equal(t, test.ok, ok)
			require.Equal(t, test.want, got)
		})
	}
}

func TestRelayErrorHandlerPreservesRetryAfterHint(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Retry-After": []string{"120"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limited","type":"rate_limit","code":"rate_limit"}}`)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)
	require.Equal(t, 120*time.Second, newAPIError.RetryHint)
}

func TestRelayErrorHandlerKeepsInvalidJSONBodyInDebugLog(t *testing.T) {
	withDebugEnabled(t, true)

	body := strings.Repeat("e", common.LocalLogContentLimit+256)
	var logBuffer bytes.Buffer

	common.LogWriterMu.Lock()
	oldWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = oldWriter
		common.LogWriterMu.Unlock()
	})

	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.NotContains(t, logBuffer.String(), "[truncated")
	require.Contains(t, logBuffer.String(), body)
}

func TestIsAntiPoisonValidationErrorDoesNotMatchUpstreamAuthError(t *testing.T) {
	err := types.NewOpenAIError(
		fmt.Errorf(`bad response status code 401, message: Invalid API key provided., body: {"error":{"message":"Invalid API key provided.","type":"invalid_request_error","param":null,"code":"invalid_api_key"}}`),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusUnauthorized,
	)

	require.False(t, IsAntiPoisonValidationError(err))
}

func TestIsAntiPoisonValidationErrorMatchesGuardFailures(t *testing.T) {
	byCode := types.NewOpenAIError(
		fmt.Errorf("upstream response proof missing"),
		types.ErrorCodeAntiPoisonValidationFailed,
		http.StatusInternalServerError,
	)
	byMessage := types.NewOpenAIError(
		fmt.Errorf("anti-poison validation failed: response proof missing"),
		types.ErrorCodeBadResponse,
		http.StatusInternalServerError,
	)

	require.True(t, IsAntiPoisonValidationError(byCode))
	require.True(t, IsAntiPoisonValidationError(byMessage))
}

func withDebugEnabled(t *testing.T, enabled bool) {
	t.Helper()

	oldDebug := common.DebugEnabled
	common.DebugEnabled = enabled
	t.Cleanup(func() {
		common.DebugEnabled = oldDebug
	})
}
