package channel

import (
	"context"
	"errors"
	"fmt"
	rootcommon "github.com/QuantumNous/new-api/common"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	rootconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const (
	defaultCodexCLIUserAgent  = service.DefaultCodexCLIUserAgent
	defaultClaudeCLIUserAgent = service.DefaultClaudeCLIUserAgent
)

// applyUpstreamContentLength populates req.ContentLength when the upstream
// body is wrapped in a BodyStorage (see relay/common/outbound_body.go).
//
// net/http.NewRequest only auto-detects ContentLength for *bytes.Reader,
// *bytes.Buffer and *strings.Reader. When the body is a type-erased io.Reader
// (which is the case for ReaderOnly(BodyStorage)), the Content-Length header
// would otherwise be omitted, forcing chunked transfer encoding and breaking
// some upstreams that require an explicit Content-Length.
func applyUpstreamContentLength(req *http.Request, info *common.RelayInfo) {
	if info == nil {
		return
	}
	if info.UpstreamRequestBodySize > 0 && req.ContentLength <= 0 {
		req.ContentLength = info.UpstreamRequestBodySize
	}
}

func applyUpstreamGetBody(req *http.Request, info *common.RelayInfo) {
	if info != nil && info.UpstreamRequestGetBody != nil && req.GetBody == nil {
		req.GetBody = info.UpstreamRequestGetBody
	}
}

// ApplyUpstreamBodyMetadata restores metadata net/http cannot infer from a
// type-erased BodyStorage reader.
func ApplyUpstreamBodyMetadata(req *http.Request, info *common.RelayInfo) {
	applyUpstreamContentLength(req, info)
	applyUpstreamGetBody(req, info)
}

func SetupApiRequestHeader(info *common.RelayInfo, c *gin.Context, req *http.Header) {
	if info.RelayMode == constant.RelayModeAudioTranscription || info.RelayMode == constant.RelayModeAudioTranslation {
		// multipart/form-data
	} else if info.RelayMode == constant.RelayModeRealtime {
		// websocket
	} else {
		req.Set("Content-Type", c.Request.Header.Get("Content-Type"))
		req.Set("Accept", c.Request.Header.Get("Accept"))
		if info.IsStream && c.Request.Header.Get("Accept") == "" {
			req.Set("Accept", "text/event-stream")
		}
	}
}

func resolveDefaultUpstreamUserAgent(info *common.RelayInfo, req *http.Request) string {
	if info == nil || req == nil || req.URL == nil {
		return ""
	}

	path := strings.ToLower(strings.TrimSpace(req.URL.Path))
	if info.RelayFormat == types.RelayFormatClaude ||
		strings.HasSuffix(path, "/v1/messages") ||
		strings.Contains(path, "/anthropic/v1/messages") ||
		req.Header.Get("anthropic-version") != "" {
		return defaultClaudeCLIUserAgent
	}

	if info.RelayFormat == types.RelayFormatOpenAI ||
		info.RelayFormat == types.RelayFormatOpenAIResponses ||
		info.RelayFormat == types.RelayFormatOpenAIResponsesCompaction ||
		info.RelayFormat == types.RelayFormatEmbedding ||
		info.RelayFormat == types.RelayFormatOpenAIImage ||
		strings.Contains(path, "/v1/chat/completions") ||
		strings.Contains(path, "/v1/completions") ||
		strings.Contains(path, "/v1/responses") ||
		strings.Contains(path, "/v1/embeddings") ||
		strings.Contains(path, "/v1/images") ||
		strings.Contains(path, "/backend-api/codex/responses") {
		return defaultCodexCLIUserAgent
	}

	return ""
}

// resolveUserAgentCategory maps the relay format/path to a model category used
// by the custom UA list feature.
func resolveUserAgentCategory(info *common.RelayInfo, req *http.Request) string {
	if info == nil || req == nil || req.URL == nil {
		return model.ModelCategoryOther
	}
	modelName := strings.ToLower(strings.TrimSpace(info.OriginModelName))
	upstreamModelName := ""
	if info.ChannelMeta != nil {
		upstreamModelName = strings.ToLower(strings.TrimSpace(info.UpstreamModelName))
	}
	combinedModelName := modelName + " " + upstreamModelName
	if strings.Contains(combinedModelName, "claude") {
		return model.ModelCategoryClaude
	}
	if strings.Contains(combinedModelName, "grok") || strings.Contains(combinedModelName, "xai") {
		return model.ModelCategoryGrok
	}
	if strings.Contains(combinedModelName, "gemini") {
		return model.ModelCategoryGemini
	}
	path := strings.ToLower(strings.TrimSpace(req.URL.Path))
	if info.RelayFormat == types.RelayFormatClaude ||
		strings.HasSuffix(path, "/v1/messages") ||
		strings.Contains(path, "/anthropic/v1/messages") ||
		req.Header.Get("anthropic-version") != "" {
		return model.ModelCategoryClaude
	}
	if strings.Contains(path, "/v1/responses") ||
		strings.Contains(path, "/backend-api/codex/responses") ||
		info.RelayFormat == types.RelayFormatOpenAIResponses ||
		info.RelayFormat == types.RelayFormatOpenAIResponsesCompaction {
		return model.ModelCategoryOpenAI
	}
	if info.ChannelMeta != nil {
		if info.ChannelType == rootconstant.ChannelTypeGemini {
			return model.ModelCategoryGemini
		}
		if info.ChannelType == rootconstant.ChannelTypeXai {
			return model.ModelCategoryGrok
		}
	}
	if info.RelayFormat == types.RelayFormatOpenAI ||
		info.RelayFormat == types.RelayFormatEmbedding ||
		info.RelayFormat == types.RelayFormatOpenAIImage ||
		strings.Contains(path, "/v1/chat/completions") ||
		strings.Contains(path, "/v1/completions") ||
		strings.Contains(path, "/v1/embeddings") ||
		strings.Contains(path, "/v1/images") {
		return model.ModelCategoryOpenAI
	}
	return model.ModelCategoryOther
}

// resolveCustomUpstreamUserAgent resolves a UA from the custom UA list feature.
// Precedence: channel inline override -> channel-selected UA id -> global UA by
// model category. Returns "" when none is configured, so the caller can fall
// back to the built-in CLI defaults.
func resolveCustomUpstreamUserAgent(info *common.RelayInfo, req *http.Request) string {
	if info == nil {
		return ""
	}
	if ua := strings.TrimSpace(info.ChannelSetting.UserAgentOverride); ua != "" {
		return ua
	}
	if info.ChannelSetting.UserAgentID != nil {
		if ua, ok := model.GetCachedUserAgentByID(*info.ChannelSetting.UserAgentID); ok {
			if ua = strings.TrimSpace(ua); ua != "" {
				return ua
			}
		}
	}
	category := resolveUserAgentCategory(info, req)
	if ua, ok := model.GetCachedGlobalUserAgent(category); ok {
		if ua = strings.TrimSpace(ua); ua != "" {
			return ua
		}
	}
	return ""
}

func applyDefaultUpstreamUserAgent(req *http.Request, info *common.RelayInfo) {
	if req == nil {
		return
	}
	if strings.TrimSpace(req.Header.Get("User-Agent")) != "" {
		return
	}
	// Custom UA list (channel override / channel-selected / global-by-category)
	// wins over the built-in CLI defaults.
	if ua := resolveCustomUpstreamUserAgent(info, req); ua != "" {
		req.Header.Set("User-Agent", ua)
		return
	}
	userAgent := resolveDefaultUpstreamUserAgent(info, req)
	if userAgent == "" {
		return
	}
	req.Header.Set("User-Agent", userAgent)
}

func applyManagedUpstreamUserAgent(req *http.Request, info *common.RelayInfo) {
	if req == nil {
		return
	}
	ua := resolveCustomUpstreamUserAgent(info, req)
	if ua == "" {
		return
	}
	req.Header.Set("User-Agent", ua)
}

func resolveHeaderRuleCategory(info *common.RelayInfo, req *http.Request) string {
	if info == nil || req == nil || req.URL == nil {
		return model.ModelCategoryOther
	}
	path := strings.ToLower(strings.TrimSpace(req.URL.Path))
	if strings.Contains(path, "/responses") ||
		info.RelayFormat == types.RelayFormatOpenAIResponses ||
		info.RelayFormat == types.RelayFormatOpenAIResponsesCompaction {
		return "codex"
	}
	switch resolveUserAgentCategory(info, req) {
	case model.ModelCategoryClaude:
		return model.ModelCategoryClaude
	case model.ModelCategoryGemini:
		return model.ModelCategoryGemini
	case model.ModelCategoryGrok:
		return model.ModelCategoryGrok
	case model.ModelCategoryOpenAI:
		return model.ModelCategoryOpenAI
	}
	return model.ModelCategoryOther
}

func applyHeaderRules(req *http.Request, info *common.RelayInfo) {
	if req == nil {
		return
	}
	setting := model.GetHeaderRuleSetting()
	applyHeaderRulesWithSetting(req, info, setting)
}

func applyHeaderRulesWithSetting(req *http.Request, info *common.RelayInfo, setting model.HeaderRuleSetting) {
	if req == nil {
		return
	}
	if !setting.Enabled {
		return
	}
	if info != nil && info.IsChannelTest && !setting.ApplyToChannelTest {
		return
	}
	category := resolveHeaderRuleCategory(info, req)
	for _, group := range setting.Groups {
		if !group.Enabled {
			continue
		}
		if group.Category != model.HeaderRuleCategoryAll && group.Category != category {
			continue
		}
		for _, rule := range group.Rules {
			if !rule.Enabled || strings.TrimSpace(rule.Name) == "" {
				continue
			}
			applyOneHeaderRule(req.Header, rule)
		}
	}
}

func applyOneHeaderRule(headers http.Header, rule model.HeaderRule) {
	name := http.CanonicalHeaderKey(strings.TrimSpace(rule.Name))
	if name == "" {
		return
	}
	switch rule.Action {
	case model.HeaderActionDelete:
		headers.Del(name)
	case model.HeaderActionSetFixed:
		headers.Set(name, rule.Value)
	case model.HeaderActionReplace:
		if strings.TrimSpace(headers.Get(name)) != "" {
			headers.Set(name, rule.Value)
		}
	case model.HeaderActionSetIfAbsent:
		if strings.TrimSpace(headers.Get(name)) == "" {
			headers.Set(name, rule.Value)
		}
	case model.HeaderActionKeep:
		// no-op
	}
}

const clientHeaderPlaceholderPrefix = "{client_header:"

const (
	headerPassthroughAllKey        = "*"
	headerPassthroughRegexPrefix   = "re:"
	headerPassthroughRegexPrefixV2 = "regex:"
)

var passthroughSkipHeaderNamesLower = map[string]struct{}{
	// RFC 7230 hop-by-hop headers.
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},

	"cookie": {},

	// Additional headers that should not be forwarded by name-matching passthrough rules.
	"host":            {},
	"content-length":  {},
	"accept-encoding": {},

	// Do not passthrough credentials by wildcard/regex.
	"authorization":  {},
	"x-api-key":      {},
	"x-goog-api-key": {},

	// WebSocket handshake headers are generated by the client/dialer.
	"sec-websocket-key":        {},
	"sec-websocket-version":    {},
	"sec-websocket-extensions": {},
}

var headerPassthroughRegexCache sync.Map // map[string]*regexp.Regexp

func getHeaderPassthroughRegex(pattern string) (*regexp.Regexp, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil, errors.New("empty regex pattern")
	}
	if v, ok := headerPassthroughRegexCache.Load(pattern); ok {
		if re, ok := v.(*regexp.Regexp); ok {
			return re, nil
		}
		headerPassthroughRegexCache.Delete(pattern)
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	actual, _ := headerPassthroughRegexCache.LoadOrStore(pattern, compiled)
	if re, ok := actual.(*regexp.Regexp); ok {
		return re, nil
	}
	return compiled, nil
}

func IsHeaderPassthroughRuleKey(key string) bool {
	return isHeaderPassthroughRuleKey(key)
}
func isHeaderPassthroughRuleKey(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	if key == headerPassthroughAllKey {
		return true
	}
	lower := strings.ToLower(key)
	return strings.HasPrefix(lower, headerPassthroughRegexPrefix) || strings.HasPrefix(lower, headerPassthroughRegexPrefixV2)
}

func shouldSkipPassthroughHeader(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	lower := strings.ToLower(name)
	if _, ok := passthroughSkipHeaderNamesLower[lower]; ok {
		return true
	}
	return false
}

func applyHeaderOverridePlaceholders(template string, c *gin.Context, apiKey string) (string, bool, error) {
	trimmed := strings.TrimSpace(template)
	if strings.HasPrefix(trimmed, clientHeaderPlaceholderPrefix) {
		afterPrefix := trimmed[len(clientHeaderPlaceholderPrefix):]
		end := strings.Index(afterPrefix, "}")
		if end < 0 || end != len(afterPrefix)-1 {
			return "", false, fmt.Errorf("client_header placeholder must be the full value: %q", template)
		}

		name := strings.TrimSpace(afterPrefix[:end])
		if name == "" {
			return "", false, fmt.Errorf("client_header placeholder name is empty: %q", template)
		}
		if c == nil || c.Request == nil {
			return "", false, fmt.Errorf("missing request context for client_header placeholder")
		}
		clientHeaderValue := c.Request.Header.Get(name)
		if strings.TrimSpace(clientHeaderValue) == "" {
			return "", false, nil
		}
		// Do not interpolate {api_key} inside client-supplied content.
		return clientHeaderValue, true, nil
	}

	if strings.Contains(template, "{api_key}") {
		template = strings.ReplaceAll(template, "{api_key}", apiKey)
	}
	if strings.TrimSpace(template) == "" {
		return "", false, nil
	}
	return template, true, nil
}

// processHeaderOverride applies channel header overrides, with placeholder substitution.
// Supported placeholders:
//   - {api_key}: resolved to the channel API key
//   - {client_header:<name>}: resolved to the incoming request header value
//
// Header passthrough rules (keys only; values are ignored):
//   - "*": passthrough all incoming headers by name (excluding unsafe headers)
//   - "re:<regex>" / "regex:<regex>": passthrough headers whose names match the regex (Go regexp)
//
// Passthrough rules are applied first, then normal overrides are applied, so explicit overrides win.
func processHeaderOverride(info *common.RelayInfo, c *gin.Context) (map[string]string, error) {
	headerOverride := make(map[string]string)
	if info == nil {
		return headerOverride, nil
	}

	headerOverrideSource := common.GetEffectiveHeaderOverride(info)
	useClientHeaders := !info.IsChannelTest || info.ChannelTestSyntheticHeaders

	passAll := false
	var passthroughRegex []*regexp.Regexp
	if useClientHeaders {
		for k := range headerOverrideSource {
			key := strings.TrimSpace(strings.ToLower(k))
			if key == "" {
				continue
			}
			if key == headerPassthroughAllKey {
				passAll = true
				continue
			}

			var pattern string
			switch {
			case strings.HasPrefix(key, headerPassthroughRegexPrefix):
				pattern = strings.TrimSpace(key[len(headerPassthroughRegexPrefix):])
			case strings.HasPrefix(key, headerPassthroughRegexPrefixV2):
				pattern = strings.TrimSpace(key[len(headerPassthroughRegexPrefixV2):])
			default:
				continue
			}

			if pattern == "" {
				return nil, types.NewError(fmt.Errorf("header passthrough regex pattern is empty: %q", k), types.ErrorCodeChannelHeaderOverrideInvalid)
			}
			compiled, err := getHeaderPassthroughRegex(pattern)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeChannelHeaderOverrideInvalid)
			}
			passthroughRegex = append(passthroughRegex, compiled)
		}
	}

	if passAll || len(passthroughRegex) > 0 {
		if c == nil || c.Request == nil {
			return nil, types.NewError(fmt.Errorf("missing request context for header passthrough"), types.ErrorCodeChannelHeaderOverrideInvalid)
		}
		for name := range c.Request.Header {
			if shouldSkipPassthroughHeader(name) {
				continue
			}
			if !passAll {
				matched := false
				for _, re := range passthroughRegex {
					if re.MatchString(name) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			value := strings.TrimSpace(c.Request.Header.Get(name))
			if value == "" {
				continue
			}
			headerOverride[strings.ToLower(strings.TrimSpace(name))] = value
		}
	}

	for k, v := range headerOverrideSource {
		if isHeaderPassthroughRuleKey(k) {
			continue
		}
		key := strings.TrimSpace(strings.ToLower(k))
		if key == "" {
			continue
		}

		str, ok := v.(string)
		if !ok {
			return nil, types.NewError(nil, types.ErrorCodeChannelHeaderOverrideInvalid)
		}
		if !useClientHeaders && strings.HasPrefix(strings.TrimSpace(str), clientHeaderPlaceholderPrefix) {
			continue
		}

		value, include, err := applyHeaderOverridePlaceholders(str, c, info.ApiKey)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeChannelHeaderOverrideInvalid)
		}
		if !include {
			continue
		}

		headerOverride[key] = value
	}
	return headerOverride, nil
}

func ResolveHeaderOverride(info *common.RelayInfo, c *gin.Context) (map[string]string, error) {
	return processHeaderOverride(info, c)
}

func applyHeaderOverrideToRequest(req *http.Request, headerOverride map[string]string) {
	if req == nil {
		return
	}
	for key, value := range headerOverride {
		req.Header.Set(key, value)
		// set Host in req
		if strings.EqualFold(key, "Host") {
			req.Host = value
		}
	}
}

func applyHeaderPatchToRequest(req *http.Request, headerPatch http.Header) {
	if req == nil || len(headerPatch) == 0 {
		return
	}
	for key, values := range headerPatch {
		if len(values) == 0 {
			continue
		}
		req.Header.Del(key)
		for _, value := range values {
			req.Header.Add(key, value)
		}
		if strings.EqualFold(key, "Host") && values[0] != "" {
			req.Host = values[0]
		}
	}
}

func shouldForceCodexIdentity(info *common.RelayInfo, upstreamURL string) bool {
	if info == nil {
		return false
	}
	if info.ChannelMeta == nil {
		return false
	}
	if info.ChannelSetting.RequiresCodexIdentity != nil {
		return *info.ChannelSetting.RequiresCodexIdentity
	}
	path := strings.ToLower(strings.TrimSpace(info.RequestURLPath))
	if upstreamURL != "" {
		if parsed, err := url.Parse(upstreamURL); err == nil {
			path = strings.ToLower(strings.TrimSpace(parsed.Path))
		}
	}
	if strings.Contains(path, "/v1/messages") ||
		strings.Contains(path, "/anthropic/v1/messages") ||
		info.GetFinalRequestRelayFormat() == types.RelayFormatClaude ||
		(info.RelayFormat == types.RelayFormatClaude && !info.ProtocolNormalized) {
		return false
	}
	switch info.GetFinalRequestRelayFormat() {
	case types.RelayFormatOpenAI,
		types.RelayFormatOpenAIResponses,
		types.RelayFormatOpenAIResponsesCompaction:
		return true
	default:
	}
	return strings.Contains(path, "/v1/responses") ||
		strings.Contains(path, "/v1/chat/completions") ||
		strings.Contains(path, "/v1/completions") ||
		strings.Contains(path, "/backend-api/codex/responses")
}

func DoApiRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	logger.LogDebug(c, "upstream endpoint: %s", rootcommon.SafeLogURL(fullRequestURL))
	if info.Failover != nil && len(info.Failover.AttemptRecords) > 0 {
		record := &info.Failover.AttemptRecords[len(info.Failover.AttemptRecords)-1]
		record.ClientEndpoint = c.Request.URL.Path
		record.RouteSource = info.RouteSource
		if parsed, parseErr := url.Parse(fullRequestURL); parseErr == nil {
			record.UpstreamEndpoint = parsed.EscapedPath()
		}
	}

	// 应用客户端标识符注入
	identityPath := c.Request.URL.Path
	if info.ProtocolNormalized {
		if parsed, parseErr := url.Parse(fullRequestURL); parseErr == nil {
			identityPath = parsed.Path
		}
	}
	finalBody, readErr := io.ReadAll(requestBody)
	if readErr != nil {
		return nil, fmt.Errorf("read outbound request: %w", readErr)
	}
	if parsed, parseErr := url.Parse(fullRequestURL); parseErr == nil {
		// Only JSON APIs enter this transport; multipart uses DoFormRequest.
		normalized, finalizeErr := service.FinalizeUpstreamJSON(c, info, parsed.Path, finalBody)
		if finalizeErr != nil {
			return nil, finalizeErr
		}
		finalBody = normalized
	}
	if observer := info.ChannelTestObserver; info.IsChannelTest && observer != nil && observer.OnRequest != nil {
		observer.OnRequest(finalBody)
	}
	profile, profileErr := service.ResolveAttemptClientProfile(c, info, identityPath, finalBody, shouldForceCodexIdentity(info, fullRequestURL))
	if profileErr != nil {
		return nil, fmt.Errorf("resolve channel client identity: %w", profileErr)
	}
	if err := service.ValidateAccountRequestHistory(c, profile, finalBody); err != nil {
		return nil, err
	}
	processedBody, identityHeaders, identityErr := service.ApplyClientIdentityToRequestBytesWithOptions(
		identityPath,
		c.Request.Header,
		finalBody,
		service.ClientIdentityOptions{
			ForceCodexIdentity: shouldForceCodexIdentity(info, fullRequestURL),
			Profile:            profile,
		},
	)
	if identityErr != nil {
		if profile != nil && service.ScopedIdentityMode(profile.Mode) {
			return nil, identityErr
		}
		logger.LogError(c, fmt.Sprintf("client identity injection failed: %s", identityErr.Error()))
	} else {
		finalBody = processedBody
	}
	// Identity and final normalization may both alter bytes. Transparent HTTP
	// retries must replay exactly the body sent on the first attempt.
	body, size, getBody, closer, bodyErr := common.NewOutboundJSONBody(finalBody)
	if bodyErr != nil {
		return nil, bodyErr
	}
	defer closer.Close()
	requestBody = body
	info.UpstreamRequestBodySize = size
	info.UpstreamRequestGetBody = getBody
	info.RecordUpstreamJSONModel(finalBody)

	req, err := http.NewRequest(c.Request.Method, fullRequestURL, requestBody)
	if err != nil {
		return nil, fmt.Errorf("new request failed: %w", err)
	}
	ApplyUpstreamBodyMetadata(req, info)
	headers := req.Header
	err = a.SetupRequestHeader(c, &headers, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	if c.GetBool("responses_upstream_stream") {
		headers.Set("Accept", "text/event-stream")
	}
	applyDefaultUpstreamUserAgent(req, info)
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	headerOverride, err := processHeaderOverride(info, c)
	if err != nil {
		return nil, err
	}
	applyHeaderOverrideToRequest(req, headerOverride)
	applyManagedUpstreamUserAgent(req, info)
	applyHeaderPatchToRequest(req, identityHeaders)
	applyHeaderRules(req, info)
	// The selected profile owns identity fields. Later generic header rules must
	// not make the headers disagree with the body or reuse a different session.
	if profile != nil && service.ScopedIdentityMode(profile.Mode) {
		if err := service.EnforceAttemptIdentityHeaders(req.Header, profile); err != nil {
			return nil, err
		}
	}
	resp, err := doRequest(c, req, info)
	if err != nil {
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	return resp, nil
}

func DoFormRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	logger.LogDebug(c, "upstream endpoint: %s", rootcommon.SafeLogURL(fullRequestURL))
	req, err := http.NewRequest(c.Request.Method, fullRequestURL, requestBody)
	if err != nil {
		return nil, fmt.Errorf("new request failed: %w", err)
	}
	ApplyUpstreamBodyMetadata(req, info)
	// set form data
	req.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
	headers := req.Header
	err = a.SetupRequestHeader(c, &headers, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	applyDefaultUpstreamUserAgent(req, info)
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	headerOverride, err := processHeaderOverride(info, c)
	if err != nil {
		return nil, err
	}
	applyHeaderOverrideToRequest(req, headerOverride)
	applyManagedUpstreamUserAgent(req, info)
	applyHeaderRules(req, info)
	resp, err := doRequest(c, req, info)
	if err != nil {
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	return resp, nil
}

func DoWssRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*websocket.Conn, error) {
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	targetHeader := http.Header{}
	err = a.SetupRequestHeader(c, &targetHeader, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	applyDefaultUpstreamUserAgent(&http.Request{Header: targetHeader, URL: mustParseURL(fullRequestURL)}, info)
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	headerOverride, err := processHeaderOverride(info, c)
	if err != nil {
		return nil, err
	}
	for key, value := range headerOverride {
		targetHeader.Set(key, value)
	}
	applyManagedUpstreamUserAgent(&http.Request{Header: targetHeader, URL: mustParseURL(fullRequestURL)}, info)
	targetHeader.Set("Content-Type", c.Request.Header.Get("Content-Type"))
	applyHeaderRules(&http.Request{Header: targetHeader, URL: mustParseURL(fullRequestURL)}, info)
	dialer, err := service.NewWebSocketDialerWithChannelSettings(info.ChannelSetting)
	if err != nil {
		return nil, fmt.Errorf("new websocket dialer failed: %w", err)
	}
	targetConn, _, err := dialer.DialContext(c.Request.Context(), fullRequestURL, targetHeader)
	if err != nil {
		return nil, fmt.Errorf("dial failed to %s: %w", fullRequestURL, err)
	}
	// send request body
	//all, err := io.ReadAll(requestBody)
	//err = service.WssString(c, targetConn, string(all))
	return targetConn, nil
}

func mustParseURL(rawURL string) *url.URL {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return &url.URL{}
	}
	return parsed
}

func startPingKeepAlive(c *gin.Context, pingInterval time.Duration) (context.CancelFunc, <-chan struct{}) {
	pingerCtx, stopPinger := context.WithCancel(context.Background())
	done := make(chan struct{})

	gopool.Go(func() {
		defer close(done)
		defer func() {
			// 增加panic恢复处理
			if r := recover(); r != nil {
				logger.LogDebug(c, "SSE ping goroutine panic recovered: %v", r)
			}
			logger.LogDebug(c, "SSE ping goroutine stopped")
		}()

		if pingInterval <= 0 {
			pingInterval = helper.DefaultPingInterval
		}

		ticker := time.NewTicker(pingInterval)
		// 确保在任何情况下都清理ticker
		defer func() {
			ticker.Stop()
			logger.LogDebug(c, "SSE ping ticker stopped")
		}()

		var pingMutex sync.Mutex
		logger.LogDebug(c, "SSE ping goroutine started")

		// 增加超时控制，防止goroutine长时间运行
		maxPingDuration := 120 * time.Minute // 最大ping持续时间
		pingTimeout := time.NewTimer(maxPingDuration)
		defer pingTimeout.Stop()

		for {
			select {
			// 发送 ping 数据
			case <-ticker.C:
				if err := sendPingData(c, &pingMutex); err != nil {
					logger.LogDebug(c, "SSE ping error, stopping goroutine: %s", err.Error())
					return
				}
			// 收到退出信号
			case <-pingerCtx.Done():
				return
			// request 结束
			case <-c.Request.Context().Done():
				return
			// 超时保护，防止goroutine无限运行
			case <-pingTimeout.C:
				logger.LogDebug(c, "SSE ping goroutine timeout, stopping")
				return
			}
		}
	})

	return stopPinger, done
}

func sendPingData(c *gin.Context, mutex *sync.Mutex) error {
	mutex.Lock()
	defer mutex.Unlock()
	helper.ExtendWriteDeadline(c)
	err := helper.PingData(c)
	if err != nil {
		logger.LogError(c, "SSE ping error: "+err.Error())
		return err
	}
	logger.LogDebug(c, "SSE ping data sent")
	return nil
}

func DoRequest(c *gin.Context, req *http.Request, info *common.RelayInfo) (*http.Response, error) {
	return doRequest(c, req, info)
}
func doRequest(c *gin.Context, req *http.Request, info *common.RelayInfo) (*http.Response, error) {
	options := service.HTTPClientOptionsFromChannelSettings(info.ChannelSetting)
	options.LongStream = info.IsStream || c.GetBool("responses_upstream_stream")
	client, err := service.GetHttpClientWithOptions(options)
	if err != nil {
		return nil, fmt.Errorf("new http client failed: %w", err)
	}

	var stopPinger context.CancelFunc
	var pingerDone <-chan struct{}
	if info.IsStream {
		helper.SetEventStreamHeaders(c)
		// 处理流式请求的 ping 保活
		generalSettings := operation_setting.GetGeneralSetting()
		if generalSettings.PingIntervalEnabled && !info.DisablePing {
			pingInterval := time.Duration(generalSettings.PingIntervalSeconds) * time.Second
			stopPinger, pingerDone = startPingKeepAlive(c, pingInterval)
			// 使用defer确保在任何情况下都能停止ping goroutine
			defer func() {
				if stopPinger != nil {
					stopPinger()
					<-pingerDone
					logger.LogDebug(c, "SSE ping goroutine stopped by defer")
				}
			}()
		}
	}

	if c != nil && c.Request != nil {
		req = req.WithContext(c.Request.Context())
	}
	var cancel context.CancelFunc
	var resp *http.Response
	execution := common.GetResponsesWSExecution(req.Context())
	if execution != nil && execution.Transport != nil && info.ChannelSetting.ResponsesWebSocket && info.IsStream && !info.IsChannelTest &&
		info.GetFinalRequestRelayFormat() == types.RelayFormatOpenAIResponses {
		if service.UsesAccountIdentity(info) {
			info.UpstreamQuotaObservationAt, err = model.DatabaseMillis(req.Context())
			if err != nil {
				return nil, err
			}
		}
		resp, err = execution.Transport.RoundTrip(req, info, execution)
	} else {
		// HTTP attempts own cancellation; WebSocket turns manage their own close
		// order so a completed turn can return its connection to the session.
		var ctx context.Context
		ctx, cancel = context.WithCancel(req.Context())
		req = req.WithContext(ctx)
		if service.UsesAccountIdentity(info) {
			info.UpstreamQuotaObservationAt, err = model.DatabaseMillis(req.Context())
			if err != nil {
				cancel()
				return nil, err
			}
		}
		resp, err = client.Do(req)
	}
	if err != nil {
		if cancel != nil {
			cancel()
		}
		logger.LogError(c, "do request failed: "+rootcommon.RedactErrorCredentials(err.Error(), info.ApiKey))
		msg := "upstream error: do request failed"
		if service.IsTLSVerificationRawError(err) {
			msg = upstreamTLSCompatibilityHint(msg)
		}
		return nil, types.NewError(fmt.Errorf("%s: %w", msg, err), types.ErrorCodeDoRequestFailed)
	}
	if resp == nil {
		if cancel != nil {
			cancel()
		}
		return nil, errors.New("resp is nil")
	}
	if cancel != nil {
		if resp.Body == nil {
			cancel()
		} else {
			resp.Body = rootcommon.NewCancelOnCloseBody(resp.Body, cancel)
		}
	}
	if observer := info.ChannelTestObserver; info.IsChannelTest && observer != nil && observer.OnResponse != nil {
		observer.OnResponse(resp)
	}

	service.CaptureUpstreamRequestID(c, resp.Header)
	service.ObserveUpstreamQuotaHeaders(c.Request.Context(), info, resp.Header)
	service.ObserveConversationAffinityHeaders(info, resp.Header)

	if req.Body != nil {
		_ = req.Body.Close()
	}
	if c.Request.Body != nil {
		_ = c.Request.Body.Close()
	}
	return resp, nil
}

func upstreamTLSCompatibilityHint(prefix string) string {
	return prefix + "；如果上游是自签证书、过期证书、不受信证书或 IP:443，可在渠道设置中开启“跳过上游 TLS 证书校验”。"
}

func DoTaskApiRequest(a TaskAdaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	fullRequestURL, err := a.BuildRequestURL(info)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(c.Request.Method, fullRequestURL, requestBody)
	if err != nil {
		return nil, fmt.Errorf("new request failed: %w", err)
	}
	ApplyUpstreamBodyMetadata(req, info)

	err = a.BuildRequestHeader(c, req, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	resp, err := doRequest(c, req, info)
	if err != nil {
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	return resp, nil
}
