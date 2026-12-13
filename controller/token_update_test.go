package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUpdateTokenLimitPresence(t *testing.T) {
	original := [3]int{12, 9000, 4}
	for _, tc := range []struct {
		name   string
		fields map[string]any
		want   [3]int
		reject bool
	}{
		{"legacy form", nil, original, false},
		{"null", map[string]any{"rpm_limit": nil, "tpm_limit": nil, "concurrency_limit": nil}, original, false},
		{"clear one", map[string]any{"rpm_limit": 0}, [3]int{0, 9000, 4}, false},
		{"mixed", map[string]any{"rpm_limit": nil, "tpm_limit": 4500, "concurrency_limit": 0}, [3]int{12, 4500, 0}, false},
		{"clear all", map[string]any{"rpm_limit": 0, "tpm_limit": 0, "concurrency_limit": 0}, [3]int{}, false},
		{"set all", map[string]any{"rpm_limit": 2, "tpm_limit": 1500, "concurrency_limit": 1}, [3]int{2, 1500, 1}, false},
		{"reject entire edit", map[string]any{"rpm_limit": 0, "tpm_limit": -1}, original, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTokenControllerTestDB(t)
			token := seedToken(t, db, 1, "before", "synthetic-limit-test")
			require.NoError(t, db.Model(token).Updates(map[string]any{
				"rpm_limit": original[0], "tpm_limit": original[1], "concurrency_limit": original[2],
			}).Error)
			body := map[string]any{"id": token.Id, "name": "after", "expired_time": -1, "remain_quota": 50}
			for key, value := range tc.fields {
				body[key] = value
			}
			c, w := newAuthenticatedContext(t, http.MethodPut, "/api/token/", body, token.UserId)
			UpdateToken(c)
			res := decodeAPIResponse(t, w)
			require.Equal(t, !tc.reject, res.Success)
			require.NotContains(t, w.Body.String(), token.Key)
			current, err := model.GetTokenByIds(token.Id, token.UserId)
			require.NoError(t, err)
			require.Equal(t, tc.want, [3]int{current.RPMLimit, current.TPMLimit, current.ConcurrencyLimit})
			if tc.reject {
				require.Equal(t, "before", current.Name)
				require.Equal(t, 100, current.RemainQuota)
				return
			}
			require.Equal(t, "after", current.Name)
			require.Equal(t, 50, current.RemainQuota)
			require.False(t, current.UnlimitedQuota)
		})
	}
}

func TestUpdateTokenPreservesInterveningChanges(t *testing.T) {
	for _, tc := range []struct {
		name, query, interveningSQL string
		wantName                    string
		wantRemaining, wantUsed     int
	}{
		{"status after usage", "?status_only=true", "UPDATE tokens SET remain_quota=71, used_quota=29, rpm_limit=18 WHERE id=?", "before", 71, 29},
		{"form after disable", "", "UPDATE tokens SET status=2, rpm_limit=18 WHERE id=?", "after", 50, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTokenControllerTestDB(t)
			token := seedToken(t, db, 1, "before", "synthetic-change-test")
			require.NoError(t, db.Model(token).Update("unlimited_quota", false).Error)
			// Deterministically place a second change between the handler's read and write.
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:intervene", func(tx *gorm.DB) {
				change := tx.Session(&gorm.Session{NewDB: true}).Exec(tc.interveningSQL, token.Id)
				require.NoError(t, change.Error)
				require.EqualValues(t, 1, change.RowsAffected)
			}))

			body := map[string]any{"id": token.Id, "name": "after", "expired_time": -1, "remain_quota": 50}
			if tc.query != "" {
				body["status"] = common.TokenStatusDisabled
				body["rpm_limit"] = 0
			}
			c, w := newAuthenticatedContext(t, http.MethodPut, "/api/token/"+tc.query, body, token.UserId)
			UpdateToken(c)
			res := decodeAPIResponse(t, w)
			require.True(t, res.Success)
			require.NotContains(t, w.Body.String(), token.Key)

			current, err := model.GetTokenByIds(token.Id, token.UserId)
			require.NoError(t, err)
			require.Equal(t, common.TokenStatusDisabled, current.Status)
			require.Equal(t, tc.wantName, current.Name)
			require.Equal(t, tc.wantRemaining, current.RemainQuota)
			require.Equal(t, tc.wantUsed, current.UsedQuota)
			require.Equal(t, 18, current.RPMLimit)
			var reply model.Token
			require.NoError(t, common.Unmarshal(res.Data, &reply))
			require.Equal(t, current.GetMaskedKey(), reply.Key)
			require.Equal(t, current.Status, reply.Status)
			require.Equal(t, current.RemainQuota, reply.RemainQuota)
			require.Equal(t, current.UsedQuota, reply.UsedQuota)
			require.Equal(t, current.RPMLimit, reply.RPMLimit)
		})
	}
}

func TestUpdateTokenStatusGuards(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		userID, status, limit int
	}{
		{"different owner", 2, common.TokenStatusDisabled, 0},
		{"negative limit", 1, common.TokenStatusDisabled, -1},
		{"expired", 1, common.TokenStatusExpired, 0},
		{"exhausted", 1, common.TokenStatusExhausted, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTokenControllerTestDB(t)
			token := seedToken(t, db, 1, "before", "synthetic-guard-test")
			require.NoError(t, db.Model(token).Updates(map[string]any{
				"status": tc.status, "expired_time": 1, "remain_quota": 0, "unlimited_quota": false,
			}).Error)
			body := map[string]any{"id": token.Id, "status": common.TokenStatusEnabled, "concurrency_limit": tc.limit}
			c, w := newAuthenticatedContext(t, http.MethodPut, "/api/token/?status_only=true", body, tc.userID)
			UpdateToken(c)
			require.False(t, decodeAPIResponse(t, w).Success)
			require.NotContains(t, w.Body.String(), token.Key)
			current, err := model.GetTokenByIds(token.Id, token.UserId)
			require.NoError(t, err)
			require.Equal(t, tc.status, current.Status)
		})
	}
}

func TestUpdateTokenInvalidatesOnlyCurrentCache(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	token := seedToken(t, db, 1, "before", "synthetic-cache-test")

	srv := miniredis.RunT(t)
	previousDB, previousEnabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = previousDB, previousEnabled
		_ = client.Close()
	})
	cacheKey := "token:" + common.GenerateHMAC(token.Key)
	srv.HSet(cacheKey, "Name", "before")
	srv.HSet("token:unrelated", "Name", "other")

	body := map[string]any{"id": token.Id, "status": common.TokenStatusDisabled}
	c, w := newAuthenticatedContext(t, http.MethodPut, "/api/token/?status_only=true", body, token.UserId)
	UpdateToken(c)
	require.True(t, decodeAPIResponse(t, w).Success)
	require.False(t, srv.Exists(cacheKey))
	require.True(t, srv.Exists("token:unrelated"))
}
