package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/TUM-Dev/gocast/model"
)

func TestMigrate202612120CopiesFormerNameToLocationTag(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)

	type oldLectureHall struct {
		gorm.Model
		Name     string `gorm:"not null"`
		FullName string `gorm:"not null"`
	}
	require.NoError(t, db.Table("lecture_halls").AutoMigrate(&oldLectureHall{}))
	require.NoError(t, db.Table("lecture_halls").Create(&oldLectureHall{Name: "FMI_HS1", FullName: "MI HS1"}).Error)
	require.NoError(t, db.Exec("ALTER TABLE lecture_halls ADD COLUMN location_tag text NOT NULL DEFAULT ''").Error)
	require.NoError(t, db.Exec("INSERT INTO lecture_halls (name, full_name, location_tag) VALUES (?, ?, ?)", "Existing", "Existing", "custom.tag").Error)

	require.NoError(t, Migrate202612120().Migrate(db))

	var halls []model.LectureHall
	require.NoError(t, db.Order("id").Find(&halls).Error)
	require.Len(t, halls, 2)
	require.Equal(t, "FMI_HS1", halls[0].LocationTag)
	require.Equal(t, "custom.tag", halls[1].LocationTag)
}
