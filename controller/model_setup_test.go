package controller

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupFixture(t *testing.T) *gorm.DB {
	t.Helper()
	oldDB, options := model.DB, common.OptionMap
	oldSQLite, oldPG, oldMy := common.UsingSQLite, common.UsingPostgreSQL, common.UsingMySQL
	common.UsingSQLite, common.UsingPostgreSQL, common.UsingMySQL = true, false, false
	dialector := sqlite.Open("file:" + filepath.Join(t.TempDir(), "test.db") + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(2000)")
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.DB = db
	common.OptionMap = map[string]string{"QuotaPerUnit": "500000"}
	original := []struct {
		json  string
		apply func(string) error
	}{
		{ratio_setting.ModelPrice2JSONString(), ratio_setting.UpdateModelPriceByJSONString},
		{ratio_setting.ModelRatio2JSONString(), ratio_setting.UpdateModelRatioByJSONString},
		{ratio_setting.CompletionRatio2JSONString(), ratio_setting.UpdateCompletionRatioByJSONString},
		{ratio_setting.CacheRatio2JSONString(), ratio_setting.UpdateCacheRatioByJSONString},
		{ratio_setting.CreateCacheRatio2JSONString(), ratio_setting.UpdateCreateCacheRatioByJSONString},
	}
	t.Cleanup(func() {
		model.DB, common.OptionMap = oldDB, options
		common.UsingSQLite, common.UsingPostgreSQL, common.UsingMySQL = oldSQLite, oldPG, oldMy
		for _, o := range original {
			require.NoError(t, o.apply(o.json))
		}
		model.InvalidatePricingCache()
		pool, e := db.DB()
		require.NoError(t, e)
		require.NoError(t, pool.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Option{}, &model.Ability{}, &model.Channel{}, &model.Vendor{}))
	return db
}

type setupResult struct {
	Success   bool   `json:"success"`
	Code      string `json:"code"`
	Committed *bool  `json:"committed"`
	Data      struct {
		Model       model.Model       `json:"model"`
		Action      string            `json:"action"`
		Apply       string            `json:"apply_state"`
		Revision    string            `json:"revision"`
		Committed   bool              `json:"committed"`
		Accepted    map[string]string `json:"accepted_values"`
		Pricing     priceProjection   `json:"pricing"`
		Association struct {
			State  string   `json:"state"`
			Groups []string `json:"enabled_groups"`
		} `json:"association"`
	} `json:"data"`
}

func sendSetup(t *testing.T, h gin.HandlerFunc, id int, body string, status int) setupResult {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	path := "/models"
	if strings.HasPrefix(body, "?") {
		path += body
		body = ""
	}
	c.Request = httptest.NewRequest("POST", path, strings.NewReader(body))
	if id != 0 {
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(id)}}
	}
	h(c)
	require.Equal(t, status, w.Code, w.Body.String())
	var result setupResult
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, w.Code == 200, result.Success)
	if status != 200 {
		require.NotEmpty(t, result.Code)
		require.NotNil(t, result.Committed)
		require.False(t, *result.Committed)
	}
	return result
}

const setupRatioBody = `{"model":{"model_name":"sample","status":0,"sync_official":0},"pricing":{"action":"set","kind":"ratio","unit":"usd_per_million_tokens","expected_quota_per_unit":"500000","values":{"input":"3","output":"12"}}}`

func TestModelSetupCreateEditAndConflict(t *testing.T) {
	db := setupFixture(t)
	initial := sendSetup(t, PreviewModelSetup, 0, "?model_name=sample", 200)
	require.Equal(t, []string{"keep", "set"}, initial.Data.Pricing.Actions)
	require.Equal(t, []string{}, initial.Data.Association.Groups)
	created := sendSetup(t, CreateModelSetup, 0, setupRatioBody, 200)
	m := created.Data.Model
	require.Positive(t, m.Id)
	require.Zero(t, m.Status)
	require.Zero(t, m.SyncOfficial)
	require.True(t, created.Data.Committed)
	require.Equal(t, "published", created.Data.Apply)
	require.Equal(t, "12", created.Data.Pricing.Values["output"])
	require.Equal(t, "model_exists", sendSetup(t, CreateModelSetup, 0, setupRatioBody, 409).Code)
	require.NoError(t, db.Create(&model.Ability{Model: "sample", Group: "qa", ChannelId: 1, Enabled: true}).Error)
	previewURL := fmt.Sprintf("?model_name=sample&model_id=%d", m.Id)
	preview := sendSetup(t, PreviewModelSetup, 0, previewURL, 200)
	require.Equal(t, []string{"qa"}, preview.Data.Association.Groups)
	before := preview.Data.Pricing
	require.NotEmpty(t, before.Expected)
	require.Equal(t, []string{"replace_existing"}, before.Actions)
	update := fmt.Sprintf(`{"model_name":"sample","pricing":{"action":"replace_existing","kind":"ratio","unit":"usd_per_million_tokens","expected_quota_per_unit":"500000","expected":"%s","values":{"input":"4","output":"12"}}}`, before.Expected)
	// A different target changed on another node. Keep it, do not block the edit.
	require.NoError(t, db.Model(&model.Option{Key: "ModelRatio"}).Update("value", `{"sample":1.5,"other":7}`).Error)
	got := sendSetup(t, SaveModelBasePricing, m.Id, update, 200)
	require.Equal(t, "4", got.Data.Accepted["input"])
	require.Equal(t, "12", got.Data.Pricing.Values["output"])
	require.Equal(t, 3., ratio_setting.GetCompletionRatio("sample"))
	require.Equal(t, 7., ratio_setting.GetModelRatioCopy()["other"])
	require.Equal(t, "pricing_changed", sendSetup(t, SaveModelBasePricing, m.Id, update, 409).Code)
	fresh := sendSetup(t, PreviewModelSetup, 0, previewURL, 200).Data.Pricing
	require.NoError(t, db.Create(&model.Option{Key: "CacheRatio", Value: `{"sample":0.1}`}).Error)
	require.Equal(t, "pricing_changed", sendSetup(t, SaveModelBasePricing, m.Id, strings.Replace(update, before.Expected, fresh.Expected, 1), 409).Code)
	require.Empty(t, sendSetup(t, PreviewModelSetup, 0, previewURL, 200).Data.Pricing.Actions)
}

func TestModelSetupSaveOnlyAndRename(t *testing.T) {
	db := setupFixture(t)
	require.NoError(t, db.Create(&model.Option{Key: "ModelPrice", Value: `{"sample":0,"new":9}`}).Error)
	require.Equal(t, "pricing_exists", sendSetup(t, CreateModelSetup, 0, setupRatioBody, 409).Code)
	kept := sendSetup(t, CreateModelSetup, 0, `{"model":{"model_name":"sample","endpoints":"{}"},"pricing":{"action":"keep"}}`, 200)
	id := kept.Data.Model.Id
	require.Empty(t, kept.Data.Pricing.State)
	require.Empty(t, kept.Data.Accepted)
	cfg := sendSetup(t, GetModelConfiguration, id, "", 200)
	require.Empty(t, cfg.Data.Pricing.State)
	patch := fmt.Sprintf(`{"intent":"metadata","original_name":"sample","revision":"%s","changes":{"description":"d","status":0}}`, cfg.Data.Revision)
	updated := sendSetup(t, PatchModelConfiguration, id, patch, 200)
	require.Equal(t, "{}", updated.Data.Model.Endpoints)
	require.Zero(t, updated.Data.Model.Status)
	require.Equal(t, "model_changed", sendSetup(t, PatchModelConfiguration, id, patch, 409).Code)
	cfg = sendSetup(t, GetModelConfiguration, id, "", 200)
	rename := fmt.Sprintf(`{"intent":"rename","original_name":"sample","revision":"%s","changes":{"model_name":"new"}}`, cfg.Data.Revision)
	require.Equal(t, "new", sendSetup(t, PatchModelConfiguration, id, rename, 200).Data.Model.ModelName)
	require.Equal(t, "model_changed", sendSetup(t, PreviewModelSetup, 0, fmt.Sprintf("?model_name=sample&model_id=%d", id), 409).Code)
	var raw model.Option
	require.NoError(t, db.First(&raw).Error)
	require.Equal(t, `{"sample":0,"new":9}`, raw.Value)
}

func TestModelSetupZeroAndBasePrice(t *testing.T) {
	setupFixture(t)
	fixed := `{"model":{"model_name":"x"},"pricing":{"action":"set","kind":"fixed","unit":"usd_per_request","values":{"price":"0"}}}`
	require.Equal(t, "zero_confirmation_required", sendSetup(t, CreateModelSetup, 0, fixed, 422).Code)
	id := sendSetup(t, CreateModelSetup, 0, strings.Replace(fixed, `"values"`, `"confirm_zero_change":true,"values"`, 1), 200).Data.Model.Id
	preview := sendSetup(t, PreviewModelSetup, 0, fmt.Sprintf("?model_name=x&model_id=%d", id), 200)
	require.True(t, *preview.Data.Pricing.BaseZero)
	body := fmt.Sprintf(`{"model_name":"x","pricing":{"action":"replace_existing","expected":"%s","kind":"fixed","unit":"usd_per_request","values":{"price":"0.1250"}}}`, preview.Data.Pricing.Expected)
	require.Equal(t, "zero_confirmation_required", sendSetup(t, SaveModelBasePricing, id, body, 422).Code)
	saved := sendSetup(t, SaveModelBasePricing, id, strings.Replace(body, `"values"`, `"confirm_zero_change":true,"values"`, 1), 200)
	require.Equal(t, "0.125", saved.Data.Accepted["price"])
	require.Equal(t, 0.125, ratio_setting.GetModelPriceCopy()["x"])
	newModel := model.Model{ModelName: "other"}
	require.NoError(t, newModel.Insert())
	q := sendSetup(t, PreviewModelSetup, 0, fmt.Sprintf("?model_name=other&model_id=%d", newModel.Id), 200).Data.Pricing
	require.Equal(t, []string{"create_if_missing"}, q.Actions)
	add := strings.NewReplacer("replace_existing", "create_if_missing", preview.Data.Pricing.Expected, q.Expected, `"x"`, `"other"`).Replace(body)
	sendSetup(t, SaveModelBasePricing, newModel.Id, add, 200)
}

func TestModelSetupRollback(t *testing.T) {
	for _, stage := range []string{"model", "flags", "completion", "ratio", "refresh"} {
		t.Run(stage, func(t *testing.T) {
			db := setupFixture(t)
			fail := func(tx *gorm.DB) {
				key, _ := tx.Statement.Dest.(*model.Option)
				if stage == "model" && tx.Statement.Table == "models" || stage == "refresh" && tx.Statement.Table == "vendors" ||
					key != nil && (stage == "completion" && key.Key == "CompletionRatio" || stage == "ratio" && key.Key == "ModelRatio") {
					tx.AddError(errors.New("fixture failure"))
				}
			}
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register("setup:fail", fail))
			if stage == "flags" {
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register("setup:flags", func(tx *gorm.DB) { tx.AddError(errors.New("fixture failure")) }))
			}
			if stage == "refresh" {
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register("setup:refresh", fail))
				saved := sendSetup(t, CreateModelSetup, 0, setupRatioBody, 200)
				require.True(t, saved.Data.Committed)
				require.Equal(t, "pending", saved.Data.Apply)
			} else {
				require.Equal(t, "setup_not_committed", sendSetup(t, CreateModelSetup, 0, setupRatioBody, 500).Code)
			}
			var rows, options int64
			require.NoError(t, db.Model(&model.Model{}).Count(&rows).Error)
			require.NoError(t, db.Model(&model.Option{}).Count(&options).Error)
			if stage == "refresh" {
				require.EqualValues(t, 1, rows)
				require.EqualValues(t, 2, options)
			} else {
				require.Zero(t, rows)
				require.Zero(t, options)
				require.Empty(t, common.OptionMap["ModelRatio"])
			}
		})
	}
}

func TestModelSetupDuplicateConcurrent(t *testing.T) {
	db := setupFixture(t)
	start := make(chan struct{})
	errs := make([]error, 6)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			m := model.Model{ModelName: "same", Status: 1, SyncOfficial: 1}
			errs[i] = m.Insert()
		}()
	}
	close(start)
	wg.Wait()
	count := 0
	for _, err := range errs {
		if err == nil {
			count++
		} else {
			require.True(t, errors.Is(err, model.ErrModelNameExists) || errors.Is(err, model.ErrOptionWriteConflict), "%v", err)
		}
	}
	require.Equal(t, 1, count)
	var total int64
	require.NoError(t, db.Model(&model.Model{}).Count(&total).Error)
	require.EqualValues(t, 1, total)
}

func TestModelSetupDecimalAndUnits(t *testing.T) {
	db := setupFixture(t)
	for _, v := range []string{`""`, `"1e1"`, `0`, `"0"`, `"-0"`, `"01"`, `"1 "`, `"1.00000000000000001"`, `null`, `"1","input":"3"`} {
		sendSetup(t, CreateModelSetup, 0, strings.Replace(setupRatioBody, `"3"`, v, 1), 422)
	}
	missing := strings.Replace(setupRatioBody, `"expected_quota_per_unit":"500000",`, "", 1)
	sendSetup(t, CreateModelSetup, 0, missing, 422)
	tiny := strings.NewReplacer(`"3"`, `"0.000004"`, `"12"`, `"0.000016"`).Replace(setupRatioBody)
	sendSetup(t, CreateModelSetup, 0, tiny, 200)
	require.Equal(t, 0.000002, ratio_setting.GetModelRatioCopy()["sample"])
	thirds := strings.NewReplacer("sample", "thirds", `"12"`, `"1"`).Replace(setupRatioBody)
	result := sendSetup(t, CreateModelSetup, 0, thirds, 200)
	require.Equal(t, "1", result.Data.Accepted["output"])
	require.Equal(t, "0.9999999999999999", result.Data.Pricing.Values["output"])
	require.NoError(t, db.Create(&model.Option{Key: "QuotaPerUnit", Value: "1000000"}).Error)
	require.Equal(t, "pricing_unit_changed", sendSetup(t, CreateModelSetup, 0, strings.Replace(setupRatioBody, "sample", "changed", 1), 409).Code)
	raw := strings.NewReplacer("sample", "native", "usd_per_million_tokens", "ratio").Replace(missing)
	sendSetup(t, CreateModelSetup, 0, raw, 200)
	require.Equal(t, 3., ratio_setting.GetModelRatioCopy()["native"])
	require.Equal(t, 12., ratio_setting.GetCompletionRatio("native"))
}

func TestModelSetupReadOnlyRules(t *testing.T) {
	for _, item := range []struct{ name, key, raw, reason string }{
		{"sample", "ModelRatio", `{"sample":1}`, "implicit_completion"},
		{"sample", "CacheRatio", `{"sample":0}`, "supplemental_or_partial"},
		{"sample", "CompletionRatio", `{"sample":3}`, "supplemental_or_partial"},
		{"sample", "ModelPrice", `{"sample":1e-400}`, "source_unknown"},
		{"sample", "ModelPrice", `{"sample":null}`, "source_unknown"},
		{"sample", "ModelPrice", `{"sample":0,"sample":1}`, "source_unknown"},
		{"sample", billingModeOptionKey, `{"sample":"tiered_expr"}`, "advanced_or_mixed"},
		{"sample-openai-compact", "ModelPrice", `{"*-openai-compact":0.45}`, "inherited_or_shared"},
		{"gpt-4o-gizmo-42", "ModelRatio", `{"gpt-4o-gizmo-*":2}`, "inherited_or_shared"},
		{"gemini-2.5-flash-thinking-123", "ModelPrice", `{}`, "inherited_or_shared"},
	} {
		q, _ := projectModelPrice(model.Model{Id: 1, ModelName: item.name}, map[string]string{"QuotaPerUnit": "500000", item.key: item.raw})
		require.Equal(t, item.reason, q.Reason, item.name)
		require.Empty(t, q.Actions)
		require.Empty(t, q.Expected)
	}
}

func TestModelSetupOfficialSyncMergesCommittedTargets(t *testing.T) {
	db := setupFixture(t)
	require.NoError(t, db.Create(&model.Option{Key: "ModelRatio", Value: `{"official":1,"local":7}`}).Error)
	common.OptionMap["ModelRatio"] = `{"official":1,"local":3}`
	require.NoError(t, db.Create(&model.Option{Key: "CacheRatio", Value: `{"official":0.25,"local":0.2}`}).Error)
	changed, err := applyOfficialPricing(map[string]any{
		modelsDevOfficialNamesField: map[string]any{"official": true},
		"model_ratio":               map[string]any{"official": 5.},
		"cache_ratio":               map[string]any{},
	})
	require.NoError(t, err)
	require.Equal(t, 2, changed)
	require.JSONEq(t, `{"official":5,"local":7}`, common.OptionMap["ModelRatio"])
	require.JSONEq(t, `{"local":0.2}`, common.OptionMap["CacheRatio"])
}

func TestModelSetupKeepWithoutPriceService(t *testing.T) {
	db := setupFixture(t)
	require.NoError(t, db.Migrator().DropTable(&model.Option{}))
	quote := sendSetup(t, PreviewModelSetup, 0, "?model_name=sample", 200)
	require.Equal(t, "unknown", quote.Data.Pricing.State)
	require.Equal(t, []string{"keep"}, quote.Data.Pricing.Actions)
	sendSetup(t, CreateModelSetup, 0, `{"model":{"model_name":"sample"},"pricing":{"action":"keep"}}`, 200)
}

func TestModelSetupConcurrentPriceMergesAndPublication(t *testing.T) {
	db := setupFixture(t)
	// Keep a real catalogue entry live while independent saves publish.
	require.NoError(t, db.Create(&model.Ability{Model: "sample", Group: "qa", ChannelId: 1, Enabled: true}).Error)
	model.RefreshPricing()
	run := func(names []string, editID int, expected string) []int {
		t.Helper()
		start := make(chan struct{})
		codes := make([]int, len(names))
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 10 {
				_ = model.GetPricing()
				_ = model.GetVendors()
				_ = model.GetSupportedEndpointMap()
			}
		}()
		for i, name := range names {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				body := strings.Replace(setupRatioBody, "sample", name, 1)
				handler := CreateModelSetup
				if editID != 0 {
					c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(editID)}}
					body = fmt.Sprintf(`{"model_name":"%s","pricing":{"action":"replace_existing","kind":"ratio","unit":"usd_per_million_tokens","expected_quota_per_unit":"500000","expected":"%s","values":{"input":"%d","output":"12"}}}`, name, expected, 4+i)
					handler = SaveModelBasePricing
				}
				c.Request = httptest.NewRequest("POST", "/models", strings.NewReader(body))
				<-start
				handler(c)
				codes[i] = w.Code
			}()
		}
		close(start)
		wg.Wait()
		return codes
	}
	codes := run([]string{"alpha", "beta", "gamma"}, 0, "")
	require.Equal(t, []int{200, 200, 200}, codes)
	first := model.Model{}
	require.NoError(t, db.Where("model_name = ?", "alpha").First(&first).Error)
	q := sendSetup(t, PreviewModelSetup, 0, fmt.Sprintf("?model_name=alpha&model_id=%d", first.Id), 200).Data.Pricing
	require.ElementsMatch(t, []int{200, 409}, run([]string{"alpha", "alpha"}, first.Id, q.Expected))
	var opt model.Option
	require.NoError(t, db.First(&opt, model.Option{Key: "ModelRatio"}).Error)
	var entries map[string]float64
	require.NoError(t, common.UnmarshalJsonStr(opt.Value, &entries))
	require.Len(t, entries, 3)
	require.Equal(t, 1.5, entries["gamma"])
	require.Equal(t, 1.5, entries["beta"])
	require.Contains(t, []float64{2, 2.5}, entries["alpha"])
}

func TestModelSetupDraftGuards(t *testing.T) {
	db := setupFixture(t)
	for _, name := range []string{" leading", "trailing ", "\ufeffwith-bom", "line\nbreak", strings.Repeat("字", 129)} {
		data, err := common.Marshal(gin.H{"model": gin.H{"model_name": name}, "pricing": gin.H{"action": "keep"}})
		require.NoError(t, err)
		require.Equal(t, "invalid_model_name", sendSetup(t, CreateModelSetup, 0, string(data), 422).Code)
	}
	for _, bad := range []string{
		`{"model":{"model_name":"sample"},"pricing":{"action":"keep","kind":"fixed"}}`,
		`{"model":{"model_name":"sample"},"pricing":{"action":"keep","action":"set"}}`,
		strings.Replace(setupRatioBody, `"input":"3"`, `"input":"3","price":"1"`, 1),
		strings.Replace(setupRatioBody, `"action":"set"`, `"action":"set","confirm_zero_change":false`, 1),
	} {
		sendSetup(t, CreateModelSetup, 0, bad, 422)
	}
	require.NoError(t, db.Create(&model.Option{Key: "ModelPrice", Value: `{"pre":0}`}).Error)
	quote := sendSetup(t, PreviewModelSetup, 0, "?model_name=pre", 200).Data.Pricing
	require.Equal(t, []string{"keep"}, quote.Actions)
	require.Equal(t, "pricing_exists", quote.Reason)
	modelName := "模型 1/foo+bar"
	data, err := common.Marshal(gin.H{"model": gin.H{"model_name": modelName}, "pricing": gin.H{"action": "keep"}})
	require.NoError(t, err)
	require.Equal(t, modelName, sendSetup(t, CreateModelSetup, 0, string(data), 200).Data.Model.ModelName)
}
