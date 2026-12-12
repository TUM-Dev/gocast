package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// Migrate202612120 copies the former hall name into the new recorder location tag.
// AutoMigrate adds location_tag before this migration runs.
func Migrate202612120() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612120",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec("UPDATE lecture_halls SET location_tag = name WHERE location_tag = ''").Error
		},
		Rollback: func(*gorm.DB) error {
			// AutoMigrate retains the column, and custom tags cannot be recovered from Name.
			return nil
		},
	}
}
