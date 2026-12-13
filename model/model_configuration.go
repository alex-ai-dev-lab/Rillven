package model

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrModelNameExists    = errors.New("model name already exists")
	ErrModelAmbiguous     = errors.New("ambiguous model name")
	ErrModelCommitUnknown = errors.New("model commit outcome unknown")
)

// ModelChange serializes the active-name check with inserts/renames. The
// legacy unique index includes nullable deleted_at and does not by itself
// ensure uniqueness. All writers must participate (including import).
// Callbacks may run again on serialization failure. Never publish from them.
type ModelChange struct {
	ID        int                // zero creates a new row
	Edit      func(*Model) error // nil for a price-only change
	PriceKeys []string
	Price     func(Model, map[string]string) (map[string]string, error)
}

// Save returns the persisted row, whether this node applied the changed
// options, and an error. No option read or write is needed for metadata alone.
func (change ModelChange) Save(ctx context.Context) (Model, bool, error) {
	var saved Model
	var changes map[string]string
	keys := append([]string(nil), change.PriceKeys...)
	sort.Strings(keys)
	if change.Price != nil {
		optionUpdateMutex.Lock()
		defer optionUpdateMutex.Unlock()
	}
	for attempt := 0; ; attempt++ {
		prepared := false
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var m Model
			if change.ID != 0 {
				if err := lockForUpdate(tx).First(&m, change.ID).Error; err != nil {
					return err
				}
			}
			oldName := m.ModelName
			if change.Edit != nil {
				if err := change.Edit(&m); err != nil {
					return err
				}
			}
			if m.ModelName == "" || m.Id != change.ID {
				return errors.New("invalid model identity")
			}
			// SERIALIZABLE protects even an absent key: SQLite snapshot
			// conflicts, PostgreSQL predicate locks, MySQL InnoDB gap locks.
			if oldName != "" && oldName != m.ModelName {
				if err := checkModelName(tx, oldName, m.Id); err != nil {
					return err
				}
			}
			if err := checkModelName(tx, m.ModelName, m.Id); err != nil {
				return err
			}

			if change.Edit != nil {
				m.UpdatedTime = common.GetTimestamp()
				if change.ID == 0 {
					m.CreatedTime = m.UpdatedTime
					status, sync := m.Status, m.SyncOfficial
					if err := tx.Create(&m).Error; err != nil {
						return err
					}
					// GORM substitutes the defaults for explicit 0.
					if m.Status != status || m.SyncOfficial != sync {
						if err := tx.Model(&m).Updates(map[string]any{"status": status, "sync_official": sync}).Error; err != nil {
							return err
						}
					}
				} else if err := tx.Model(&Model{}).Where("id = ?", m.Id).
					Select("model_name", "description", "icon", "tags", "vendor_id", "endpoints", "status", "sync_official", "name_rule", "updated_time").Updates(&m).Error; err != nil {
					return err
				}
			}
			saved = Model{}
			if err := tx.First(&saved, m.Id).Error; err != nil {
				return err
			}
			if saved.ModelName != m.ModelName {
				return errors.New("model identity changed")
			}
			if change.Price != nil {
				current, exists, err := readModelOptions(tx, keys, true)
				if err != nil {
					return err
				}
				changes, err = change.Price(saved, current)
				if err != nil {
					return err
				}
				for k := range changes {
					if k != "ModelPrice" && k != "ModelRatio" && k != "CompletionRatio" {
						return errors.New("unexpected price key")
					}
					if _, ok := current[k]; !ok {
						return errors.New("price key not selected")
					}
				}
				for _, key := range keys {
					value, ok := changes[key]
					if !ok {
						continue
					}
					opt := Option{Key: key, Value: value}
					if exists[key] {
						err = tx.Model(&opt).Update("value", value).Error
					} else {
						err = tx.Create(&opt).Error
					}
					if err != nil {
						return err
					}
				}
			}
			prepared = true
			return nil
		}, &sql.TxOptions{Isolation: sql.LevelSerializable})
		if err == nil {
			break
		}
		if isRetryableOptionWrite(err) {
			if attempt >= 2 {
				return Model{}, false, ErrOptionWriteConflict
			}
			continue
		}
		if prepared {
			return Model{}, false, ErrModelCommitUnknown
		}
		return Model{}, false, err
	}
	// Never compensate a durable model+price commit by reverting just the
	// price maps. A failed local publish can be retried by normal option sync.
	applied := true
	for _, k := range keys {
		if v, ok := changes[k]; ok && updateOptionMap(k, v) != nil {
			applied = false
		}
	}
	return saved, applied, nil
}

func checkModelName(tx *gorm.DB, name string, id int) error {
	var matches []Model
	if err := lockForUpdate(tx).Select("id").Where("model_name = ?", name).Limit(2).Find(&matches).Error; err != nil {
		return err
	}
	if len(matches) > 1 {
		return ErrModelAmbiguous
	}
	if len(matches) > 0 && matches[0].Id != id {
		return ErrModelNameExists
	}
	return nil
}

func ReadModelOptions(ctx context.Context, keys []string) (map[string]string, error) {
	current, _, err := readModelOptions(DB.WithContext(ctx), keys, false)
	return current, err
}

func readModelOptions(db *gorm.DB, keys []string, lock bool) (map[string]string, map[string]bool, error) {
	q := db.Where(map[string]any{"key": keys}).Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}})
	if lock {
		q = lockForUpdate(q)
	}
	var options []Option
	if err := q.Find(&options).Error; err != nil {
		return nil, nil, err
	}
	current, exists := make(map[string]string, len(keys)), make(map[string]bool, len(keys))
	common.OptionMapRWMutex.RLock()
	for _, key := range keys {
		current[key] = common.OptionMap[key]
	}
	common.OptionMapRWMutex.RUnlock()
	for _, opt := range options {
		if opt.Value == "" && opt.Key != "QuotaPerUnit" {
			// A corrupt persisted row is not the same as an absent key.
			current[opt.Key] = "null"
		} else {
			current[opt.Key] = opt.Value
		}
		exists[opt.Key] = true
	}
	return current, exists, nil
}
