package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestChannelTestSharesRelayPreparation(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, path string
		format               types.RelayFormat
		stream               bool
	}{
		{"chat bridge", "openai", "/v1/chat/completions", types.RelayFormatOpenAI, true},
		{"native responses", "openai-response", "/v1/responses", types.RelayFormatOpenAIResponses, false},
		{"messages bridge", "anthropic", "/v1/messages", types.RelayFormatClaude, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupEmptyStreamRecoveryDB(t)
			seedRecoveryPrincipal(t, db)
			require.NoError(t, db.AutoMigrate(&model.ChannelTestPrompt{}))
			oldDefaults := operation_setting.ModelEndpointDefaults2JsonString()
			oldTest := operation_setting.ChannelTestSetting2JsonString()
			t.Cleanup(func() {
				require.NoError(t, operation_setting.UpdateModelEndpointDefaultsByJsonString(oldDefaults))
				require.NoError(t, operation_setting.UpdateChannelTestSettingByJsonString(oldTest))
			})
			require.NoError(t, operation_setting.UpdateModelEndpointDefaultsByJsonString(fmt.Sprintf(`{"enabled":true,"normalize_text_endpoints":true,"entries":[{"match_type":"exact","pattern":%q,"channel_type":1,"default_endpoint":"openai-response"}]}`, failoverTestModel)))
			require.NoError(t, operation_setting.UpdateChannelTestSettingByJsonString(`{"prompt":"synthetic request"}`))
			common.OptionMapRWMutex.Lock()
			common.OptionMap["client_identity_setting"] = `{"enabled":true,"codex":{"enabled":true,"mode":"force_global","installation_id":"synthetic-test-installation"}}`
			common.OptionMapRWMutex.Unlock()

			type outbound struct{ path, body, marker string }
			var mu sync.Mutex
			var outboundRequests []outbound
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				outboundRequests = append(outboundRequests, outbound{r.URL.Path, string(body), r.Header.Get("X-Test-Configured")})
				mu.Unlock()
				writeBridgeFixture(t, w, "openai-response", true, 2)
			}))
			t.Cleanup(upstream.Close)
			channel := recoveryIntegrationChannel(8330, tc.name, upstream.URL, 1, failoverTestModel)
			channel.ModelMapping = common.GetPointer(fmt.Sprintf(`{%q:"synthetic-wire-model"}`, failoverTestModel))
			channel.HeaderOverride = common.GetPointer(`{"X-Test-Configured":"configured"}`)
			channel.SetSetting(dto.ChannelSettings{
				ResponsesRequestProfile: "codex", RequiresCodexIdentity: common.GetPointer(true),
				AntiPoisonEnabled: common.GetPointer(false), SystemPrompt: "configured system prompt",
				UpstreamParamOverride: map[string]any{"instructions": "final instructions"},
			})
			require.NoError(t, db.Create(channel).Error)
			require.NoError(t, channel.AddAbilities(nil))
			model.InitChannelCache()

			probe := testChannelAttempt(context.Background(), channel, 1, failoverTestModel, tc.endpoint, &tc.stream, nil)
			require.NoError(t, probe.localErr)
			require.Equal(t, http.StatusOK, probe.httpStatus)
			require.Contains(t, probe.responseBody, "All tools completed.")
			require.NotContains(t, probe.requestBody, "synthetic-test-installation")
			var user model.User
			require.NoError(t, db.First(&user, 1).Error)
			require.Equal(t, 1_000_000, user.Quota)
			var ledgerRows int64
			require.NoError(t, db.Model(&model.BillingLedger{}).Count(&ledgerRows).Error)
			require.Zero(t, ledgerRows)

			router, _, _ := recoveryIntegrationRouter("channel-probe-parity")
			if tc.format != types.RelayFormatOpenAIResponses {
				router.POST(tc.path, middleware.Distribute(), func(c *gin.Context) { Relay(c, tc.format) })
			}
			inboundBody, err := common.Marshal(buildTestRequest(failoverTestModel, tc.endpoint, tc.stream, "", "synthetic request"))
			require.NoError(t, err)
			inbound := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(inboundBody))
			inbound.Header = buildChannelTestHeaders(tc.endpoint, tc.stream)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, inbound)
			perfmetrics.WaitForPendingSamples()
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), "All tools completed.")

			mu.Lock()
			defer mu.Unlock()
			require.Len(t, outboundRequests, 2)
			tested, normal := outboundRequests[0], outboundRequests[1]
			require.Equal(t, "/v1/responses", tested.path)
			require.Equal(t, normal.path, tested.path)
			require.Equal(t, "configured", tested.marker)
			require.Equal(t, normal.marker, tested.marker)
			if tc.format == types.RelayFormatOpenAIResponses {
				require.JSONEq(t, normal.body, tested.body)
			} else {
				// Requests without an explicit cache key get one for their own session.
				normalKey := gjson.Get(normal.body, "prompt_cache_key").String()
				testKey := gjson.Get(tested.body, "prompt_cache_key").String()
				require.Len(t, normalKey, 64)
				require.Len(t, testKey, 64)
				require.NotEqual(t, normalKey, testKey)
				normalBody, err := sjson.Delete(normal.body, "prompt_cache_key")
				require.NoError(t, err)
				testBody, err := sjson.Delete(tested.body, "prompt_cache_key")
				require.NoError(t, err)
				require.JSONEq(t, normalBody, testBody)
			}
			require.Equal(t, "synthetic-wire-model", gjson.Get(tested.body, "model").String())
			require.Equal(t, "final instructions", gjson.Get(tested.body, "instructions").String())
			require.Equal(t, "synthetic-test-installation", gjson.Get(tested.body, "client_metadata.x-codex-installation-id").String())
			require.True(t, gjson.Get(tested.body, "stream").Bool())
			require.GreaterOrEqual(t, probe.totalMs, probe.firstByteMs)
			var billed model.User
			require.NoError(t, db.First(&billed, 1).Error)
			require.Less(t, billed.Quota, user.Quota)
		})
	}
}

func TestInteractiveChannelTestUsesSyntheticClientHeaders(t *testing.T) {
	db := setupEmptyStreamRecoveryDB(t)
	seedRecoveryPrincipal(t, db)
	require.NoError(t, db.AutoMigrate(&model.ChannelTestPrompt{}))
	capturedHeaders := make(chan http.Header, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedHeaders <- r.Header.Clone()
		writeBridgeFixture(t, w, "anthropic", true, 2)
	}))
	t.Cleanup(upstream.Close)

	channel := recoveryIntegrationChannel(8332, "synthetic header fixture", upstream.URL, 1, failoverTestModel)
	channel.Type = constant.ChannelTypeAnthropic
	channel.HeaderOverride = common.GetPointer(`{
		"regex:(?i)^(x-app|x-admin-only)$":"",
		"X-Probe-Version":"{client_header:Anthropic-Version}",
		"X-Probe-Admin":"{client_header:X-Admin-Only}",
		"X-Probe-Authorization":"{client_header:Authorization}",
		"X-Probe-Cookie":"{client_header:Cookie}"
	}`)
	channel.SetSetting(dto.ChannelSettings{AntiPoisonEnabled: common.GetPointer(false)})
	require.NoError(t, db.Create(channel).Error)

	engine := gin.New()
	engine.GET("/api/channel/test/:id", func(c *gin.Context) {
		c.Set("id", 1)
		TestChannel(c)
	})
	request := httptest.NewRequest(http.MethodGet, "/api/channel/test/8332?endpoint_type=anthropic&stream=true", nil)
	request.Header.Set("X-Admin-Only", "admin trace")
	request.Header.Set("X-App", "admin app")
	request.Header.Set("Anthropic-Version", "admin version")
	request.Header.Set("Authorization", "Bearer fake-admin-token")
	request.AddCookie(&http.Cookie{Name: "session", Value: "fake-admin-cookie"})
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	require.True(t, gjson.Get(response.Body.String(), "success").Bool(), response.Body.String())
	// The interactive route records the test time asynchronously using the test DB.
	require.Eventually(t, func() bool {
		var stored model.Channel
		return db.First(&stored, channel.Id).Error == nil && stored.TestTime > 0
	}, time.Second, 10*time.Millisecond)
	select {
	case headers := <-capturedHeaders:
		require.Equal(t, "cli", headers.Get("X-App"))
		require.Equal(t, channelTestClaudeVersion, headers.Get("X-Probe-Version"))
		require.Empty(t, headers.Get("X-Admin-Only"))
		require.Empty(t, headers.Get("X-Probe-Admin"))
		require.Empty(t, headers.Get("X-Probe-Authorization"))
		require.Empty(t, headers.Get("X-Probe-Cookie"))
	default:
		t.Fatal("channel test did not send an upstream request")
	}
}

func TestChannelTestStreamOptOutAndAutomaticMode(t *testing.T) {
	db := setupEmptyStreamRecoveryDB(t)
	seedRecoveryPrincipal(t, db)
	require.NoError(t, db.AutoMigrate(&model.ChannelTestPrompt{}))
	old := operation_setting.ChannelTestSetting2JsonString()
	t.Cleanup(func() { require.NoError(t, operation_setting.UpdateChannelTestSettingByJsonString(old)) })
	var mu sync.Mutex
	var requests []bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		stream := gjson.GetBytes(body, "stream").Bool()
		mu.Lock()
		requests = append(requests, stream)
		mu.Unlock()
		writeBridgeFixture(t, w, "openai", stream, 2)
	}))
	t.Cleanup(upstream.Close)
	channel := recoveryIntegrationChannel(8331, "stream choices", upstream.URL, 1, failoverTestModel)
	channel.SetSetting(dto.ChannelSettings{AntiPoisonEnabled: common.GetPointer(false)})
	for _, tc := range []struct {
		mode   string
		stream *bool
		want   bool
	}{
		{"auto", nil, true},
		{"auto", common.GetPointer(false), false},
		{"off", nil, false},
		{"off", common.GetPointer(true), true},
	} {
		require.NoError(t, operation_setting.UpdateChannelTestSettingByJsonString(fmt.Sprintf(`{"stream_mode":%q}`, tc.mode)))
		probe := testChannelAttempt(context.Background(), channel, 1, failoverTestModel, "openai", tc.stream, nil)
		require.NoError(t, probe.localErr)
		mu.Lock()
		got := requests[len(requests)-1]
		mu.Unlock()
		require.Equal(t, tc.want, got)
	}
	require.False(t, shouldUseStreamForChannelTest(channel, failoverTestModel, string(constant.EndpointTypeOpenAIResponseCompact)))
	require.Equal(t, string(constant.EndpointTypeGemini), normalizeChannelTestEndpoint(&model.Channel{Type: constant.ChannelTypeGemini}, "gemini-test", ""))
}
