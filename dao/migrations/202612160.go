package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// Migrate202612160 takes each lecture's current hall as the one it is scheduled in.
// A lecture an administrator already moved out of its hall has lost that, and stays
// without one.
func Migrate202612160() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612160",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec("UPDATE streams SET scheduled_lecture_hall_id = lecture_hall_id WHERE scheduled_lecture_hall_id IS NULL AND lecture_hall_id IS NOT NULL").Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec("UPDATE streams SET scheduled_lecture_hall_id = NULL").Error
		},
	}
}
