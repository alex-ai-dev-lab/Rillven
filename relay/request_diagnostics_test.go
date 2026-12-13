package relay

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type diagnosticStorage struct {
	common.BodyStorage
	reads     int
	failFirst bool
}

func (s *diagnosticStorage) Bytes() ([]byte, error) {
	s.reads++
	if s.failFirst && s.reads == 1 {
		return nil, errors.New("synthetic body read failed")
	}
	return s.BodyStorage.Bytes()
}

type diagnosticCase struct {
	label                                 string
	format                                types.RelayFormat
	channel                               int
	handler                               func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
	path, model, input, reply, resultPath string
	passthrough, disk, failFirst          bool
}

type diagnosticResult struct {
	upstream, downstream []byte
	usage                *dto.Usage
}

func TestRelayRequestDiagnostics(t *testing.T) {
	// These settings and Gin writers are process-wide. Keep all cases serial.
	mode, redis, debug := gin.Mode(), common.RedisEnabled, common.DebugEnabled
	gin.SetMode(gin.TestMode)
	common.RedisEnabled = false
	defer func() {
		gin.SetMode(mode)
		common.RedisEnabled, common.DebugEnabled = redis, debug
	}()
	common.OptionMapRWMutex.Lock()
	options := common.OptionMap
	common.OptionMap = map[string]string{
		"client_identity_setting": `{"enabled":false,"scope":"disabled"}`,
		"header_rule_setting":     `{"enabled":false,"groups":[]}`,
	}
	common.OptionMapRWMutex.Unlock()
	defer func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = options
		common.OptionMapRWMutex.Unlock()
	}()

	const chatReply = `{"id":"chatcmpl-test","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`
	cases := []diagnosticCase{
		{label: "text request JSON bytes", format: types.RelayFormatOpenAI, channel: constant.ChannelTypeOpenAI, handler: TextHelper,
			path: "/v1/chat/completions", model: "fixture-chat",
			input: `{"model":"fixture-chat","messages":[{"role":"user","content":"diagnostic-probe-山"},{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"key\":\"diagnostic-probe-工具\"}"}}]},{"role":"tool","tool_call_id":"call_1","content":"result"}]}`,
			reply: chatReply, resultPath: "choices.0.message.content"},
		{label: "responses request JSON bytes", format: types.RelayFormatOpenAIResponses, channel: constant.ChannelTypeOpenAI, handler: ResponsesHelper,
			path: "/v1/responses", model: "fixture-responses",
			input: `{"model":"fixture-responses","input":"diagnostic-probe-山","stream":false}`,
			reply: `{"id":"resp_test","object":"response","status":"completed","output":[{"type":"message","id":"msg_test","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","annotations":[]}]}],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`, resultPath: "output.0.content.0.text"},
		{label: "claude request JSON bytes", format: types.RelayFormatClaude, channel: constant.ChannelTypeAnthropic, handler: ClaudeHelper,
			path: "/v1/messages", model: "claude-fixture",
			input: `{"model":"claude-fixture","max_tokens":20,"messages":[{"role":"user","content":"diagnostic-probe-山"}]}`,
			reply: `{"id":"msg_test","model":"claude-fixture","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`, resultPath: "content.0.text"},
		{label: "gemini request JSON bytes", format: types.RelayFormatGemini, channel: constant.ChannelTypeGemini, handler: GeminiHelper,
			path: "/v1beta/models/gemini-fixture:generateContent", model: "gemini-fixture",
			input: `{"contents":[{"role":"user","parts":[{"text":"diagnostic-probe-山"}]}]}`,
			reply: `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1,"totalTokenCount":3}}`, resultPath: "candidates.0.content.parts.0.text"},
		{label: "gemini embedding request JSON bytes", format: types.RelayFormatGemini, channel: constant.ChannelTypeGemini, handler: GeminiEmbeddingHandler,
			path: "/v1beta/models/gemini-embedding-fixture:embedContent", model: "gemini-embedding-fixture",
			input: `{"content":{"parts":[{"text":"diagnostic-probe-山"}]}}`,
			reply: `{"embedding":{"values":[0.2,0.8]}}`, resultPath: "embedding.values.1"},
		{label: "image request JSON bytes", format: types.RelayFormatOpenAIImage, channel: constant.ChannelTypeOpenAI, handler: ImageHelper,
			path: "/v1/images/generations", model: "fixture-image",
			input: `{"model":"fixture-image","prompt":"diagnostic-probe-山","n":1}`,
			reply: `{"created":123456,"data":[{"b64_json":"b2s="}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`, resultPath: "data.0.b64_json"},
		{label: "embedding request JSON bytes", format: types.RelayFormatEmbedding, channel: constant.ChannelTypeOpenAI, handler: EmbeddingHelper,
			path: "/v1/embeddings", model: "fixture-vector",
			input: `{"model":"fixture-vector","input":["diagnostic-probe-山"]}`,
			reply: `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.2,0.8]}],"usage":{"prompt_tokens":2,"total_tokens":2}}`, resultPath: "data.0.embedding.1"},
		{label: "rerank request JSON bytes", format: types.RelayFormatRerank, channel: constant.ChannelTypeOpenAI, handler: RerankHelper,
			path: "/v1/rerank", model: "fixture-rerank",
			input: `{"model":"fixture-rerank","query":"fixture","documents":["diagnostic-probe-山"]}`,
			reply: `{"results":[{"index":0,"relevance_score":0.9}],"usage":{"total_tokens":2}}`, resultPath: "results.0.relevance_score"},
	}
	for _, disk := range []bool{false, true} {
		for _, fail := range []bool{false, true} {
			tc := diagnosticCase{label: "text passthrough source bytes", format: types.RelayFormatOpenAI, channel: constant.ChannelTypeOpenAI, handler: TextHelper,
				path: "/v1/chat/completions", model: "alias", passthrough: true, disk: disk, failFirst: fail,
				input: `{"model":"alias","messages":[{"role":"user","content":"diagnostic-probe-山"}],"extra":{"zero":0,"enabled":false,"padding":""}}`,
				reply: chatReply, resultPath: "choices.0.message.content"}
			if disk {
				tc.input = strings.Replace(tc.input, `"padding":""`, `"padding":"`+strings.Repeat("x", 1<<20)+`"`, 1)
			}
			cases = append(cases, tc)
		}
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s/disk=%t/failFirst=%t", tc.label, tc.disk, tc.failFirst), func(t *testing.T) {
			defer common.SetDiskCacheConfig(common.GetDiskCacheConfig())
			common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: tc.disk, ThresholdMB: 1, MaxSizeMB: 16, Path: t.TempDir()})
			off := runDiagnosticCase(t, tc, false)
			on := runDiagnosticCase(t, tc, true)
			if !reflect.DeepEqual(off, on) {
				t.Error("debug setting changed upstream request, downstream response or usage")
			}
		})
	}
}

func runDiagnosticCase(t *testing.T, tc diagnosticCase, debug bool) diagnosticResult {
	t.Helper()
	common.DebugEnabled = debug
	var logs bytes.Buffer
	common.LogWriterMu.Lock()
	out, errOut := gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter, gin.DefaultErrorWriter = &logs, &logs
	common.LogWriterMu.Unlock()
	defer func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter, gin.DefaultErrorWriter = out, errOut
		common.LogWriterMu.Unlock()
	}()

	var mu sync.Mutex
	var upstream []byte
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error("loopback read failed")
		}
		mu.Lock()
		calls++
		upstream = data
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, tc.reply)
	}))
	defer srv.Close()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.input))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "diagnostic-test")
	common.SetContextKey(c, constant.ContextKeyChannelId, 1)
	common.SetContextKey(c, constant.ContextKeyChannelType, tc.channel)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, srv.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.model)
	no := false
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough, AntiPoisonEnabled: &no, RequiresCodexIdentity: &no})
	if tc.passthrough {
		c.Set("model_mapping", `{"alias":"longer-mapped-name"}`)
	}
	defer common.CleanupBodyStorage(c)
	req, err := helper.GetAndValidateRequest(c, tc.format)
	if err != nil {
		t.Fatalf("validation failed: %T", err)
	}
	info, err := relaycommon.GenRelayInfo(c, tc.format, req, nil)
	if err != nil {
		t.Fatalf("relay setup failed: %T", err)
	}
	info.IsChannelTest, info.ChannelTestSyntheticHeaders = true, true
	info.ChannelTestObserver = &relaycommon.ChannelTestObserver{}
	// Count only the handler's read, not request validation.
	var storage *diagnosticStorage
	if tc.passthrough {
		s, err := common.GetBodyStorage(c)
		if err != nil || s.IsDisk() != tc.disk {
			t.Fatal("unexpected storage")
		}
		storage = &diagnosticStorage{BodyStorage: s, failFirst: tc.failFirst}
		c.Set(common.KeyBodyStorage, storage)
	}
	apiErr := tc.handler(c, info)
	mu.Lock()
	defer mu.Unlock()
	if storage != nil && storage.reads != 1 {
		t.Fatalf("body reads: %d, want one", storage.reads)
	}
	common.LogWriterMu.Lock()
	logged := logs.String()
	common.LogWriterMu.Unlock()
	if strings.Contains(logged, "diagnostic-probe-") {
		t.Fatal("request content found in logs")
	}
	prefix := " | diagnostic-test | " + tc.label + ": "
	if (!debug || tc.failFirst) && strings.Contains(logged, prefix) {
		t.Error("unexpected request diagnostic")
	}
	if tc.failFirst {
		if apiErr == nil || apiErr.GetErrorCode() != types.ErrorCodeReadRequestBodyFailed || !types.IsSkipRetryError(apiErr) || calls != 0 {
			t.Fatal("first read failure must stop before sending")
		}
		return diagnosticResult{}
	}
	if apiErr != nil || calls != 1 || rec.Code != http.StatusOK || info.ChannelTestObserver.Usage == nil {
		t.Fatal("relay did not complete normally")
	}
	if !bytes.Contains(upstream, []byte("diagnostic-probe-山")) {
		t.Error("request content lost")
	}
	if strings.Contains(tc.input, "diagnostic-probe-工具") && !bytes.Contains(upstream, []byte("diagnostic-probe-工具")) {
		t.Error("nested tool arguments lost")
	}
	if result := gjson.GetBytes(rec.Body.Bytes(), tc.resultPath); !result.Exists() || result.String() != gjson.Get(tc.reply, tc.resultPath).String() {
		t.Error("downstream result changed")
	}
	// No late overrides in this fixture. Passthrough logs before the model rewrite.
	size := len(upstream)
	if tc.passthrough {
		size = len(tc.input)
		if gjson.GetBytes(upstream, "extra").Raw != gjson.Get(tc.input, "extra").Raw {
			t.Error("passthrough extension changed")
		}
		if size == len(upstream) || gjson.GetBytes(upstream, "model").String() != "longer-mapped-name" {
			t.Error("expected distinct source and rewritten body sizes")
		}
	}
	if debug {
		want := fmt.Sprintf("%s%d", prefix, size)
		matches := 0
		for _, line := range strings.Split(logged, "\n") {
			if strings.HasPrefix(line, "[DEBUG] ") && strings.HasSuffix(strings.TrimSpace(line), want) {
				matches++
			}
		}
		if matches != 1 || strings.Count(logged, prefix) != 1 {
			t.Errorf("expected exactly one %s diagnostic of %d bytes", tc.label, size)
		}
	}
	return diagnosticResult{upstream, rec.Body.Bytes(), info.ChannelTestObserver.Usage}
}
