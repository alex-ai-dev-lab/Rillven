package controller

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type setupError struct{ code, field string }

func (e setupError) Error() string { return e.code }
func badSetup(code string) error   { return setupError{code: code} }

var setupMessages = map[string]struct {
	status  int
	message string
}{
	"invalid_model_setup":        {400, "Check the model setup and try saving again."},
	"invalid_model_name":         {422, "Use 1–128 characters with no control characters or surrounding spaces."},
	"invalid_model_changes":      {422, "Check which model details you want to change."},
	"invalid_pricing_fields":     {422, "Check the pricing method and the values you entered."},
	"pricing_unrepresentable":    {422, "This value cannot be saved reliably at the current precision."},
	"zero_confirmation_required": {422, "Confirm the change to or from a zero base price."},
	"pricing_advanced_only":      {422, "This price uses other rules. Review them in bulk pricing."},
	"model_not_found":            {404, "The original record was not found. Refresh the model list."},
	"model_exists":               {409, "A model with this name already exists. Review the existing record."},
	"model_ambiguous":            {409, "Several records share this model name. Check them before continuing."},
	"model_changed":              {409, "The model details have changed. Review the latest record."},
	"pricing_exists":             {409, "Pricing already exists for this name. Review it first."},
	"pricing_changed":            {409, "Pricing or billing rules have changed. Your draft is still here."},
	"pricing_unit_changed":       {409, "The billing unit has changed. Check the amounts again."},
	"setup_write_conflict":       {409, "Another update prevented this save. Review the latest record."},
	"pricing_unavailable":        {503, "Pricing could not be verified. Nothing was saved."},
	"setup_not_committed":        {500, "Nothing was saved. Your draft is still here."},
	"setup_commit_unknown":       {500, "We could not confirm the save. Check the current record first."},
}

func setupFailed(c *gin.Context, err error) {
	var issue setupError
	switch {
	case errors.As(err, &issue):
	case errors.Is(err, model.ErrModelNameExists):
		issue.code = "model_exists"
	case errors.Is(err, model.ErrModelAmbiguous):
		issue.code = "model_ambiguous"
	case errors.Is(err, model.ErrOptionWriteConflict):
		issue.code = "setup_write_conflict"
	case errors.Is(err, model.ErrModelCommitUnknown):
		issue.code = "setup_commit_unknown"
	case errors.Is(err, gorm.ErrRecordNotFound):
		issue.code = "model_not_found"
	default:
		issue.code = "setup_not_committed"
	}
	info := setupMessages[issue.code]
	result := gin.H{"success": false, "code": issue.code, "message": info.message}
	if issue.field != "" {
		result["field"] = issue.field
	}
	if issue.code != "setup_commit_unknown" {
		result["committed"] = false
	}
	c.JSON(info.status, result)
}

type setupObject = map[string]common.RawMessage

// Check literal field names, including duplicates, before decoding into
// structs. The generic JSON decoder accepts case variants and null scalars.
func setupFields(data []byte, allowed ...string) (setupObject, error) {
	obj, err := common.DecodeUniqueJSONObject(data)
	if err != nil {
		return nil, badSetup("invalid_model_setup")
	}
	for key, value := range obj {
		valid := false
		for _, name := range allowed {
			if key == name {
				valid = true
				break
			}
		}
		if !valid || common.GetJsonType(value) == "null" {
			return nil, badSetup("invalid_model_setup")
		}
	}
	return obj, nil
}

func setupBody(c *gin.Context, fields ...string) (setupObject, error) {
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil || !utf8.Valid(data) {
		return nil, badSetup("invalid_model_setup")
	}
	obj, err := setupFields(data, fields...)
	if err != nil || len(obj) != len(fields) {
		return nil, badSetup("invalid_model_setup")
	}
	return obj, nil
}

func fieldText(raw common.RawMessage) string {
	if common.GetJsonType(raw) != "string" {
		return ""
	}
	return common.JsonRawMessageToString(raw)
}

func validSetupName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 128 &&
		strings.TrimFunc(name, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' }) == name &&
		strings.IndexFunc(name, unicode.IsControl) < 0
}

func setupID(s string) (int, error) {
	id, err := strconv.Atoi(s)
	if err != nil || id <= 0 || strconv.Itoa(id) != s {
		return 0, badSetup("invalid_model_setup")
	}
	return id, nil
}

func setupDigest(value any) string {
	b, _ := common.Marshal(value)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// Never feed enriched/derived endpoints back into an edit form.
func rawModel(m model.Model) gin.H {
	return gin.H{"id": m.Id, "model_name": m.ModelName, "description": m.Description, "icon": m.Icon,
		"tags": m.Tags, "vendor_id": m.VendorID, "status": m.Status, "sync_official": m.SyncOfficial,
		"name_rule": m.NameRule, "endpoints": m.Endpoints}
}

func modelRevision(m model.Model) string {
	return setupDigest([]any{"model_configuration_v1", rawModel(m), m.CreatedTime, m.UpdatedTime})
}

func modelAssociation(c *gin.Context, m model.Model) gin.H {
	unknown := gin.H{"state": "unknown"}
	if m.NameRule != model.NameRuleExact {
		return unknown
	}
	var rows []model.Ability
	if err := model.DB.WithContext(c.Request.Context()).Select("group", "model").Where("model = ? AND enabled = ?", m.ModelName, true).Find(&rows).Error; err != nil {
		return unknown
	}
	groups := make([]string, 0, len(rows))
	seen := map[string]bool{}
	for _, a := range rows {
		if a.Model != m.ModelName || strings.TrimSpace(a.Group) == "" {
			return unknown
		}
		if !seen[a.Group] {
			groups = append(groups, a.Group)
			seen[a.Group] = true
		}
	}
	sort.Strings(groups)
	return gin.H{"state": "known", "enabled_groups": groups}
}

func GetModelConfiguration(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	id, err := setupID(c.Param("id"))
	if err != nil {
		setupFailed(c, err)
		return
	}
	var m model.Model
	if err := model.DB.WithContext(c.Request.Context()).First(&m, id).Error; err != nil {
		setupFailed(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"operation": "model_configuration_v1", "revision": modelRevision(m),
		"model": rawModel(m), "association": modelAssociation(c, m)})
}

func parseModelChanges(raw common.RawMessage, intent string) (func(*model.Model) error, error) {
	keys := []string{"description", "icon", "tags", "vendor_id", "status", "sync_official", "name_rule", "endpoints"}
	switch intent {
	case "create":
		keys = append(keys, "model_name")
	case "metadata":
	case "rename":
		keys = []string{"model_name"}
	default:
		return nil, badSetup("invalid_model_changes")
	}
	changes, err := setupFields(raw, keys...)
	if err != nil || len(changes) == 0 {
		return nil, badSetup("invalid_model_changes")
	}
	if intent != "metadata" && !validSetupName(fieldText(changes["model_name"])) {
		field := "changes.model_name"
		if intent == "create" {
			field = "model.model_name"
		}
		return nil, setupError{"invalid_model_name", field}
	}
	return func(m *model.Model) error {
		if intent == "create" {
			m.Status, m.SyncOfficial = 1, 1
		}
		if common.Unmarshal(raw, m) != nil {
			return badSetup("invalid_model_changes")
		}
		if m.VendorID < 0 || m.Status < 0 || m.Status > 1 || m.SyncOfficial < 0 || m.SyncOfficial > 1 ||
			m.NameRule < model.NameRuleExact || m.NameRule > model.NameRuleSuffix ||
			utf8.RuneCountInString(m.Icon) > 128 || utf8.RuneCountInString(m.Tags) > 255 ||
			len(m.Description) > 65535 || len(m.Endpoints) > 65535 {
			return badSetup("invalid_model_changes")
		}
		if _, ok := changes["endpoints"]; ok && m.Endpoints != "" {
			data := []byte(m.Endpoints)
			kind := common.GetJsonType(data)
			if (kind != "object" && kind != "array") || !common.ValidJSON(data) {
				return badSetup("invalid_model_changes")
			}
		}
		return nil
	}, nil
}

func PatchModelConfiguration(c *gin.Context) {
	id, err := setupID(c.Param("id"))
	if err != nil {
		setupFailed(c, err)
		return
	}
	obj, err := setupBody(c, "intent", "revision", "original_name", "changes")
	if err != nil {
		setupFailed(c, err)
		return
	}
	intent := fieldText(obj["intent"])
	edit, err := parseModelChanges(obj["changes"], intent)
	if err != nil {
		setupFailed(c, err)
		return
	}
	if intent == "create" {
		setupFailed(c, badSetup("invalid_model_changes"))
		return
	}
	change := model.ModelChange{ID: id, Edit: func(m *model.Model) error {
		if fieldText(obj["revision"]) != modelRevision(*m) || fieldText(obj["original_name"]) != m.ModelName {
			return badSetup("model_changed")
		}
		return edit(m)
	}}
	saveSetup(c, change, "model_configuration_update_v1", intent, nil)
}

func saveSetup(c *gin.Context, change model.ModelChange, operation, action string, receipt gin.H) {
	c.Header("Cache-Control", "private, no-store")
	m, applied, err := change.Save(c.Request.Context())
	if err != nil {
		setupFailed(c, err)
		return
	}
	state := "pending"
	if model.RefreshPricingChecked() && applied {
		state = "published"
	}
	response := gin.H{"operation": operation, "committed": true, "action": action, "apply_state": state,
		"model": rawModel(m), "association": modelAssociation(c, m)}
	for key, value := range receipt {
		response[key] = value
	}
	common.ApiSuccess(c, response)
}
