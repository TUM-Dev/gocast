package migrations

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/TUM-Dev/gocast/model"
)

func TestMigrate202612070SetsOnlyUnsetKnownHalls(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.LectureHall{}))
	require.NoError(t, db.Exec("ALTER TABLE lecture_halls ADD COLUMN room_id integer NOT NULL DEFAULT 0").Error)
	require.NoError(t, db.Create(&[]model.LectureHall{
		{Name: "FMI_HS1", FullName: "MI HS1"},
		{Name: "MW2001", FullName: "MW 2001", CampusRoomID: "1"},
		{Name: "IRH101", FullName: "IRH 1.01"},
		{Name: "mobil", FullName: "Mobil"},
	}).Error)
	require.NoError(t, db.Exec("UPDATE lecture_halls SET room_id = 99 WHERE name = 'IRH101'").Error)

	require.NoError(t, Migrate202612070().Migrate(db))

	var halls []model.LectureHall
	require.NoError(t, db.Find(&halls).Error)
	got := map[string]string{}
	for _, h := range halls {
		got[h.Name] = h.CampusRoomID
	}
	assert.Equal(t, map[string]string{"FMI_HS1": "12325", "MW2001": "1", "IRH101": "99", "mobil": ""}, got)
}

func TestMigrate202612070WithoutRoomID(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.LectureHall{}))
	require.NoError(t, db.Create(&model.LectureHall{Name: "FMI_HS1", FullName: "MI HS1"}).Error)

	require.NoError(t, Migrate202612070().Migrate(db))

	var hall model.LectureHall
	require.NoError(t, db.First(&hall).Error)
	assert.Equal(t, "12325", hall.CampusRoomID)
}
