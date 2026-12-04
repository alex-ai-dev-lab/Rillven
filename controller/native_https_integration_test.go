package controller

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func httpsRelayGateway(t *testing.T, upstreamURL string, channelType int) *gin.Engine {
	t.Helper()
	db := setupEmptyStreamRecoveryDB(t)
	initModelListColumnNames(t)
	model.DB, model.LOG_DB = db, db
	require.NoError(t, i18n.Init())
	require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
	seedRecoveryPrincipal(t, db)
	require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 1).Updates(map[string]any{"key": "httpsintegration", "expired_time": -1}).Error)
	channel := recoveryIntegrationChannel(9701, "https-local-upstream", upstreamURL, 1, failoverTestModel)
	channel.Type = channelType
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	model.InitChannelCache()
	engine := gin.New()
	engine.Use(middleware.BodyStorageCleanup(), middleware.RequestId(), middleware.TokenAuth())
	t.Cleanup(perfmetrics.WaitForPendingSamples)
	return engine
}

func TestHTTPSResponsesSSEFlushAndCancel(t *testing.T) {
	for _, cancelClient := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", cancelClient), func(t *testing.T) {
			next, upstreamDone, relayDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(upstreamDone)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_https\",\"model\":\"recovery-integration-model\"}}\n\n")
				_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"first-https-chunk\"}\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-next:
					_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"second-https-chunk\"}\n\n")
					_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_https\",\"model\":\"recovery-integration-model\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":11,\"output_tokens\":3,\"total_tokens\":14}}}\n\n")
				case <-r.Context().Done():
				}
			}))
			t.Cleanup(upstream.Close)
			engine := httpsRelayGateway(t, upstream.URL, constant.ChannelTypeOpenAI)
			engine.POST("/v1/responses", middleware.Distribute(), func(c *gin.Context) {
				defer close(relayDone)
				Relay(c, types.RelayFormatOpenAIResponses)
			})
			gateway := httptest.NewTLSServer(engine)
			t.Cleanup(gateway.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, gateway.URL+"/v1/responses", strings.NewReader(`{"model":"recovery-integration-model","input":"hello","stream":true}`))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer sk-httpsintegration")
			req.Header.Set("Content-Type", "application/json")
			resp, err := gateway.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.NotEmpty(t, resp.TLS.VerifiedChains)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			scanner := bufio.NewScanner(resp.Body)
			first := false
			for scanner.Scan() {
				if strings.Contains(scanner.Text(), "first-https-chunk") {
					first = true
					break
				}
			}
			require.True(t, first, "first chunk must arrive while upstream is still waiting")
			select {
			case <-upstreamDone:
				t.Fatal("upstream ended before second chunk was released")
			default:
			}
			if cancelClient {
				cancel()
				require.NoError(t, resp.Body.Close())
			} else {
				close(next)
				var rest strings.Builder
				for scanner.Scan() {
					rest.WriteString(scanner.Text())
				}
				require.NoError(t, scanner.Err())
				require.Contains(t, rest.String(), "second-https-chunk")
				require.Contains(t, rest.String(), "response.completed")
			}
			for _, done := range []chan struct{}{upstreamDone, relayDone} {
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("HTTPS request did not terminate")
				}
			}
		})
	}
}

func TestHTTPSRelayProtocolsAndResponsesWebSocket(t *testing.T) {
	for _, tt := range []struct {
		path, protocol, payload string
		format                  types.RelayFormat
		channelType             int
	}{
		{"/v1/chat/completions", "openai", `{"messages":[{"role":"user","content":"hello"}]}`, types.RelayFormatOpenAI, constant.ChannelTypeOpenAI},
		{"/v1/responses", "openai-response", `{"input":"hello"}`, types.RelayFormatOpenAIResponses, constant.ChannelTypeOpenAI},
		{"/v1/messages", "anthropic", `{"messages":[{"role":"user","content":"hello"}],"max_tokens":32}`, types.RelayFormatClaude, constant.ChannelTypeAnthropic},
	} {
		t.Run(tt.protocol, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeBridgeFixture(t, w, tt.protocol, false, 2)
			}))
			t.Cleanup(upstream.Close)
			engine := httpsRelayGateway(t, upstream.URL, tt.channelType)
			engine.POST(tt.path, middleware.Distribute(), func(c *gin.Context) { Relay(c, tt.format) })
			gateway := httptest.NewTLSServer(engine)
			t.Cleanup(gateway.Close)
			payload := `{"model":"recovery-integration-model",` + strings.TrimPrefix(tt.payload, "{")
			req, err := http.NewRequest(http.MethodPost, gateway.URL+tt.path, strings.NewReader(payload))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer sk-httpsintegration")
			req.Header.Set("Content-Type", "application/json")
			client := gateway.Client()
			client.Timeout = 5 * time.Second
			resp, err := client.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
			require.Contains(t, string(body), "All tools completed")
		})
	}
	t.Run("wss", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeBridgeFixture(t, w, "openai-response", true, 2)
		}))
		t.Cleanup(upstream.Close)
		engine := httpsRelayGateway(t, upstream.URL, constant.ChannelTypeOpenAI)
		engine.GET("/v1/responses", ResponsesWebSocket)
		gateway := httptest.NewTLSServer(engine)
		t.Cleanup(gateway.Close)
		dialer := websocket.Dialer{TLSClientConfig: gateway.Client().Transport.(*http.Transport).TLSClientConfig, HandshakeTimeout: 5 * time.Second}
		conn, _, err := dialer.Dial("wss"+strings.TrimPrefix(gateway.URL, "https")+"/v1/responses", http.Header{"Authorization": {"Bearer sk-httpsintegration"}})
		require.NoError(t, err)
		defer conn.Close()
		sendResponsesWSTest(t, conn, map[string]any{"type": "response.create", "model": failoverTestModel, "input": "hello", "store": false})
		events, terminal := readResponsesWSTerminal(t, conn)
		require.Equal(t, "response.completed", terminal.Get("type").String(), fmt.Sprint(events))
		require.Eventually(t, func() bool {
			responsesWSConnections.Lock()
			defer responsesWSConnections.Unlock()
			return responsesWSConnections.total == 1
		}, time.Second, time.Millisecond)
		require.NoError(t, conn.Close())
		require.Eventually(t, func() bool {
			responsesWSConnections.Lock()
			defer responsesWSConnections.Unlock()
			return responsesWSConnections.total == 0
		}, 3*time.Second, 10*time.Millisecond)
	})
}
