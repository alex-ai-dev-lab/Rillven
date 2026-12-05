package controller

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

const (
	billingModeOptionKey = "billing_setting.billing_mode"
	billingExprOptionKey = "billing_setting.billing_expr"
)

var modelPricingOptions = map[string]string{
	"ModelPrice":           "ModelPrice",
	"ModelRatio":           "ModelRatio",
	"CacheRatio":           "CacheRatio",
	"CreateCacheRatio":     "CreateCacheRatio",
	"CompletionRatio":      "CompletionRatio",
	"ImageRatio":           "ImageRatio",
	"AudioRatio":           "AudioRatio",
	"AudioCompletionRatio": "AudioCompletionRatio",
	"BillingMode":          billingModeOptionKey,
	"BillingExpr":          billingExprOptionKey,
}

var (
	errModelPricingNameTaken = errors.New("A model with this name already exists")
	errModelPricingStale     = errors.New("Model pricing has changed. Refresh and try again.")
)

type modelPricingUpdateRequest struct {
	Name         string                       `json:"name"`
	OriginalName *string                      `json:"original_name"`
	Values       map[string]common.RawMessage `json:"values"`
	Expected     map[string]common.RawMessage `json:"expected"`
}

func UpdateModelPricingOption(c *gin.Context) {
	var request modelPricingUpdateRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		writeModelPricingError(c, http.StatusBadRequest, "Invalid model pricing request")
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	if err := validateModelPricingRequest(request); err != nil {
		writeModelPricingError(c, http.StatusBadRequest, err.Error())
		return
	}

	keys := make([]string, 0, len(modelPricingOptions))
	for _, key := range modelPricingOptions {
		keys = append(keys, key)
	}
	var result map[string]string
	var validationErr error
	err := model.TransformOptions(c.Request.Context(), keys, func(current map[string]string) (map[string]string, error) {
		changes, err := mergeModelPricingOption(current, request)
		if err != nil {
			return nil, err
		}
		validationErr = validateOptionValues(changes)
		if validationErr != nil {
			return nil, validationErr
		}
		for key, value := range changes {
			current[key] = value
		}
		result = current
		return changes, nil
	})
	switch {
	case err == nil:
		common.ApiSuccess(c, result)
	case errors.Is(err, errModelPricingNameTaken):
		writeModelPricingError(c, http.StatusConflict, errModelPricingNameTaken.Error())
	case errors.Is(err, errModelPricingStale), errors.Is(err, model.ErrOptionWriteConflict):
		writeModelPricingError(c, http.StatusConflict, errModelPricingStale.Error())
	case validationErr != nil:
		writeOptionValidationError(c, validationErr)
	default:
		common.SysError(fmt.Sprintf("save model pricing: %v", model.SanitizeDBError(err)))
		writeModelPricingError(c, http.StatusInternalServerError, "Could not save model pricing")
	}
}

func writeModelPricingError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"success": false, "message": message})
}

func validateModelPricingRequest(request modelPricingUpdateRequest) error {
	if request.Name == "" || request.OriginalName != nil && *request.OriginalName == "" {
		return errors.New("Model name is required")
	}
	if request.Values == nil || request.OriginalName == nil && len(request.Values) == 0 {
		return errors.New("Model pricing values are required")
	}
	for field, value := range request.Values {
		key, ok := modelPricingOptions[field]
		if !ok {
			return fmt.Errorf("Unknown model pricing field: %s", field)
		}
		if key == billingModeOptionKey || key == billingExprOptionKey {
			if common.GetJsonType(value) != "string" {
				return fmt.Errorf("%s must be a string", field)
			}
			continue
		}
		var number float64
		if common.GetJsonType(value) != "number" || common.Unmarshal(value, &number) != nil || number < 0 {
			return errors.New("Prices must be finite non-negative numbers")
		}
	}
	for field := range request.Expected {
		if _, ok := modelPricingOptions[field]; !ok {
			return fmt.Errorf("Unknown model pricing field: %s", field)
		}
	}
	mode := common.JsonRawMessageToString(request.Values["BillingMode"])
	expression := request.Values["BillingExpr"]
	switch mode {
	case billing_setting.BillingModeTieredExpr:
		text := common.JsonRawMessageToString(expression)
		if strings.TrimSpace(text) == "" {
			return errors.New("Billing expression is required")
		}
		if err := billing_setting.SmokeTestExpr(text); err != nil {
			return fmt.Errorf("Invalid billing expression: %w", err)
		}
	case "", billing_setting.BillingModeRatio:
		if expression != nil {
			return errors.New("Billing expression requires tiered pricing")
		}
	default:
		return errors.New("Invalid billing mode")
	}
	return nil
}

func mergeModelPricingOption(current map[string]string, request modelPricingUpdateRequest) (map[string]string, error) {
	origin := request.Name
	if request.OriginalName != nil {
		origin = *request.OriginalName
	}
	var originExists, destinationExists bool
	changes := make(map[string]string)
	for field, key := range modelPricingOptions {
		value := current[key]
		if value == "" {
			value = "{}"
			current[key] = value
		}
		entries, err := common.DecodeUniqueJSONObject([]byte(value))
		if err != nil {
			return nil, fmt.Errorf("invalid stored pricing map %s: %w", key, err)
		}
		previous := entries[origin]
		originExists = originExists || previous != nil
		destinationExists = destinationExists || entries[request.Name] != nil
		if request.Expected != nil && !samePricingValue(previous, request.Expected[field]) {
			return nil, errModelPricingStale
		}
		next := request.Values[field]
		if samePricingValue(previous, next) && (origin == request.Name || previous == nil) {
			continue
		}
		delete(entries, origin)
		if next != nil {
			entries[request.Name] = next
		}
		updated, err := common.Marshal(entries)
		if err != nil {
			return nil, err
		}
		changes[key] = string(updated)
	}
	if destinationExists && (request.OriginalName == nil || origin != request.Name) {
		return nil, errModelPricingNameTaken
	}
	if request.OriginalName != nil && !originExists {
		return nil, errModelPricingStale
	}
	return changes, nil
}

func samePricingValue(a, b common.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	switch common.GetJsonType(a) {
	case "number":
		if common.GetJsonType(b) == "number" {
			var first, second float64
			return common.Unmarshal(a, &first) == nil && common.Unmarshal(b, &second) == nil && first == second
		}
	case "string":
		if common.GetJsonType(b) == "string" {
			return common.JsonRawMessageToString(a) == common.JsonRawMessageToString(b)
		}
	}
	return false
}
