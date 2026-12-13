package service

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBillingSessionFixedPriceAudio(t *testing.T) {
	t.Setenv("BILLING_LEDGER_MODE", BillingLedgerModeEnforce)
	t.Setenv("SPEND_LOG_BATCH_ENABLED", "false")
	prices, ratios := ratio_setting.ModelPrice2JSONString(), ratio_setting.ModelRatio2JSONString()
	settings := operation_setting.GetQuotaSetting()
	prechargeFree, export := settings.EnableFreeModelPreConsume, common.IsDataExportEnabled()
	t.Cleanup(func() {
		settings.EnableFreeModelPreConsume = prechargeFree
		common.SetDataExportEnabled(export)
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(ratios))
	})
	settings.EnableFreeModelPreConsume = false
	common.SetDataExportEnabled(false)
	// 0.000497 × 500000 = 248.5：预扣 248，最终按次结算 249，不直接沿用预扣额。
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"paid":0.000497,"free":0}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"paid":1,"free":1,"metered":1}`))

	for _, tc := range []struct {
		name, modelName             string
		realtime, legacy, zeroTotal bool
		perTurn, want               int
	}{
		{name: "audio", modelName: "paid", want: 249},
		{name: "audio-zero-total", modelName: "paid", zeroTotal: true},
		{name: "realtime", modelName: "paid", realtime: true, want: 249},
		{name: "realtime-zero-total", modelName: "paid", realtime: true, zeroTotal: true},
		{name: "realtime-free-without-session", modelName: "free", realtime: true},
		{name: "realtime-metered", modelName: "metered", realtime: true, perTurn: 20, want: 40},
		{name: "realtime-legacy-flag", modelName: "metered", realtime: true, legacy: true, want: 40},
		{name: "realtime-both-flags", modelName: "paid", realtime: true, legacy: true, want: 249},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			const id, funds = 411, 1000
			seedUser(t, id, funds)
			seedToken(t, id, id, "audio-test", funds)
			seedChannel(t, id)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/audio", nil)
			ctx.Set(common.RequestIdKey, tc.name)
			info := &relaycommon.RelayInfo{
				UserId: id, TokenId: id, TokenKey: "audio-test", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: id},
				RequestId: tc.name, OriginModelName: tc.modelName, UsePrice: tc.legacy, StartTime: time.Now(),
				UsingGroup: "default", UserGroup: "default", ForcePreConsume: true,
				UserSetting: dto.UserSetting{BillingPreference: "wallet_only", QuotaWarningThreshold: 1},
			}
			price, err := helper.ModelPriceHelper(ctx, info, 3, (&dto.BaseRequest{}).GetTokenCountMeta())
			require.NoError(t, err)
			require.Equal(t, tc.modelName == "free", price.FreeModel)
			if !price.FreeModel {
				require.Nil(t, PreConsumeBilling(ctx, price.QuotaToPreConsume, info))
			}

			total := 40
			if tc.zeroTotal {
				total = 0
			}
			input := dto.InputTokenDetails{TextTokens: 6}
			output := dto.OutputTokenDetails{AudioTokens: 34}
			if tc.realtime {
				turn := &dto.RealtimeUsage{TotalTokens: 20, InputTokens: 3, OutputTokens: 17,
					InputTokenDetails: dto.InputTokenDetails{TextTokens: 3}, OutputTokenDetails: dto.OutputTokenDetails{AudioTokens: 17}}
				for i := 1; i <= 2; i++ {
					require.NoError(t, PreWssConsumeQuota(ctx, info, turn))
					require.Equal(t, price.QuotaToPreConsume+i*tc.perTurn, getTokenUsedQuota(t, id))
				}
				PostWssConsumeQuota(ctx, info, tc.modelName, &dto.RealtimeUsage{TotalTokens: total, InputTokens: 6, OutputTokens: 34,
					InputTokenDetails: input, OutputTokenDetails: output}, "")
			} else {
				PostAudioConsumeQuota(ctx, info, &dto.Usage{TotalTokens: total, PromptTokens: 6, CompletionTokens: 34,
					PromptTokensDetails: input, CompletionTokenDetails: output}, "")
			}

			require.True(t, info.SettlementStarted)
			require.NoError(t, info.SettlementError)
			require.Equal(t, funds-tc.want, getUserQuota(t, id))
			require.Equal(t, funds-tc.want, getTokenRemainQuota(t, id))
			require.Equal(t, tc.want, getTokenUsedQuota(t, id))
			var spend model.Log
			require.NoError(t, model.LOG_DB.Where("request_id = ? AND type = ?", tc.name, model.LogTypeConsume).First(&spend).Error)
			require.Equal(t, tc.want, spend.Quota)
			if !price.FreeModel {
				var ledger model.BillingLedger
				require.NoError(t, model.DB.Where("request_id = ?", tc.name).First(&ledger).Error)
				require.Equal(t, model.BillingLedgerStateSettled, ledger.State)
				require.EqualValues(t, tc.want, ledger.AppliedQuota)
			}
		})
	}
}
