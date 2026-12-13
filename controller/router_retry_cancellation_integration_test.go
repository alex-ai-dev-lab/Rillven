package controller

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Installed after the first non-streaming upstream call has returned. The
// retry loop checks Err first; cancel when the backoff subscribes to Done.
type cancelOnRetryWait struct {
	context.Context
	cancel context.CancelFunc
}

func (ctx cancelOnRetryWait) Done() <-chan struct{} {
	ctx.cancel()
	return ctx.Context.Done()
}

func TestRelayRetryWaitCancellation(t *testing.T) {
	for i, tc := range []struct {
		name      string
		interrupt bool
	}{
		{"canceled_during_backoff", true},
		{"connected_client_reaches_next_channel", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ROUTER_RETRY_BACKOFF_ENABLED", "true")
			t.Setenv("ROUTER_RETRY_BACKOFF_BASE_MS", "10")
			t.Setenv("ROUTER_RETRY_BACKOFF_MAX_MS", "15")
			t.Setenv("ROUTER_COOLDOWN_ENABLED", "false")
			db := setupEmptyStreamRecoveryDB(t)
			seedRecoveryPrincipal(t, db)
			firstID := 72030 + 2*i
			var hits [2]atomic.Int32
			for n := range hits {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits[n].Add(1)
					if n == 0 {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusTooManyRequests)
						_, _ = io.WriteString(w, `{"error":{"type":"rate_limit_error","message":"busy"}}`)
						return
					}
					managedSuccess(w, "resp_retry", "winner", false)
				}))
				t.Cleanup(server.Close)
				ch := recoveryIntegrationChannel(firstID+n, "retry-wait", server.URL, int64(100-n), failoverTestModel)
				t.Cleanup(func() { service.ClearChannelConsecutiveFailure(ch.Id, failoverTestModel) })
				require.NoError(t, db.Create(ch).Error)
				require.NoError(t, ch.AddAbilities(nil))
			}
			model.InitChannelCache()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			selectChannel, dispatch := relaySelectChannel, relayDispatchUpstream
			t.Cleanup(func() { relaySelectChannel, relayDispatchUpstream = selectChannel, dispatch })
			var selections, dispatches int
			var info *relaycommon.RelayInfo
			relaySelectChannel = func(c *gin.Context, ri *relaycommon.RelayInfo, p *service.RetryParam) (*model.Channel, *types.NewAPIError) {
				selections++
				return selectChannel(c, ri, p)
			}
			relayDispatchUpstream = func(c *gin.Context, ri *relaycommon.RelayInfo, f types.RelayFormat, ws *websocket.Conn) *types.NewAPIError {
				dispatches++
				err := dispatch(c, ri, f, ws)
				if dispatches == 1 {
					require.NotNil(t, err)
					require.Equal(t, http.StatusTooManyRequests, err.StatusCode)
					info = ri
					if tc.interrupt {
						c.Request = c.Request.WithContext(cancelOnRetryWait{c.Request.Context(), cancel})
					}
				}
				return err
			}

			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"recovery-integration-model","input":"hi","stream":false}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			managedIntegrationRouter().ServeHTTP(w, req)
			perfmetrics.WaitForPendingSamples()
			require.NotNil(t, info)
			require.Equal(t, 1, info.RetryIndex)
			require.EqualValues(t, 1, hits[0].Load())
			var ledger model.BillingLedger
			require.NoError(t, db.Where("request_id = ?", info.RequestId).First(&ledger).Error)
			if !tc.interrupt {
				require.NoError(t, ctx.Err())
				require.Equal(t, 2, selections)
				require.Equal(t, 2, dispatches)
				require.EqualValues(t, 1, hits[1].Load())
				require.Equal(t, http.StatusOK, w.Code)
				require.Contains(t, w.Body.String(), "winner")
				require.Equal(t, model.BillingLedgerStateSettled, ledger.State)
				return
			}

			require.ErrorIs(t, ctx.Err(), context.Canceled)
			// A canceled transport alone prevents an HTTP hit, not a spurious
			// selection, switch or attempt record for the second channel.
			require.Equal(t, 1, selections)
			require.Equal(t, 1, dispatches)
			require.Zero(t, hits[1].Load())
			require.Empty(t, w.Body.String())
			require.Zero(t, info.Failover.SwitchCount)
			require.Len(t, info.Failover.AttemptRecords, 1)
			require.Equal(t, firstID, info.Failover.AttemptRecords[0].ChannelID)
			require.Equal(t, http.StatusTooManyRequests, info.Failover.AttemptRecords[0].StatusCode)
			require.Equal(t, model.BillingLedgerStateRefunded, ledger.State)
			var entry model.Log
			require.NoError(t, db.Where("request_id = ?", info.RequestId).First(&entry).Error)
			require.Equal(t, firstID, entry.ChannelId)
			admin := gjson.Get(entry.Other, "admin_info")
			require.EqualValues(t, 499, admin.Get("status_code").Int())
			require.EqualValues(t, 1, admin.Get("attempts.#").Int())
			require.EqualValues(t, 1, admin.Get("use_channel.#").Int())
			require.Equal(t, strconv.Itoa(firstID), admin.Get("use_channel.0").String())
		})
	}
}
