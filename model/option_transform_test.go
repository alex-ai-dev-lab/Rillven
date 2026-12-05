package model

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTransformOptionsRetriesAfterExternalOptionInsert(t *testing.T) {
	oldDB, oldOptions, oldSQLite := DB, common.OptionMap, common.UsingSQLite
	path := filepath.ToSlash(filepath.Join(t.TempDir(), "options.db"))
	db, err := gorm.Open(sqlite.Open("file:"+path+"?_pragma=journal_mode(WAL)"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		DB, common.OptionMap, common.UsingSQLite = oldDB, oldOptions, oldSQLite
		require.NoError(t, sqlDB.Close())
	})
	DB, common.OptionMap, common.UsingSQLite = db, map[string]string{"test-option": "default"}, true
	require.NoError(t, DB.AutoMigrate(&Option{}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	attempts := 0
	err = TransformOptions(ctx, []string{"test-option"}, func(current map[string]string) (map[string]string, error) {
		attempts++
		if attempts == 1 {
			require.Equal(t, "default", current["test-option"])
			// A writer on another connection does not share optionUpdateMutex.
			err := db.WithContext(ctx).Create(&Option{Key: "test-option", Value: "external"}).Error
			if err != nil {
				return nil, err
			}
		}
		return map[string]string{"test-option": current["test-option"] + " local"}, nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, attempts)
	var option Option
	require.NoError(t, DB.First(&option).Error)
	require.Equal(t, "external local", option.Value)
	require.Equal(t, "external local", common.OptionMap["test-option"])
}
