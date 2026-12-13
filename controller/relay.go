package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/compat"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/antipoison"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func responsesRequirementForRelay(info *relaycommon.RelayInfo) *service.ResponsesRoutingRequirement {
	if info == nil || (info.RelayMode != relayconstant.RelayModeResponses && info.RelayMode != relayconstant.RelayModeResponsesCompact) {
		return nil
	}
	if !service.RequiresResponsesCompactionCapability(info.ResponsesRequestKind) {
		return nil
	}
	requirement := &service.ResponsesRoutingRequirement{Kind: info.ResponsesRequestKind, ClientStream: info.IsStream}
	if info.ResponsesRequestKind == dto.ResponsesCompactionTrigger &&
		info.ClientModelName != "" &&
		!strings.EqualFold(info.ClientModelName, info.OriginModelName) {
		requirement.RequiredContinuationModel = info.ClientModelName
	}
	return requirement
}

func relayModeName(mode int) string {
	if mode == 0 {
		return ""
	}
	return strconv.Itoa(mode)
}

func setRelayErrorModelRouteOutcome(c *gin.Context, relayErr *types.NewAPIError) {
	if c == nil || relayErr == nil || service.GetModelRouteOutcome(c) != service.ModelRouteOutcomeUnset {
		return
	}
	switch {
	case service.IsChannelFailureError(relayErr):
		service.SetModelRouteOutcome(c, service.ModelRouteOutcomeUpstreamRetryable)
	case relayErr.StatusCode >= http.StatusInternalServerError || relayErr.StatusCode == 0:
		service.SetModelRouteOutcome(c, service.ModelRouteOutcomeServerError)
	default:
		service.SetModelRouteOutcome(c, service.ModelRouteOutcomeClientRejected)
	}
}

func requestedEndpointTypeFromPath(path string) string {
	switch relayconstant.Path2RelayMode(path) {
	case relayconstant.RelayModeImagesGenerations:
		return string(constant.EndpointTypeImageGeneration)
	case relayconstant.RelayModeImagesEdits:
		return string(constant.EndpointTypeImageEdits)
	case relayconstant.RelayModeEmbeddings:
		return string(constant.EndpointTypeEmbeddings)
	case relayconstant.RelayModeAudioSpeech:
		return string(constant.EndpointTypeAudioSpeech)
	case relayconstant.RelayModeAudioTranscription:
		return string(constant.EndpointTypeAudioTranscription)
	case relayconstant.RelayModeAudioTranslation:
		return string(constant.EndpointTypeAudioTranslation)
	case relayconstant.RelayModeRerank:
		return string(constant.EndpointTypeJinaRerank)
	case relayconstant.RelayModeResponses:
		return string(constant.EndpointTypeOpenAIResponse)
	case relayconstant.RelayModeResponsesCompact:
		return string(constant.EndpointTypeOpenAIResponseCompact)
	case relayconstant.RelayModeGemini:
		return string(constant.EndpointTypeGemini)
	case relayconstant.RelayModeModerations:
		return string(constant.EndpointTypeModerations)
	}
	if strings.HasPrefix(path, "/v1/messages") {
		return string(constant.EndpointTypeAnthropic)
	}
	if strings.HasPrefix(path, "/v1/videos") || strings.HasPrefix(path, "/v1/video/generations") {
		return string(constant.EndpointTypeOpenAIVideo)
	}
	if strings.HasPrefix(path, "/v1/chat/completions") || strings.HasPrefix(path, "/v1/completions") || strings.HasPrefix(path, "/pg/chat/completions") {
		return string(constant.EndpointTypeOpenAI)
	}
	return ""
}

func applyModelEndpointDecision(c *gin.Context) *types.NewAPIError {
	if c == nil || c.Request == nil {
		return nil
	}
	modelName := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	if modelName == "" {
		return nil
	}
	requested := requestedEndpointTypeFromPath(c.Request.URL.Path)
	if requested == "" {
		return nil
	}
	decision, ok := operation_setting.ResolveModelEndpointDecision(modelName, requested)
	if !ok {
		return nil
	}
	c.Header("X-NewAPI-Model-Default-Endpoint", decision.DefaultEndpoint)
	if decision.AutoCorrected {
		c.Header("X-NewAPI-Endpoint-Corrected", decision.RequestedEndpoint+" -> "+decision.EffectiveEndpoint)
		return nil
	}
	if decision.Supported {
		return nil
	}
	recommendedPath := decision.DefaultEndpoint
	if info, found := common.GetDefaultEndpointInfo(constant.EndpointType(decision.EffectiveEndpoint)); found {
		recommendedPath = info.Path
	}
	err := fmt.Errorf("model %s does not support endpoint %s; recommended endpoint: %s", modelName, decision.RequestedEndpoint, recommendedPath)
	return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func dispatchRelayRequest(c *gin.Context, info *relaycommon.RelayInfo, relayFormat types.RelayFormat, ws *websocket.Conn) *types.NewAPIError {
	switch relayFormat {
	case types.RelayFormatOpenAIRealtime:
		return relay.WssHelper(c, info)
	case types.RelayFormatClaude:
		return relay.ClaudeHelper(c, info)
	case types.RelayFormatGemini:
		return geminiRelayHandler(c, info)
	default:
		return relayHandler(c, info)
	}
}

// These narrow boundaries keep the admission ordering executable in tests.
// Production always uses the concrete implementations assigned here.
var (
	relayRequestPreflight = func(c *gin.Context, info *relaycommon.RelayInfo, request dto.Request) *types.NewAPIError {
		return compat.Hooks().OnRequestPreflight(c, info, request)
	}
	relayPrepareRoutePlan = prepareDistributorResponsesRoutePlan
	relayPriceHelper      = helper.ModelPriceHelper
	relayPreConsume       = service.PreConsumeBilling
	relaySelectChannel    = getChannel
	relayDispatchUpstream = dispatchRelayRequest
)

func Relay(c *gin.Context, relayFormat types.RelayFormat) {

	requestId := c.GetString(common.RequestIdKey)
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError *types.NewAPIError
		ws          *websocket.Conn
		relayInfo   *relaycommon.RelayInfo
	)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	defer func() {
		if newAPIError != nil {
			logger.LogError(c, fmt.Sprintf("relay error: %s", common.LocalLogPreview(newAPIError.Error())))

			setRelayErrorModelRouteOutcome(c, newAPIError)
			recordUnhandledRelayErrorLog(c, newAPIError)
			newAPIError = types.PublicRelayError(compat.Hooks().OnClientResponseError(c, relayInfo, newAPIError))
			if relayInfo != nil && relayInfo.ClientResponseCommitted() {
				return
			}
			if c.Request != nil && c.Request.Context().Err() != nil {
				return
			}

			if newAPIError.GetErrorCode() != types.ErrorCodeModelCapacity {
				newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
			}
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError())
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(),
				})
			case types.RelayFormatGemini:
				c.JSON(newAPIError.StatusCode, gin.H{"error": gin.H{"code": newAPIError.StatusCode, "message": newAPIError.Error(), "status": "UNAVAILABLE"}})
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(),
				})
			}
		}
	}()

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		service.SetModelRouteOutcome(c, service.ModelRouteOutcomeClientRejected)
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest)
		}
		return
	}

	relayInfo, err = relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		service.SetModelRouteOutcome(c, service.ModelRouteOutcomeClientRejected)
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}

	// Compat hook: OnInit (detects features like encrypted reasoning, claude thinking)
	if contextErr := service.ActivateConversation(c, relayInfo); contextErr != nil {
		newAPIError = contextErr
		return
	}
	if c.IsAborted() {
		return
	}
	if turn := service.GetConversationTurn(c); turn != nil && turn.Managed {
		request := c.Request
		ctx, cancel := context.WithTimeout(request.Context(), 10*time.Minute)
		defer func() {
			cancel()
			// Error delivery checks the caller's cancellation, not the lifetime
			// of the managed attempt that has just finished.
			c.Request = request
		}()
		c.Request = request.WithContext(ctx)
	}
	if err := compat.Hooks().OnInit(c, relayInfo); err != nil {
		service.SetModelRouteOutcome(c, service.ModelRouteOutcomeClientRejected)
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}

	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	needCountToken := constant.CountToken
	// Avoid building huge CombineText (strings.Join) when token counting and sensitive check are both disabled.
	var meta *types.TokenCountMeta
	if needSensitiveCheck || needCountToken {
		meta = request.GetTokenCountMeta()
	} else {
		meta = fastTokenCountMetaForPricing(request)
	}

	if needSensitiveCheck && meta != nil {
		contains, words := service.CheckSensitiveText(meta.CombineText)
		if contains {
			logger.LogWarn(c, fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", ")))
			service.SetModelRouteOutcome(c, service.ModelRouteOutcomeClientRejected)
			newAPIError = types.NewError(err, types.ErrorCodeSensitiveWordsDetected)
			return
		}
	}

	tokens, err := service.EstimateRequestToken(c, meta, relayInfo)
	if err != nil {
		service.SetModelRouteOutcome(c, service.ModelRouteOutcomeClientRejected)
		newAPIError = types.NewError(err, types.ErrorCodeCountTokenFailed)
		return
	}
	if relayInfo.ResponsesRequestKind != dto.ResponsesNormal {
		floor := common.GetEnvOrDefault("RESPONSES_COMPACTION_PRECONSUME_FLOOR", 4096)
		if tokens < floor {
			tokens = floor
		}
	}
	if !checkTokenTPMLimit(c, tokens) {
		service.SetModelRouteOutcome(c, service.ModelRouteOutcomeClientRejected)
		newAPIError = types.NewErrorWithStatusCode(
			fmt.Errorf("token TPM limit exceeded"),
			types.ErrorCodeRateLimitExceeded,
			http.StatusTooManyRequests,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithNoRecordErrorLog(),
		)
		return
	}

	relayInfo.SetEstimatePromptTokens(tokens)
	if preflightErr := relayRequestPreflight(c, relayInfo, request); preflightErr != nil {
		if preflightErr.StatusCode >= http.StatusInternalServerError || preflightErr.StatusCode == 0 {
			service.SetModelRouteOutcome(c, service.ModelRouteOutcomeServerError)
		} else {
			service.SetModelRouteOutcome(c, service.ModelRouteOutcomeClientRejected)
		}
		newAPIError = preflightErr
		return
	}
	if prepareErr := relayPrepareRoutePlan(c, relayInfo); prepareErr != nil {
		service.SetModelRouteOutcome(c, service.ModelRouteOutcomeRouteUnavailable)
		newAPIError = prepareErr
		return
	}

	priceData, err := relayPriceHelper(c, relayInfo, tokens, meta)
	if err != nil {
		service.SetModelRouteOutcome(c, service.ModelRouteOutcomeClientRejected)
		newAPIError = types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
		return
	}

	// common.SetContextKey(c, constant.ContextKeyTokenCountMeta, meta)

	if priceData.FreeModel {
		logger.LogInfo(c, fmt.Sprintf("模型 %s 免费，跳过预扣费", relayInfo.OriginModelName))
	} else {
		newAPIError = relayPreConsume(c, priceData.QuotaToPreConsume, relayInfo)
		if newAPIError != nil {
			service.SetModelRouteOutcome(c, service.ModelRouteOutcomeClientRejected)
			return
		}
	}

	defer func() {
		// Only return quota if downstream failed and quota was actually pre-consumed
		if newAPIError != nil {
			newAPIError = service.NormalizeViolationFeeError(newAPIError)
			if relayInfo.Billing != nil && !relayInfo.SettlementStarted && (relayInfo.Conversation == nil || !relayInfo.Conversation.CommitPrepared()) {
				relayInfo.Billing.Refund(c)
			}
			service.ChargeViolationFeeIfNeeded(c, relayInfo, newAPIError)
		}
	}()

	modelDefaultEndpoint, _ := operation_setting.ForceModelDefaultEndpoint(relayInfo.OriginModelName)
	responsesRequirement := responsesRequirementForRelay(relayInfo)
	requiredModelName := ""
	if responsesRequirement != nil {
		requiredModelName = responsesRequirement.RequiredContinuationModel
	}
	retryParam := &service.RetryParam{
		Ctx:                           c,
		TokenGroup:                    relayInfo.TokenGroup,
		ModelName:                     relayInfo.OriginModelName,
		Retry:                         common.GetPointer(0),
		ExcludedChannelIds:            make(map[int]bool),
		PreferredChannelId:            relayInfo.EncryptedReasoningAffinityChannelId,
		RequireClaudeThinkingSupport:  relayInfo.ClaudeThinkingPreferSupportedChannel,
		RequireOpenAIResponsesSupport: relayFormat == types.RelayFormatOpenAIResponses || relayFormat == types.RelayFormatOpenAIResponsesCompaction,
		ModelDefaultEndpoint:          modelDefaultEndpoint,
		ClientRelayFormat:             relayFormat,
		Request:                       relayInfo.Request,
		ProviderRoutingPolicy:         getProviderRoutingPolicy(c),
		ResponsesRequirement:          responsesRequirement,
		RequiredModelName:             requiredModelName,
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil
	relayInfo.Failover = relaycommon.NewChannelFailoverState()
	attemptBaseline := relayInfo.SnapshotAttempt()
	c.Set(relaycommon.ChannelFailoverContextKey, relayInfo.Failover)
	service.SetRelaySemanticSuccess(c, false)
	maxRetryTimes := compatRelayRetryBudget(relayInfo, relayFormat)
	streamRecoveryRetries := 0

	routePlan, distributorPlanned := savedResponsesRelayRoutePlan(c)
	if !distributorPlanned {
		routePlan = service.NewRelayRoutePlan(
			relayInfo.ClientModelName,
			relayInfo.OriginModelName,
			requiredModelName,
			getFallbackModels(c, relayInfo.OriginModelName),
		)
	}
	if !distributorPlanned && responsesRequirement != nil &&
		service.RequiresResponsesCompactionCapability(responsesRequirement.Kind) &&
		common.GetEnvOrDefaultBool("RESPONSES_COMPACTION_ROUTE_PLAN_ENABLED", false) {
		concreteGroup := strings.TrimSpace(relayInfo.UsingGroup)
		if concreteGroup == "" || strings.EqualFold(concreteGroup, "auto") {
			concreteGroup = common.GetContextKeyString(c, constant.ContextKeyAutoGroup)
		}
		if concreteGroup == "" {
			concreteGroup = common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		}
		planned, planErr := service.BuildResponsesRelayRoutePlan(service.ResponsesRelayRoutePlanParams{
			Group:            concreteGroup,
			ClientModel:      relayInfo.ClientModelName,
			PrimaryModel:     relayInfo.OriginModelName,
			RequiredModel:    requiredModelName,
			InitialChannelId: common.GetContextKeyInt(c, constant.ContextKeyChannelId),
			Requirement:      responsesRequirement,
			Request:          relayInfo.Request,
			ProviderPolicy:   getProviderRoutingPolicy(c),
			ChannelAllowed: func(channel *model.Channel) bool {
				return channel != nil && !service.ShouldAvoidChannelForSession(c, channel.Id)
			},
		})
		if planErr != nil {
			var routeErr *service.ResponsesRoutePlanError
			if errors.As(planErr, &routeErr) {
				newAPIError = types.NewErrorWithStatusCode(
					planErr,
					types.ErrorCodeResponsesCompactionNoEligibleChannel,
					http.StatusServiceUnavailable,
					types.ErrOptionWithSkipRetry(),
				)
			} else {
				newAPIError = types.NewError(planErr, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
			}
			return
		}
		routePlan = planned
	}
	for {
		route, ok := routePlan.Current()
		if !ok {
			break
		}
		previousGroup := relayInfo.UsingGroup
		if route.Group != "" {
			retryParam.TokenGroup = route.Group
			relayInfo.UsingGroup = route.Group
			common.SetContextKey(c, constant.ContextKeyUsingGroup, route.Group)
			if strings.EqualFold(relayInfo.TokenGroup, "auto") {
				common.SetContextKey(c, constant.ContextKeyAutoGroup, route.Group)
			}
		}
		if routePlan.Position() > 0 {
			var switchErr *types.NewAPIError
			if strings.EqualFold(route.RoutingModel, relayInfo.OriginModelName) && !strings.EqualFold(previousGroup, relayInfo.UsingGroup) {
				switchErr = reserveRelayFallbackPrice(c, relayInfo, tokens, meta)
			} else {
				switchErr = switchRelayFallbackModel(c, relayInfo, retryParam, route.RoutingModel, tokens, meta)
			}
			if switchErr != nil {
				newAPIError = switchErr
				// A token may forbid an optional fallback model while a later route
				// returns to an allowed client model/channel combination. Skip only
				// this candidate instead of terminating the whole route plan.
				if switchErr.GetErrorCode() == types.ErrorCodeModelNotFound && routePlan.Advance() {
					continue
				}
				break
			}
		}
		retryParam.RequiredModelName = route.RequiredModel
		relayInfo.RoutingModelName = route.RoutingModel
		relayInfo.BillingModelName = route.BillingModel
		retryParam.PreferredChannelId = route.PreferredChannelId
		retryParam.StrictPreferredChannel = route.StrictPreferredChannel
		retryParam.SetRetry(0)
		if route.StrictPreferredChannel {
			maxRetryTimes = route.RetryBudget
		} else {
			maxRetryTimes = compatRelayRetryBudget(relayInfo, relayFormat)
		}
		// Compat hook: OnSelectRetryParam (populates excludes/preferences).
		compat.Hooks().OnSelectRetryParam(c, relayInfo, retryParam)
		if route.StrictPreferredChannel {
			retryParam.PreferredChannelId = route.PreferredChannelId
			retryParam.StrictPreferredChannel = true
		}
		compactCapabilityUnsupported := false
		streamRecoveryAdvanceRoute := false
		var mappedCandidateChannel *model.Channel
		for ; relayInfo.Failover.CanAttempt() && retryParam.GetRetry() <= maxRetryTimes; retryParam.IncreaseRetry() {
			if c.Request.Context().Err() != nil {
				newAPIError = types.NewErrorWithStatusCode(c.Request.Context().Err(), types.ErrorCodeBadResponse, 499, types.ErrOptionWithSkipRetry())
				return
			}
			relayInfo.RestoreAttempt(attemptBaseline)
			// 兼容钩子和模型路由不能重新加入本请求已经尝试过的渠道。
			for channelID := range relayInfo.Failover.AttemptedChannelIDs {
				retryParam.ExcludedChannelIds[channelID] = true
			}
			// Retry hooks may adjust affinity, but a planned compaction route is an
			// exact (channel, model) candidate. Re-pin it before every selection so
			// a hook cannot escape into the ordinary random routing pool.
			if route.StrictPreferredChannel {
				retryParam.PreferredChannelId = route.PreferredChannelId
				retryParam.StrictPreferredChannel = true
			}
			relayInfo.RetryIndex = retryParam.GetRetry()
			sameChannelCandidate := mappedCandidateChannel != nil
			channel := mappedCandidateChannel
			mappedCandidateChannel = nil
			var channelErr *types.NewAPIError
			if !sameChannelCandidate {
				service.SleepBeforeRouterRetry(c, relayInfo.RetryIndex)
				// 退避也可能因请求结束而返回。沿用循环入口的处理，不再选择或记录下一个渠道。
				if err := c.Request.Context().Err(); err != nil {
					newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponse, 499, types.ErrOptionWithSkipRetry())
					return
				}
				service.ApplyRouterCooldownFilter(relayInfo, retryParam)
				channel, channelErr = relaySelectChannel(c, relayInfo, retryParam)
			}
			if channelErr != nil {
				if maybeFallbackClaudeThinkingToSanitized(c, relayInfo, retryParam) {
					retryParam.ResetRetryNextTry()
					continue
				}
				logger.LogError(c, channelErr.Error())
				if relayInfo.Failover.LastInternalError != nil {
					newAPIError = relayInfo.Failover.LastInternalError
				} else {
					newAPIError = channelErr
				}
				break
			}
			if channel == nil || (!sameChannelCandidate && relayInfo.Failover.AttemptedChannelIDs[channel.Id]) {
				break
			}
			resetResponsesFunctionCallArgumentsRetryIfChannelChanged(retryParam, channel)
			relayInfo.ForceResponsesFunctionCallArgumentsObject = retryParam.ForceResponsesFunctionCallArgumentsObject

			addUsedChannel(c, channel.Id)
			recordTriedMultiKeyIndex(c, retryParam, channel)

			// Compat hook: BeforeChannelCall (scrubs body for thinking/reasoning)
			if hookErr := compat.Hooks().BeforeChannelCall(c, relayInfo, channel, retryParam); hookErr != nil {
				newAPIError = hookErr
				break
			}

			// Legacy compat scrub functions (will be moved into hooks in next commits)
			if scrubErr := prepareClaudeThinkingRetryBody(c, relayInfo, retryParam, channel); scrubErr != nil {
				newAPIError = scrubErr
				break
			}
			if scrubErr := prepareEncryptedReasoningRetryBody(c, relayInfo, channel); scrubErr != nil {
				newAPIError = scrubErr
				break
			}

			bodyStorage, bodyErr := common.GetBodyStorage(c)
			if bodyErr != nil {
				if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
					newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
				} else {
					newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
				}
				break
			}
			c.Request.Body = io.NopCloser(bodyStorage)
			began := false
			if sameChannelCandidate {
				cursor := relayInfo.ModelMappingRoute
				began = relayInfo.Failover.BeginMappedCandidate(channel.Id, channel.Name, channel.GetPriority(), cursor.Candidates[cursor.Index])
			} else {
				began = relayInfo.Failover.Begin(channel.Id, channel.Name, channel.GetPriority())
			}
			if !began {
				break
			}
			resetRelayAttemptGuards(c, relayInfo)
			relayInfo.StreamStatus = nil
			relayInfo.ResponseModel = nil
			relayInfo.ResponsesObservedUsage = nil
			relayInfo.ReceivedResponseCount = 0
			relayInfo.SendResponseCount = 0
			if relayFormat == types.RelayFormatClaude {
				relayInfo.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone}
			}
			c.Set(common.UpstreamRequestIdKey, "")
			relayInfo.AttemptStartedAt = time.Now()
			relayInfo.SettlementError = nil

			if contextErr := service.BeginConversationAttempt(c, relayInfo); contextErr != nil {
				newAPIError = contextErr
				break
			}
			newAPIError = service.WithUpstreamAdmission(c, relayInfo, func() *types.NewAPIError {
				return helper.WithStreamStaging(c, relayInfo, func() *types.NewAPIError {
					return relayDispatchUpstream(c, relayInfo, relayFormat, ws)
				})
			})

			if newAPIError == nil {
				newAPIError = compatStreamRetryError(relayInfo)
			}
			timeoutStage := ""
			if relayInfo.StreamStatus != nil {
				timeoutStage = string(relayInfo.StreamStatus.Outcome().TransportEnd)
				if !strings.Contains(timeoutStage, "timeout") {
					timeoutStage = ""
				}
			}
			relayInfo.Failover.Finish(newAPIError, c.GetString(common.UpstreamRequestIdKey), timeoutStage, common.GetContextKeyString(c, constant.ContextKeyChannelKey))
			attempt := &relayInfo.Failover.AttemptRecords[len(relayInfo.Failover.AttemptRecords)-1]
			attempt.ResponseModel = relayInfo.ResponseModel
			attempt.ObservedUsage = relayInfo.ResponsesObservedUsage
			if relayInfo.UpstreamWireModel != nil {
				attempt.UpstreamModel = *relayInfo.UpstreamWireModel
			} else if relayInfo.ChannelMeta != nil {
				attempt.UpstreamModel = relayInfo.UpstreamModelName
			}
			cursor := relayInfo.ModelMappingRoute
			if cursor.Index >= 0 && cursor.Index < len(cursor.RuleIDs) {
				attempt.MappingRuleID = cursor.RuleIDs[cursor.Index]
			}

			if newAPIError == nil {
				service.CompleteConversationDelivery(c)
				capabilityOutcome := service.ObserveResponsesCapabilityAttempt(
					channel,
					relayInfo.OriginModelName,
					service.ResponsesCapabilityAttempt{
						Kind:         relayInfo.ResponsesRequestKind,
						ClientStream: relayInfo.IsStream,
						UsedLegacy:   relayInfo.RelayMode == relayconstant.RelayModeResponsesCompact,
						Source:       "runtime",
					},
					nil,
				)
				// Compat hook: AfterChannelCall (tracks failures)
				compat.Hooks().AfterChannelCall(c, relayInfo, channel, nil)
				relayInfo.LastError = nil
				service.SetRelaySemanticSuccess(c, true)
				if service.ObserveSessionRecoverySuccess(c, channel.Id) {
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "recovered_next_request")
				}
				if streamRecoveryRetries > 0 {
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "recovered")
				}
				if !capabilityOutcome.Related {
					clearCompatChannelFailure(channel.Id, relayInfo)
					service.ClearRouterCooldown(channel.Id, relayInfo)
					service.ClearChannelConsecutiveFailure(channel.Id, relayInfo.OriginModelName, relayInfo.AttemptStartedAt)
					service.RecordChannelModelSuccess(channel.Id, relayInfo.UsingGroup, relayInfo.OriginModelName, relayModeName(relayInfo.RelayMode), relayInfo.RequestId, relayInfo.AttemptStartedAt)
					firstByteLatency := relayInfo.FirstResponseTime.Sub(relayInfo.StartTime)
					if firstByteLatency < 0 {
						firstByteLatency = 0
					}
					service.RecordAntiPoisonSuccess(channel.Id, channel.GetSetting(), firstByteLatency, time.Since(relayInfo.StartTime))
				}
				return
			}

			newAPIError = service.NormalizeViolationFeeError(newAPIError)
			relayInfo.LastError = newAPIError
			// Planned compact routes and explicit bindings retain their exact route
			// semantics. Ordinary mapping targets retry without reselecting credentials.
			if service.ConversationCanRetry(c, newAPIError) && !route.StrictPreferredChannel && retryNextMappedModelCandidate(c, relayInfo, retryParam, channel, newAPIError) {
				mappedCandidateChannel = channel
				continue
			}
			streamRecoveryFailure := isSessionScopedStreamFailure(relayInfo)
			streamClientFailure := isClientScopedStreamFailure(relayInfo) || c.Request.Context().Err() != nil
			sessionRecoveryDecision := service.SessionRecoveryDecision{}
			if streamRecoveryFailure {
				sessionRecoveryDecision = service.DecideSessionRecovery(
					relayInfo.StreamStatus.Outcome(), newAPIError, relayInfo.Request,
					channel.ChannelInfo.IsMultiKey, service.HasUntriedEnabledMultiKey(retryParam, channel),
				)
			}
			capabilityOutcome := service.ResponsesCapabilityOutcome{}
			if !streamRecoveryFailure && !streamClientFailure {
				capabilityOutcome = service.ObserveResponsesCapabilityAttempt(
					channel,
					relayInfo.OriginModelName,
					service.ResponsesCapabilityAttempt{
						Kind:         relayInfo.ResponsesRequestKind,
						ClientStream: relayInfo.IsStream,
						UsedLegacy:   relayInfo.RelayMode == relayconstant.RelayModeResponsesCompact,
						Source:       "runtime",
					},
					newAPIError,
				)
			}
			compactCapabilityUnsupported = capabilityOutcome.Unsupported
			if streamClientFailure {
				service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "client_failure")
			} else if streamRecoveryFailure {
				if relayInfo.StreamStatus.Outcome().RetryableBeforeCommit {
					service.RecordRouterCooldownFailure(channel.Id, relayInfo, newAPIError)
					service.RecordChannelModelFailure(service.ChannelModelFailureParams{ChannelId: channel.Id, Group: relayInfo.UsingGroup, ModelName: relayInfo.OriginModelName, Endpoint: relayModeName(relayInfo.RelayMode), RequestId: relayInfo.RequestId, Error: newAPIError, AutoBan: channel.GetAutoBan()})
					processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError)
				}
				service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "detected")
				recoveryResult := service.ApplySessionRecovery(c, relayInfo, channel, sessionRecoveryDecision)
				if recoveryResult.AffinityEvicted {
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "affinity_evicted")
				} else if recoveryResult.AffinityCASMiss {
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "affinity_cas_miss")
				}
				if recoveryResult.ChannelNegative {
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "session_negative")
				}
				if recoveryResult.KeyNegative {
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "session_key_negative")
				}
				if recoveryResult.BudgetExhausted {
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "recovery_budget_exhausted")
				}
				if sessionRecoveryDecision.CountChannelHealth && service.RecordDistinctStreamFailure(c, channel.Id, relayInfo.OriginModelName) {
					service.RecordRouterCooldownFailure(channel.Id, relayInfo, newAPIError)
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "channel_model_escalated")
				}
			} else if !capabilityOutcome.Unsupported {
				// Compat hook: AfterChannelCall (tracks failures)
				compat.Hooks().AfterChannelCall(c, relayInfo, channel, newAPIError)
				service.RecordRouterCooldownFailure(channel.Id, relayInfo, newAPIError)
				service.RecordChannelModelFailure(service.ChannelModelFailureParams{
					ChannelId: channel.Id,
					Group:     relayInfo.UsingGroup,
					ModelName: relayInfo.OriginModelName,
					Endpoint:  relayModeName(relayInfo.RelayMode),
					RequestId: relayInfo.RequestId,
					Error:     newAPIError,
					AutoBan:   channel.GetAutoBan(),
				})
				processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError)
			} else {
				service.ExcludeChannelForRetry(retryParam, channel.Id)
			}
			if !streamClientFailure && !capabilityOutcome.Unsupported && service.IsChannelFailureError(newAPIError) {
				service.ExcludeChannelForRetry(retryParam, channel.Id)
			}
			if service.IsAntiPoisonValidationError(newAPIError) {
				if retryParam.ExcludedChannelIds == nil {
					retryParam.ExcludedChannelIds = make(map[int]bool)
				}
				retryParam.ExcludedChannelIds[channel.Id] = true
			}
			if isTruncationFallbackError(newAPIError) {
				service.ExcludeChannelForRetry(retryParam, channel.Id)
			}

			service.ExcludeChannelForRetry(retryParam, channel.Id)
			remainingRetries := relayInfo.Failover.MaxSwitches + 1 - relayInfo.Failover.AttemptCount
			shouldRetryResult := shouldRetry(c, newAPIError, remainingRetries)
			if capabilityOutcome.Unsupported && remainingRetries > 0 {
				shouldRetryResult = true
			}

			// Compat hook: OnRetryDecision (can override shouldRetry, adjust excludes/preferences)
			finalShouldRetry := compat.Hooks().OnRetryDecision(c, relayInfo, channel, newAPIError, retryParam, shouldRetryResult)
			if service.IsRelayFailoverError(newAPIError) && remainingRetries > 0 {
				finalShouldRetry = true
			}
			if streamClientFailure {
				finalShouldRetry = false
			}
			if streamRecoveryFailure {
				finalShouldRetry = finalShouldRetry && relayInfo.StreamStatus.Outcome().RetryableBeforeCommit
				if finalShouldRetry {
					streamRecoveryRetries++
					retryParam.PreferredChannelId = 0
					if route.StrictPreferredChannel && routePlan.HasNext() {
						streamRecoveryAdvanceRoute = true
						finalShouldRetry = false
					}
				}
			}
			if relayInfo.ClientResponseCommitted() || c.Writer.Written() {
				finalShouldRetry = false
			}
			if !relayInfo.Failover.CanAttempt() || c.Request.Context().Err() != nil {
				finalShouldRetry = false
			}
			if _, pinned := c.Get("specific_channel_id"); pinned {
				finalShouldRetry = false
			}
			if !service.ConversationCanRetry(c, newAPIError) {
				finalShouldRetry, streamRecoveryAdvanceRoute = false, false
			}
			if relayInfo.SettlementStarted {
				finalShouldRetry, streamRecoveryAdvanceRoute = false, false
			}
			if streamRecoveryFailure {
				switch {
				case finalShouldRetry:
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "retry")
				case streamRecoveryAdvanceRoute:
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "retry_route")
				case relayInfo.ClientResponseCommitted() || c.Writer.Written():
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "committed_failure")
				default:
					service.RecordStreamRecoveryEvent(c, relayInfo, channel.Id, "exhausted")
				}
			}

			if !finalShouldRetry {
				break
			}
			if !streamRecoveryFailure && !streamClientFailure {
				excludeChannelAfterRetryDecision(c, retryParam, channel, newAPIError, finalShouldRetry)

				// Legacy compat retry functions (will be moved into hooks in next commits)
				disableChannelForCompatRetry(c, channel, relayInfo, newAPIError, remainingRetries)
				markChannelExcludedForCompatRetry(retryParam, channel, newAPIError)
			}
			if relayInfo.EncryptedReasoningScrubFallback && service.ShouldFallbackEncryptedReasoningError(newAPIError) {
				logger.LogWarn(c, fmt.Sprintf(
					"encrypted reasoning fallback triggered: from_channel=%d reason=%s",
					channel.Id,
					common.LocalLogPreview(newAPIError.MaskSensitiveErrorWithStatusCode()),
				))
				retryParam.PreferredChannelId = 0
			}
		}
		if newAPIError == nil {
			break
		}
		if !relayInfo.SettlementStarted && service.ConversationCanRetry(c, newAPIError) && relayInfo.Failover.CanAttempt() && routePlan.HasNext() && (streamRecoveryAdvanceRoute || compactCapabilityUnsupported || shouldTryNextFallbackModel(c, newAPIError)) {
			if relayInfo.ClientResponseCommitted() || c.Writer.Written() || c.Request.Context().Err() != nil {
				break
			}
			routePlan.Advance()
			continue
		}
		break
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
	if newAPIError != nil {
		perfmetrics.RecordRelaySampleAsync(relayInfo, false, 0)
	}
}

func savedResponsesRelayRoutePlan(c *gin.Context) (*service.RelayRoutePlan, bool) {
	if c == nil {
		return nil, false
	}
	raw, ok := common.GetContextKey(c, constant.ContextKeyResponsesRelayRoutePlan)
	if !ok {
		return nil, false
	}
	plan, ok := raw.(*service.RelayRoutePlan)
	return plan, ok && plan != nil
}

// prepareDistributorResponsesRoutePlan defensively revalidates the distributor's
// request-aware first choice after the canonical request DTO has been decoded by
// the relay. If the first item is no longer valid, it advances and installs the
// next candidate before pricing, pre-consumption, or any upstream call.
func prepareDistributorResponsesRoutePlan(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	plan, ok := savedResponsesRelayRoutePlan(c)
	if !ok || info == nil || info.Request == nil {
		return nil
	}
	for {
		route, exists := plan.Current()
		if !exists {
			return types.NewErrorWithStatusCode(
				errors.New("responses route plan exhausted during request validation"),
				types.ErrorCodeGetChannelFailed,
				http.StatusServiceUnavailable,
				types.ErrOptionWithSkipRetry(),
			)
		}
		channel, err := model.CacheGetChannel(route.PreferredChannelId)
		valid := err == nil && channel != nil && channel.Status == common.ChannelStatusEnabled &&
			service.ChannelAllowedForProduction(channel) && tokenAllowsRelayModel(c, route.RoutingModel) &&
			!service.ShouldAvoidChannelForSession(c, channel.Id) &&
			model.IsChannelEnabledForGroupModel(route.Group, route.RoutingModel, channel.Id) &&
			!model.IsChannelModelDisabledForGroup(channel.Id, route.Group, route.RoutingModel)
		if valid && route.RequiredModel != "" && !strings.EqualFold(route.RequiredModel, route.RoutingModel) {
			valid = model.IsChannelEnabledForGroupModel(route.Group, route.RequiredModel, channel.Id) &&
				!model.IsChannelModelDisabledForGroup(channel.Id, route.Group, route.RequiredModel)
		}
		if valid {
			requirement := &service.ResponsesRoutingRequirement{
				Kind:                      info.ResponsesRequestKind,
				ClientStream:              info.IsStream,
				RequiredContinuationModel: route.RequiredModel,
			}
			valid = service.ChannelMatchesResponsesRequirement(channel, route.RoutingModel, requirement, info.Request)
		}
		if !valid {
			if plan.Advance() {
				continue
			}
			return types.NewErrorWithStatusCode(
				errors.New("no channel/model candidate satisfies the decoded responses request"),
				types.ErrorCodeGetChannelFailed,
				http.StatusServiceUnavailable,
				types.ErrOptionWithSkipRetry(),
			)
		}

		currentChannelID := common.GetContextKeyInt(c, constant.ContextKeyChannelId)
		currentModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
		if currentChannelID != channel.Id || !strings.EqualFold(currentModel, route.RoutingModel) {
			if setupErr := middleware.SetupContextForSelectedChannel(c, channel, route.RoutingModel); setupErr != nil {
				if plan.Advance() {
					continue
				}
				return setupErr
			}
		}
		info.OriginModelName = route.RoutingModel
		info.RoutingModelName = route.RoutingModel
		info.BillingModelName = route.BillingModel
		info.UsingGroup = route.Group
		info.Request.SetModelName(route.RoutingModel)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, route.RoutingModel)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, route.Group)
		if strings.EqualFold(info.TokenGroup, "auto") {
			common.SetContextKey(c, constant.ContextKeyAutoGroup, route.Group)
		}
		return nil
	}
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol TODO add other protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

const contextKeyErrorLogged constant.ContextKey = "error_logged"

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
}

func fastTokenCountMetaForPricing(request dto.Request) *types.TokenCountMeta {
	if request == nil {
		return &types.TokenCountMeta{}
	}
	meta := &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxCompletionTokens := lo.FromPtrOr(r.MaxCompletionTokens, uint(0))
		maxTokens := lo.FromPtrOr(r.MaxTokens, uint(0))
		if maxCompletionTokens > maxTokens {
			meta.MaxTokens = int(maxCompletionTokens)
		} else {
			meta.MaxTokens = int(maxTokens)
		}
	case *dto.OpenAIResponsesRequest:
		meta.MaxTokens = int(lo.FromPtrOr(r.MaxOutputTokens, uint(0)))
	case *dto.ClaudeRequest:
		meta.MaxTokens = int(lo.FromPtr(r.MaxTokens))
	case *dto.ImageRequest:
		// Pricing for image requests depends on ImagePriceRatio; safe to compute even when CountToken is disabled.
		return r.GetTokenCountMeta()
	default:
		// Best-effort: leave CombineText empty to avoid large allocations.
	}
	return meta
}

func initEncryptedReasoningCompat(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || info == nil {
		return
	}
	setting := operation_setting.GetEncryptedReasoningFallbackSetting()
	if setting == nil || (!setting.AffinityEnabled && !setting.ScrubFallbackEnabled) {
		return
	}
	if info.RelayMode != relayconstant.RelayModeResponses &&
		info.RelayMode != relayconstant.RelayModeResponsesCompact {
		return
	}
	req, ok := info.Request.(*dto.OpenAIResponsesRequest)
	if !ok {
		return
	}
	reqInfo := service.AnalyzeEncryptedReasoningRequest(req)
	if !reqInfo.HasEncryptedReasoning && !reqInfo.HasReasoningItem && !reqInfo.HasPreviousResponseID {
		return
	}
	info.EncryptedReasoningAffinityEnabled = setting.AffinityEnabled
	info.EncryptedReasoningScrubFallback = setting.ScrubFallbackEnabled
	info.EncryptedReasoningOriginalChannelId = common.GetContextKeyInt(c, constant.ContextKeyChannelId)
	if info.EncryptedReasoningOriginalChannelId > 0 && setting.AffinityEnabled {
		info.EncryptedReasoningAffinityChannelId = info.EncryptedReasoningOriginalChannelId
		logger.LogInfo(c, fmt.Sprintf("encrypted reasoning affinity hit: channel=%d", info.EncryptedReasoningOriginalChannelId))
	}
}

func initClaudeThinkingCompat(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || info == nil || info.RelayFormat != types.RelayFormatClaude {
		return
	}
	req, ok := info.Request.(*dto.ClaudeRequest)
	if !ok || !service.ClaudeRequestHasThinking(req) {
		return
	}
	info.ClaudeThinkingDetected = true
	info.ClaudeThinkingPreferSupportedChannel = true
	logger.LogInfo(c, "claude thinking detected: preferring thinking-compatible channel")
}

func maybeFallbackClaudeThinkingToSanitized(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) bool {
	if c == nil || info == nil || retryParam == nil {
		return false
	}
	if !info.ClaudeThinkingDetected || !info.ClaudeThinkingPreferSupportedChannel || info.ClaudeThinkingSanitizedFallback {
		return false
	}
	info.ClaudeThinkingPreferSupportedChannel = false
	info.ClaudeThinkingSanitizedFallback = true
	retryParam.RequireClaudeThinkingSupport = false
	retryParam.PreferredChannelId = 0
	logger.LogWarn(c, "no claude thinking-compatible channel available; retrying with sanitized request")
	return true
}

func prepareClaudeThinkingRetryBody(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam, channel *model.Channel) *types.NewAPIError {
	if c == nil || info == nil || channel == nil || info.RelayFormat != types.RelayFormatClaude {
		return nil
	}
	// Native Claude thinking sanitization must not erase intent before the
	// dedicated model-default bridge can translate it to Responses reasoning.
	if common.GetContextKeyBool(c, constant.ContextKeyProtocolNormalized) {
		return nil
	}
	req, ok := info.Request.(*dto.ClaudeRequest)
	if !ok {
		return nil
	}
	targetSupportsThinking := service.ChannelSupportsClaudeThinking(channel)
	result := service.SanitizeClaudeThinkingRequest(req, targetSupportsThinking)
	if !result.Changed {
		return nil
	}
	if !targetSupportsThinking && retryParam != nil {
		retryParam.RequireClaudeThinkingSupport = false
		info.ClaudeThinkingPreferSupportedChannel = false
		info.ClaudeThinkingSanitizedFallback = true
	}
	body, err := common.Marshal(req)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	newStorage, err := common.CreateBodyStorage(body)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	if existing, ok := c.Get(common.KeyBodyStorage); ok {
		if oldStorage, ok := existing.(common.BodyStorage); ok {
			_ = oldStorage.Close()
		}
	}
	c.Set(common.KeyBodyStorage, newStorage)
	c.Request.ContentLength = int64(len(body))
	logger.LogWarn(c, fmt.Sprintf(
		"claude thinking sanitized before upstream send: channel=%d supports_thinking=%t removed_request_thinking=%t removed_thinking_blocks=%d removed_redacted_thinking=%d removed_invalid_thinking_blocks=%d",
		channel.Id,
		targetSupportsThinking,
		result.RemovedRequestThinking,
		result.RemovedThinkingBlocks,
		result.RemovedRedactedThinking,
		result.RemovedInvalidThinkingBlock,
	))
	return nil
}

func prepareEncryptedReasoningRetryBody(c *gin.Context, info *relaycommon.RelayInfo, channel *model.Channel) *types.NewAPIError {
	if c == nil || info == nil || channel == nil || !info.EncryptedReasoningScrubFallback {
		return nil
	}
	if turn := service.GetConversationTurn(c); turn != nil && turn.Managed {
		// The managed attempt reconstructs verified history and enforces ownership.
		return nil
	}
	req, ok := info.Request.(*dto.OpenAIResponsesRequest)
	if !ok {
		return nil
	}
	if !service.ShouldUseEncryptedReasoningCompat(req) {
		return nil
	}
	originalChannelID := info.EncryptedReasoningOriginalChannelId
	if originalChannelID <= 0 || channel.Id == originalChannelID {
		logger.LogInfo(c, fmt.Sprintf("encrypted reasoning affinity route preserved: channel=%d", channel.Id))
		return nil
	}
	setting := operation_setting.GetEncryptedReasoningFallbackSetting()
	if setting != nil && setting.MaxFallbackTimes >= 0 && info.EncryptedReasoningFallbackCount >= setting.MaxFallbackTimes {
		return types.NewOpenAIError(
			fmt.Errorf("encrypted reasoning fallback limit reached"),
			types.ErrorCodeGetChannelFailed,
			http.StatusBadGateway,
		)
	}

	if service.ResponsesRequestNeedsContextRecovery(req) {
		return types.NewConversationContextUnavailable()
	}
	result := service.ScrubEncryptedReasoningRequest(req)
	if !result.Changed {
		return nil
	}
	info.EncryptedReasoningFallbackCount++
	body, err := common.Marshal(req)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	newStorage, err := common.CreateBodyStorage(body)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	if existing, ok := c.Get(common.KeyBodyStorage); ok {
		if oldStorage, ok := existing.(common.BodyStorage); ok {
			_ = oldStorage.Close()
		}
	}
	c.Set(common.KeyBodyStorage, newStorage)
	c.Request.ContentLength = int64(len(body))
	logger.LogWarn(c, fmt.Sprintf(
		"encrypted reasoning scrubbed before cross-channel fallback: from_channel=%d to_channel=%d removed_include=%d removed_reasoning_items=%d removed_encrypted_fields=%d removed_previous_response_id=%t",
		originalChannelID,
		channel.Id,
		result.RemovedIncludeEntries,
		result.RemovedReasoningItems,
		result.RemovedEncryptedFields,
		result.RemovedPreviousResponse,
	))
	return nil
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if info.ChannelMeta == nil {
		if model.DB != nil {
			if selected, err := model.CacheGetChannel(c.GetInt("channel_id")); err == nil && selected != nil {
				return selected, nil
			}
		}
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		return &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	if err != nil {
		return nil, types.NewError(fmt.Errorf("获取分组 %s 下模型 %s 的可用渠道失败（retry）: %s", selectGroup, info.OriginModelName, err.Error()), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		return nil, types.NewErrorWithStatusCode(fmt.Errorf("分组 %s 下模型 %s 的可用渠道不存在（retry）", selectGroup, info.OriginModelName), types.ErrorCodeModelUnavailable, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	if key, index, found, keyErr := service.SelectUntriedEnabledMultiKey(retryParam, channel); keyErr != nil {
		return nil, keyErr
	} else if found {
		common.SetContextKey(c, constant.ContextKeyChannelKey, key)
		common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, index)
	}
	return channel, nil
}

func retryNextMappedModelCandidate(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam, channel *model.Channel, relayErr *types.NewAPIError) bool {
	if c == nil || info == nil || retryParam == nil || channel == nil || relayErr == nil {
		return false
	}
	if types.IsSkipRetryError(relayErr) || info.ClientResponseCommitted() || c.Writer.Written() ||
		c.Request == nil || c.Request.Context().Err() != nil || info.ResponsesObservedUsage != nil ||
		info.ReceivedResponseCount > 0 || info.StreamStatus != nil || info.ModelMappingRetryBlocked ||
		(info.Failover != nil && !info.Failover.CanAttempt()) || retryParam.StrictPreferredChannel {
		return false
	}
	// Unknown billing implementations fail closed; NeedsRefund is not a replay
	// signal (an active trusted session can legitimately have zero reservation).
	if info.Billing != nil {
		state, ok := info.Billing.(interface{ CanRetryRequest() bool })
		if !ok || !state.CanRetryRequest() {
			return false
		}
	}
	if _, pinned := c.Get("specific_channel_id"); pinned {
		return false
	}
	// Only explicit model rejection qualifies for the local candidate retry
	// policy; this is not a guarantee about the upstream's billing behavior.
	// Generic 429/5xx, authentication, transport/read timeouts, and async task
	// handlers are deliberately left to the pre-existing channel failover policy.
	switch info.RelayMode {
	case relayconstant.RelayModeChatCompletions, relayconstant.RelayModeCompletions,
		relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
	default:
		return false
	}
	if !isSafeMappedModelRejection(relayErr) {
		return false
	}
	previous, next, ok := helper.AdvanceModelMappingFallback(info)
	if !ok {
		return false
	}
	// No selector hint, channel exclusion deletion, or retry-budget reset: the
	// main loop retains this channel only for this validated next target.
	logger.LogWarn(c, fmt.Sprintf(
		"model mapping fallback: channel=%d source=%s from=%s to=%s reason=%s",
		channel.Id,
		info.ModelMappingRoute.Source,
		previous,
		next,
		common.LocalLogPreview(relayErr.MaskSensitiveErrorWithStatusCode()),
	))
	return true
}

// isSafeMappedModelRejection is intentionally narrower than channel failover:
// an HTTP error alone is not evidence that execution never started.
func isSafeMappedModelRejection(err *types.NewAPIError) bool {
	if err == nil || types.IsSkipRetryError(err) || isTransportFailureError(err) {
		return false
	}
	switch err.StatusCode {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		return service.IsModelScopedChannelFailureError(err)
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		switch fmt.Sprint(err.ToOpenAIError().Code) {
		case "model_rate_limit_exceeded", "model_overloaded", "model_capacity_exceeded":
			return true
		}
	}
	return false
}

func shouldRetry(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	if openaiErr == nil {
		return false
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if service.IsRelayFailoverError(openaiErr) {
		_, pinned := c.Get("specific_channel_id")
		return !pinned
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) &&
		!service.ShouldFallbackEncryptedReasoningError(openaiErr) &&
		!service.IsChannelFailureError(openaiErr) {
		return false
	}
	if types.IsChannelError(openaiErr) {
		return true
	}
	if types.IsSkipRetryError(openaiErr) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	code := openaiErr.StatusCode
	if code >= 200 && code < 300 {
		return false
	}
	if code < 100 || code > 599 {
		return true
	}
	if shouldCompatRetryByError(openaiErr) {
		return true
	}
	if operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) {
		return false
	}
	return operation_setting.ShouldRetryByStatusCode(code)
}

func compatStreamRetryError(info *relaycommon.RelayInfo) *types.NewAPIError {
	if info == nil || !info.IsStream || info.StreamStatus == nil {
		return nil
	}
	outcome := info.StreamStatus.Outcome()
	if info.RelayFormat == types.RelayFormatOpenAIResponses ||
		info.RelayFormat == types.RelayFormatOpenAIResponsesCompaction {
		switch outcome.Code {
		case relaycommon.StreamAttemptEmptyResponse:
			return types.NewOpenAIError(
				fmt.Errorf("empty stream response from upstream: %s", outcome.Summary),
				types.ErrorCodeEmptyResponse,
				http.StatusBadGateway,
			)
		case relaycommon.StreamAttemptBadResponseBody, relaycommon.StreamAttemptIncomplete, relaycommon.StreamAttemptFailed:
			return types.NewOpenAIError(
				fmt.Errorf("invalid or incomplete stream response from upstream: %s", outcome.Summary),
				types.ErrorCodeBadResponseBody,
				http.StatusBadGateway,
			)
		case relaycommon.StreamAttemptTimeout:
			if outcome.TransportEnd == relaycommon.StreamEndReasonFirstByteTimeout {
				return types.NewOpenAIError(
					fmt.Errorf("first byte timeout after %ds", common.GetRelayFirstByteTimeout()),
					types.ErrorCodeChannelResponseTimeExceeded,
					http.StatusGatewayTimeout,
				)
			}
		}
	}
	switch info.StreamStatus.EndReason {
	case relaycommon.StreamEndReasonDone, relaycommon.StreamEndReasonEOF:
		if info.RelayFormat == types.RelayFormatClaude &&
			info.ClaudeConvertInfo != nil &&
			!info.ClaudeConvertInfo.HasOutput &&
			info.StreamStatus.HasErrors() {
			return types.NewOpenAIError(
				fmt.Errorf("empty claude assistant stream from upstream"),
				types.ErrorCodeEmptyResponse,
				http.StatusBadGateway,
			)
		}
		return nil
	case relaycommon.StreamEndReasonHandlerStop:
		if info.ReceivedResponseCount == 0 && info.StreamStatus.HasErrors() {
			return types.NewOpenAIError(
				fmt.Errorf("stream stopped before first response: %s", info.StreamStatus.Summary()),
				types.ErrorCodeBadResponseBody,
				http.StatusBadGateway,
			)
		}
		// Once visible stream data has been sent, a fully transparent channel switch
		// would corrupt the client-visible SSE sequence. At that point we only record
		// the upstream issue and let the existing stream lifecycle finish best-effort.
		return nil
	case relaycommon.StreamEndReasonTimeout:
		if info.ReceivedResponseCount == 0 {
			return types.NewOpenAIError(
				fmt.Errorf("stream timeout before first response"),
				types.ErrorCodeChannelResponseTimeExceeded,
				http.StatusRequestTimeout,
			)
		}
	}
	return nil
}

func isSessionScopedStreamFailure(info *relaycommon.RelayInfo) bool {
	if info == nil || !info.IsStream || info.StreamStatus == nil {
		return false
	}
	if info.RelayFormat != types.RelayFormatOpenAIResponses &&
		info.RelayFormat != types.RelayFormatOpenAIResponsesCompaction {
		return false
	}
	switch info.StreamStatus.Outcome().Code {
	case relaycommon.StreamAttemptEmptyResponse,
		relaycommon.StreamAttemptBadResponseBody,
		relaycommon.StreamAttemptIncomplete,
		relaycommon.StreamAttemptFailed,
		relaycommon.StreamAttemptTimeout:
		return true
	default:
		return false
	}
}

func isClientScopedStreamFailure(info *relaycommon.RelayInfo) bool {
	if info == nil || !info.IsStream || info.StreamStatus == nil {
		return false
	}
	switch info.StreamStatus.Outcome().Code {
	case relaycommon.StreamAttemptWriteError, relaycommon.StreamAttemptClientGone:
		return true
	default:
		return false
	}
}

func shouldRetrySessionScopedStream(info *relaycommon.RelayInfo, recoveryRetries int) bool {
	if !isSessionScopedStreamFailure(info) || info.StreamStatus == nil {
		return false
	}
	setting := operation_setting.GetStreamRecoverySetting()
	if setting == nil || !setting.PreCommitRetryOn() || setting.EmptyStreamRetryLimit <= 0 {
		return false
	}
	return info.StreamStatus.Outcome().RetryableBeforeCommit && recoveryRetries < setting.EmptyStreamRetryLimit
}

func markChannelExcludedForCompatRetry(retryParam *service.RetryParam, channel *model.Channel, openaiErr *types.NewAPIError) {
	if retryParam == nil || channel == nil || openaiErr == nil {
		return
	}
	if !shouldCompatExcludeChannelForRetry(openaiErr) {
		return
	}
	if retryParam.ExcludedChannelIds == nil {
		retryParam.ExcludedChannelIds = make(map[int]bool)
	}
	retryParam.ExcludedChannelIds[channel.Id] = true
}

func recordTriedMultiKeyIndex(c *gin.Context, retryParam *service.RetryParam, channel *model.Channel) {
	if c == nil || retryParam == nil || channel == nil || !channel.ChannelInfo.IsMultiKey {
		return
	}
	service.RecordTriedMultiKeyIndex(retryParam, channel.Id, common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex))
}

func excludeChannelAfterRetryDecision(c *gin.Context, retryParam *service.RetryParam, channel *model.Channel, openaiErr *types.NewAPIError, shouldRetry bool) {
	if !shouldExcludeChannelAfterRetryDecision(c, retryParam, channel, openaiErr, shouldRetry) {
		return
	}
	service.ExcludeChannelForRetry(retryParam, channel.Id)
}

func shouldExcludeChannelAfterRetryDecision(c *gin.Context, retryParam *service.RetryParam, channel *model.Channel, openaiErr *types.NewAPIError, shouldRetry bool) bool {
	if !shouldRetry || channel == nil || openaiErr == nil {
		return false
	}
	if channel.ChannelInfo.IsMultiKey || common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey) {
		return !shouldKeepMultiKeyChannelForRetry(retryParam, channel, openaiErr)
	}
	return true
}

func shouldKeepMultiKeyChannelForRetry(retryParam *service.RetryParam, channel *model.Channel, openaiErr *types.NewAPIError) bool {
	if channel == nil || openaiErr == nil || !channel.ChannelInfo.IsMultiKey {
		return false
	}
	if !isKeyScopedRetryError(openaiErr) {
		return false
	}
	return service.HasUntriedEnabledMultiKey(retryParam, channel)
}

func isKeyScopedRetryError(openaiErr *types.NewAPIError) bool {
	if openaiErr == nil {
		return false
	}
	if service.IsInvalidEncryptedReasoningError(openaiErr) {
		return false
	}
	if service.IsImmediateChannelDisableError(openaiErr) {
		return true
	}
	switch openaiErr.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusPaymentRequired:
		return true
	default:
		return openaiErr.GetErrorCode() == types.ErrorCodeChannelInvalidKey ||
			openaiErr.GetErrorCode() == types.ErrorCodeChannelNoAvailableKey ||
			isQuotaOrRateLimitError(openaiErr)
	}
}

func getProviderRoutingPolicy(c *gin.Context) *service.ProviderRoutingPolicy {
	policy, ok := common.GetContextKeyType[*service.ProviderRoutingPolicy](c, constant.ContextKeyProviderRoutingPolicy)
	if !ok || policy == nil || policy.Empty() {
		return nil
	}
	return policy
}

func checkTokenTPMLimit(c *gin.Context, tokens int) bool {
	limit := common.GetContextKeyInt(c, constant.ContextKeyTokenTPMLimit)
	if limit <= 0 {
		return true
	}
	tokenID := common.GetContextKeyInt(c, constant.ContextKeyTokenId)
	return service.CheckAndRecordTokenTPM(tokenID, limit, tokens)
}

func getFallbackModels(c *gin.Context, primaryModel string) []string {
	models := common.GetContextKeyStringSlice(c, constant.ContextKeyFallbackModels)
	if len(models) == 0 {
		return []string{primaryModel}
	}
	if models[0] != primaryModel && primaryModel != "" {
		models = append([]string{primaryModel}, models...)
	}
	return dedupeRelayModels(models)
}

func dedupeRelayModels(models []string) []string {
	deduped := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, modelName := range models {
		modelName = strings.TrimSpace(modelName)
		if modelName == "" {
			continue
		}
		key := strings.ToLower(modelName)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		deduped = append(deduped, modelName)
	}
	if len(deduped) == 0 && strings.TrimSpace(models[0]) != "" {
		return []string{strings.TrimSpace(models[0])}
	}
	return deduped
}

func switchRelayFallbackModel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam, modelName string, promptTokens int, meta *types.TokenCountMeta) *types.NewAPIError {
	if c == nil || info == nil || retryParam == nil || modelName == "" || modelName == info.OriginModelName {
		return nil
	}
	if !tokenAllowsRelayModel(c, modelName) {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("fallback model %s is not allowed by token model limit", modelName),
			types.ErrorCodeModelNotFound,
			http.StatusForbidden,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithNoRecordErrorLog(),
		)
	}

	info.OriginModelName = modelName
	info.RoutingModelName = modelName
	info.LastError = nil
	info.RetryIndex = 0
	if info.Request != nil {
		info.Request.SetModelName(modelName)
	}
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	retryParam.ModelName = modelName
	retryParam.ModelDefaultEndpoint, _ = operation_setting.ForceModelDefaultEndpoint(modelName)
	retryParam.SetRetry(0)
	retryParam.ExcludedChannelIds = make(map[int]bool)
	retryParam.PreferredChannelId = 0
	retryParam.LastSelectedChannelId = 0

	if priceErr := reserveRelayFallbackPrice(c, info, promptTokens, meta); priceErr != nil {
		return priceErr
	}
	logger.LogInfo(c, fmt.Sprintf("models fallback switched to model %s", modelName))
	return nil
}

func reserveRelayFallbackPrice(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta) *types.NewAPIError {
	priceData, err := helper.ModelPriceHelper(c, info, promptTokens, meta)
	if err != nil {
		return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
	}
	if !priceData.FreeModel && info.Billing != nil {
		if err := info.Billing.Reserve(priceData.QuotaToPreConsume); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
	}
	return nil
}

func tokenAllowsRelayModel(c *gin.Context, modelName string) bool {
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return true
	}
	raw, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	if !ok {
		return false
	}
	limits, ok := raw.(map[string]bool)
	if !ok {
		return false
	}
	matchName := ratio_setting.FormatMatchingModelName(modelName)
	return limits[matchName]
}

func shouldTryNextFallbackModel(c *gin.Context, err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	return shouldRetry(c, err, 1)
}

func isTruncationFallbackError(err *types.NewAPIError) bool {
	return err != nil && err.GetErrorCode() == types.ErrorCodeTruncatedResponse
}

func compatRelayRetryBudget(info *relaycommon.RelayInfo, relayFormat types.RelayFormat) int {
	// 跨渠道预算独立于通用重试参数，整个请求最多切换五次。
	return relaycommon.MaxChannelSwitches
}

func shouldCompatRetryByError(openaiErr *types.NewAPIError) bool {
	if openaiErr == nil {
		return false
	}
	if service.IsResponsesFunctionCallArgumentsObjectTypeError(openaiErr) {
		return true
	}
	if service.ShouldFallbackEncryptedReasoningError(openaiErr) {
		return true
	}
	if service.IsImmediateChannelDisableError(openaiErr) {
		return true
	}
	switch openaiErr.StatusCode {
	case http.StatusTooManyRequests, http.StatusPaymentRequired,
		http.StatusRequestTimeout, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	case http.StatusUnauthorized, http.StatusForbidden:
		return true
	default:
		if openaiErr.GetErrorCode() == types.ErrorCodeDoRequestFailed ||
			openaiErr.GetErrorCode() == types.ErrorCodeChannelResponseTimeExceeded {
			return true
		}
		return false
	}
}

func maybeRetryResponsesFunctionCallArgumentsAsObject(c *gin.Context, relayInfo *relaycommon.RelayInfo, retryParam *service.RetryParam, channel *model.Channel, openaiErr *types.NewAPIError) bool {
	if retryParam == nil || channel == nil || openaiErr == nil {
		return false
	}
	if retryParam.ForceResponsesFunctionCallArgumentsObject {
		return false
	}
	if !service.IsResponsesFunctionCallArgumentsObjectTypeError(openaiErr) {
		return false
	}
	retryParam.ForceResponsesFunctionCallArgumentsObject = true
	retryParam.PreferredChannelId = channel.Id
	if retryParam.ExcludedChannelIds == nil {
		retryParam.ExcludedChannelIds = make(map[int]bool)
	}
	delete(retryParam.ExcludedChannelIds, channel.Id)
	retryParam.ResetRetryNextTry()
	if relayInfo != nil {
		relayInfo.ForceResponsesFunctionCallArgumentsObject = true
	}
	logger.LogWarn(c, fmt.Sprintf(
		"responses function_call.arguments compatibility retry: channel=%d format=object reason=%s",
		channel.Id,
		common.LocalLogPreview(openaiErr.MaskSensitiveErrorWithStatusCode()),
	))
	return true
}

func resetResponsesFunctionCallArgumentsRetryIfChannelChanged(retryParam *service.RetryParam, channel *model.Channel) {
	if retryParam == nil || channel == nil {
		return
	}
	if !retryParam.ForceResponsesFunctionCallArgumentsObject || retryParam.PreferredChannelId <= 0 {
		return
	}
	if retryParam.PreferredChannelId == channel.Id {
		return
	}
	retryParam.ForceResponsesFunctionCallArgumentsObject = false
	retryParam.PreferredChannelId = 0
}

func disableChannelForCompatRetry(c *gin.Context, channel *model.Channel, relayInfo *relaycommon.RelayInfo, openaiErr *types.NewAPIError, remainingRetries int) {
	if remainingRetries <= 0 || channel == nil || openaiErr == nil {
		return
	}
	if !shouldCompatRetryByError(openaiErr) {
		return
	}
	// Only upstream 5xx failures accumulate toward auto-disable here, and only once
	// the unified consecutive-failure threshold is reached. Transient errors (e.g.
	// 408/timeout) trigger failover + cooldown but no longer immediately hard-disable
	// the channel.
	if !shouldTrackCompatUpstream5xxFailure(openaiErr) {
		return
	}
	failures := recordCompatChannelFailure(channel.Id, relayInfo)
	if failures < compatUpstream5xxFailureThreshold {
		return
	}
	channelError := *types.NewChannelError(
		channel.Id,
		channel.Type,
		channel.Name,
		channel.ChannelInfo.IsMultiKey,
		common.GetContextKeyString(c, constant.ContextKeyChannelKey),
		channel.GetAutoBan(),
	)
	service.DisableChannel(channelError, openaiErr.ErrorWithStatusCode())
}

func shouldCompatExcludeChannelForRetry(openaiErr *types.NewAPIError) bool {
	if openaiErr == nil {
		return false
	}
	if service.ShouldFallbackEncryptedReasoningError(openaiErr) {
		return true
	}
	if service.IsImmediateChannelDisableError(openaiErr) {
		return true
	}
	if shouldCompatDisableChannel(openaiErr) {
		return true
	}
	switch openaiErr.StatusCode {
	case http.StatusRequestTimeout, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	case http.StatusInternalServerError:
		return openaiErr.GetErrorCode() == types.ErrorCodeDoRequestFailed
	default:
		return openaiErr.GetErrorCode() == types.ErrorCodeDoRequestFailed ||
			openaiErr.GetErrorCode() == types.ErrorCodeChannelResponseTimeExceeded
	}
}

func shouldCompatDisableChannel(openaiErr *types.NewAPIError) bool {
	if openaiErr == nil {
		return false
	}
	if service.IsInvalidEncryptedReasoningError(openaiErr) {
		return false
	}
	if service.IsImmediateChannelDisableError(openaiErr) {
		return true
	}
	switch openaiErr.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusPaymentRequired:
		return true
	case http.StatusRequestTimeout:
		return true
	default:
		return openaiErr.GetErrorCode() == types.ErrorCodeChannelResponseTimeExceeded ||
			isQuotaOrRateLimitError(openaiErr)
	}
}

func isQuotaOrRateLimitError(openaiErr *types.NewAPIError) bool {
	if openaiErr == nil {
		return false
	}
	msg := strings.ToLower(openaiErr.Error())
	keywords := []string{
		"quota",
		"credit",
		"balance",
		"billing",
		"insufficient",
		"rate limit",
		"rate_limit",
		"too many requests",
		"exceeded",
		"额度",
		"余额",
		"限流",
		"账单",
	}
	for _, keyword := range keywords {
		if strings.Contains(msg, keyword) {
			return true
		}
	}
	return false
}

func isTransportFailureError(openaiErr *types.NewAPIError) bool {
	if openaiErr == nil {
		return false
	}
	if openaiErr.GetErrorCode() == types.ErrorCodeDoRequestFailed {
		return true
	}
	msg := strings.ToLower(openaiErr.Error())
	keywords := []string{
		"do request failed",
		"unexpected eof",
		"connection reset",
		"handshake failure",
		"failed to verify certificate",
		"no such host",
		"proxyconnect",
		"context deadline exceeded",
	}
	for _, keyword := range keywords {
		if strings.Contains(msg, keyword) {
			return true
		}
	}
	return false
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError) {
	logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.Error())))
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	// do not use context to get channel info, there may be inconsistent channel info when processing asynchronously
	antiPoisonRisk := service.IsAntiPoisonValidationError(err)
	antiPoisonEvidencePath := ""
	if antiPoisonRisk {
		antiPoisonEvidencePath = persistAntiPoisonEvidence(c, channelError, err)
	}
	if antiPoisonRisk {
		channelSetting, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
		riskLevel := common.GetContextKeyString(c, constant.ContextKeyAntiPoisonRiskLevel)
		if riskLevel == "" {
			riskLevel = antipoisonRiskLevelFromError(err)
			common.SetContextKey(c, constant.ContextKeyAntiPoisonRiskLevel, riskLevel)
		}
		riskSignal := common.GetContextKeyString(c, constant.ContextKeyAntiPoisonRiskSignal)
		if riskSignal == "" {
			riskSignal = "anti_poison_validation"
			common.SetContextKey(c, constant.ContextKeyAntiPoisonRiskSignal, riskSignal)
		}
		if common.GetContextKeyString(c, constant.ContextKeyAntiPoisonActionTaken) == "" {
			action := "retry"
			if riskLevel == antipoison.RiskHard {
				action = "block"
			}
			common.SetContextKey(c, constant.ContextKeyAntiPoisonActionTaken, action)
		}
		service.RecordAntiPoisonRisk(channelError.ChannelId, channelSetting, riskLevel, riskSignal)
		if service.ShouldDisableChannelForAntiPoisonRisk(channelError.ChannelId, channelSetting, riskLevel) {
			gopool.Go(func() {
				service.DisableChannelForAntiPoisonRisk(channelError, err.ErrorWithStatusCode())
			})
		}
	} else if service.ShouldCountChannelFailureForDisable(err) && channelError.AutoBan {
		// Unified consecutive-failure disable: a single failure no longer
		// hard-disables the channel. We only auto-disable once the same failure
		// scope (channel+model by default, or the whole channel when
		// monitor_setting.channel_failure_scope is "channel") has failed with a
		// counted error the configured number of times in a row
		// (monitor_setting.channel_consecutive_disable_threshold, default 3)
		// within the configured failure window. By default only
		// ShouldDisableChannel-worthy errors are counted; enabling
		// monitor_setting.count_all_relay_errors_for_disable counts every relay
		// error instead.
		modelName := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
		if service.RecordChannelConsecutiveFailure(channelError.ChannelId, modelName) >= service.GetChannelConsecutiveDisableThreshold() {
			gopool.Go(func() {
				service.DisableChannel(channelError, err.ErrorWithStatusCode())
			})
		}
	}

	_, managedFailover := c.Get(relaycommon.ChannelFailoverContextKey)
	if !managedFailover && shouldRecordRelayErrorLog(c, err, antiPoisonRisk) {
		recordRelayErrorLog(c, channelError.ChannelId, err, antiPoisonRisk, antiPoisonEvidencePath)
	}

}

func recordUnhandledRelayErrorLog(c *gin.Context, err *types.NewAPIError) {
	if !shouldRecordRelayErrorLog(c, err, false) {
		return
	}
	channelId := c.GetInt("channel_id")
	// Build and persist the error record while the request context and error are
	// immutable. The previous fire-and-forget worker raced SetMessage below and
	// could outlive request-scoped/global state during shutdown or tests.
	recordRelayErrorLog(c, channelId, err, false, "")
}

func shouldRecordRelayErrorLog(c *gin.Context, err *types.NewAPIError, antiPoisonRisk bool) bool {
	if c == nil || err == nil || !types.IsRecordErrorLog(err) {
		return false
	}
	if common.GetContextKeyBool(c, contextKeyErrorLogged) {
		return false
	}
	if state, ok := c.Get(relaycommon.ChannelFailoverContextKey); ok && state.(*relaycommon.ChannelFailoverState).AttemptCount > 0 {
		return true
	}
	return constant.ErrorLogEnabled || antiPoisonRisk || service.IsChannelFailureError(err) || service.IsModelScopedChannelFailureError(err)
}

func recordRelayErrorLog(c *gin.Context, riskChannelId int, err *types.NewAPIError, antiPoisonRisk bool, antiPoisonEvidencePath string) {
	if c == nil || err == nil {
		return
	}
	common.SetContextKey(c, contextKeyErrorLogged, true)
	userId := c.GetInt("id")
	tokenName := c.GetString("token_name")
	modelName := c.GetString("original_model")
	tokenId := c.GetInt("token_id")
	userGroup := c.GetString("group")
	channelId := c.GetInt("channel_id")
	other := make(map[string]interface{})
	if c.Request != nil && c.Request.URL != nil {
		other["request_path"] = c.Request.URL.Path
	}
	other["error_type"] = err.GetErrorType()
	other["error_code"] = err.GetErrorCode()
	other["status_code"] = err.StatusCode
	other["channel_id"] = channelId
	other["channel_name"] = c.GetString("channel_name")
	other["channel_type"] = c.GetInt("channel_type")
	clientModelName := common.GetContextKeyString(c, constant.ContextKeyClientModel)
	if clientModelName != "" && !strings.EqualFold(clientModelName, modelName) {
		other["client_model_name"] = clientModelName
		other["routing_model_name"] = modelName
	}
	if service.IsModelScopedChannelFailureError(err) {
		other["failure_scope"] = "channel_model"
		other["channel_model_status"] = "auto_disabled"
	} else if service.IsChannelFailureError(err) {
		other["failure_scope"] = "channel"
	} else if channelId <= 0 {
		other["failure_scope"] = "preflight"
	}
	if antiPoisonRisk {
		other["anti_poison_risk"] = true
		other["admin_action"] = common.GetContextKeyString(c, constant.ContextKeyAntiPoisonActionTaken)
		other["risk_reason"] = err.MaskSensitiveErrorWithStatusCode()
		if antiPoisonEvidencePath != "" {
			other["anti_poison_evidence_path"] = antiPoisonEvidencePath
		}
	}
	adminInfo := make(map[string]interface{})
	adminInfo["use_channel"] = c.GetStringSlice("use_channel")
	if actions := c.GetStringSlice("request_normalization"); len(actions) > 0 {
		adminInfo["request_normalization"] = actions
	}
	adminInfo["real_error"] = common.RedactErrorCredentials(err.Error(), common.GetContextKeyString(c, constant.ContextKeyChannelKey))
	if c.Request != nil {
		if execution := relaycommon.GetResponsesWSExecution(c.Request.Context()); execution != nil && execution.SettlementError != nil {
			adminInfo["billing_error"] = common.RedactErrorCredentials(execution.SettlementError.Error(), common.GetContextKeyString(c, constant.ContextKeyChannelKey))
			other["failure_scope"] = "billing"
		}
	}
	if state, ok := c.Get(relaycommon.ChannelFailoverContextKey); ok {
		adminInfo["attempts"] = state.(*relaycommon.ChannelFailoverState).AttemptRecords
	}
	if antiPoisonRisk {
		adminInfo["anti_poison_risk"] = true
		adminInfo["risk_channel"] = riskChannelId
		adminInfo["risk_level"] = common.GetContextKeyString(c, constant.ContextKeyAntiPoisonRiskLevel)
		adminInfo["risk_signal"] = common.GetContextKeyString(c, constant.ContextKeyAntiPoisonRiskSignal)
		adminInfo["risk_action"] = common.GetContextKeyString(c, constant.ContextKeyAntiPoisonActionTaken)
		if antiPoisonEvidencePath != "" {
			adminInfo["anti_poison_evidence_path"] = antiPoisonEvidencePath
		}
	}
	isMultiKey := common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)
	if isMultiKey {
		adminInfo["is_multi_key"] = true
		adminInfo["multi_key_index"] = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
	}
	service.AppendChannelAffinityAdminInfo(c, adminInfo)
	service.AppendSessionRecoveryAdminInfo(c, adminInfo)
	if recoveryInfo, ok := service.SessionRecoveryLogInfo(c); ok {
		other["session_recovery"] = recoveryInfo
		if scope, ok := recoveryInfo["failure_scope"].(string); ok && scope != "" {
			other["failure_scope"] = scope
		}
		if policy, ok := recoveryInfo["billing_policy"].(string); ok && policy != "" {
			other["billing_policy"] = policy
		}
	}
	other["admin_info"] = adminInfo
	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = time.Now()
	}
	useTimeSeconds := int(time.Since(startTime).Seconds())
	model.RecordErrorLog(c, userId, channelId, modelName, tokenName, err.MaskSensitiveErrorWithStatusCode(), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
}

func antipoisonRiskLevelFromError(err *types.NewAPIError) string {
	if err == nil {
		return antipoison.RiskSuspicious
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "nonce mismatch"),
		strings.Contains(lower, "outside text"),
		strings.Contains(lower, "malformed"),
		strings.Contains(lower, "tool"),
		strings.Contains(lower, "opaque payload"),
		strings.Contains(lower, "shape"):
		return antipoison.RiskHard
	default:
		return antipoison.RiskSuspicious
	}
}

func RelayMidjourney(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *dto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	case relayconstant.RelayModeSwapFace:
		mjErr = relay.RelaySwapFace(c, relayInfo)
	default:
		mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
	}
	//err = relayMidjourneySubmit(c, relayMode)
	log.Println(mjErr)
	if mjErr != nil {
		statusCode := http.StatusBadRequest
		if mjErr.Code == 30 {
			mjErr.Result = "当前分组负载已饱和，请稍后再试，或升级账户以提升服务质量。"
			statusCode = http.StatusTooManyRequests
		}
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, fmt.Sprintf("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &dto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

func RelayTask(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &dto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}

	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}

	var result *relay.TaskSubmitResult
	var taskErr *dto.TaskError
	defer func() {
		if taskErr != nil && relayInfo.Billing != nil {
			relayInfo.Billing.Refund(c)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:                   c,
		TokenGroup:            relayInfo.TokenGroup,
		ModelName:             relayInfo.OriginModelName,
		Retry:                 common.GetPointer(0),
		ProviderRoutingPolicy: getProviderRoutingPolicy(c),
	}

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", http.StatusInternalServerError)
				break
			}
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
		if taskErr == nil {
			service.ClearChannelConsecutiveFailure(channel.Id, relayInfo.OriginModelName)
			break
		}

		if !taskErr.LocalError {
			processChannelError(c,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode))
		}

		if !shouldRetryTaskRelay(c, channel.Id, taskErr, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	// ── 成功：结算 + 日志 + 插入任务 ──
	if taskErr == nil {
		task := model.InitTask(result.Platform, relayInfo)
		task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
		task.PrivateData.BillingSource = relayInfo.BillingSource
		task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
		task.PrivateData.TokenId = relayInfo.TokenId
		task.PrivateData.BillingContext = &model.TaskBillingContext{
			ModelPrice:      relayInfo.PriceData.ModelPrice,
			GroupRatio:      relayInfo.PriceData.GroupRatioInfo.GroupRatio,
			ModelRatio:      relayInfo.PriceData.ModelRatio,
			OtherRatios:     relayInfo.PriceData.OtherRatios,
			OriginModelName: relayInfo.OriginModelName,
			PerCallBilling:  common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice,
		}
		task.Quota = result.Quota
		task.Data = result.TaskData
		task.Action = relayInfo.Action
		if settleErr := service.SettleBillingAndInsertTask(c, relayInfo, result.Quota, task); settleErr != nil {
			common.SysError("settle task billing and insert task error: " + settleErr.Error())
		} else {
			service.LogTaskConsumption(c, relayInfo)
		}
	}

	if taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

// respondTaskError 统一输出 Task 错误响应（含 429 限流提示改写）
func respondTaskError(c *gin.Context, taskErr *dto.TaskError) {
	if taskErr.StatusCode == http.StatusTooManyRequests {
		taskErr.Message = "当前分组上游负载已饱和，请稍后再试"
	}
	c.JSON(taskErr.StatusCode, taskErr)
}

func shouldRetryTaskRelay(c *gin.Context, channelId int, taskErr *dto.TaskError, retryTimes int) bool {
	if taskErr == nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if taskErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if taskErr.StatusCode == 307 {
		return true
	}
	if taskErr.StatusCode/100 == 5 {
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			return false
		}
		return true
	}
	if taskErr.StatusCode == http.StatusBadRequest {
		return false
	}
	if taskErr.StatusCode == 408 {
		// azure处理超时不重试
		return false
	}
	if taskErr.LocalError {
		return false
	}
	if taskErr.StatusCode/100 == 2 {
		return false
	}
	return true
}
