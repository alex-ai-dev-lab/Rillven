package router

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelSetupPrivilegeBoundary(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Model{}, &model.Option{}))
	require.NoError(t, model.DB.Create(&model.Model{Id: 41, ModelName: "sample"}).Error)
	user := model.User{Username: "fixture", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, model.DB.Create(&user).Error)
	engine := gin.New()
	engine.Use(sessions.Sessions("setup-test", cookie.NewStore([]byte("model-setup-test-only"))))
	engine.Use(func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set("username", user.Username)
		s.Set("id", user.Id)
		s.Set("status", user.Status)
		s.Set("role", common.RoleRootUser)
		c.Next()
	})
	SetApiRouter(engine)
	for _, role := range []int{common.RoleRootUser, common.RoleAdminUser, common.RoleCommonUser} {
		// Only the authoritative DB role changes, not the session.
		require.NoError(t, model.DB.Model(&user).Update("role", role).Error)
		for _, route := range []struct {
			method, path string
			root         bool
			status       int
		}{
			{"GET", "/api/models/setup/preview?model_name=sample", true, 200},
			{"POST", "/api/models/setup", true, 400},
			{"PUT", "/api/models/41/base-pricing", true, 400},
			{"GET", "/api/models/41/configuration", false, 200},
			{"PATCH", "/api/models/41/configuration", false, 400},
		} {
			resp := httptest.NewRecorder()
			req := httptest.NewRequest(route.method, route.path, strings.NewReader("{}"))
			req.Header.Set("New-Api-User", fmt.Sprint(user.Id))
			engine.ServeHTTP(resp, req)
			want := route.status
			if role < common.RoleAdminUser || route.root && role < common.RoleRootUser {
				want = 403
			}
			require.Equal(t, want, resp.Code, "%d %s %s", role, route.path, resp.Body.String())
			if role < common.RoleRootUser {
				require.NotContains(t, resp.Body.String(), `"pricing"`)
			}
		}
	}
}
