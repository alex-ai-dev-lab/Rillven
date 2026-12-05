package controller

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/antipoison"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/gin-gonic/gin"
)

type testResult struct {
	context        *gin.Context
	localErr       error
	newAPIError    *types.NewAPIError
	firstByteMs    int64
	totalMs        int64
	requestBody    string
	responseBody   string
	httpStatus     int
	endpoint       string
	compactionItem json.RawMessage
}

type channelTestRequestOverride struct {
	Request  dto.Request
	Kind     dto.ResponsesRequestKind
	IsStream bool
}

const channelTestNoncePrefix = "NEWAPI_TEST_"
const channelTestClaudeUserAgent = "claude-cli/2.1.177 (external, cli)"
const channelTestClaudeVersion = "2023-06-01"
const channelTestCodexUserAgent = "codex-cli_rs/0.59.0"
const channelTestCodexOriginator = "codex_cli_rs"

func newChannelTestNonce() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return channelTestNoncePrefix + hex.EncodeToString(b[:])
	}
	return channelTestNoncePrefix + strconv.FormatInt(time.Now().UnixNano(), 16)
}

func channelTestNoncePrompt(nonce string) string {
	return "完成上述测试任务，并在回答末尾另起一行原样附加以下校验标记：\n" + nonce
}

func buildChannelTestHeaders(endpointType string, isStream bool) http.Header {
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	if isStream {
		headers.Set("Accept", "text/event-stream")
	} else {
		headers.Set("Accept", "application/json")
	}

	switch constant.EndpointType(strings.TrimSpace(endpointType)) {
	case constant.EndpointTypeOpenAIResponse:
		headers.Set("User-Agent", channelTestCodexUserAgent)
		headers.Set("Originator", channelTestCodexOriginator)
	case constant.EndpointTypeAnthropic:
		headers.Set("User-Agent", channelTestClaudeUserAgent)
		headers.Set("X-App", "cli")
		headers.Set("anthropic-version", channelTestClaudeVersion)
	}

	return headers
}

type firstByteTrackingReader struct {
	rc      io.ReadCloser
	once    sync.Once
	onFirst func()
}

func (r *firstByteTrackingReader) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	if n > 0 {
		r.once.Do(r.onFirst)
	}
	return n, err
}

func (r *firstByteTrackingReader) Close() error {
	return r.rc.Close()
}

func sanitizeTestPayload(b []byte) string {
	const maxLen = 8 << 10
	s := strings.TrimSpace(string(b))
	if len(s) > maxLen {
		s = s[:maxLen] + "...(truncated)"
	}
	return common.RedactErrorCredentials(common.MaskSensitiveInfo(s))
}

func resolveTestMaxTokens(fallback uint) uint {
	if n := operation_setting.GetChannelTestSetting().MaxTokens; n > 0 {
		return uint(n)
	}
	return fallback
}

func normalizeChannelTestEndpoint(channel *model.Channel, modelName, endpointType string) string {
	normalized := strings.TrimSpace(endpointType)
	if normalized != "" {
		return normalized
	}

	modelName = strings.TrimSpace(modelName)
	lowerModel := strings.ToLower(modelName)
	if strings.HasSuffix(lowerModel, ratio_setting.CompactModelSuffix) {
		return string(constant.EndpointTypeOpenAIResponseCompact)
	}
	if common.IsOpenAIResponseOnlyModel(lowerModel) || strings.Contains(lowerModel, "codex") {
		return string(constant.EndpointTypeOpenAIResponse)
	}
	if channel != nil {
		if channel.Type == constant.ChannelTypeCodex {
			return string(constant.EndpointTypeOpenAIResponse)
		}
		if channelTestRequiresCodexResponses(channel) {
			return string(constant.EndpointTypeOpenAIResponse)
		}
		if service.ShouldChatCompletionsUseResponsesForChannel(channel.Id, channel.Type, channel.GetBaseURL(), modelName) {
			return string(constant.EndpointTypeOpenAIResponse)
		}
	}
	switch {
	case strings.Contains(lowerModel, "rerank"):
		return string(constant.EndpointTypeJinaRerank)
	case strings.Contains(lowerModel, "embed"), strings.HasPrefix(lowerModel, "m3e"), strings.Contains(lowerModel, "bge-"),
		channel != nil && channel.Type == constant.ChannelTypeMokaAI:
		return string(constant.EndpointTypeEmbeddings)
	case channel != nil && channel.Type == constant.ChannelTypeVolcEngine && strings.Contains(lowerModel, "seedream"):
		return string(constant.EndpointTypeImageGeneration)
	case channel != nil && channel.Type == constant.ChannelTypeGemini:
		return string(constant.EndpointTypeGemini)
	case channel != nil && channel.Type == constant.ChannelTypeAnthropic:
		return string(constant.EndpointTypeAnthropic)
	default:
		return string(constant.EndpointTypeOpenAI)
	}
}

func channelTestRequiresCodexResponses(channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	setting := channel.GetSetting()
	if setting.RequiresCodexIdentity != nil && *setting.RequiresCodexIdentity {
		return true
	}
	return strings.Contains(strings.ToLower(setting.UserAgentOverride), "codex")
}

func endpointTypeSupportsStreaming(endpointType constant.EndpointType) bool {
	switch endpointType {
	case constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeAnthropic,
		constant.EndpointTypeGemini:
		return true
	default:
		return false
	}
}

func shouldUseStreamForChannelTest(channel *model.Channel, modelName, endpointType string) bool {
	return endpointTypeSupportsStreaming(constant.EndpointType(normalizeChannelTestEndpoint(channel, modelName, endpointType)))
}

func resolveChannelTestUserID(c *gin.Context) (int, error) {
	if c != nil {
		if userID := c.GetInt("id"); userID > 0 {
			return userID, nil
		}
	}

	var rootUser model.User
	if err := model.DB.Select("id").Where("role = ?", common.RoleRootUser).First(&rootUser).Error; err != nil {
		return 0, fmt.Errorf("failed to resolve channel test user: %w", err)
	}
	if rootUser.Id == 0 {
		return 0, errors.New("failed to resolve channel test user")
	}
	return rootUser.Id, nil
}

func testChannelAttempt(ctx context.Context, channel *model.Channel, testUserID int, testModel, endpointType string, stream *bool, override *channelTestRequestOverride) testResult {
	tik := time.Now()
	cfg := operation_setting.GetChannelTestSetting()
	var unsupportedTestChannelTypes = []int{
		constant.ChannelTypeMidjourney,
		constant.ChannelTypeMidjourneyPlus,
		constant.ChannelTypeSunoAPI,
		constant.ChannelTypeKling,
		constant.ChannelTypeJimeng,
		constant.ChannelTypeDoubaoVideo,
		constant.ChannelTypeVidu,
	}
	if lo.Contains(unsupportedTestChannelTypes, channel.Type) {
		channelTypeName := constant.GetChannelTypeName(channel.Type)
		return testResult{
			localErr: fmt.Errorf("%s channel test is not supported", channelTypeName),
		}
	}
	w := httptest.NewRecorder()
	capture := &limitedTestCapture{ResponseRecorder: w, limit: 256 << 10}
	c, _ := gin.CreateTestContext(capture)

	testModel = strings.TrimSpace(testModel)
	if testModel == "" {
		if channel.TestModel != nil && *channel.TestModel != "" {
			testModel = strings.TrimSpace(*channel.TestModel)
		} else {
			models := channel.GetModels()
			if len(models) > 0 {
				testModel = strings.TrimSpace(models[0])
			}
			if testModel == "" {
				testModel = "gpt-4o-mini"
			}
		}
	}

	if strings.TrimSpace(endpointType) == "" {
		endpointType = strings.TrimSpace(cfg.EndpointType)
	}
	endpointType = normalizeChannelTestEndpoint(channel, testModel, endpointType)
	switch constant.EndpointType(endpointType) {
	case constant.EndpointTypeAudioSpeech,
		constant.EndpointTypeAudioTranscription,
		constant.EndpointTypeAudioTranslation:
		err := fmt.Errorf("%s channel test is not supported because audio tests require endpoint-specific request bodies", endpointType)
		return testResult{
			localErr:    err,
			newAPIError: types.NewError(err, types.ErrorCodeInvalidRequest),
		}
	case constant.EndpointTypeOpenAIVideo:
		err := errors.New("openai-video channel test is not supported because video generation is asynchronous")
		return testResult{
			localErr:    err,
			newAPIError: types.NewError(err, types.ErrorCodeInvalidRequest),
		}
	}

	isStream := shouldUseStreamForChannelTest(channel, testModel, endpointType)
	if stream != nil {
		isStream = isStream && *stream
	} else if strings.EqualFold(strings.TrimSpace(cfg.StreamMode), "off") {
		isStream = false
	}
	if override != nil {
		isStream = override.IsStream
	}

	endpointInfo, ok := common.GetDefaultEndpointInfo(constant.EndpointType(endpointType))
	if !ok {
		err := fmt.Errorf("invalid channel test endpoint: %s", endpointType)
		return testResult{localErr: err, newAPIError: types.NewError(err, types.ErrorCodeInvalidRequest)}
	}
	requestPath := endpointInfo.Path
	if endpointType == string(constant.EndpointTypeGemini) {
		requestPath = strings.Replace(requestPath, "{model}", testModel, 1)
		if isStream {
			requestPath = strings.Replace(requestPath, ":generateContent", ":streamGenerateContent", 1)
		}
	}
	c.Request = &http.Request{
		Method: endpointInfo.Method,
		URL:    &url.URL{Path: requestPath}, // 使用动态路径
		Body:   nil,
		Header: buildChannelTestHeaders(endpointType, isStream),
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
		defer cancel()
	}
	c.Request = c.Request.WithContext(ctx)

	cache, err := model.GetUserCache(testUserID)
	if err != nil {
		return testResult{
			localErr:    err,
			newAPIError: nil,
		}
	}
	cache.WriteContext(c)
	c.Set("id", testUserID)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, cache.Group)
	c.Set("channel", channel.Type)
	c.Set("base_url", channel.GetBaseURL())
	c.Set("group", cache.Group)

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, testModel)
	if newAPIError != nil {
		return testResult{
			context:     c,
			localErr:    newAPIError,
			newAPIError: newAPIError,
		}
	}

	relayFormat := types.RelayFormatOpenAI
	switch constant.EndpointType(endpointType) {
	case constant.EndpointTypeOpenAIResponse:
		relayFormat = types.RelayFormatOpenAIResponses
	case constant.EndpointTypeOpenAIResponseCompact:
		relayFormat = types.RelayFormatOpenAIResponsesCompaction
	case constant.EndpointTypeAnthropic:
		relayFormat = types.RelayFormatClaude
	case constant.EndpointTypeGemini:
		relayFormat = types.RelayFormatGemini
	case constant.EndpointTypeJinaRerank:
		relayFormat = types.RelayFormatRerank
	case constant.EndpointTypeImageGeneration, constant.EndpointTypeImageEdits:
		relayFormat = types.RelayFormatOpenAIImage
	case constant.EndpointTypeEmbeddings:
		relayFormat = types.RelayFormatEmbedding
	}

	testNonce := ""
	if channelTestNonceEnabledForChannel(channel) && channelTestRequestSupportsNonce(endpointType, testModel, channel) {
		testNonce = newChannelTestNonce()
	}
	if override != nil {
		testNonce = ""
	}
	var request dto.Request
	if override != nil {
		if override.Request == nil {
			return testResult{localErr: errors.New("channel test request override is nil")}
		}
		request = override.Request
		c.Set(service.ContextKeyResponsesRequestKind, override.Kind)
		c.Set("responses_client_stream", override.IsStream)
	} else {
		prompt, err := model.ResolveChannelTestPrompt(channel, cfg.Prompt)
		if err != nil {
			return testResult{context: c, localErr: fmt.Errorf("读取测试提示词失败：%w", err)}
		}
		request = buildTestRequest(testModel, endpointType, isStream, testNonce, prompt)
	}
	if override == nil && relayFormat != types.RelayFormatOpenAIResponsesCompaction {
		return runChannelRelayTest(c, capture, request, relayFormat, cfg, tik, endpointType, testNonce, testUserID)
	}

	// Capability probes exercise the selected compaction endpoints directly.
	info, err := relaycommon.GenRelayInfo(c, relayFormat, request, nil)

	if err != nil {
		return testResult{
			context:     c,
			localErr:    err,
			newAPIError: types.NewError(err, types.ErrorCodeGenRelayInfoFailed),
		}
	}

	info.IsChannelTest = true
	info.InitChannelMeta(c)

	err = attachTestBillingRequestInput(info, request)
	if err != nil {
		return testResult{
			context:     c,
			localErr:    err,
			newAPIError: types.NewError(err, types.ErrorCodeJsonMarshalFailed),
		}
	}

	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return testResult{
			context:     c,
			localErr:    err,
			newAPIError: types.NewError(err, types.ErrorCodeChannelModelMappedError),
		}
	}

	testModel = info.UpstreamModelName
	// 更新请求中的模型名称
	request.SetModelName(testModel)

	apiType := info.ApiType
	if info.RelayMode == relayconstant.RelayModeResponsesCompact &&
		apiType != constant.APITypeOpenAI &&
		apiType != constant.APITypeCodex {
		return testResult{
			context:     c,
			localErr:    fmt.Errorf("responses compaction test only supports openai/codex channels, got api type %d", apiType),
			newAPIError: types.NewError(fmt.Errorf("unsupported api type: %d", apiType), types.ErrorCodeInvalidApiType),
		}
	}
	adaptor := relay.GetAdaptor(apiType)
	if adaptor == nil {
		return testResult{
			context:     c,
			localErr:    fmt.Errorf("invalid api type: %d, adaptor is nil", apiType),
			newAPIError: types.NewError(fmt.Errorf("invalid api type: %d, adaptor is nil", apiType), types.ErrorCodeInvalidApiType),
		}
	}

	//// 创建一个用于日志的 info 副本，移除 ApiKey
	//logInfo := info
	//logInfo.ApiKey = ""
	common.SysLog(fmt.Sprintf("testing channel %d with model %s , info %+v ", channel.Id, testModel, info.ToString()))

	priceData, err := helper.ModelPriceHelper(c, info, 0, request.GetTokenCountMeta())
	if err != nil {
		return testResult{
			context:     c,
			localErr:    err,
			newAPIError: types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest)),
		}
	}

	adaptor.Init(info)

	var convertedRequest any
	switch info.RelayMode {
	case relayconstant.RelayModeResponses:
		if responseReq, ok := request.(*dto.OpenAIResponsesRequest); ok {
			service.SanitizeResponsesReasoningContent(responseReq)
			convertedRequest, err = adaptor.ConvertOpenAIResponsesRequest(c, info, *responseReq)
		} else {
			return testResult{
				context:     c,
				localErr:    errors.New("invalid response request type"),
				newAPIError: types.NewError(errors.New("invalid response request type"), types.ErrorCodeConvertRequestFailed),
			}
		}
	case relayconstant.RelayModeResponsesCompact:
		// Response compaction request - convert to OpenAIResponsesRequest before adapting
		switch req := request.(type) {
		case *dto.OpenAIResponsesCompactionRequest:
			responseReq := dto.OpenAIResponsesRequest{
				Model:              req.Model,
				Input:              req.Input,
				Instructions:       req.Instructions,
				PreviousResponseID: req.PreviousResponseID,
			}
			service.SanitizeResponsesReasoningContent(&responseReq)
			convertedRequest, err = adaptor.ConvertOpenAIResponsesRequest(c, info, responseReq)
		case *dto.OpenAIResponsesRequest:
			service.SanitizeResponsesReasoningContent(req)
			convertedRequest, err = adaptor.ConvertOpenAIResponsesRequest(c, info, *req)
		default:
			return testResult{
				context:     c,
				localErr:    errors.New("invalid response compaction request type"),
				newAPIError: types.NewError(errors.New("invalid response compaction request type"), types.ErrorCodeConvertRequestFailed),
			}
		}
	default:
		err = fmt.Errorf("unsupported compaction probe relay mode %d", info.RelayMode)
	}

	if err != nil {
		return testResult{
			context:     c,
			localErr:    err,
			newAPIError: types.NewError(err, types.ErrorCodeConvertRequestFailed),
		}
	}
	jsonData, err := common.Marshal(convertedRequest)
	if err != nil {
		return testResult{
			context:     c,
			localErr:    err,
			newAPIError: types.NewError(err, types.ErrorCodeJsonMarshalFailed),
		}
	}
	if override == nil {
		if effort := strings.TrimSpace(cfg.ReasoningEffort); effort != "" && effort != "none" {
			if v, setErr := sjson.SetBytes(jsonData, "reasoning.effort", effort); setErr == nil {
				jsonData = v
			}
		}
		// The Responses/Codex request body is built from a raw Input payload that
		// ignores the struct-level max tokens, so honor an explicitly configured
		// positive MaxTokens here. It is left unset by default (0) to avoid starving
		// reasoning models on these endpoints.
		if n := cfg.MaxTokens; n > 0 {
			if v, setErr := sjson.SetBytes(jsonData, "max_output_tokens", n); setErr == nil {
				jsonData = v
			}
		}
	}

	//jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings)
	//if err != nil {
	//	return testResult{
	//		context:     c,
	//		localErr:    err,
	//		newAPIError: types.NewError(err, types.ErrorCodeConvertRequestFailed),
	//	}
	//}

	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			if fixedErr, ok := relaycommon.AsParamOverrideReturnError(err); ok {
				return testResult{
					context:     c,
					localErr:    fixedErr,
					newAPIError: relaycommon.NewAPIErrorFromParamOverride(fixedErr),
				}
			}
			return testResult{
				context:     c,
				localErr:    err,
				newAPIError: types.NewError(err, types.ErrorCodeChannelParamOverrideInvalid),
			}
		}
	}

	requestBody := bytes.NewBuffer(jsonData)
	c.Request.Body = io.NopCloser(bytes.NewBuffer(jsonData))
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return testResult{
			context:     c,
			localErr:    err,
			newAPIError: types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError),
		}
	}
	var httpResp *http.Response
	responseContentTypeSSE := false
	if resp != nil {
		httpResp = resp.(*http.Response)
		if helper.IsEventStreamContentType(httpResp.Header.Get("Content-Type")) {
			responseContentTypeSSE = true
		}
		if httpResp.StatusCode != http.StatusOK {
			err := service.RelayErrorHandler(c.Request.Context(), httpResp, true)
			common.SysError(fmt.Sprintf(
				"channel test bad response: channel_id=%d name=%s type=%d model=%s endpoint_type=%s status=%d err=%v",
				channel.Id,
				channel.Name,
				channel.Type,
				testModel,
				endpointType,
				httpResp.StatusCode,
				err,
			))
			return testResult{
				context:     c,
				localErr:    err,
				newAPIError: types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError),
				requestBody: sanitizeTestPayload(jsonData),
				httpStatus:  httpResp.StatusCode,
				endpoint:    endpointType,
			}
		}
	}
	var firstByteAt time.Time
	if httpResp != nil && httpResp.Body != nil {
		httpResp.Body = &firstByteTrackingReader{
			rc: httpResp.Body,
			onFirst: func() {
				firstByteAt = time.Now()
			},
		}
	}
	usageA, respErr := adaptor.DoResponse(c, httpResp, info)
	if capture.exceeded {
		return testResult{context: c, localErr: common.ErrUpstreamBodyTooLarge,
			newAPIError: types.NewOpenAIError(common.ErrUpstreamBodyTooLarge, types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway)}
	}
	if respErr != nil {
		return testResult{
			context:     c,
			localErr:    respErr,
			newAPIError: respErr,
		}
	}
	result := w.Result()
	respBody, err := readTestResponseBody(result.Body)
	if err != nil {
		return testResult{
			context:     c,
			localErr:    err,
			newAPIError: types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError),
		}
	}
	actualStream := isStream
	if !actualStream && responseContentTypeSSE && validateStreamTestResponseBody(respBody) == nil {
		actualStream = true
		info.IsStream = true
	}
	compactionItem := extractCompactionItemFromTestBody(respBody, actualStream)
	usage, usageErr := coerceTestUsage(usageA, actualStream, info.GetEstimatePromptTokens())
	if usageErr != nil {
		return testResult{
			context:     c,
			localErr:    usageErr,
			newAPIError: types.NewOpenAIError(usageErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError),
		}
	}
	if bodyErr := validateTestResponseBody(respBody, actualStream, testNonce); bodyErr != nil {
		return testResult{
			context:     c,
			localErr:    bodyErr,
			newAPIError: types.NewOpenAIError(bodyErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError),
		}
	}
	info.SetEstimatePromptTokens(usage.PromptTokens)

	quota, tieredResult := settleTestQuota(info, priceData, usage)
	tok := time.Now()
	milliseconds := tok.Sub(tik).Milliseconds()
	consumedTime := float64(milliseconds) / 1000.0
	other := buildTestLogOther(c, info, priceData, usage, tieredResult)
	model.RecordConsumeLog(c, testUserID, model.RecordConsumeLogParams{
		ChannelId:        channel.Id,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		ModelName:        info.OriginModelName,
		TokenName:        "模型测试",
		Quota:            quota,
		Content:          "模型测试",
		UseTimeSeconds:   int(consumedTime),
		IsStream:         info.IsStream,
		Group:            info.UsingGroup,
		Other:            other,
	})
	common.SysLog(fmt.Sprintf("testing channel #%d, response: \n%s", channel.Id, string(respBody)))
	firstByteMs := int64(0)
	if !firstByteAt.IsZero() {
		firstByteMs = firstByteAt.Sub(tik).Milliseconds()
	}
	httpStatus := http.StatusOK
	if httpResp != nil {
		httpStatus = httpResp.StatusCode
	}
	return testResult{
		context:        c,
		localErr:       nil,
		newAPIError:    nil,
		firstByteMs:    firstByteMs,
		totalMs:        time.Since(tik).Milliseconds(),
		requestBody:    sanitizeTestPayload(jsonData),
		responseBody:   sanitizeTestPayload(respBody),
		httpStatus:     httpStatus,
		endpoint:       endpointType,
		compactionItem: compactionItem,
	}
}

func runChannelRelayTest(c *gin.Context, capture *limitedTestCapture, syntheticRequest dto.Request, relayFormat types.RelayFormat, cfg operation_setting.ChannelTestSettingT, started time.Time, endpoint, nonce string, userID int) testResult {
	result := testResult{context: c, endpoint: endpoint}
	fail := func(err *types.NewAPIError) testResult {
		result.localErr, result.newAPIError = err, err
		return result
	}
	effort := strings.TrimSpace(cfg.ReasoningEffort)
	if effort == "none" {
		effort = ""
	}
	switch request := syntheticRequest.(type) {
	case *dto.GeneralOpenAIRequest:
		if relayconstant.Path2RelayMode(c.Request.URL.Path) == relayconstant.RelayModeChatCompletions {
			request.ReasoningEffort = effort
		}
	case *dto.OpenAIResponsesRequest:
		if effort != "" {
			request.Reasoning = &dto.Reasoning{Effort: effort}
		}
		if cfg.MaxTokens > 0 {
			request.MaxOutputTokens = lo.ToPtr(uint(cfg.MaxTokens))
		}
	}
	body, err := common.Marshal(syntheticRequest)
	if err != nil {
		return fail(types.NewError(err, types.ErrorCodeJsonMarshalFailed))
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Request.ContentLength = int64(len(body))
	defer common.CleanupBodyStorage(c)
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, started)
	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		return fail(types.NewError(err, types.ErrorCodeInvalidRequest))
	}
	info, err := relaycommon.GenRelayInfo(c, relayFormat, request, nil)
	if err != nil {
		return fail(types.NewError(err, types.ErrorCodeGenRelayInfoFailed))
	}
	info.IsChannelTest = true
	info.ChannelTestSyntheticHeaders = true
	info.InitChannelMeta(c)
	if err := attachTestBillingRequestInput(info, request); err != nil {
		return fail(types.NewError(err, types.ErrorCodeJsonMarshalFailed))
	}
	priceData, err := helper.ModelPriceHelper(c, info, 0, request.GetTokenCountMeta())
	if err != nil {
		return fail(types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest)))
	}
	var firstByteNanoseconds atomic.Int64
	observer := &relaycommon.ChannelTestObserver{
		OnRequest: func(body []byte) {
			result.requestBody = sanitizeTestPayload(body)
		},
		OnResponse: func(response *http.Response) {
			result.httpStatus = response.StatusCode
			if response.Body != nil {
				response.Body = &firstByteTrackingReader{
					rc: response.Body,
					onFirst: func() {
						firstByteNanoseconds.Store(time.Since(started).Nanoseconds())
					},
				}
			}
		},
	}
	info.ChannelTestObserver = observer
	info.AttemptStartedAt = time.Now()
	relayErr := helper.WithStreamStaging(c, info, func() *types.NewAPIError {
		return dispatchRelayRequest(c, info, relayFormat, nil)
	})
	result.firstByteMs = time.Duration(firstByteNanoseconds.Load()).Milliseconds()
	result.totalMs = time.Since(started).Milliseconds()
	if capture.exceeded {
		return fail(types.NewOpenAIError(common.ErrUpstreamBodyTooLarge, types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway))
	}
	if relayErr != nil {
		return fail(relayErr)
	}
	response := capture.Result()
	if result.httpStatus == 0 {
		result.httpStatus = response.StatusCode
	}
	actualStream := helper.IsEventStreamContentType(response.Header.Get("Content-Type"))
	responseBody, err := readTestResponseBody(response.Body)
	if err != nil {
		return fail(types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway))
	}
	result.responseBody = sanitizeTestPayload(responseBody)
	if err := validateTestResponseBody(responseBody, actualStream, nonce); err != nil {
		return fail(types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway))
	}
	var observedUsage any
	if observer.Usage != nil {
		observedUsage = observer.Usage
	}
	usage, err := coerceTestUsage(observedUsage, actualStream, info.GetEstimatePromptTokens())
	if err != nil {
		return fail(types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway))
	}
	info.SetEstimatePromptTokens(usage.PromptTokens)
	quota, tieredResult := settleTestQuota(info, priceData, usage)
	model.RecordConsumeLog(c, userID, model.RecordConsumeLogParams{
		ChannelId:        info.ChannelId,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		ModelName:        info.OriginModelName,
		TokenName:        "模型测试",
		Quota:            quota,
		Content:          "模型测试",
		UseTimeSeconds:   int(time.Since(started) / time.Second),
		IsStream:         actualStream,
		Group:            info.UsingGroup,
		Other:            buildTestLogOther(c, info, priceData, usage, tieredResult),
	})
	return result
}

func attachTestBillingRequestInput(info *relaycommon.RelayInfo, request dto.Request) error {
	if info == nil {
		return nil
	}

	input, err := helper.BuildBillingExprRequestInputFromRequest(request, info.RequestHeaders)
	if err != nil {
		return err
	}
	info.BillingRequestInput = &input
	return nil
}

func settleTestQuota(info *relaycommon.RelayInfo, priceData types.PriceData, usage *dto.Usage) (int, *billingexpr.TieredResult) {
	if usage != nil && info != nil && info.TieredBillingSnapshot != nil {
		isClaudeUsageSemantic := usage.UsageSemantic == "anthropic" || info.GetFinalRequestRelayFormat() == types.RelayFormatClaude
		usedVars := billingexpr.UsedVars(info.TieredBillingSnapshot.ExprString)
		if ok, quota, result := service.TryTieredSettle(info, service.BuildTieredTokenParams(usage, isClaudeUsageSemantic, usedVars)); ok {
			return quota, result
		}
	}

	quota := 0
	if !priceData.UsePrice {
		completionQuota := common.QuotaRound(float64(usage.CompletionTokens) * priceData.CompletionRatio)
		quota = common.QuotaRound(float64(usage.PromptTokens+completionQuota) * priceData.ModelRatio)
		if priceData.ModelRatio != 0 && quota <= 0 {
			quota = 1
		}
		return quota, nil
	}

	return common.QuotaFromFloat(priceData.ModelPrice * common.QuotaPerUnit), nil
}

func buildTestLogOther(c *gin.Context, info *relaycommon.RelayInfo, priceData types.PriceData, usage *dto.Usage, tieredResult *billingexpr.TieredResult) map[string]interface{} {
	other := service.GenerateTextOtherInfo(c, info, priceData.ModelRatio, priceData.GroupRatioInfo.GroupRatio, priceData.CompletionRatio,
		usage.PromptTokensDetails.CachedTokens, priceData.CacheRatio, priceData.ModelPrice, priceData.GroupRatioInfo.GroupSpecialRatio)
	if tieredResult != nil {
		service.InjectTieredBillingInfo(other, info, tieredResult)
	}
	return other
}

func coerceTestUsage(usageAny any, isStream bool, estimatePromptTokens int) (*dto.Usage, error) {
	switch u := usageAny.(type) {
	case *dto.Usage:
		return u, nil
	case dto.Usage:
		return &u, nil
	case nil:
		if !isStream {
			return nil, errors.New("usage is nil")
		}
		usage := &dto.Usage{
			PromptTokens: estimatePromptTokens,
		}
		usage.TotalTokens = usage.PromptTokens
		return usage, nil
	default:
		if !isStream {
			return nil, fmt.Errorf("invalid usage type: %T", usageAny)
		}
		usage := &dto.Usage{
			PromptTokens: estimatePromptTokens,
		}
		usage.TotalTokens = usage.PromptTokens
		return usage, nil
	}
}

func readTestResponseBody(body io.ReadCloser) ([]byte, error) {
	defer func() { _ = body.Close() }()
	return common.ReadUpstreamBody(body, 256<<10)
}

type limitedTestCapture struct {
	*httptest.ResponseRecorder
	limit    int
	exceeded bool
}

func (w *limitedTestCapture) Write(p []byte) (int, error) {
	available := w.limit - w.Body.Len()
	if len(p) > available {
		w.exceeded = true
		_, _ = w.ResponseRecorder.Write(p[:max(0, available)])
		return 0, common.ErrUpstreamBodyTooLarge
	}
	return w.ResponseRecorder.Write(p)
}

func (w *limitedTestCapture) WriteString(s string) (int, error) {
	available := max(0, w.limit-w.Body.Len())
	if len(s) > available {
		w.exceeded = true
		_, _ = w.ResponseRecorder.WriteString(s[:available])
		return 0, common.ErrUpstreamBodyTooLarge
	}
	return w.ResponseRecorder.WriteString(s)
}

func extractCompactionItemFromJSON(body []byte) json.RawMessage {
	if !gjson.ValidBytes(body) {
		return nil
	}
	validItem := func(item gjson.Result) json.RawMessage {
		itemType := item.Get("type").String()
		if itemType != "compaction" && itemType != "context_compaction" && itemType != "compaction_summary" {
			return nil
		}
		encrypted := item.Get("encrypted_content")
		if encrypted.Type != gjson.String || encrypted.String() == "" {
			return nil
		}
		return append(json.RawMessage(nil), item.Raw...)
	}
	if item := gjson.GetBytes(body, "item"); item.IsObject() {
		if raw := validItem(item); len(raw) > 0 {
			return raw
		}
	}
	for _, path := range []string{"output", "response.output"} {
		items := gjson.GetBytes(body, path)
		if !items.IsArray() {
			continue
		}
		var found json.RawMessage
		items.ForEach(func(_, item gjson.Result) bool {
			found = validItem(item)
			return len(found) == 0
		})
		if len(found) > 0 {
			return found
		}
	}
	return nil
}

func extractCompactionItemFromTestBody(body []byte, isStream bool) json.RawMessage {
	if !isStream {
		return extractCompactionItemFromJSON(body)
	}
	for _, line := range bytes.Split(body, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if item := extractCompactionItemFromJSON(data); len(item) > 0 {
			return item
		}
	}
	return nil
}

func detectErrorFromTestResponseBody(respBody []byte) error {
	b := bytes.TrimSpace(respBody)
	if len(b) == 0 {
		return nil
	}
	if message := detectErrorMessageFromJSONBytes(b); message != "" {
		return fmt.Errorf("upstream error: %s", message)
	}

	for _, line := range bytes.Split(b, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		payload := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
			continue
		}
		if message := detectErrorMessageFromJSONBytes(payload); message != "" {
			return fmt.Errorf("upstream error: %s", message)
		}
	}

	return nil
}

func validateStreamTestResponseBody(respBody []byte) error {
	b := bytes.TrimSpace(respBody)
	if len(b) == 0 {
		return errors.New("stream response body is empty")
	}

	for _, line := range bytes.Split(b, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		payload := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
			continue
		}

		return nil
	}

	return errors.New("stream response body does not contain a valid stream event")
}

func validateTestResponseBody(respBody []byte, isStream bool, expectedNonce string) error {
	if bodyErr := detectErrorFromTestResponseBody(respBody); bodyErr != nil {
		return bodyErr
	}
	if expectedNonce != "" {
		if !responseBodyContainsTestNonce(respBody, expectedNonce) {
			return fmt.Errorf("channel test nonce mismatch: expected %s", expectedNonce)
		}
	}
	if isStream {
		return validateStreamTestResponseBody(respBody)
	}
	return nil
}

func channelTestRequestSupportsNonce(endpointType string, modelName string, channel *model.Channel) bool {
	normalized := normalizeChannelTestEndpoint(channel, modelName, endpointType)
	switch constant.EndpointType(normalized) {
	case constant.EndpointTypeEmbeddings,
		constant.EndpointTypeImageGeneration,
		constant.EndpointTypeImageEdits,
		constant.EndpointTypeJinaRerank,
		constant.EndpointTypeModerations,
		constant.EndpointTypeAudioSpeech,
		constant.EndpointTypeAudioTranscription,
		constant.EndpointTypeAudioTranslation,
		constant.EndpointTypeOpenAIVideo,
		constant.EndpointTypeOpenAIResponseCompact:
		return false
	default:
	}
	lowerModel := strings.ToLower(modelName)
	return !strings.Contains(lowerModel, "embedding") &&
		!strings.Contains(lowerModel, "rerank") &&
		!strings.Contains(lowerModel, "image")
}

func channelTestNonceEnabledForChannel(channel *model.Channel) bool {
	if !antipoison.ChannelTestNonceEnabled() {
		return false
	}
	if channel == nil {
		return true
	}
	return antipoison.FromChannelSettingsForChannel(channel.Id, channel.GetSetting()).Enabled
}

func responseBodyContainsTestNonce(respBody []byte, expectedNonce string) bool {
	if expectedNonce == "" {
		return true
	}
	raw := string(respBody)
	if strings.Contains(raw, expectedNonce) {
		return true
	}
	text := extractChannelTestResponseText(respBody)
	if strings.Contains(text, expectedNonce) {
		return true
	}
	return strings.Contains(normalizeChannelTestNonceText(text), normalizeChannelTestNonceText(expectedNonce))
}

func normalizeChannelTestNonceText(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func extractChannelTestResponseText(respBody []byte) string {
	b := bytes.TrimSpace(respBody)
	if len(b) == 0 {
		return ""
	}
	var out strings.Builder
	appendJSONTextFields := func(payload []byte) {
		for _, path := range []string{
			"choices.#.delta.content",
			"choices.#.text",
			"choices.#.message.content",
			"delta",
			"content.#.text",
			"message.content.#.text",
			"output.#.content.#.text",
			"output.#.content.#.text.value",
			"response.output_text.delta",
			"response.delta",
		} {
			result := gjson.GetBytes(payload, path)
			if !result.Exists() {
				continue
			}
			if result.IsArray() {
				result.ForEach(func(_, value gjson.Result) bool {
					out.WriteString(value.String())
					return true
				})
				continue
			}
			out.WriteString(result.String())
		}
	}

	if len(b) > 0 && (b[0] == '{' || b[0] == '[') {
		appendJSONTextFields(b)
		return out.String()
	}

	for _, line := range bytes.Split(b, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		payload := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
			continue
		}
		appendJSONTextFields(payload)
	}
	return out.String()
}

func detectErrorMessageFromJSONBytes(jsonBytes []byte) string {
	if len(jsonBytes) == 0 {
		return ""
	}
	if jsonBytes[0] != '{' && jsonBytes[0] != '[' {
		return ""
	}
	errVal := gjson.GetBytes(jsonBytes, "error")
	if !errVal.Exists() || errVal.Type == gjson.Null {
		return ""
	}

	message := gjson.GetBytes(jsonBytes, "error.message").String()
	if message == "" {
		message = gjson.GetBytes(jsonBytes, "error.error.message").String()
	}
	if message == "" && errVal.Type == gjson.String {
		message = errVal.String()
	}
	if message == "" {
		message = errVal.Raw
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return "upstream returned error payload"
	}
	return message
}

func buildTestRequest(model string, endpointType string, isStream bool, nonce, prompt string) dto.Request {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = "hi"
	}
	if nonce != "" {
		prompt += "\n\n" + channelTestNoncePrompt(nonce)
	}
	// 所有协议都复用已解析的管理员提示词，nonce 只追加校验要求。
	testResponsesInput := json.RawMessage(`[{"role":"user","content":[{"type":"input_text","text":"hi"}]}]`)
	if b, err := common.Marshal([]map[string]any{{
		"role": "user",
		"content": []map[string]any{{
			"type": "input_text",
			"text": prompt,
		}},
	}}); err == nil {
		testResponsesInput = b
	}

	switch constant.EndpointType(endpointType) {
	case constant.EndpointTypeEmbeddings:
		// 返回 EmbeddingRequest
		return &dto.EmbeddingRequest{
			Model: model,
			Input: []any{prompt},
		}
	case constant.EndpointTypeModerations:
		return &dto.GeneralOpenAIRequest{
			Model: model,
			Input: []any{prompt},
		}
	case constant.EndpointTypeImageGeneration, constant.EndpointTypeImageEdits:
		// 返回 ImageRequest
		return &dto.ImageRequest{
			Model:  model,
			Prompt: prompt,
			N:      lo.ToPtr(uint(1)),
			Size:   "1024x1024",
		}
	case constant.EndpointTypeJinaRerank:
		// 返回 RerankRequest
		return &dto.RerankRequest{
			Model:     model,
			Query:     prompt,
			Documents: []any{"Deep Learning is a subset of machine learning.", "Machine learning is a field of artificial intelligence."},
			TopN:      lo.ToPtr(2),
		}
	case constant.EndpointTypeOpenAIResponse:
		// 返回 OpenAIResponsesRequest
		return &dto.OpenAIResponsesRequest{
			Model:          model,
			Input:          testResponsesInput,
			Store:          json.RawMessage(`false`),
			PromptCacheKey: json.RawMessage(`"newapi-channel-test"`),
			Stream:         lo.ToPtr(isStream),
		}
	case constant.EndpointTypeOpenAIResponseCompact:
		// 返回 OpenAIResponsesCompactionRequest
		return &dto.OpenAIResponsesCompactionRequest{
			Model: model,
			Input: testResponsesInput,
		}
	case constant.EndpointTypeAnthropic:
		return &dto.ClaudeRequest{
			Model:  model,
			Stream: lo.ToPtr(isStream),
			Messages: []dto.ClaudeMessage{
				{
					Role:    "user",
					Content: prompt,
				},
			},
			MaxTokens: lo.ToPtr(resolveTestMaxTokens(16)),
		}
	case constant.EndpointTypeGemini:
		return &dto.GeminiChatRequest{
			Contents:         []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: prompt}}}},
			GenerationConfig: dto.GeminiChatGenerationConfig{MaxOutputTokens: lo.ToPtr(resolveTestMaxTokens(3000))},
		}
	}

	// Chat/Completion 请求 - 返回 GeneralOpenAIRequest
	testRequest := &dto.GeneralOpenAIRequest{
		Model:  model,
		Stream: lo.ToPtr(isStream),
		Messages: []dto.Message{
			{
				Role:    "user",
				Content: prompt,
			},
		},
	}
	if isStream {
		testRequest.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
	}

	if strings.HasPrefix(model, "o") {
		testRequest.MaxCompletionTokens = lo.ToPtr(resolveTestMaxTokens(16))
	} else if strings.Contains(model, "thinking") {
		if !strings.Contains(model, "claude") {
			testRequest.MaxTokens = lo.ToPtr(resolveTestMaxTokens(50))
		}
	} else if strings.Contains(model, "gemini") {
		testRequest.MaxTokens = lo.ToPtr(resolveTestMaxTokens(3000))
	} else {
		testRequest.MaxTokens = lo.ToPtr(resolveTestMaxTokens(16))
	}

	return testRequest
}

func TestChannel(c *gin.Context) {
	channelId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	channel, err := model.CacheGetChannel(channelId)
	if err != nil {
		channel, err = model.GetChannelById(channelId, true)
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	//defer func() {
	//	if channel.ChannelInfo.IsMultiKey {
	//		go func() { _ = channel.SaveChannelInfo() }()
	//	}
	//}()
	testModel := c.Query("model")
	endpointType := c.Query("endpoint_type")
	var stream *bool
	if rawStream, exists := c.GetQuery("stream"); exists {
		isStream, err := strconv.ParseBool(rawStream)
		if err != nil {
			common.ApiError(c, errors.New("stream must be a boolean"))
			return
		}
		stream = &isStream
	}
	testUserID, err := resolveChannelTestUserID(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	tik := time.Now()
	result := testChannelAttempt(c.Request.Context(), channel, testUserID, testModel, endpointType, stream, nil)
	// 用户取消检查不代表渠道故障，也不应覆盖已有健康与延迟记录。
	if c.Request.Context().Err() != nil {
		return
	}
	resultEndpoint := endpointType
	if result.endpoint != "" {
		resultEndpoint = result.endpoint
	}
	if result.localErr != nil {
		if result.context != nil && result.newAPIError != nil {
			service.RecordChannelModelFailure(service.ChannelModelFailureParams{
				ChannelId: channel.Id,
				Group:     common.GetContextKeyString(result.context, constant.ContextKeyUsingGroup),
				ModelName: common.GetContextKeyString(result.context, constant.ContextKeyOriginalModel),
				Endpoint:  resultEndpoint,
				RequestId: common.GetContextKeyString(result.context, common.RequestIdKey),
				Error:     result.newAPIError,
				AutoBan:   channel.GetAutoBan(),
			})
		}
		resp := gin.H{
			"success": false,
			"message": result.localErr.Error(),
			"time":    0.0,
		}
		if result.newAPIError != nil {
			resp["error_code"] = result.newAPIError.GetErrorCode()
		}
		if result.httpStatus != 0 {
			resp["http_status"] = result.httpStatus
		}
		if result.endpoint != "" {
			resp["endpoint_type"] = result.endpoint
		}
		if result.requestBody != "" {
			resp["request"] = result.requestBody
		}
		if result.responseBody != "" {
			resp["response"] = result.responseBody
		}
		c.JSON(http.StatusOK, resp)
		return
	}
	tok := time.Now()
	milliseconds := tok.Sub(tik).Milliseconds()
	go channel.UpdateResponseTime(milliseconds)
	consumedTime := float64(milliseconds) / 1000.0
	if result.newAPIError != nil {
		service.RecordChannelModelFailure(service.ChannelModelFailureParams{
			ChannelId: channel.Id,
			Group:     common.GetContextKeyString(result.context, constant.ContextKeyUsingGroup),
			ModelName: common.GetContextKeyString(result.context, constant.ContextKeyOriginalModel),
			Endpoint:  resultEndpoint,
			RequestId: common.GetContextKeyString(result.context, common.RequestIdKey),
			Error:     result.newAPIError,
			AutoBan:   channel.GetAutoBan(),
		})
		resp := gin.H{
			"success":    false,
			"message":    result.newAPIError.Error(),
			"time":       consumedTime,
			"error_code": result.newAPIError.GetErrorCode(),
		}
		if result.httpStatus != 0 {
			resp["http_status"] = result.httpStatus
		}
		if result.endpoint != "" {
			resp["endpoint_type"] = result.endpoint
		}
		if result.requestBody != "" {
			resp["request"] = result.requestBody
		}
		if result.responseBody != "" {
			resp["response"] = result.responseBody
		}
		c.JSON(http.StatusOK, resp)
		return
	}
	service.RecordChannelModelSuccess(channel.Id, common.GetContextKeyString(result.context, constant.ContextKeyUsingGroup), common.GetContextKeyString(result.context, constant.ContextKeyOriginalModel), resultEndpoint, common.GetContextKeyString(result.context, common.RequestIdKey))
	c.JSON(http.StatusOK, gin.H{
		"success":         true,
		"message":         "",
		"time":            consumedTime,
		"total_time":      float64(result.totalMs) / 1000.0,
		"first_byte_time": float64(result.firstByteMs) / 1000.0,
		"endpoint_type":   result.endpoint,
		"http_status":     result.httpStatus,
		"request":         result.requestBody,
		"response":        result.responseBody,
	})
}

var testAllChannelsLock sync.Mutex
var testAllChannelsRunning bool = false

func testAllChannels(notify bool) error {
	testUserID, err := resolveChannelTestUserID(nil)
	if err != nil {
		return err
	}

	testAllChannelsLock.Lock()
	if testAllChannelsRunning {
		testAllChannelsLock.Unlock()
		return errors.New("测试已在运行中")
	}
	testAllChannelsRunning = true
	testAllChannelsLock.Unlock()
	channels, getChannelErr := model.GetAllChannels(0, 0, true, false)
	if getChannelErr != nil {
		testAllChannelsLock.Lock()
		testAllChannelsRunning = false
		testAllChannelsLock.Unlock()
		return getChannelErr
	}
	var disableThreshold = int64(common.ChannelDisableThreshold * 1000)
	if disableThreshold == 0 {
		disableThreshold = 10000000 // a impossible value
	}
	gopool.Go(func() {
		// 使用 defer 确保无论如何都会重置运行状态，防止死锁
		defer func() {
			testAllChannelsLock.Lock()
			testAllChannelsRunning = false
			testAllChannelsLock.Unlock()
		}()

		for _, channel := range channels {
			if channel.Status != common.ChannelStatusEnabled &&
				channel.Status != common.ChannelStatusAutoDisabled {
				continue
			}
			if !channel.AllowAutoTestAndRecover() {
				continue
			}
			isChannelEnabled := channel.Status == common.ChannelStatusEnabled
			tik := time.Now()
			result := testChannelAttempt(context.Background(), channel, testUserID, "", "", nil, nil)
			tok := time.Now()
			milliseconds := tok.Sub(tik).Milliseconds()
			if result.localErr != nil && (result.context == nil || result.newAPIError == nil) {
				common.SysError(fmt.Sprintf("渠道 %d 测试未完成：%v", channel.Id, result.localErr))
				// 本地预检未发出请求，保留上一次真实上游测量。
				continue
			}

			shouldBanChannel := false
			newAPIError := result.newAPIError
			if newAPIError == nil {
				service.RecordChannelModelSuccess(channel.Id, common.GetContextKeyString(result.context, constant.ContextKeyUsingGroup), common.GetContextKeyString(result.context, constant.ContextKeyOriginalModel), "", common.GetContextKeyString(result.context, common.RequestIdKey))
			} else {
				service.RecordChannelModelFailure(service.ChannelModelFailureParams{
					ChannelId: channel.Id,
					Group:     common.GetContextKeyString(result.context, constant.ContextKeyUsingGroup),
					ModelName: common.GetContextKeyString(result.context, constant.ContextKeyOriginalModel),
					RequestId: common.GetContextKeyString(result.context, common.RequestIdKey),
					Error:     newAPIError,
					AutoBan:   channel.GetAutoBan(),
				})
			}
			// request error disables the channel
			if newAPIError != nil {
				shouldBanChannel = service.IsAntiPoisonValidationError(result.newAPIError) || service.ShouldDisableChannel(result.newAPIError)
			}

			// 当错误检查通过，才检查响应时间
			if common.AutomaticDisableChannelEnabled && !shouldBanChannel {
				if milliseconds > disableThreshold {
					err := fmt.Errorf("响应时间 %.2fs 超过阈值 %.2fs", float64(milliseconds)/1000.0, float64(disableThreshold)/1000.0)
					newAPIError = types.NewOpenAIError(err, types.ErrorCodeChannelResponseTimeExceeded, http.StatusRequestTimeout)
					shouldBanChannel = true
				}
			}

			// disable channel
			if isChannelEnabled && shouldBanChannel && (channel.GetAutoBan() || service.IsAntiPoisonValidationError(newAPIError)) {
				processChannelError(result.context, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(result.context, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError)
			}

			// enable channel
			if !isChannelEnabled && service.ShouldEnableChannel(newAPIError, channel.Status) {
				service.EnableChannel(channel.Id, common.GetContextKeyString(result.context, constant.ContextKeyChannelKey), channel.Name)
			}

			channel.UpdateResponseTime(milliseconds)
			time.Sleep(common.RequestInterval)
		}

		if notify {
			service.NotifyRootUser(dto.NotifyTypeChannelTest, "通道测试完成", "所有通道测试已完成")
		}
	})
	return nil
}

func TestAllChannels(c *gin.Context) {
	err := testAllChannels(true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func RunAutomaticChannelTests(ctx context.Context) {
	// 只在Master节点定时测试渠道
	if !common.IsMasterNode {
		return
	}
	// Per-channel independent scheduling (interval / retry / retry-threshold /
	// time-window). See channel_test_scheduler.go.
	runIndependentAutoTest(ctx)
}

var autoTestChannelsOnce sync.Once

func AutomaticallyTestChannels() {
	autoTestChannelsOnce.Do(func() {
		go RunAutomaticChannelTests(context.Background())
	})
}
