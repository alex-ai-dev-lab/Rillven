package controller

import (
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	setupFixedUnit = "usd_per_request"
	setupTokenUnit = "usd_per_million_tokens"
	setupRatioUnit = "ratio"
)

type priceProjection struct {
	State      string            `json:"state"`
	Source     string            `json:"source"`
	Scope      string            `json:"scope"`
	Key        string            `json:"pricing_key,omitempty"`
	Kind       any               `json:"kind"`
	BaseZero   *bool             `json:"base_zero"`
	Completion string            `json:"completion_source"`
	Factor     string            `json:"completion_factor,omitempty"`
	Unit       string            `json:"unit,omitempty"`
	Quota      string            `json:"quota_per_unit,omitempty"`
	Values     map[string]string `json:"values,omitempty"`
	Actions    []string          `json:"allowed_actions"`
	Reason     string            `json:"reason,omitempty"`
	Expected   string            `json:"expected,omitempty"`
}

func setupPriceKeys() []string {
	keys := []string{"QuotaPerUnit"}
	for _, key := range modelPricingOptions {
		keys = append(keys, key)
	}
	return keys
}

func unknownPrice() priceProjection {
	return priceProjection{State: "unknown", Source: "unknown", Scope: "unknown", Completion: "none", Actions: []string{}, Reason: "source_unknown"}
}

func PreviewModelSetup(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	query := c.Request.URL.Query()
	name := query.Get("model_name")
	editing := query.Has("model_id")
	if len(query["model_name"]) != 1 || name == "" || (!editing && !validSetupName(name)) {
		setupFailed(c, setupError{"invalid_model_name", "model.model_name"})
		return
	}
	var matches []model.Model
	db := model.DB.WithContext(c.Request.Context())
	if err := db.Where("model_name = ?", name).Limit(2).Find(&matches).Error; err != nil {
		setupFailed(c, err)
		return
	}
	target := model.Model{ModelName: name}
	state := "absent"
	if len(matches) > 1 {
		state = "ambiguous"
	} else if len(matches) == 1 {
		if matches[0].ModelName != name {
			setupFailed(c, badSetup("model_exists"))
			return
		}
		state = "present"
		target = matches[0]
	}
	if editing {
		id, err := setupID(query.Get("model_id"))
		if err != nil || len(query["model_id"]) != 1 {
			setupFailed(c, badSetup("invalid_model_setup"))
			return
		}
		if state == "ambiguous" {
			setupFailed(c, model.ErrModelAmbiguous)
			return
		}
		if target.Id != id {
			setupFailed(c, badSetup("model_changed"))
			return
		}
	}
	data := gin.H{"operation": "model_setup_preview_v1", "metadata_state": state, "model_name": name}
	if state == "present" {
		data["model_id"] = target.Id
	}
	quote := unknownPrice()
	if state == "ambiguous" {
		data["association"] = gin.H{"state": "unknown"}
		quote.Reason = "model_ambiguous"
	} else {
		data["association"] = modelAssociation(c, target)
		current, err := model.ReadModelOptions(c.Request.Context(), setupPriceKeys())
		if err == nil {
			quote, _ = projectModelPrice(target, current)
		}
		if !editing {
			if quote.State == "configured" && quote.Reason == "" {
				quote.Reason = "pricing_exists"
			}
			quote.Expected = ""
			switch {
			case state == "present":
				quote.Actions = []string{}
				quote.Reason = "model_exists"
			case quote.Reason == "":
				quote.Actions = []string{"keep", "set"}
			default:
				quote.Actions = []string{"keep"}
			}
		}
	}
	data["pricing"] = quote
	common.ApiSuccess(c, data)
}

func storedAmount(raw common.RawMessage) (float64, bool) {
	if common.GetJsonType(raw) != "number" {
		return 0, false
	}
	v, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || math.IsInf(v, 0) || math.IsNaN(v) || v < 0 {
		return 0, false
	}
	mantissa, _, _ := strings.Cut(strings.ToLower(string(raw)), "e")
	if v == 0 && strings.ContainsAny(mantissa, "123456789") {
		return 0, false
	}
	return v, true
}

func amountText(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func projectedValues(unit string, base, completion float64) map[string]string {
	switch unit {
	case setupFixedUnit:
		return map[string]string{"price": amountText(base)}
	case setupTokenUnit:
		input := decimal.NewFromFloat(base).Mul(decimal.NewFromInt(2))
		return map[string]string{"input": input.String(), "output": input.Mul(decimal.NewFromFloat(completion)).String()}
	default:
		return map[string]string{"input": amountText(base), "output": amountText(completion)}
	}
}

// Use persisted target entries, not the public catalogue (which can expose
// fallback 37.5), or a stale client-side map. Keep raw JSON for unrelated
// names, including unrecognized entries, across a single-model merge.
func projectModelPrice(m model.Model, current map[string]string) (priceProjection, map[string]setupObject) {
	name := m.ModelName
	canonical := ratio_setting.FormatMatchingModelName(name)
	tables := map[string]setupObject{}
	target := setupObject{}
	for _, key := range modelPricingOptions {
		raw := current[key]
		entries := setupObject{}
		if raw != "" {
			var err error
			entries, err = common.DecodeUniqueJSONObject([]byte(raw))
			if err != nil {
				return unknownPrice(), nil
			}
		}
		tables[key] = entries
		if value, ok := entries[name]; ok {
			target[key] = value
		}
	}
	q := priceProjection{State: "missing", Source: "none", Scope: "single", Completion: "none", Actions: []string{}}
	quota, err := strconv.ParseFloat(current["QuotaPerUnit"], 64)
	if err == nil && quota > 0 && !math.IsInf(quota, 0) {
		q.Quota = amountText(quota)
	}
	shared := canonical != name || strings.Contains(name, "*") || m.NameRule != model.NameRuleExact
	if shared {
		q.Scope = "shared"
		q.Reason = "inherited_or_shared"
	}
	mode, expr := target[billingModeOptionKey], target[billingExprOptionKey]
	if fieldText(mode) == billing_setting.BillingModeTieredExpr {
		q.State, q.Source, q.Kind, q.Reason = "unknown", "mixed", "tiered_expr", "advanced_or_mixed"
		if text := fieldText(expr); text != "" && billing_setting.SmokeTestExpr(text) == nil {
			q.State, q.Source, q.Key = "configured", "exact", name
			if len(target) > 2 {
				q.Source = "mixed"
			}
		}
		return q, tables
	}
	// Match the gateway's fixed-price-first and compact fallback order.
	priceKey, ratioKey := canonical, canonical
	if strings.HasSuffix(canonical, ratio_setting.CompactModelSuffix) {
		if tables["ModelPrice"][canonical] == nil {
			priceKey = ratio_setting.CompactWildcardModelKey
		}
		if tables["ModelRatio"][canonical] == nil {
			ratioKey = ratio_setting.CompactWildcardModelKey
		}
	}
	price, ratio := tables["ModelPrice"][priceKey], tables["ModelRatio"][ratioKey]
	completion := tables["CompletionRatio"][canonical]
	if price != nil || ratio != nil {
		q.State, q.Source, q.Key = "configured", "exact", ratioKey
		base := ratio
		if price != nil {
			base, q.Key, q.Kind, q.Unit = price, priceKey, "fixed", setupFixedUnit
		} else {
			q.Kind, q.Unit = "ratio", setupRatioUnit
			if q.Quota == "500000" {
				q.Unit = setupTokenUnit
			}
		}
		v, ok := storedAmount(base)
		if !ok {
			return unknownPrice(), nil
		}
		zero := v == 0
		q.BaseZero = &zero
		factor := 0.0
		if q.Kind == "ratio" {
			if completion != nil {
				factor, ok = storedAmount(completion)
				if !ok {
					return unknownPrice(), nil
				}
				q.Completion = "explicit"
				if zero || factor == 0 {
					q.Reason = "zero_ratio_or_unsupported"
				}
			} else {
				factor, ok = ratio_setting.DefaultCompletionRatio(canonical)
				q.Completion = "inherited"
				if ok {
					q.Completion = "locked"
				}
				q.Factor = amountText(factor)
				q.Reason = "implicit_completion"
			}
		}
		q.Values = projectedValues(q.Unit, v, factor)
		if q.Key != name {
			q.Source, q.Scope, q.Reason = "inherited", "shared", "inherited_or_shared"
		}
		if price != nil && (ratio != nil || completion != nil) {
			q.Source, q.Reason = "mixed", "advanced_or_mixed"
		}
	} else if len(target) > 0 {
		q.Source, q.Reason = "partial", "supplemental_or_partial"
	}
	for _, key := range []string{"CacheRatio", "CreateCacheRatio", "AudioRatio", "AudioCompletionRatio", "ImageRatio"} {
		if target[key] != nil || tables[key][canonical] != nil {
			q.Reason = "supplemental_or_partial"
		}
	}
	if mode != nil || expr != nil {
		q.Source, q.Reason = "mixed", "advanced_or_mixed"
	}
	if _, fallback := ratio_setting.GetDefaultModelPriceMap()[name]; price == nil && fallback {
		q.State, q.Source, q.Reason = "unknown", "mixed", "advanced_or_mixed"
	}
	if q.Quota == "" {
		q.Reason = "unit_unknown"
	}
	if q.Reason == "" && m.Id > 0 {
		action := "create_if_missing"
		if q.State == "configured" {
			action = "replace_existing"
		}
		q.Actions = []string{action}
		q.Expected = setupDigest([]any{"model_base_pricing_v1", m.Id, name, m.NameRule, m.VendorID, target, q})
	}
	return q, tables
}
