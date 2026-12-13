package model

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ModelListOptions only controls the metadata catalogue. A model's display flag
// is independent of channel availability and user permissions.
type ModelListOptions struct {
	Status       string
	SyncOfficial string
	SortBy       string
	SortOrder    string
}

func (o ModelListOptions) filter(db *gorm.DB) *gorm.DB {
	switch o.Status {
	case "enabled", "1":
		db = db.Where("models.status = ?", 1)
	case "disabled", "0":
		db = db.Where("models.status = ?", 0)
	}
	switch o.SyncOfficial {
	case "yes", "1":
		db = db.Where("models.sync_official = ?", 1)
	case "no", "0":
		db = db.Where("models.sync_official = ?", 0)
	}
	return db
}

func (o ModelListOptions) order(db *gorm.DB) *gorm.DB {
	// Never pass URL parameters as SQL. Unknown or incomplete orders preserve
	// the old default; equal names/timestamps have a stable paging boundary.
	byID := clause.OrderByColumn{Column: clause.Column{Table: "models", Name: "id"}, Desc: true}
	if o.SortOrder != "asc" && o.SortOrder != "desc" {
		return db.Order(byID)
	}
	desc := o.SortOrder == "desc"
	switch o.SortBy {
	case "id":
		byID.Desc = desc
		return db.Order(byID)
	case "model_name", "created_time", "updated_time":
		return db.Order(clause.OrderByColumn{Column: clause.Column{Table: "models", Name: o.SortBy}, Desc: desc}).Order(byID)
	default:
		return db.Order(byID)
	}
}
