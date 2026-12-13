package controller

import (
	"math"
	"math/big"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type setupPrice struct {
	Action        string            `json:"action"`
	Kind          string            `json:"kind"`
	Unit          string            `json:"unit"`
	Values        map[string]string `json:"values"`
	Expected      string            `json:"expected"`
	ExpectedQuota string            `json:"expected_quota_per_unit"`
	Confirm       bool              `json:"confirm_zero_change"`
}

func parseSetupPrice(raw common.RawMessage, creating bool) (setupPrice, error) {
	var p setupPrice
	obj, err := setupFields(raw, "action", "kind", "unit", "values", "expected", "expected_quota_per_unit", "confirm_zero_change")
	invalid := badSetup("invalid_pricing_fields")
	if err != nil || common.Unmarshal(raw, &p) != nil {
		return p, invalid
	}
	if creating && p.Action == "keep" && len(obj) == 1 {
		return p, nil
	}
	if creating {
		if p.Action != "set" || obj["expected"] != nil {
			return p, invalid
		}
	} else if (p.Action != "create_if_missing" && p.Action != "replace_existing") || p.Expected == "" {
		return p, invalid
	}
	if obj["confirm_zero_change"] != nil && !p.Confirm {
		return p, invalid
	}
	keys := []string{"input", "output"}
	switch {
	case p.Kind == "fixed" && p.Unit == setupFixedUnit:
		keys = []string{"price"}
	case p.Kind == "ratio" && (p.Unit == setupTokenUnit || p.Unit == setupRatioUnit):
	default:
		return p, invalid
	}
	if p.Unit == setupTokenUnit {
		if p.ExpectedQuota == "" {
			return p, invalid
		}
	} else if obj["expected_quota_per_unit"] != nil {
		return p, invalid
	}
	fields, err := setupFields(obj["values"], keys...)
	if err != nil || len(fields) != len(keys) {
		return p, invalid
	}
	for _, k := range keys {
		v := p.Values[k]
		if len(v) > 64 || !setupNumber.MatchString(v) {
			return p, setupError{"invalid_pricing_fields", "pricing.values." + k}
		}
		if strings.Contains(v, ".") {
			v = strings.TrimSuffix(strings.TrimRight(v, "0"), ".")
		}
		if v == "0" && k != "price" {
			return p, setupError{"invalid_pricing_fields", "pricing.values." + k}
		}
		p.Values[k] = v
	}
	return p, nil
}

var setupNumber = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// Convert only once to the existing storage format. No five-decimal display
// rounding, no hidden price default, and no change to settlement arithmetic.
func (p setupPrice) amounts() (map[string]float64, map[string]string, error) {
	invalid := badSetup("pricing_unrepresentable")
	if p.Kind == "fixed" {
		v, _ := new(big.Rat).SetString(p.Values["price"])
		price, _ := v.Float64()
		if amountText(price) != p.Values["price"] {
			return nil, nil, invalid
		}
		return map[string]float64{"ModelPrice": price}, p.Values, nil
	}
	i, _ := new(big.Rat).SetString(p.Values["input"])
	o, _ := new(big.Rat).SetString(p.Values["output"])
	if p.Unit == setupTokenUnit {
		o.Quo(o, i)
		i.Quo(i, big.NewRat(2, 1))
	}
	base, _ := i.Float64()
	factor, _ := o.Float64()
	if base <= 0 || factor <= 0 || math.IsInf(base, 0) || math.IsInf(factor, 0) {
		return nil, nil, invalid
	}
	actual := projectedValues(p.Unit, base, factor)
	if actual["input"] != p.Values["input"] {
		return nil, nil, invalid
	}
	if actual["output"] != p.Values["output"] {
		original, _ := new(big.Rat).SetString(p.Values["output"])
		output, _ := original.Float64()
		if p.Unit != setupTokenUnit || amountText(output) != p.Values["output"] {
			return nil, nil, invalid
		}
	}
	return map[string]float64{"ModelRatio": base, "CompletionRatio": factor}, actual, nil
}

func (p setupPrice) merge(m model.Model, current map[string]string, receipt gin.H) (map[string]string, error) {
	q, tables := projectModelPrice(m, current)
	if tables == nil || q.Quota == "" {
		return nil, badSetup("pricing_unavailable")
	}
	if p.Unit == setupTokenUnit && q.Quota != p.ExpectedQuota {
		return nil, badSetup("pricing_unit_changed")
	}
	if p.Action == "set" {
		if q.State == "configured" {
			return nil, badSetup("pricing_exists")
		}
	} else if q.Expected != p.Expected {
		return nil, badSetup("pricing_changed")
	}
	if q.Reason != "" || m.NameRule != model.NameRuleExact {
		return nil, badSetup("pricing_advanced_only")
	}
	if (q.State == "configured") != (p.Action == "replace_existing") || (q.Kind != nil && q.Kind != p.Kind) {
		return nil, badSetup("pricing_changed")
	}
	if p.Kind == "ratio" && ((q.Quota == "500000") != (p.Unit == setupTokenUnit)) {
		return nil, badSetup("pricing_unit_changed")
	}
	wasZero := q.BaseZero != nil && *q.BaseZero
	zeroChange := p.Kind == "fixed" && wasZero != (p.Values["price"] == "0")
	if zeroChange && !p.Confirm {
		return nil, setupError{"zero_confirmation_required", "pricing.confirm_zero_change"}
	}
	if !zeroChange && p.Confirm {
		return nil, badSetup("invalid_pricing_fields")
	}
	next, actual, err := p.amounts()
	if err != nil {
		return nil, err
	}
	changes := map[string]string{}
	for key, value := range next {
		encoded, err := common.Marshal(value)
		if err != nil {
			return nil, badSetup("pricing_unrepresentable")
		}
		entries := tables[key]
		if samePricingValue(entries[m.ModelName], encoded) {
			continue
		}
		entries[m.ModelName] = encoded
		raw, err := common.Marshal(entries)
		// A malformed legacy entry must never cause a failed runtime load
		// after an otherwise successful atomic write.
		var checked map[string]float64
		if err != nil || common.Unmarshal(raw, &checked) != nil {
			return nil, badSetup("pricing_unavailable")
		}
		changes[key] = string(raw)
	}
	if len(changes) == 0 {
		return nil, badSetup("invalid_pricing_fields")
	}
	stored := gin.H{"kind": p.Kind, "unit": p.Unit, "values": actual}
	if p.Unit == setupTokenUnit {
		stored["quota_per_unit"] = q.Quota
	}
	receipt["pricing"], receipt["accepted_values"] = stored, p.Values
	return changes, nil
}

func CreateModelSetup(c *gin.Context) {
	body, err := setupBody(c, "model", "pricing")
	if err != nil {
		setupFailed(c, err)
		return
	}
	edit, err := parseModelChanges(body["model"], "create")
	if err != nil {
		setupFailed(c, err)
		return
	}
	p, err := parseSetupPrice(body["pricing"], true)
	if err != nil {
		setupFailed(c, err)
		return
	}
	change := model.ModelChange{Edit: edit}
	receipt := gin.H{}
	if p.Action == "set" {
		change.PriceKeys = setupPriceKeys()
		change.Price = func(m model.Model, current map[string]string) (map[string]string, error) {
			return p.merge(m, current, receipt)
		}
	}
	saveSetup(c, change, "model_setup_v1", p.Action, receipt)
}

func SaveModelBasePricing(c *gin.Context) {
	id, err := setupID(c.Param("id"))
	if err != nil {
		setupFailed(c, err)
		return
	}
	body, err := setupBody(c, "model_name", "pricing")
	if err != nil {
		setupFailed(c, err)
		return
	}
	p, err := parseSetupPrice(body["pricing"], false)
	if err != nil {
		setupFailed(c, err)
		return
	}
	receipt := gin.H{}
	change := model.ModelChange{ID: id, PriceKeys: setupPriceKeys(), Price: func(m model.Model, current map[string]string) (map[string]string, error) {
		if fieldText(body["model_name"]) != m.ModelName {
			return nil, badSetup("model_changed")
		}
		return p.merge(m, current, receipt)
	}}
	saveSetup(c, change, "model_base_pricing_v1", p.Action, receipt)
}
