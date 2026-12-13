package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelMetadataFiltersAndStableSort(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	model.InvalidatePricingCache()
	t.Cleanup(model.InvalidatePricingCache)
	require.NoError(t, db.Create(&model.Vendor{Id: 7, Name: "North"}).Error)
	for i, name := range []string{"delta", "alpha", "gamma", "beta"} {
		id := i + 1
		row := model.Model{Id: id, ModelName: name, VendorID: 7, Status: i / 2, SyncOfficial: i % 2, Description: "match"}
		require.NoError(t, row.Insert())
		require.NoError(t, db.Model(&model.Model{}).Where("id = ?", id).Updates(map[string]any{"created_time": int64(100 + i%2), "updated_time": int64(200 + i/2)}).Error)
	}
	r := gin.New()
	r.GET("/list", GetAllModelsMeta)
	r.GET("/search", SearchModelsMeta)
	check := func(path string, total int, ids ...int) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, w.Code)
		var got struct {
			Success bool `json:"success"`
			Data    struct {
				Total int           `json:"total"`
				Items []model.Model `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &got))
		require.True(t, got.Success)
		require.Equal(t, total, got.Data.Total, path)
		var actual []int
		for _, row := range got.Data.Items {
			actual = append(actual, row.Id)
		}
		require.Equal(t, ids, actual, path)
	}
	for i, st := range []string{"disabled", "enabled"} {
		for j, sy := range []string{"no", "yes"} {
			check("/search?keyword=match&vendor=North&status="+st+"&sync_official="+sy, 1, i*2+j+1)
			check(fmt.Sprintf("/search?status=%d&sync_official=%d", i, j), 1, i*2+j+1)
		}
	}
	check("/search?keyword=delta&status=enabled", 0)
	check("/search?sync_official=no&vendor=7&p=2&page_size=1", 2, 1)
	check("/search?status=all&sync_official=all", 4, 4, 3, 2, 1)
	check("/search?keyword=match&vendor=8", 0)
	for _, route := range []string{"/list?", "/search?keyword=match&"} {
		check(route, 4, 4, 3, 2, 1)
		check(route+"sort_by=id&sort_order=asc", 4, 1, 2, 3, 4)
		check(route+"sort_by=model_name&sort_order=desc", 4, 3, 1, 4, 2)
		check(route+"sort_by=created_time&sort_order=asc&page_size=2&p=1", 4, 3, 1)
		check(route+"sort_by=created_time&sort_order=asc&page_size=2&p=2", 4, 4, 2)
		check(route+"sort_by=updated_time&sort_order=asc", 4, 2, 1, 4, 3)
		check(route+"sort_by=vendor&sort_order=asc", 4, 4, 3, 2, 1)
		check(route+"sort_by=model_name&sort_order=unspecified", 4, 4, 3, 2, 1)
	}
}
