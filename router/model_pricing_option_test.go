package router

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelPricingOptionSavesOnlyRequestedModel(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}))
	oldOptions := common.OptionMap
	oldMode, err := common.Marshal(billing_setting.GetBillingModeCopy())
	require.NoError(t, err)
	oldExpr, err := common.Marshal(billing_setting.GetBillingExprCopy())
	require.NoError(t, err)
	oldPricing := map[string]string{
		"ModelPrice":                   ratio_setting.ModelPrice2JSONString(),
		"CacheRatio":                   ratio_setting.CacheRatio2JSONString(),
		"billing_setting.billing_mode": string(oldMode),
		"billing_setting.billing_expr": string(oldExpr),
	}
	t.Cleanup(func() {
		require.NoError(t, model.UpdateOptionsBulk(oldPricing))
		common.OptionMap = oldOptions
	})
	common.OptionMap = map[string]string{
		"ModelPrice": `{"source":1}`,
		"ModelRatio": `{"built-in":5}`,
	}
	require.NoError(t, model.DB.Create(&[]model.Option{
		{Key: "ModelPrice", Value: `{"source":1.00,"other":1.234567890123456789}`},
		{Key: "CacheRatio", Value: `{"source":0.25,"other":0.5}`},
		{Key: "About", Value: "keep"},
	}).Error)
	root := model.User{Username: "pricing-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AffCode: "root"}
	root.SetAccessToken("pricing-root-token")
	admin := model.User{Username: "pricing-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AffCode: "admn"}
	admin.SetAccessToken("pricing-admin-token")
	require.NoError(t, model.DB.Create(&root).Error)
	require.NoError(t, model.DB.Create(&admin).Error)

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("model-pricing-test-session-key"))))
	SetApiRouter(engine)
	put := func(user *model.User, body string, status int) map[string]string {
		t.Helper()
		request := httptest.NewRequest(http.MethodPut, "/api/option/model_pricing", strings.NewReader(body))
		if user != nil {
			request.Header.Set("Authorization", "Bearer "+user.GetAccessToken())
			request.Header.Set("New-Api-User", strconv.Itoa(user.Id))
		}
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		require.Equal(t, status, response.Code, response.Body.String())
		var result struct {
			Success bool              `json:"success"`
			Data    map[string]string `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.Equal(t, status == http.StatusOK, result.Success, response.Body.String())
		return result.Data
	}
	stored := func(key string) string {
		t.Helper()
		var option model.Option
		require.NoError(t, model.DB.Where(map[string]any{"key": key}).First(&option).Error)
		return option.Value
	}

	rename := `{"name":"constructor","original_name":"source","expected":{"ModelPrice":1,"CacheRatio":0.25},"values":{"ModelPrice":0}}`
	put(nil, rename, http.StatusUnauthorized)
	put(&admin, rename, http.StatusForbidden)
	put(&root, `{"name":"built-in","values":{"ModelPrice":0}}`, http.StatusConflict)
	put(&root, `{"name":"other","original_name":"source","values":{"ModelPrice":0}}`, http.StatusConflict)
	put(&root, `{"name":"source","original_name":"source","expected":{"ModelPrice":1},"values":{"ModelPrice":0}}`, http.StatusConflict)
	put(&root, `{"name":"source","original_name":"source","values":{"ModelPrice":-1}}`, http.StatusBadRequest)
	put(&root, `{"name":"source","original_name":"source","values":{"BillingMode":"tiered_expr","BillingExpr":"unknown()"}}`, http.StatusBadRequest)
	require.Equal(t, `{"source":1.00,"other":1.234567890123456789}`, stored("ModelPrice"))
	require.Equal(t, `{"source":0.25,"other":0.5}`, stored("CacheRatio"))

	result := put(&root, rename, http.StatusOK)
	require.Len(t, result, 10)
	require.Equal(t, `{"constructor":0,"other":1.234567890123456789}`, stored("ModelPrice"))
	require.Equal(t, `{"other":0.5}`, stored("CacheRatio"))
	require.Equal(t, `{"built-in":5}`, result["ModelRatio"])
	var count int64
	require.NoError(t, model.DB.Model(&model.Option{}).Count(&count).Error)
	require.EqualValues(t, 3, count, "unmodified maps must not be persisted")
	require.Equal(t, "keep", stored("About"))
	price, found := ratio_setting.GetModelPrice("constructor", false)
	require.True(t, found)
	require.Zero(t, price)
	put(&root, rename, http.StatusConflict)

	result = put(&root, `{"name":"__proto__","original_name":"constructor","expected":{"ModelPrice":0},"values":{"BillingMode":"tiered_expr","BillingExpr":"p + c"}}`, http.StatusOK)
	require.Equal(t, `{"other":1.234567890123456789}`, result["ModelPrice"])
	require.Equal(t, `{"__proto__":"tiered_expr"}`, result["billing_setting.billing_mode"])
	require.Equal(t, `{"__proto__":"p + c"}`, stored("billing_setting.billing_expr"))
	require.Equal(t, "tiered_expr", billing_setting.GetBillingMode("__proto__"))
}
